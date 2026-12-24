package pool

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"sync"
	"time"
	"unicode"
)

const loginIDHeader = "X-Conduit-Login-ID"

var (
	// ErrLoginState indicates an unknown, malformed or expired local attempt.
	ErrLoginState     = errors.New("invalid or expired sign-in state")
	errLoginStart     = errors.New("provider sign-in could not be started")
	errLoginStatus    = errors.New("provider sign-in status unavailable")
	oauthStatePattern = regexp.MustCompile(`^[A-Za-z0-9_.-]{1,128}$`)
)

func validOAuthState(state string) bool {
	return oauthStatePattern.MatchString(state) && !strings.Contains(state, "..")
}

// The SDK creates the state during auth-url. A separate random request ID
// lets its pre-save hook identify the right attempt even before that response
// arrives. Neither the request nor its headers, code or URL are retained.
type oauthSessions struct {
	mu        sync.Mutex
	byRequest map[string]*oauthSession
}

type oauthSession struct {
	state, label, redirect string
	provider               Provider
	lasts                  time.Duration // how long the engine waits for the person
	expires                time.Time     // when the outcome is forgotten here
	candidate, savedID     string
	status, account        string
	reason                 string // why it failed, from the short list in failureReason
	handled                bool
}

const (
	// The engine waits this long for a browser to come back. A device code has its own time.
	loginLasts = 5 * time.Minute
	// An outcome outlives its attempt. The page that asks may be on a phone that slept.
	loginKept = 30 * time.Minute
)

// find is called with mu held.
func (s *oauthSessions) find(state string) *oauthSession {
	now := time.Now()
	var match *oauthSession
	for id, login := range s.byRequest {
		if !now.Before(login.expires) {
			delete(s.byRequest, id)
		} else if state != "" && login.state == state {
			match = login
		}
	}
	return match
}

func (s *oauthSessions) lookup(state string) (oauthSession, error) {
	if validOAuthState(state) {
		s.mu.Lock()
		defer s.mu.Unlock()
		if login := s.find(state); login != nil {
			return *login, nil
		}
	}
	return oauthSession{}, ErrLoginState
}

// RecordOAuthCredential receives the embedded SDK's WithPostAuthHook observation.
// The hook runs BEFORE persistence. Only a successful status and matching file
// can turn this candidate into a connected account.
func (m *ManagementClient) RecordOAuthCredential(headers http.Header, provider, id string) {
	s := &m.logins
	s.mu.Lock()
	defer s.mu.Unlock()
	login := s.byRequest[headers.Get(loginIDHeader)]
	if login == nil || login.status != "" {
		return
	}
	if string(login.provider) != provider || id == "" || (login.candidate != "" && login.candidate != id) {
		login.status = "failed"
		return
	}
	login.candidate = id
}

