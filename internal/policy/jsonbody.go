package policy

import (
	"bytes"
	"encoding/binary"
	"encoding/json"
	"slices"
	"strconv"
	"strings"

	"github.com/kylebegeman/conduit/internal/jsonscan"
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

// hasZeroByte reports whether any of the 8 bytes in x is 0x00.
func hasZeroByte(x uint64) bool {
	return ((x - 0x0101010101010101) &^ x & 0x8080808080808080) != 0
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
	i = jsonscan.SkipSpace(b, i)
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
	i := jsonscan.SkipSpace(b, 0)
	if i >= len(b) || b[i] != '{' {
		return false, false, -1
	}
	i = jsonscan.SkipSpace(b, i+1)
	if i >= len(b) {
		return false, false, -1
	}
	if b[i] == '}' {
		closeIdx = i
		i = jsonscan.SkipSpace(b, i+1)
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
		i = jsonscan.SkipSpace(b, keyEnd)
		if i >= len(b) || b[i] != ':' {
			return false, false, -1
		}
		valStart, valEnd, vOk := scanValue(b, i+1)
		if !vOk {
			return false, false, -1
		}
		fn(key, valStart, valEnd)
		i = jsonscan.SkipSpace(b, valEnd)
		if i >= len(b) {
			return false, false, -1
		}
		switch b[i] {
		case ',':
			i = jsonscan.SkipSpace(b, i+1)
		case '}':
			closeIdx = i
			i = jsonscan.SkipSpace(b, i+1)
			return i == len(b), false, closeIdx
		default:
			return false, false, -1
		}
	}
}

type jsonMember struct {
	kStart, kEnd int // span excluding surrounding quotes when keyLit == ""
	vStart, vEnd int
	order        int
	keyLit       string // set only for synthetically inserted top-level keys
	overrideVal  []byte // when non-nil, emitted verbatim instead of raw[vStart:vEnd]
}

func memberKeyBytes(raw []byte, m *jsonMember) []byte {
	if m.keyLit != "" {
		return []byte(m.keyLit)
	}
	return raw[m.kStart:m.kEnd]
}

var needsCanonicalEscape = func() [256]uint8 {
	var t [256]uint8
	for i := 0; i < 0x20; i++ {
		t[i] = 1
	}
	for i := 0x80; i < 256; i++ {
		t[i] = 1
	}
	t['\\'] = 1
	t['<'] = 1
	t['>'] = 1
	t['&'] = 1
	return t
}()

func isSimpleCanonicalJSONString(inner []byte) bool {
	i := 0
	for ; i+8 <= len(inner); i += 8 {
		w := binary.LittleEndian.Uint64(inner[i:])
		// Reject any non-ASCII (>=0x80), control (<0x20), '\\', '<', '>', or '&'.
		if (w&0x8080808080808080) != 0 ||
			((w-0x2020202020202020)&0x8080808080808080) != 0 ||
			hasZeroByte(w^0x5c5c5c5c5c5c5c5c) ||
			hasZeroByte(w^0x3c3c3c3c3c3c3c3c) ||
			hasZeroByte(w^0x3e3e3e3e3e3e3e3e) ||
			hasZeroByte(w^0x2626262626262626) {
			return false
		}
	}
	for ; i < len(inner); i++ {
		if needsCanonicalEscape[inner[i]] != 0 {
			return false
		}
	}
	return true
}

func appendCanonicalJSONString(dst, rawToken []byte) ([]byte, bool) {
	if len(rawToken) >= 2 && rawToken[0] == '"' && rawToken[len(rawToken)-1] == '"' {
		if isSimpleCanonicalJSONString(rawToken[1 : len(rawToken)-1]) {
			return append(dst, rawToken...), true
		}
	}
	var s string
	if err := json.Unmarshal(rawToken, &s); err != nil {
		return nil, false
	}
	b, err := json.Marshal(s)
	if err != nil {
		return nil, false
	}
	return append(dst, b...), true
}

func sortMembers(raw []byte, members []jsonMember) {
	if len(members) <= 1 {
		return
	}
	if len(members) <= 12 {
		for i := 1; i < len(members); i++ {
			cur := members[i]
			curKey := memberKeyBytes(raw, &cur)
			j := i - 1
			for j >= 0 {
				cmp := bytes.Compare(memberKeyBytes(raw, &members[j]), curKey)
				if cmp < 0 || (cmp == 0 && members[j].order < cur.order) {
					break
				}
				members[j+1] = members[j]
				j--
			}
			members[j+1] = cur
		}
		return
	}
	slices.SortFunc(members, func(a, b jsonMember) int {
		if cmp := bytes.Compare(memberKeyBytes(raw, &a), memberKeyBytes(raw, &b)); cmp != 0 {
			return cmp
		}
		if a.order < b.order {
			return -1
		}
		if a.order > b.order {
			return 1
		}
		return 0
	})
}

// canonicalizeJSONValue recursively emits canonical compact JSON (sorted keys,
// keep-last duplicate deduplication, HTML-escaped strings, preserved numbers)
// directly from validated raw bytes without allocating map[string]any trees.
func canonicalizeJSONValue(dst, raw []byte, start, end, depth int) ([]byte, bool) {
	if depth > 512 {
		return nil, false
	}
	for start < end && (raw[start] == ' ' || raw[start] == '\t' || raw[start] == '\r' || raw[start] == '\n') {
		start++
	}
	for end > start && (raw[end-1] == ' ' || raw[end-1] == '\t' || raw[end-1] == '\r' || raw[end-1] == '\n') {
		end--
	}
	if start >= end {
		return nil, false
	}
	switch raw[start] {
	case '"':
		return appendCanonicalJSONString(dst, raw[start:end])
	case '[':
		dst = append(dst, '[')
		i := jsonscan.SkipSpace(raw, start+1)
		if i < end && raw[i] == ']' {
			return append(dst, ']'), true
		}
		first := true
		for i < end {
			vStart, vEnd, ok := scanValue(raw, i)
			if !ok || vEnd > end {
				return nil, false
			}
			if !first {
				dst = append(dst, ',')
			}
			first = false
			var okVal bool
			dst, okVal = canonicalizeJSONValue(dst, raw, vStart, vEnd, depth+1)
			if !okVal {
				return nil, false
			}
			i = jsonscan.SkipSpace(raw, vEnd)
			if i >= end {
				return nil, false
			}
			if raw[i] == ',' {
				i = jsonscan.SkipSpace(raw, i+1)
				continue
			}
			if raw[i] == ']' {
				return append(dst, ']'), true
			}
			return nil, false
		}
		return nil, false
	case '{':
		i := jsonscan.SkipSpace(raw, start+1)
		if i < end && raw[i] == '}' {
			return append(dst, '{', '}'), true
		}
		var stackMembers [8]jsonMember
		members := stackMembers[:0]
		order := 0
		for i < end {
			if raw[i] != '"' {
				return nil, false
			}
			kEnd, kOk := scanString(raw, i)
			if !kOk || kEnd > end {
				return nil, false
			}
			if bytes.IndexByte(raw[i+1:kEnd-1], '\\') >= 0 {
				return nil, false
			}
			j := jsonscan.SkipSpace(raw, kEnd)
			if j >= end || raw[j] != ':' {
				return nil, false
			}
			vStart, vEnd, vOk := scanValue(raw, j+1)
			if !vOk || vEnd > end {
				return nil, false
			}
			members = append(members, jsonMember{
				kStart: i + 1,
				kEnd:   kEnd - 1,
				vStart: vStart,
				vEnd:   vEnd,
				order:  order,
			})
			order++
			i = jsonscan.SkipSpace(raw, vEnd)
			if i >= end {
				return nil, false
			}
			if raw[i] == ',' {
				i = jsonscan.SkipSpace(raw, i+1)
				continue
			}
			if raw[i] == '}' {
				return emitCanonicalObject(dst, raw, members, depth+1)
			}
			return nil, false
		}
		return nil, false
	default:
		// Numbers (json.UseNumber preserves exact token), true, false, null.
		return append(dst, raw[start:end]...), true
	}
}

func emitCanonicalObject(dst, raw []byte, members []jsonMember, depth int) ([]byte, bool) {
	sortMembers(raw, members)
	dst = append(dst, '{')
	first := true
	for i := range members {
		// Duplicate keys: keep last occurrence (highest order), matching json.Unmarshal into map.
		if i+1 < len(members) && bytes.Equal(memberKeyBytes(raw, &members[i]), memberKeyBytes(raw, &members[i+1])) {
			continue
		}
		if !first {
			dst = append(dst, ',')
		}
		first = false
		m := &members[i]
		if m.keyLit != "" {
			dst = append(dst, '"')
			dst = append(dst, m.keyLit...)
			dst = append(dst, '"')
		} else {
			var okKey bool
			dst, okKey = appendCanonicalJSONString(dst, raw[m.kStart-1:m.kEnd+1])
			if !okKey {
				return nil, false
			}
		}
		dst = append(dst, ':')
		if m.overrideVal != nil {
			dst = append(dst, m.overrideVal...)
		} else {
			var okVal bool
			dst, okVal = canonicalizeJSONValue(dst, raw, m.vStart, m.vEnd, depth)
			if !okVal {
				return nil, false
			}
		}
	}
	return append(dst, '}'), true
}
