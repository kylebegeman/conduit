package pool

import "time"

// Provider identifies a supported pooled subscription provider.
type Provider string

const (
	ProviderClaude      Provider = "claude"
	ProviderCodex       Provider = "codex"
	ProviderAntigravity Provider = "antigravity"
	ProviderXAI         Provider = "xai"
)

func IsValidProvider(s string) bool {
	switch Provider(s) {
	case ProviderClaude, ProviderCodex, ProviderAntigravity, ProviderXAI:
		return true
	default:
		return false
	}
}

// ProviderNames are local display labels. Protocols, policy and credential
// lookups always use the original provider ID.
type ProviderNames map[Provider]string

func (names ProviderNames) Label(p Provider) string {
	if name := names[p]; name != "" {
		return name
	}
	switch p {
	case ProviderClaude:
		return "Claude"
	case ProviderCodex:
		return "Codex"
	case ProviderAntigravity:
		return "Google"
	case ProviderXAI:
		return "xAI"
	default:
		return string(p)
	}
}

// AccountState describes the operational routing tier of a pooled account.
type AccountState string

const (
	StateReady          AccountState = "ready"
	StateUnknown        AccountState = "unknown"
	StateSessionLimited AccountState = "session-limited"
	StateCredits        AccountState = "credits"
	StateExhausted      AccountState = "exhausted"
	StateSignedOut      AccountState = "signed-out"
)

// UsageWindow represents a provider rate-limit window (0-100% used).
type UsageWindow struct {
	UsedPercent float64 `json:"usedPercent"`
	ResetsAt    *int64  `json:"resetsAt"` // epoch milliseconds, or nil
	// PeriodSeconds is how long the window lasts, where the provider says so.
	PeriodSeconds int64 `json:"periodSeconds,omitempty"`
	// FullSince is when Conduit first saw that nothing was left of it, in epoch milliseconds. An
	// account that Conduit stops before its credits would take over counts from then on.
	FullSince int64 `json:"fullSince,omitempty"`
	// StopSince is when it first saw that this point was reached, whatever the rules say about
	// it now. They can change between two readings, so FullSince is worked out from it anew.
	StopSince int64 `json:"stopSince,omitempty"`
}

// ScopedLimit represents a per-model allowance bucket (e.g. Claude scoped models or Gemini quotas).
type ScopedLimit struct {
	Model       string  `json:"model"`
	UsedPercent float64 `json:"usedPercent"`
	ResetsAt    *int64  `json:"resetsAt"`
}

// SubscriptionWindow is a labelled usage window for multi-window providers.
type SubscriptionWindow struct {
	ID          string  `json:"id"`
	Label       string  `json:"label"`
	Kind        string  `json:"kind"` // session | weekly | monthly | model
	StartsAt    *int64  `json:"startsAt,omitempty"`
	UsedPercent float64 `json:"usedPercent"`
	ResetsAt    *int64  `json:"resetsAt"`
}

// CreditInfo describes Codex credit balance and overage limits.
type CreditInfo struct {
	HasCredits          bool     `json:"hasCredits"`
	Unlimited           bool     `json:"unlimited"`
	Balance             *float64 `json:"balance"`
	OverageLimitReached bool     `json:"overageLimitReached"`
}

// ResetCreditsInfo describes the banked resets of a Codex account.
type ResetCreditsInfo struct {
	CheckedAt      string `json:"checkedAt"`
	AvailableCount int    `json:"availableCount"`
	NextCreditID   string `json:"nextCreditId,omitempty"`
	NextExpiresAt  string `json:"nextExpiresAt,omitempty"`
	Error          string `json:"error,omitempty"`
	// Resets lists them one by one, the one that expires first in front.
	Resets []BankedReset `json:"resets,omitempty"`
	// askedAt is when a later question went unanswered, so that it is not asked at every check.
	askedAt time.Time
	// named is how many the list had, and whole is true when that is as many as the usage
	// counts. Only then does a reset that is missing from it say anything. going has those that
	// OpenAI is working on.
	named int
	whole bool
	going []string
}

