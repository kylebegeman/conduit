package pool

import (
	"encoding/json"
	"errors"
	"math"
	"regexp"
	"sort"
	"strings"
	"time"
)

// Use json.Number for provider numbers, which may also arrive as decimal
// strings. An absent, negative or unreadable percentage is never headroom.
func percent(value json.Number) (float64, bool) {
	n, err := value.Float64()
	if err != nil || n < 0 || math.IsNaN(n) || math.IsInf(n, 0) {
		return 0, false
	}
	return min(n, FullPercent), true
}

var providerDate = regexp.MustCompile(`^\d{4}-\d\d-\d\dT\d\d:\d\d:\d\d(\.\d{1,9})?(Z|[+-]([01]\d|2[0-3]):[0-5]\d)$`)

func providerTime(raw string) (time.Time, bool) {
	if !providerDate.MatchString(raw) {
		return time.Time{}, false
	}
	t, err := time.Parse(time.RFC3339Nano, raw)
	return t, err == nil && t.UnixMilli() > 0
}

func optionalReset(raw *string) (*int64, bool) {
	if raw == nil {
		return nil, true
	}
	t, ok := providerTime(*raw)
	ms := t.UnixMilli()
	return &ms, ok
}

func claudeWindow(raw json.RawMessage) (*UsageWindow, bool) {
	if string(raw) == "null" {
		return nil, true // A window that has not started.
	}
	var w struct {
		Utilization json.Number `json:"utilization"`
		Reset       *string     `json:"resets_at"`
	}
	if json.Unmarshal(raw, &w) != nil {
		return nil, false
	}
	used, valid := percent(w.Utilization)
	reset, ok := optionalReset(w.Reset)
	return &UsageWindow{UsedPercent: used, ResetsAt: reset}, valid && ok
}

// ParseClaudeUsage parses Anthropic's OAuth usage JSON response.
func ParseClaudeUsage(raw []byte) (*Usage, error) {
	var body struct {
		FiveHour   json.RawMessage `json:"five_hour"`
		SevenDay   json.RawMessage `json:"seven_day"`
		ExtraUsage json.RawMessage `json:"extra_usage"`
		Limits     []struct {
			Kind    string      `json:"kind"`
			Percent json.Number `json:"percent"`
			Reset   *string     `json:"resets_at"`
			Scope   struct {
				Model struct {
					DisplayName string `json:"display_name"`
				} `json:"model"`
			} `json:"scope"`
		} `json:"limits"`
	}
	if json.Unmarshal(raw, &body) != nil {
		return nil, errors.New("malformed Claude usage response")
	}
	session, sOK := claudeWindow(body.FiveHour)
	weekly, wOK := claudeWindow(body.SevenDay)
	if !sOK || !wOK {
		return nil, errors.New("missing or malformed Claude usage window")
	}
	u := &Usage{Provider: ProviderClaude, Session: session, Weekly: weekly}
	var extra struct {
		Enabled *bool `json:"is_enabled"`
	}
	if json.Unmarshal(body.ExtraUsage, &extra) == nil {
		u.ExtraUsageEnabled = extra.Enabled
	}
	for _, limit := range body.Limits {
		if limit.Kind != "weekly_scoped" {
			continue
		}
		model := strings.TrimSpace(limit.Scope.Model.DisplayName)
		used, valid := percent(limit.Percent)
		reset, ok := optionalReset(limit.Reset)
		if normalizeScopeToken(model) == "" || !valid || !ok {
			return nil, errors.New("malformed Claude scoped usage window")
		}
		u.Scoped = append(u.Scoped, ScopedLimit{Model: model, UsedPercent: used, ResetsAt: reset})
	}
	return u, nil
}

type codexWindow struct {
	Used    json.Number  `json:"used_percent"`
	Reset   *json.Number `json:"reset_at"`
	Seconds json.Number  `json:"limit_window_seconds"`
}

