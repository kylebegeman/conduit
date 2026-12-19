// Package jsonscan validates JSON while locating values in an immutable input buffer.
package jsonscan

import (
	"bytes"
	"encoding/binary"
)

var strStopTable = func() [256]uint8 {
	var t [256]uint8
	for i := 0; i < 0x20; i++ {
		t[i] = 1
	}
	t['"'] = 1
	t['\\'] = 1
	return t
}()

var hexDigitTable = func() [256]uint8 {
	var t [256]uint8
	for c := '0'; c <= '9'; c++ {
		t[c] = 1
	}
	for c := 'a'; c <= 'f'; c++ {
		t[c] = 1
	}
	for c := 'A'; c <= 'F'; c++ {
		t[c] = 1
	}
	return t
}()

const maxFastValidDepth = 256

// String validates a JSON string per RFC 8259 starting at b[i] == '"'
// and returns the index immediately after the closing quote.
func String(b []byte, i int) (int, bool) {
	n := len(b)
	if i >= n || b[i] != '"' {
		return 0, false
	}
	i++ // skip opening '"'
	for i < n {
		// SWAR fast-skip: 8 bytes at a time when no byte is <0x20, '"', or '\\'.
		for i+8 <= n {
			w := binary.LittleEndian.Uint64(b[i:])
			xq := w ^ 0x2222222222222222
			xb := w ^ 0x5c5c5c5c5c5c5c5c
			if (((w-0x2020202020202020)&^w)|
				((xq-0x0101010101010101)&^xq)|
				((xb-0x0101010101010101)&^xb))&0x8080808080808080 != 0 {
				break
			}
			i += 8
		}
		for i < n && strStopTable[b[i]] == 0 {
			i++
		}
		if i >= n {
			return 0, false
		}
		c := b[i]
		if c == '"' {
			return i + 1, true
		}
		if c == '\\' {
			if i+1 >= n {
				return 0, false
			}
			switch b[i+1] {
			case '"', '\\', '/', 'b', 'f', 'n', 'r', 't':
				i += 2
			case 'u':
				if i+6 > n || (hexDigitTable[b[i+2]]&hexDigitTable[b[i+3]]&hexDigitTable[b[i+4]]&hexDigitTable[b[i+5]]) == 0 {
					return 0, false
				}
				i += 6
			default:
				return 0, false
			}
			continue
		}
		// Control byte < 0x20 is invalid inside a JSON string.
		return 0, false
	}
	return 0, false
}

func scanValidNumber(b []byte, i int) (int, bool) {
	n := len(b)
	if i < n && b[i] == '-' {
		i++
	}
	if i >= n {
		return 0, false
	}
	if b[i] == '0' {
		i++
	} else if b[i] >= '1' && b[i] <= '9' {
		i++
		for i < n && b[i] >= '0' && b[i] <= '9' {
			i++
		}
	} else {
		return 0, false
	}
	if i < n && b[i] == '.' {
		i++
		if i >= n || b[i] < '0' || b[i] > '9' {
			return 0, false
		}
		i++
		for i < n && b[i] >= '0' && b[i] <= '9' {
			i++
		}
	}
	if i < n && (b[i] == 'e' || b[i] == 'E') {
		i++
		if i < n && (b[i] == '+' || b[i] == '-') {
			i++
		}
		if i >= n || b[i] < '0' || b[i] > '9' {
			return 0, false
		}
		i++
		for i < n && b[i] >= '0' && b[i] <= '9' {
			i++
		}
	}
	return i, true
}

