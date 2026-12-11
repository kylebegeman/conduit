package policy

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/kylebegeman/conduit/internal/config"
	"github.com/kylebegeman/conduit/internal/router"
	"github.com/kylebegeman/conduit/internal/secrets"
)

var routingOverrides = []string{"fallbacks", "fallback_models", "model_provider", "provider", "providers"}

// RefusalError represents a policy, authentication, or resource admission failure.
type RefusalError struct {
	HTTPStatus int
	Reason     string // policy | concurrency | requests | tokens | maintenance | authentication
	Type       string
	Message    string
}

func (e *RefusalError) Error() string { return e.Message }

type providerPin struct {
	pattern string
	prefix  string
}

// Client is a resolved, runtime-authenticated client profile.
type Client struct {
	Name                 string
	KeyDigest            [32]byte
	HasKey               bool
	UpstreamKey          string
	Interactive          bool
	AllowWebSockets      bool
	AllowDeviceHeader    bool
	AllowThreadHeader    bool
	Routes               map[string]struct{}
	AllowedModels        *[]string // nil = full catalog; empty = disabled
	ForbidModelSubstring []string
	ProviderPins         map[string]string
	Credits              string
	MaxConcurrent        int
	RequestsPerDay       int
	TokensPerDay         int64
	MaxOutputTokens      int
	MaxBodyBytes         int64
	CanonicalizeJSON     bool
	StrictRoutingFields  bool
	NativeIdentity       string

	compiled    bool
	allowedSet  map[string]struct{}
	forbidLower []string
	sortedPins  []providerPin
}

func (c *Client) compile() {
	if c == nil {
		return
	}
	if c.AllowedModels != nil {
		set := make(map[string]struct{}, len(*c.AllowedModels))
		for _, m := range *c.AllowedModels {
			set[m] = struct{}{}
		}
		c.allowedSet = set
	} else {
		c.allowedSet = nil
	}
	if len(c.ForbidModelSubstring) > 0 {
		fl := make([]string, 0, len(c.ForbidModelSubstring))
		for _, sub := range c.ForbidModelSubstring {
			if s := strings.ToLower(strings.TrimSpace(sub)); s != "" {
				fl = append(fl, s)
			}
		}
		c.forbidLower = fl
	} else {
		c.forbidLower = nil
	}
	if len(c.ProviderPins) > 0 {
		pins := make([]providerPin, 0, len(c.ProviderPins))
		for p, pref := range c.ProviderPins {
			pins = append(pins, providerPin{pattern: p, prefix: pref})
		}
		sort.Slice(pins, func(i, j int) bool {
			if len(pins[i].pattern) != len(pins[j].pattern) {
				return len(pins[i].pattern) > len(pins[j].pattern)
			}
			return pins[i].pattern < pins[j].pattern
		})
		c.sortedPins = pins
	} else {
		c.sortedPins = nil
	}
	c.compiled = true
}

// AllowsRoute reports whether this client may invoke the named route.
func (c *Client) AllowsRoute(route string) bool {
	if c == nil || len(c.Routes) == 0 {
		return true
	}
	_, ok := c.Routes[route]
	return ok
}

// ValidateModel checks forbidden substrings and exact model allowlists, returning
// the pinned upstream model name if provider_pins match.
func (c *Client) ValidateModel(model string) (forwardedModel string, err *RefusalError) {
	trimmed := strings.TrimSpace(model)
	if c.compiled {
		if len(c.forbidLower) > 0 {
			lower := strings.ToLower(trimmed)
			for _, s := range c.forbidLower {
				if strings.Contains(lower, s) {
					return "", &RefusalError{
						HTTPStatus: http.StatusForbidden,
						Reason:     "policy",
						Type:       "model_forbidden",
						Message:    fmt.Sprintf("Model is not permitted for client %q.", c.Name),
					}
				}
			}
		}
		if c.AllowedModels != nil {
			if _, ok := c.allowedSet[trimmed]; !ok {
				return "", &RefusalError{
					HTTPStatus: http.StatusForbidden,
					Reason:     "policy",
					Type:       "model_not_allowed",
					Message:    fmt.Sprintf("Model is not in the allowlist for client %q.", c.Name),
				}
			}
		}
		forwarded := trimmed
		if len(c.sortedPins) > 0 && trimmed != "" {
			for _, pin := range c.sortedPins {
				if router.MatchGlob(pin.pattern, trimmed) {
					forwarded = pin.prefix + trimmed
					break
				}
			}
		}
		return forwarded, nil
	}

	if len(c.ForbidModelSubstring) > 0 {
		lower := strings.ToLower(trimmed)
		for _, sub := range c.ForbidModelSubstring {
			if s := strings.ToLower(strings.TrimSpace(sub)); s != "" && strings.Contains(lower, s) {
				return "", &RefusalError{
					HTTPStatus: http.StatusForbidden,
					Reason:     "policy",
					Type:       "model_forbidden",
					Message:    fmt.Sprintf("Model is not permitted for client %q.", c.Name),
				}
			}
		}
	}
	if c.AllowedModels != nil {
		allowed := false
		for _, m := range *c.AllowedModels {
			if m == trimmed {
				allowed = true
				break
			}
		}
		if !allowed {
			return "", &RefusalError{
				HTTPStatus: http.StatusForbidden,
				Reason:     "policy",
				Type:       "model_not_allowed",
				Message:    fmt.Sprintf("Model is not in the allowlist for client %q.", c.Name),
			}
		}
	}
	// Apply provider pinning prefix if configured (longest matching pattern wins).
	forwarded := trimmed
	if len(c.ProviderPins) > 0 && trimmed != "" {
		patterns := make([]string, 0, len(c.ProviderPins))
		for p := range c.ProviderPins {
			patterns = append(patterns, p)
		}
		sort.Slice(patterns, func(i, j int) bool {
			if len(patterns[i]) != len(patterns[j]) {
				return len(patterns[i]) > len(patterns[j])
			}
			return patterns[i] < patterns[j]
		})
		for _, pat := range patterns {
			if router.MatchGlob(pat, trimmed) {
				forwarded = c.ProviderPins[pat] + trimmed
				break
			}
		}
	}
	return forwarded, nil
}

// ProcessJSONBody validates JSON structure, enforces model allowlists, rejects
// disallowed routing overrides, applies provider pins, and optionally
// canonicalizes JSON to eliminate duplicate-key smuggling.
func (c *Client) ProcessJSONBody(raw []byte, route string) (outBody []byte, publicModel string, err *RefusalError) {
	if c == nil {
		// Unauthenticated / single-upstream passthrough: only extract model ID.
		return raw, extractTopLevelModel(raw), nil
	}

	mustInspect := c.CanonicalizeJSON || c.StrictRoutingFields || c.AllowedModels != nil ||
		len(c.ForbidModelSubstring) > 0 || len(c.ProviderPins) > 0 || c.MaxOutputTokens > 0
	if !mustInspect {
		return raw, extractTopLevelModel(raw), nil
	}

	// When full recursive canonicalization is not requested, decode only the top-level
	// JSON object keys into json.RawMessage so large prompt/message arrays are validated
	// by encoding/json without allocating nested Go maps/slices/strings.
	if !c.CanonicalizeJSON {
		return c.processJSONBodyShallow(raw, route)
	}
	return c.processJSONBodyCanonical(raw, route)
}

