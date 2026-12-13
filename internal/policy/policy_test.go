package policy

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/kylebegeman/conduit/internal/config"
)

func TestClientAuthIsolationAllowlistPinningAndInteractiveSlots(t *testing.T) {
	dir := t.TempDir()
	now := time.Date(2026, 12, 11, 23, 59, 0, 0, time.UTC)
	appModels := []string{"gpt-6.2-sol", "gemini-4-neon-xhigh"}

	fc := &config.FileConfig{
		Version:  1,
		StateDir: dir,
		Listeners: config.ListenersConfig{
			Local: config.LocalListenerConfig{Addr: "127.0.0.1:8317"},
		},
		Upstreams: map[string]config.UpstreamConfig{
			"cliproxy": {Kind: "cliproxyapi", URL: "http://127.0.0.1:8316"},
		},
		Resources: config.ResourcesConfig{
			MaxConcurrent:       3,
			InteractiveReserved: 2, // only 1 slot available to non-interactive clients
		},
		Clients: map[string]config.ClientConfig{
			"personal": {
				Key:             "personal-secret-key",
				Interactive:     true,
				AllowWebSockets: true,
			},
			"app": {
				Key:                  "app-secret-key",
				Interactive:          false,
				AllowWebSockets:      false,
				Routes:               []string{"models", "responses", "chat"},
				AllowedModels:        &appModels,
				ForbidModelSubstring: []string{"claude", "anthropic"},
				ProviderPins: map[string]string{
					"gpt-*":    "switchboard-office-codex/",
					"gemini-*": "switchboard-app-antigravity/",
				},
				RequestsPerDay:   2,
				TokensPerDay:     1000,
				CanonicalizeJSON: true,
			},
		},
	}
	fc.ApplyDefaults()

	mgr, err := NewManager(context.Background(), fc, func() time.Time { return now })
	if err != nil {
		t.Fatalf("NewManager: %v", err)
	}

	app, ok := mgr.Authenticate("app-secret-key")
	if !ok || app.Name != "app" {
		t.Fatalf("app auth failed")
	}
	if _, ok := mgr.Authenticate("wrong-key"); ok {
		t.Fatal("wrong key should fail auth")
	}

	// Forbidden model substring rejected
	if _, _, rErr := app.ProcessJSONBody([]byte(`{"model":"claude-opus-5-5"}`), "chat"); rErr == nil || rErr.HTTPStatus != 403 {
		t.Fatalf("expected 403 for claude model, got %+v", rErr)
	}

	// Routing override field rejected
	if _, _, rErr := app.ProcessJSONBody([]byte(`{"model":"gpt-6.2-sol","fallbacks":["claude-sonnet"]}`), "chat"); rErr == nil || rErr.HTTPStatus != 403 {
		t.Fatalf("expected 403 for routing override, got %+v", rErr)
	}

	// Allowed model rewritten with provider pin and canonical JSON
	body, pubModel, rErr := app.ProcessJSONBody([]byte(`{"model":"gpt-6.2-sol","input":"hi"}`), "responses")
	if rErr != nil {
		t.Fatalf("unexpected refusal: %+v", rErr)
	}
	if pubModel != "gpt-6.2-sol" {
		t.Fatalf("publicModel = %q", pubModel)
	}
	var parsed map[string]any
	_ = json.Unmarshal(body, &parsed)
	if parsed["model"] != "switchboard-office-codex/gpt-6.2-sol" {
		t.Fatalf("pinned model = %v", parsed["model"])
	}

	// Interactive slot reservation: app gets 1 slot, second app request is refused
	lease1, rErr := mgr.Admit(app, 400)
	if rErr != nil {
		t.Fatalf("first app admit failed: %+v", rErr)
	}
	if _, rErr := mgr.Admit(app, 400); rErr == nil || rErr.Reason != "concurrency" {
		t.Fatalf("second non-interactive admit should hit reserved interactive slots, got %+v", rErr)
	}

	// Personal interactive client CAN use reserved slots
	personal, _ := mgr.Authenticate("personal-secret-key")
	pLease, rErr := mgr.Admit(personal, 0)
	if rErr != nil {
		t.Fatalf("interactive client should be admitted into reserved slot: %+v", rErr)
	}
	pLease.Settle(nil, true)

	// Settle app with actual tokens (150 < 400 reserved -> refund 250)
	actual := int64(150)
	lease1.Settle(&actual, true)

	// Second request (2/2 daily requests) succeeds; third hits daily request budget
	lease2, rErr := mgr.Admit(app, 400)
	if rErr != nil {
		t.Fatalf("second sequential app admit failed: %+v", rErr)
	}
	// Simulate failure -> conservative 400 tokens retained
	lease2.Settle(nil, false)

	if _, rErr := mgr.Admit(app, 100); rErr == nil || rErr.Reason != "requests" {
		t.Fatalf("expected daily request budget refusal, got %+v", rErr)
	}

	_, rev, ledger := mgr.Snapshot()
	if ledger.Clients["app"].Tokens != 550 {
		t.Fatalf("app tokens = %d, want 550 (150 actual + 400 conservative)", ledger.Clients["app"].Tokens)
	}

	// UTC midnight rollover resets daily counters
	now = now.Add(2 * time.Minute)
	lease3, rErr := mgr.Admit(app, 100)
	if rErr != nil {
		t.Fatalf("post-midnight admit failed: %+v", rErr)
	}
	lease3.Settle(&actual, true)

	// Revision-checked policy update rejects stale revision
	pols, _, _ := mgr.Snapshot()
	if _, err := mgr.ApplyMutablePolicies(pols, "stale-rev"); err == nil || !strings.Contains(err.Error(), "conflict") {
		t.Fatalf("expected revision conflict, got %v", err)
	}
	pols.Clients["app"] = MutableClientPolicy{
		AllowedModels:  &appModels,
		Credits:        "preserve",
		RequestsPerDay: 500,
	}
	newRev, err := mgr.ApplyMutablePolicies(pols, rev)
	if err != nil || newRev == rev {
		t.Fatalf("ApplyMutablePolicies: rev=%q err=%v", newRev, err)
	}
}

