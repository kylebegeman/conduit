package pool

import (
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"path/filepath"
	"reflect"
	"slices"
	"sort"
	"strings"
	"time"
	"unicode"
)

// ModelWatch is a one-shot watch that notifies once a currently unavailable or
// unknown model has a confirmed fresh eligible route.
type ModelWatch struct {
	Model        string `json:"model"`
	CreatedAt    string `json:"createdAt"`
	Note         string `json:"note,omitempty"`
	AllowCredits bool   `json:"allowCredits,omitempty"`
}

// WatchCompletion describes a watch that fired when a model recovered.
type WatchCompletion struct {
	Model          string   `json:"model"`
	State          string   `json:"state"` // available | restricted
	PrimaryAccount string   `json:"primaryAccount,omitempty"`
	CreditOnly     bool     `json:"creditOnly"`
	CompletedAt    string   `json:"completedAt"`
	Reason         string   `json:"reason"`
	Provider       Provider `json:"provider,omitempty"`
}

// AccountMetadata stores local labels, archived credential identities and watches in
// state/account-metadata.json.
type AccountMetadata struct {
	Recoveries    []RecoveryNotice         `json:"recoveries,omitempty"`
	Version       int                      `json:"version"`
	DisplayNames  map[string]string        `json:"displayNames"`
	ProviderNames ProviderNames            `json:"providerNames,omitempty"`
	Archives      map[string]archiveMarker `json:"archives,omitempty"`
	Watches       []ModelWatch             `json:"watches"`
}

// persistedRuntimeState saves applied policies and rate-limit backoffs across restarts.
type persistedRuntimeState struct {
	Version int                               `json:"version"`
	SavedAt string                            `json:"savedAt"`
	Entries map[string]persistedAccountMemory `json:"entries"`
	// Resets has the banked resets of each ChatGPT account, by its owner.
	Resets map[string]*resetBank `json:"resets,omitempty"`
}

// RetryAt is the part of the pause the provider asked for, and empty when it asked for none.
// Files from before 0.3.6 and imported ones leave it out. Then all of it counts as asked for.
type persistedAccountMemory struct {
	FailureCount  int            `json:"failureCount,omitempty"`
	LoginRejected bool           `json:"loginRejected,omitempty"`
	RateLimited   bool           `json:"rateLimited,omitempty"`
	LastError     string         `json:"lastError,omitempty"`
	PausedUntil   string         `json:"pausedUntil,omitempty"`
	RetryAt       *string        `json:"retryAt,omitempty"`
	PausedAt      string         `json:"pausedAt,omitempty"`
	LastRecheckAt string         `json:"lastRecheckAt,omitempty"`
	KnownModels   []string       `json:"knownModels,omitempty"`
	Applied       *AppliedPolicy `json:"applied,omitempty"`
	Owner         string         `json:"owner,omitempty"`
}

// ReplaySnapshot is the anonymized, fixed-time snapshot exported by
// `conduit snapshot` and evaluated offline by `conduit replay`.
type ReplaySnapshot struct {
	Version  int             `json:"version"`
	At       string          `json:"at"`
	Settings PolicySettings  `json:"settings"`
	Accounts []AccountStatus `json:"accounts"`
}

// ReplayComparison separates candidate setting effects from pending updates
// already present in the snapshot relative to recorded applied policy.
type ReplayComparison struct {
	EvaluatedAt       string         `json:"evaluatedAt"`
	RecordedAt        string         `json:"recordedAt"`
	BaselineSettings  PolicySettings `json:"baselineSettings"`
	CandidateSettings PolicySettings `json:"candidateSettings"`
	Decisions         []Decision     `json:"decisions"`
	VsApplied         []PolicyChange `json:"vsApplied"`
	VsRecorded        []PolicyChange `json:"vsRecorded"`
}

// ValidateDisplayName enforces safe local display labels (<= 60 runes, no control chars).
func ValidateDisplayName(name string) (string, error) {
	trimmed := strings.TrimSpace(name)
	if len([]rune(trimmed)) > 60 {
		return "", errors.New("friendly name must be 60 characters or fewer")
	}
	for _, r := range name {
		if unicode.IsControl(r) || unicode.Is(unicode.Cf, r) {
			return "", errors.New("friendly name cannot contain control characters")
		}
	}
	return trimmed, nil
}

