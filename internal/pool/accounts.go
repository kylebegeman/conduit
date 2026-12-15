package pool

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"
)

// Only an explicitly archived credential may be restored through Conduit.
// Other disabled credentials (including provider holds) stay out of both lists.
type archiveMarker struct {
	Provider  Provider `json:"provider"`
	AuthIndex string   `json:"authIndex"`
	Identity  string   `json:"identity"`
	Since     string   `json:"since"`
}

// SDK indexes can be reused when a sign-in replaces a file. Remember the
// account and workspace without copying those identifiers into metadata.
func archiveIdentity(cred Credential) string {
	key := strings.Join([]string{strings.ToLower(cred.Email), cred.ProjectID, cred.ChatGPTAccountID}, "\x00")
	return fmt.Sprintf("%x", sha256.Sum256([]byte(key)))
}

func (m archiveMarker) matches(cred Credential) bool {
	return !cred.RuntimeOnly && m.AuthIndex != "" && m.AuthIndex == cred.AuthIndex &&
		m.Provider == cred.Provider && m.Identity == archiveIdentity(cred)
}

func (a AccountStatus) Archived(at string) ArchivedAccount {
	return ArchivedAccount{ID: a.ID, Name: a.Name, Provider: a.Provider, Email: a.Email, DisplayName: a.DisplayName, ArchivedAt: at}
}

// FindAccount resolves an ID, short filename, email or friendly name. A literal
// ID always wins over another account's label, including for recovery commands.
func (s PoolSnapshot) FindAccount(query string) (AccountStatus, error) {
	want := strings.TrimSpace(query)
	if want == "" {
		return AccountStatus{}, errors.New("account is required")
	}
	var found AccountStatus
	var matched []string
	visit := func(a AccountStatus) bool {
		if a.ID == want || a.Name == want {
			found = a
			return true
		}
		for _, v := range []string{a.ID, a.Name, strings.TrimSuffix(a.Name, ".json"), a.Email, a.DisplayName} {
			if strings.EqualFold(v, want) {
				matched = append(matched, a.Name)
				found = a
				break
			}
		}
		return false
	}
	for _, a := range s.Accounts {
		if visit(a) {
			return found, nil
		}
	}
	for _, a := range s.ArchivedAccounts {
		if visit(AccountStatus{ID: a.ID, Name: a.Name, Provider: a.Provider, Email: a.Email, DisplayName: a.DisplayName}) {
			return found, nil
		}
	}
	switch len(matched) {
	case 0:
		return AccountStatus{}, fmt.Errorf("%w %q", ErrAccountNotFound, query)
	case 1:
		return found, nil
	default:
		return AccountStatus{}, fmt.Errorf("%q matches multiple accounts (%s). Use the exact account ID", query, strings.Join(matched, ", "))
	}
}

// FindActiveAccount resolves both lists first so an archived ID can never
// select an active account that happens to have the same display name.
func (s PoolSnapshot) FindActiveAccount(query string) (AccountStatus, error) {
	a, err := s.FindAccount(query)
	if err == nil && s.isArchived(a.Name) {
		return AccountStatus{}, fmt.Errorf("%s is archived. Restore it first", a.Name)
	}
	return a, err
}

func (s PoolSnapshot) isArchived(name string) bool {
	return slices.ContainsFunc(s.ArchivedAccounts, func(a ArchivedAccount) bool { return a.Name == name })
}

var (
	ErrAccountNotFound   = errors.New("no account matches")
	ErrAccountChanged    = errors.New("account changed, refresh and try again")
	ErrAccountManagement = errors.New("could not confirm the change with the account manager. Refresh the pool and try again")
	ErrRemoveCredential  = errors.New("credential could not be removed")
)

