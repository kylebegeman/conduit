package config

import (
	"bytes"
	"errors"
	"fmt"
	"reflect"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/kylebegeman/conduit/internal/spelling"
	"gopkg.in/yaml.v3"
)

// FileError is a mistake in the text of config.yaml. It names lines and settings and never a
// value, so it is safe to log and to show in the dashboard.
type FileError struct{ text string }

func (e *FileError) Error() string { return e.text }

// UnknownSetting is a name in config.yaml that means nothing to Conduit.
type UnknownSetting struct {
	Line    int
	Name    string // empty when it does not look like a setting, because it may be a secret
	Where   string // the setting it is in, such as clients.app, or empty at the top level
	Closest string // the valid name it most resembles
	Belongs string // where a setting with this exact name does work
	// Restricts is set where a mistyped name would drop a limit or a protection.
	Restricts bool
}

func (u UnknownSetting) String() string {
	text := fmt.Sprintf("Line %d: unknown setting", u.Line)
	if u.Name != "" {
		text += fmt.Sprintf(" %q", u.Name)
	}
	if u.Where != "" {
		text += " in " + u.Where
	}
	switch {
	case u.Name == "":
		return text + ". Check for a missing space after a colon."
	case u.Belongs != "":
		return text + ". It belongs in " + u.Belongs + "."
	case u.Closest != "":
		return text + ". Did you mean " + u.Closest + "?"
	}
	return text + "."
}

// LoadForServing reads a configuration that a gateway is about to apply. Unlike LoadFile it
// refuses a file in which a mistyped name would drop a limit or a protection.
func LoadForServing(path string) (*FileConfig, error) {
	fc, err := LoadFile(path)
	if err != nil {
		return nil, err
	}
	if err := fc.CheckUnknown(); err != nil {
		return nil, err
	}
	return fc, nil
}

// CheckUnknown reports the unknown settings that a gateway must not start with.
func (fc *FileConfig) CheckUnknown() error {
	var refused []UnknownSetting
	for _, u := range fc.Unknown {
		if u.Restricts {
			refused = append(refused, u)
		}
	}
	if len(refused) == 0 {
		return nil
	}
	return &FileError{fmt.Sprintf("config %q has a setting Conduit does not know, so a limit or a protection could be missing. %s Correct the file", fc.ConfigPath, listUnknown(refused))}
}

func listUnknown(all []UnknownSetting) string {
	const most = 5
	var parts []string
	for _, u := range all[:min(len(all), most)] {
		parts = append(parts, u.String())
	}
	if more := len(all) - most; more > 0 {
		parts = append(parts, fmt.Sprintf("There are %d more.", more))
	}
	return strings.Join(parts, " ")
}

// restricting are the parts of a configuration that limit access, spending or who can connect.
var restricting = map[reflect.Type]bool{
	reflect.TypeFor[ListenersConfig]():            true,
	reflect.TypeFor[LocalListenerConfig]():        true,
	reflect.TypeFor[RestrictedListenerConfig]():   true,
	reflect.TypeFor[ControlListenerConfig]():      true,
	reflect.TypeFor[ControlTLSConfig]():           true,
	reflect.TypeFor[CloudflareAccessFileConfig](): true,
	reflect.TypeFor[CORSFileConfig]():             true,
	reflect.TypeFor[ResourcesConfig]():            true,
	reflect.TypeFor[ClientConfig]():               true,
	reflect.TypeFor[PoolControllerConfig]():       true,
}

// everyday are names of restricting settings that could just as well mean something else.
var everyday = []string{"name", "addr", "key", "enabled", "interval", "interactive", "dashboard", "local", "control"}

// restrictions say where each setting that restricts something belongs.
var restrictions = func() map[string]string {
	homes := map[string]string{}
	var visit func(t reflect.Type, where string)
	visit = func(t reflect.Type, where string) {
		switch t.Kind() {
		case reflect.Pointer, reflect.Slice:
			visit(t.Elem(), where)
		case reflect.Map:
			visit(t.Elem(), where+".NAME")
		case reflect.Struct:
			for name, field := range settings(t) {
				home, known := homes[name]
				if restricting[t] && !slices.Contains(everyday, name) &&
					(!known || len(where) < len(home) || len(where) == len(home) && where < home) {
					homes[name] = where
				}
				visit(field, inside(where, name))
			}
		}
	}
	visit(reflect.TypeFor[FileConfig](), "")
	return homes
}()

// settings are the names a section takes, with the type of each one.
func settings(t reflect.Type) map[string]reflect.Type {
	out := make(map[string]reflect.Type, t.NumField())
	for i := range t.NumField() {
		if name, _, _ := strings.Cut(t.Field(i).Tag.Get("yaml"), ","); name != "" && name != "-" {
			out[name] = t.Field(i).Type
		}
	}
	return out
}

func inside(where, name string) string {
	if where == "" {
		return name
	}
	return where + "." + name
}

// unknownSettings lists every name the decoder ignored. Raw has already been decoded.
func unknownSettings(raw []byte) []UnknownSetting {
	var doc yaml.Node
	if yaml.Unmarshal(raw, &doc) != nil || len(doc.Content) == 0 {
		return nil
	}
	s := search{seen: map[visit]bool{}}
	s.in(doc.Content[0], reflect.TypeFor[FileConfig](), "")
	slices.SortStableFunc(s.found, func(a, b UnknownSetting) int { return a.Line - b.Line })
	return s.found
}

type visit struct {
	node *yaml.Node
	as   reflect.Type
}

type search struct {
	found []UnknownSetting
	seen  map[visit]bool // an anchored block can be merged into many places
}

