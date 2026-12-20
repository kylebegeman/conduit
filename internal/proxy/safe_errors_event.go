package proxy

import (
	"bytes"
	"encoding/json"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/kylebegeman/conduit/internal/jsonscan"
	"github.com/kylebegeman/conduit/internal/telemetry"
)

// Decode only the envelope. In particular, a tool argument or model output
// containing the word "error" must not trigger the filter.
type eventOutcome struct {
	Type                string
	Code, Status, Param json.RawMessage
	StatusCode          int `json:"status_code"`
	Error               *json.RawMessage
	Incomplete          *struct{ Reason string } `json:"incomplete_details"`
}

type engineEvent struct {
	eventOutcome
	Response   *eventOutcome
	Body       eventOutcome
	Candidates []struct{ FinishReason string }
	Message    json.RawMessage
	Sequence   *uint64 `json:"sequence_number"`
	Headers    struct {
		RetryAfter json.RawMessage `json:"Retry-After"`
	}
}

func eventValue(raw json.RawMessage) string {
	if len(raw) > 0 && raw[0] == '"' {
		var s string
		_ = json.Unmarshal(raw, &s)
		return s
	}
	return string(raw)
}

var errorSuffixBytes = []byte("_error")

func failureType(name string) bool {
	return failureTypeBytes([]byte(name))
}

func failureTypeBytes(name []byte) bool {
	name = bytes.TrimSpace(name)
	for _, c := range name {
		if c >= 'A' && c <= 'Z' || c >= 0x80 {
			name = bytes.ToLower(name)
			break
		}
	}
	switch string(name) {
	case "error", "failed", "incomplete", "response.failed", "response.incomplete", "response.error", "response.canceled", "response.cancelled", "model_cooldown", "rate_limit_exceeded":
		return true
	}
	return bytes.HasSuffix(name, errorSuffixBytes)
}

func (o eventOutcome) httpStatus() int {
	if o.StatusCode >= 400 && o.StatusCode <= 599 {
		return o.StatusCode
	}
	if status := eventValue(o.Status); len(status) == 3 {
		if n, _ := strconv.Atoi(status); n >= 400 && n <= 599 {
			return n
		}
	}
	return 0
}

func (o eventOutcome) incomplete() bool {
	return o.Type == "response.incomplete" || eventValue(o.Status) == "incomplete" || o.Incomplete != nil
}

func (o eventOutcome) failed() bool {
	switch strings.ToLower(eventValue(o.Status)) {
	case "failed", "incomplete", "error", "cancelled", "canceled":
		return true
	}
	return o.Error != nil || o.Incomplete != nil || o.httpStatus() != 0 || failureType(o.Type)
}

func (e engineEvent) failed() bool {
	// A bare error may contain only a code and message. A code alone
	// can be successful code interpreter output.
	bare := len(e.Message) > 0 && e.Message[0] == '"' && (e.Type == "" || e.Code != nil)
	return bare || e.eventOutcome.failed() || e.Response.failed() || e.Body.failed()
}

const socketLimit = "websocket_connection_limit_reached"

// Prefer explicit statuses. Use only known codes to infer a missing status.
func eventErrorStatus(e engineEvent, detail eventOutcome) int {
	for _, outcome := range []eventOutcome{e.eventOutcome, detail, *e.Response, e.Body} {
		if status := outcome.httpStatus(); status != 0 {
			return status
		}
	}
	for _, value := range []json.RawMessage{detail.Code, e.Code} {
		if n, _ := strconv.Atoi(eventValue(value)); n >= 400 && n <= 599 {
			return n
		}
	}
	for _, key := range []string{eventValue(detail.Code), eventValue(e.Code), detail.Type, e.Type, eventValue(detail.Status)} {
		switch key {
		case "rate_limit_error", "rate_limit_exceeded", "model_cooldown", "usage_limit_reached", "insufficient_quota", "RESOURCE_EXHAUSTED":
			return http.StatusTooManyRequests
		case "overloaded_error", "service_unavailable", "auth_unavailable", "UNAVAILABLE":
			return http.StatusServiceUnavailable
		case "authentication_error", "upstream_authentication_required", "invalid_api_key", "UNAUTHENTICATED":
			return http.StatusUnauthorized
		case "permission_error", "permission_denied", "PERMISSION_DENIED":
			return http.StatusForbidden
		case "billing_error":
			return http.StatusPaymentRequired
		case "not_found_error", "model_not_found", "NOT_FOUND":
			return http.StatusNotFound
		case "request_too_large":
			return http.StatusRequestEntityTooLarge
		case missingPrevious:
			return http.StatusConflict
		case "timeout_error", "request_timeout", "DEADLINE_EXCEEDED":
			return http.StatusRequestTimeout
		case "invalid_request_error", "INVALID_ARGUMENT", "invalid_value", "invalid_tool_output", "invalid_encrypted_content", "context_length_exceeded", socketLimit:
			return http.StatusBadRequest
		}
	}
	return http.StatusBadGateway
}

