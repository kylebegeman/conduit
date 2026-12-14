// Package alerts evaluates opt-in rules from cached operational data. Its
// configuration, incident state and pending deliveries commit together.
package alerts

import (
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"
)

var (
	ErrRevision = errors.New("Alert settings changed. Reload the latest settings and try again.")
	ErrStorage  = errors.New("Could not save alerts. Check the state directory and available space.")
	ErrRate     = errors.New("Wait ten seconds before testing this destination again.")
	validID     = regexp.MustCompile("^[a-zA-Z0-9_-]{1,64}$")
)

const (
	historyLimit = 256
	maxIncidents = 2048
	maxStateSize = 16 << 20
)

// Webhook is accepted only on local writes and stored in private state. Never
// serialize it into a response, even to the listener that supplied it.
type Webhook struct {
	ID     string `json:"id"`
	Name   string `json:"name"`
	URL    string `json:"url"`
	Secret string `json:"secret"`
}
type Config struct {
	Revision string    `json:"revision"`
	Rules    []Rule    `json:"rules"`
	Webhooks []Webhook `json:"webhooks"`
}
type Destination struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	Host string `json:"host"`
}
type Delivery struct {
	Destination   string     `json:"destination"`
	WebhookID     string     `json:"webhookId,omitempty"`
	Status        string     `json:"status"`
	Attempts      int        `json:"attempts"`
	HTTPStatus    int        `json:"httpStatus,omitempty"`
	NextAttemptAt *time.Time `json:"nextAttemptAt,omitempty"`
}
type Event struct {
	IncidentID string     `json:"incidentId,omitempty"`
	ID         string     `json:"id"`
	At         time.Time  `json:"at"`
	RuleID     string     `json:"ruleId"`
	Name       string     `json:"name"`
	Kind       string     `json:"kind"`
	Phase      string     `json:"phase"`
	Provider   string     `json:"provider"`
	Account    string     `json:"account"`
	Value      *float64   `json:"value,omitempty"`
	Threshold  float64    `json:"threshold"`
	Deliveries []Delivery `json:"deliveries"`
}
type View struct {
	TimeZone         string        `json:"timeZone"`
	Revision         string        `json:"revision"`
	Rules            []Rule        `json:"rules"`
	Webhooks         []Destination `json:"webhooks"`
	Active           []Event       `json:"active"`
	History          []Event       `json:"history"`
	DesktopAvailable bool          `json:"desktopAvailable"`
	CanEdit          bool          `json:"canEdit"`
	Simulated        bool          `json:"simulated"`
}

type incident struct {
	Event  Event `json:"event"`
	Active bool  `json:"active"`
}

type state struct {
	Version int `json:"version"`
	Config
	Incidents map[string]incident `json:"incidents"`
	History   []Event             `json:"history"`
}

type Manager struct {
	transport http.RoundTripper
	mu        sync.Mutex
	state     state
	path      string
	demo      bool
	wake      chan struct{}
	changed   chan struct{}
}

// NewDemo never opens the real state file or delivers events.
func NewDemo() *Manager {
	m := newManager()
	m.demo = true
	return m
}

func newManager() *Manager {
	return &Manager{
		state: state{Version: 1, Config: Config{Revision: rand.Text(), Rules: []Rule{}, Webhooks: []Webhook{}}, Incidents: map[string]incident{}, History: []Event{}},
		wake:  make(chan struct{}, 1), changed: make(chan struct{}, 1),
	}
}

func Open(dir string) (*Manager, error) {
	m := newManager()
	if dir == "" {
		return nil, ErrStorage
	}
	m.path = filepath.Join(dir, "state", "alerts.json")
	info, err := os.Lstat(m.path)
	if errors.Is(err, os.ErrNotExist) {
		return m, nil
	}
	if err != nil || !info.Mode().IsRegular() || (runtime.GOOS != "windows" && info.Mode().Perm()&0077 != 0) || info.Size() > maxStateSize {
		return nil, ErrStorage
	}
	buf, err := os.ReadFile(m.path)
	var s state
	if err != nil || json.Unmarshal(buf, &s) != nil || !s.valid() {
		return nil, ErrStorage
	}
	m.state = s
	return m, nil
}