// ParseCodexUsage parses ChatGPT/Codex's wham/usage JSON response.
func ParseCodexUsage(raw []byte) (*Usage, error) {
	var body struct {
		Plan string `json:"plan_type"`
		Rate struct {
			Allowed   *bool        `json:"allowed"`
			Reached   *bool        `json:"limit_reached"`
			Primary   *codexWindow `json:"primary_window"`
			Secondary *codexWindow `json:"secondary_window"`
		} `json:"rate_limit"`
		Credits map[string]json.RawMessage `json:"credits"`
		Resets  struct {
			Applicable *json.Number `json:"applicable_available_count"`
			Available  *json.Number `json:"available_count"`
		} `json:"rate_limit_reset_credits"`
	}
	if json.Unmarshal(raw, &body) != nil {
		return nil, errors.New("malformed Codex usage response")
	}
	r := body.Rate
	if r.Allowed == nil && r.Reached == nil && r.Primary == nil && r.Secondary == nil {
		return nil, errors.New("missing Codex rate limit")
	}
	u := &Usage{Provider: ProviderCodex, Plan: body.Plan,
		LimitReached: r.Allowed != nil && !*r.Allowed || r.Reached != nil && *r.Reached}
	// Plan types can swap primary and secondary. Two windows for the same
	// role are ambiguous and must not overwrite one another.
	for _, w := range []*codexWindow{r.Primary, r.Secondary} {
		if w == nil {
			continue
		}
		used, valid := percent(w.Used)
		seconds, err := w.Seconds.Int64()
		if !valid || err != nil || seconds <= 0 {
			return nil, errors.New("malformed Codex usage window")
		}
		target := &u.Weekly
		if seconds < daySeconds {
			target = &u.Session
		}
		if *target != nil {
			return nil, errors.New("ambiguous Codex usage windows")
		}
		window := &UsageWindow{UsedPercent: used, PeriodSeconds: seconds}
		if w.Reset != nil {
			ms, err := w.Reset.Int64()
			if err != nil || ms <= 0 {
				return nil, errors.New("malformed Codex reset timestamp")
			}
			if ms < 1_000_000_000_000 { // native seconds, or legacy milliseconds
				ms *= 1000
			}
			if ms > 253402300799999 { // last millisecond in year 9999
				return nil, errors.New("malformed Codex reset timestamp")
			}
			window.ResetsAt = &ms
		}
		*target = window
	}
	if body.Credits != nil {
		c := &CreditInfo{}
		for key, field := range map[string]*bool{
			"has_credits": &c.HasCredits, "unlimited": &c.Unlimited, "overage_limit_reached": &c.OverageLimitReached,
		} {
			if raw, exists := body.Credits[key]; exists && (string(raw) == "null" || json.Unmarshal(raw, field) != nil) {
				return nil, errors.New("malformed Codex credit permission")
			}
		}
		if b := body.Credits["balance"]; b != nil && string(b) != "null" {
			var n json.Number
			if json.Unmarshal(b, &n) != nil {
				return nil, errors.New("malformed Codex credit balance")
			}
			balance, err := n.Float64()
			if err != nil || balance < 0 {
				return nil, errors.New("malformed Codex credit balance")
			}
			c.Balance = &balance
		}
		u.Credits = c
	}
	// OpenAI documents the plain count as the one that holds. The other has read zero on
	// accounts whose resets worked, and would hide them until they had expired.
	count := body.Resets.Available
	if count == nil {
		count = body.Resets.Applicable
	}
	// A partial usage response cannot confirm that a banked reset was spent.
	u.ResetCountUnknown = count == nil
	if count != nil {
		n, err := count.Int64()
		if err != nil || n < 0 || n > 1<<53-1 || int64(int(n)) != n {
			return nil, errors.New("malformed Codex banked reset count")
		}
		u.BankedResets = int(n)
	}
	return u, nil
}

type googleQuota struct {
	Fraction *json.Number `json:"remainingFraction"`
	Reset    *string      `json:"resetTime"`
}

func (q googleQuota) usage() (UsageWindow, bool) {
	reset, ok := optionalReset(q.Reset)
	if !ok || q.Fraction == nil && reset == nil {
		return UsageWindow{}, false
	}
	// Google omits zero fractions on exhausted buckets with a reset.
	var remaining float64
	if q.Fraction != nil {
		var err error
		remaining, err = q.Fraction.Float64()
		if err != nil || remaining < 0 || remaining > 1 {
			return UsageWindow{}, false
		}
	}
	return UsageWindow{UsedPercent: math.Round((1-remaining)*1e6) / 1e4, ResetsAt: reset}, true
}

func geminiModel(id string) bool {
	return strings.HasPrefix(id, "gemini-") && len(id) > len("gemini-") && !strings.HasSuffix(id, "-disabled")
}

// ParseAntigravityUsage returns per-model quotas. Only a separate project
// summary can identify Google's actual five-hour and weekly windows.
func ParseAntigravityUsage(raw []byte) (*Usage, error) {
	var body struct {
		Models map[string]json.RawMessage `json:"models"`
	}
	if json.Unmarshal(raw, &body) != nil {
		return nil, errors.New("malformed Google model quotas")
	}
	u := &Usage{Provider: ProviderAntigravity}
	for id, raw := range body.Models {
		if !geminiModel(id) {
			continue
		}
		var entry struct {
			Disabled bool         `json:"disabled"`
			Quota    *googleQuota `json:"quotaInfo"`
		}
		if json.Unmarshal(raw, &entry) != nil {
			return nil, errors.New("malformed Google model quota")
		}
		if entry.Disabled || entry.Quota == nil {
			continue
		}
		w, ok := entry.Quota.usage()
		if !ok {
			return nil, errors.New("malformed Google model quota")
		}
		u.Scoped = append(u.Scoped, ScopedLimit{Model: id, UsedPercent: w.UsedPercent, ResetsAt: w.ResetsAt})
	}
	if len(u.Scoped) == 0 {
		return nil, errors.New("missing Google model quota evidence")
	}
	sort.Slice(u.Scoped, func(i, j int) bool { return u.Scoped[i].Model < u.Scoped[j].Model })
	for _, sc := range u.Scoped {
		u.SupportedModels = append(u.SupportedModels, sc.Model)
		u.Windows = append(u.Windows, SubscriptionWindow{ID: sc.Model, Label: sc.Model, Kind: "model", UsedPercent: sc.UsedPercent, ResetsAt: sc.ResetsAt})
	}
	return u, nil
}

