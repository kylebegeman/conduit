package proxy

import (
	"fmt"
	"net/http"
	"strconv"
	"time"
)

// Only the status and a validated retry interval cross the engine's HTTP
// error boundary. The caller must invoke this before copying response headers.
func safeHTTPError(w http.ResponseWriter, status int, headers http.Header, route string) {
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
	body := map[string]any{"error": publicError(status, retry, route)}
	if claudeRoute(route) {
		body["type"] = "error"
	}
	writeJSON(w, status, body)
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

func publicError(status, retry int, route string) map[string]any {
	c := classifyError(status)
	if retry > 0 {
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