func TestAllowedModelsClearSurvivesRestartAndDefaultClientRaceSafety(t *testing.T) {
	dir := t.TempDir()
	initial := []string{"gpt-6.2-sol"}
	fc := &config.FileConfig{
		Version:  1,
		StateDir: dir,
		Listeners: config.ListenersConfig{
			Local: config.LocalListenerConfig{Addr: "127.0.0.1:8317", DefaultClient: "personal"},
		},
		Upstreams: map[string]config.UpstreamConfig{
			"cliproxy": {Kind: "cliproxyapi", URL: "http://127.0.0.1:8316"},
		},
		Clients: map[string]config.ClientConfig{
			"personal": {
				Key:              "personal-key",
				Interactive:      true,
				AllowedModels:    &initial,
				MaxOutputTokens:  1024,
				CanonicalizeJSON: true,
			},
		},
	}
	fc.ApplyDefaults()

	mgr1, err := NewManager(context.Background(), fc, nil)
	if err != nil {
		t.Fatal(err)
	}

	// Verify 64-bit integer precision and legacy max_tokens capping in ProcessJSONBody
	def := mgr1.DefaultClient()
	canon, _, rErr := def.ProcessJSONBody([]byte(`{"model":"gpt-6.2-sol","seed":9007199254740993,"max_tokens":5000}`), "chat")
	if rErr != nil {
		t.Fatalf("ProcessJSONBody: %+v", rErr)
	}
	if !strings.Contains(string(canon), "9007199254740993") {
		t.Fatalf("64-bit integer corrupted during canonicalization: %s", canon)
	}
	if !strings.Contains(string(canon), `"max_tokens":1024`) || !strings.Contains(string(canon), `"max_completion_tokens":1024`) {
		t.Fatalf("expected chat max_tokens and max_completion_tokens capped at 1024: %s", canon)
	}

	// Clear allowedModels to nil (full catalog) and verify it survives restart
	pols, rev, _ := mgr1.Snapshot()
	p := pols.Clients["personal"]
	p.AllowedModels = nil
	pols.Clients["personal"] = p
	if _, err := mgr1.ApplyMutablePolicies(pols, rev); err != nil {
		t.Fatalf("ApplyMutablePolicies clear allowlist: %v", err)
	}

	// Race test: concurrent DefaultClient reads and ApplyMutablePolicies writes
	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		for i := 0; i < 40; i++ {
			cl := mgr1.DefaultClient()
			if cl != nil {
				_, _ = cl.ValidateModel("gpt-6.2-sol")
				_ = cl.Credits
			}
		}
	}()
	go func() {
		defer wg.Done()
		for i := 0; i < 20; i++ {
			cur, r, _ := mgr1.Snapshot()
			cp := cur.Clients["personal"]
			if i%2 == 0 {
				cp.Credits = "preserve"
			} else {
				cp.Credits = "inherit"
			}
			cur.Clients["personal"] = cp
			_, _ = mgr1.ApplyMutablePolicies(cur, r)
		}
	}()
	wg.Wait()

	// Restart Manager and confirm cleared allowedModels (nil) was NOT reverted to config.yaml list
	mgr2, err := NewManager(context.Background(), fc, nil)
	if err != nil {
		t.Fatal(err)
	}
	if cl := mgr2.DefaultClient(); cl == nil || cl.AllowedModels != nil {
		t.Fatalf("expected cleared allowedModels=nil to survive restart, got %+v", cl)
	}
}

