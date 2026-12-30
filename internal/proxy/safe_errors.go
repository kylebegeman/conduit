package proxy

import (
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/kylebegeman/conduit/internal/engine"
	"github.com/kylebegeman/conduit/internal/pool"
	"github.com/kylebegeman/conduit/internal/retryafter"
)

// Invoke before copying response headers. Never forward an upstream message.
func safeHTTPError(w http.ResponseWriter, status int, headers http.Header, route string) {
	writeHTTPFailure(w, status, headers, route, "", "")
}

// A message replaces the one its class and code would get.
func writeHTTPFailure(w http.ResponseWriter, status int, headers http.Header, route, code, message string) {
	if status < 400 || status > 599 {
		status = http.StatusBadGateway
	}
	retry := headerRetrySeconds(headers, status)
	if retry > 0 {
		w.Header().Set("Retry-After", strconv.Itoa(retry))
	}
	detail := publicErrorFor(status, retry, route, code)
	if message != "" {
		detail["message"] = message
	}
	body := map[string]any{"error": detail}
	if claudeRoute(route) {
		body["type"] = "error"
	}
	writeJSON(w, status, body)
}

// signedOutMessage names the account behind a refused sign-in and the command that puts it
// right. Without a provider to name, the message of the error's class stands.
func signedOutMessage(status int, model string) string {
	name, id := modelProvider(model)
	if status != http.StatusUnauthorized || id == "" {
		return ""
	}
	return fmt.Sprintf("The %s account behind this model is signed out. Run conduit login %s on the Conduit computer.", name, id)
}

// missingAccount says which account a request would need when no connected one could ever take
// it. It is asked before anything is reserved or sent, so the answer leaves nothing open.
func (s *Server) missingAccount(model string) string {
	name, id := modelProvider(model)
	switch none, other := s.pool.Unconnected(pool.Provider(id), model); {
	case none:
		return "No account is connected to Conduit. Run conduit dashboard on the Conduit computer to connect one."
	case other:
		return fmt.Sprintf("No %s account is connected to Conduit. Run conduit login %s on the Conduit computer, or choose another model.", name, id)
	}
	return ""
}

// modelProvider is whose model this is, when its ID settles that.
func modelProvider(model string) (name, id string) {
	model = strings.ToLower(model)
	for _, p := range []struct{ prefix, name, id string }{
		{"claude", "Claude", "claude"}, {"gpt-", "Codex", "codex"}, {"codex/", "Codex", "codex"},
		{"gemini-", "Google", "antigravity"}, {"antigravity/", "Google", "antigravity"},
		{"grok-", "xAI", "xai"}, {"xai/", "xAI", "xai"},
	} {
		if strings.HasPrefix(model, p.prefix) {
			return p.name, p.id
		}
	}
	return "", ""
}

// Only these machine-readable causes have public wording. Do not classify
// errors by searching provider messages, tool arguments or model output.
const missingPrevious = "previous_response_not_found"
const modelNotFound = "model_not_found"
const poolStarting = "pool_starting"
const usageCheckPending = "usage_check_pending"

func specificFailure(status int, code string) string {
	switch status {
	case 400, 404, 409, 422:
		if code == missingPrevious {
			return "The previous response is unavailable. Resend the full conversation without previous_response_id."
		}
		if status != 400 && status != 422 {
			break
		}
		switch code {
		case "upstream_websocket_expired":
			return "The provider connection reached its time limit. Check for completed work before continuing on a new connection."
		case "invalid_encrypted_content":
			return "The model could not verify encrypted conversation data. Start a new conversation."
		case "invalid_tool_output":
			return "The model rejected a tool result. Check the tool call and its matching output."
		case "invalid_value":
			return "A request field has an invalid value. Check the input and options."
		case "context_length_exceeded":
			return "The conversation exceeds the model's context window. Shorten it and try again."
		}
	case 502:
		switch code {
		case "upstream_websocket_not_sent":
			return "The connection closed before the request was sent. Resend the full conversation."
		case "upstream_websocket_lost":
			return "The connection closed and the outcome is unknown. Check for completed work before retrying."
		}
	}
	return ""
}

// Read only a bounded error envelope from the private HTTP handler. Discard
// ambiguous or oversized bodies and fall back to the actual HTTP status.
func httpFailureCode(status int, route string, body io.Reader) string {
	if status == 400 || status == 404 || route == "responses" && (status == 409 || status == 422) {
		const limit = 64 << 10
		b, err := io.ReadAll(io.LimitReader(body, limit+1))
		if err == nil && len(b) <= limit {
			envelope := refusalFields(b, "error", "type")
			detail := refusalFields(envelope["error"], "code", "type", "message", "param")
			code := eventValue(detail["code"])
			if code == modelNotFound && (status == 400 || status == 404) {
				return code
			}
			if route == "responses" && code != missingPrevious && specificFailure(status, code) != "" {
				return code
			}
		}
	}
	return classifyError(status).code
}

func claudeRoute(route string) bool {
	return route == "messages" || route == "messages_count"
}

// The embedded translator can replace the provider's headers. Retain a
// longer, validated delay from the final matching inference attempt.
func responseRetryDelay(resp *http.Response, turn *engine.Turn, now time.Time) time.Duration {
	retry := headerRetryDelay(resp.Header, resp.StatusCode, now)
	if turn != nil && retryableStatus(resp.StatusCode) {
		if delay, ok := turn.RetryAfter(resp.StatusCode); ok {
			retry = max(retry, delay)
		}
	}
	return retry
}

func headerRetrySeconds(headers http.Header, status int) int {
	return retrySeconds(headerRetryDelay(headers, status, time.Now()))
}