// After an SSE response has started, the Messages handler puts its local
// retry interval at the end of the error message. Extract only the duration.
func messageRetrySeconds(message string) int {
	message = strings.TrimSuffix(strings.TrimSpace(message), ".")
	const suffix = "(retry after "
	if i := strings.LastIndex(message, suffix); i >= 0 && strings.HasSuffix(message, ")") {
		d, err := time.ParseDuration(message[i+len(suffix) : len(message)-1])
		if err == nil && d > 0 {
			return retrySeconds(d)
		}
		return 0
	}
	const legacy = "reset after "
	message = strings.TrimSuffix(message, ")")
	if i := strings.LastIndex(message, legacy); i >= 0 && strings.HasSuffix(message, "s") {
		seconds := message[i+len(legacy) : len(message)-1]
		if _, err := strconv.ParseUint(seconds, 10, 64); err == nil {
			return retrySeconds(ParseRetryAfter(seconds, time.Now(), -1))
		}
	}
	return 0
}

func safeResponseEvent(data []byte, route string) []byte {
	_, replacement := sanitizeEvent(data, route, "")
	if replacement == nil {
		return data
	}
	return replacement
}

// A successful HTTP handshake says nothing about the terminal event.
// Keep only the normalized outcome for cooldowns and settlement.
type eventResult struct {
	complete          bool
	status, retry     int
	kind, code        string
	field, codeSource string // Fixed diagnostic labels for generic Responses refusals.
}

// Some providers return only a parameter path and a generic 400. Keep the
// field family, never a tool name, array index, user key or message. This is
// evidence for operators only and must not trigger continuation recovery.
func refusalField(raw json.RawMessage) string {
	if len(raw) == 0 || string(raw) == "null" {
		return "absent"
	}
	if len(raw) > 256 || raw[0] != '"' {
		return "other"
	}
	name := eventValue(raw)
	if i := strings.IndexAny(name, ".["); i >= 0 {
		name = name[:i]
	}
	switch name {
	case "response_id", "previous_response_id", "input", "tools", "tool_choice", "model", "instructions", "reasoning", "text", "service_tier", "max_output_tokens":
		return name
	}
	return "other"
}

func (e engineEvent) completed(route string) bool {
	switch route {
	case "responses":
		return e.Type == "response.completed" || e.Type == "response.done"
	case "messages":
		return e.Type == "message_stop"
	case "gemini":
		for _, candidate := range e.Candidates {
			if candidate.FinishReason != "" {
				return true
			}
		}
	}
	return false
}

