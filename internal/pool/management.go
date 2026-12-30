package pool

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/kylebegeman/conduit/internal/jsonscan"
	"github.com/kylebegeman/conduit/internal/retryafter"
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

// RateLimitedError requests a pause in quota collection. A 5xx with an
// explicit retry interval is temporary unavailability, not quota exhaustion.
type RateLimitedError struct {
	RetryAfter time.Duration
	Status     int
}

func (e *RateLimitedError) Error() string {
	if e.Status >= 500 {
		return fmt.Sprintf("usage: upstream HTTP %d (temporarily unavailable)", e.Status)
	}
	return "usage: upstream HTTP 429 (rate limited)"
}

// UnavailableError is a failed read that is no evidence against the account: the network,
// the engine or the provider was not working.
type UnavailableError struct {
	detail string
	// Unreached means that no answer came back, so there is nobody to back off from.
	Unreached bool
	// Unrenewed means that the sign-in ran out and could not be renewed. That can be the
	// network as well as the sign-in, so an old reading does not stand in for it.
	Unrenewed bool
}

func (e *UnavailableError) Error() string { return e.detail }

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
	RuntimeOnly      bool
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
	logins oauthSessions
}

// NewManagementClient creates a CLIProxyAPI v8 management client.
func NewManagementClient(rootURL, managementKey string, httpClient *http.Client) *ManagementClient {
	if httpClient == nil {
		var transport http.RoundTripper
		if base, ok := http.DefaultTransport.(*http.Transport); ok && base != nil {
			cloned := base.Clone()
			if cloned.MaxIdleConnsPerHost < 8 {
				cloned.MaxIdleConnsPerHost = 8
			}
			transport = cloned
		}
		httpClient = &http.Client{Timeout: mgmtTimeout, Transport: transport}
	}
	// Management requests can contain callback URLs and private credential
	// identifiers. No SDK operation needs to replay them at a redirect target.
	client := *httpClient
	client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	base := strings.TrimRight(rootURL, "/")
	base = strings.TrimSuffix(base, "/v1")
	return &ManagementClient{
		base:   base + "/v8/management",
		key:    managementKey,
		client: &client,
	}
}

func (m *ManagementClient) doJSON(ctx context.Context, method, path string, body any) ([]byte, error) {
	return m.doJSONWithLoginID(ctx, method, path, body, "")
}

func (m *ManagementClient) doJSONWithLoginID(ctx context.Context, method, path string, body any, loginID string) ([]byte, error) {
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
		return nil, errors.New("invalid management endpoint")
	}
	req.Header.Set("Authorization", "Bearer "+m.key)
	if loginID != "" {
		req.Header.Set(loginIDHeader, loginID)
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := m.client.Do(req)
	if err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		// url.Error would include the full private management URL and query.
		return nil, &UnavailableError{detail: "management request failed", Unreached: true}
	}
	defer func() { _ = resp.Body.Close() }()
	// The management endpoint itself can ask us to wait before it has
	// produced a provider envelope. Do not retry it via another quota host.
	if path == "/requests/api-call" && transientUsageStatus(resp.StatusCode) {
		delay, _ := retryafter.Header(resp.Header, time.Now(), maxBackoff)
		if resp.StatusCode == 429 || delay > 0 {
			return nil, &RateLimitedError{RetryAfter: delay, Status: resp.StatusCode}
		}
	}
	raw, err := io.ReadAll(io.LimitReader(resp.Body, maxMgmtRespBytes+1))
	if err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		// Reader errors can include private transport and provider details.
		return nil, &UnavailableError{detail: "could not read management response"}
	}
	if len(raw) > maxMgmtRespBytes {
		return nil, fmt.Errorf("%s %s: response too large", method, strings.Split(path, "?")[0])
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		detail := fmt.Sprintf("%s %s: HTTP %d", method, strings.Split(path, "?")[0], resp.StatusCode)
		if path == "/requests/api-call" {
			// The engine's own words for a request that got no answer, and for a sign-in it
			// could not renew first. They are compared, never shown.
			var engine struct{ Error string }
			_ = json.Unmarshal(raw, &engine)
			switch {
			case resp.StatusCode >= 500:
				return nil, &UnavailableError{detail: detail, Unreached: engine.Error == "request failed"}
			case resp.StatusCode == http.StatusBadRequest && engine.Error == "auth token refresh failed":
				return nil, &UnavailableError{detail: detail, Unrenewed: true}
			}
		}
		return nil, errors.New(detail)
	}
	return raw, nil
}

