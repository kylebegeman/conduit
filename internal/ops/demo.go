package ops

import (
	"fmt"
	"math"
	"slices"
	"time"

	"github.com/kylebegeman/conduit/internal/policy"
	"github.com/kylebegeman/conduit/internal/pool"
	"github.com/kylebegeman/conduit/internal/proxy"
	"github.com/kylebegeman/conduit/internal/telemetry"
)

// DemoData holds deterministic synthetic subscription pool, traffic, client,
// history, and activity fixtures for `conduit serve --demo` and UI development.
type DemoData struct {
	Scenario      string
	Pool          pool.PoolSnapshot
	Availability  []pool.ModelAvailability
	ResetWindows  []pool.ResetWindowNotice
	Cooldowns     []proxy.CooldownInfo
	Traffic       []telemetry.RequestRecord
	Insights      telemetry.TrafficInsights
	Activity      []telemetry.ActivityEvent
	ClientSum     []policy.ClientSummary
	ClientPols    policy.MutablePoliciesFile
	ClientRev     string
	ClientLedger  policy.LedgerSnapshot
	HistoryByAcct map[string][]pool.HistoryPoint
}

func ptrI64(v int64) *int64         { return &v }
func ptrF64(v float64) *float64     { return &v }
func ptrBool(v bool) *bool          { return &v }
func ptrStr(v string) *string       { return &v }
func ptrSlice(v []string) *[]string { return &v }

// demoCrowds are the large pools: how many accounts each provider has in total. Every
// scenario starts from the same eight accounts; these add generated ones on top, to show
// what the dashboard does for someone running many subscriptions at once.
var demoCrowds = map[string]map[pool.Provider]int{
	"many":  {pool.ProviderClaude: 8, pool.ProviderCodex: 6, pool.ProviderAntigravity: 5, pool.ProviderXAI: 5},
	"fleet": {pool.ProviderClaude: 14, pool.ProviderCodex: 12, pool.ProviderAntigravity: 8, pool.ProviderXAI: 6},
	"swarm": {pool.ProviderClaude: 24, pool.ProviderCodex: 20, pool.ProviderAntigravity: 12, pool.ProviderXAI: 8},
}

// demoCrowdNames label the generated accounts. Past the end of the list they are numbered.
var demoCrowdNames = []string{
	"Stream", "Agents", "Research", "Night", "Bench", "Labs", "Ops", "Side", "Mobile", "Spare",
	"Build", "Review", "Docs", "Tests", "Infra", "Design", "Evals", "Sandbox", "Family", "Travel",
}

// demoCrowdAccounts generates the extra accounts for one provider. The figures come from
// the account's position alone, so every run draws the same pool.
func demoCrowdAccounts(provider pool.Provider, label string, models []string, have, want int, usageAt *time.Time, now time.Time) []pool.AccountInput {
	out := make([]pool.AccountInput, 0, max(0, want-have))
	for n := have; n < want; n++ {
		word := fmt.Sprintf("Pool %d", n+1)
		if n-have < len(demoCrowdNames) {
			word = demoCrowdNames[n-have]
		}
		slug := fmt.Sprintf("%s-%02d", provider, n+1)
		sessionUsed := float64((n*37 + 11) % 97)
		weeklyUsed := float64((n*53 + 29) % 95)
		// Roughly one account in seven has used its whole week.
		if n%7 == 5 {
			weeklyUsed = 100
		}
		sessionAt := now.Add(time.Duration(20+(n*47)%280) * time.Minute).UnixMilli()
		weeklyAt := now.Add(time.Duration(6+(n*31)%160) * time.Hour).UnixMilli()
		usage := &pool.Usage{
			Provider: provider,
			Weekly:   &pool.UsageWindow{UsedPercent: weeklyUsed, ResetsAt: &weeklyAt},
		}
		switch provider {
		case pool.ProviderClaude:
			usage.ExtraUsageEnabled = ptrBool(false)
			usage.Session = &pool.UsageWindow{UsedPercent: sessionUsed, ResetsAt: &sessionAt}
		case pool.ProviderCodex:
			usage.Plan = "pro"
			usage.Session = &pool.UsageWindow{UsedPercent: sessionUsed, ResetsAt: &sessionAt}
			if n%4 == 3 {
				usage.BankedResets = 1
			}
		case pool.ProviderAntigravity:
			usage.SupportedModels = models
			usage.Weekly = nil
			usage.Windows = demoGoogleWindows(sessionUsed, weeklyUsed, &sessionAt, &weeklyAt)
			for i, model := range models {
				usage.Scoped = append(usage.Scoped, pool.ScopedLimit{Model: model, UsedPercent: math.Max(0, weeklyUsed-float64(i*25)), ResetsAt: &weeklyAt})
			}
		default:
			usage.Windows = []pool.SubscriptionWindow{{ID: "weekly", Label: "Weekly", Kind: "weekly", UsedPercent: weeklyUsed, ResetsAt: &weeklyAt}}
		}
		out = append(out, pool.AccountInput{
			Name: slug + ".json", DisplayName: label + " · " + word, Provider: provider,
			Email: slug + "@example.test", Models: models, UsageAt: usageAt, Usage: usage,
		})
	}
	return out
}

