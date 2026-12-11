package pool

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"time"
)

const (
	mgmtTimeout      = 20 * time.Second
	maxMgmtRespBytes = 8 << 20
	claudeUsageURL   = "https://api.anthropic.com/api/oauth/usage"
	codexUsageURL    = "https://chatgpt.com/backend-api/wham/usage"
	codexCreditsURL  = "https://chatgpt.com/backend-api/wham/rate-limit-reset-credits"
	xaiBillingURL    = "https://cli-chat-proxy.grok.com/v1/billing?format=credits"
	daySeconds       = 86400
)

// RateLimitedError signals an upstream 429 on a provider usage endpoint.
type RateLimitedError struct {
	RetryAfter time.Duration
}

func (e *RateLimitedError) Error() string { return "usage: upstream HTTP 429 (rate limited)" }

// LoginRejectedError signals an upstream 401/403 requiring re-login.
type LoginRejectedError struct {
	Provider Provider
	Status   int
}

func (e *LoginRejectedError) Error() string {
	return fmt.Sprintf("login rejected (HTTP %d); re-login required for %s", e.Status, e.Provider)
}

// Credential is a non-secret account entry returned by CLIProxyAPI /v8/management/credentials.
type Credential struct {
	Name             string
	AuthIndex        string
	Provider         Provider
	Email            string
	Priority         int
	Disabled         bool
	WebSockets       bool
	ProxyUnavailable bool
	Cooldowns        []ProxyCooldown
	ChatGPTAccountID string
	ProjectID        string
}

// CredentialPatch updates routing fields on a CLIProxyAPI credential.
// ExcludedModels is a pointer so an explicit empty slice marshals as "excluded_models":[]
// to clear prior exclusions upstream, while nil omits the field.
type CredentialPatch struct {
	Name           string    `json:"name"`
	Priority       *int      `json:"priority,omitempty"`
	ExcludedModels *[]string `json:"excluded_models,omitempty"`
	WebSockets     *bool     `json:"websockets,omitempty"`
}

// ManagementClient talks to CLIProxyAPI v8's /v8/management API on loopback.
// OAuth tokens never leave CLIProxyAPI: usage endpoints are invoked via api-call
// using the $TOKEN$ placeholder.
type ManagementClient struct {
	base   string
	key    string
	client *http.Client
}

// NewManagementClient creates a CLIProxyAPI v8 management client.
func NewManagementClient(rootURL, managementKey string, httpClient *http.Client) *ManagementClient {
	if httpClient == nil {
		httpClient = &http.Client{Timeout: mgmtTimeout}
	}
	base := strings.TrimRight(rootURL, "/")
	base = strings.TrimSuffix(base, "/v1")
	return &ManagementClient{
		base:   base + "/v8/management",
		key:    managementKey,
		client: httpClient,
	}
}

func (m *ManagementClient) doJSON(ctx context.Context, method, path string, body any) ([]byte, error) {
	var bodyReader io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			return nil, err
		}
		bodyReader = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, method, m.base+path, bodyReader)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+m.key)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := m.client.Do(req)
	if err != nil {
		return nil, err
	}
	defer func() { _ = resp.Body.Close() }()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, maxMgmtRespBytes+1))
	if err != nil {
		return nil, err
	}
	if len(raw) > maxMgmtRespBytes {
		return nil, fmt.Errorf("%s %s: response too large", method, path)
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, fmt.Errorf("%s %s: HTTP %d", method, strings.Split(path, "?")[0], resp.StatusCode)
	}
	return raw, nil
}

