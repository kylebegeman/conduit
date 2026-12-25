package main

import (
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"net"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"sync"
	"time"

	"github.com/kylebegeman/conduit/internal/config"
)

// Reaching the running server, and saying what went wrong when that fails. Only
// a bare origin is ever printed: a configured address can carry a password or a
// private path.

func bareOrigin(raw string) string {
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" {
		return "the configured address"
	}
	return u.Scheme + "://" + u.Host
}

func loopback(host string) bool {
	ip := net.ParseIP(host)
	return host == "localhost" || ip != nil && ip.IsLoopback()
}

// connectionError replaces a transport error, which contains the full URL.
func connectionError(target *url.URL, err error, timeout time.Duration) error {
	origin := bareOrigin(target.String())
	var certificate *tls.CertificateVerificationError
	var network *net.OpError
	switch {
	case errors.Is(err, context.DeadlineExceeded):
		return fmt.Errorf("Conduit did not answer at %s within %s. Run conduit doctor", origin, timeout)
	case errors.As(err, &certificate):
		return fmt.Errorf("the certificate at %s is not trusted, so nothing was sent. Check the tls settings in config.yaml", origin)
	case errors.As(err, &network) && network.Op == "dial" && loopback(target.Hostname()):
		return fmt.Errorf("Conduit is not answering at %s. Start it with conduit serve, or run conduit doctor", origin)
	case errors.As(err, &network) && network.Op == "dial":
		return fmt.Errorf("Conduit is not answering at %s. Start it on that computer", origin)
	}
	return fmt.Errorf("the connection to %s failed. Check that address and its tls settings in config.yaml", origin)
}

// controlGET reads one control endpoint. base may include a private path.
func controlGET(base, path string) ([]byte, error) {
	raw, status, err := httpGET(base+path, 5*time.Second)
	if err != nil {
		return nil, err
	}
	if status == 404 && answersJSON(base+"/healthz") {
		return nil, fmt.Errorf("%s is the gateway address, for tools. This command needs the dashboard address, normally http://127.0.0.1:8318. Correct CONDUIT_CONTROL_URL or --control", bareOrigin(base))
	}
	if status < 200 || status >= 300 {
		return nil, fmt.Errorf("%s answered %s", bareOrigin(base), extractAPIError(raw))
	}
	if !json.Valid(raw) {
		// The dashboard answers a path it does not know with its page.
		if answersJSON(base + "/api/v1/health") {
			return nil, fmt.Errorf("the Conduit running at %s is older than this command and does not know it. Restart it in its own window, or with conduit service restart", bareOrigin(base))
		}
		return nil, fmt.Errorf("%s answered, but not as Conduit. This command needs the dashboard address, normally http://127.0.0.1:8318", bareOrigin(base))
	}
	return raw, nil
}

func mustGET(base, path string) []byte {
	raw, err := controlGET(base, path)
	if err != nil {
		fatalf("%v", err)
	}
	return raw
}

// notModels explains a model list that is not one. The dashboard answers any
// path with its page, so a swapped port looks like success until it is read.
func notModels(base string) error {
	if answersJSON(base + "/api/v1/health") {
		return fmt.Errorf("%s is the dashboard address. Tools use the gateway, normally http://127.0.0.1:8317. Correct CONDUIT_URL or --gateway", bareOrigin(base))
	}
	return fmt.Errorf("%s answered, but not with a list of models. The gateway is normally http://127.0.0.1:8317", bareOrigin(base))
}

func answersJSON(target string) bool {
	raw, status, err := httpGET(target, 2*time.Second)
	return err == nil && status == 200 && json.Valid(raw)
}

// describe gives a command a --help that says what it is for.
func describe(fs *flag.FlagSet, usage string, lines ...string) {
	fs.Usage = func() {
		fmt.Fprintf(fs.Output(), "Usage: %s\n%s\n\n", usage, asTyped(strings.Join(lines, "\n")))
		fs.PrintDefaults()
	}
}

// doctorTargets are the addresses doctor checks. CONDUIT_URL and CONDUIT_CONTROL_URL win over
// the usual config file, as they do for every other command. A file that was named with
// --config wins over both. Either way a report is never about another Conduit.
func doctorTargets(fc *config.FileConfig, named bool) (gateway, control string) {
	gateway, control = "http://127.0.0.1:8317", "http://127.0.0.1:8318"
	if fc != nil {
		gateway = "http://" + dialAddress(fc.Listeners.Local.Addr)
		if ctrl := fc.Listeners.Control; ctrl.Addr != "" {
			control = "http://" + dialAddress(ctrl.Addr)
			if ctrl.TLS != nil {
				control = "https://" + dialAddress(ctrl.Addr)
			}
		}
	}
	if named && fc != nil {
		return gateway, control
	}
	if env := strings.TrimSpace(os.Getenv("CONDUIT_URL")); env != "" {
		gateway = strings.TrimRight(env, "/")
	}
	if env := strings.TrimSpace(os.Getenv("CONDUIT_CONTROL_URL")); env != "" {
		control = strings.TrimRight(env, "/")
	}
	return gateway, control
}

// runCommand is how a person on this computer starts this very program: by name when their
// PATH leads to it, and by its full path otherwise. The dashboard puts it in what it asks
// people to paste.
func runCommand() string {
	self, err := os.Executable()
	if err != nil {
		return "conduit"
	}
	if startsWith("conduit", self) {
		return "conduit"
	}
	return self
}

// startsWith reports whether typing word here starts the program at path.
func startsWith(word, path string) bool {
	found, err := exec.LookPath(word)
	if err != nil {
		return false
	}
	a, errA := os.Stat(found)
	b, errB := os.Stat(path)
	return errA == nil && errB == nil && os.SameFile(a, b)
}

// programName is what this person can type to run a command they are told about. Most
// people run ./conduit from the folder they unpacked. Tests replace it, because they run
// this program under another name.
var programName = sync.OnceValue(func() string { return typedProgram(runCommand(), os.Args[0]) })

func typedProgram(command, typed string) string {
	if command != "conduit" && startsWith(typed, command) {
		command = typed
	}
	return programWord(command)
}

func programWord(path string) string {
	if slashed := filepath.ToSlash(path); runtime.GOOS == "windows" && shellWord(slashed) == slashed {
		return path // PowerShell and cmd take a plain path as it is
	}
	return shellWord(path)
}

var suggestedCommand = regexp.MustCompile("(^|[\\s(`])conduit (" + strings.Join(commandNames, "|") + `)($|[^\w/-])`)

// asTyped rewrites the commands a text suggests, so they run when they are pasted. It is for
// text a person reads in a terminal: JSON, logs and usage lines keep the plain name.
func asTyped(text string) string {
	name := programName()
	if name == "conduit" {
		return text
	}
	lines := strings.Split(text, "\n")
	for i, line := range lines {
		if !strings.HasPrefix(line, "usage:") {
			lines[i] = suggestedCommand.ReplaceAllString(line, "${1}"+strings.ReplaceAll(name, "$", "$$")+" ${2}${3}")
		}
	}
	return strings.Join(lines, "\n")
}
