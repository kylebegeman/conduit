package proxy

import (
	"testing"

	"github.com/kylebegeman/conduit/internal/policy"
)

// The request records and the counters show side by side, so they use one name.
func TestClientLabel(t *testing.T) {
	for want, client := range map[string]*policy.Client{policy.Keyless: nil, "app": {Name: "app"}} {
		if got := clientLabel(client); got != want {
			t.Errorf("%+v is called %q, want %q", client, got, want)
		}
	}
}