// Fail closed on corrupt saved work. A missing destination must never
// turn an outbound attempt into a local notification or an endless retry.
func (s *state) valid() bool {
	if s.Version != 1 || s.Revision == "" || s.Incidents == nil || s.History == nil ||
		len(s.Incidents) > maxIncidents || len(s.History) > historyLimit || normalize(&s.Config, nil) != nil {
		return false
	}
	ids := make(map[string]bool, len(s.History))
	for _, e := range s.History {
		if !validID.MatchString(e.ID) || ids[e.ID] || e.At.IsZero() || len(e.Deliveries) > 13 {
			return false
		}
		ids[e.ID] = true
		seen := map[string]bool{}
		for _, d := range e.Deliveries {
			if seen[d.WebhookID] || d.Attempts < 0 || d.Attempts > 4 {
				return false
			}
			seen[d.WebhookID] = true
			if !d.pending() {
				continue
			}
			if d.Attempts >= 4 || (d.WebhookID != "" && findHook(s.Webhooks, d.WebhookID).ID == "") {
				return false
			}
			if d.WebhookID == "" && (d.Destination != "Desktop" || desktopMessage(e) == "") {
				return false
			}
		}
	}
	return true
}

func desktopAvailable() bool { return runtime.GOOS == "darwin" || runtime.GOOS == "linux" }

func (m *Manager) Count() int {
	if m == nil {
		return 0
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	n := 0
	for _, i := range m.state.Incidents {
		if i.Active && i.Event.Kind != "reset_confirmed" {
			n++
		}
	}
	return n
}

// State is copy-on-write. Neither a slow HTTP reader nor a delivery holds the
// manager lock after taking a snapshot.
func (m *Manager) View(canEdit bool) View {
	m.mu.Lock()
	s := m.state
	m.mu.Unlock()
	zone, _ := time.Now().Zone()
	v := View{
		Revision: s.Revision, Rules: s.Rules, Webhooks: []Destination{}, Active: []Event{}, History: s.History,
		DesktopAvailable: m.demo || desktopAvailable(), CanEdit: canEdit, Simulated: m.demo, TimeZone: zone,
	}
	for _, h := range s.Webhooks {
		u, _ := url.Parse(h.URL)
		v.Webhooks = append(v.Webhooks, Destination{h.ID, h.Name, u.Host})
	}
	for _, i := range s.Incidents {
		if i.Active && i.Event.Kind != "reset_confirmed" {
			v.Active = append(v.Active, i.Event)
		}
	}
	slices.SortFunc(v.Active, func(a, b Event) int {
		if n := b.At.Compare(a.At); n != 0 {
			return n
		}
		return strings.Compare(a.ID, b.ID)
	})
	return v
}

func validName(s string) bool {
	return s != "" && utf8.RuneCountInString(s) <= 80 && strings.IndexFunc(s, unicode.IsControl) < 0
}

func findHook(hooks []Webhook, id string) Webhook {
	for _, h := range hooks {
		if h.ID == id {
			return h
		}
	}
	return Webhook{}
}

func normalize(c *Config, previous []Webhook) error {
	if c.Rules == nil || c.Webhooks == nil || len(c.Rules) > 64 || len(c.Webhooks) > 12 {
		return errors.New("Supply the complete list of up to 64 rules and 12 webhooks.")
	}
	hooks := map[string]bool{}
	for i := range c.Webhooks {
		h := &c.Webhooks[i]
		h.Name = strings.TrimSpace(h.Name)
		if !validID.MatchString(h.ID) || hooks[h.ID] || !validName(h.Name) {
			return errors.New("Webhooks need unique IDs and names of 1 to 80 characters.")
		}
		hooks[h.ID] = true
		old := findHook(previous, h.ID)
		if h.URL == "" {
			h.URL = old.URL
		}
		if h.Secret == "" && h.URL == old.URL {
			h.Secret = old.Secret
		}
		if len(h.URL) > 4096 || validateWebhookURL(h.URL) != nil {
			return errors.New("Use a public HTTPS webhook URL without a user, password or fragment.")
		}
		if len(h.Secret) < 16 || len(h.Secret) > 256 || strings.TrimSpace(h.Secret) != h.Secret || strings.IndexFunc(h.Secret, unicode.IsControl) >= 0 {
			return errors.New("New or changed URLs require a signing secret of 16 to 256 bytes without surrounding spaces.")
		}
	}
	ids := map[string]bool{}
	for i := range c.Rules {
		r := &c.Rules[i]
		r.Name = strings.TrimSpace(r.Name)
		if !validID.MatchString(r.ID) || ids[r.ID] || !validName(r.Name) {
			return errors.New("Rules need unique IDs and names of 1 to 80 characters.")
		}
		ids[r.ID] = true
		if len(r.Account) > 512 || strings.IndexFunc(r.Account, unicode.IsControl) >= 0 || r.CooldownMinutes < 0 || r.CooldownMinutes > 10080 {
			return errors.New("Check the account and use a cooldown between 0 and 10,080 minutes.")
		}
		if err := validateCondition(*r); err != nil {
			return fmt.Errorf("Rule %d: %w", i+1, err)
		}
		if r.QuietStart != "" || r.QuietEnd != "" {
			if !clockTime(r.QuietStart) || !clockTime(r.QuietEnd) || r.QuietStart == r.QuietEnd {
				return errors.New("Choose different start and end times for quiet hours, in HH:MM format.")
			}
		}
		if r.Kind == "reset_confirmed" {
			r.Recovery = false
		}
		used := map[string]bool{}
		for _, id := range r.Webhooks {
			if !hooks[id] || used[id] {
				return errors.New("Select each webhook once and remove it from all rules before deleting it.")
			}
			used[id] = true
		}
		if r.Webhooks == nil {
			r.Webhooks = []string{}
		}
	}
	return nil
}

func signal(ch chan struct{}) {
	select {
	case ch <- struct{}{}:
	default:
	}
}

func (m *Manager) Save(c Config) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if c.Revision != m.state.Revision {
		return ErrRevision
	}
	// Do not fill retained credentials into the request or retain caller slices.
	c.Webhooks = slices.Clone(c.Webhooks)
	c.Rules = slices.Clone(c.Rules)
	for i := range c.Rules {
		c.Rules[i].Webhooks = slices.Clone(c.Rules[i].Webhooks)
	}
	if err := normalize(&c, m.state.Webhooks); err != nil {
		return err
	}
	next := m.state.clone()
	next.replaceConfig(c)
	next.Revision = rand.Text()
	if err := m.commit(next); err != nil {
		return err
	}
	signal(m.changed)
	return nil
}

