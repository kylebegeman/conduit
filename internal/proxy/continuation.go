package proxy

import (
	"encoding/json"

	"github.com/kylebegeman/conduit/internal/jsonscan"
)

// A Responses client owns its transcript. A positive refusal lets it replace
// the turn with full input. Never synthesize this signal from a disconnect,
// message text, an ordinary 400 or a turn that has already begun streaming.
func continuationError(status int, sequence *uint64, confirmed bool) []byte {
	detail := map[string]string{"type": "invalid_request_error"}
	if confirmed {
		detail["code"], detail["param"] = missingPrevious, "previous_response_id"
		detail["message"] = specificFailure(status, missingPrevious)
	} else {
		// Even a failed event with an unknown code may cause clients to retry.
		// An ambiguous outcome must not carry a retry instruction.
		status = 400
		detail["code"] = "invalid_request_error"
		detail["message"] = "The continuation failed. Check for completed work before starting another turn."
	}
	out := map[string]any{"type": "error", "status": status, "error": detail}
	if sequence != nil {
		out["sequence_number"] = *sequence
	}
	b, _ := json.Marshal(out)
	return b
}

// Parse only the small set of unambiguous refusal envelopes. Unknown fields
// (including usage, output and response IDs), duplicates and mixed statuses
// make the frame ineligible. This only runs for a classified missing parent.
func confirmedMissingPrevious(data []byte) bool {
	if len(data) > 64<<10 {
		return false
	}
	top := refusalFields(data, "type", "status", "status_code", "error", "sequence_number", "headers", "response", "event_id")
	if top == nil || top["status"] != nil && top["status_code"] != nil {
		return false
	}
	for _, key := range []string{"status", "status_code"} {
		if raw := top[key]; raw != nil {
			switch eventValue(raw) {
			case "400", "404", "409", "422":
			default:
				return false
			}
		}
	}
	raw := top["error"]
	switch eventValue(top["type"]) {
	case "error", "response.error":
		if top["response"] != nil {
			return false
		}
	case "response.failed":
		resp := refusalFields(top["response"], "status", "error")
		if raw != nil || eventValue(resp["status"]) != "failed" {
			return false
		}
		raw = resp["error"]
	default:
		return false
	}
	detail := refusalFields(raw, "code", "type", "param", "message", "event_id")
	if eventValue(detail["code"]) != missingPrevious {
		return false
	}
	if kind := eventValue(detail["type"]); kind != "" && kind != "invalid_request_error" {
		return false
	}
	param := eventValue(detail["param"])
	return param == "" || param == "null" || param == "previous_response_id"
}

func refusalFields(data []byte, allowed ...string) map[string]json.RawMessage {
	fields := make(map[string]json.RawMessage, len(allowed))
	valid := true
	ok, fallback, _ := jsonscan.WalkObject(data, func(key []byte, start, end int) {
		for _, name := range allowed {
			if string(key) == name && fields[name] == nil {
				fields[name] = data[start:end]
				return
			}
		}
		valid = false
	})
	if !ok || fallback || !valid {
		return nil
	}
	return fields
}