// ParseReplaySnapshot loads and validates a ReplaySnapshot JSON file.
func ParseReplaySnapshot(raw []byte) (ReplaySnapshot, error) {
	var snap ReplaySnapshot
	if err := json.Unmarshal(raw, &snap); err != nil {
		return ReplaySnapshot{}, fmt.Errorf("parse replay snapshot: %w", err)
	}
	if snap.Version != 1 {
		return ReplaySnapshot{}, fmt.Errorf("unsupported snapshot version %d (expected 1)", snap.Version)
	}
	if strings.TrimSpace(snap.At) == "" {
		return ReplaySnapshot{}, errors.New("snapshot missing capture timestamp 'at'")
	}
	if _, err := time.Parse(time.RFC3339, snap.At); err != nil {
		return ReplaySnapshot{}, fmt.Errorf("invalid snapshot timestamp %q: %w", snap.At, err)
	}
	// Both offline paths key account decisions by name. Older snapshots
	// may supply only an ID, which must also be unique in that namespace.
	names := make(map[string]bool, len(snap.Accounts))
	for i := range snap.Accounts {
		a := &snap.Accounts[i]
		if a.Name == "" {
			a.Name = a.ID
		}
		if strings.TrimSpace(a.Name) == "" || names[a.Name] {
			return ReplaySnapshot{}, errors.New("missing or ambiguous snapshot account identity")
		}
		names[a.Name] = true
	}
	return snap, nil
}

// Replay evaluates a ReplaySnapshot completely offline at evalTime (defaulting
// to snap.At) with candidateSettings (defaulting to snap.Settings).
// Readings older than 30 minutes at evalTime become unknown while retaining
// conservative Codex credit restrictions.
func Replay(snap ReplaySnapshot, candidate *PolicySettings, evalTime *time.Time) (ReplayComparison, error) {
	recordedAt, err := time.Parse(time.RFC3339, snap.At)
	if err != nil {
		return ReplayComparison{}, fmt.Errorf("invalid snapshot timestamp: %w", err)
	}
	now := recordedAt
	if evalTime != nil && !evalTime.IsZero() {
		now = evalTime.UTC()
	}

	baselineSettings := snap.Settings
	if baselineSettings.IntervalSeconds == 0 {
		baselineSettings = DefaultPolicySettings()
	}
	candSettings := baselineSettings
	if candidate != nil {
		candSettings = *candidate
	}

	inputs := make([]AccountInput, 0, len(snap.Accounts))
	appliedByName := make(map[string]Decision, len(snap.Accounts))

	for _, a := range snap.Accounts {
		name := a.Name
		if name == "" {
			name = a.ID
		}
		var uAt *time.Time
		if a.UsageAt != nil {
			if t, err := time.Parse(time.RFC3339, *a.UsageAt); err == nil {
				uAt = &t
			}
		}
		usage := a.Usage
		errText := a.Error
		if !a.LoginRejected && usage != nil && (a.Stale || !freshReading(uAt, now)) {
			usage = nil
			errText = "usage reading stale at replay time"
		}
		inputs = append(inputs, AccountInput{
			Name:          name,
			DisplayName:   a.DisplayName,
			Provider:      a.Provider,
			Email:         a.Email,
			Models:        a.Models,
			ModelsError:   a.ModelsError,
			Applied:       a.Applied,
			Usage:         usage,
			UsageAt:       uAt,
			ResetCredits:  a.ResetCredits,
			Error:         errText,
			CheckError:    a.CheckError,
			LoginRejected: a.LoginRejected,
		})

		appliedPrio := a.Priority
		appliedExcl := a.ExcludedModels
		if a.Applied != nil {
			appliedPrio = a.Applied.Priority
			appliedExcl = a.Applied.ExcludedModels
		}
		appliedByName[name] = Decision{
			Name:           name,
			Provider:       a.Provider,
			Email:          a.Email,
			State:          a.State,
			Priority:       appliedPrio,
			ExcludedModels: nonNilSlice(appliedExcl),
			Reason:         a.Reason,
		}
	}

	baseDecisions := Decide(inputs, baselineSettings, now)
	baseByName := make(map[string]Decision, len(baseDecisions))
	for _, d := range baseDecisions {
		baseByName[d.Name] = d
	}

	candDecisions := Decide(inputs, candSettings, now)

	vsApplied := []PolicyChange{}
	vsRecorded := []PolicyChange{}
	for _, after := range candDecisions {
		if app, ok := appliedByName[after.Name]; ok {
			if app.Priority != after.Priority || !reflect.DeepEqual(nonNilSlice(app.ExcludedModels), nonNilSlice(after.ExcludedModels)) {
				vsApplied = append(vsApplied, PolicyChange{Account: after.Name, Before: app, After: after})
			}
		}
		if rec, ok := baseByName[after.Name]; ok {
			if rec.Priority != after.Priority || rec.State != after.State || !reflect.DeepEqual(nonNilSlice(rec.ExcludedModels), nonNilSlice(after.ExcludedModels)) {
				vsRecorded = append(vsRecorded, PolicyChange{Account: after.Name, Before: rec, After: after})
			}
		}
	}

	return ReplayComparison{
		EvaluatedAt:       now.UTC().Format(time.RFC3339),
		RecordedAt:        recordedAt.UTC().Format(time.RFC3339),
		BaselineSettings:  baselineSettings,
		CandidateSettings: candSettings,
		Decisions:         candDecisions,
		VsApplied:         vsApplied,
		VsRecorded:        vsRecorded,
	}, nil
}