func (s *search) in(node *yaml.Node, t reflect.Type, where string) {
	node = resolved(node)
	for t.Kind() == reflect.Pointer {
		t = t.Elem()
	}
	if s.seen[visit{node, t}] {
		return
	}
	s.seen[visit{node, t}] = true
	switch {
	case node.Kind == yaml.SequenceNode && t.Kind() == reflect.Slice:
		for i, item := range node.Content {
			s.in(item, t.Elem(), fmt.Sprintf("%s[%d]", where, i))
		}
	case node.Kind == yaml.MappingNode && (t.Kind() == reflect.Struct || t.Kind() == reflect.Map):
		known := map[string]reflect.Type{}
		if t.Kind() == reflect.Struct {
			known = settings(t)
		}
		for i := 0; i+1 < len(node.Content); i += 2 {
			key, value := resolved(node.Content[i]), node.Content[i+1]
			switch field, ok := known[key.Value]; {
			case key.ShortTag() == "!!merge":
				merged := []*yaml.Node{value}
				if value.Kind == yaml.SequenceNode {
					merged = value.Content
				}
				for _, m := range merged {
					s.in(m, t, where)
				}
			case ok:
				s.in(value, field, inside(where, key.Value))
			case t.Kind() == reflect.Map:
				s.in(value, t.Elem(), inside(where, shownName(key.Value)))
			default:
				s.found = append(s.found, unknownSetting(key, value, t, known, where))
			}
		}
	}
}

func unknownSetting(key, value *yaml.Node, t reflect.Type, known map[string]reflect.Type, where string) UnknownSetting {
	u := UnknownSetting{Line: key.Line, Where: where, Belongs: restrictions[key.Value], Closest: closestSetting(key.Value, known)}
	if settingName.MatchString(key.Value) {
		u.Name = key.Value
	}
	meant := known[u.Closest]
	for meant != nil && (meant.Kind() == reflect.Pointer || meant.Kind() == reflect.Map) {
		meant = meant.Elem()
	}
	// Saved client limits and today's use are in state_dir, so another one would lose both.
	u.Restricts = restricting[t] || restricting[meant] || u.Closest == "state_dir" || u.Belongs != "" || holdsRestriction(value)
	return u
}

// holdsRestriction finds limits under a name that means nothing, as when the entries of
// clients are not indented. An anchored block is a template that other places merge.
func holdsRestriction(node *yaml.Node) bool {
	if node.Anchor != "" {
		return false
	}
	for i, item := range node.Content {
		if node.Kind == yaml.MappingNode && i%2 == 0 {
			if restrictions[item.Value] != "" {
				return true
			}
		} else if holdsRestriction(item) {
			return true
		}
	}
	return false
}

func resolved(node *yaml.Node) *yaml.Node {
	for node.Kind == yaml.AliasNode {
		node = node.Alias
	}
	return node
}

// settingName is what a mistyped setting looks like. A key pasted in the wrong place does not.
var settingName = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9_.-]{0,39}$`)

func shownName(name string) string {
	if settingName.MatchString(name) {
		return name
	}
	return "NAME"
}

// closestSetting returns the valid name a mistyped one most likely meant, or "". The control
// API writes the same names without underscores.
func closestSetting(name string, known map[string]reflect.Type) string {
	plain := func(s string) string {
		return strings.ToLower(strings.NewReplacer("_", "", "-", "", " ", "", ".", "").Replace(s))
	}
	word, best, distance := plain(name), "", 0
	for option := range known {
		candidate := plain(option)
		d := spelling.Distance(word, candidate)
		if d*3 > max(len(word), len(candidate)) {
			continue
		}
		if best == "" || d < distance || d == distance && option < best {
			best, distance = option, d
		}
	}
	return best
}

// parseProblem says where a file stops making sense. The YAML library's own message can repeat
// values from the file, and its line is often the start of the section that holds the mistake.
func parseProblem(raw []byte, err error) string {
	const fix = "Correct the file"
	var typed *yaml.TypeError
	if !errors.As(err, &typed) {
		if n := firstBadLine(raw, err); n > 0 {
			return fmt.Sprintf("line %d is not valid YAML. Look at that line and the one above it. %s", n, fix)
		}
		return "check YAML syntax and field types. " + fix
	}
	var problems []string
	for _, text := range typed.Errors {
		n := lineIn(text)
		if n == 0 {
			continue
		}
		problem := fmt.Sprintf("line %d has a value of the wrong type", n)
		if strings.Contains(text, " already defined at line ") || strings.Contains(text, " already set in type ") {
			problem = fmt.Sprintf("line %d repeats a setting", n)
		}
		if !slices.Contains(problems, problem) && len(problems) < 5 {
			problems = append(problems, problem)
		}
	}
	if len(problems) == 0 {
		return "check YAML syntax and field types. " + fix
	}
	return strings.Join(problems, ", ") + ". " + fix
}

var lineNumber = regexp.MustCompile(`^(?:yaml: )?line (\d+): `)

func lineIn(text string) int {
	if m := lineNumber.FindStringSubmatch(text); m != nil {
		n, _ := strconv.Atoi(m[1])
		return n
	}
	return 0
}

// firstBadLine is the line after the longest beginning of the file that is still valid.
func firstBadLine(raw []byte, err error) int {
	const most = 64 << 10 // beyond this, trying every beginning takes too long
	valid := func(text []byte) bool { var doc yaml.Node; return yaml.Unmarshal(text, &doc) == nil }
	if len(raw) > most || valid(raw) {
		return lineIn(err.Error())
	}
	for end := len(raw); end > 0; {
		end = bytes.LastIndexByte(raw[:end-1], '\n') + 1
		if valid(raw[:end]) {
			return bytes.Count(raw[:end], []byte("\n")) + 1
		}
	}
	return 1
}