// Usage normalizes allowance readings across Claude, Codex, Antigravity, and xAI.
type Usage struct {
	Provider          Provider             `json:"provider"`
	Plan              string               `json:"plan,omitempty"`
	ExtraUsageEnabled *bool                `json:"extraUsageEnabled,omitempty"`
	Session           *UsageWindow         `json:"session,omitempty"`
	Weekly            *UsageWindow         `json:"weekly,omitempty"`
	LimitReached      bool                 `json:"limitReached,omitempty"`
	Credits           *CreditInfo          `json:"credits,omitempty"`
	BankedResets      int                  `json:"bankedResets,omitempty"`
	ResetCountUnknown bool                 `json:"resetCountUnknown,omitempty"`
	Windows           []SubscriptionWindow `json:"windows,omitempty"`
	Scoped            []ScopedLimit        `json:"scoped,omitempty"`
	SupportedModels   []string             `json:"supportedModels,omitempty"`
}

// ProxyCooldown represents a native cooldown reported by CLIProxyAPI.
type ProxyCooldown struct {
	Scope   string `json:"scope"` // credential | model
	Model   string `json:"model,omitempty"`
	RetryAt int64  `json:"retryAt"` // epoch ms
	Reason  string `json:"reason"`  // rate-limit | authorization | temporary-unavailability
}

// AppliedPolicy records what the controller last confirmed writing to CLIProxyAPI.
type AppliedPolicy struct {
	Priority       int      `json:"priority"`
	ExcludedModels []string `json:"excludedModels"`
	AppliedAt      string   `json:"appliedAt"`
}

// AccountStatus combines an account's latest usage observation, burn-order
// decision, and applied state. Error is a failed usage check that keeps the account out.
// CheckError is one that does not: routing goes on with the last good reading until that
// is StaleUsageMaxAge old.
type AccountStatus struct {
	ID               string            `json:"id"`
	Name             string            `json:"name"`
	DisplayName      string            `json:"displayName,omitempty"`
	AuthIndex        string            `json:"authIndex,omitempty"`
	RuntimeOnly      bool              `json:"runtimeOnly,omitempty"`
	Provider         Provider          `json:"provider"`
	Email            string            `json:"email,omitempty"`
	State            AccountState      `json:"state"`
	Priority         int               `json:"priority"`
	ExcludedModels   []string          `json:"excludedModels"`
	Reason           string            `json:"reason"`
	Models           []string          `json:"models"`
	ModelsError      string            `json:"modelsError,omitempty"`
	Usage            *Usage            `json:"usage"`
	UsageAt          *string           `json:"usageAt"`
	Stale            bool              `json:"stale"`
	Reused           bool              `json:"reused"`
	Error            string            `json:"error,omitempty"`
	CheckError       string            `json:"checkError,omitempty"`
	LoginRejected    bool              `json:"loginRejected,omitempty"`
	RateLimited      bool              `json:"rateLimited,omitempty"`
	PausedUntil      *string           `json:"pausedUntil,omitempty"`
	WebSockets       bool              `json:"websockets,omitempty"`
	ProxyUnavailable bool              `json:"proxyUnavailable,omitempty"`
	Cooldowns        []ProxyCooldown   `json:"cooldowns,omitempty"`
	Applied          *AppliedPolicy    `json:"applied,omitempty"`
	ApplyError       string            `json:"applyError,omitempty"`
	ResetCredits     *ResetCreditsInfo `json:"resetCredits,omitempty"`
	ResetPlan        *ResetPlan        `json:"resetPlan,omitempty"`
	LastReset        *ResetUse         `json:"lastReset,omitempty"`
	// Manual is set when a manual routing rule bears on this account (see override.go).
	Manual *ManualRule `json:"manual,omitempty"`
}

