package proxy

import (
	"bytes"
	"encoding/json"
	"errors"
	"math"
	"strings"

	"github.com/kylebegeman/conduit/internal/engine"
	"github.com/kylebegeman/conduit/internal/jsonscan"
	"github.com/kylebegeman/conduit/internal/policy"
	"github.com/kylebegeman/conduit/internal/telemetry"
)

var errEmbeddedPolicy = errors.New("invalid embedded routing parameters")

// Strip the external proxy's model prefix and enforce it as an exact provider
// constraint. Resolve the public model once, before any SDK alias handling.
func embeddedRequest(body []byte, model, route string, client *policy.Client, socket bool) ([]byte, *engine.Turn, error) {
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
	// Fast single-pass validation and span extraction. Falls back to map
	// unmarshal/marshal if duplicate keys, escaped top-level keys, or deep
	// nesting are present so conflicting first/last-key decoders can never
	// authorize a different model or tier than the provider sees.
	var (
		stackKeys [32][]byte
		seenKeys  = stackKeys[:0]
		seenMap   map[string]struct{}
		duplicate bool
		nonASCII  bool
		forbidden bool
		badCase   bool
		hasModel  bool
		modelSpan [2]int
		hasTier   bool
		tierSpan  [2]int
		hasSpeed  bool
		speedSpan [2]int
	)
	ok, fb, _ := jsonscan.WalkObject(body, func(key []byte, valStart, valEnd int) {
		if forbidden || badCase || duplicate || nonASCII {
			return
		}
		for _, c := range key {
			if c >= 0x80 {
				nonASCII = true
				return
			}
		}
		if seenMap != nil {
			if _, exists := seenMap[string(key)]; exists {
				duplicate = true
				return
			}
			seenMap[string(key)] = struct{}{}
		} else {
			for _, prev := range seenKeys {
				if bytes.Equal(prev, key) {
					duplicate = true
					return
				}
			}
			if len(seenKeys) < cap(seenKeys) {
				seenKeys = append(seenKeys, key)
			} else {
				seenMap = make(map[string]struct{}, len(seenKeys)+16)
				for _, prev := range seenKeys {
					seenMap[string(prev)] = struct{}{}
				}
				seenMap[string(key)] = struct{}{}
			}
		}
		switch classifyEmbeddedKey(key) {
		case embeddedKeyForbidden:
			forbidden = true
		case embeddedKeyBadCase:
			badCase = true
		case embeddedKeyModel:
			hasModel = true
			modelSpan = [2]int{valStart, valEnd}
		case embeddedKeyTier:
			hasTier = true
			tierSpan = [2]int{valStart, valEnd}
		case embeddedKeySpeed:
			hasSpeed = true
			speedSpan = [2]int{valStart, valEnd}
		}
	})
	if forbidden || badCase {
		return nil, nil, errEmbeddedPolicy
	}
	if fb || duplicate || nonASCII {
		return embeddedRequestFallback(body, model, forwarded, route, t)
	}
	if !ok {
		return nil, nil, errEmbeddedPolicy
	}

	type spanReplace struct {
		start, end int
		val        []byte
	}
	var reps [2]spanReplace
	nReps := 0

	if route != "gemini" {
		if !hasModel {
			return nil, nil, errEmbeddedPolicy
		}
		rawModel := body[modelSpan[0]:modelSpan[1]]
		actual, validStr := decodeSimpleJSONString(rawModel)
		if !validStr || strings.TrimSpace(actual) != forwarded {
			return nil, nil, errEmbeddedPolicy
		}
		if actual != model || bytes.IndexByte(rawModel, '\\') >= 0 {
			quoted, err := json.Marshal(model)
			if err != nil {
				return nil, nil, errEmbeddedPolicy
			}
			reps[nReps] = spanReplace{start: modelSpan[0], end: modelSpan[1], val: quoted}
			nReps++
		}
	} else if hasModel {
		return nil, nil, errEmbeddedPolicy
	}

	if hasTier {
		rawTier := body[tierSpan[0]:tierSpan[1]]
		v, validStr := decodeSimpleJSONString(rawTier)
		if !validStr {
			return nil, nil, errEmbeddedPolicy
		}
		tier, err := engine.Tier(v)
		if err != nil || tier == "" {
			return nil, nil, errEmbeddedPolicy
		}
		t.Tier = tier
		if v != tier || bytes.IndexByte(rawTier, '\\') >= 0 {
			quoted, err := json.Marshal(tier)
			if err != nil {
				return nil, nil, errEmbeddedPolicy
			}
			reps[nReps] = spanReplace{start: tierSpan[0], end: tierSpan[1], val: quoted}
			nReps++
		}
	}

	// The Claude translator maps speed=fast to priority after executor
	// authorization. Resolve it here so it cannot override an explicit cap.
	if hasSpeed {
		if route != "messages" && route != "messages_count" {
			return nil, nil, errEmbeddedPolicy
		}
		speed, validStr := decodeSimpleJSONString(body[speedSpan[0]:speedSpan[1]])
		if !validStr {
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

	if nReps != 0 {
		if nReps == 2 && reps[1].start < reps[0].start {
			reps[0], reps[1] = reps[1], reps[0]
		}
		out := make([]byte, 0, len(body)+32)
		cursor := 0
		for i := 0; i < nReps; i++ {
			out = append(out, body[cursor:reps[i].start]...)
			out = append(out, reps[i].val...)
			cursor = reps[i].end
		}
		out = append(out, body[cursor:]...)
		body = out
	}

	// Token holds and the WebSocket replay threshold use the compact,
	// HTML-escaped size that the original map encoder produced. Avoid a second
	// pass where size is irrelevant or ProcessJSONBody already normalized it.
	metered := client != nil && client.TokensPerDay > 0
	canonical := client != nil && client.CanonicalizeJSON && route != "gemini"
	if canonical || (!socket && !metered) {
		return body, t, nil
	}
	data, err := json.Marshal(json.RawMessage(body))
	if err != nil {
		return nil, nil, errEmbeddedPolicy
	}
	return data, t, nil
}

type embeddedKeyKind uint8

const (
	embeddedKeyOther embeddedKeyKind = iota
	embeddedKeyForbidden
	embeddedKeyBadCase
	embeddedKeyModel
	embeddedKeyTier
	embeddedKeySpeed
)

func classifyEmbeddedKey(key []byte) embeddedKeyKind {
	switch len(key) {
	case 4:
		if string(key) == "type" {
			return embeddedKeyOther
		}
		if eqFoldBytes(key, "type") {
			return embeddedKeyBadCase
		}
	case 5:
		if string(key) == "model" {
			return embeddedKeyModel
		}
		if string(key) == "speed" {
			return embeddedKeySpeed
		}
		if eqFoldBytes(key, "model") || eqFoldBytes(key, "speed") {
			return embeddedKeyBadCase
		}
	case 8:
		if eqFoldBytes(key, "provider") {
			return embeddedKeyForbidden
		}
		if string(key) == "generate" {
			return embeddedKeyOther
		}
		if eqFoldBytes(key, "generate") {
			return embeddedKeyBadCase
		}
	case 9:
		if eqFoldBytes(key, "providers") || eqFoldBytes(key, "fallbacks") {
			return embeddedKeyForbidden
		}
	case 10:
		if string(key) == "max_tokens" {
			return embeddedKeyOther
		}
		if eqFoldBytes(key, "max_tokens") {
			return embeddedKeyBadCase
		}
	case 12:
		if string(key) == "service_tier" {
			return embeddedKeyTier
		}
		if eqFoldBytes(key, "service_tier") {
			return embeddedKeyBadCase
		}
	case 14:
		if eqFoldBytes(key, "model_provider") {
			return embeddedKeyForbidden
		}
	case 15:
		if eqFoldBytes(key, "fallback_models") {
			return embeddedKeyForbidden
		}
	case 17:
		if string(key) == "max_output_tokens" {
			return embeddedKeyOther
		}
		if eqFoldBytes(key, "max_output_tokens") {
			return embeddedKeyBadCase
		}
	case 20:
		if string(key) == "previous_response_id" {
			return embeddedKeyOther
		}
		if eqFoldBytes(key, "previous_response_id") {
			return embeddedKeyBadCase
		}
	case 21:
		if string(key) == "max_completion_tokens" {
			return embeddedKeyOther
		}
		if eqFoldBytes(key, "max_completion_tokens") {
			return embeddedKeyBadCase
		}
	}
	return embeddedKeyOther
}

func eqFoldBytes(b []byte, lower string) bool {
	if len(b) != len(lower) {
		return false
	}
	for i := 0; i < len(b); i++ {
		c := b[i]
		if c >= 'A' && c <= 'Z' {
			c += 'a' - 'A'
		}
		if c != lower[i] {
			return false
		}
	}
	return true
}

func decodeSimpleJSONString(raw []byte) (string, bool) {
	if len(raw) < 2 || raw[0] != '"' || raw[len(raw)-1] != '"' {
		return "", false
	}
	inner := raw[1 : len(raw)-1]
	if bytes.IndexByte(inner, '\\') >= 0 {
		var s string
		if json.Unmarshal(raw, &s) != nil {
			return "", false
		}
		return s, true
	}
	return string(inner), true
}

func embeddedRequestFallback(body []byte, model, forwarded, route string, t *engine.Turn) ([]byte, *engine.Turn, error) {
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
	} else if _, ok := fields["model"]; ok {
		return nil, nil, errEmbeddedPolicy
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

// settleTurn charges nothing for a turn that no account was allowed to take: nothing was sent.
func settleTurn(lease *policy.Lease, u telemetry.TokenUsage, rec *telemetry.RequestRecord) {
	if rec.Status == "refused" && rec.Attempts == 0 {
		var none int64
		lease.Settle(&none, true)
		return
	}
	settleUsage(lease, u, rec.Status == "success")
}

// Only a complete pair on a successful turn can refund the reservation.
// A partial counter can still establish that the estimate was too low.
func settleUsage(lease *policy.Lease, u telemetry.TokenUsage, success bool) {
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