func nonNilSlice(in []string) []string {
	if len(in) == 0 {
		return []string{}
	}
	cp := append([]string(nil), in...)
	sort.Strings(cp)
	return cp
}

// --- Controller metadata, watches, and durable settings/runtime helpers ---

func (c *Controller) loadDurableExtensionsLocked() error {
	dir := filepath.Join(c.stateDir, "state")

	// 1. Load saved dashboard PolicySettings (survives restarts over static config defaults).
	saved := clonePolicySettings(c.settings)
	if err := readPoolFile(dir, "settings.json", &saved); err != nil {
		return err
	}
	if saved.IntervalSeconds < 30 {
		return errors.New("invalid saved collection interval")
	}
	if saved.ResetWindowMinutes < 1 {
		saved.ResetWindowMinutes = 120
	}
	if saved.ResetMinRemainingPercent < 1 {
		saved.ResetMinRemainingPercent = 20
	}
	if saved.BankedResetLeadMinutes < 1 {
		saved.BankedResetLeadMinutes = DefaultResetLeadMinutes
	}
	c.settings = clonePolicySettings(saved)
	c.settingsRev = hashSettings(c.settings)
	c.snapshot.Settings = clonePolicySettings(c.settings)
	c.snapshot.SettingsRevision = c.settingsRev

	// 2. Load local names, archive markers and model recovery watches.
	if err := readPoolFile(dir, "account-metadata.json", &c.metadata); err != nil {
		return err
	}
	if c.metadata.DisplayNames == nil {
		c.metadata.DisplayNames = map[string]string{}
	}
	if c.metadata.Watches == nil {
		c.metadata.Watches = []ModelWatch{}
	}
	c.metadata.Version = 1
	var runtimeState persistedRuntimeState
	if err := readPoolFile(dir, "pool-runtime.json", &runtimeState); err != nil {
		return err
	}

	// An archive may have committed just before the last cached status write.
	// Never revive its pin (including the permission to spend credits).
	c.snapshot.Accounts = slices.DeleteFunc(c.snapshot.Accounts, func(a AccountStatus) bool {
		marker, archived := c.metadata.Archives[a.Name]
		return archived && marker.Provider == a.Provider && marker.AuthIndex == a.AuthIndex
	})
	c.snapshot.ArchivedAccounts = slices.DeleteFunc(c.snapshot.ArchivedAccounts, func(a ArchivedAccount) bool {
		return c.metadata.Archives[a.Name].Provider != a.Provider
	})
	for i := range c.snapshot.ArchivedAccounts {
		a := &c.snapshot.ArchivedAccounts[i]
		a.DisplayName = c.metadata.DisplayNames[a.Name]
	}
	if err := c.dropArchivedRulesLocked(); err != nil {
		c.log.Warn("could not clear archived routing rules")
	}
	// Apply saved display names onto any loaded snapshot accounts.
	for i := range c.snapshot.Accounts {
		if dn, ok := c.metadata.DisplayNames[c.snapshot.Accounts[i].Name]; ok && dn != "" {
			c.snapshot.Accounts[i].DisplayName = dn
		}
	}

	for owner, bank := range runtimeState.Resets {
		if bank != nil {
			c.banks[owner] = bank
		}
	}

	// 3. Load applied policies & per-account backoff pauses so restarts never hammer
	// rate-limited providers or lose last-applied state.
	for name, entry := range runtimeState.Entries {
		rt := c.ensureRuntimeLocked(name)
		rt.FailureCount = entry.FailureCount
		rt.LoginRejected = entry.LoginRejected
		rt.RateLimited = entry.RateLimited
		if entry.LastError != "" {
			rt.LastError = entry.LastError
		}
		if len(entry.KnownModels) > 0 {
			rt.KnownModels = mergeModelLists(rt.KnownModels, entry.KnownModels)
		}
		if entry.Applied != nil {
			rt.Applied = entry.Applied
		}
		rt.owner = entry.Owner
		if entry.PausedUntil != "" {
			if t, err := time.Parse(time.RFC3339, entry.PausedUntil); err == nil {
				rt.PausedUntil = &t
				rt.RetryAt = &t
			}
		}
		if entry.RetryAt != nil {
			rt.RetryAt = nil
			if t, err := time.Parse(time.RFC3339, *entry.RetryAt); err == nil {
				rt.RetryAt = &t
			}
		}
		if t, err := time.Parse(time.RFC3339, entry.PausedAt); err == nil && rt.PausedUntil != nil {
			rt.PausedAt = &t
		}
		if entry.LastRecheckAt != "" {
			if t, err := time.Parse(time.RFC3339, entry.LastRecheckAt); err == nil {
				rt.LastRecheckAt = &t
			}
		}
	}
	return nil
}