func parseAntigravityAllowances(raw []byte) []SubscriptionWindow {
	var body struct {
		Groups []json.RawMessage `json:"groups"`
	}
	if json.Unmarshal(raw, &body) != nil {
		return nil
	}
	if body.Groups == nil {
		body.Groups = []json.RawMessage{raw}
	}
	var windows []SubscriptionWindow
	type bucket struct{ id, kind string }
	seen := make(map[bucket]int)
	for _, group := range body.Groups {
		var g struct {
			Buckets []json.RawMessage `json:"buckets"`
		}
		if json.Unmarshal(group, &g) != nil {
			continue
		}
		for _, raw := range g.Buckets {
			var b struct {
				googleQuota
				ID       string `json:"bucketId"`
				Window   string `json:"window"`
				Disabled bool   `json:"disabled"`
			}
			if json.Unmarshal(raw, &b) != nil || b.Disabled || !geminiModel(b.ID) {
				continue
			}
			quota, ok := b.usage()
			if !ok {
				continue
			}
			family := "Gemini"
			if strings.HasPrefix(b.ID, "gemini-argon-") {
				family = "Gemini Argon"
			} else if strings.HasPrefix(b.ID, "gemini-carbon-") {
				family = "Gemini Carbon"
			}
			w := SubscriptionWindow{ID: b.ID, UsedPercent: quota.UsedPercent, ResetsAt: quota.ResetsAt}
			switch b.Window {
			case "5h":
				w.Kind, w.Label = "session", family+" · 5-hour"
			case "weekly":
				w.Kind, w.Label = "weekly", family+" · Weekly"
			default:
				continue
			}
			key := bucket{w.ID, w.Kind}
			if i, found := seen[key]; found {
				// Repeated evidence cannot restore headroom or postpone a recheck.
				prev := &windows[i]
				prev.UsedPercent = max(prev.UsedPercent, w.UsedPercent)
				prev.ResetsAt = earlierReset(prev.ResetsAt, w.ResetsAt)
			} else {
				seen[key] = len(windows)
				windows = append(windows, w)
			}
		}
	}
	sort.SliceStable(windows, func(i, j int) bool { return windows[i].Kind < windows[j].Kind })
	return windows
}

// ParseXAIUsage parses Grok's credit billing period. Older proxies exposed a
// flat payload, which still needs an explicit period and usable percentage.
func ParseXAIUsage(raw []byte) (*Usage, error) {
	var body struct {
		Config json.RawMessage `json:"config"`
		Used   json.Number     `json:"used_percent"`
		Reset  string          `json:"resets_at"`
		Period string          `json:"period"`
	}
	malformed := errors.New("malformed xAI usage window")
	if json.Unmarshal(raw, &body) != nil {
		return nil, malformed
	}
	kind := strings.ToLower(body.Period)
	var startsAt *int64
	var reset time.Time
	if body.Config != nil {
		var config struct {
			Used   json.RawMessage `json:"creditUsagePercent"`
			Period struct {
				Type  string `json:"type"`
				Start string `json:"start"`
				End   string `json:"end"`
			} `json:"currentPeriod"`
		}
		if json.Unmarshal(body.Config, &config) != nil {
			return nil, malformed
		}
		switch config.Period.Type {
		case "USAGE_PERIOD_TYPE_WEEKLY":
			kind = "weekly"
		case "USAGE_PERIOD_TYPE_MONTHLY":
			kind = "monthly"
		default:
			return nil, malformed
		}
		start, ok := providerTime(config.Period.Start)
		end, valid := providerTime(config.Period.End)
		if !ok || !valid || !start.Before(end) {
			return nil, malformed
		}
		startMs := start.UnixMilli()
		startsAt, reset = &startMs, end
		// A valid new billing period can omit its zero percent value.
		if config.Used == nil {
			body.Used = "0"
		} else if string(config.Used) == "null" || json.Unmarshal(config.Used, &body.Used) != nil {
			return nil, malformed
		}
	} else {
		var ok bool
		reset, ok = providerTime(body.Reset)
		if !ok || kind != "weekly" && kind != "monthly" {
			return nil, malformed
		}
	}
	used, valid := percent(body.Used)
	if !valid {
		return nil, malformed
	}
	ms := reset.UnixMilli()
	w := SubscriptionWindow{ID: "subscription", Kind: kind, StartsAt: startsAt, UsedPercent: used, ResetsAt: &ms}
	u := &Usage{Provider: ProviderXAI}
	if kind == "weekly" {
		w.Label = "Weekly"
		u.Weekly = &UsageWindow{UsedPercent: used, ResetsAt: &ms}
	} else {
		w.Label = "Monthly"
		u.Scoped = []ScopedLimit{{Model: w.Label, UsedPercent: used, ResetsAt: &ms}}
	}
	u.Windows = []SubscriptionWindow{w}
	return u, nil
}
