package pool

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"strings"
)

// LoginRedirect checks the authorization URL and returns the fixed loopback
// endpoint advertised by the SDK. Device and older manual flows have none.
func LoginRedirect(provider Provider, authURL, state string) (string, bool) {
	u, err := url.Parse(authURL)
	if err != nil || u.Scheme != "https" || u.Hostname() == "" || u.User != nil ||
		!IsValidProvider(string(provider)) || !validOAuthState(state) {
		return "", false
	}
	q, err := url.ParseQuery(u.RawQuery)
	if err != nil || (q.Has("state") && (len(q["state"]) != 1 || q.Get("state") != state)) {
		return "", false
	}
	if !q.Has("redirect_uri") {
		return "", true
	}
	// Never bind an arbitrary port supplied by the authorization URL.
	var redirect string
	switch provider {
	case ProviderClaude:
		redirect = "http://localhost:54545/callback"
	case ProviderCodex:
		redirect = "http://localhost:1455/auth/callback"
	case ProviderAntigravity:
		redirect = "http://localhost:51121/oauth-callback"
	default:
		return "", false
	}
	return redirect, q.Has("state") && len(q["redirect_uri"]) == 1 && q.Get("redirect_uri") == redirect
}

// Keep provider error details and unrelated query parameters out of both
// management requests and user-facing errors. A denial must end the polling
// session promptly, just like a failed token exchange.
func callbackValues(rawQuery, state string) (url.Values, bool) {
	q, err := url.ParseQuery(rawQuery)
	if err != nil || len(q["state"]) != 1 || q.Get("state") != state {
		return nil, false
	}
	if q.Has("error") && !q.Has("code") && len(q["error"]) == 1 && q.Get("error") != "" {
		return url.Values{"state": {state}, "error": {"access_denied"}}, true
	}
	if len(q["code"]) != 1 || strings.TrimSpace(q.Get("code")) == "" || q.Has("error") || q.Has("error_description") {
		return nil, false
	}
	return url.Values{"state": {state}, "code": {q.Get("code")}}, true
}

// SubmitLogin forwards a validated loopback callback to the private SDK.
func (m *ManagementClient) SubmitLogin(ctx context.Context, provider Provider, state, callbackURL string) error {
	login, err := m.logins.lookup(state)
	if err != nil || login.status != "" || login.provider != provider || provider == ProviderXAI {
		return ErrLoginState
	}
	invalid := errors.New("callback URL does not match this localhost sign-in")
	u, err := url.Parse(strings.TrimSpace(callbackURL))
	if err != nil || u.User != nil || (u.Scheme != "http" && u.Scheme != "https") {
		return invalid
	}
	switch strings.ToLower(u.Hostname()) {
	case "localhost", "127.0.0.1", "::1":
	default:
		return invalid
	}
	if login.redirect != "" && u.Scheme+"://"+u.Host+u.EscapedPath() != login.redirect {
		return invalid
	}
	q, ok := callbackValues(u.RawQuery, state)
	if !ok {
		return invalid
	}
	raw, err := m.doJSON(ctx, http.MethodPost, "/oauth/callback", map[string]string{
		"provider": string(provider), "state": state, "code": q.Get("code"), "error": q.Get("error"),
	})
	var resp struct {
		Status string `json:"status"`
		OK     bool   `json:"ok"`
	}
	if err != nil || json.Unmarshal(raw, &resp) != nil || (resp.Status != "ok" && !resp.OK) {
		return errors.New("sign-in callback was rejected")
	}
	return nil
}

// LoginCallbackHandler receives the CLI browser redirect on loopback. Only
// submit the exact endpoint and state for this invocation of the CLI.
func LoginCallbackHandler(redirect, state string, submit func(string) bool) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("Referrer-Policy", "no-referrer")
		q, ok := callbackValues(r.URL.RawQuery, state)
		if r.Method != http.MethodGet || "http://"+r.Host+r.URL.EscapedPath() != redirect || !ok {
			http.Error(w, "This callback does not match the active sign-in.", http.StatusBadRequest)
			return
		}
		if !submit(redirect + "?" + q.Encode()) {
			http.Error(w, "Callback rejected. Return to the terminal to continue.", http.StatusBadGateway)
			return
		}
		_, _ = w.Write([]byte("Callback received. Return to the terminal to confirm sign-in."))
	})
}
