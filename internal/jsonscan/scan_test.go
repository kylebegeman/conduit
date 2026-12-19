package jsonscan

import (
	"encoding/json"
	"strings"
	"testing"
)

// Valid checks one complete JSON document, including the trailing bytes.
func valid(b []byte) bool {
	_, end, ok, deep := Value(b, 0, 0)
	if deep {
		return json.Valid(b)
	}
	if !ok {
		return false
	}
	return SkipSpace(b, end) == len(b)
}

func TestValueParity(t *testing.T) {
	cases := []string{
		``, ` `, `{}`, `[]`, `null`, `true`, `false`, `0`, `-0`, `123`, `-123`, `0.0`, `1.23e4`, `1.23E-4`, `1e+0`,
		`"hello"`, `"esc\"\\\/\b\f\n\r\t\u0041\u00ff\uABCD"`, `"utf8: café 🚀"`,
		`"0123456789abcdef0123456789abcdef"`,
		string([]byte{'"', 0x80, 0xff, 'a', 'b', 'c', 'd', 'e', 'f', '"'}), // raw high bytes accepted by encoding/json.Valid
		string([]byte{'"', 'a', 'b', 'c', 'd', 'e', 'f', 'g', 0x00, '"'}),
		string([]byte{'"', 'a', 'b', 'c', 'd', 'e', 'f', 'g', 0x1f, '"'}),
		string([]byte{'"', '\n', '"'}),
		`"unterminated`, `"bad\x20"`, `"bad\u123"`, `"bad\u123g"`, `"bad\"`,
		`01`, `-01`, `+1`, `.5`, `1.`, `1e`, `1e+`, `1e-`, `-`, `--1`, `NaN`, `Infinity`,
		`tru`, `truex`, `fals`, `nul`, `NULL`, `True`,
		`{"a":1,}`, `[1,]`, `{,}`, `[,]`, `{"a"}`, `{"a":}`, `{1:2}`, `{"a":1 "b":2}`, `[1 2]`,
		`{} trailing`, `{"a":1}{}`, `{"a":[1,2,{"b":[true,false,null,-0.5e+2,"str\"\\"]}]}`,
		strings.Repeat("[", 300) + strings.Repeat("]", 300),
		strings.Repeat("[", 300) + "1," + strings.Repeat("]", 300),
		strings.Repeat(`{"a":`, 300) + `1` + strings.Repeat(`}`, 300),
	}
	for i, tc := range cases {
		raw := []byte(tc)
		if got, want := valid(raw), json.Valid(raw); got != want {
			t.Errorf("case %d (%q): valid=%v, json.Valid=%v", i, tc, got, want)
		}
	}
	// Exhaustively test every byte 0x00..0xff at every lane position 0..7 inside an 8-byte SWAR word.
	var buf [18]byte
	for pos := 0; pos < 8; pos++ {
		for b := 0; b < 256; b++ {
			buf[0] = '"'
			for k := 1; k <= 16; k++ {
				buf[k] = 'a'
			}
			buf[1+pos] = byte(b)
			buf[17] = '"'
			raw := buf[:]
			if got, want := valid(raw), json.Valid(raw); got != want {
				t.Fatalf("pos=%d byte=0x%02x: valid=%v, json.Valid=%v", pos, b, got, want)
			}
		}
	}
}

func TestWalkObjectSpansAndFallback(t *testing.T) {
	for _, tc := range []struct {
		input           string
		valid, fallback bool
	}{
		{` { "a": [ 1, "text" ], "b":true } `, true, false},
		{`{"a": 1, "a":2}`, true, false},
		{`{"a": 1, "b":}`, false, false},
		{`{"a": 1,}`, false, false},
		{`{"a":1} []`, false, false},
		{`{"a": 1, "\u0061":2}`, false, true},
		{`{"a":` + strings.Repeat("[", 300) + strings.Repeat("]", 300) + "}", false, true},
	} {
		keys := ""
		ok, fb, closeIdx := WalkObject([]byte(tc.input), func(key []byte, i, j int) {
			keys += string(key)
			if !json.Valid([]byte(tc.input[i:j])) {
				t.Fatal("invalid value span")
			}
		})
		if ok != tc.valid || fb != tc.fallback {
			t.Errorf("ok=%v fallback=%v for %q", ok, fb, tc.input)
		}
		if ok && (tc.input[closeIdx] != '}' || (keys != "aa" && keys != "ab")) {
			t.Error("lost closing brace or a member")
		}
	}
}

func TestValidDocument(t *testing.T) {
	nested := func(n int) string { return strings.Repeat("[", n) + "1" + strings.Repeat("]", n) }
	for _, tc := range []struct {
		raw string
		ok  bool
	}{
		{`[{"value":1},{"value":2}]`, true},
		{`{"outer":{"value":1},"value":2}`, true},
		{nested(32), true},
		{nested(33), false},
		{`{"limits":{"requests":1,"reque\u017fts":0}}`, false},
		{`{"key":1,"\u212Aey":2}`, false},
		{`{"a":1}{}`, false},
		{`null`, false},
		{"[\"\xff\"]", false},
	} {
		if ValidDocument([]byte(tc.raw)) != tc.ok {
			t.Errorf("unexpected validation for %q", tc.raw)
		}
	}
}

func TestWalkArrayAt(t *testing.T) {
	for _, raw := range []string{"[]", "[ ]", "[1, true, null, {}, [2]]", "[", "[1", "[1 ", "[,]", "[1,]", "[{},,2]", "[1 2]", "[{]"} {
		b := []byte("prefix" + raw + " tail")
		end, ok, deep := WalkArrayAt(b, len("prefix"), 2, func(b []byte, pos, depth int) (int, bool, bool) {
			if depth != 3 {
				t.Fatalf("element depth %d", depth)
			}
			_, end, ok, deep := Value(b, pos, depth)
			return end, ok, deep
		})
		if deep || ok != json.Valid([]byte(raw)) || (ok && string(b[end:]) != " tail") {
			t.Errorf("%q: end=%d ok=%v deep=%v", raw, end, ok, deep)
		}
	}
	if _, ok, deep := WalkArrayAt([]byte("[[]]"), 0, maxFastValidDepth-1, nil); ok || !deep {
		t.Error("nested array did not request fallback")
	}
}
