package jsonscan

import (
	"bytes"
	"encoding/json"
	"strings"
	"unicode/utf8"
)

// ValidDocument checks control and migration documents before decoding.
// Require one UTF-8 object or array, bounded nesting and unique field names.
// Compare decoded names so JSON escapes and case variants cannot silently
// replace an earlier budget, allowlist or destination.
func ValidDocument(b []byte) bool {
	if !utf8.Valid(b) || !json.Valid(b) {
		return false
	}
	dec := json.NewDecoder(bytes.NewReader(b))
	dec.UseNumber()
	var value func(int) bool
	value = func(depth int) bool {
		if depth > 32 {
			return false
		}
		token, err := dec.Token()
		if err != nil {
			return false
		}
		switch token {
		case json.Delim('{'):
			seen := make(map[string]bool)
			for dec.More() {
				t, err := dec.Token()
				k, ok := t.(string)
				// Fold both ways to include the non-ASCII aliases of K and S.
				key := strings.ToUpper(strings.ToLower(k))
				if err != nil || !ok || seen[key] || !value(depth+1) {
					return false
				}
				seen[key] = true
			}
		case json.Delim('['):
			for dec.More() {
				if !value(depth + 1) {
					return false
				}
			}
		default:
			return depth != 0
		}
		_, err = dec.Token()
		return err == nil
	}
	return value(0)
}