// Credentials fetches all supported provider credentials from CLIProxyAPI.
func (m *ManagementClient) Credentials(ctx context.Context) ([]Credential, error) {
	raw, err := m.doJSON(ctx, http.MethodGet, "/credentials", nil)
	if err != nil {
		return nil, err
	}
	var payload struct {
		Files []struct {
			Name        string `json:"name"`
			AuthIndex   string `json:"auth_index"`
			Provider    string `json:"provider"`
			Email       string `json:"email"`
			Priority    int    `json:"priority"`
			Disabled    bool   `json:"disabled"`
			WebSockets  bool   `json:"websockets"`
			Unavailable bool   `json:"unavailable"`
			ProjectID   string `json:"project_id"`
			IDToken     *struct {
				ChatGPTAccountID string `json:"chatgpt_account_id"`
			} `json:"id_token"`
			Cooldowns []struct {
				Scope      string `json:"scope"`
				ModelKey   string `json:"model_key"`
				RetryAt    string `json:"retry_at"`
				HTTPStatus int    `json:"http_status"`
			} `json:"cooldowns"`
		} `json:"files"`
	}
	if err := json.Unmarshal(raw, &payload); err != nil {
		return nil, errors.New("malformed credential list")
	}
	out := make([]Credential, 0, len(payload.Files))
	for _, f := range payload.Files {
		if !IsValidProvider(f.Provider) || f.Name == "" || f.AuthIndex == "" {
			continue
		}
		var cds []ProxyCooldown
		for _, c := range f.Cooldowns {
			t, err := time.Parse(time.RFC3339, c.RetryAt)
			if err != nil {
				continue
			}
			reason := "temporary-unavailability"
			if c.HTTPStatus == 429 {
				reason = "rate-limit"
			} else if c.HTTPStatus == 401 || c.HTTPStatus == 403 {
				reason = "authorization"
			}
			cds = append(cds, ProxyCooldown{
				Scope:   c.Scope,
				Model:   c.ModelKey,
				RetryAt: t.UnixMilli(),
				Reason:  reason,
			})
		}
		acctID := ""
		if f.IDToken != nil {
			acctID = f.IDToken.ChatGPTAccountID
		}
		out = append(out, Credential{
			Name:             f.Name,
			AuthIndex:        f.AuthIndex,
			Provider:         Provider(f.Provider),
			Email:            f.Email,
			Priority:         f.Priority,
			Disabled:         f.Disabled,
			WebSockets:       f.WebSockets,
			ProxyUnavailable: f.Unavailable,
			Cooldowns:        cds,
			ChatGPTAccountID: acctID,
			ProjectID:        f.ProjectID,
		})
	}
	return out, nil
}

// Models fetches the model IDs currently exposed by one credential.
func (m *ManagementClient) Models(ctx context.Context, name string) ([]string, error) {
	raw, err := m.doJSON(ctx, http.MethodGet, "/credentials/models?name="+url.QueryEscape(name), nil)
	if err != nil {
		return nil, err
	}
	var payload struct {
		Models []struct {
			ID string `json:"id"`
		} `json:"models"`
	}
	if err := json.Unmarshal(raw, &payload); err != nil {
		return nil, errors.New("malformed model catalog")
	}
	ids := make([]string, 0, len(payload.Models))
	for _, item := range payload.Models {
		if item.ID != "" {
			ids = append(ids, item.ID)
		}
	}
	return ids, nil
}

// Patch updates priority, excluded_models, or websockets on a credential.
func (m *ManagementClient) Patch(ctx context.Context, patch CredentialPatch) error {
	_, err := m.doJSON(ctx, http.MethodPatch, "/credentials/fields", patch)
	return err
}

// StartLogin initiates an OAuth login session via CLIProxyAPI.
func (m *ManagementClient) StartLogin(ctx context.Context, provider Provider, name string) (authURL, state, userCode string, err error) {
	q := url.Values{"provider": {string(provider)}}
	if name != "" {
		q.Set("name", name)
	}
	raw, err := m.doJSON(ctx, http.MethodGet, "/oauth/auth-url?"+q.Encode(), nil)
	if err != nil {
		return "", "", "", err
	}
	var resp struct {
		URL      string `json:"url"`
		State    string `json:"state"`
		UserCode string `json:"user_code"`
	}
	if err := json.Unmarshal(raw, &resp); err != nil || resp.URL == "" || resp.State == "" {
		return "", "", "", errors.New("provider sign-in could not be started")
	}
	parsed, err := url.Parse(resp.URL)
	if err != nil || parsed.Scheme != "https" {
		return "", "", "", errors.New("provider returned an unsafe sign-in address")
	}
	return resp.URL, resp.State, resp.UserCode, nil
}

