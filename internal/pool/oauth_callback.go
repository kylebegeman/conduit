package pool

import (
	"context"
	"encoding/json"
	"errors"
	"html/template"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"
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

// ServeLogin waits for the browser on this computer's loopback interface. The provider
// redirects to localhost, and some browsers try only its IPv6 address. IPv4 alone keeps
// working on computers without IPv6. Never bind a wildcard address.
func ServeLogin(listen func(network, addr string) (net.Listener, error), port string, handler http.Handler) (*http.Server, error) {
	ln, err := listen("tcp4", "127.0.0.1:"+port)
	if err != nil {
		return nil, err
	}
	srv := &http.Server{
		Handler:           handler,
		ReadHeaderTimeout: 5 * time.Second,
		IdleTimeout:       5 * time.Second,
		MaxHeaderBytes:    16 << 10,
	}
	go func() { _ = srv.Serve(ln) }()
	if ln6, err := listen("tcp6", "[::1]:"+port); err == nil {
		go func() { _ = srv.Serve(ln6) }()
	}
	return srv, nil
}

// LoginCallbackHandler receives the CLI browser redirect on loopback. Only
// submit the exact endpoint and state for this invocation of the CLI.
func LoginCallbackHandler(redirect, state string, submit func(string) bool) http.Handler {
	return LoginCallbackPage(redirect, state, "your terminal", "", submit)
}

// LoginCallbackPage is the same receiver with a named place to return to: the
// terminal for the CLI, Conduit for a sign-in started from the dashboard. With
// a dashboard address in next, the browser goes straight back there instead,
// which also takes the one-time code out of the address bar.
func LoginCallbackPage(redirect, state, back, next string, submit func(string) bool) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		h.Set("Cache-Control", "no-store")
		h.Set("Referrer-Policy", "no-referrer")
		h.Set("X-Content-Type-Options", "nosniff")
		// This address still carries the one-time code. Load nothing, run nothing.
		h.Set("Content-Security-Policy", "default-src 'none'; style-src 'unsafe-inline'; base-uri 'none'; form-action 'none'; frame-ancestors 'none'")
		h.Set("Content-Type", "text/html; charset=utf-8")
		q, ok := callbackValues(r.URL.RawQuery, state)
		page := callbackMessage{Title: "Conduit has your sign-in", Text: "It is being checked now. You can close this tab and go back to " + back + "."}
		status := http.StatusOK
		switch {
		case r.Method != http.MethodGet || "http://"+r.Host+r.URL.EscapedPath() != redirect || !ok:
			status = http.StatusBadRequest
			page = callbackMessage{Title: "This is not the sign-in Conduit is waiting for", Text: "Go back to " + back + " and start again."}
		case !submit(redirect + "?" + q.Encode()):
			status = http.StatusBadGateway
			page = callbackMessage{Title: "Conduit could not use this sign-in", Text: "Nothing was connected. Go back to " + back + " and start again."}
		case next != "":
			http.Redirect(w, r, next, http.StatusSeeOther)
			return
		case q.Has("error"):
			page = callbackMessage{Title: "Sign-in was not approved", Text: "Nothing was connected. Go back to " + back + " if you want to try again."}
		}
		w.WriteHeader(status)
		_ = callbackTemplate.Execute(w, page)
	})
}

type callbackMessage struct{ Title, Text string }

var callbackTemplate = template.Must(template.New("callback").Parse(`<!doctype html>
<html lang="en">
<meta charset="utf-8">
<meta name="viewport" content="width=device-width, initial-scale=1">
<title>{{.Title}}</title>
<style>
:root { color-scheme: light dark; --page: #f0eff1; --ink: #27222b; --quiet: #68616e; --byte: #8660ee; --face: #1f1237 }
@media (prefers-color-scheme: dark) { :root { --page: #1a1720; --ink: #eee9f1; --quiet: #b5aabb; --byte: #c4a1ff } }
body { margin: 0; min-height: 100vh; display: grid; place-content: center; padding: 24px; box-sizing: border-box; background: var(--page); color: var(--ink); font: 400 16px/1.55 ui-sans-serif, system-ui, sans-serif }
main { max-width: 26rem }
svg { width: 48px; height: 40px }
h1 { margin: 20px 0 8px; font-size: 28px; line-height: 1.15; font-weight: 650; letter-spacing: -.02em; text-wrap: balance }
p { margin: 0; color: var(--quiet) }
</style>
<main>
<svg viewBox="0 0 12 10" shape-rendering="crispEdges" aria-hidden="true"><path fill="var(--byte)" d="M1 0H2V1H3V2H9V1H10V0H11V3H12V7H11V8H10V9H11V10H9V9H8V8H4V9H3V10H1V9H2V8H1V7H0V3H1Z"/><path fill="var(--face)" d="M2 4H4V6H2ZM8 4H10V6H8ZM4 6H8V7H4Z"/></svg>
<h1>{{.Title}}</h1>
<p>{{.Text}}</p>
</main>
</html>
`))
