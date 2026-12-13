package proxy

import (
	"fmt"
	"io"
	"net/http"
	"strconv"
	"time"
)

// Invoke before copying response headers. Never forward an upstream message.
func safeHTTPError(w http.ResponseWriter, status int, headers http.Header, route string) {
	writeHTTPFailure(w, status, headers, route, "")
}

func writeHTTPFailure(w http.ResponseWriter, status int, headers http.Header, route, code string) {
	if status < 400 || status > 599 {
		status = http.StatusBadGateway
	}
	var retry int
	if values := headers.Values("Retry-After"); len(values) == 1 && retryableStatus(status) {
		retry = retrySeconds(ParseRetryAfter(values[0], time.Now(), -1))
	}
	if retry > 0 {
		w.Header().Set("Retry-After", strconv.Itoa(retry))
	}
	body := map[string]any{"error": publicErrorFor(status, retry, route, code)}
	if claudeRoute(route) {
		body["type"] = "error"
	}
	writeJSON(w, status, body)
}

// Only these machine-readable causes have public wording. Do not classify
// errors by searching provider messages, tool arguments or model output.
const missingPrevious = "previous_response_not_found"
const poolStarting = "pool_starting"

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
	if route == "responses" && (status == 400 || status == 404 || status == 409 || status == 422) {
		const limit = 64 << 10
		b, err := io.ReadAll(io.LimitReader(body, limit+1))
		if err == nil && len(b) <= limit {
			envelope := refusalFields(b, "error", "type")
			detail := refusalFields(envelope["error"], "code", "type", "message", "param")
			if code := eventValue(detail["code"]); specificFailure(status, code) != "" {
				return code
			}
		}
	}
	return classifyError(status).code
}

func claudeRoute(route string) bool {
	return route == "messages" || route == "messages_count"
}

func retryableStatus(status int) bool {
	return status == http.StatusTooManyRequests || status == http.StatusRequestTimeout || status >= 500
}

func retrySeconds(delay time.Duration) int {
	if delay < 0 {
		return 0
	}
	delay = min(max(delay, time.Second), maxCooldown)
	return int((delay + time.Second - 1) / time.Second)
}

type publicErrorClass struct {
	kind, code, rpcStatus, message string
}

func classifyError(status int) publicErrorClass {
	switch status {
	case http.StatusUnauthorized:
		return publicErrorClass{"authentication_error", "authentication_required", "UNAUTHENTICATED", "Model sign-in expired or is unavailable. Ask the administrator to reconnect it."}
	case http.StatusPaymentRequired:
		return publicErrorClass{"billing_error", "insufficient_quota", "RESOURCE_EXHAUSTED", "This model requires available credits. Check your limits or choose another model."}
	case http.StatusForbidden:
		return publicErrorClass{"permission_error", "permission_denied", "PERMISSION_DENIED", "Access to this model was denied. Check your permissions or choose another model."}
	case http.StatusNotFound:
		return publicErrorClass{"not_found_error", "model_not_found", "NOT_FOUND", "The requested model is unavailable. Check the model name or choose another model."}
	case http.StatusRequestTimeout, http.StatusGatewayTimeout:
		return publicErrorClass{"timeout_error", "request_timeout", "DEADLINE_EXCEEDED", "The model timed out. Try again with a shorter request."}
	case http.StatusConflict:
		return publicErrorClass{"conflict_error", "conflict", "ABORTED", "The request conflicts with an active operation. Wait for it to finish and try again."}
	case http.StatusRequestEntityTooLarge:
		return publicErrorClass{"request_too_large", "context_length_exceeded", "INVALID_ARGUMENT", "The request is too large. Shorten the input and try again."}
	case http.StatusTooManyRequests:
		return publicErrorClass{"rate_limit_error", "rate_limit_exceeded", "RESOURCE_EXHAUSTED", "The model is rate limited. Try again later or choose another model."}
	case http.StatusServiceUnavailable, 529:
		return publicErrorClass{"overloaded_error", "service_unavailable", "UNAVAILABLE", "The model is temporarily unavailable. Try again later or choose another model."}
	case http.StatusBadGateway:
		return publicErrorClass{"server_error", "bad_gateway", "UNAVAILABLE", "The model did not return a usable response. Please try again."}
	}
	if status >= 500 {
		return publicErrorClass{"server_error", "internal_server_error", "INTERNAL", "The model could not complete this request. Please try again."}
	}
	return publicErrorClass{"invalid_request_error", "invalid_request_error", "INVALID_ARGUMENT", "Check the model, input and request options, then try again."}
}

func publicErrorFor(status, retry int, route, code string) map[string]any {
	c := classifyError(status)
	// Only the guarded WebSocket refusal path may ask for a resubmission.
	if message := specificFailure(status, code); route == "responses" && message != "" && code != missingPrevious {
		c.code, c.message = code, message
		if status < 500 || code == "upstream_websocket_not_sent" {
			c.kind = "invalid_request_error"
		}
	}
	if status == http.StatusServiceUnavailable && code == poolStarting {
		c.code, c.message = poolStarting, "The gateway is waiting for its initial account check. Try again shortly."
	} else if retry > 0 {
		c.message = fmt.Sprintf("The model is temporarily unavailable. Retry after %ds.", retry)
		if claudeRoute(route) {
			// Older clients parse seconds, newer clients parse a Go duration.
			c.message = fmt.Sprintf("The model is cooling down. The cooldown will reset after %ds (retry after %s).", retry, time.Duration(retry)*time.Second)
		}
	}
	detail := map[string]any{"message": c.message}
	switch {
	case claudeRoute(route):
		if c.kind == "server_error" {
			c.kind = "api_error"
		}
		detail["type"] = c.kind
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
