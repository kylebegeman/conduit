package policy

import (
	"context"
	"encoding/json"
	"strings"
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