// The caller holds accountMu throughout the change. Follow the snapshot lookup
// with an exact, current SDK identity check before touching a stored sign-in.
func (c *Controller) storedAccount(ctx context.Context, query string) (AccountStatus, Credential, error) {
	c.mu.Lock()
	a, err := c.snapshot.FindAccount(query)
	marker, owned := c.metadata.Archives[a.Name]
	archived := c.snapshot.isArchived(a.Name)
	var scope quotaScope
	if rt := c.runtime[a.Name]; rt != nil {
		scope = rt.scope
	}
	c.mu.Unlock()
	if err != nil {
		return AccountStatus{}, Credential{}, err
	}
	if archived != owned {
		return AccountStatus{}, Credential{}, ErrAccountChanged
	}
	if a.RuntimeOnly {
		return AccountStatus{}, Credential{}, errors.New("only accounts with a saved sign-in can be archived or removed")
	}
	if c.mgmt == nil {
		return AccountStatus{}, Credential{}, errors.New("account management is not configured")
	}
	creds, err := c.mgmt.Credentials(ctx)
	if err != nil {
		return AccountStatus{}, Credential{}, ErrAccountManagement
	}
	for _, cred := range creds {
		if cred.Name != a.Name || cred.Provider != a.Provider || cred.Disabled != archived || cred.RuntimeOnly {
			continue
		}
		if archived {
			if !marker.matches(cred) {
				break
			}
		} else if cred.AuthIndex != a.AuthIndex || !strings.EqualFold(cred.Email, a.Email) ||
			(scope.authIndex != "" && scope != cred.quotaScope()) {
			break
		}
		return a, cred, nil
	}
	c.TriggerSync()
	return AccountStatus{}, Credential{}, ErrAccountChanged
}

// DeleteAccount serializes permanent removal with archive and restore.
func (c *Controller) DeleteAccount(ctx context.Context, query string) (string, error) {
	c.accountMu.Lock()
	defer c.accountMu.Unlock()
	a, _, err := c.storedAccount(ctx, query)
	if err != nil {
		return "", err
	}
	if c.mgmt.RemoveCredential(ctx, a.Name) != nil {
		return "", ErrRemoveCredential
	}
	c.RemoveAccount(a.Name)
	return a.Name, nil
}

// SetArchived changes membership without deleting the credential, label, usage
// history or provider backoff. Cached reads continue during management I/O.
func (c *Controller) SetArchived(ctx context.Context, query string, archive bool) (string, error) {
	c.accountMu.Lock()
	defer c.accountMu.Unlock()

	a, cred, err := c.storedAccount(ctx, query)
	if err != nil {
		return "", err
	}
	if cred.Disabled == archive {
		if archive {
			return "", fmt.Errorf("%s is already archived: %w", a.Name, ErrAccountChanged)
		}
		return "", fmt.Errorf("%s is already in the pool: %w", a.Name, ErrAccountChanged)
	}
	c.mu.Lock()
	embedded := c.embedded
	if !embedded && c.settings.DryRun {
		c.mu.Unlock()
		return "", errors.New("turn off dry run before changing account membership on an external pool")
	}

	// Write ownership before disabling. If the process stops after the SDK
	// commits, the next collection can still distinguish our archive from a
	// credential disabled by someone else.
	marker := c.metadata.Archives[a.Name]
	if archive {
		marker = archiveMarker{Provider: cred.Provider, AuthIndex: cred.AuthIndex, Identity: archiveIdentity(cred), Since: c.nowFn().UTC().Format(time.RFC3339)}
		err = c.saveArchiveLocked(a.Name, marker)
	} else {
		// A failed cleanup from a prior archive must never resurrect a pin.
		err = c.persistOverridesLocked()
	}
	c.mu.Unlock()
	if err != nil {
		return "", err
	}

	// External routers can serve immediately on enable. Fence the credential
	// until a fresh pass replaces its old policy, especially a paid pin.
	var applied *AppliedPolicy
	if !archive && !embedded {
		priority, excluded := 0, []string{"*"}
		if err := c.mgmt.Patch(ctx, CredentialPatch{Name: a.Name, Priority: &priority, ExcludedModels: &excluded}); err != nil {
			return "", ErrAccountManagement
		}
		applied = &AppliedPolicy{ExcludedModels: excluded, AppliedAt: c.nowFn().UTC().Format(time.RFC3339)}
	}

	if err := c.mgmt.setDisabled(ctx, cred, archive); err != nil {
		// The SDK can commit before its reply is lost. Inspect, never replay
		// an uncertain write or adopt an unrelated disabled credential.
		check, cancel := context.WithTimeout(context.WithoutCancel(ctx), mgmtTimeout)
		current, readErr := c.mgmt.Credentials(check)
		cancel()
		if readErr != nil || !slices.ContainsFunc(current, func(v Credential) bool {
			return v.Name == a.Name && marker.matches(v) && v.Disabled == archive
		}) {
			// The in-flight pass may have listed credentials before the write.
			// Only a later list can safely retire an uncertain ownership record.
			c.mu.Lock()
			c.membershipRev++
			var cleanupErr error
			if archive && readErr == nil {
				cleanupErr = c.saveArchiveLocked(a.Name, archiveMarker{})
			}
			c.mu.Unlock()
			c.TriggerSync()
			if cleanupErr != nil {
				return "", cleanupErr
			}
			return "", ErrAccountManagement
		}
	}

	c.mu.Lock()
	defer c.mu.Unlock()
	c.membershipRev++
	rt := c.ensureRuntimeLocked(a.Name)
	rt.LastUsage, rt.LastUsageAt, rt.ResetCredits, rt.Applied = nil, nil, nil, applied
	a.DisplayName = c.metadata.DisplayNames[a.Name]
	if archive {
		c.snapshot.Accounts = slices.DeleteFunc(c.snapshot.Accounts, func(v AccountStatus) bool { return v.Name == a.Name })
		c.snapshot.ArchivedAccounts = append(c.snapshot.ArchivedAccounts, a.Archived(marker.Since))
		err = c.dropArchivedRulesLocked()
	} else {
		err = c.saveArchiveLocked(a.Name, archiveMarker{})
		c.snapshot.ArchivedAccounts = slices.DeleteFunc(c.snapshot.ArchivedAccounts, func(v ArchivedAccount) bool { return v.Name == a.Name })
		c.snapshot.Accounts = append(c.snapshot.Accounts, AccountStatus{
			ID: a.ID, Name: a.Name, Provider: cred.Provider, AuthIndex: cred.AuthIndex, Email: cred.Email,
			DisplayName: a.DisplayName, State: StateUnknown, Models: []string{}, Applied: applied,
		})
	}
	c.recomputeLocked(c.nowFn())
	c.persistRuntimeLocked()
	c.persistStateLocked()
	c.TriggerSync()
	if err != nil {
		return a.Name, fmt.Errorf("account membership changed, but local cleanup failed: %w", err)
	}
	return a.Name, nil
}