// ArchivedAccount deliberately has no readings, models or routing state.
// Restoring a credential requires a new decision from the collector.
type ArchivedAccount struct {
	ID          string   `json:"id"`
	Name        string   `json:"name"`
	Provider    Provider `json:"provider"`
	Email       string   `json:"email,omitempty"`
	DisplayName string   `json:"displayName,omitempty"`
	ArchivedAt  string   `json:"archivedAt"`
}

// Decision is the pure output of the burn-order policy engine for one account.
type Decision struct {
	Name           string       `json:"name"`
	Provider       Provider     `json:"provider"`
	Email          string       `json:"email,omitempty"`
	State          AccountState `json:"state"`
	Priority       int          `json:"priority"`
	ExcludedModels []string     `json:"excludedModels"`
	Reason         string       `json:"reason"`
	// Manual is set when a manual routing rule changed this decision.
	Manual *ManualRule `json:"manual,omitempty"`
	// ResetPlan is what Conduit does with the account's next banked reset.
	ResetPlan *ResetPlan `json:"resetPlan,omitempty"`
}

// PolicySettings controls burn-order credit preservation, polling cadence, and reset alerts.
type PolicySettings struct {
	IntervalSeconds                 int      `json:"intervalSeconds"`
	CodexCreditModels               []string `json:"codexCreditModels"`
	ClaudeRequireExtraUsageDisabled bool     `json:"claudeRequireExtraUsageDisabled"`
	DryRun                          bool     `json:"dryRun"`
	ResetWindowAlerts               bool     `json:"resetWindowAlerts"`
	ResetWindowMinutes              int      `json:"resetWindowMinutes"`
	ResetMinRemainingPercent        int      `json:"resetMinRemainingPercent"`
	// UseBankedResets lets Conduit use a banked reset by itself before it expires.
	UseBankedResets        bool `json:"useBankedResets"`
	BankedResetLeadMinutes int  `json:"bankedResetLeadMinutes"`
}

func DefaultPolicySettings() PolicySettings {
	return PolicySettings{
		IntervalSeconds:                 180,
		CodexCreditModels:               []string{"gpt-6-luna"},
		ClaudeRequireExtraUsageDisabled: true,
		DryRun:                          false,
		ResetWindowAlerts:               true,
		ResetWindowMinutes:              120,
		ResetMinRemainingPercent:        20,
		BankedResetLeadMinutes:          DefaultResetLeadMinutes,
	}
}

// PoolHealth reports collection freshness, failures, and scheduling state.
type PoolHealth struct {
	Enabled             bool   `json:"enabled"`
	InFlight            bool   `json:"inFlight"`
	LastAttemptAt       string `json:"lastAttemptAt,omitempty"`
	LastCompletedAt     string `json:"lastCompletedAt,omitempty"`
	LastSuccessAt       string `json:"lastSuccessAt,omitempty"`
	ConsecutiveFailures int    `json:"consecutiveFailures"`
	Stale               bool   `json:"stale"`
	Error               string `json:"error,omitempty"`
	NextScheduledAt     string `json:"nextScheduledAt,omitempty"`
}

// PoolSnapshot is the cached pool state persisted to state/status.json and served via /status.
type PoolSnapshot struct {
	Version          int               `json:"version"`
	Service          string            `json:"service"`
	UpdatedAt        string            `json:"updatedAt"`
	SettingsRevision string            `json:"settingsRevision"`
	Settings         PolicySettings    `json:"settings"`
	Health           PoolHealth        `json:"health"`
	Accounts         []AccountStatus   `json:"accounts"`
	ArchivedAccounts []ArchivedAccount `json:"archivedAccounts,omitempty"`
	ProviderNames    ProviderNames     `json:"providerNames,omitempty"`
}

