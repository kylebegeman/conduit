package policy

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"reflect"

	"github.com/kylebegeman/conduit/internal/config"
)

// Each distinct static policy gets a non-zero-sized identity. A removed and
// re-added client cannot inherit an open socket from an earlier incarnation.
type profileVersion struct{ marker byte }

func (snap *clientSnapshot) sameIdentity(prev, current *Client) bool {
	if current == nil || prev == nil || current.generation != prev.generation {
		return false
	}
	if prev.implicit && (snap.requiresCredential() || snap.defaultClient == nil || snap.defaultClient.Name != prev.Name) {
		return false
	}
	if prev.Device != "" {
		digest, ok := current.deviceKeys[prev.Device]
		return ok && digest == prev.KeyDigest
	}
	return prev.HasKey == current.HasKey && prev.KeyDigest == current.KeyDigest
}

// RefreshClient preserves authenticated device binding across dashboard edits.
// Changing a static profile or revoking its credential requires reconnecting.
func (m *Manager) RefreshClient(prev *Client) (*Client, bool) {
	if prev == nil {
		return nil, false
	}
	snap := m.clientSnap.Load()
	current := snap.byName[prev.Name]
	if !snap.sameIdentity(prev, current) {
		return nil, false
	}
	bound := *current
	bound.Device, bound.KeyDigest, bound.HasKey = prev.Device, prev.KeyDigest, prev.HasKey
	bound.implicit = prev.implicit
	return &bound, true
}

func sameProfile(a, b *Client) bool {
	if a == nil || b == nil {
		return false
	}
	x, y := *a, *b
	for _, v := range []*Client{&x, &y} {
		v.deviceKeys = nil
		v.HasKey = false
		v.KeyDigest = [32]byte{}
		v.generation = nil
	}
	return reflect.DeepEqual(x, y)
}

// ReloadClients resolves credentials before taking the admission lock. The
// active ledger, leases, and drain flag stay with the running manager.
func (m *Manager) ReloadClients(ctx context.Context, fc *config.FileConfig) error {
	copyConfig := *fc
	copyConfig.StateDir = ""
	candidate, err := NewManager(ctx, &copyConfig, m.nowFn)
	if err != nil {
		return err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if (m.HasAuthClients() && !candidate.HasAuthClients() || m.RequiresCredential() && !candidate.RequiresCredential()) && !fc.Listeners.Local.RequireAuth {
		return errors.New("reload would remove all authentication from the gateway")
	}
	if m.policiesPath != "" {
		candidate.policiesPath = m.policiesPath
		if err := candidate.loadMutablePoliciesLocked(); err != nil {
			return err
		}
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if m.policiesPath != "" {
		if _, err := os.Stat(m.policiesPath); err == nil {
			if err := candidate.savePoliciesLocked(candidate.currentMutableLocked()); err != nil {
				return err
			}
		} else if !os.IsNotExist(err) {
			return err
		}
	}
	m.configured = candidate.configured
	for name, cl := range candidate.clients {
		if prev := m.clients[name]; sameProfile(prev, cl) {
			cl.generation = prev.generation
		}
		if _, ok := m.ledger.Clients[name]; !ok {
			m.ledger.Clients[name] = ClientCounter{}
		}
	}
	m.clients = candidate.clients
	m.shortKeys = candidate.shortKeys
	m.maxConcurrent, m.interactiveReserved = candidate.maxConcurrent, candidate.interactiveReserved
	m.defaultClient = candidate.defaultClient
	m.revision = m.computeRevisionLocked()
	m.publishClientSnapshotLocked()
	return nil
}

// ResolveRequest authenticates and selects any legacy loopback default from a
// single snapshot. Named multi-client and device credentials never fall back.
func (m *Manager) ResolveRequest(raw string, required bool) (*Client, bool) {
	snap := m.clientSnap.Load()
	if snap == nil {
		return nil, !required
	}
	if raw != "" {
		if match := snap.match(raw); match != nil {
			return match, true
		}
	}
	if required || snap.requiresCredential() {
		return nil, false
	}
	return snap.defaultClient, true
}

func (snap *clientSnapshot) requiresCredential() bool {
	return len(snap.byName) > 1 || (len(snap.byName) == 1 && (snap.defaultClient == nil || len(snap.defaultClient.deviceKeys) > 0))
}

func (m *Manager) RequiresCredential() bool {
	snap := m.clientSnap.Load()
	return snap != nil && snap.requiresCredential()
}

func (m *Manager) savePoliciesLocked(next MutablePoliciesFile) error {
	if m.policiesPath == "" {
		return nil
	}
	data, err := json.MarshalIndent(struct {
		MutablePoliciesFile
		Configured MutablePoliciesFile `json:"configured"`
	}{next, m.configured}, "", "  ")
	if err != nil {
		return err
	}
	return atomicWriteFile(m.policiesPath, data, 0600)
}

// Preserve dashboard edits to fields left unchanged in YAML. An operator
// changing an explicit limit in YAML supersedes the old dashboard value.
func mergeDeclared(saved *MutablePoliciesFile, base, current MutablePoliciesFile) {
	if base.MaxConcurrent != current.MaxConcurrent {
		saved.MaxConcurrent = current.MaxConcurrent
	}
	if base.InteractiveReserved != current.InteractiveReserved {
		saved.InteractiveReserved = current.InteractiveReserved
	}
	for name, pol := range saved.Clients {
		old, known := base.Clients[name]
		now, exists := current.Clients[name]
		if !known || !exists {
			delete(saved.Clients, name)
			continue
		}
		if !reflect.DeepEqual(old.AllowedModels, now.AllowedModels) {
			pol.AllowedModels = now.AllowedModels
		}
		if old.Credits != now.Credits {
			pol.Credits = now.Credits
		}
		if old.MaxConcurrent != now.MaxConcurrent {
			pol.MaxConcurrent = now.MaxConcurrent
		}
		if old.RequestsPerDay != now.RequestsPerDay {
			pol.RequestsPerDay = now.RequestsPerDay
		}
		if old.TokensPerDay != now.TokensPerDay {
			pol.TokensPerDay = now.TokensPerDay
		}
		if old.MaxOutputTokens != now.MaxOutputTokens {
			pol.MaxOutputTokens = now.MaxOutputTokens
		}
		saved.Clients[name] = pol
	}
}

// AllowsAnonymous is distinct from allowing an unkeyed request through a
// selected default policy. Old anonymous sockets must never skip that policy.
func (m *Manager) AllowsAnonymous() bool {
	snap := m.clientSnap.Load()
	return snap == nil || len(snap.byName) == 0
}