// An SSE event name can identify a failure even if the data does not.
// A nil replacement means the original frame can pass through verbatim.
func sanitizeEvent(data []byte, route, name string) (eventResult, []byte) {
	explicit := failureType(name)
	trimmed := bytes.TrimSpace(data)
	if !explicit && bytes.Equal(trimmed, []byte("[DONE]")) {
		return eventResult{complete: route == "chat"}, nil
	}
	var e engineEvent
	valid := len(trimmed) > 0 && trimmed[0] == '{' && json.Unmarshal(trimmed, &e) == nil
	complete := e.completed(route)
	if e.Response == nil {
		e.Response = &eventOutcome{}
		if route == "responses" && complete {
			valid = false
		}
	}
	if route == "responses" && complete && e.Response.Status != nil && eventValue(e.Response.Status) != "completed" {
		valid = false
	}
	if valid && !explicit && !e.failed() {
		return eventResult{complete: complete}, nil
	}

	var detail struct {
		eventOutcome
		Message      string
		ResetSeconds json.RawMessage `json:"reset_seconds"`
	}
	for _, raw := range []*json.RawMessage{e.Error, e.Response.Error, e.Body.Error} {
		if raw != nil {
			_ = json.Unmarshal(*raw, &detail)
			break
		}
	}
	status := eventErrorStatus(e, detail.eventOutcome)
	code := classifyError(status).code
	var field, codeSource string
	if valid {
		candidate := eventValue(detail.Code)
		if candidate == "" {
			candidate = eventValue(e.Code)
		}
		// Expiry is connection-local, even if the provider reports 429.
		// Don't cool the model or send a retry signal for a turn that may
		// have streamed output before the connection expired.
		expired := candidate == socketLimit || candidate == "" && detail.Type == socketLimit
		if route == "responses" && expired && (status == 400 || status == 429) && jsonscan.ValidDocument(trimmed) {
			status, code = 400, "upstream_websocket_expired"
		} else if specificFailure(status, candidate) != "" {
			code = candidate
		}
		if route == "responses" && status == 400 && code == "invalid_request_error" {
			param := detail.Param
			if param == nil {
				param = e.Param
			}
			field = refusalField(param)
			switch candidate {
			case "", "null":
				codeSource = "absent"
			case "invalid_request_error":
				codeSource = "generic"
			default:
				codeSource = "other"
			}
		}
	}
	var retry int
	// Require an unambiguous failure envelope before trusting retry hints.
	// Successful stream events never need this additional validation.
	if valid && retryableStatus(status) && code != "upstream_websocket_lost" && jsonscan.ValidDocument(trimmed) {
		switch {
		case e.Headers.RetryAfter != nil:
			retry = retrySeconds(ParseRetryAfter(eventValue(e.Headers.RetryAfter), time.Now(), -1))
		case eventValue(detail.Code) == "model_cooldown":
			retry = retrySeconds(ParseRetryAfter(eventValue(detail.ResetSeconds), time.Now(), -1))
		case claudeRoute(route) && status == http.StatusTooManyRequests:
			retry = messageRetrySeconds(detail.Message)
		}
	}

	out := make(map[string]any)
	target := out
	kind := "error"
	incomplete := name == "response.incomplete" || e.incomplete() || e.Response.incomplete()
	if route == "responses" {
		if e.Sequence != nil {
			out["sequence_number"] = *e.Sequence
		}
		if incomplete || e.Type == "response.failed" || name == "response.failed" || e.Response.failed() || eventValue(e.Status) == "failed" {
			kind = "response.failed"
			target = map[string]any{"status": "failed"}
			out["response"] = target
		} else {
			out["status"] = status
			if retry > 0 {
				out["headers"] = map[string]string{"Retry-After": strconv.Itoa(retry)}
			}
		}
	}
	if incomplete {
		reason := "interrupted"
		d := e.Response.Incomplete
		if d == nil {
			d = e.Incomplete
		}
		if d != nil {
			switch d.Reason {
			case "max_output_tokens", "content_filter", "interrupted":
				reason, code = d.Reason, d.Reason
			default:
				code = "incomplete"
			}
		} else if e.Error == nil && e.Response.Error == nil {
			code = "incomplete"
		}
		if route == "responses" {
			kind = "response.incomplete"
			target["status"] = "incomplete"
			target["incomplete_details"] = map[string]string{"reason": reason}
		}
	}
	if kind != "response.incomplete" || e.Error != nil || e.Response.Error != nil {
		target["error"] = publicErrorFor(status, retry, route, code)
	}
	if claudeRoute(route) || route == "responses" {
		out["type"] = kind
	}
	addEventAccounting(target, data, route)
	b, _ := json.Marshal(out)
	return eventResult{kind: kind, code: code, status: status, retry: retry, field: field, codeSource: codeSource}, b
}

// Usage may arrive on the terminal event. Reuse the accounting allowlist
// without passing through arbitrary fields in a provider's usage object.
func addEventAccounting(target map[string]any, data []byte, route string) {
	var usage telemetry.TokenUsage
	if tier := telemetry.ExtractUsageAndServiceTier(data, &usage, true); tier != "" {
		target["service_tier"] = tier
	}
	if usage == (telemetry.TokenUsage{}) {
		return
	}
	key, input, output, cache := "usage", "input_tokens", "output_tokens", "cache_read_input_tokens"
	switch route {
	case "chat":
		input, output = "prompt_tokens", "completion_tokens"
	case "gemini":
		key, input, output, cache = "usageMetadata", "promptTokenCount", "candidatesTokenCount", "cachedContentTokenCount"
	}
	counters := make(map[string]any)
	for name, count := range map[string]*int64{
		input:                         usage.InputTokens,
		output:                        usage.OutputTokens,
		cache:                         usage.CacheReadTokens,
		"cache_creation_input_tokens": usage.CacheWriteTokens,
	} {
		if count == nil {
			continue
		}
		if name == cache && (route == "responses" || route == "chat") {
			counters[input+"_details"] = map[string]int64{"cached_tokens": *count}
		} else {
			counters[name] = *count
		}
	}
	target[key] = counters
}