// LoginStatus polls an in-progress OAuth login session.
func (m *ManagementClient) LoginStatus(ctx context.Context, state string) (status, account string, err error) {
	raw, err := m.doJSON(ctx, http.MethodGet, "/oauth/status?state="+url.QueryEscape(state), nil)
	if err != nil {
		return "", "", err
	}
	var resp struct {
		Status  string `json:"status"`
		Account string `json:"account"`
	}
	if err := json.Unmarshal(raw, &resp); err != nil {
		return "", "", errors.New("provider sign-in status unavailable")
	}
	return resp.Status, resp.Account, nil
}

// SubmitLogin sends an OAuth localhost callback redirect URL back to CLIProxyAPI.
func (m *ManagementClient) SubmitLogin(ctx context.Context, provider Provider, state, callbackURL string) error {
	parsed, err := url.Parse(strings.TrimSpace(callbackURL))
	if err != nil {
		return errors.New("callback URL is not a valid URL")
	}
	host := strings.ToLower(parsed.Hostname())
	if (parsed.Scheme != "http" && parsed.Scheme != "https") ||
		(host != "localhost" && host != "127.0.0.1" && host != "::1") ||
		parsed.Query().Get("state") != state ||
		parsed.Query().Get("code") == "" {
		return errors.New("callback URL does not match this localhost OAuth sign-in")
	}
	_, err = m.doJSON(ctx, http.MethodPost, "/oauth/callback", map[string]string{
		"provider":     string(provider),
		"redirect_url": strings.TrimSpace(callbackURL),
	})
	return err
}

// CancelLogin aborts an in-progress OAuth login session.
func (m *ManagementClient) CancelLogin(ctx context.Context, state string) error {
	_, err := m.doJSON(ctx, http.MethodDelete, "/oauth/session?state="+url.QueryEscape(state), nil)
	return err
}

// RemoveCredential removes a stored OAuth credential by exact filename.
func (m *ManagementClient) RemoveCredential(ctx context.Context, name string) error {
	if strings.TrimSpace(name) == "" || strings.ContainsAny(name, "/\\") {
		return errors.New("invalid credential name")
	}
	_, err := m.doJSON(ctx, http.MethodDelete, "/credentials?name="+url.QueryEscape(name), nil)
	return err
}

// Usage queries the provider's native usage endpoint through CLIProxyAPI's
// tokenized api-call endpoint.
func (m *ManagementClient) Usage(ctx context.Context, cred Credential) (*Usage, error) {
	switch cred.Provider {
	case ProviderClaude:
		body, err := m.apiCall(ctx, cred, http.MethodGet, claudeUsageURL, map[string]string{
			"Authorization":  "Bearer $TOKEN$",
			"anthropic-beta": "oauth-2025-04-20",
		}, "")
		if err != nil {
			return nil, err
		}
		return ParseClaudeUsage(body)
	case ProviderCodex:
		hdrs := map[string]string{
			"Authorization": "Bearer $TOKEN$",
			"OpenAI-Beta":   "codex-1",
			"Originator":    "Codex Desktop",
		}
		if cred.ChatGPTAccountID != "" {
			hdrs["Chatgpt-Account-Id"] = cred.ChatGPTAccountID
		}
		body, err := m.apiCall(ctx, cred, http.MethodGet, codexUsageURL, hdrs, "")
		if err != nil {
			return nil, err
		}
		return ParseCodexUsage(body)
	case ProviderXAI:
		body, err := m.apiCall(ctx, cred, http.MethodGet, xaiBillingURL, map[string]string{
			"Authorization": "Bearer $TOKEN$",
		}, "")
		if err != nil {
			return nil, err
		}
		return ParseXAIUsage(body)
	case ProviderAntigravity:
		hdrs := map[string]string{
			"Authorization": "Bearer $TOKEN$",
			"Content-Type":  "application/json",
			"User-Agent":    "antigravity/hub/2.24.0 (aidev_client; os_type=darwin; arch=arm64)",
		}
		var lastErr error
		for _, host := range []string{"daily-cloudcode-pa.googleapis.com", "cloudcode-pa.googleapis.com"} {
			modelsBody, err := m.apiCall(ctx, cred, http.MethodPost, "https://"+host+"/v1internal:fetchAvailableModels", hdrs, "{}")
			if err != nil {
				var rl *RateLimitedError
				var lr *LoginRejectedError
				if errors.As(err, &rl) || errors.As(err, &lr) {
					return nil, err
				}
				lastErr = err
				continue
			}
			return ParseAntigravityUsage(modelsBody)
		}
		return nil, lastErr
	default:
		return nil, fmt.Errorf("unsupported provider %q", cred.Provider)
	}
}