func (c *Controller) persistSettingsLocked(settings PolicySettings) error {
	if c.stateDir == "" {
		return nil
	}
	dir, ok := c.ensureStateDirLocked()
	if !ok {
		return fmt.Errorf("settings directory unavailable")
	}
	b, err := json.MarshalIndent(settings, "", "  ")
	if err != nil {
		return err
	}
	return writePoolAtomic(filepath.Join(dir, "settings.json"), b)
}

// persistBankedSettingsLocked changes two settings in the saved file and leaves the others as
// they are there, or out of it.
func (c *Controller) persistBankedSettingsLocked(on bool, leadMinutes int) error {
	if c.stateDir == "" {
		return nil
	}
	dir, ok := c.ensureStateDirLocked()
	if !ok {
		return errors.New("settings directory unavailable")
	}
	saved := map[string]any{}
	if err := readPoolFile(dir, "settings.json", &saved); err != nil {
		return err
	}
	saved["useBankedResets"], saved["bankedResetLeadMinutes"] = on, leadMinutes
	b, err := json.MarshalIndent(saved, "", "  ")
	if err != nil {
		return err
	}
	return writePoolAtomic(filepath.Join(dir, "settings.json"), b)
}

var ErrSaveMetadata = errors.New("unable to save account settings")

func (c *Controller) persistMetadataLocked() error {
	if c.stateDir == "" {
		return nil
	}
	dir, ok := c.ensureStateDirLocked()
	b, err := json.MarshalIndent(c.metadata, "", "  ")
	if !ok || err != nil || writePoolAtomic(filepath.Join(dir, "account-metadata.json"), b) != nil {
		return ErrSaveMetadata
	}
	return nil
}

func (c *Controller) persistRuntimeLocked() { _ = c.saveRuntimeLocked() }

