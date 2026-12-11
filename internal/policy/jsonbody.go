package policy

import (
	"bytes"
	"encoding/json"
	"strconv"
	"strings"
)

// extractTopLevelModel extracts the top-level "model" string field from a JSON object
// without decoding nested arrays/objects (falling back to encoding/json on escapes).
func extractTopLevelModel(raw []byte) string {
	var modelRaw []byte
	ok, fb := walkTopLevelObject(raw, func(key, val []byte) {
		if string(key) == "model" {
			modelRaw = val
		}
	})
	if fb {
		var env struct {
			Model string `json:"model"`
		}
		_ = json.Unmarshal(raw, &env)
		return strings.TrimSpace(env.Model)
	}
	if !ok || len(modelRaw) < 2 || modelRaw[0] != '"' || modelRaw[len(modelRaw)-1] != '"' {
		return ""
	}
	inner := modelRaw[1 : len(modelRaw)-1]
	if bytes.IndexByte(inner, '\\') >= 0 {
		var s string
		if err := json.Unmarshal(modelRaw, &s); err != nil {
			return ""
		}
		return strings.TrimSpace(s)
	}
	return strings.TrimSpace(string(inner))
}

func asRawJSONInt(raw json.RawMessage) (int, bool) {
	b := bytes.TrimSpace(raw)
	if len(b) == 0 {
		return 0, false
	}
	// Fast integer path
	if b[0] == '-' || (b[0] >= '0' && b[0] <= '9') {
		if i, err := strconv.ParseInt(string(b), 10, 64); err == nil {
			return int(i), true
		}
		if f, err := strconv.ParseFloat(string(b), 64); err == nil {
			return int(f), true
		}
	}
	return 0, false
}

func decodeRawJSONString(raw json.RawMessage) string {
	b := bytes.TrimSpace(raw)
	if len(b) < 2 || b[0] != '"' || b[len(b)-1] != '"' {
		return ""
	}
	inner := b[1 : len(b)-1]
	if bytes.IndexByte(inner, '\\') >= 0 {
		var s string
		if err := json.Unmarshal(b, &s); err != nil {
			return ""
		}
		return s
	}
	return string(inner)
}

func skipWS(b []byte, i int) int {
	for i < len(b) {
		switch b[i] {
		case ' ', '\t', '\r', '\n':
			i++
		default:
			return i
		}
	}
	return i
}

func scanString(b []byte, i int) (int, bool) {
	i++
	for i < len(b) {
		off := bytes.IndexByte(b[i:], '"')
		if off < 0 {
			return 0, false
		}
		pos := i + off
		bs := 0
		for j := pos - 1; j >= i && b[j] == '\\'; j-- {
			bs++
		}
		if bs&1 == 0 {
			return pos + 1, true
		}
		i = pos + 1
	}
	return 0, false
}

func scanValue(b []byte, i int) (int, int, bool) {
	i = skipWS(b, i)
	if i >= len(b) {
		return 0, 0, false
	}
	start := i
	switch b[i] {
	case '"':
		end, ok := scanString(b, i)
		return start, end, ok
	case '{', '[':
		depth := 1
		i++
		for i < len(b) && depth > 0 {
			switch b[i] {
			case '"':
				end, ok := scanString(b, i)
				if !ok {
					return 0, 0, false
				}
				i = end
			case '{', '[':
				depth++
				i++
			case '}', ']':
				depth--
				i++
			default:
				i++
			}
		}
		if depth != 0 {
			return 0, 0, false
		}
		return start, i, true
	default:
		for i < len(b) {
			switch b[i] {
			case ',', '}', ']', ' ', '\t', '\r', '\n':
				if i == start {
					return 0, 0, false
				}
				return start, i, true
			default:
				i++
			}
		}
		return start, i, i > start
	}
}

func walkTopLevelObject(b []byte, fn func(key, val []byte)) (ok, needFallback bool) {
	ok, needFallback, _ = walkTopLevelObjectSpans(b, func(key []byte, valStart, valEnd int) {
		fn(key, b[valStart:valEnd])
	})
	return ok, needFallback
}

func walkTopLevelObjectSpans(b []byte, fn func(key []byte, valStart, valEnd int)) (ok, needFallback bool, closeIdx int) {
	i := skipWS(b, 0)
	if i >= len(b) || b[i] != '{' {
		return false, false, -1
	}
	i = skipWS(b, i+1)
	if i >= len(b) {
		return false, false, -1
	}
	if b[i] == '}' {
		closeIdx = i
		i = skipWS(b, i+1)
		return i == len(b), false, closeIdx
	}
	for {
		if i >= len(b) || b[i] != '"' {
			return false, false, -1
		}
		keyEnd, kOk := scanString(b, i)
		if !kOk {
			return false, false, -1
		}
		key := b[i+1 : keyEnd-1]
		if bytes.IndexByte(key, '\\') >= 0 {
			return false, true, -1
		}
		i = skipWS(b, keyEnd)
		if i >= len(b) || b[i] != ':' {
			return false, false, -1
		}
		valStart, valEnd, vOk := scanValue(b, i+1)
		if !vOk {
			return false, false, -1
		}
		fn(key, valStart, valEnd)
		i = skipWS(b, valEnd)
		if i >= len(b) {
			return false, false, -1
		}
		switch b[i] {
		case ',':
			i = skipWS(b, i+1)
		case '}':
			closeIdx = i
			i = skipWS(b, i+1)
			return i == len(b), false, closeIdx
		default:
			return false, false, -1
		}
	}
}