func (m *ManagementClient) apiCall(ctx context.Context, cred Credential, method, targetURL string, headers map[string]string, data string) ([]byte, error) {
	reqBody := map[string]any{
		"auth_index": cred.AuthIndex,
		"method":     method,
		"url":        targetURL,
		"header":     headers,
	}
	if data != "" {
		reqBody["data"] = data
	}
	raw, err := m.doJSON(ctx, http.MethodPost, "/requests/api-call", reqBody)
	if err != nil {
		return nil, err
	}
	var resp struct {
		StatusCode int             `json:"status_code"`
		Header     map[string]any  `json:"header"`
		Body       json.RawMessage `json:"body"`
	}
	if err := json.Unmarshal(raw, &resp); err != nil {
		return nil, errors.New("usage: malformed api-call response")
	}
	if resp.StatusCode == 401 || (resp.StatusCode == 403 && cred.Provider != ProviderAntigravity) {
		return nil, &LoginRejectedError{Provider: cred.Provider, Status: resp.StatusCode}
	}
	if resp.StatusCode == 429 {
		return nil, &RateLimitedError{RetryAfter: extractRetryAfter(resp.Header)}
	}
	if resp.StatusCode != 200 {
		return nil, fmt.Errorf("usage: upstream HTTP %d", resp.StatusCode)
	}
	// CLIProxyAPI returns body either as a JSON-encoded string or a JSON object.
	var asStr string
	if err := json.Unmarshal(resp.Body, &asStr); err == nil {
		return []byte(asStr), nil
	}
	return resp.Body, nil
}

func extractRetryAfter(headers map[string]any) time.Duration {
	for k, v := range headers {
		if !strings.EqualFold(k, "retry-after") {
			continue
		}
		var raw string
		switch val := v.(type) {
		case string:
			raw = val
		case []any:
			if len(val) > 0 {
				raw, _ = val[0].(string)
			}
		}
		raw = strings.TrimSpace(raw)
		if secs, err := strconv.ParseInt(raw, 10, 64); err == nil && secs > 0 {
			return time.Duration(secs) * time.Second
		}
		if when, err := http.ParseTime(raw); err == nil {
			if d := time.Until(when); d > 0 {
				return d
			}
		}
	}
	return 0
}

// ParseClaudeUsage parses Anthropic's OAuth usage JSON response.
func ParseClaudeUsage(raw []byte) (*Usage, error) {
	var body struct {
		FiveHour *struct {
			Utilization *float64 `json:"utilization"`
			ResetsAt    *string  `json:"resets_at"`
		} `json:"five_hour"`
		SevenDay *struct {
			Utilization *float64 `json:"utilization"`
			ResetsAt    *string  `json:"resets_at"`
		} `json:"seven_day"`
		ExtraUsage *struct {
			IsEnabled *bool `json:"is_enabled"`
		} `json:"extra_usage"`
		Limits []struct {
			Kind     string   `json:"kind"`
			Percent  *float64 `json:"percent"`
			ResetsAt *string  `json:"resets_at"`
			Scope    *struct {
				Model *struct {
					DisplayName string `json:"display_name"`
				} `json:"model"`
			} `json:"scope"`
		} `json:"limits"`
	}
	if err := json.Unmarshal(raw, &body); err != nil {
		return nil, errors.New("malformed Claude usage response")
	}
	u := &Usage{Provider: ProviderClaude}
	if body.ExtraUsage != nil && body.ExtraUsage.IsEnabled != nil {
		v := *body.ExtraUsage.IsEnabled
		u.ExtraUsageEnabled = &v
	}
	if body.FiveHour != nil && body.FiveHour.Utilization != nil {
		u.Session = &UsageWindow{
			UsedPercent: clampPct(*body.FiveHour.Utilization),
			ResetsAt:    parseISO(body.FiveHour.ResetsAt),
		}
	}
	if body.SevenDay != nil && body.SevenDay.Utilization != nil {
		u.Weekly = &UsageWindow{
			UsedPercent: clampPct(*body.SevenDay.Utilization),
			ResetsAt:    parseISO(body.SevenDay.ResetsAt),
		}
	}
	for _, lim := range body.Limits {
		if lim.Kind != "weekly_scoped" || lim.Percent == nil || lim.Scope == nil || lim.Scope.Model == nil || lim.Scope.Model.DisplayName == "" {
			continue
		}
		u.Scoped = append(u.Scoped, ScopedLimit{
			Model:       lim.Scope.Model.DisplayName,
			UsedPercent: clampPct(*lim.Percent),
			ResetsAt:    parseISO(lim.ResetsAt),
		})
	}
	return u, nil
}