// StartLogin initiates a new sign-in. In v8, "name" targets an existing
// credential for recovery. A display label belongs only to Conduit.
func (m *ManagementClient) StartLogin(ctx context.Context, provider Provider, name string) (authURL, state, userCode string, err error) {
	if !IsValidProvider(string(provider)) {
		return "", "", "", errors.New("unsupported sign-in provider")
	}
	label, err := ValidateDisplayName(name)
	if err != nil {
		return "", "", "", err
	}
	id := rand.Text()
	s := &m.logins
	s.mu.Lock()
	if s.byRequest == nil {
		s.byRequest = make(map[string]*oauthSession)
	}
	login := &oauthSession{provider: provider, label: label, lasts: loginLasts, expires: time.Now().Add(loginKept)}
	s.byRequest[id] = login
	s.mu.Unlock()

	raw, err := m.doJSONWithLoginID(ctx, http.MethodGet, "/oauth/auth-url?provider="+string(provider), nil, id)
	var resp struct {
		Status    string `json:"status"`
		URL       string `json:"url"`
		State     string `json:"state"`
		UserCode  string `json:"user_code"`
		ExpiresIn int    `json:"expires_in"`
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if err != nil || json.Unmarshal(raw, &resp) != nil || (resp.Status != "" && resp.Status != "ok") {
		delete(s.byRequest, id)
		return "", "", "", errLoginStart
	}
	if existing := s.find(resp.State); existing != nil {
		// A reused state no longer identifies either sign-in.
		existing.status, existing.account = "failed", ""
		delete(s.byRequest, id)
		return "", "", "", errLoginStart
	}
	redirect, ok := LoginRedirect(provider, resp.URL, resp.State)
	if !ok || strings.IndexFunc(resp.UserCode, unicode.IsControl) >= 0 {
		delete(s.byRequest, id)
		return "", "", "", errLoginStart
	}
	login.state, login.redirect = resp.State, redirect
	if resp.ExpiresIn > 0 {
		login.lasts = time.Duration(min(resp.ExpiresIn, 3600)) * time.Second
	}
	login.expires = time.Now().Add(login.lasts + loginKept)
	return resp.URL, resp.State, resp.UserCode, nil
}

// LoginLasts says how long the engine waits for an attempt that has just started.
func (m *ManagementClient) LoginLasts(state string) time.Duration {
	if login, err := m.logins.lookup(state); err == nil {
		return login.lasts
	}
	return loginLasts
}

type oauthStatus struct {
	Status  string `json:"status"`
	AuthID  string `json:"auth_id"`
	Account string `json:"account"` // older management responses
	Saved   *bool  `json:"saved"`
	Adopted *bool  `json:"adopted"`
	Error   string `json:"error"`
}

// LoginStatus returns only public status codes and verified filenames. A
// completed flow without a verifiable identity has an empty account.
func (m *ManagementClient) LoginStatus(ctx context.Context, state string) (status, account string, err error) {
	login, err := m.logins.lookup(state)
	if err != nil || login.status != "" {
		return login.status, login.account, err
	}
	raw, err := m.doJSON(ctx, http.MethodGet, "/oauth/status?state="+url.QueryEscape(state), nil)
	var resp oauthStatus
	if err != nil || json.Unmarshal(raw, &resp) != nil {
		return "", "", errLoginStatus
	}
	// The hook may have run while the status request was in flight.
	// Bind the first SDK auth ID even if adoption still needs another poll.
	s := &m.logins
	s.mu.Lock()
	current := s.find(state)
	if current == nil {
		s.mu.Unlock()
		return "", "", ErrLoginState
	}
	if current.status == "" && current.savedID == "" {
		current.savedID = resp.AuthID
	}
	login = *current
	s.mu.Unlock()
	if login.status != "" {
		return login.status, login.account, nil
	}
	status = strings.ToLower(strings.TrimSpace(resp.Status))
	switch status {
	case "wait", "pending":
		return "wait", "", nil
	case "failed", "error", "canceled", "cancelled", "expired":
		login.reason = failureReason(resp.Error)
	case "ok", "completed", "complete", "succeeded":
		if resp.Error != "" || login.savedID != resp.AuthID || (resp.Saved != nil && !*resp.Saved) ||
			(resp.AuthID != "" && (resp.Saved == nil || resp.Adopted == nil)) ||
			(resp.AuthID != "" && login.candidate != "" && resp.AuthID != login.candidate) {
			status = "failed"
		} else if resp.Adopted != nil && !*resp.Adopted {
			// v8 can adopt a saved credential on a later poll, including
			// after an initial adoption_error.
			return "wait", "", nil
		} else if resp.AuthID == "" && resp.Account == "" && login.candidate == "" {
			status = "unconfirmed"
		} else {
			files, err := m.credentialFiles(ctx)
			if err != nil {
				return "", "", errLoginStatus
			}
			account = confirmedAccount(files, login, resp)
			if account == "" && (resp.AuthID != "" || login.candidate != "") {
				return "wait", "", nil
			}
		}
	default:
		return "", "", errLoginStatus
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	current = s.find(state)
	if current == nil {
		return "", "", ErrLoginState
	}
	if current.status == "" {
		if current.candidate != login.candidate || current.savedID != login.savedID {
			return "wait", "", nil
		}
		current.status, current.account, current.reason = status, account, login.reason
	}
	return current.status, current.account, nil
}

// LoginFailure says why a finished sign-in failed, or "" when it did not or nobody knows.
func (m *ManagementClient) LoginFailure(state string) string {
	login, _ := m.logins.lookup(state)
	return login.reason
}

// failureReason sorts the engine's messages into a few causes a person can act on. The text
// itself can end in provider details, so only its beginning is read and none of it is kept.
func failureReason(message string) string {
	for _, known := range []struct{ prefix, reason string }{
		{"Timeout waiting", "timed-out"},
		{"OAuth flow timed out", "timed-out"},
		{"Authenticated account does not match", "other-account"},
		{"Failed to verify project or account eligibility", "not-eligible"},
		{"Failed to fetch project ID", "not-eligible"},
		{"Failed to exchange", "exchange"},
		{"Failed to save", "not-saved"},
		{"Bad Request", "denied"},
		{"Bad request", "denied"},
	} {
		if strings.HasPrefix(message, known.prefix) {
			return known.reason
		}
	}
	return ""
}

func confirmedAccount(files []credentialFile, login oauthSession, resp oauthStatus) string {
	id := resp.AuthID
	if id == "" {
		id = login.candidate
	}
	var match *credentialFile
	for i := range files {
		f := &files[i]
		if id != "" {
			if f.ID != id && !(f.ID == "" && f.Name == id) {
				continue
			}
		} else if resp.Account == "" || f.Name != resp.Account {
			continue
		}
		if match != nil {
			return ""
		}
		match = f
	}
	if match == nil || match.Provider != string(login.provider) || strings.TrimSpace(match.AuthIndex) == "" ||
		match.RuntimeOnly || (match.Source != "" && match.Source != "file") ||
		(match.Source == "" && resp.Saved == nil && resp.Account == "") ||
		(match.Adopted != nil && !*match.Adopted) || (resp.Account != "" && resp.Account != match.Name) ||
		!validCredentialName(match.Name) {
		return ""
	}
	// Labels use the filename and quota requests use the index. Both must
	// identify the same single record before confirming this login.
	for i := range files {
		if &files[i] != match && (files[i].Name == match.Name || files[i].AuthIndex == match.AuthIndex) {
			return ""
		}
	}
	return match.Name
}

func validCredentialName(name string) bool {
	return name != "" && name != "." && name != ".." && strings.TrimSpace(name) == name &&
		!strings.ContainsAny(name, "/\\") && strings.IndexFunc(name, unicode.IsControl) < 0
}

// LoginStatus reconciles each confirmed login once, even with concurrent polls.
// The filename can be new to the snapshot, and must never be resolved through
// display names, email addresses or other aliases.
func (c *Controller) LoginStatus(ctx context.Context, state string) (status, account string, connected bool, err error) {
	status, account, err = c.mgmt.LoginStatus(ctx, state)
	if err != nil || (account == "" && status != "unconfirmed") {
		return status, account, false, err
	}
	s := &c.mgmt.logins
	s.mu.Lock()
	login := s.find(state)
	if login == nil || login.account != account || login.handled {
		s.mu.Unlock()
		return status, account, false, nil
	}
	login.handled = true
	label := login.label
	s.mu.Unlock()

	if account == "" {
		// An external engine may have completed without a correlation hook.
		// Refresh the pool, but do not label or report a specific account.
		c.TriggerSync()
		return status, "", false, nil
	}
	c.mu.Lock()
	// The name asked for is for an account that has none. A new sign-in must not rename one
	// that was already here.
	if label != "" && c.metadata.DisplayNames[account] == "" {
		if c.metadata.DisplayNames == nil {
			c.metadata.DisplayNames = make(map[string]string)
		}
		c.metadata.DisplayNames[account] = label
		for i := range c.snapshot.Accounts {
			if c.snapshot.Accounts[i].Name == account {
				c.snapshot.Accounts[i].DisplayName = label
			}
		}
		c.persistMetadataLocked()
	}
	c.invalidateLocked(account)
	c.persistRuntimeLocked()
	c.rebuildAvailIndexLocked()
	archived := c.snapshot.isArchived(account)
	c.mu.Unlock()
	if archived {
		// Whoever signs in to an archived account wants it back. The engine keeps it switched
		// off, so it would otherwise be saved and never used. The page that asked may be gone.
		ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 2*mgmtTimeout)
		defer cancel()
		if _, err := c.SetArchived(ctx, account, false); err != nil {
			c.log.Warn("an archived account signed in but stays archived", "err", err)
		}
	}
	c.TriggerSync()
	return status, account, true, nil
}

// CancelLogin aborts an in-progress OAuth login session.
func (m *ManagementClient) CancelLogin(ctx context.Context, state string) error {
	login, err := m.logins.lookup(state)
	if err != nil || login.status != "" {
		return ErrLoginState
	}
	raw, err := m.doJSON(ctx, http.MethodDelete, "/oauth/session?state="+url.QueryEscape(state), nil)
	var resp struct {
		Cancelled *bool `json:"cancelled"`
		OK        bool  `json:"ok"`
	}
	if err != nil || json.Unmarshal(raw, &resp) != nil ||
		(resp.Cancelled != nil && !*resp.Cancelled) || (resp.Cancelled == nil && !resp.OK) {
		return errors.New("sign-in could not be cancelled")
	}
	s := &m.logins
	s.mu.Lock()
	defer s.mu.Unlock()
	if current := s.find(state); current != nil {
		current.status, current.account = "cancelled", ""
	}
	return nil
}