// A v8 auth ID identifies the runtime record. Conduit indexes metadata by
// persisted filename, which can differ from that ID.
type credentialFile struct {
	ID          string `json:"id"`
	Source      string `json:"source"`
	RuntimeOnly bool   `json:"runtime_only"`
	Adopted     *bool  `json:"adopted"`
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
}

func (m *ManagementClient) credentialFiles(ctx context.Context) ([]credentialFile, error) {
	raw, err := m.doJSON(ctx, http.MethodGet, "/credentials", nil)
	if err != nil {
		return nil, err
	}
	var payload struct {
		Files []credentialFile `json:"files"`
	}
	if err := json.Unmarshal(raw, &payload); err != nil {
		return nil, errors.New("malformed credential list")
	}
	return payload.Files, nil
}

// Credentials fetches all supported provider credentials from CLIProxyAPI.
func (m *ManagementClient) Credentials(ctx context.Context) ([]Credential, error) {
	files, err := m.credentialFiles(ctx)
	if err != nil {
		return nil, err
	}
	if files == nil {
		return nil, errors.New("malformed credential list")
	}
	out := make([]Credential, 0, len(files))
	names := make(map[string]bool, len(files))
	indexes := make(map[string]bool, len(files))
	for _, f := range files {
		if !IsValidProvider(f.Provider) {
			continue
		}
		if !validCredentialName(f.Name) || strings.TrimSpace(f.AuthIndex) == "" || names[f.Name] || indexes[f.AuthIndex] {
			return nil, errors.New("missing or ambiguous credential identity")
		}
		names[f.Name], indexes[f.AuthIndex] = true, true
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
			RuntimeOnly:      f.RuntimeOnly || (f.Source != "" && f.Source != "file"),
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
	if !validCredentialName(name) {
		return nil, errors.New("invalid credential name")
	}
	raw, err := m.doJSON(ctx, http.MethodGet, "/credentials/models?name="+url.QueryEscape(name), nil)
	if err != nil {
		return nil, err
	}
	var payload struct {
		Models []struct {
			ID string `json:"id"`
		} `json:"models"`
	}
	if err := json.Unmarshal(raw, &payload); err != nil || payload.Models == nil {
		return nil, errors.New("malformed model catalog")
	}
	ids := make([]string, 0, len(payload.Models))
	for _, item := range payload.Models {
		if strings.TrimSpace(item.ID) == "" {
			return nil, errors.New("malformed model catalog")
		}
		ids = append(ids, item.ID)
	}
	return ids, nil
}

// Patch updates priority, excluded_models, or websockets on a credential.
func (m *ManagementClient) Patch(ctx context.Context, patch CredentialPatch) error {
	if !validCredentialName(patch.Name) {
		return errors.New("invalid credential name")
	}
	_, err := m.doJSON(ctx, http.MethodPatch, "/credentials/fields", patch)
	return err
}

// setDisabled changes the stored credential as well as the running SDK's
// scheduler. Supply both identifiers so a stale selection cannot toggle a
// different credential with a similar name.
func (m *ManagementClient) setDisabled(ctx context.Context, cred Credential, disabled bool) error {
	if !validCredentialName(cred.Name) || cred.AuthIndex == "" || cred.RuntimeOnly {
		return errors.New("a stored subscription credential is required")
	}
	raw, err := m.doJSON(ctx, http.MethodPatch, "/credentials/status", map[string]any{
		"name": cred.Name, "auth_index": cred.AuthIndex, "disabled": disabled,
	})
	var result struct {
		Disabled *bool `json:"disabled"`
	}
	if err != nil || json.Unmarshal(raw, &result) != nil || result.Disabled == nil || *result.Disabled != disabled {
		return errors.New("could not confirm the credential status change")
	}
	return nil
}

// RemoveCredential removes a stored OAuth credential by exact filename.
func (m *ManagementClient) RemoveCredential(ctx context.Context, name string) error {
	if !validCredentialName(name) {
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
		body, err := m.apiCall(ctx, cred, http.MethodGet, codexUsageURL, codexHeaders(cred), "")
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
			base := "https://" + host + "/v1internal:"
			models, err := m.apiCall(ctx, cred, http.MethodPost, base+"fetchAvailableModels", hdrs, "{}")
			var usage *Usage
			if err == nil {
				usage, err = ParseAntigravityUsage(models)
			}
			if err != nil {
				var rl *RateLimitedError
				var lr *LoginRejectedError
				if errors.As(err, &rl) || errors.As(err, &lr) || ctx.Err() != nil {
					return nil, err
				}
				lastErr = err
				continue
			}
			// The summary is optional. Only query the project on this credential
			// and the host that supplied its per-model evidence.
			if project := strings.TrimSpace(cred.ProjectID); project != "" {
				data, _ := json.Marshal(map[string]string{"project": project})
				summary, err := m.apiCall(ctx, cred, http.MethodPost, base+"retrieveUserQuotaSummary", hdrs, string(data))
				var rl *RateLimitedError
				if err != nil && (errors.As(err, &rl) || ctx.Err() != nil) {
					return nil, err
				}
				if shared := parseAntigravityAllowances(summary); len(shared) > 0 {
					usage.Windows = shared
				}
			}
			return usage, nil
		}
		return nil, lastErr
	default:
		return nil, fmt.Errorf("unsupported provider %q", cred.Provider)
	}
}