// saveRuntimeLocked is the same for those who must know whether it worked.
func (c *Controller) saveRuntimeLocked() error {
	if c.stateDir == "" {
		return nil
	}
	dir, ok := c.ensureStateDirLocked()
	if !ok {
		return errors.New("state directory unavailable")
	}
	out := persistedRuntimeState{
		Version: 1,
		SavedAt: c.nowFn().UTC().Format(time.RFC3339),
		Entries: make(map[string]persistedAccountMemory, len(c.runtime)),
		Resets:  c.banks,
	}
	for name, rt := range c.runtime {
		entry := persistedAccountMemory{
			FailureCount:  rt.FailureCount,
			LoginRejected: rt.LoginRejected,
			RateLimited:   rt.RateLimited,
			LastError:     rt.LastError,
			KnownModels:   append([]string(nil), rt.KnownModels...),
			Applied:       rt.Applied,
			Owner:         rt.owner,
		}
		if rt.PausedUntil != nil {
			entry.PausedUntil = rt.PausedUntil.UTC().Format(time.RFC3339Nano)
			entry.RetryAt = new("")
			if rt.RetryAt != nil {
				*entry.RetryAt = rt.RetryAt.UTC().Format(time.RFC3339Nano)
			}
			if rt.PausedAt != nil {
				entry.PausedAt = rt.PausedAt.UTC().Format(time.RFC3339Nano)
			}
		}
		if rt.LastRecheckAt != nil {
			entry.LastRecheckAt = rt.LastRecheckAt.UTC().Format(time.RFC3339Nano)
		}
		out.Entries[name] = entry
	}
	b, err := json.MarshalIndent(out, "", "  ")
	if err != nil {
		return err
	}
	return writePoolAtomic(filepath.Join(dir, "pool-runtime.json"), b)
}

// OnWatchCompleted registers a callback fired when a model recovery watch completes.
func (c *Controller) OnWatchCompleted(fn func(WatchCompletion)) {
	c.mu.Lock()
	c.watchCompleted = fn
	c.mu.Unlock()
}

// ProviderNames returns the overrides only, preserving canonical provider IDs.
func (c *Controller) ProviderNames() ProviderNames {
	c.mu.Lock()
	defer c.mu.Unlock()
	return maps.Clone(c.metadata.ProviderNames)
}

