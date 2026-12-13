package proxy

import (
	"github.com/kylebegeman/conduit/internal/policy"
	"testing"
)

func TestEmbeddedBillingAndProvider(t *testing.T) {
	client := &policy.Client{ProviderPins: map[string]string{"*": "codex/"}, Credits: "preserve"}
	for _, tc := range []struct {
		fields, want string
		deny         bool
	}{
		{`"speed":"fast"`, "priority", false},
		{`"service_tier":"fast"`, "priority", false},
		{`"speed":"fast","service_tier":"default"`, "", true},
		{`"speed":"fast","service_tier":"standard_only"`, "", true},
		{`"speed":"standard","service_tier":"priority"`, "", true},
		{`"service_tier":null`, "", true},
		{`"service_Tier":"priority"`, "", true},
		{`"provider":"other"`, "", true},
		{`"service_tier":"premium"`, "", true},
		{`"model":"other"`, "", true},
	} {
		_, turn, err := embeddedRequest([]byte(`{"model":"codex/test",`+tc.fields+`}`), "test", "messages", client)
		if tc.deny {
			if err == nil {
				t.Errorf("allowed %s", tc.fields)
			}
			continue
		}
		if err != nil || turn.Tier != tc.want || turn.Provider != "codex" || !turn.Preserve {
			t.Errorf("routing %s: %+v %v", tc.fields, turn, err)
		}
	}
}