// Also called on startup and after an uncertain SDK reply. The status write
// can outlive the process that would normally clear the pin or pause.
func (c *Controller) dropArchivedRulesLocked() error {
	before := len(c.overrides)
	c.overrides = slices.DeleteFunc(c.overrides, func(o Override) bool {
		_, archived := c.metadata.Archives[o.Account]
		return archived
	})
	if before != len(c.overrides) {
		return c.persistOverridesLocked()
	}
	return nil
}

func (c *Controller) saveArchiveLocked(name string, next archiveMarker) error {
	if c.metadata.Archives == nil {
		c.metadata.Archives = make(map[string]archiveMarker)
	}
	old, had := c.metadata.Archives[name]
	if next.AuthIndex == "" {
		delete(c.metadata.Archives, name)
	} else {
		c.metadata.Archives[name] = next
	}
	if err := c.persistMetadataLocked(); err != nil {
		if had {
			c.metadata.Archives[name] = old
		} else {
			delete(c.metadata.Archives, name)
		}
		return err
	}
	return nil
}

// A delayed collection must not overwrite the policy fence installed on restore.
func (c *Controller) applyPolicy(ctx context.Context, rev uint64, patch CredentialPatch) error {
	c.accountMu.Lock()
	defer c.accountMu.Unlock()
	if rev != c.membershipRev {
		return ErrAccountChanged
	}
	return c.mgmt.Patch(ctx, patch)
}

// The SDK owns the durable disabled bit. A fresh sign-in or an external
// administrator may replace, enable or remove the stored credential. Retire
// stale ownership instead of offering to restore another disabled account.
func (c *Controller) archivesLocked(creds []Credential) []ArchivedAccount {
	if len(c.metadata.Archives) == 0 {
		return nil
	}
	var archived []ArchivedAccount
	confirmed := make(map[string]archiveMarker)
	for _, cred := range creds {
		marker := c.metadata.Archives[cred.Name]
		if !cred.Disabled || !marker.matches(cred) {
			continue
		}
		confirmed[cred.Name] = marker
		if rt := c.runtime[cred.Name]; rt != nil {
			rt.LastUsage, rt.LastUsageAt, rt.ResetCredits, rt.Applied = nil, nil, nil, nil
		}
		archived = append(archived, ArchivedAccount{
			ID: cred.Name, Name: cred.Name, Provider: cred.Provider, Email: cred.Email,
			DisplayName: c.metadata.DisplayNames[cred.Name], ArchivedAt: marker.Since,
		})
	}
	if len(confirmed) != len(c.metadata.Archives) {
		c.metadata.Archives = confirmed
		if err := c.persistMetadataLocked(); err != nil {
			c.log.Warn("could not retire stale archive records")
		}
	}
	if err := c.dropArchivedRulesLocked(); err != nil {
		c.log.Warn("could not clear archived routing rules")
	}
	return archived
}