func TestProcessJSONBodyShallowParityAndEdgeCases(t *testing.T) {
	allowed := []string{"gpt-6.2-sol", "claude-sonnet-4-6"}
	cl := &Client{
		Name:                 "shallow-client",
		AllowedModels:        &allowed,
		ForbidModelSubstring: []string{"forbidden"},
		ProviderPins:         map[string]string{"gpt-*": "codex/"},
		MaxOutputTokens:      1024,
		StrictRoutingFields:  true,
		CanonicalizeJSON:     false,
	}
	cl.compile()

	// 1. Provider pin + capping legacy max_tokens + appending max_completion_tokens + preserving 64-bit int
	out, pub, rErr := cl.ProcessJSONBody([]byte(`{"model":"gpt-6.2-sol","seed":9007199254740993,"max_tokens":5000}`), "chat")
	if rErr != nil || pub != "gpt-6.2-sol" {
		t.Fatalf("chat splice: pub=%q err=%v", pub, rErr)
	}
	if !strings.Contains(string(out), "9007199254740993") {
		t.Fatalf("64-bit integer lost: %s", out)
	}
	var parsed map[string]any
	if err := json.Unmarshal(out, &parsed); err != nil {
		t.Fatalf("invalid spliced JSON: %v: %s", err, out)
	}
	if parsed["model"] != "codex/gpt-6.2-sol" || parsed["max_tokens"] != float64(1024) || parsed["max_completion_tokens"] != float64(1024) {
		t.Fatalf("unexpected spliced chat fields: %+v", parsed)
	}

	// 2. Unmutated messages request returns original bytes intact
	raw := []byte(`{"model":"claude-sonnet-4-6","max_tokens":512,"messages":[{"role":"user","content":"hi"}]}`)
	out, pub, rErr = cl.ProcessJSONBody(raw, "messages")
	if rErr != nil || pub != "claude-sonnet-4-6" || string(out) != string(raw) {
		t.Fatalf("unmutated messages: pub=%q err=%v out=%s", pub, rErr, out)
	}

	// 3. Duplicate model keys fall back safely and enforce policy
	if _, _, rErr := cl.ProcessJSONBody([]byte(`{"model":"gpt-6.2-sol","model":"forbidden-model"}`), "chat"); rErr == nil || rErr.HTTPStatus != 403 {
		t.Fatalf("expected 403 for duplicate forbidden model, got %+v", rErr)
	}

	// 4. Routing override rejected
	if _, _, rErr := cl.ProcessJSONBody([]byte(`{"model":"gpt-6.2-sol","provider":"openai"}`), "chat"); rErr == nil || rErr.HTTPStatus != 403 {
		t.Fatalf("expected 403 for routing override, got %+v", rErr)
	}

	// 5. Invalid JSON, null, and array rejected with 400
	for _, bad := range []string{`not-json`, `null`, `[1,2,3]`, `{"model":"gpt-6.2-sol"`} {
		if _, _, rErr := cl.ProcessJSONBody([]byte(bad), "chat"); rErr == nil || rErr.HTTPStatus != 400 {
			t.Fatalf("expected 400 for %q, got %+v", bad, rErr)
		}
	}

	// 6. Empty object with max_output_tokens appended (no allowlist)
	clOpen := &Client{Name: "open", MaxOutputTokens: 256}
	out, _, rErr = clOpen.ProcessJSONBody([]byte(`{}`), "responses")
	if rErr != nil || string(out) != `{"max_output_tokens":256}` {
		t.Fatalf("empty object append: out=%s err=%v", out, rErr)
	}

	// 7. SanitizeDevice parity
	for rawDev, want := range map[string]string{
		" MacBook-Pro ":         "macbook-pro",
		"-leading-dash":         "",
		"bad_underscore":        "",
		strings.Repeat("a", 63): strings.Repeat("a", 63),
		strings.Repeat("a", 64): "",
		"":                      "",
		"node01":                "node01",
	} {
		if got := SanitizeDevice(rawDev); got != want {
			t.Errorf("SanitizeDevice(%q) = %q, want %q", rawDev, got, want)
		}
	}
}