// demoGoogleWindows is what a live Google account reports: two families of models, each with
// windows of its own, and no figure for the whole account.
func demoGoogleWindows(session, week float64, sessionAt, weekAt *int64) []pool.SubscriptionWindow {
	return []pool.SubscriptionWindow{
		{ID: "gemini-argon-5h", Label: "Gemini Argon · 5-hour", Kind: "session", UsedPercent: session, ResetsAt: sessionAt},
		{ID: "gemini-carbon-5h", Label: "Gemini Carbon · 5-hour", Kind: "session", UsedPercent: math.Round(session / 3), ResetsAt: sessionAt},
		{ID: "gemini-argon-weekly", Label: "Gemini Argon · Weekly", Kind: "weekly", UsedPercent: week, ResetsAt: weekAt},
		{ID: "gemini-carbon-weekly", Label: "Gemini Carbon · Weekly", Kind: "weekly", UsedPercent: math.Max(0, week-25), ResetsAt: weekAt},
	}
}

// BuildDemoData generates a rich multi-provider subscription pool dataset
// across scenarios: "healthy" (default), "credits", "attention", "stale", "empty",
// and the large pools "many" (24 accounts), "fleet" (40) and "swarm" (64).
func BuildDemoData(scenario string, now time.Time) DemoData {
	return buildDemoData(scenario, now, nil, now)
}