func (c *Client) processJSONBodyCanonical(raw []byte, route string) (outBody []byte, publicModel string, err *RefusalError) {
	if !json.Valid(raw) {
		return nil, "", &RefusalError{
			HTTPStatus: http.StatusBadRequest,
			Reason:     "policy",
			Type:       "invalid_request_error",
			Message:    "A valid JSON object request body is required.",
		}
	}

	checkOverrides := c.StrictRoutingFields || c.AllowedModels != nil
	var stackTop [16]jsonMember
	members := stackTop[:0]
	hasOverride := false
	modelIdx := -1
	maxTokIdx := -1
	maxOutIdx := -1
	maxCmpIdx := -1

	i := skipWS(raw, 0)
	if i >= len(raw) || raw[i] != '{' {
		return nil, "", &RefusalError{
			HTTPStatus: http.StatusBadRequest,
			Reason:     "policy",
			Type:       "invalid_request_error",
			Message:    "A valid JSON object request body is required.",
		}
	}
	i = skipWS(raw, i+1)
	if i < len(raw) && raw[i] != '}' {
		order := 0
		for {
			if i >= len(raw) || raw[i] != '"' {
				return c.processJSONBodyCanonicalFallback(raw, route)
			}
			kEnd, kOk := scanString(raw, i)
			if !kOk {
				return c.processJSONBodyCanonicalFallback(raw, route)
			}
			key := raw[i+1 : kEnd-1]
			if bytes.IndexByte(key, '\\') >= 0 {
				return c.processJSONBodyCanonicalFallback(raw, route)
			}
			j := skipWS(raw, kEnd)
			if j >= len(raw) || raw[j] != ':' {
				return c.processJSONBodyCanonicalFallback(raw, route)
			}
			vStart, vEnd, vOk := scanValue(raw, j+1)
			if !vOk {
				return c.processJSONBodyCanonicalFallback(raw, route)
			}
			idx := len(members)
			members = append(members, jsonMember{
				kStart: i + 1,
				kEnd:   kEnd - 1,
				vStart: vStart,
				vEnd:   vEnd,
				order:  order,
			})
			order++
			switch string(key) {
			case "model":
				modelIdx = idx
			case "fallbacks", "fallback_models", "model_provider", "provider", "providers":
				if checkOverrides {
					hasOverride = true
				}
			case "max_tokens":
				maxTokIdx = idx
			case "max_output_tokens":
				maxOutIdx = idx
			case "max_completion_tokens":
				maxCmpIdx = idx
			}
			i = skipWS(raw, vEnd)
			if i >= len(raw) {
				return c.processJSONBodyCanonicalFallback(raw, route)
			}
			if raw[i] == ',' {
				i = skipWS(raw, i+1)
				continue
			}
			if raw[i] == '}' {
				break
			}
			return c.processJSONBodyCanonicalFallback(raw, route)
		}
	}

	if modelIdx >= 0 {
		m := &members[modelIdx]
		publicModel = strings.TrimSpace(decodeRawJSONString(raw[m.vStart:m.vEnd]))
	}
	if hasOverride {
		return nil, publicModel, &RefusalError{
			HTTPStatus: http.StatusForbidden,
			Reason:     "policy",
			Type:       "routing_override_forbidden",
			Message:    "Caller-supplied routing override fields are not permitted for this client.",
		}
	}
	if publicModel == "" && c.AllowedModels != nil {
		return nil, "", &RefusalError{
			HTTPStatus: http.StatusForbidden,
			Reason:     "policy",
			Type:       "model_not_allowed",
			Message:    "An explicit allowlisted model ID is required.",
		}
	}

	forwardedModel, rErr := c.ValidateModel(publicModel)
	if rErr != nil {
		return nil, publicModel, rErr
	}

	if forwardedModel != publicModel && publicModel != "" && modelIdx >= 0 {
		b, mErr := json.Marshal(forwardedModel)
		if mErr != nil {
			return nil, publicModel, &RefusalError{
				HTTPStatus: http.StatusBadRequest,
				Reason:     "policy",
				Type:       "invalid_request_error",
				Message:    "Could not serialize canonical request body.",
			}
		}
		members[modelIdx].overrideVal = b
	}

	if c.MaxOutputTokens > 0 {
		var capBuf [24]byte
		capBytes := strconv.AppendInt(capBuf[:0], int64(c.MaxOutputTokens), 10)
		setCap := func(key string, idx int, requirePresent bool) {
			if idx >= 0 {
				m := &members[idx]
				if cur, valid := asRawJSONInt(raw[m.vStart:m.vEnd]); !valid || cur <= 0 || cur > c.MaxOutputTokens {
					if requirePresent || (valid && cur > c.MaxOutputTokens) {
						m.overrideVal = capBytes
					}
				}
			} else if requirePresent {
				members = append(members, jsonMember{
					order:       len(members),
					keyLit:      key,
					overrideVal: capBytes,
				})
			}
		}
		if route == "messages" {
			setCap("max_tokens", maxTokIdx, true)
		} else if route == "responses" {
			setCap("max_output_tokens", maxOutIdx, true)
		} else if route == "chat" {
			setCap("max_tokens", maxTokIdx, false)
			setCap("max_completion_tokens", maxCmpIdx, true)
		}
	}

	out := make([]byte, 0, len(raw)+64)
	canon, ok := emitCanonicalObject(out, raw, members, 1)
	if !ok {
		return c.processJSONBodyCanonicalFallback(raw, route)
	}
	return canon, publicModel, nil
}

func (c *Client) processJSONBodyCanonicalFallback(raw []byte, route string) (outBody []byte, publicModel string, err *RefusalError) {
	var obj map[string]any
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	if jErr := dec.Decode(&obj); jErr != nil || obj == nil {
		return nil, "", &RefusalError{
			HTTPStatus: http.StatusBadRequest,
			Reason:     "policy",
			Type:       "invalid_request_error",
			Message:    "A valid JSON object request body is required.",
		}
	}

	modelVal, _ := obj["model"].(string)
	publicModel = strings.TrimSpace(modelVal)

	if c.StrictRoutingFields || c.AllowedModels != nil {
		for _, field := range routingOverrides {
			if _, exists := obj[field]; exists {
				return nil, publicModel, &RefusalError{
					HTTPStatus: http.StatusForbidden,
					Reason:     "policy",
					Type:       "routing_override_forbidden",
					Message:    "Caller-supplied routing override fields are not permitted for this client.",
				}
			}
		}
	}

	if publicModel == "" && c.AllowedModels != nil {
		return nil, "", &RefusalError{
			HTTPStatus: http.StatusForbidden,
			Reason:     "policy",
			Type:       "model_not_allowed",
			Message:    "An explicit allowlisted model ID is required.",
		}
	}

	forwardedModel, rErr := c.ValidateModel(publicModel)
	if rErr != nil {
		return nil, publicModel, rErr
	}

	if forwardedModel != publicModel && publicModel != "" {
		obj["model"] = forwardedModel
	}

	if c.MaxOutputTokens > 0 {
		if route == "messages" {
			if cur, ok := asInt(obj["max_tokens"]); !ok || cur <= 0 || cur > c.MaxOutputTokens {
				obj["max_tokens"] = c.MaxOutputTokens
			}
		} else if route == "responses" || route == "chat" {
			key := "max_output_tokens"
			if route == "chat" {
				key = "max_completion_tokens"
				if cur, ok := asInt(obj["max_tokens"]); ok && cur > c.MaxOutputTokens {
					obj["max_tokens"] = c.MaxOutputTokens
				}
			}
			if cur, ok := asInt(obj[key]); !ok || cur <= 0 || cur > c.MaxOutputTokens {
				obj[key] = c.MaxOutputTokens
			}
		}
	}

	canon, mErr := json.Marshal(obj)
	if mErr != nil {
		return nil, publicModel, &RefusalError{
			HTTPStatus: http.StatusBadRequest,
			Reason:     "policy",
			Type:       "invalid_request_error",
			Message:    "Could not serialize canonical request body.",
		}
	}
	return canon, publicModel, nil
}

