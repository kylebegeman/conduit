package alerts

import (
	"strings"
	"testing"

	"github.com/kylebegeman/conduit/internal/pool"
)

func TestDesktopMessagesSayWhatHappenedAndWhere(t *testing.T) {
	for _, tc := range []struct{ kind, provider, firing, recovered string }{
		{"low_credits", "codex", "A Codex account is low on credits.", "A Codex account is no longer low on credits."},
		{"depletion", "codex", "A Codex account will run out of credits soon at this pace.", "A Codex account is no longer about to run out of credits."},
		{"weekly_usage", "claude", "A Claude account has used its week up to your alert level.", "A Claude account is back below your alert level for its week."},
		{"session_usage", "xai", "An xAI account has used its 5-hour window up to your alert level.", "An xAI account is back below your alert level for its 5-hour window."},
		{"reset_available", "codex", "A Codex account has a banked reset you could use.", "A Codex account has no banked reset left."},
		{"reset_expiring", "codex", "A Codex account has a banked reset that expires soon.", "A Codex account no longer has a banked reset that expires soon."},
		{"reset_confirmed", "claude", "A Claude account's week was reset.", "A Claude account's week was reset."},
		{"account_unavailable", "antigravity", "A Google account cannot be used right now.", "A Google account can be used again."},
		{"pool_exhausted", "claude", "No Claude account can take requests.", "Claude can take requests again."},
		{"credit_spend", "codex", "A Codex account is spending credits.", "A Codex account is no longer spending credits."},
		{"stale_pool", "", "Conduit cannot check usage right now.", "Conduit can check usage again."},
		{"error_rate", "", "Too many requests are failing.", "Requests are no longer failing too often."},
	} {
		e := Event{Kind: tc.kind, Phase: "firing", Provider: tc.provider, Name: "private rule", Account: "private.json", Value: new(12.0), Threshold: 34}
		if got := desktopMessage(e); got != tc.firing {
			t.Errorf("%s: %q, want %q", tc.kind, got, tc.firing)
		}
		e.Phase = "recovered"
		if got := desktopMessage(e); got != tc.recovered {
			t.Errorf("%s is over: %q, want %q", tc.kind, got, tc.recovered)
		}
	}
	for kind, spec := range conditionSpecs {
		for _, provider := range []pool.Provider{"", "private"} {
			e := Event{Kind: kind, Phase: "firing", Provider: string(provider)}
			if got := desktopMessage(e); got == "" || strings.Contains(got, "private") || strings.Contains(got, "  ") {
				t.Errorf("%s (%v) at %q: %q", kind, spec.scope, provider, got)
			}
		}
	}
	if got := desktopMessage(Event{Kind: "test", Phase: "test"}); got != "" {
		t.Errorf("a webhook test reached the desktop: %q", got)
	}
}