func TestLedgerGroupCommitDurabilityAndCrashRecovery(t *testing.T) {
	dir := t.TempDir()
	now := time.Date(2026, 12, 11, 14, 0, 0, 0, time.UTC)
	fc := &config.FileConfig{
		Version:  1,
		StateDir: dir,
		Listeners: config.ListenersConfig{
			Local: config.LocalListenerConfig{Addr: "127.0.0.1:8317"},
		},
		Upstreams: map[string]config.UpstreamConfig{
			"cliproxy": {Kind: "cliproxyapi", URL: "http://127.0.0.1:8316"},
		},
		Clients: map[string]config.ClientConfig{
			"worker": {
				Key:            "worker-key",
				RequestsPerDay: 1000,
				TokensPerDay:   1_000_000,
			},
		},
	}
	fc.ApplyDefaults()

	mgr, err := NewManager(context.Background(), fc, func() time.Time { return now })
	if err != nil {
		t.Fatal(err)
	}
	cl, ok := mgr.Authenticate("worker-key")
	if !ok {
		t.Fatal("auth failed")
	}

	// Run 32 concurrent Admit+Settle calls plus 3 unsettled leases simulating an in-flight crash.
	var wg sync.WaitGroup
	for i := 0; i < 32; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			lease, rErr := mgr.Admit(cl, 200)
			if rErr != nil {
				t.Errorf("admit: %v", rErr)
				return
			}
			actual := int64(100)
			lease.Settle(&actual, true)
		}()
	}
	wg.Wait()

	for i := 0; i < 3; i++ {
		if _, rErr := mgr.Admit(cl, 500); rErr != nil {
			t.Fatalf("unsettled admit %d: %v", i, rErr)
		}
	}

	// Restart Manager from same StateDir without settling those 3 leases -> crash recovery!
	mgr2, err := NewManager(context.Background(), fc, func() time.Time { return now.Add(time.Minute) })
	if err != nil {
		t.Fatal(err)
	}
	_, _, ledger := mgr2.Snapshot()
	if ledger.RecoveredReservations != 3 {
		t.Fatalf("RecoveredReservations = %d, want 3", ledger.RecoveredReservations)
	}
	got := ledger.Clients["worker"]
	if got.Requests != 35 || got.Active != 0 || got.ReservedTokens != 0 || got.Tokens != 32*100+3*500 {
		t.Fatalf("recovered worker counter = %+v, want requests=35 active=0 reserved=0 tokens=%d", got, 32*100+3*500)
	}

	// Simulate truncated journal tail + stale journal left behind after Flush() checkpoint.
	cl2, _ := mgr2.Authenticate("worker-key")
	l, rErr := mgr2.Admit(cl2, 300)
	if rErr != nil {
		t.Fatal(rErr)
	}
	actual2 := int64(125)
	l.Settle(&actual2, true)
	jPath := filepath.Join(dir, "state", "ledger.journal")
	staleJournal, err := os.ReadFile(jPath)
	if err != nil {
		t.Fatalf("read journal: %v", err)
	}
	// Append a truncated partial JSON line (simulated power loss mid-write) and verify reload ignores it.
	if err := os.WriteFile(jPath, append(staleJournal, []byte(`{"version":1,"day":"2026-12-11","cli`)...), 0o600); err != nil {
		t.Fatal(err)
	}
	mgr3, err := NewManager(context.Background(), fc, func() time.Time { return now.Add(2 * time.Minute) })
	if err != nil {
		t.Fatal(err)
	}
	_, _, l3 := mgr3.Snapshot()
	if l3.Clients["worker"].Requests != 36 || l3.Clients["worker"].Tokens != 32*100+3*500+125 {
		t.Fatalf("after truncated journal reload: %+v", l3.Clients["worker"])
	}

	// Flush checkpoints ledger.json with a higher Seq and removes ledger.journal.
	// Even if a stale older journal file remained on disk, newer ledger.json wins by Seq.
	cl3, _ := mgr3.Authenticate("worker-key")
	l4, _ := mgr3.Admit(cl3, 200)
	actual4 := int64(75)
	l4.Settle(&actual4, true)
	mgr3.Flush()
	if _, err := os.Stat(jPath); !os.IsNotExist(err) {
		t.Fatalf("expected Flush() to remove ledger.journal, err=%v", err)
	}
	if err := os.WriteFile(jPath, staleJournal, 0o600); err != nil {
		t.Fatal(err)
	}
	mgr4, err := NewManager(context.Background(), fc, func() time.Time { return now.Add(3 * time.Minute) })
	if err != nil {
		t.Fatal(err)
	}
	_, _, ledger4 := mgr4.Snapshot()
	if ledger4.Clients["worker"].Requests != 37 || ledger4.Clients["worker"].Tokens != 32*100+3*500+125+75 {
		t.Fatalf("newer checkpoint did not beat stale journal: %+v", ledger4.Clients["worker"])
	}
}