func (c *Client) processJSONBodyShallow(raw []byte, route string) (outBody []byte, publicModel string, err *RefusalError) {
	if !json.Valid(raw) {
		return nil, "", &RefusalError{
			HTTPStatus: http.StatusBadRequest,
			Reason:     "policy",
			Type:       "invalid_request_error",
			Message:    "A valid JSON object request body is required.",
		}
	}

	checkOverrides := c.StrictRoutingFields || c.AllowedModels != nil
	var (
		hasOverride                        bool
		modelSpan                          [2]int
		modelCount                         int
		maxTokSpan, maxOutSpan, maxCmpSpan [2]int
		maxTokCnt, maxOutCnt, maxCmpCnt    int
		closeBraceIdx                      int
	)
	ok, fb, closing := walkTopLevelObjectSpans(raw, func(key []byte, valStart, valEnd int) {
		switch string(key) {
		case "model":
			modelSpan = [2]int{valStart, valEnd}
			modelCount++
		case "fallbacks", "fallback_models", "model_provider", "provider", "providers":
			if checkOverrides {
				hasOverride = true
			}
		case "max_tokens":
			maxTokSpan = [2]int{valStart, valEnd}
			maxTokCnt++
		case "max_output_tokens":
			maxOutSpan = [2]int{valStart, valEnd}
			maxOutCnt++
		case "max_completion_tokens":
			maxCmpSpan = [2]int{valStart, valEnd}
			maxCmpCnt++
		}
	})
	closeBraceIdx = closing
	if fb || modelCount > 1 || maxTokCnt > 1 || maxOutCnt > 1 || maxCmpCnt > 1 {
		return c.processJSONBodyRawMap(raw, route)
	}
	if !ok {
		return nil, "", &RefusalError{
			HTTPStatus: http.StatusBadRequest,
			Reason:     "policy",
			Type:       "invalid_request_error",
			Message:    "A valid JSON object request body is required.",
		}
	}

	if modelCount == 1 {
		publicModel = strings.TrimSpace(decodeRawJSONString(raw[modelSpan[0]:modelSpan[1]]))
	}
	if hasOverride {
		return nil, publicModel, &RefusalError{
			HTTPStatus: http.StatusForbidden,
			Reason:     "policy",
			Type:       "routing_override_forbidden",
			Message:    "Caller-supplied routing override fields are not permitted for this client.",
		}
	}
	if publicModel == "" && c.AllowedModels != nil {
		return nil, "", &RefusalError{
			HTTPStatus: http.StatusForbidden,
			Reason:     "policy",
			Type:       "model_not_allowed",
			Message:    "An explicit allowlisted model ID is required.",
		}
	}

	forwardedModel, rErr := c.ValidateModel(publicModel)
	if rErr != nil {
		return nil, publicModel, rErr
	}

	type replacement struct {
		start, end int
		val        []byte
	}
	var reps [3]replacement
	nReps := 0
	var appendFields []byte

	if forwardedModel != publicModel && publicModel != "" && modelCount == 1 {
		b, mErr := json.Marshal(forwardedModel)
		if mErr != nil {
			return nil, publicModel, &RefusalError{
				HTTPStatus: http.StatusBadRequest,
				Reason:     "policy",
				Type:       "invalid_request_error",
				Message:    "Could not serialize canonical request body.",
			}
		}
		reps[nReps] = replacement{start: modelSpan[0], end: modelSpan[1], val: b}
		nReps++
	}

	if c.MaxOutputTokens > 0 {
		var capBuf [24]byte
		capBytes := strconv.AppendInt(capBuf[:0], int64(c.MaxOutputTokens), 10)
		addOrReplace := func(key string, cnt int, span [2]int, requirePresent bool) {
			if cnt == 1 {
				if cur, valid := asRawJSONInt(raw[span[0]:span[1]]); !valid || cur <= 0 || cur > c.MaxOutputTokens {
					if requirePresent || (valid && cur > c.MaxOutputTokens) {
						reps[nReps] = replacement{start: span[0], end: span[1], val: append([]byte(nil), capBytes...)}
						nReps++
					}
				}
			} else if requirePresent {
				appendFields = append(appendFields, '"')
				appendFields = append(appendFields, key...)
				appendFields = append(appendFields, '"', ':')
				appendFields = append(appendFields, capBytes...)
				appendFields = append(appendFields, ',')
			}
		}
		if route == "messages" {
			addOrReplace("max_tokens", maxTokCnt, maxTokSpan, true)
		} else if route == "responses" {
			addOrReplace("max_output_tokens", maxOutCnt, maxOutSpan, true)
		} else if route == "chat" {
			addOrReplace("max_tokens", maxTokCnt, maxTokSpan, false)
			addOrReplace("max_completion_tokens", maxCmpCnt, maxCmpSpan, true)
		}
	}

	if nReps == 0 && len(appendFields) == 0 {
		return raw, publicModel, nil
	}

	// Sort the tiny replacement list (<= 3 items) by byte offset.
	for i := 1; i < nReps; i++ {
		for j := i; j > 0 && reps[j].start < reps[j-1].start; j-- {
			reps[j], reps[j-1] = reps[j-1], reps[j]
		}
	}

	out := make([]byte, 0, len(raw)+len(appendFields)+64)
	cursor := 0
	for i := 0; i < nReps; i++ {
		out = append(out, raw[cursor:reps[i].start]...)
		out = append(out, reps[i].val...)
		cursor = reps[i].end
	}
	if len(appendFields) > 0 {
		appendFields = appendFields[:len(appendFields)-1] // trim trailing comma
		out = append(out, raw[cursor:closeBraceIdx]...)
		// Check whether the object already has any members before closeBraceIdx.
		hasMembers := false
		for j := closeBraceIdx - 1; j >= 0; j-- {
			switch raw[j] {
			case ' ', '\t', '\r', '\n':
				continue
			case '{':
				hasMembers = false
			default:
				hasMembers = true
			}
			break
		}
		if hasMembers {
			out = append(out, ',')
		}
		out = append(out, appendFields...)
		out = append(out, raw[closeBraceIdx:]...)
	} else {
		out = append(out, raw[cursor:]...)
	}
	return out, publicModel, nil
}

