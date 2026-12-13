package proxy

import (
	"encoding/json"
	"errors"
	"strings"
)

var errGeminiBody = errors.New("invalid Gemini generation settings")

// Gemini accepts both protobuf and JSON spellings. Normalize them to one
// bounded value so a second spelling cannot override the client's cap.
func geminiBody(body []byte, cap int, countOnly bool) ([]byte, error) {
	var fields map[string]json.RawMessage
	if json.Unmarshal(body, &fields) != nil || fields == nil {
		return nil, errGeminiBody
	}
	for k := range fields {
		switch strings.ToLower(k) {
		case "model", "provider", "providers", "model_provider", "fallbacks", "fallback_models":
			return nil, errGeminiBody
		}
	}
	if cap > 0 && !countOnly {
		var gen map[string]json.RawMessage
		raw, err := takeGeminiField(fields, "generationConfig", "generation_config")
		if err != nil || (raw != nil && json.Unmarshal(raw, &gen) != nil) {
			return nil, errGeminiBody
		}
		if gen == nil {
			gen = make(map[string]json.RawMessage)
		}
		limit, err := takeGeminiField(gen, "maxOutputTokens", "max_output_tokens")
		if err != nil {
			return nil, err
		}
		var n int
		if json.Unmarshal(limit, &n) != nil || n <= 0 || n > cap {
			n = cap
		}
		gen["maxOutputTokens"], _ = json.Marshal(n)
		fields["generationConfig"], _ = json.Marshal(gen)
	}
	return json.Marshal(fields)
}

func takeGeminiField(fields map[string]json.RawMessage, camel, snake string) (json.RawMessage, error) {
	var raw json.RawMessage
	for k, v := range fields {
		if strings.EqualFold(k, camel) || strings.EqualFold(k, snake) {
			if raw != nil || (k != camel && k != snake) {
				return nil, errGeminiBody
			}
			raw = v
			delete(fields, k)
		}
	}
	return raw, nil
}