// buildDemoData draws a scenario as of now, plus the accounts the reader has connected in it
// through the pretend sign-in. at is the reader's own clock, which runs ahead of now.
func buildDemoData(scenario string, now time.Time, connected []demoConnection, at time.Time) DemoData {
	if scenario == "" {
		scenario = "healthy"
	}
	nowISO := now.UTC().Format(time.RFC3339)
	settings := pool.DefaultPolicySettings()
	settings.CodexCreditModels = []string{"gpt-6-luna", "gpt-5.6-luna"}

	// The accounts stay as they were drawn, and the readings keep up with the reader's clock,
	// as often as a live Conduit asks. In the stale scenario the checks stopped answering.
	interval := time.Duration(settings.IntervalSeconds) * time.Second
	stale := scenario == "stale"
	// Whole seconds, like a live Conduit. A page is judged at a whole second too, and a
	// fraction later would be a reading from the future.
	usageAt := now.Add(-2 * time.Minute).Truncate(time.Second)
	usageAt = usageAt.Add(at.Sub(usageAt).Truncate(interval))
	nextCheck := usageAt.Add(interval)
	if stale {
		usageAt = now.Add(-46 * time.Minute).Truncate(time.Second)
	}
	usageAtISO := usageAt.UTC().Format(time.RFC3339)
	nextCheckISO := nextCheck.UTC().Format(time.RFC3339)

	appModels := []string{"gpt-6.2-sol", "gemini-4-neon-xhigh"}
	ciModels := []string{"claude-opus-5-5", "claude-sonnet-5-5", "claude-haiku-5-5"}

	clientSummaries := []policy.ClientSummary{
		{Name: "personal", Interactive: true, AllowWebSockets: true, Routes: []string{"models", "responses", "chat", "messages", "messages_count", "gemini"}, Credits: "inherit", HasKey: true},
		{Name: "t3-code", Interactive: true, AllowWebSockets: true, Routes: []string{"models", "responses", "chat", "messages", "messages_count", "gemini"}, Credits: "inherit", HasKey: true},
		{Name: "app-assistant", Interactive: false, AllowWebSockets: false, Routes: []string{"models", "responses", "chat"}, AllowedModels: ptrSlice(appModels), Credits: "preserve", MaxConcurrent: 4, RequestsPerDay: 500, TokensPerDay: 5000000, HasKey: true},
		{Name: "ci-runner", Interactive: false, AllowWebSockets: false, Routes: []string{"messages", "messages_count"}, AllowedModels: ptrSlice(ciModels), Credits: "preserve", MaxConcurrent: 2, RequestsPerDay: 150, TokensPerDay: 4000000, HasKey: true},
	}

	clientPols := policy.MutablePoliciesFile{
		Version:             1,
		MaxConcurrent:       16,
		InteractiveReserved: 4,
		Clients: map[string]policy.MutableClientPolicy{
			"personal":      {Credits: "inherit"},
			"t3-code":       {Credits: "inherit"},
			"app-assistant": {AllowedModels: ptrSlice(appModels), Credits: "preserve", MaxConcurrent: 4, RequestsPerDay: 500, TokensPerDay: 5000000},
			"ci-runner":     {AllowedModels: ptrSlice(ciModels), Credits: "preserve", MaxConcurrent: 2, RequestsPerDay: 150, TokensPerDay: 4000000},
		},
	}

	ledger := policy.LedgerSnapshot{
		Version:   1,
		Day:       now.UTC().Format("2006-01-02"),
		UpdatedAt: nowISO,
		Clients: map[string]policy.ClientCounter{
			"personal":      {Requests: 48, Tokens: 1420000, Active: 1},
			"t3-code":       {Requests: 112, Tokens: 3890000, Active: 2},
			"app-assistant": {Requests: 34, Tokens: 412000, Active: 0},
			"ci-runner":     {Requests: 19, Tokens: 980000, Active: 0},
		},
	}

	if scenario == "empty" {
		// Nothing has been connected, so nothing has been used either.
		ledger.Clients = map[string]policy.ClientCounter{}
	}
	if scenario == "empty" && len(connected) == 0 {
		return DemoData{
			Scenario: scenario,
			Pool: pool.PoolSnapshot{
				Version: 1, Service: "conduit", UpdatedAt: nowISO, SettingsRevision: "demo-empty",
				Settings: settings, Health: pool.PoolHealth{Enabled: true, LastSuccessAt: usageAtISO, NextScheduledAt: nextCheckISO},
				Accounts: []pool.AccountStatus{},
			},
			Availability:  []pool.ModelAvailability{},
			ResetWindows:  []pool.ResetWindowNotice{},
			Cooldowns:     []proxy.CooldownInfo{},
			Traffic:       []telemetry.RequestRecord{},
			Insights:      telemetry.ComputeInsights(nil),
			Activity:      []telemetry.ActivityEvent{},
			ClientSum:     clientSummaries,
			ClientPols:    clientPols,
			ClientRev:     "demo-clients-v1",
			ClientLedger:  ledger,
			HistoryByAcct: map[string][]pool.HistoryPoint{},
		}
	}

	h1 := now.Add(52 * time.Minute).UnixMilli()
	h3 := now.Add(3 * time.Hour).UnixMilli()
	h18 := now.Add(18 * time.Hour).UnixMilli()
	d2 := now.Add(48 * time.Hour).UnixMilli()
	d4 := now.Add(96 * time.Hour).UnixMilli()
	d6 := now.Add(144 * time.Hour).UnixMilli()

	claudeModels := []string{"claude-opus-5-5", "claude-sonnet-5-5", "claude-haiku-5-5", "claude-fable-5-2"}
	codexModels := []string{"gpt-6-astra", "gpt-6.2-sol", "gpt-6-luna", "gpt-5.6-luna"}
	geminiModels := []string{"gemini-4-neon-xhigh", "gemini-4-flash"}
	grokModels := []string{"grok-4-code"}

	balPrimary := 142.50
	balReserve := 48.00

	inputs := []pool.AccountInput{
		{
			Name: "claude-studio.json", DisplayName: "Claude · Studio", Provider: pool.ProviderClaude, Email: "studio@example.test",
			Models: claudeModels, UsageAt: &usageAt,
			Usage: &pool.Usage{
				Provider: pool.ProviderClaude, ExtraUsageEnabled: ptrBool(false),
				Session: &pool.UsageWindow{UsedPercent: 34, ResetsAt: &h1},
				Weekly:  &pool.UsageWindow{UsedPercent: 62, ResetsAt: &h18},
				Scoped:  []pool.ScopedLimit{{Model: "Fable", UsedPercent: 48, ResetsAt: &h18}},
			},
		},
		{
			Name: "claude-work.json", DisplayName: "Claude · Work", Provider: pool.ProviderClaude, Email: "work@example.test",
			Models: claudeModels, UsageAt: &usageAt,
			Usage: &pool.Usage{
				Provider: pool.ProviderClaude, ExtraUsageEnabled: ptrBool(false),
				Session: &pool.UsageWindow{UsedPercent: 18, ResetsAt: &h3},
				Weekly:  &pool.UsageWindow{UsedPercent: 27, ResetsAt: &d4},
				Scoped:  []pool.ScopedLimit{{Model: "Fable", UsedPercent: 100, ResetsAt: &d2}},
			},
		},
		{
			Name: "claude-backup.json", DisplayName: "Claude · Backup", Provider: pool.ProviderClaude, Email: "backup@example.test",
			Models: claudeModels, UsageAt: &usageAt, LoginRejected: scenario == "attention",
			Error: func() string {
				if scenario == "attention" {
					return "login rejected (HTTP 401); run: conduit login claude"
				}
				return ""
			}(),
			Usage: func() *pool.Usage {
				if scenario == "attention" {
					return nil
				}
				return &pool.Usage{
					Provider: pool.ProviderClaude, ExtraUsageEnabled: ptrBool(false),
					Session: &pool.UsageWindow{UsedPercent: 93, ResetsAt: &h1},
					Weekly:  &pool.UsageWindow{UsedPercent: 41, ResetsAt: &d6},
				}
			}(),
		},
		{
			Name: "codex-promax.json", DisplayName: "Codex · Pro Max", Provider: pool.ProviderCodex, Email: "promax@example.test",
			Models: codexModels, UsageAt: &usageAt,
			Usage: &pool.Usage{
				Provider: pool.ProviderCodex, Plan: "promax", BankedResets: 2,
				Session: &pool.UsageWindow{UsedPercent: 28, ResetsAt: &h3},
				Weekly: &pool.UsageWindow{
					UsedPercent: func() float64 {
						if scenario == "credits" {
							return 100
						}
						return 54
					}(),
					ResetsAt: &h18,
				},
				Credits: &pool.CreditInfo{HasCredits: true, Balance: &balPrimary},
			},
		},
		{
			Name: "codex-pro.json", DisplayName: "Codex · Pro #2", Provider: pool.ProviderCodex, Email: "pro2@example.test",
			Models: codexModels, UsageAt: &usageAt,
			Usage: &pool.Usage{
				Provider: pool.ProviderCodex, Plan: "pro", BankedResets: 1,
				Session: &pool.UsageWindow{UsedPercent: 12, ResetsAt: &h1},
				Weekly: &pool.UsageWindow{
					UsedPercent: func() float64 {
						if scenario == "credits" {
							return 100
						}
						return 31
					}(),
					ResetsAt: &d4,
				},
				Credits: &pool.CreditInfo{HasCredits: true, Balance: &balReserve},
			},
		},
		{
			Name: "codex-credits.json", DisplayName: "Codex · Reserve", Provider: pool.ProviderCodex, Email: "reserve@example.test",
			Models: codexModels, UsageAt: &usageAt,
			Usage: &pool.Usage{
				Provider: pool.ProviderCodex, Plan: "pro", BankedResets: 0,
				Session: &pool.UsageWindow{UsedPercent: 100, ResetsAt: &h3},
				Weekly:  &pool.UsageWindow{UsedPercent: 100, ResetsAt: &d2},
				Credits: &pool.CreditInfo{HasCredits: true, Balance: &balReserve},
			},
		},
		{
			Name: "antigravity-main.json", DisplayName: "Google · Primary", Provider: pool.ProviderAntigravity, Email: "gemini@example.test",
			Models: geminiModels, UsageAt: &usageAt,
			Usage: &pool.Usage{
				Provider:        pool.ProviderAntigravity,
				SupportedModels: geminiModels,
				Windows:         demoGoogleWindows(22, 39, &h3, &d2),
				Scoped: []pool.ScopedLimit{
					{Model: "gemini-4-neon-xhigh", UsedPercent: 39, ResetsAt: &d2},
					{Model: "gemini-4-flash", UsedPercent: 14, ResetsAt: &d2},
				},
			},
		},
		{
			Name: "xai-main.json", DisplayName: "xAI · Grok", Provider: pool.ProviderXAI, Email: "grok@example.test",
			Models: grokModels, UsageAt: &usageAt,
			Usage: &pool.Usage{
				Provider: pool.ProviderXAI,
				Weekly:   &pool.UsageWindow{UsedPercent: 16, ResetsAt: &d6},
				Windows:  []pool.SubscriptionWindow{{ID: "weekly", Label: "Weekly", Kind: "weekly", UsedPercent: 16, ResetsAt: &d6}},
			},
		},
	}

	have := map[pool.Provider]int{}
	for _, in := range inputs {
		have[in.Provider]++
	}
	groups := []struct {
		provider pool.Provider
		label    string
		models   []string
	}{
		{pool.ProviderClaude, "Claude", claudeModels},
		{pool.ProviderCodex, "Codex", codexModels},
		{pool.ProviderAntigravity, "Google", geminiModels},
		{pool.ProviderXAI, "xAI", grokModels},
	}
	extra := len(inputs)
	if crowd, ok := demoCrowds[scenario]; ok {
		for _, group := range groups {
			inputs = append(inputs, demoCrowdAccounts(group.provider, group.label, group.models, have[group.provider], crowd[group.provider], &usageAt, now)...)
			have[group.provider] = max(have[group.provider], crowd[group.provider])
		}
	}
	if len(connected) > 0 {
		// An empty pool takes the sample accounts one at a time. Any other pool already
		// shows them, so it grows by generated ones.
		base := inputs
		if scenario == "empty" {
			inputs = nil
		}
		taken := map[pool.Provider]int{}
		for _, c := range connected {
			nth := taken[c.Provider]
			taken[c.Provider]++
			// It is read on arrival, and with all the others from then on.
			read := usageAt
			if arrived := c.At.Truncate(time.Second); arrived.After(read) {
				read = arrived
			}
			var next []pool.AccountInput
			if scenario == "empty" {
				seen := 0
				for _, in := range base {
					if in.Provider == c.Provider {
						if seen == nth {
							next = []pool.AccountInput{in}
						}
						seen++
					}
				}
			}
			for _, group := range groups {
				if len(next) == 0 && group.provider == c.Provider {
					from := have[c.Provider] + nth
					if scenario == "empty" {
						from = nth
					}
					next = demoCrowdAccounts(group.provider, group.label, group.models, from, from+1, &read, now)
				}
			}
			next[0].UsageAt = &read
			if at.Sub(c.At) < demoFirstReading {
				next[0].Usage, next[0].UsageAt = nil, nil
			}
			inputs = append(inputs, next...)
		}
	}

	// Like the live controller, keep the decisions of the last check and mark the readings
	// old. The accounts still look ready, and nothing may run on them.
	decided := at
	if stale {
		decided = usageAt.Add(2 * time.Minute)
	}
	decisions := pool.Decide(inputs, settings, decided)
	decByName := make(map[string]pool.Decision, len(decisions))
	for _, d := range decisions {
		decByName[d.Name] = d
	}

	first := map[pool.Provider]string{}
	for _, in := range inputs {
		if d := decByName[in.Name]; d.State == pool.StateReady && (first[in.Provider] == "" || d.Priority > decByName[first[in.Provider]].Priority) {
			first[in.Provider] = in.Name
		}
	}

	accounts := make([]pool.AccountStatus, 0, len(inputs))
	historyByAcct := make(map[string][]pool.HistoryPoint, len(inputs))

	for i, in := range inputs {
		d := decByName[in.Name]
		acct := pool.AccountStatus{
			ID:             in.Name,
			Name:           in.Name,
			DisplayName:    in.DisplayName,
			AuthIndex:      fmt.Sprintf("auth-%d", i+1),
			Provider:       in.Provider,
			Email:          in.Email,
			State:          d.State,
			Priority:       d.Priority,
			ExcludedModels: d.ExcludedModels,
			Reason:         d.Reason,
			Models:         in.Models,
			Usage:          in.Usage,
			Stale:          stale,
			Error:          in.Error,
			LoginRejected:  in.LoginRejected,
			WebSockets:     in.Provider == pool.ProviderCodex,
			Applied: &pool.AppliedPolicy{
				Priority:       d.Priority,
				ExcludedModels: d.ExcludedModels,
				AppliedAt:      usageAtISO,
			},
		}
		if in.UsageAt != nil {
			acct.UsageAt = ptrStr(in.UsageAt.UTC().Format(time.RFC3339))
		}
		if in.Usage != nil && in.Usage.BankedResets > 0 {
			var resets []pool.BankedReset
			for n := range in.Usage.BankedResets {
				resets = append(resets, pool.BankedReset{
					ID:        fmt.Sprintf("rc-%d-%d", i+1, n+1),
					ExpiresAt: demoResetExpiry(in.Name, n, now).UTC().Format(time.RFC3339),
				})
			}
			acct.ResetCredits = balanceOf(usageAtISO, resets)
		}
		accounts = append(accounts, acct)

		// Hourly history, with 15-minute observations for the last six hours.
		// Keep the terminal observation identical to the dashboard reading. An account the
		// reader has only just connected has no past to show.
		if u := in.Usage; u != nil && in.UsageAt == &usageAt {
			pts := make([]pool.HistoryPoint, 0, 190)
			// Conduit uses up one account at a time. In a large pool the generated ones that
			// wait in line have stood still for the hours that a pace is read from.
			still := 0
			if _, crowd := demoCrowds[scenario]; crowd && i >= extra && first[in.Provider] != in.Name {
				still = 6 * 60
			}
			for minutes := 167 * 60; minutes >= 0; {
				at := usageAt.Add(-time.Duration(minutes) * time.Minute)
				point := pool.HistoryPoint{Account: in.Name, Provider: in.Provider, At: at.UnixMilli()}
				if u.Credits != nil && u.Credits.Balance != nil {
					balance := *u.Credits.Balance
					// Reserve has spent three credits a minute for the last hour.
					if in.Name == "codex-credits.json" {
						balance += 3 * float64(min(minutes, 60))
					}
					point.CreditBal = &balance
				}
				reading := func(current float64, reset *int64, period int) (float64, *int64) {
					if minutes == 0 {
						return current, reset
					}
					elapsed := period
					if reset != nil {
						elapsed = max(1, period-int((*reset-usageAt.UnixMilli())/60000))
					}
					if minutes < elapsed {
						stood := min(still, elapsed-1)
						return math.Round(current*float64(elapsed-max(minutes, stood))/float64(elapsed-stood)*100) / 100, reset
					}
					prior := minutes - elapsed
					value := math.Round(80*(1-float64(prior%period)/float64(period))*100) / 100
					return value, ptrI64(usageAt.Add(-time.Duration(elapsed+period*(prior/period)) * time.Minute).UnixMilli())
				}
				if u.Session != nil {
					val, rst := reading(u.Session.UsedPercent, u.Session.ResetsAt, 300)
					point.SessionUsed, point.SessionRst = &val, rst
				}
				if u.Weekly != nil {
					val, rst := reading(u.Weekly.UsedPercent, u.Weekly.ResetsAt, 7*1440)
					point.WeeklyUsed, point.WeeklyRst = &val, rst
				}
				for _, sc := range u.Scoped {
					sc.UsedPercent, sc.ResetsAt = reading(sc.UsedPercent, sc.ResetsAt, 7*1440)
					point.Scoped = append(point.Scoped, sc)
				}
				for _, window := range u.Windows {
					period := 7 * 1440
					switch window.Kind {
					case "monthly":
						period = 30 * 1440
					case "session":
						period = 300
					}
					window.UsedPercent, window.ResetsAt = reading(window.UsedPercent, window.ResetsAt, period)
					point.Windows = append(point.Windows, window)
				}
				pts = append(pts, point)
				if minutes > 6*60 {
					minutes -= 60
				} else {
					minutes -= 15
				}
			}
			historyByAcct[in.Name] = pts
		}
	}

	// Judged at the reader's time, like the readings. To a moment before it, a reading is not one yet.
	avail := pool.ComputeAvailability(accounts, at)
	resetNotices := pool.ComputeResetWindows(accounts, settings, at)

	th1 := telemetry.HashThreadKey("loom-thread-conduit-refactor")
	th2 := telemetry.HashThreadKey("loom-thread-dashboard-tokens")
	th3 := telemetry.HashThreadKey("codex-session-release-check")

	traffic := []telemetry.RequestRecord{
		{
			ID: "req-1001", StartedAt: now.Add(-40 * time.Second).UTC().Format(time.RFC3339), CompletedAt: now.Add(-38 * time.Second).UTC().Format(time.RFC3339),
			LatencyMs: 1840, Client: "t3-code", Device: "workstation", ThreadKey: th1, Method: "POST", Route: "/v1/messages", Transport: "http",
			Upstream: "cliproxy", Account: "auth-1", Model: "claude-opus-5-5", Status: "success", HTTPStatus: 200, Reason: "none", Attempts: 1,
			InputTokens: ptrI64(4200), OutputTokens: ptrI64(1180), CacheReadTokens: ptrI64(38400), CacheWriteTokens: ptrI64(2100),
		},
		{
			ID: "req-1002", StartedAt: now.Add(-2 * time.Minute).UTC().Format(time.RFC3339), CompletedAt: now.Add(-115 * time.Second).UTC().Format(time.RFC3339),
			LatencyMs: 4920, Client: "t3-code", Device: "macbook-air", ThreadKey: th2, Method: "GET", Route: "/v1/responses", Transport: "websocket",
			Upstream: "cliproxy", Account: "auth-4", Model: "gpt-6.2-sol", Status: "success", HTTPStatus: 101, Reason: "none", Attempts: 1,
			InputTokens: ptrI64(18200), OutputTokens: ptrI64(2340), CacheReadTokens: ptrI64(14900),
		},
		{
			ID: "req-1003", StartedAt: now.Add(-5 * time.Minute).UTC().Format(time.RFC3339), CompletedAt: now.Add(-297 * time.Second).UTC().Format(time.RFC3339),
			LatencyMs: 890, Client: "app-assistant", Method: "POST", Route: "/v1/chat/completions", Transport: "http",
			Upstream: "cliproxy", Account: "auth-7", Model: "gemini-4-neon-xhigh", Status: "success", HTTPStatus: 200, Reason: "none", Attempts: 1,
			InputTokens: ptrI64(2600), OutputTokens: ptrI64(640), CacheReadTokens: ptrI64(1200),
		},
		{
			ID: "req-1004", StartedAt: now.Add(-9 * time.Minute).UTC().Format(time.RFC3339), CompletedAt: now.Add(-537 * time.Second).UTC().Format(time.RFC3339),
			LatencyMs: 2650, Client: "personal", Device: "workstation", ThreadKey: th3, Method: "POST", Route: "/v1/responses", Transport: "http",
			Upstream: "cliproxy", Account: "auth-5", Model: "gpt-6-astra", Status: "success", HTTPStatus: 200, Reason: "none", Attempts: 2, Failovers: 1,
			InputTokens: ptrI64(9100), OutputTokens: ptrI64(1420), CacheReadTokens: ptrI64(6800),
			RouteAttempts: []telemetry.RouteAttempt{
				{Upstream: "cliproxy", Account: "auth-4", Status: "failed", Transport: "http", Reason: "rate-limit", HTTPStatus: 429, LatencyMs: 310},
				{Upstream: "cliproxy", Account: "auth-5", Status: "success", Transport: "http", Reason: "none", HTTPStatus: 200, LatencyMs: 2340, InputTokens: ptrI64(9100), OutputTokens: ptrI64(1420), CacheReadTokens: ptrI64(6800)},
			},
		},
		{
			ID: "req-1005", StartedAt: now.Add(-14 * time.Minute).UTC().Format(time.RFC3339), CompletedAt: now.Add(-840 * time.Second).UTC().Format(time.RFC3339),
			LatencyMs: 3, Client: "app-assistant", Method: "POST", Route: "/v1/chat/completions", Transport: "http",
			Model: "claude-opus-5-5", Status: "refused", HTTPStatus: 403, Reason: "policy", Attempts: 0,
		},
		{
			ID: "req-1006", StartedAt: now.Add(-19 * time.Minute).UTC().Format(time.RFC3339), CompletedAt: now.Add(-1138 * time.Second).UTC().Format(time.RFC3339),
			LatencyMs: 1410, Client: "ci-runner", Method: "POST", Route: "/v1/messages", Transport: "http",
			Upstream: "cliproxy", Account: "auth-1", Model: "claude-sonnet-5-5", Status: "success", HTTPStatus: 200, Reason: "none", Attempts: 1,
			InputTokens: ptrI64(6400), OutputTokens: ptrI64(910), CacheReadTokens: ptrI64(42000), CacheWriteTokens: ptrI64(1800),
		},
	}

	traffic = append(traffic, demoDay(now)...)

	// Only events the live server writes, in its words (see activity.go), over a day or so.
	ago := func(d time.Duration) string { return now.Add(-d).UTC().Format(time.RFC3339) }
	changed := func(id string, d time.Duration, change pool.Change) telemetry.ActivityEvent {
		ev := changeEvent(change, nil)
		ev.ID, ev.At = id, ago(d)
		return ev
	}
	clock := func(ms int64) string { return time.UnixMilli(ms).UTC().Format(time.RFC3339) }
	ended := overrideEnded(pool.Override{Kind: pool.OverridePin, Provider: pool.ProviderCodex}, "Codex · Reserve", nil)
	ended.ID, ended.At = "ev-6", ago(9*time.Hour+4*time.Minute)
	activity := []telemetry.ActivityEvent{
		changed("ev-1", 11*time.Minute, pool.Change{Kind: pool.ChangeLeader, Provider: pool.ProviderCodex, Account: "Codex · Pro Max", From: "Codex · Pro #2", Cause: pool.CauseSooner, Until: clock(h18)}),
		changed("ev-2", 68*time.Minute, pool.Change{Kind: pool.ChangeLeader, Provider: pool.ProviderClaude, Account: "Claude · Studio", From: "Claude · Backup", Cause: pool.CauseNearlyFull, Until: clock(h1)}),
		{ID: "ev-3", At: ago(3 * time.Hour), Severity: "warn", Category: "cooldown", Title: "gemini-4-flash had to cool down for 4 minutes", Detail: "The provider asked for a break after too many requests (HTTP 429).", Model: "gemini-4-flash"},
		{ID: "ev-4", At: ago(5 * time.Hour), Severity: "info", Category: "watch", Title: "gemini-4-flash can run again", Model: "gemini-4-flash"},
		changed("ev-5", 9*time.Hour, pool.Change{Kind: pool.ChangeCredits, Provider: pool.ProviderCodex, Account: "Codex · Reserve", Resets: clock(d2), Period: "week", Spend: pool.CreditModels{Known: true, Names: settings.CodexCreditModels}}),
		ended,
		{ID: "ev-7", At: ago(26 * time.Hour), Severity: "info", Category: "client", Title: "Client rules were saved"},
		{ID: "ev-8", At: ago(27 * time.Hour), Severity: "info", Category: "system", Title: "Conduit " + proxy.Version + " started", Detail: "The gateway is at 127.0.0.1:8317, with 2 servers behind it."},
	}
	if scenario == "empty" {
		// The story of a first run: an account arrives, then the first request does.
		activity = nil
		for i, c := range slices.Backward(connected) {
			activity = append(activity, telemetry.ActivityEvent{
				ID: fmt.Sprintf("ev-connected-%d", i+1), At: c.At.UTC().Format(time.RFC3339), Severity: "info", Category: "account", Title: "An account was connected",
			})
		}
		traffic = nil
		if first := connected[0].At.Add(demoFirstRequest); !at.Before(first) {
			model := inputs[0].Models[0]
			traffic = []telemetry.RequestRecord{{
				ID: "req-first", StartedAt: first.Add(-1800 * time.Millisecond).UTC().Format(time.RFC3339), CompletedAt: first.UTC().Format(time.RFC3339),
				LatencyMs: 1800, Client: "personal", Device: "workstation", Method: "POST", Route: "/v1/responses", Transport: "http",
				Upstream: "cliproxy", Account: "auth-1", Model: model, Status: "success", HTTPStatus: 200, Reason: "none", Attempts: 1,
				InputTokens: ptrI64(1240), OutputTokens: ptrI64(96), CacheReadTokens: ptrI64(0),
			}}
			ledger.Clients["personal"] = policy.ClientCounter{Requests: 1, Tokens: 1336}
		}
	}
	if scenario == "attention" {
		activity = append([]telemetry.ActivityEvent{
			changed("ev-0", 2*time.Minute, pool.Change{Kind: pool.ChangeSignedOut, Provider: pool.ProviderClaude, Account: "Claude · Backup"}),
		}, activity...)
	}

	cooldowns := []proxy.CooldownInfo{}
	if scenario == "attention" {
		cooldowns = append(cooldowns, proxy.CooldownInfo{
			Model: "claude-fable-5-2", Until: now.Add(4 * time.Minute).UTC().Format(time.RFC3339Nano), RetryAfterSec: 240, Reason: "Upstream returned HTTP 429",
		})
	}

	return DemoData{
		Scenario: scenario,
		Pool: pool.PoolSnapshot{
			Version:          1,
			Service:          "conduit",
			UpdatedAt:        usageAtISO,
			SettingsRevision: "demo-policy-v1",
			Settings:         settings,
			Health: pool.PoolHealth{
				Enabled:         true,
				LastAttemptAt:   usageAtISO,
				LastCompletedAt: usageAtISO,
				LastSuccessAt:   usageAtISO,
				Stale:           stale,
				NextScheduledAt: nextCheckISO,
			},
			Accounts: accounts,
		},
		Availability:  avail,
		ResetWindows:  resetNotices,
		Cooldowns:     cooldowns,
		Traffic:       traffic,
		Insights:      telemetry.ComputeInsights(traffic),
		Activity:      activity,
		ClientSum:     clientSummaries,
		ClientPols:    clientPols,
		ClientRev:     "demo-clients-v1",
		ClientLedger:  ledger,
		HistoryByAcct: historyByAcct,
	}
}