func (c *Client) processJSONBodyRawMap(raw []byte, route string) (outBody []byte, publicModel string, err *RefusalError) {
	var obj map[string]json.RawMessage
	if jErr := json.Unmarshal(raw, &obj); jErr != nil || obj == nil {
		return nil, "", &RefusalError{
			HTTPStatus: http.StatusBadRequest,
			Reason:     "policy",
			Type:       "invalid_request_error",
			Message:    "A valid JSON object request body is required.",
		}
	}

	publicModel = strings.TrimSpace(decodeRawJSONString(obj["model"]))

	if c.StrictRoutingFields || c.AllowedModels != nil {
		for _, field := range routingOverrides {
			if _, exists := obj[field]; exists {
				return nil, publicModel, &RefusalError{
					HTTPStatus: http.StatusForbidden,
					Reason:     "policy",
					Type:       "routing_override_forbidden",
					Message:    "Caller-supplied routing override fields are not permitted for this client.",
				}
			}
		}
	}

	if publicModel == "" && c.AllowedModels != nil {
		return nil, "", &RefusalError{
			HTTPStatus: http.StatusForbidden,
			Reason:     "policy",
			Type:       "model_not_allowed",
			Message:    "An explicit allowlisted model ID is required.",
		}
	}

	forwardedModel, rErr := c.ValidateModel(publicModel)
	if rErr != nil {
		return nil, publicModel, rErr
	}

	mutated := false
	if forwardedModel != publicModel && publicModel != "" {
		b, mErr := json.Marshal(forwardedModel)
		if mErr != nil {
			return nil, publicModel, &RefusalError{
				HTTPStatus: http.StatusBadRequest,
				Reason:     "policy",
				Type:       "invalid_request_error",
				Message:    "Could not serialize canonical request body.",
			}
		}
		obj["model"] = json.RawMessage(b)
		mutated = true
	}

	if c.MaxOutputTokens > 0 {
		capRaw := json.RawMessage(strconv.AppendInt(nil, int64(c.MaxOutputTokens), 10))
		if route == "messages" {
			if cur, ok := asRawJSONInt(obj["max_tokens"]); !ok || cur <= 0 || cur > c.MaxOutputTokens {
				obj["max_tokens"] = capRaw
				mutated = true
			}
		} else if route == "responses" || route == "chat" {
			key := "max_output_tokens"
			if route == "chat" {
				key = "max_completion_tokens"
				if cur, ok := asRawJSONInt(obj["max_tokens"]); ok && cur > c.MaxOutputTokens {
					obj["max_tokens"] = capRaw
					mutated = true
				}
			}
			if cur, ok := asRawJSONInt(obj[key]); !ok || cur <= 0 || cur > c.MaxOutputTokens {
				obj[key] = capRaw
				mutated = true
			}
		}
	}

	if mutated {
		canon, mErr := json.Marshal(obj)
		if mErr != nil {
			return nil, publicModel, &RefusalError{
				HTTPStatus: http.StatusBadRequest,
				Reason:     "policy",
				Type:       "invalid_request_error",
				Message:    "Could not serialize canonical request body.",
			}
		}
		return canon, publicModel, nil
	}
	return raw, publicModel, nil
}

func asInt(v any) (int, bool) {
	switch n := v.(type) {
	case json.Number:
		if i, err := n.Int64(); err == nil {
			return int(i), true
		}
		if f, err := strconv.ParseFloat(n.String(), 64); err == nil {
			return int(f), true
		}
		return 0, false
	case float64:
		return int(n), true
	case int:
		return n, true
	default:
		return 0, false
	}
}

// SanitizeDevice validates an attribution device slug; invalid values return "".
func SanitizeDevice(raw string) string {
	trimmed := strings.TrimSpace(raw)
	n := len(trimmed)
	if n == 0 || n > 63 {
		return ""
	}
	// Fast check: must match ^[a-z0-9][a-z0-9-]{0,62}$ after lowercasing.
	hasUpper := false
	for i := 0; i < n; i++ {
		c := trimmed[i]
		if c >= 'A' && c <= 'Z' {
			hasUpper = true
			continue
		}
		if (c >= 'a' && c <= 'z') || (c >= '0' && c <= '9') {
			continue
		}
		if i > 0 && c == '-' {
			continue
		}
		return ""
	}
	if !hasUpper {
		return trimmed
	}
	return strings.ToLower(trimmed)
}

// ClientCounter holds durable UTC daily accounting for one client.
type ClientCounter struct {
	Requests       int   `json:"requests"`
	Tokens         int64 `json:"tokens"`
	Active         int   `json:"active"`
	ReservedTokens int64 `json:"reservedTokens"`
}

// LedgerSnapshot is the persisted UTC resource accounting state.
type LedgerSnapshot struct {
	Version               int                      `json:"version"`
	Day                   string                   `json:"day"`
	UpdatedAt             string                   `json:"updatedAt"`
	RecoveredReservations int                      `json:"recoveredReservations"`
	Clients               map[string]ClientCounter `json:"clients"`
}

// MutableClientPolicy is the runtime-editable policy subset exposed via CLI/UI.
type MutableClientPolicy struct {
	AllowedModels   *[]string `json:"allowedModels"`
	Credits         string    `json:"credits"`
	MaxConcurrent   int       `json:"maxConcurrent"`
	RequestsPerDay  int       `json:"requestsPerDay"`
	TokensPerDay    int64     `json:"tokensPerDay"`
	MaxOutputTokens int       `json:"maxOutputTokens"`
}

// MutablePoliciesFile is persisted to <stateDir>/clients.json with revision checking.
type MutablePoliciesFile struct {
	Version             int                            `json:"version"`
	MaxConcurrent       int                            `json:"maxConcurrent"`
	InteractiveReserved int                            `json:"interactiveReserved"`
	Clients             map[string]MutableClientPolicy `json:"clients"`
}

type clientSnapshot struct {
	authClients   []*Client
	defaultClient *Client
	hasAuth       bool
}

// Manager owns client authentication, policy enforcement, concurrency/budget
// accounting, and maintenance draining.
type Manager struct {
	mu                  sync.Mutex
	clients             map[string]*Client
	clientSnap          atomic.Pointer[clientSnapshot]
	defaultClient       string
	maxConcurrent       int
	interactiveReserved int
	activeTotal         int
	activeTotalAtomic   atomic.Int64
	activeInteractive   int
	ledger              LedgerSnapshot
	ledgerDayNum        int64
	lastUpdatedSec      int64
	lastUpdatedISO      string
	ledgerPath          string
	ledgerTmpPath       string
	ledgerJournalPath   string
	ledgerGen           uint64
	ledgerPersisted     uint64
	ledgerJCount        int
	ledgerFlushing      bool
	ledgerFlushCond     *sync.Cond
	policiesPath        string
	revision            string
	nowFn               func() time.Time
	draining            atomic.Bool
}