func TestProcessJSONBodyCanonicalParity(t *testing.T) {
	allowed := []string{"gpt-6.2-sol", "claude-opus-4-6"}
	cl := &Client{
		Name:                "app",
		AllowedModels:       &allowed,
		ProviderPins:        map[string]string{"gpt-*": "office-codex/"},
		MaxOutputTokens:     2048,
		StrictRoutingFields: true,
		CanonicalizeJSON:    true,
	}
	cl.compile()

	cases := []struct {
		name  string
		route string
		body  string
	}{
		{
			name:  "unsorted nested with whitespace and numbers",
			route: "chat",
			body:  `{ "stream" : true , "temperature": 0.70, "model": "gpt-6.2-sol", "max_tokens": 9999, "messages": [ { "content": "hi <b>&</b> \"world\"\n", "role": "user" }, { "z": 1e5, "a": null, "b": false, "emptyObj": {}, "emptyArr": [] } ] }`,
		},
		{
			name:  "duplicate keys top-level and nested",
			route: "responses",
			body:  `{"model":"bad-model","model":"gpt-6.2-sol","meta":{"k":"first","k":"second","a":1},"max_output_tokens":5000}`,
		},
		{
			name:  "escaped key fallback",
			route: "messages",
			body:  `{"\u006dodel":"claude-opus-4-6","messages":[{"role":"user","content":"hello"}]}`,
		},
		{
			name:  "unicode and line separators",
			route: "chat",
			body:  "{\"model\":\"gpt-6.2-sol\",\"text\":\"café \u2028 \u2029 <tag>\"}",
		},
		{
			name:  "routing override rejected",
			route: "chat",
			body:  `{"model":"gpt-6.2-sol","provider":"evil"}`,
		},
		{
			name:  "non-object json rejected",
			route: "chat",
			body:  `[1,2,3]`,
		},
		{
			name:  "invalid json rejected",
			route: "chat",
			body:  `{"model":"gpt-6.2-sol",`,
		},
	}

	for _, tc := range cases {
		gotBody, gotModel, gotErr := cl.processJSONBodyCanonical([]byte(tc.body), tc.route)
		wantBody, wantModel, wantErr := cl.processJSONBodyCanonicalFallback([]byte(tc.body), tc.route)
		if (gotErr == nil) != (wantErr == nil) {
			t.Fatalf("%s: err mismatch got=%v want=%v", tc.name, gotErr, wantErr)
		}
		if gotErr != nil {
			if gotErr.HTTPStatus != wantErr.HTTPStatus || gotErr.Type != wantErr.Type {
				t.Fatalf("%s: err details mismatch got=%+v want=%+v", tc.name, gotErr, wantErr)
			}
			continue
		}
		if gotModel != wantModel {
			t.Fatalf("%s: model got=%q want=%q", tc.name, gotModel, wantModel)
		}
		if string(gotBody) != string(wantBody) {
			t.Fatalf("%s: canonical JSON mismatch\ngot:  %s\nwant: %s", tc.name, gotBody, wantBody)
		}
	}
}

