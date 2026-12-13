package proxy

import (
	"bytes"
	"encoding/json"
	"errors"
	"math"
	"strings"

	"github.com/kylebegeman/conduit/internal/engine"
	"github.com/kylebegeman/conduit/internal/policy"
	"github.com/kylebegeman/conduit/internal/telemetry"
)

var errEmbeddedPolicy = errors.New("invalid embedded routing parameters")

// Strip the external proxy's model prefix and enforce it as an exact provider
// constraint. Resolve the public model once, before any SDK alias handling.
func embeddedRequest(body []byte, model, route string, client *policy.Client) ([]byte, *engine.Turn, error) {
	if model == "" || len(model) > 256 || strings.ContainsAny(model, "\r\n\x00") {
		return nil, nil, errEmbeddedPolicy
	}
	t := &engine.Turn{Model: model}
	forwarded := model
	if client != nil {
		var refusal *policy.RefusalError
		forwarded, refusal = client.ValidateModel(model)
		if refusal != nil {
			return nil, nil, refusal
		}
		if forwarded != model {
			prefix := strings.TrimSuffix(forwarded, model)
			if !strings.HasSuffix(prefix, "/") || len(prefix) < 2 {
				return nil, nil, errEmbeddedPolicy
			}
			t.Provider = strings.ToLower(strings.TrimSuffix(prefix, "/"))
		}
		t.Preserve = client.Credits == "preserve"
	}
	// A single canonical object prevents conflicting first/last-key decoders
	// from authorizing a different model or tier than the provider sees.
	var fields map[string]json.RawMessage
	if json.Unmarshal(body, &fields) != nil || fields == nil {
		return nil, nil, errEmbeddedPolicy
	}
	for k := range fields {
		switch strings.ToLower(k) {
		case "provider", "providers", "model_provider", "fallbacks", "fallback_models":
			return nil, nil, errEmbeddedPolicy
		case "model", "service_tier", "speed", "max_tokens", "max_output_tokens", "max_completion_tokens", "type", "previous_response_id", "generate":
			if k != strings.ToLower(k) {
				return nil, nil, errEmbeddedPolicy
			}
		}
	}
	if route != "gemini" {
		var actual string
		if json.Unmarshal(fields["model"], &actual) != nil || strings.TrimSpace(actual) != forwarded {
			return nil, nil, errEmbeddedPolicy
		}
		fields["model"], _ = json.Marshal(model)
	} else {
		if _, ok := fields["model"]; ok {
			return nil, nil, errEmbeddedPolicy
		}
		if client != nil && client.MaxOutputTokens > 0 {
			var gen map[string]json.RawMessage
			if raw, ok := fields["generationConfig"]; ok && json.Unmarshal(raw, &gen) != nil {
				return nil, nil, errEmbeddedPolicy
			}
			if gen == nil {
				gen = make(map[string]json.RawMessage)
			}
			var limit int
			if json.Unmarshal(gen["maxOutputTokens"], &limit) != nil || limit <= 0 || limit > client.MaxOutputTokens {
				gen["maxOutputTokens"], _ = json.Marshal(client.MaxOutputTokens)
			}
			fields["generationConfig"], _ = json.Marshal(gen)
		}
	}
	if raw, ok := fields["service_tier"]; ok {
		var v string
		if json.Unmarshal(raw, &v) != nil || bytes.Equal(raw, []byte("null")) {
			return nil, nil, errEmbeddedPolicy
		}
		tier, err := engine.Tier(v)
		if err != nil || tier == "" {
			return nil, nil, errEmbeddedPolicy
		}
		t.Tier = tier
		fields["service_tier"], _ = json.Marshal(tier)
	}
	// The Claude translator maps speed=fast to priority after executor
	// authorization. Resolve it here so it cannot override an explicit cap.
	if raw, ok := fields["speed"]; ok {
		var speed string
		if json.Unmarshal(raw, &speed) != nil || (route != "messages" && route != "messages_count") {
			return nil, nil, errEmbeddedPolicy
		}
		switch speed {
		case "fast":
			if t.Tier != "" && t.Tier != "priority" {
				return nil, nil, errEmbeddedPolicy
			}
			t.Tier = "priority"
		case "standard":
			if t.Tier == "priority" || t.Tier == "ultrafast" {
				return nil, nil, errEmbeddedPolicy
			}
		default:
			return nil, nil, errEmbeddedPolicy
		}
	}
	data, err := json.Marshal(fields)
	return data, t, err
}

// Only a complete pair on a successful turn can refund the reservation.
// A partial counter can still establish that the estimate was too low.
func settleEmbedded(lease *policy.Lease, u telemetry.TokenUsage, success bool) {
	var charge int64
	for _, count := range []*int64{u.InputTokens, u.OutputTokens} {
		if count == nil || *count < 0 {
			success = false
		} else if *count > math.MaxInt64-charge {
			charge = math.MaxInt64
		} else {
			charge += *count
		}
	}
	lease.Settle(&charge, success)
}