func (m *Manager) Test(revision, id string, now time.Time) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if revision != m.state.Revision {
		return ErrRevision
	}
	if id == "" || findHook(m.state.Webhooks, id).ID == "" {
		return errors.New("Choose a saved webhook to test.")
	}
	for _, e := range m.state.History {
		if e.Phase == "test" && now.Sub(e.At) < 10*time.Second && len(e.Deliveries) == 1 && e.Deliveries[0].WebhookID == id {
			return ErrRate
		}
	}
	next := m.state.clone()
	next.record(Rule{Name: "Webhook test", Kind: "test", Webhooks: []string{id}}, Observation{}, "test", now, m.demo)
	if err := m.commit(next); err != nil {
		return err
	}
	signal(m.wake)
	return nil
}

func (s state) clone() state {
	s.Incidents = maps.Clone(s.Incidents)
	s.History = slices.Clone(s.History)
	return s
}

// Publish a change only after it is durable. Keep the previous file intact on
// failure and never put endpoint paths or signing keys in error messages.
func (m *Manager) commit(next state) error {
	if !m.demo {
		data, err := json.Marshal(next)
		if err != nil || len(data) > maxStateSize || savePrivate(m.path, data) != nil {
			return ErrStorage
		}
	}
	m.state = next
	return nil
}

func savePrivate(path string, data []byte) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0700); err != nil {
		return err
	}
	f, err := os.CreateTemp(dir, ".alerts-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	if _, err = f.Write(data); err == nil {
		err = f.Sync()
	}
	if closeErr := f.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return err
	}
	return os.Rename(f.Name(), path)
}
