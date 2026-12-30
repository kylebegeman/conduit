package policy

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/kylebegeman/conduit/internal/config"
	"github.com/kylebegeman/conduit/internal/jsonscan"
	"github.com/kylebegeman/conduit/internal/router"
	"github.com/kylebegeman/conduit/internal/secrets"
	"github.com/kylebegeman/conduit/internal/statefile"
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
	Device               string
	deviceKeys           map[string][32]byte
	generation           *profileVersion
	implicit             bool // resolved through loopback default without a matching key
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
	CompressToolImages   bool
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
						Message:    fmt.Sprintf("The client %q may not use this model.", c.Name),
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
					Message:    fmt.Sprintf("The client %q may not use this model.", c.Name),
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
					Message:    fmt.Sprintf("The client %q may not use this model.", c.Name),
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
				Message:    fmt.Sprintf("The client %q may not use this model.", c.Name),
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

	// Shallow validation locates the top-level fields without decoding
	// large prompt arrays into nested maps, slices and strings.
	if !c.CanonicalizeJSON {
		return c.processJSONBodyShallow(raw, route)
	}
	return c.processJSONBodyCanonical(raw, route)
}

func (c *Client) processJSONBodyCanonical(raw []byte, route string) (outBody []byte, publicModel string, err *RefusalError) {
	checkOverrides := c.StrictRoutingFields || c.AllowedModels != nil
	var stackTop [16]jsonMember
	members := stackTop[:0]
	hasOverride := false
	modelIdx := -1
	maxTokIdx := -1
	maxOutIdx := -1
	maxCmpIdx := -1

	i := jsonscan.SkipSpace(raw, 0)
	if i >= len(raw) || raw[i] != '{' {
		return nil, "", &RefusalError{
			HTTPStatus: http.StatusBadRequest,
			Reason:     "policy",
			Type:       "invalid_request_error",
			Message:    "A valid JSON object request body is required.",
		}
	}
	i = jsonscan.SkipSpace(raw, i+1)
	if i >= len(raw) {
		return nil, "", &RefusalError{
			HTTPStatus: http.StatusBadRequest,
			Reason:     "policy",
			Type:       "invalid_request_error",
			Message:    "A valid JSON object request body is required.",
		}
	}
	if raw[i] == '}' {
		if jsonscan.SkipSpace(raw, i+1) != len(raw) {
			return nil, "", &RefusalError{
				HTTPStatus: http.StatusBadRequest,
				Reason:     "policy",
				Type:       "invalid_request_error",
				Message:    "A valid JSON object request body is required.",
			}
		}
	} else {
		order := 0
		for {
			if i >= len(raw) || raw[i] != '"' {
				return c.processJSONBodyCanonicalFallback(raw, route)
			}
			kEnd, kOk := jsonscan.String(raw, i)
			if !kOk {
				return c.processJSONBodyCanonicalFallback(raw, route)
			}
			key := raw[i+1 : kEnd-1]
			if bytes.IndexByte(key, '\\') >= 0 {
				return c.processJSONBodyCanonicalFallback(raw, route)
			}
			j := jsonscan.SkipSpace(raw, kEnd)
			if j >= len(raw) || raw[j] != ':' {
				return c.processJSONBodyCanonicalFallback(raw, route)
			}
			vStart, vEnd, vOk, vDeep := jsonscan.Value(raw, j+1, 1)
			if vDeep {
				return c.processJSONBodyCanonicalFallback(raw, route)
			}
			if !vOk {
				return nil, "", &RefusalError{
					HTTPStatus: http.StatusBadRequest,
					Reason:     "policy",
					Type:       "invalid_request_error",
					Message:    "A valid JSON object request body is required.",
				}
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
			i = jsonscan.SkipSpace(raw, vEnd)
			if i >= len(raw) {
				return nil, "", &RefusalError{
					HTTPStatus: http.StatusBadRequest,
					Reason:     "policy",
					Type:       "invalid_request_error",
					Message:    "A valid JSON object request body is required.",
				}
			}
			if raw[i] == ',' {
				i = jsonscan.SkipSpace(raw, i+1)
				continue
			}
			if raw[i] == '}' {
				if jsonscan.SkipSpace(raw, i+1) != len(raw) {
					return nil, "", &RefusalError{
						HTTPStatus: http.StatusBadRequest,
						Reason:     "policy",
						Type:       "invalid_request_error",
						Message:    "A valid JSON object request body is required.",
					}
				}
				break
			}
			return nil, "", &RefusalError{
				HTTPStatus: http.StatusBadRequest,
				Reason:     "policy",
				Type:       "invalid_request_error",
				Message:    "A valid JSON object request body is required.",
			}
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
	if !json.Valid(raw) {
		return nil, "", &RefusalError{
			HTTPStatus: http.StatusBadRequest,
			Reason:     "policy",
			Type:       "invalid_request_error",
			Message:    "A valid JSON object request body is required.",
		}
	}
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
	checkOverrides := c.StrictRoutingFields || c.AllowedModels != nil
	var (
		hasOverride                        bool
		modelSpan                          [2]int
		modelCount                         int
		maxTokSpan, maxOutSpan, maxCmpSpan [2]int
		maxTokCnt, maxOutCnt, maxCmpCnt    int
		closeBraceIdx                      int
	)
	ok, fb, closing := jsonscan.WalkObject(raw, func(key []byte, valStart, valEnd int) {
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
	}

	if c.MaxOutputTokens > 0 {
		capRaw := json.RawMessage(strconv.AppendInt(nil, int64(c.MaxOutputTokens), 10))
		if route == "messages" {
			if cur, ok := asRawJSONInt(obj["max_tokens"]); !ok || cur <= 0 || cur > c.MaxOutputTokens {
				obj["max_tokens"] = capRaw
			}
		} else if route == "responses" || route == "chat" {
			key := "max_output_tokens"
			if route == "chat" {
				key = "max_completion_tokens"
				if cur, ok := asRawJSONInt(obj["max_tokens"]); ok && cur > c.MaxOutputTokens {
					obj["max_tokens"] = capRaw
				}
			}
			if cur, ok := asRawJSONInt(obj[key]); !ok || cur <= 0 || cur > c.MaxOutputTokens {
				obj[key] = capRaw
			}
		}
	}

	// Duplicate or escaped keys reached the map fallback. Forward the same
	// single value per field that policy checked, even without a pin or cap.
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
	byName        map[string]*Client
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
	ledgerJournalPath   string
	ledgerGen           uint64
	ledgerPersisted     uint64
	ledgerJCount        int
	ledgerFlushing      bool
	ledgerErr           error
	ledgerFailedAt      time.Time
	ledgerFlushCond     *sync.Cond
	ledgerWrite         func(*os.File, []byte) (int, error) // Replaced only to test a full disk.
	log                 *slog.Logger
	policiesPath        string
	configured          MutablePoliciesFile
	shortKeys           []ShortKey
	revision            string
	nowFn               func() time.Time
	draining            atomic.Bool
}

// ShortKey names a client or device whose key is short enough to guess.
type ShortKey struct{ Client, Device string }

// ShortKeys lists the keys worth replacing, by name only.
func (m *Manager) ShortKeys() []ShortKey {
	m.mu.Lock()
	defer m.mu.Unlock()
	return slices.Clone(m.shortKeys)
}

func (m *Manager) noteShortKey(key, client, device string) {
	if secrets.Short(key) {
		m.shortKeys = append(m.shortKeys, ShortKey{client, device})
	}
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
		log:                 slog.New(slog.DiscardHandler),
		ledgerWrite:         (*os.File).Write,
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
		cl := &Client{
			Name:                 name,
			generation:           &profileVersion{},
			UpstreamKey:          upKey,
			Interactive:          cc.Interactive,
			AllowWebSockets:      cc.AllowWebSockets,
			AllowDeviceHeader:    cc.AllowDeviceHeader,
			AllowThreadHeader:    cc.AllowThreadHeader,
			Routes:               routeSet,
			AllowedModels:        copyAllowedModels(cc.AllowedModels),
			ForbidModelSubstring: append([]string(nil), cc.ForbidModelSubstring...),
			ProviderPins:         copyStringMap(cc.ProviderPins),
			Credits:              cc.Credits,
			MaxConcurrent:        cc.MaxConcurrent,
			RequestsPerDay:       cc.RequestsPerDay,
			TokensPerDay:         cc.TokensPerDay,
			MaxOutputTokens:      cc.MaxOutputTokens,
			MaxBodyBytes:         cc.MaxBodyBytes,
			CompressToolImages:   cc.CompressToolImages,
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
			m.noteShortKey(rawKey, name, "")
		}
		if len(cc.DeviceKeys) > 0 {
			cl.deviceKeys = make(map[string][32]byte, len(cc.DeviceKeys))
		}
		for device, ref := range cc.DeviceKeys {
			key, err := secrets.Resolve(ctx, ref)
			if err != nil || key == "" || device == "" || SanitizeDevice(device) != device {
				return nil, fmt.Errorf("invalid device credential for client %q", name)
			}
			digest := secrets.HashKey(key)
			if prev, dup := seenDigests[digest]; dup {
				return nil, fmt.Errorf("client %q shares an identical API key with client %q", name, prev)
			}
			seenDigests[digest] = name
			cl.deviceKeys[device] = digest
			m.noteShortKey(key, name, device)
		}
		cl.compile()
		m.clients[name] = cl
		m.ledger.Clients[name] = ClientCounter{}
	}

	m.configured = m.currentMutableLocked()
	if fc.StateDir != "" {
		stateSubdir := filepath.Join(fc.StateDir, "state")
		if err := statefile.EnsureStorage(fc.StateDir); err != nil {
			return nil, fmt.Errorf("create accounting directory: %w", err)
		}
		if err := syncDirectory(fc.StateDir); err != nil {
			return nil, fmt.Errorf("sync accounting directory: %w", err)
		}
		m.ledgerPath = filepath.Join(stateSubdir, "ledger.json")
		m.ledgerJournalPath = filepath.Join(stateSubdir, "ledger.journal")
		m.policiesPath = filepath.Join(fc.StateDir, "clients.json")
		if err := m.loadMutablePoliciesLocked(); err != nil {
			return nil, fmt.Errorf("load client policies: %w", err)
		}
		if err := m.loadLedger(); err != nil {
			return nil, fmt.Errorf("load accounting ledger: %w", err)
		}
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
		c := m.clients[name]
		if c == nil {
			continue
		}
		if c.HasKey {
			auth = append(auth, c)
		}
		for device, digest := range c.deviceKeys {
			bound := *c
			bound.Device, bound.KeyDigest, bound.HasKey = device, digest, true
			auth = append(auth, &bound)
		}
	}
	var def *Client
	if c := m.clients[m.defaultClient]; c != nil && m.defaultClient != "" {
		fallback := *c
		fallback.implicit = true
		def = &fallback
	}
	m.clientSnap.Store(&clientSnapshot{
		byName:        maps.Clone(m.clients),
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

// CurrentClient returns the latest published policy for a configured client.
// Like DefaultClient, the result is a snapshot and must be treated as read-only.
func (m *Manager) CurrentClient(name string) (*Client, bool) {
	snap := m.clientSnap.Load()
	if snap == nil {
		return nil, false
	}
	cl, ok := snap.byName[name]
	return cloneClient(cl), ok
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
	matched := snap.match(rawToken)
	return matched, matched != nil
}

func (snap *clientSnapshot) match(rawToken string) *Client {
	digest := secrets.HashKey(rawToken)
	var matched *Client
	for _, c := range snap.authClients {
		if secrets.EqualDigest(c.KeyDigest, digest) {
			matched = c
		}
	}
	return matched
}

func cloneClient(cl *Client) *Client {
	if cl == nil {
		return nil
	}
	cp := *cl
	cp.AllowedModels = copyAllowedModels(cl.AllowedModels)
	cp.Routes = maps.Clone(cl.Routes)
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

// TokenReserve estimates the admission hold for one turn. A preflight
// without a request body checks the minimum possible hold.
func (client *Client) TokenReserve(bodyBytes int) int64 {
	if client == nil || client.TokensPerDay <= 0 {
		return 0
	}
	estIn := int64(bodyBytes/4) + 1
	estOut := int64(client.MaxOutputTokens)
	if estOut <= 0 {
		estOut = 4096
	}
	reserve := min(estIn+min(estOut, 100_000), 100_000)
	// Never let the conservative pre-attempt hold exceed a small client's daily budget
	// so clients configured with modest budgets (< 100k tokens/day) can still execute.
	budgetCap := max(int64(1), client.TokensPerDay/4)
	if reserve > budgetCap {
		reserve = budgetCap
	}
	return reserve
}

// ClientReadiness checks the same live limits as admission without taking
// a slot or writing a charge. An empty name checks gateway-wide limits, and so
// does Keyless while requests need no key.
func (m *Manager) ClientReadiness(name string) (*Client, *RefusalError) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if refusal := m.checkAvailabilityLocked(m.nowFn()); refusal != nil {
		return nil, refusal
	}
	var cl *Client
	if name != "" && (name != Keyless || !m.AllowsAnonymous()) {
		cl = m.clients[name]
		if cl == nil {
			return nil, &RefusalError{Type: "unknown_client", Reason: "unknown_client", Message: fmt.Sprintf("Client %q is not configured.", name)}
		}
	}
	if refusal := m.checkLimitsLocked(cl, m.ledger.Clients[name], cl.TokenReserve(0), false); refusal != nil {
		return nil, refusal
	}
	return cloneClient(cl), nil
}

// Snapshot returns current policies, revision hash, and durable UTC ledger.
func (m *Manager) Snapshot() (MutablePoliciesFile, string, LedgerSnapshot) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.rolloverDayLocked(m.nowFn())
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
	if err := m.savePoliciesLocked(nextFile); err != nil {
		return "", err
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
		cur.AllowedModels = copyAllowedModels(pol.AllowedModels)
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
		cl.AllowedModels = copyAllowedModels(pol.AllowedModels)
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
	DeviceKeysOnly  bool      `json:"deviceKeysOnly,omitempty"`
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
		out = append(out, ClientSummary{
			Name:            c.Name,
			Interactive:     c.Interactive,
			AllowWebSockets: c.AllowWebSockets,
			Routes:          routes,
			AllowedModels:   copyAllowedModels(c.AllowedModels),
			Credits:         c.Credits,
			MaxConcurrent:   c.MaxConcurrent,
			RequestsPerDay:  c.RequestsPerDay,
			TokensPerDay:    c.TokensPerDay,
			MaxOutputTokens: c.MaxOutputTokens,
			HasKey:          c.HasKey || len(c.deviceKeys) > 0,
			DeviceKeysOnly:  !c.HasKey && len(c.deviceKeys) > 0,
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
	if dayNum <= m.ledgerDayNum {
		return
	}
	m.ledgerDayNum = dayNum
	m.ledger.Day = now.UTC().Format(time.DateOnly)
	m.ledger.UpdatedAt = m.formatUpdatedAtLocked(now)
	m.ledgerGen++
	for name, c := range m.ledger.Clients {
		// Preserve active concurrency across UTC midnight rollover while resetting daily spend.
		m.ledger.Clients[name] = ClientCounter{Active: c.Active}
	}
}

func (m *Manager) currentMutableLocked() MutablePoliciesFile {
	out := MutablePoliciesFile{
		Version:             1,
		MaxConcurrent:       m.maxConcurrent,
		InteractiveReserved: m.interactiveReserved,
		Clients:             make(map[string]MutableClientPolicy, len(m.clients)),
	}
	for name, cl := range m.clients {
		out.Clients[name] = MutableClientPolicy{
			AllowedModels:   copyAllowedModels(cl.AllowedModels),
			Credits:         cl.Credits,
			MaxConcurrent:   cl.MaxConcurrent,
			RequestsPerDay:  cl.RequestsPerDay,
			TokensPerDay:    cl.TokensPerDay,
			MaxOutputTokens: cl.MaxOutputTokens,
		}
	}
	return out
}

func (m *Manager) loadMutablePoliciesLocked() error {
	raw, err := statefile.Read(m.policiesPath, 0)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	var saved MutablePoliciesFile
	if err := DecodePolicies(raw, &saved); err != nil {
		return err
	}
	var meta struct {
		Configured *MutablePoliciesFile `json:"configured"`
	}
	if err := json.Unmarshal(raw, &meta); err != nil {
		return err
	}
	if meta.Configured != nil {
		mergeDeclared(&saved, *meta.Configured, m.configured)
	}
	if err := m.validateMutableLocked(saved, true); err != nil {
		return err
	}
	m.commitMutableLocked(m.mergeMutableLocked(saved))
	return nil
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

// An empty allowlist disables all models. Preserve [] through JSON storage,
// since null means the full catalog is allowed.
func copyAllowedModels(in *[]string) *[]string {
	if in == nil {
		return nil
	}
	out := append([]string{}, (*in)...)
	return &out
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
	if err := writeSyncClose(tmp, data); err != nil {
		return err
	}
	if err := os.Rename(tmpName, target); err != nil {
		return err
	}
	return syncDirectory(dir)
}

// DecodePolicies rejects ambiguous partial limits before decoding them into
// the zero values that represent unlimited resource access.
func DecodePolicies(raw []byte, saved *MutablePoliciesFile) error {
	if !jsonscan.ValidDocument(raw) {
		return errors.New("expected a valid client policy document with unique field names")
	}
	if err := json.Unmarshal(raw, saved); err != nil {
		return err
	}
	if saved.Version != 1 || saved.Clients == nil {
		return errors.New("invalid client policies")
	}
	// Saved policies are complete snapshots. A missing or null numeric
	// limit would otherwise decode as unlimited.
	var limits struct {
		MaxConcurrent       *int
		InteractiveReserved *int
		Clients             map[string]struct {
			MaxConcurrent   *int
			RequestsPerDay  *int
			TokensPerDay    *int64
			MaxOutputTokens *int
			AllowedModels   json.RawMessage
		}
	}
	if err := json.Unmarshal(raw, &limits); err != nil || limits.MaxConcurrent == nil || limits.InteractiveReserved == nil {
		return errors.New("missing gateway limits")
	}
	for _, cl := range limits.Clients {
		if cl.MaxConcurrent == nil || cl.RequestsPerDay == nil || cl.TokensPerDay == nil || cl.MaxOutputTokens == nil || cl.AllowedModels == nil {
			return errors.New("incomplete client policy")
		}
	}

	return nil
}