// ParseCodexUsage parses ChatGPT/Codex's wham/usage JSON response.
func ParseCodexUsage(raw []byte) (*Usage, error) {
	type winShape struct {
		UsedPercent        *float64 `json:"used_percent"`
		ResetAt            *int64   `json:"reset_at"`
		LimitWindowSeconds *int64   `json:"limit_window_seconds"`
	}
	var body struct {
		PlanType  string `json:"plan_type"`
		RateLimit *struct {
			Allowed         *bool     `json:"allowed"`
			LimitReached    *bool     `json:"limit_reached"`
			PrimaryWindow   *winShape `json:"primary_window"`
			SecondaryWindow *winShape `json:"secondary_window"`
		} `json:"rate_limit"`
		Credits *struct {
			HasCredits          bool `json:"has_credits"`
			Unlimited           bool `json:"unlimited"`
			Balance             any  `json:"balance"`
			OverageLimitReached bool `json:"overage_limit_reached"`
		} `json:"credits"`
		RateLimitResetCredits *struct {
			AvailableCount int `json:"available_count"`
		} `json:"rate_limit_reset_credits"`
	}
	if err := json.Unmarshal(raw, &body); err != nil || body.RateLimit == nil {
		return nil, errors.New("malformed Codex usage response")
	}
	u := &Usage{
		Provider: ProviderCodex,
		Plan:     body.PlanType,
	}
	if body.RateLimit.LimitReached != nil && *body.RateLimit.LimitReached {
		u.LimitReached = true
	} else if body.RateLimit.Allowed != nil && !*body.RateLimit.Allowed {
		u.LimitReached = true
	}
	for _, w := range []*winShape{body.RateLimit.PrimaryWindow, body.RateLimit.SecondaryWindow} {
		if w == nil || w.UsedPercent == nil || w.LimitWindowSeconds == nil || *w.LimitWindowSeconds <= 0 {
			continue
		}
		uw := &UsageWindow{UsedPercent: clampPct(*w.UsedPercent)}
		if w.ResetAt != nil && *w.ResetAt > 0 {
			ms := *w.ResetAt
			if ms < 1_000_000_000_000 {
				ms *= 1000
			}
			uw.ResetsAt = &ms
		}
		if *w.LimitWindowSeconds < daySeconds {
			u.Session = uw
		} else {
			u.Weekly = uw
		}
	}
	if body.Credits != nil {
		ci := &CreditInfo{
			HasCredits:          body.Credits.HasCredits,
			Unlimited:           body.Credits.Unlimited,
			OverageLimitReached: body.Credits.OverageLimitReached,
		}
		switch b := body.Credits.Balance.(type) {
		case float64:
			ci.Balance = &b
		case string:
			if v, err := strconv.ParseFloat(strings.TrimSpace(b), 64); err == nil {
				ci.Balance = &v
			}
		}
		u.Credits = ci
	}
	if body.RateLimitResetCredits != nil {
		u.BankedResets = body.RateLimitResetCredits.AvailableCount
	}
	return u, nil
}

