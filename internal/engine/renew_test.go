package engine

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/router-for-me/CLIProxyAPI/v8/sdk/cliproxy/auth"
)

type renewing struct {
	auth.ProviderExecutor
	provider string
	calls    int
	err      error
	hold     chan struct{}
	cancel   bool
}

func (p *renewing) Identifier() string { return p.provider }
func (p *renewing) Refresh(ctx context.Context, a *auth.Auth) (*auth.Auth, error) {
	p.calls++
	if p.hold != nil {
		<-p.hold
		p.cancel = ctx.Err() != nil
	}
	if p.err != nil {
		return nil, p.err
	}
	fresh := a.Clone()
	fresh.Metadata["access_token"] = "renewed"
	fresh.Metadata["expired"] = time.Now().Add(8 * time.Hour).Format(time.RFC3339)
	return fresh, nil
}

// After a night asleep the first usage check comes before the SDK has renewed the token.
func TestAnExpiredTokenIsRenewedBeforeUsageIsRead(t *testing.T) {
	for _, tc := range []struct {
		name, provider string
		expired        time.Duration
		refreshToken   string
		err            error
		calls          int
		open           bool // nobody knows whether the sign-in still counts
	}{
		{"claude overnight", "claude", -time.Hour, "synthetic", nil, 1, false},
		{"codex overnight", "codex", -time.Hour, "synthetic", nil, 1, false},
		{"still valid", "claude", time.Hour, "synthetic", nil, 0, false},
		{"no network", "claude", -time.Hour, "synthetic", errors.New("dial tcp: network is unreachable"), 1, true},
		// The SDK treats one it puts off while the computer is half awake the same way.
		{"put off", "claude", -time.Hour, "synthetic", context.Canceled, 1, true},
		{"put off", "codex", -time.Hour, "synthetic", context.Canceled, 1, true},
		{"turned down", "claude", -time.Hour, "synthetic", &auth.Error{HTTPStatus: 401, Message: "invalid_grant"}, 1, false},
		// Claude's answer for a revoked sign-in. The SDK does not ask again, so usage has to.
		{"revoked", "claude", -time.Hour, "synthetic", errors.New(`token refresh failed with status 400: {"error": "invalid_grant", "error_description": "Refresh token not found or invalid"}`), 1, false},
		{"cannot be renewed", "codex", -time.Hour, "", nil, 0, false},
		{"renewed by the check itself", "antigravity", -time.Hour, "synthetic", nil, 0, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m := auth.NewManager(nil, nil, nil)
			p := &renewing{provider: tc.provider, err: tc.err}
			m.RegisterExecutor(p)
			a, err := m.Register(t.Context(), &auth.Auth{ID: "a.json", FileName: "a.json", Provider: tc.provider, Status: auth.StatusActive, Metadata: map[string]any{
				"type": tc.provider, "access_token": "old", "refresh_token": tc.refreshToken, "expired": time.Now().Add(tc.expired).Format(time.RFC3339),
			}})
			if err != nil {
				t.Fatal(err)
			}
			e := &Engine{manager: m}
			if err := e.renew(t.Context(), a.Index); (err != nil) != tc.open || p.calls != tc.calls {
				t.Fatalf("renewed %d times: %v", p.calls, err)
			}
			latest, _ := m.GetByID("a.json")
			if renewed := latest.Metadata["access_token"] == "renewed"; renewed != (tc.calls == 1 && tc.err == nil) {
				t.Errorf("token renewed %t", renewed)
			}
			if err := e.renew(t.Context(), "another"); err != nil {
				t.Error("an account the engine does not know was held up")
			}
		})
	}
}

// The provider may already have replaced the refresh token when the check gives up waiting.
func TestARenewalIsNeverCancelled(t *testing.T) {
	old := renewalWait
	renewalWait = 10 * time.Millisecond
	defer func() { renewalWait = old }()
	m := auth.NewManager(nil, nil, nil)
	p := &renewing{provider: "claude", hold: make(chan struct{})}
	m.RegisterExecutor(p)
	a, err := m.Register(t.Context(), &auth.Auth{ID: "a.json", FileName: "a.json", Provider: "claude", Status: auth.StatusActive, Metadata: map[string]any{
		"type": "claude", "access_token": "old", "refresh_token": "synthetic", "expired": time.Now().Add(-time.Hour).Format(time.RFC3339),
	}})
	if err != nil {
		t.Fatal(err)
	}
	e := &Engine{manager: m}
	ctx, cancel := context.WithCancel(t.Context())
	if e.renew(ctx, a.Index) == nil {
		t.Fatal("read usage with a token that has run out")
	}
	cancel()
	close(p.hold)
	for deadline := time.Now().Add(5 * time.Second); time.Now().Before(deadline); time.Sleep(time.Millisecond) {
		if latest, _ := m.GetByID("a.json"); latest.Metadata["access_token"] == "renewed" {
			if p.cancel {
				t.Error("the renewal was cancelled with the check")
			}
			// The next check finds the new token and does not renew it again.
			if err := e.renew(t.Context(), a.Index); err != nil || p.calls != 1 {
				t.Errorf("renewed %d times: %v", p.calls, err)
			}
			return
		}
	}
	t.Fatal("the renewed token was lost")
}