// HistoryPoint records one fresh successful usage observation for 7-day timeline/capacity views.
type HistoryPoint struct {
	Account     string               `json:"account"`
	Provider    Provider             `json:"provider"`
	At          int64                `json:"at"` // epoch ms
	SessionUsed *float64             `json:"sessionUsed,omitempty"`
	SessionRst  *int64               `json:"sessionResetsAt,omitempty"`
	WeeklyUsed  *float64             `json:"weeklyUsed,omitempty"`
	WeeklyRst   *int64               `json:"weeklyResetsAt,omitempty"`
	CreditBal   *float64             `json:"creditBalance,omitempty"`
	Scoped      []ScopedLimit        `json:"scoped,omitempty"`
	Windows     []SubscriptionWindow `json:"windows,omitempty"`
}

// ModelAccountDecision explains one account's eligibility for a specific model.
type ModelAccountDecision struct {
	Account      string       `json:"account"`
	DisplayName  string       `json:"displayName,omitempty"`
	Provider     Provider     `json:"provider"`
	State        AccountState `json:"state"`
	Priority     int          `json:"priority"`
	Eligible     bool         `json:"eligible"`
	CreditOnly   bool         `json:"creditOnly,omitempty"`
	ReasonCode   string       `json:"reasonCode"`
	Explanation  string       `json:"explanation"`
	ResetsAt     *int64       `json:"resetsAt"`
	ReadingAgeMs *int64       `json:"readingAgeMs,omitempty"`
	// creditRisk keeps clients that may not spend credits off an account that still has
	// allowance, see the function of the same name.
	creditRisk bool
}

// ModelAvailability summarizes pool-wide eligibility for a single model.
type ModelAvailability struct {
	ID             string                 `json:"id"`
	Provider       Provider               `json:"provider"`
	State          string                 `json:"state"` // available | restricted | unavailable | unknown
	ReasonCode     string                 `json:"reasonCode"`
	Reason         string                 `json:"reason"`
	EligibleCount  int                    `json:"eligibleCount"`
	CreditCount    int                    `json:"creditCount"`
	NextResetAt    *int64                 `json:"nextResetAt"`
	PrimaryAccount string                 `json:"primaryAccount,omitempty"`
	Alternatives   []string               `json:"alternatives,omitempty"`
	Accounts       []ModelAccountDecision `json:"accounts"`
}

// ResetWindowNotice surfaces "Use it or lose it" expiring headroom.
type ResetWindowNotice struct {
	Account          string   `json:"account"`
	DisplayName      string   `json:"displayName,omitempty"`
	Provider         Provider `json:"provider"`
	Window           string   `json:"window"` // session | weekly | monthly | scoped
	Label            string   `json:"label"`
	RemainingPercent float64  `json:"remainingPercent"`
	UsedPercent      float64  `json:"usedPercent"`
	ResetsAt         int64    `json:"resetsAt"`
	MinutesUntil     int      `json:"minutesUntil"`
}

// PolicyChange describes how a candidate PolicySettings changes one account's decision.
type PolicyChange struct {
	Account string   `json:"account"`
	Before  Decision `json:"before"`
	After   Decision `json:"after"`
}

// PolicyPreview compares candidate settings against current decisions without writing or polling.
type PolicyPreview struct {
	Settings  PolicySettings `json:"settings"`
	Decisions []Decision     `json:"decisions"`
	Changes   []PolicyChange `json:"changes"`
}

const (
	StaleUsageMaxAge   = 30 * time.Minute
	ReuseSampleMaxAge  = 60 * time.Second
	FutureClockSkewMax = 60 * time.Second
	SessionNearlyFull  = 90.0
	FullPercent        = 100.0

	// Between two checks nobody sees a window fill up. An account that could go on with paid
	// credits is read this often once one is nearly full, and is stopped this early where
	// credits may not be spent.
	CreditWatchPercent = 90.0
	CreditWatchMaxAge  = 60 * time.Second
	CreditStopPercent  = 98.0
)