// SetProviderName sets a display label, or reverts to the built-in name when empty.
func (c *Controller) SetProviderName(provider Provider, name string) error {
	if !IsValidProvider(string(provider)) {
		return errors.New("unknown provider")
	}
	clean, err := ValidateDisplayName(name)
	if err != nil {
		return err
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	old := c.metadata.ProviderNames
	next := make(ProviderNames, len(old)+1)
	maps.Copy(next, old)
	if clean == "" {
		delete(next, provider)
	} else {
		next[provider] = clean
	}
	c.metadata.ProviderNames = next
	if err := c.persistMetadataLocked(); err != nil {
		c.metadata.ProviderNames = old
		return err
	}
	return nil
}

// SetDisplayName sets (or clears when empty) an account's friendly display name.
func (c *Controller) SetDisplayName(accountQuery, displayName string) (string, error) {
	clean, err := ValidateDisplayName(displayName)
	if err != nil {
		return "", err
	}
	c.mu.Lock()
	defer c.mu.Unlock()

	targetName, err := c.resolveAccountNameLocked(accountQuery)
	if err != nil {
		return "", err
	}
	if c.metadata.DisplayNames == nil {
		c.metadata.DisplayNames = map[string]string{}
	}
	old, existed := c.metadata.DisplayNames[targetName]
	if clean == "" {
		delete(c.metadata.DisplayNames, targetName)
	} else {
		c.metadata.DisplayNames[targetName] = clean
	}
	if err := c.persistMetadataLocked(); err != nil {
		if existed {
			c.metadata.DisplayNames[targetName] = old
		} else {
			delete(c.metadata.DisplayNames, targetName)
		}
		return "", err
	}
	for i := range c.snapshot.Accounts {
		if c.snapshot.Accounts[i].Name == targetName {
			c.snapshot.Accounts[i].DisplayName = clean
		}
	}
	for i := range c.snapshot.ArchivedAccounts {
		if c.snapshot.ArchivedAccounts[i].Name == targetName {
			c.snapshot.ArchivedAccounts[i].DisplayName = clean
		}
	}
	c.rebuildAvailIndexLocked()
	c.persistStateLocked()
	return targetName, nil
}

func (c *Controller) resolveAccountNameLocked(query string) (string, error) {
	// Preserve pre-collection labeling by exact filename.
	if c.snapshot.UpdatedAt == "" && len(c.snapshot.Accounts) == 0 && len(c.snapshot.ArchivedAccounts) == 0 &&
		strings.HasSuffix(strings.TrimSpace(query), ".json") && validCredentialName(strings.TrimSpace(query)) {
		return strings.TrimSpace(query), nil
	}
	a, err := c.snapshot.FindAccount(query)
	return a.Name, err
}

// Watches returns a copy of active model recovery watches.
func (c *Controller) Watches() []ModelWatch {
	c.mu.Lock()
	defer c.mu.Unlock()
	out := make([]ModelWatch, len(c.metadata.Watches))
	copy(out, c.metadata.Watches)
	return out
}

// SetWatchCooldownCheck applies gateway holds without changing the pool's
// own account eligibility. The check must not call back into the controller.
func (c *Controller) SetWatchCooldownCheck(check func(string) bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.watchCooling = check
}

func (c *Controller) watchReady(m ModelAvailability, allowCredits bool) bool {
	return (m.State == "available" || allowCredits && m.State == "restricted") &&
		(c.watchCooling == nil || !c.watchCooling(m.ID))
}

// AddWatch registers a one-shot recovery watch for an unavailable model.
func (c *Controller) AddWatch(model string, allowCredits bool, note string) (ModelWatch, error) {
	trimmed := strings.TrimSpace(model)
	if trimmed == "" || len(trimmed) > 128 {
		return ModelWatch{}, errors.New("valid model ID is required")
	}
	c.mu.Lock()
	defer c.mu.Unlock()

	now := c.nowFn()
	// Check if already eligible right now (an already-available model doesn't need a watch).
	if len(c.snapshot.Accounts) > 0 {
		avail := c.availabilityLocked(now)
		for _, m := range avail {
			if m.ID == trimmed {
				if c.watchReady(m, allowCredits) {
					return ModelWatch{}, fmt.Errorf("model %q is already %s (%s)", trimmed, m.State, m.Reason)
				}
				break
			}
		}
	}

	for _, existing := range c.metadata.Watches {
		if existing.Model == trimmed {
			return existing, nil
		}
	}
	w := ModelWatch{
		Model:        trimmed,
		CreatedAt:    now.UTC().Format(time.RFC3339),
		Note:         strings.TrimSpace(note),
		AllowCredits: allowCredits,
	}
	old := c.metadata
	c.pruneRecoveriesLocked(now, w.Model)
	c.metadata.Watches = append(c.metadata.Watches, w)
	if err := c.persistMetadataLocked(); err != nil {
		c.metadata = old
		return ModelWatch{}, err
	}
	return w, nil
}

// RemoveWatch cancels an active model recovery watch.
func (c *Controller) RemoveWatch(model string) (bool, error) {
	trimmed := strings.TrimSpace(model)
	c.mu.Lock()
	defer c.mu.Unlock()
	kept := make([]ModelWatch, 0, len(c.metadata.Watches))
	removed := false
	for _, w := range c.metadata.Watches {
		if w.Model == trimmed {
			removed = true
			continue
		}
		kept = append(kept, w)
	}
	if removed {
		old := c.metadata.Watches
		c.metadata.Watches = kept
		if err := c.persistMetadataLocked(); err != nil {
			c.metadata.Watches = old
			return false, err
		}
	}
	return removed, nil
}

// evaluateWatchesLocked checks active watches against freshly updated accounts
// and returns completed watches to notify outside the lock.
func (c *Controller) evaluateWatchesLocked(accounts []AccountStatus, now time.Time) []WatchCompletion {
	if len(c.metadata.Watches) == 0 || len(accounts) == 0 {
		return nil
	}
	avail := c.availabilityLocked(now)
	byModel := make(map[string]ModelAvailability, len(avail))
	for _, m := range avail {
		byModel[m.ID] = m
	}

	old := c.metadata
	var completed []WatchCompletion
	kept := make([]ModelWatch, 0, len(c.metadata.Watches))
	for _, w := range c.metadata.Watches {
		m, ok := byModel[w.Model]
		if !ok {
			kept = append(kept, w)
			continue
		}
		if c.watchReady(m, w.AllowCredits) {
			if c.desktopAlerts {
				c.rememberRecoveryLocked(w, now)
			}
			completed = append(completed, WatchCompletion{
				Model:          w.Model,
				State:          m.State,
				PrimaryAccount: m.PrimaryAccount,
				CreditOnly:     m.State == "restricted",
				CompletedAt:    now.UTC().Format(time.RFC3339),
				Reason:         m.Reason,
				Provider:       m.Provider,
			})
		} else {
			kept = append(kept, w)
		}
	}
	if len(completed) > 0 {
		c.metadata.Watches = kept
		if err := c.persistMetadataLocked(); err != nil {
			c.metadata = old
			c.log.Warn("watch completion could not be saved, retrying next pass")
			return nil
		}
	}
	return completed
}

// Management returns the underlying CLIProxyAPI ManagementClient (or nil if disabled).
func (c *Controller) Management() *ManagementClient {
	return c.mgmt
}

// RemoveAccount cleans up local display names, overrides, and runtime memory for
// a credential removed via CLIProxyAPI, then schedules an immediate sync pass.
func (c *Controller) RemoveAccount(name string) {
	c.mu.Lock()
	delete(c.metadata.DisplayNames, name)
	delete(c.metadata.Archives, name)
	c.snapshot.ArchivedAccounts = slices.DeleteFunc(c.snapshot.ArchivedAccounts, func(a ArchivedAccount) bool {
		return a.Name == name
	})
	if c.inFlight {
		if c.invalidated == nil {
			c.invalidated = make(map[string]bool)
		}
		c.invalidated[name] = true
	}
	c.forgetAccountLocked(name)
	kept, dropped := DropOverrides(c.overrides, func(o Override) bool { return o.Account == name })
	if len(dropped) > 0 {
		c.overrides = kept
		c.persistOverridesLocked()
	}
	c.recomputeLocked(c.nowFn())
	c.persistMetadataLocked()
	c.persistRuntimeLocked()
	c.persistStateLocked()
	c.mu.Unlock()
	c.TriggerSync()
}

func (c *Controller) forgetAccountLocked(name string) {
	delete(c.runtime, name)
	c.snapshot.Accounts = slices.DeleteFunc(c.snapshot.Accounts, func(a AccountStatus) bool {
		return a.Name == name
	})
}

// RecoveryNotice holds only the information needed to recheck a confirmed
// recovery after a restart. The user's watch note and account are omitted.
type RecoveryNotice struct {
	Model        string `json:"model"`
	At           int64  `json:"at"`
	AllowCredits bool   `json:"allowCredits,omitempty"`
}

func (c *Controller) EnableDesktopAlerts() {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.desktopAlerts = true
}

func (c *Controller) rememberRecoveryLocked(w ModelWatch, now time.Time) {
	c.pruneRecoveriesLocked(now, w.Model)
	if len(c.metadata.Recoveries) >= 256 {
		c.metadata.Recoveries = c.metadata.Recoveries[len(c.metadata.Recoveries)-255:]
	}
	c.metadata.Recoveries = append(c.metadata.Recoveries, RecoveryNotice{Model: w.Model, At: now.UnixMilli(), AllowCredits: w.AllowCredits})
}

func (c *Controller) pruneRecoveriesLocked(now time.Time, replace string) {
	// Preserve the prior slice for rollback if a watch mutation cannot be saved.
	keep := make([]RecoveryNotice, 0, len(c.metadata.Recoveries))
	for _, v := range c.metadata.Recoveries {
		if v.Model != "" && v.Model != replace && v.At <= now.UnixMilli() && v.At > now.Add(-StaleUsageMaxAge).UnixMilli() {
			keep = append(keep, v)
		}
	}
	c.metadata.Recoveries = keep
}

// RecentRecoveries bridges the gap between controller passes and desktop
// polls, including watches added and completed between consecutive polls.
func (c *Controller) RecentRecoveries() []ModelWatch {
	c.mu.Lock()
	defer c.mu.Unlock()
	if !c.desktopAlerts {
		return nil
	}
	before := len(c.metadata.Recoveries)
	c.pruneRecoveriesLocked(c.nowFn(), "")
	if len(c.metadata.Recoveries) != before {
		c.persistMetadataLocked()
	}
	out := make([]ModelWatch, 0, len(c.metadata.Recoveries))
	for _, v := range c.metadata.Recoveries {
		out = append(out, ModelWatch{Model: v.Model, CreatedAt: time.UnixMilli(v.At).UTC().Truncate(time.Second).Format(time.RFC3339), AllowCredits: v.AllowCredits})
	}
	return out
}