// ParseAntigravityUsage parses Google Antigravity's fetchAvailableModels quota payload.
func ParseAntigravityUsage(raw []byte) (*Usage, error) {
	var body struct {
		Models map[string]struct {
			QuotaInfo *struct {
				RemainingFraction *float64 `json:"remainingFraction"`
				ResetTime         *string  `json:"resetTime"`
			} `json:"quotaInfo"`
		} `json:"models"`
	}
	if err := json.Unmarshal(raw, &body); err != nil {
		return nil, errors.New("malformed Antigravity usage response")
	}
	u := &Usage{Provider: ProviderAntigravity}
	for id, info := range body.Models {
		if id == "" {
			continue
		}
		u.SupportedModels = append(u.SupportedModels, id)
		if info.QuotaInfo != nil && info.QuotaInfo.RemainingFraction != nil {
			used := clampPct((1.0 - *info.QuotaInfo.RemainingFraction) * 100.0)
			u.Scoped = append(u.Scoped, ScopedLimit{
				Model:       id,
				UsedPercent: used,
				ResetsAt:    parseISO(info.QuotaInfo.ResetTime),
			})
		}
	}
	sort.Strings(u.SupportedModels)
	sort.Slice(u.Scoped, func(i, j int) bool { return u.Scoped[i].Model < u.Scoped[j].Model })
	// Synthesize a summary Weekly window from the tightest usable scoped model quota
	// (or the earliest-resetting exhausted quota when all are at 100%) so dashboard
	// allowance views show Google accounts consistently with other providers.
	if len(u.Scoped) > 0 {
		var best *ScopedLimit
		for i := range u.Scoped {
			sc := &u.Scoped[i]
			if sc.UsedPercent >= FullPercent {
				continue
			}
			if best == nil || sc.UsedPercent > best.UsedPercent ||
				(sc.UsedPercent == best.UsedPercent && resetBefore(sc.ResetsAt, best.ResetsAt)) {
				best = sc
			}
		}
		if best == nil {
			for i := range u.Scoped {
				sc := &u.Scoped[i]
				if best == nil || resetBefore(sc.ResetsAt, best.ResetsAt) {
					best = sc
				}
			}
		}
		if best != nil {
			u.Weekly = &UsageWindow{
				UsedPercent: best.UsedPercent,
				ResetsAt:    best.ResetsAt,
			}
		}
	}
	return u, nil
}

func resetBefore(a, b *int64) bool {
	if a == nil {
		return false
	}
	if b == nil {
		return true
	}
	return *a < *b
}

// ParseXAIUsage parses xAI Grok billing/credit period payload.
func ParseXAIUsage(raw []byte) (*Usage, error) {
	var body struct {
		UsedPercent *float64 `json:"used_percent"`
		ResetsAt    *string  `json:"resets_at"`
		Period      string   `json:"period"`
	}
	if err := json.Unmarshal(raw, &body); err != nil {
		return nil, errors.New("malformed xAI usage response")
	}
	u := &Usage{Provider: ProviderXAI}
	if body.UsedPercent != nil {
		kind := "weekly"
		label := "Weekly"
		if strings.EqualFold(body.Period, "monthly") {
			kind = "monthly"
			label = "Monthly"
		}
		w := SubscriptionWindow{
			ID:          kind,
			Label:       label,
			Kind:        kind,
			UsedPercent: clampPct(*body.UsedPercent),
			ResetsAt:    parseISO(body.ResetsAt),
		}
		u.Windows = append(u.Windows, w)
		u.Weekly = &UsageWindow{UsedPercent: w.UsedPercent, ResetsAt: w.ResetsAt}
	}
	return u, nil
}

func clampPct(v float64) float64 {
	if math.IsNaN(v) || v < 0 {
		return 0
	}
	if v > 100 {
		return 100
	}
	return v
}

func parseISO(raw *string) *int64 {
	if raw == nil || strings.TrimSpace(*raw) == "" {
		return nil
	}
	t, err := time.Parse(time.RFC3339, strings.TrimSpace(*raw))
	if err != nil {
		return nil
	}
	ms := t.UnixMilli()
	return &ms
}