// NewManager initializes the client policy manager from FileConfig, loading any
// persisted UTC ledger and client policy overrides.
func NewManager(ctx context.Context, fc *config.FileConfig, nowFn func() time.Time) (*Manager, error) {
	if nowFn == nil {
		nowFn = time.Now
	}
	initNow := nowFn().UTC()
	m := &Manager{
		clients:             make(map[string]*Client, len(fc.Clients)),
		defaultClient:       fc.Listeners.Local.DefaultClient,
		maxConcurrent:       fc.Resources.MaxConcurrent,
		interactiveReserved: fc.Resources.InteractiveReserved,
		nowFn:               nowFn,
		ledgerDayNum:        utcDayNumber(initNow),
		ledger: LedgerSnapshot{
			Version: 1,
			Day:     initNow.Format("2006-01-02"),
			Clients: make(map[string]ClientCounter),
		},
	}
	m.ledgerFlushCond = sync.NewCond(&m.mu)

	seenDigests := make(map[[32]byte]string)
	names := make([]string, 0, len(fc.Clients))
	for name := range fc.Clients {
		names = append(names, name)
	}
	sort.Strings(names)

	for _, name := range names {
		cc := fc.Clients[name]
		rawKey, err := secrets.Resolve(ctx, cc.Key)
		if err != nil {
			return nil, fmt.Errorf("resolve key for client %q: %w", name, err)
		}
		upKey, err := secrets.Resolve(ctx, cc.UpstreamKey)
		if err != nil {
			return nil, fmt.Errorf("resolve upstream_key for client %q: %w", name, err)
		}
		routeSet := make(map[string]struct{}, len(cc.Routes))
		for _, r := range cc.Routes {
			routeSet[r] = struct{}{}
		}
		var allowedCopy *[]string
		if cc.AllowedModels != nil {
			cp := append([]string(nil), (*cc.AllowedModels)...)
			allowedCopy = &cp
		}
		cl := &Client{
			Name:                 name,
			UpstreamKey:          upKey,
			Interactive:          cc.Interactive,
			AllowWebSockets:      cc.AllowWebSockets,
			AllowDeviceHeader:    cc.AllowDeviceHeader,
			AllowThreadHeader:    cc.AllowThreadHeader,
			Routes:               routeSet,
			AllowedModels:        allowedCopy,
			ForbidModelSubstring: append([]string(nil), cc.ForbidModelSubstring...),
			ProviderPins:         copyStringMap(cc.ProviderPins),
			Credits:              cc.Credits,
			MaxConcurrent:        cc.MaxConcurrent,
			RequestsPerDay:       cc.RequestsPerDay,
			TokensPerDay:         cc.TokensPerDay,
			MaxOutputTokens:      cc.MaxOutputTokens,
			MaxBodyBytes:         cc.MaxBodyBytes,
			CanonicalizeJSON:     cc.CanonicalizeJSON,
			StrictRoutingFields:  cc.StrictRoutingFields,
			NativeIdentity:       cc.NativeIdentity,
		}
		if rawKey != "" {
			digest := secrets.HashKey(rawKey)
			if prev, dup := seenDigests[digest]; dup {
				return nil, fmt.Errorf("client %q shares an identical API key with client %q", name, prev)
			}
			seenDigests[digest] = name
			cl.KeyDigest = digest
			cl.HasKey = true
		}
		cl.compile()
		m.clients[name] = cl
		m.ledger.Clients[name] = ClientCounter{}
	}

	if fc.StateDir != "" {
		stateSubdir := filepath.Join(fc.StateDir, "state")
		if err := os.MkdirAll(stateSubdir, 0o700); err == nil {
			m.ledgerPath = filepath.Join(stateSubdir, "ledger.json")
			m.ledgerTmpPath = m.ledgerPath + ".tmp"
			m.ledgerJournalPath = filepath.Join(stateSubdir, "ledger.journal")
			m.loadLedgerLocked()
		}
		m.policiesPath = filepath.Join(fc.StateDir, "clients.json")
		m.loadMutablePoliciesLocked()
	}
	m.publishClientSnapshotLocked()
	m.revision = m.computeRevisionLocked()
	return m, nil
}

func (m *Manager) publishClientSnapshotLocked() {
	names := make([]string, 0, len(m.clients))
	for name := range m.clients {
		names = append(names, name)
	}
	sort.Strings(names)
	auth := make([]*Client, 0, len(names))
	for _, name := range names {
		if c := m.clients[name]; c != nil && c.HasKey {
			auth = append(auth, c)
		}
	}
	var def *Client
	if m.defaultClient != "" {
		def = m.clients[m.defaultClient]
	}
	m.clientSnap.Store(&clientSnapshot{
		authClients:   auth,
		defaultClient: def,
		hasAuth:       len(auth) > 0,
	})
}

// HasAuthClients reports whether at least one client has a configured key.
func (m *Manager) HasAuthClients() bool {
	if snap := m.clientSnap.Load(); snap != nil {
		return snap.hasAuth
	}
	return false
}

// DefaultClient returns a race-safe immutable snapshot of the configured default client
// (if any) for unauthenticated loopback mode.
func (m *Manager) DefaultClient() *Client {
	if snap := m.clientSnap.Load(); snap != nil {
		return snap.defaultClient
	}
	return nil
}

// Authenticate finds the client matching rawToken using constant-time SHA-256 comparison.
func (m *Manager) Authenticate(rawToken string) (*Client, bool) {
	if rawToken == "" {
		return nil, false
	}
	snap := m.clientSnap.Load()
	if snap == nil || len(snap.authClients) == 0 {
		return nil, false
	}
	digest := secrets.HashKey(rawToken)
	var matched *Client
	for _, c := range snap.authClients {
		if secrets.EqualDigest(c.KeyDigest, digest) {
			matched = c
		}
	}
	if matched == nil {
		return nil, false
	}
	return matched, true
}

func cloneClient(cl *Client) *Client {
	if cl == nil {
		return nil
	}
	cp := *cl
	if cl.AllowedModels != nil {
		s := append([]string(nil), (*cl.AllowedModels)...)
		cp.AllowedModels = &s
	}
	if len(cl.Routes) > 0 {
		cp.Routes = make(map[string]struct{}, len(cl.Routes))
		for k := range cl.Routes {
			cp.Routes[k] = struct{}{}
		}
	}
	cp.ForbidModelSubstring = append([]string(nil), cl.ForbidModelSubstring...)
	cp.ProviderPins = copyStringMap(cl.ProviderPins)
	return &cp
}

// SetDraining toggles maintenance admission refusal for graceful draining.
func (m *Manager) SetDraining(v bool) {
	m.draining.Store(v)
}

// IsDraining reports whether the gateway is draining active requests.
func (m *Manager) IsDraining() bool {
	return m.draining.Load()
}

// ActiveRequests returns the current number of active in-flight admitted requests.
func (m *Manager) ActiveRequests() int {
	return int(m.activeTotalAtomic.Load())
}

// Lease represents an admitted in-flight request slot & conservative token hold.
type Lease struct {
	mgr            *Manager
	clientName     string
	interactive    bool
	day            string
	reservedTokens int64
	settled        bool
}

// Admit checks maintenance mode, concurrency ceilings, interactive slot
// reservation, and UTC daily request/token budgets.
func (m *Manager) Admit(client *Client, reserveTokens int64) (*Lease, *RefusalError) {
	if m.draining.Load() {
		return nil, &RefusalError{
			HTTPStatus: http.StatusServiceUnavailable,
			Reason:     "maintenance",
			Type:       "maintenance_drain",
			Message:    "Conduit is draining active requests for maintenance. Retry shortly.",
		}
	}

	now := m.nowFn()
	m.mu.Lock()

	m.rolloverDayLocked(now)

	clientName := "anonymous"
	interactive := true
	var maxClientConc, reqPerDay int
	var tokPerDay int64
	if client != nil {
		clientName = client.Name
		interactive = client.Interactive
		if live, ok := m.clients[client.Name]; ok {
			maxClientConc = live.MaxConcurrent
			reqPerDay = live.RequestsPerDay
			tokPerDay = live.TokensPerDay
		} else {
			maxClientConc = client.MaxConcurrent
			reqPerDay = client.RequestsPerDay
			tokPerDay = client.TokensPerDay
		}
	}

	if m.maxConcurrent > 0 {
		if m.activeTotal >= m.maxConcurrent {
			m.mu.Unlock()
			return nil, &RefusalError{
				HTTPStatus: http.StatusTooManyRequests,
				Reason:     "concurrency",
				Type:       "concurrency_limit",
				Message:    "Gateway concurrency ceiling reached.",
			}
		}
		if !interactive && m.interactiveReserved > 0 {
			nonInteractiveSlots := m.maxConcurrent - m.interactiveReserved
			activeNonInteractive := m.activeTotal - m.activeInteractive
			if activeNonInteractive >= nonInteractiveSlots {
				m.mu.Unlock()
				return nil, &RefusalError{
					HTTPStatus: http.StatusTooManyRequests,
					Reason:     "concurrency",
					Type:       "interactive_slots_reserved",
					Message:    "Remaining concurrency slots are reserved for interactive clients.",
				}
			}
		}
	}

	counter := m.ledger.Clients[clientName]
	if maxClientConc > 0 && counter.Active >= maxClientConc {
		m.mu.Unlock()
		return nil, &RefusalError{
			HTTPStatus: http.StatusTooManyRequests,
			Reason:     "concurrency",
			Type:       "client_concurrency_limit",
			Message:    fmt.Sprintf("Concurrency limit reached for client %q.", clientName),
		}
	}
	if reqPerDay > 0 && counter.Requests >= reqPerDay {
		m.mu.Unlock()
		return nil, &RefusalError{
			HTTPStatus: http.StatusTooManyRequests,
			Reason:     "requests",
			Type:       "daily_request_budget",
			Message:    fmt.Sprintf("Daily UTC request budget exhausted for client %q.", clientName),
		}
	}
	effectiveReserve := int64(0)
	if tokPerDay > 0 {
		effectiveReserve = reserveTokens
		if effectiveReserve < 0 {
			effectiveReserve = 0
		}
		spent := counter.Tokens + counter.ReservedTokens
		if spent >= tokPerDay || spent+effectiveReserve > tokPerDay {
			m.mu.Unlock()
			return nil, &RefusalError{
				HTTPStatus: http.StatusTooManyRequests,
				Reason:     "tokens",
				Type:       "daily_token_budget",
				Message:    fmt.Sprintf("Daily UTC token budget exhausted for client %q.", clientName),
			}
		}
	}

	m.activeTotal++
	m.activeTotalAtomic.Store(int64(m.activeTotal))
	if interactive {
		m.activeInteractive++
	}
	counter.Active++
	counter.Requests++
	counter.ReservedTokens += effectiveReserve
	m.ledger.Clients[clientName] = counter
	m.ledger.UpdatedAt = m.formatUpdatedAtLocked(now)
	m.ledgerGen++
	targetGen := m.ledgerGen
	leaseDay := m.ledger.Day
	m.mu.Unlock()

	m.flushLedger(targetGen)

	return &Lease{
		mgr:            m,
		clientName:     clientName,
		interactive:    interactive,
		day:            leaseDay,
		reservedTokens: effectiveReserve,
	}, nil
}