func codexHeaders(cred Credential) map[string]string {
	headers := map[string]string{
		"Authorization": "Bearer $TOKEN$",
		"OpenAI-Beta":   "codex-1",
		"Originator":    "Codex Desktop",
	}
	if cred.ChatGPTAccountID != "" {
		headers["Chatgpt-Account-Id"] = cred.ChatGPTAccountID
	}
	return headers
}

// providerReply is what a provider answered, whatever the status.
type providerReply struct {
	status int
	retry  time.Duration
	body   []byte
}

func (m *ManagementClient) apiCall(ctx context.Context, cred Credential, method, targetURL string, headers map[string]string, data string) ([]byte, error) {
	reply, err := m.send(ctx, cred, method, targetURL, headers, data)
	if err != nil {
		return nil, err
	}
	if reply.status == 401 || (reply.status == 403 && cred.Provider != ProviderAntigravity) {
		return nil, &LoginRejectedError{Provider: cred.Provider, Status: reply.status}
	}
	if reply.status == 429 || reply.retry > 0 {
		return nil, &RateLimitedError{RetryAfter: reply.retry, Status: reply.status}
	}
	if reply.status >= 500 {
		return nil, &UnavailableError{detail: fmt.Sprintf("usage: upstream HTTP %d", reply.status)}
	}
	if reply.status != 200 {
		return nil, fmt.Errorf("usage: upstream HTTP %d", reply.status)
	}
	return reply.body, nil
}

// send makes one call with an account's own sign-in and returns the provider's answer. An
// error means that there was none, which does not prove that the provider did nothing.
func (m *ManagementClient) send(ctx context.Context, cred Credential, method, targetURL string, headers map[string]string, data string) (providerReply, error) {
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
		return providerReply{}, err
	}
	var resp struct {
		StatusCode int             `json:"status_code"`
		Header     map[string]any  `json:"header"`
		Body       json.RawMessage `json:"body"`
	}
	if err := json.Unmarshal(raw, &resp); err != nil {
		return providerReply{}, errors.New("usage: malformed api-call response")
	}
	reply := providerReply{status: resp.StatusCode, body: resp.Body}
	// Map decoding alone keeps the last repeated header. Retain the ordinary 429 backoff even
	// when the supplied timing is ambiguous.
	if transientUsageStatus(resp.StatusCode) && jsonscan.ValidDocument(raw) {
		reply.retry = extractRetryAfter(resp.Header)
	}
	// CLIProxyAPI returns body either as a JSON-encoded string or a JSON object.
	var asStr string
	if err := json.Unmarshal(resp.Body, &asStr); err == nil {
		reply.body = []byte(asStr)
	}
	return reply, nil
}

func transientUsageStatus(status int) bool {
	return status == http.StatusTooManyRequests || status >= 500 && status <= 599
}

func extractRetryAfter(headers map[string]any) time.Duration {
	var raw string
	found := false
	for k, v := range headers {
		if !strings.EqualFold(k, "retry-after") {
			continue
		}
		if found {
			return 0
		}
		found = true
		switch val := v.(type) {
		case string:
			raw = val
		case []any:
			if len(val) == 1 {
				raw, _ = val[0].(string)
			}
		}
	}
	delay, _ := retryafter.Parse(raw, time.Now(), maxBackoff)
	return delay
}