func TestFastJSONValidParity(t *testing.T) {
	cases := []string{
		``, ` `, `{}`, `[]`, `null`, `true`, `false`, `0`, `-0`, `123`, `-123`, `0.0`, `1.23e4`, `1.23E-4`, `1e+0`,
		`"hello"`, `"esc\"\\\/\b\f\n\r\t\u0041\u00ff\uABCD"`, `"utf8: café 🚀"`,
		`"0123456789abcdef0123456789abcdef"`,
		string([]byte{'"', 0x80, 0xff, 'a', 'b', 'c', 'd', 'e', 'f', '"'}), // raw high bytes accepted by encoding/json.Valid
		string([]byte{'"', 'a', 'b', 'c', 'd', 'e', 'f', 'g', 0x00, '"'}),
		string([]byte{'"', 'a', 'b', 'c', 'd', 'e', 'f', 'g', 0x1f, '"'}),
		string([]byte{'"', '\n', '"'}),
		`"unterminated`, `"bad\x20"`, `"bad\u123"`, `"bad\u123g"`, `"bad\"`,
		`01`, `-01`, `+1`, `.5`, `1.`, `1e`, `1e+`, `1e-`, `-`, `--1`, `NaN`, `Infinity`,
		`tru`, `truex`, `fals`, `nul`, `NULL`, `True`,
		`{"a":1,}`, `[1,]`, `{,}`, `[,]`, `{"a"}`, `{"a":}`, `{1:2}`, `{"a":1 "b":2}`, `[1 2]`,
		`{} trailing`, `{"a":1}{}`, `{"a":[1,2,{"b":[true,false,null,-0.5e+2,"str\"\\"]}]}`,
		strings.Repeat("[", 300) + strings.Repeat("]", 300),
		strings.Repeat("[", 300) + "1," + strings.Repeat("]", 300),
		strings.Repeat(`{"a":`, 300) + `1` + strings.Repeat(`}`, 300),
	}
	for i, tc := range cases {
		raw := []byte(tc)
		if got, want := fastJSONValid(raw), json.Valid(raw); got != want {
			t.Errorf("case %d (%q): fastJSONValid=%v, json.Valid=%v", i, tc, got, want)
		}
	}
	// Exhaustively test every byte 0x00..0xff at every lane position 0..7 inside an 8-byte SWAR word.
	var buf [18]byte
	for pos := 0; pos < 8; pos++ {
		for b := 0; b < 256; b++ {
			buf[0] = '"'
			for k := 1; k <= 16; k++ {
				buf[k] = 'a'
			}
			buf[1+pos] = byte(b)
			buf[17] = '"'
			raw := buf[:]
			if got, want := fastJSONValid(raw), json.Valid(raw); got != want {
				t.Fatalf("pos=%d byte=0x%02x: fastJSONValid=%v, json.Valid=%v", pos, b, got, want)
			}
			// Also verify isSimpleCanonicalJSONString matches needsCanonicalEscape byte-for-byte.
			inner := raw[1:17]
			wantSimple := needsCanonicalEscape[byte(b)] == 0
			if gotSimple := isSimpleCanonicalJSONString(inner); gotSimple != wantSimple {
				t.Fatalf("pos=%d byte=0x%02x: isSimpleCanonicalJSONString=%v, want=%v", pos, b, gotSimple, wantSimple)
			}
		}
	}
}

func TestShallowPolicyForwardsOnlyValidatedFields(t *testing.T) {
	allowed := []string{"fixture"}
	c := &Client{AllowedModels: &allowed, MaxOutputTokens: 10}
	c.compile()
	for _, raw := range []string{
		`{"model":"first","model":"fixture","max_tokens":9}`,
		`{"model":"fixture","max_tokens":12,"max_tokens":9}`,
		`{"model":"first","mo\u0064el":"fixture","max_tokens":12,"max_to\u006bens":9}`,
	} {
		out, model, err := c.ProcessJSONBody([]byte(raw), "messages")
		if err != nil || model != "fixture" || string(out) != `{"max_tokens":9,"model":"fixture"}` {
			t.Errorf("expected one approved value per field, got %s (%v)", out, err)
		}
	}
}