// Settle releases the concurrency slot and reconciles conservative token holds
// against actual reported usage (or keeps the conservative hold if unknown/failed).
func (l *Lease) Settle(actualTokens *int64, succeeded bool) {
	if l == nil || l.mgr == nil {
		return
	}
	m := l.mgr
	now := m.nowFn()
	m.mu.Lock()
	if l.settled {
		m.mu.Unlock()
		return
	}
	l.settled = true

	if m.activeTotal > 0 {
		m.activeTotal--
		m.activeTotalAtomic.Store(int64(m.activeTotal))
	}
	if l.interactive && m.activeInteractive > 0 {
		m.activeInteractive--
	}

	m.rolloverDayLocked(now)
	counter := m.ledger.Clients[l.clientName]
	if counter.Active > 0 {
		counter.Active--
	}
	if l.day == m.ledger.Day {
		if counter.ReservedTokens >= l.reservedTokens {
			counter.ReservedTokens -= l.reservedTokens
		} else {
			counter.ReservedTokens = 0
		}
		if succeeded && actualTokens != nil && *actualTokens >= 0 {
			counter.Tokens += *actualTokens
		} else if l.reservedTokens > 0 {
			// Failed/interrupted/unknown usage retains the conservative reservation.
			counter.Tokens += l.reservedTokens
		} else if actualTokens != nil && *actualTokens > 0 {
			counter.Tokens += *actualTokens
		}
	}
	m.ledger.Clients[l.clientName] = counter
	m.ledger.UpdatedAt = m.formatUpdatedAtLocked(now)
	m.ledgerGen++
	targetGen := m.ledgerGen
	m.mu.Unlock()

	m.flushLedger(targetGen)
}

// ClientReadinessInfo holds a race-safe snapshot of one client's policy,
// daily ledger counter, and gateway concurrency ceilings for readiness checks.
type ClientReadinessInfo struct {
	Client              Client
	Counter             ClientCounter
	GatewayMaxConc      int
	InteractiveReserved int
	ActiveTotal         int
	ActiveInteractive   int
	Draining            bool
}

// ClientReadiness returns a snapshot of a named client's policy and counters,
// or (zero, false) if no client with that name exists.
func (m *Manager) ClientReadiness(name string) (ClientReadinessInfo, bool) {
	now := m.nowFn()
	m.mu.Lock()
	defer m.mu.Unlock()
	m.rolloverDayLocked(now)
	cl, ok := m.clients[name]
	if !ok {
		return ClientReadinessInfo{}, false
	}
	cp := *cl
	if cl.AllowedModels != nil {
		s := append([]string(nil), (*cl.AllowedModels)...)
		cp.AllowedModels = &s
	}
	cp.ForbidModelSubstring = append([]string(nil), cl.ForbidModelSubstring...)
	cp.ProviderPins = copyStringMap(cl.ProviderPins)
	return ClientReadinessInfo{
		Client:              cp,
		Counter:             m.ledger.Clients[name],
		GatewayMaxConc:      m.maxConcurrent,
		InteractiveReserved: m.interactiveReserved,
		ActiveTotal:         m.activeTotal,
		ActiveInteractive:   m.activeInteractive,
		Draining:            m.draining.Load(),
	}, true
}

// Snapshot returns current policies, revision hash, and durable UTC ledger.
func (m *Manager) Snapshot() (MutablePoliciesFile, string, LedgerSnapshot) {
	now := m.nowFn()
	m.mu.Lock()
	defer m.mu.Unlock()
	m.rolloverDayLocked(now)
	return m.currentMutableLocked(), m.revision, m.copyLedgerLocked()
}

// ApplyMutablePolicies validates and atomically saves updated client policies
// with optimistic revision checking.
func (m *Manager) ApplyMutablePolicies(candidate MutablePoliciesFile, expectedRevision string) (string, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if expectedRevision != "" && expectedRevision != m.revision {
		return "", fmt.Errorf("policy revision conflict: expected %s, current %s", expectedRevision, m.revision)
	}
	if err := m.validateMutableLocked(candidate, false); err != nil {
		return "", err
	}

	// Build the resulting full snapshot and persist atomically before committing
	// in-memory changes so a failed disk write never leaves memory diverged.
	nextFile := m.mergeMutableLocked(candidate)
	if m.policiesPath != "" {
		data, err := json.MarshalIndent(nextFile, "", "  ")
		if err != nil {
			return "", err
		}
		if err := atomicWriteFile(m.policiesPath, data, 0o600); err != nil {
			return "", err
		}
	}

	m.commitMutableLocked(nextFile)
	m.revision = m.computeRevisionLocked()
	return m.revision, nil
}

func (m *Manager) validateMutableLocked(candidate MutablePoliciesFile, ignoreUnknown bool) error {
	if candidate.MaxConcurrent < 0 || candidate.InteractiveReserved < 0 {
		return errors.New("concurrency limits cannot be negative")
	}
	if candidate.InteractiveReserved > 0 && (candidate.MaxConcurrent == 0 || candidate.InteractiveReserved > candidate.MaxConcurrent) {
		return errors.New("interactiveReserved requires maxConcurrent >= interactiveReserved")
	}
	for name, pol := range candidate.Clients {
		existing, ok := m.clients[name]
		if !ok {
			if ignoreUnknown {
				continue
			}
			return fmt.Errorf("unknown client %q", name)
		}
		if pol.Credits != "" && pol.Credits != "inherit" && pol.Credits != "preserve" {
			return fmt.Errorf("client %q credits must be inherit or preserve", name)
		}
		if pol.MaxConcurrent < 0 || pol.RequestsPerDay < 0 || pol.TokensPerDay < 0 || pol.MaxOutputTokens < 0 {
			return fmt.Errorf("client %q numeric limits cannot be negative", name)
		}
		// Never allow saving forbidden substrings into allowedModels.
		if pol.AllowedModels != nil {
			for _, model := range *pol.AllowedModels {
				lower := strings.ToLower(model)
				for _, forbid := range existing.ForbidModelSubstring {
					if f := strings.ToLower(strings.TrimSpace(forbid)); f != "" && strings.Contains(lower, f) {
						return fmt.Errorf("client %q forbids model %q", name, model)
					}
				}
			}
		}
	}
	return nil
}

