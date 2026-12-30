package policy

import (
	"testing"

	"github.com/kylebegeman/conduit/internal/config"
)

// The configuration alone says whether a request without a key gets in.
func TestOpenToOtherDevicesAgreesWithTheGateway(t *testing.T) {
	key := config.ClientConfig{Key: "fixture-one", Routes: []string{"chat"}}
	device := config.ClientConfig{DeviceKeys: map[string]string{"laptop": "fixture-two"}}
	for _, tc := range []struct {
		name     string
		require  bool
		fallback string
		clients  map[string]config.ClientConfig
		open     bool
	}{
		{"no clients", false, "", nil, true},
		{"no clients, key required", true, "", nil, false},
		{"one client", false, "", map[string]config.ClientConfig{"a": key}, false},
		{"one default client", false, "a", map[string]config.ClientConfig{"a": key}, true},
		{"one default client, key required", true, "a", map[string]config.ClientConfig{"a": key}, false},
		{"one default client with device keys", false, "a", map[string]config.ClientConfig{"a": device}, false},
		{"two clients", false, "a", map[string]config.ClientConfig{"a": key, "b": {}}, false},
	} {
		fc := &config.FileConfig{Clients: tc.clients}
		fc.Listeners.Local.RequireAuth, fc.Listeners.Local.DefaultClient = tc.require, tc.fallback
		m, err := NewManager(t.Context(), fc, nil)
		if err != nil {
			t.Fatal(err)
		}
		if _, admitted := m.ResolveRequest("", tc.require); admitted != tc.open {
			t.Errorf("%s: the gateway admits a request without a key: %v", tc.name, admitted)
		}
		for addr, remote := range map[string]bool{
			"0.0.0.0:8317": true, ":8317": true, "[::]:8317": true, "192.168.1.4:8317": true,
			"127.0.0.1:8317": false, "localhost:8317": false, "[::1]:8317": false,
		} {
			fc.Listeners.Local.Addr = addr
			if got := fc.OpenToOtherDevices(); got != (tc.open && remote) {
				t.Errorf("%s at %s: %v", tc.name, addr, got)
			}
		}
	}
}