// A negative delay denotes a missing hint. A valid zero gets the minimum hold.
func headerRetryDelay(headers http.Header, status int, now time.Time) time.Duration {
	if retryableStatus(status) {
		if delay, ok := retryafter.Header(headers, now, retryafter.MaxInferenceDelay); ok {
			return delay
		}
	}
	return -1
}

// Local refusals retain Conduit's machine-readable type and diagnostics.
// Gemini clients also require a numeric code and a canonical RPC status.
func writeLocalError(w http.ResponseWriter, route string, status int, kind, message string) {
	writeLocalDetail(w, route, status, map[string]any{"type": kind, "message": message})
}

func writeLocalDetail(w http.ResponseWriter, route string, status int, detail map[string]any) {
	if route == "gemini" {
		detail["code"], detail["status"] = status, classifyError(status).rpcStatus
	}
	writeJSON(w, status, map[string]any{"error": detail})
}

func retryableStatus(status int) bool {
	return status == http.StatusTooManyRequests || status == http.StatusRequestTimeout || status >= 500
}

func retrySeconds(delay time.Duration) int {
	if delay < 0 {
		return 0
	}
	delay = min(max(delay, time.Second), retryafter.MaxInferenceDelay)
	return int((delay + time.Second - 1) / time.Second)
}

type publicErrorClass struct {
	kind, code, rpcStatus, message string
}

func classifyError(status int) publicErrorClass {
	switch status {
	case http.StatusUnauthorized:
		return publicErrorClass{"authentication_error", "authentication_required", "UNAUTHENTICATED", "The account behind this model is signed out. Run conduit status on the Conduit computer to see which one."}
	case http.StatusPaymentRequired:
		return publicErrorClass{"billing_error", "insufficient_quota", "RESOURCE_EXHAUSTED", "This model requires available credits. Check your limits or choose another model."}
	case http.StatusForbidden:
		return publicErrorClass{"permission_error", "permission_denied", "PERMISSION_DENIED", "Access to this model was denied. Check your permissions or choose another model."}
	case http.StatusNotFound:
		return publicErrorClass{"not_found_error", modelNotFound, "NOT_FOUND", "The requested model is unavailable. Check the model name or choose another model."}
	case http.StatusRequestTimeout, http.StatusGatewayTimeout:
		return publicErrorClass{"timeout_error", "request_timeout", "DEADLINE_EXCEEDED", "The model timed out. Check for completed work before retrying."}
	case http.StatusConflict:
		return publicErrorClass{"conflict_error", "conflict", "ABORTED", "The request conflicts with an active operation. Wait for it to finish and try again."}
	case http.StatusRequestEntityTooLarge:
		return publicErrorClass{"request_too_large", "context_length_exceeded", "INVALID_ARGUMENT", "The request is too large. Shorten the input and try again."}
	case http.StatusTooManyRequests:
		return publicErrorClass{"rate_limit_error", "rate_limit_exceeded", "RESOURCE_EXHAUSTED", "The model is rate limited. Try again later or choose another model."}
	case http.StatusServiceUnavailable, 529:
		return publicErrorClass{"overloaded_error", "service_unavailable", "UNAVAILABLE", "The model is temporarily unavailable. Try again later or choose another model."}
	case http.StatusBadGateway:
		return publicErrorClass{"server_error", "bad_gateway", "UNAVAILABLE", "The model did not return a usable response. Check for completed work before retrying."}
	}
	if status >= 500 {
		return publicErrorClass{"server_error", "internal_server_error", "INTERNAL", "The model could not complete this request. Check for completed work before retrying."}
	}
	return publicErrorClass{"invalid_request_error", "invalid_request_error", "INVALID_ARGUMENT", "Check the model, input and request options, then try again."}
}

func publicErrorFor(status, retry int, route, code string) map[string]any {
	c := classifyError(status)
	if status == http.StatusBadRequest && code == modelNotFound {
		c = classifyError(http.StatusNotFound)
	}
	// Only the guarded WebSocket refusal path may ask for a resubmission.
	if message := specificFailure(status, code); route == "responses" && message != "" && code != missingPrevious {
		c.code, c.message = code, message
		if status < 500 || code == "upstream_websocket_not_sent" {
			c.kind = "invalid_request_error"
		}
	}
	if status == http.StatusServiceUnavailable && code == poolStarting {
		c.code, c.message = poolStarting, "The gateway is waiting for its initial account check. Try again shortly."
	} else if status == http.StatusServiceUnavailable && code == usageCheckPending {
		c.code, c.message = usageCheckPending, fmt.Sprintf("Conduit is waiting for a usage check of the accounts behind this model. Retry after %ds.", max(retry, 1))
	} else if retry > 0 {
		ambiguous := status == 408 || status >= 500 && status != 503 && status != 529
		switch {
		case claudeRoute(route):
			// Older clients parse seconds, newer clients parse a Go duration.
			c.message = fmt.Sprintf("The cooldown will reset after %ds (retry after %s).", retry, time.Duration(retry)*time.Second)
		case ambiguous:
			c.message = fmt.Sprintf("Wait at least %ds.", retry)
		default:
			c.message = fmt.Sprintf("The model is temporarily unavailable. Retry after %ds.", retry)
		}
		if ambiguous {
			c.message = "The request may have run. Check for completed work before retrying. " + c.message
		}
	}
	detail := map[string]any{"message": c.message}
	switch {
	case claudeRoute(route):
		if c.kind == "server_error" {
			c.kind = "api_error"
		}
		detail["type"] = c.kind
		if code == modelNotFound {
			detail["code"] = c.code
		}
	case route == "gemini":
		detail["code"], detail["status"] = status, c.rpcStatus
	default:
		detail["type"], detail["code"] = c.kind, c.code
	}
	if retry > 0 {
		detail["retry_after_secs"] = retry
	}
	return detail
}