func (m *Manager) mergeMutableLocked(candidate MutablePoliciesFile) MutablePoliciesFile {
	next := m.currentMutableLocked()
	next.MaxConcurrent = candidate.MaxConcurrent
	next.InteractiveReserved = candidate.InteractiveReserved
	for name, pol := range candidate.Clients {
		cur, ok := next.Clients[name]
		if !ok {
			continue
		}
		if pol.AllowedModels != nil {
			cp := append([]string(nil), (*pol.AllowedModels)...)
			cur.AllowedModels = &cp
		} else {
			cur.AllowedModels = nil
		}
		if pol.Credits != "" {
			cur.Credits = pol.Credits
		}
		cur.MaxConcurrent = pol.MaxConcurrent
		cur.RequestsPerDay = pol.RequestsPerDay
		cur.TokensPerDay = pol.TokensPerDay
		cur.MaxOutputTokens = pol.MaxOutputTokens
		next.Clients[name] = cur
	}
	return next
}

func (m *Manager) commitMutableLocked(next MutablePoliciesFile) {
	m.maxConcurrent = next.MaxConcurrent
	m.interactiveReserved = next.InteractiveReserved
	for name, pol := range next.Clients {
		existing, ok := m.clients[name]
		if !ok {
			continue
		}
		cl := cloneClient(existing)
		if pol.AllowedModels != nil {
			cp := append([]string(nil), (*pol.AllowedModels)...)
			cl.AllowedModels = &cp
		} else {
			cl.AllowedModels = nil
		}
		if pol.Credits == "inherit" || pol.Credits == "preserve" {
			cl.Credits = pol.Credits
		}
		cl.MaxConcurrent = pol.MaxConcurrent
		cl.RequestsPerDay = pol.RequestsPerDay
		cl.TokensPerDay = pol.TokensPerDay
		cl.MaxOutputTokens = pol.MaxOutputTokens
		cl.compile()
		m.clients[name] = cl
	}
	m.publishClientSnapshotLocked()
}

// ClientSummaries returns non-secret metadata for every configured client.
type ClientSummary struct {
	Name            string    `json:"name"`
	Interactive     bool      `json:"interactive"`
	AllowWebSockets bool      `json:"allowWebSockets"`
	Routes          []string  `json:"routes"`
	AllowedModels   *[]string `json:"allowedModels"`
	Credits         string    `json:"credits"`
	MaxConcurrent   int       `json:"maxConcurrent"`
	RequestsPerDay  int       `json:"requestsPerDay"`
	TokensPerDay    int64     `json:"tokensPerDay"`
	MaxOutputTokens int       `json:"maxOutputTokens"`
	HasKey          bool      `json:"hasKey"`
}

func (m *Manager) ClientSummaries() []ClientSummary {
	m.mu.Lock()
	defer m.mu.Unlock()
	names := make([]string, 0, len(m.clients))
	for name := range m.clients {
		names = append(names, name)
	}
	sort.Strings(names)
	out := make([]ClientSummary, 0, len(names))
	for _, name := range names {
		c := m.clients[name]
		routes := make([]string, 0, len(c.Routes))
		for r := range c.Routes {
			routes = append(routes, r)
		}
		sort.Strings(routes)
		var models *[]string
		if c.AllowedModels != nil {
			cp := append([]string(nil), (*c.AllowedModels)...)
			models = &cp
		}
		out = append(out, ClientSummary{
			Name:            c.Name,
			Interactive:     c.Interactive,
			AllowWebSockets: c.AllowWebSockets,
			Routes:          routes,
			AllowedModels:   models,
			Credits:         c.Credits,
			MaxConcurrent:   c.MaxConcurrent,
			RequestsPerDay:  c.RequestsPerDay,
			TokensPerDay:    c.TokensPerDay,
			MaxOutputTokens: c.MaxOutputTokens,
			HasKey:          c.HasKey,
		})
	}
	return out
}

func utcDayNumber(t time.Time) int64 {
	sec := t.Unix()
	if sec >= 0 {
		return sec / 86400
	}
	return (sec - 86399) / 86400
}

func (m *Manager) formatUpdatedAtLocked(now time.Time) string {
	sec := now.Unix()
	if m.lastUpdatedISO != "" && sec == m.lastUpdatedSec {
		return m.lastUpdatedISO
	}
	m.lastUpdatedSec = sec
	m.lastUpdatedISO = now.UTC().Format(time.RFC3339)
	return m.lastUpdatedISO
}

func (m *Manager) rolloverDayLocked(now time.Time) {
	dayNum := utcDayNumber(now)
	if dayNum == m.ledgerDayNum && m.ledger.Day != "" {
		return
	}
	today := now.UTC().Format("2006-01-02")
	m.ledgerDayNum = dayNum
	if m.ledger.Day == today {
		return
	}
	m.ledger.Day = today
	for name, c := range m.ledger.Clients {
		// Preserve active concurrency across UTC midnight rollover while resetting daily spend.
		m.ledger.Clients[name] = ClientCounter{Active: c.Active}
	}
}

type persistedLedger struct {
	LedgerSnapshot
	Seq uint64 `json:"seq,omitempty"`
}

func (m *Manager) loadLedgerLocked() {
	if m.ledgerPath == "" {
		return
	}
	var base persistedLedger
	hasBase := false
	if raw, err := os.ReadFile(m.ledgerPath); err == nil {
		if err := json.Unmarshal(raw, &base); err == nil && base.Clients != nil {
			hasBase = true
		}
	}
	var jBest persistedLedger
	hasJournal := false
	if m.ledgerJournalPath != "" {
		if raw, err := os.ReadFile(m.ledgerJournalPath); err == nil {
			for _, line := range bytes.Split(raw, []byte{'\n'}) {
				trimmed := bytes.TrimSpace(line)
				if len(trimmed) == 0 {
					continue
				}
				var cand persistedLedger
				if err := json.Unmarshal(trimmed, &cand); err == nil && cand.Clients != nil {
					if !hasJournal || cand.Seq >= jBest.Seq {
						jBest = cand
						hasJournal = true
					}
					m.ledgerJCount++
				}
			}
		}
	}
	if !hasBase && !hasJournal {
		return
	}
	winner := base
	if hasJournal && (!hasBase || jBest.Seq > base.Seq || (jBest.Seq == 0 && base.Seq == 0)) {
		winner = jBest
	}
	if winner.Seq > m.ledgerGen {
		m.ledgerGen = winner.Seq
		m.ledgerPersisted = winner.Seq
	}

	now := m.nowFn()
	today := now.UTC().Format("2006-01-02")
	if winner.Day != today {
		return
	}
	// Recover abandoned active reservations from prior crashes while retaining conservative charges.
	recovered := false
	for name, c := range winner.Clients {
		if c.Active > 0 || c.ReservedTokens > 0 {
			winner.RecoveredReservations += c.Active
			c.Tokens += c.ReservedTokens
			c.Active = 0
			c.ReservedTokens = 0
			winner.Clients[name] = c
			recovered = true
		}
	}
	m.ledger = winner.LedgerSnapshot
	m.ledgerDayNum = utcDayNumber(now)
	for name := range m.clients {
		if _, ok := m.ledger.Clients[name]; !ok {
			m.ledger.Clients[name] = ClientCounter{}
		}
	}
	if recovered {
		m.ledger.UpdatedAt = m.formatUpdatedAtLocked(now)
		m.ledgerGen++
		m.saveLedgerLocked()
		m.ledgerPersisted = m.ledgerGen
		m.ledgerJCount = 0
		if m.ledgerJournalPath != "" {
			_ = os.Remove(m.ledgerJournalPath)
		}
	}
}