// Value strictly validates a single JSON value starting at/after b[i],
// matching encoding/json.Valid semantics. Returns deep=true when nesting exceeds
// maxFastValidDepth so callers can delegate to encoding/json.Valid.
func Value(b []byte, i, depth int) (start, end int, ok, deep bool) {
	i = SkipSpace(b, i)
	n := len(b)
	if i >= n {
		return 0, 0, false, false
	}
	start = i
	switch b[i] {
	case '"':
		end, ok = String(b, i)
		return start, end, ok, false
	case '{':
		if depth >= maxFastValidDepth {
			return 0, 0, false, true
		}
		i = SkipSpace(b, i+1)
		if i >= n {
			return 0, 0, false, false
		}
		if b[i] == '}' {
			return start, i + 1, true, false
		}
		for {
			if i >= n || b[i] != '"' {
				return 0, 0, false, false
			}
			kEnd, kOk := String(b, i)
			if !kOk {
				return 0, 0, false, false
			}
			i = SkipSpace(b, kEnd)
			if i >= n || b[i] != ':' {
				return 0, 0, false, false
			}
			_, vEnd, vOk, vDeep := Value(b, i+1, depth+1)
			if !vOk {
				return 0, 0, false, vDeep
			}
			i = SkipSpace(b, vEnd)
			if i >= n {
				return 0, 0, false, false
			}
			if b[i] == ',' {
				i = SkipSpace(b, i+1)
				continue
			}
			if b[i] == '}' {
				return start, i + 1, true, false
			}
			return 0, 0, false, false
		}
	case '[':
		if depth >= maxFastValidDepth {
			return 0, 0, false, true
		}
		i = SkipSpace(b, i+1)
		if i >= n {
			return 0, 0, false, false
		}
		if b[i] == ']' {
			return start, i + 1, true, false
		}
		for {
			_, vEnd, vOk, vDeep := Value(b, i, depth+1)
			if !vOk {
				return 0, 0, false, vDeep
			}
			i = SkipSpace(b, vEnd)
			if i >= n {
				return 0, 0, false, false
			}
			if b[i] == ',' {
				i = SkipSpace(b, i+1)
				continue
			}
			if b[i] == ']' {
				return start, i + 1, true, false
			}
			return 0, 0, false, false
		}
	case 't':
		if i+4 <= n && b[i+1] == 'r' && b[i+2] == 'u' && b[i+3] == 'e' {
			return start, i + 4, true, false
		}
		return 0, 0, false, false
	case 'f':
		if i+5 <= n && b[i+1] == 'a' && b[i+2] == 'l' && b[i+3] == 's' && b[i+4] == 'e' {
			return start, i + 5, true, false
		}
		return 0, 0, false, false
	case 'n':
		if i+4 <= n && b[i+1] == 'u' && b[i+2] == 'l' && b[i+3] == 'l' {
			return start, i + 4, true, false
		}
		return 0, 0, false, false
	case '-', '0', '1', '2', '3', '4', '5', '6', '7', '8', '9':
		end, ok = scanValidNumber(b, i)
		return start, end, ok, false
	default:
		return 0, 0, false, false
	}
}

// WalkObject visits unescaped top-level keys and their value spans.
// Use the spans only if ok is true. Escaped keys or deeply nested values
// require a fresh pass with encoding/json. No callback sees decoded text.
func WalkObject(b []byte, fn func(key []byte, valStart, valEnd int)) (ok, needFallback bool, closeIdx int) {
	return WalkObjectWithValue(b, nil, fn)
}

// WalkObjectWithValue is like WalkObject, allowing an optional scanValue hook
// to validate and inspect selected top-level values in the same pass. When
// scanValue returns handled=false (or is nil), Value(b, pos, 1) is used.
func WalkObjectWithValue(
	b []byte,
	scanValue func(key []byte, pos int) (start, end int, ok, deep, handled bool),
	fn func(key []byte, valStart, valEnd int),
) (ok, needFallback bool, closeIdx int) {
	i := SkipSpace(b, 0)
	if i >= len(b) || b[i] != '{' {
		return false, false, -1
	}
	i = SkipSpace(b, i+1)
	if i >= len(b) {
		return false, false, -1
	}
	if b[i] == '}' {
		closeIdx = i
		i = SkipSpace(b, i+1)
		return i == len(b), false, closeIdx
	}
	for {
		if i >= len(b) || b[i] != '"' {
			return false, false, -1
		}
		keyEnd, kOk := String(b, i)
		if !kOk {
			return false, false, -1
		}
		key := b[i+1 : keyEnd-1]
		if bytes.IndexByte(key, '\\') >= 0 {
			return false, true, -1
		}
		i = SkipSpace(b, keyEnd)
		if i >= len(b) || b[i] != ':' {
			return false, false, -1
		}
		vPos := SkipSpace(b, i+1)
		var valStart, valEnd int
		var vOk, vDeep, handled bool
		if scanValue != nil {
			valStart, valEnd, vOk, vDeep, handled = scanValue(key, vPos)
		}
		if !handled {
			valStart, valEnd, vOk, vDeep = Value(b, vPos, 1)
		}
		if vDeep {
			return false, true, -1
		}
		if !vOk {
			return false, false, -1
		}
		fn(key, valStart, valEnd)
		i = SkipSpace(b, valEnd)
		if i >= len(b) {
			return false, false, -1
		}
		switch b[i] {
		case ',':
			i = SkipSpace(b, i+1)
		case '}':
			closeIdx = i
			i = SkipSpace(b, i+1)
			return i == len(b), false, closeIdx
		default:
			return false, false, -1
		}
	}
}

// SkipSpace skips only the four JSON whitespace characters.
func SkipSpace(b []byte, i int) int {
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