func (m *Manager) saveLedgerLocked() {
	if m.ledgerPath == "" {
		return
	}
	data, err := json.Marshal(persistedLedger{LedgerSnapshot: m.ledger, Seq: m.ledgerGen})
	if err != nil {
		return
	}
	_ = writeLedgerAtomic(m.ledgerPath, m.ledgerTmpPath, data)
}

// Flush checkpoints any pending ledger journal entries cleanly into state/ledger.json.
func (m *Manager) Flush() {
	if m.ledgerPath == "" {
		return
	}
	m.mu.Lock()
	for m.ledgerFlushing {
		m.ledgerFlushCond.Wait()
	}
	if m.ledgerJCount == 0 && m.ledgerPersisted >= m.ledgerGen {
		m.mu.Unlock()
		return
	}
	m.ledgerFlushing = true
	writeGen := m.ledgerGen
	data, err := json.Marshal(persistedLedger{LedgerSnapshot: m.ledger, Seq: writeGen})
	path := m.ledgerPath
	tmpPath := m.ledgerTmpPath
	journalPath := m.ledgerJournalPath
	m.mu.Unlock()

	if err == nil {
		if writeErr := writeLedgerAtomic(path, tmpPath, data); writeErr == nil && journalPath != "" {
			_ = os.Remove(journalPath)
		}
	}

	m.mu.Lock()
	m.ledgerJCount = 0
	if writeGen > m.ledgerPersisted {
		m.ledgerPersisted = writeGen
	}
	m.ledgerFlushing = false
	m.ledgerFlushCond.Broadcast()
	m.mu.Unlock()
}

// flushLedger performs synchronous group-commit persistence of ledger state outside
// m.mu using an append-only snapshot journal with periodic atomic checkpointing to
// ledger.json, preserving strict fail-closed crash recovery before Admit/Settle returns.
func (m *Manager) flushLedger(targetGen uint64) {
	if m.ledgerPath == "" {
		return
	}
	const compactEvery = 128

	m.mu.Lock()
	for {
		if m.ledgerPersisted >= targetGen {
			m.mu.Unlock()
			return
		}
		if m.ledgerFlushing {
			m.ledgerFlushCond.Wait()
			continue
		}
		m.ledgerFlushing = true
		writeGen := m.ledgerGen
		compact := m.ledgerJournalPath == "" || m.ledgerJCount >= compactEvery-1
		data, err := json.Marshal(persistedLedger{LedgerSnapshot: m.ledger, Seq: writeGen})
		path := m.ledgerPath
		tmpPath := m.ledgerTmpPath
		journalPath := m.ledgerJournalPath
		m.mu.Unlock()

		if err == nil {
			if compact {
				if writeErr := writeLedgerAtomic(path, tmpPath, data); writeErr == nil && journalPath != "" {
					_ = os.Remove(journalPath)
				}
			} else {
				data = append(data, '\n')
				_ = appendLedgerFast(journalPath, data)
			}
		}

		m.mu.Lock()
		if compact {
			m.ledgerJCount = 0
		} else {
			m.ledgerJCount++
		}
		if writeGen > m.ledgerPersisted {
			m.ledgerPersisted = writeGen
		}
		m.ledgerFlushing = false
		m.ledgerFlushCond.Broadcast()
	}
}

func appendLedgerFast(path string, data []byte) error {
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_APPEND, 0o600)
	if err != nil {
		if os.IsNotExist(err) {
			if mkErr := os.MkdirAll(filepath.Dir(path), 0o700); mkErr != nil {
				return mkErr
			}
			f, err = os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_APPEND, 0o600)
		}
		if err != nil {
			return err
		}
	}
	_, wErr := f.Write(data)
	cErr := f.Close()
	if wErr != nil {
		return wErr
	}
	return cErr
}

func writeLedgerAtomic(target, tmpPath string, data []byte) error {
	f, err := os.OpenFile(tmpPath, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o600)
	if err != nil {
		if os.IsNotExist(err) {
			if mkErr := os.MkdirAll(filepath.Dir(target), 0o700); mkErr != nil {
				return mkErr
			}
			f, err = os.OpenFile(tmpPath, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o600)
		}
		if err != nil {
			return err
		}
	}
	if _, err := f.Write(data); err != nil {
		_ = f.Close()
		_ = os.Remove(tmpPath)
		return err
	}
	if err := f.Close(); err != nil {
		_ = os.Remove(tmpPath)
		return err
	}
	if err := os.Rename(tmpPath, target); err != nil {
		_ = os.Remove(tmpPath)
		return err
	}
	return nil
}

func (m *Manager) currentMutableLocked() MutablePoliciesFile {
	out := MutablePoliciesFile{
		Version:             1,
		MaxConcurrent:       m.maxConcurrent,
		InteractiveReserved: m.interactiveReserved,
		Clients:             make(map[string]MutableClientPolicy, len(m.clients)),
	}
	for name, cl := range m.clients {
		var models *[]string
		if cl.AllowedModels != nil {
			cp := append([]string(nil), (*cl.AllowedModels)...)
			models = &cp
		}
		out.Clients[name] = MutableClientPolicy{
			AllowedModels:   models,
			Credits:         cl.Credits,
			MaxConcurrent:   cl.MaxConcurrent,
			RequestsPerDay:  cl.RequestsPerDay,
			TokensPerDay:    cl.TokensPerDay,
			MaxOutputTokens: cl.MaxOutputTokens,
		}
	}
	return out
}

func (m *Manager) loadMutablePoliciesLocked() {
	if m.policiesPath == "" {
		return
	}
	raw, err := os.ReadFile(m.policiesPath)
	if err != nil {
		return
	}
	var saved MutablePoliciesFile
	if err := json.Unmarshal(raw, &saved); err != nil {
		return
	}
	if err := m.validateMutableLocked(saved, true); err != nil {
		return
	}
	m.commitMutableLocked(m.mergeMutableLocked(saved))
}

func (m *Manager) computeRevisionLocked() string {
	b, _ := json.Marshal(m.currentMutableLocked())
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:8])
}

func (m *Manager) copyLedgerLocked() LedgerSnapshot {
	cp := m.ledger
	cp.Clients = make(map[string]ClientCounter, len(m.ledger.Clients))
	for k, v := range m.ledger.Clients {
		cp.Clients[k] = v
	}
	return cp
}

func copyStringMap(in map[string]string) map[string]string {
	if len(in) == 0 {
		return nil
	}
	out := make(map[string]string, len(in))
	for k, v := range in {
		out[k] = v
	}
	return out
}

func atomicWriteFile(target string, data []byte, perm os.FileMode) error {
	dir := filepath.Dir(target)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, ".conduit-tmp-*")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	defer func() { _ = os.Remove(tmpName) }()
	if err := tmp.Chmod(perm); err != nil {
		_ = tmp.Close()
		return err
	}
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmpName, target)
}
