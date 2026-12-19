package replay

import (
	"bytes"
	"encoding/json"
	"strconv"
	"strings"
	"testing"
)

// Padding exercises selection on the wire size before JSON normalization.
func padded(frame string, n int) []byte {
	b := bytes.Repeat([]byte(" "), n)
	copy(b, frame)
	return b
}

func prepareHTTP(t *testing.T, h *History, frame []byte) []byte {
	t.Helper()
	body, http, err := h.Prepare(frame)
	if err != nil || !http || !json.Valid(body) {
		t.Fatalf("expected HTTP JSON, got http=%v err=%v", http, err)
	}
	return body
}

func checkBody(t *testing.T, body []byte, want string) {
	t.Helper()
	var got, expected map[string]json.RawMessage
	if json.Unmarshal(body, &got) != nil || json.Unmarshal([]byte(want), &expected) != nil {
		t.Fatal("invalid JSON in request or fixture")
	}
	if len(got) != len(expected) {
		t.Fatalf("got %d fields, want %d", len(got), len(expected))
	}
	for key, value := range expected {
		if !bytes.Equal(got[key], value) {
			t.Errorf("unexpected value for %q", key)
		}
	}
}

func complete(t *testing.T, h *History, event []byte) {
	t.Helper()
	if err := h.Complete(event); err != nil {
		t.Fatal(err)
	}
}

const (
	create = `{"type":"response.create","model":"example","input":[{"role":"user","content":"one"}]}`
	done   = `{"type":"response.completed","response":{"id":"r1","output":[]}}`
)

func TestNativeAndThreshold(t *testing.T) {
	var h History
	original := padded(create, Threshold-1)
	nativeTurn := func(frame []byte) {
		t.Helper()
		payload, http, err := h.Prepare(frame)
		if err != nil || http || !bytes.Equal(frame, payload) {
			t.Fatalf("expected native pass-through, got http=%v err=%v", http, err)
		}
	}
	nativeTurn(original)
	complete(t, &h, []byte(done))
	const follow = `{"type":"response.create","previous_response_id":"r1","input":[]}`
	const add = `{"type":"response.append","input":[{}]}`
	nativeTurn([]byte(follow))
	nativeTurn([]byte(add))
	for _, frame := range []string{follow, add} {
		if body, _, err := h.Prepare(padded(frame, Threshold)); err != ErrUnavailable || body != nil {
			t.Fatalf("tried to switch with native-only history, err=%v", err)
		}
	}
	nativeTurn([]byte(create))
	checkBody(t, prepareHTTP(t, &h, padded(create, Threshold)),
		`{"model":"example","stream":true,"input":[{"role":"user","content":"one"}]}`)
	complete(t, &h, []byte(done))
	h.Reset()
	if _, _, err := h.Prepare([]byte(follow)); err != ErrUnavailable {
		t.Fatalf("reset retained prior history, err=%v", err)
	}
	nativeTurn([]byte(create))
}

func TestLargeTranscript(t *testing.T) {
	var h History
	const start = `{"type":"response.create","model":"example","input":[{"role":"user","content":"`
	frame := append([]byte(start), bytes.Repeat([]byte("a"), Threshold)...)
	frame = append(frame, `history-end"}]}`...)
	prepareHTTP(t, &h, frame)
	complete(t, &h, []byte(`{"type":"response.completed","response":{"id":"r1","output":[{"role":"assistant","content":"answer"}]}}`))
	body := prepareHTTP(t, &h, []byte(`{"type":"response.create","previous_response_id":"r1","input":"follow-up"}`))
	if len(body) < Threshold || !bytes.Contains(body, []byte(`history-end"},{"role":"assistant","content":"answer"},{"role":"user","content":"follow-up"}`)) {
		t.Fatal("lost large transcript or reordered turns")
	}
}

func TestReplayAndFullReset(t *testing.T) {
	var h History
	frame := padded(`{"type":"response.create","model":"example","instructions":"guide","input":[{"role":"user","content":"one"}],"generate":true,"stream":false,"metadata":{"type":"custom","n":9007199254740993}}`, Threshold)
	body := prepareHTTP(t, &h, frame)
	checkBody(t, body, `{"model":"example","instructions":"guide","input":[{"role":"user","content":"one"}],"stream":true,"metadata":{"type":"custom","n":9007199254740993}}`)
	const output = `{"type":"reasoning","encrypted_content":"a<&>"},{"type":"function_call","call_id":"call","arguments":"{}"}`
	event := []byte(`{"type":"response.completed","response":{"id":"r1","status":"completed","error":null,"output":[` + output + `]}}`)
	complete(t, &h, event)
	clear(frame)
	clear(body)
	clear(event)

	const delta = `{"type":"function_call_output","call_id":"call","output":"ok"}`
	body = prepareHTTP(t, &h, []byte(`{"type":"response.create","previous_response_id":"r1","input":[`+delta+`]}`))
	const items = `{"role":"user","content":"one"},` + output + `,` + delta
	checkBody(t, body, `{"model":"example","instructions":"guide","stream":true,"input":[`+items+`]}`)
	complete(t, &h, []byte(`{"type":"response.completed","response":{"id":"r2","output":[{"role":"assistant","content":"two"}]}}`))
	if _, _, err := h.Prepare([]byte(`{"type":"response.append","previous_response_id":"r1","input":[]}`)); err != ErrUnavailable {
		t.Fatalf("accepted stale ID, err=%v", err)
	}
	body = prepareHTTP(t, &h, []byte(`{"type":"response.append","model":"next","instructions":"new","input":"three"}`))
	const all = items + `,{"role":"assistant","content":"two"},{"role":"user","content":"three"}`
	checkBody(t, body, `{"model":"next","instructions":"new","stream":true,"input":[`+all+`]}`)
	complete(t, &h, []byte(done))
	body = prepareHTTP(t, &h, []byte(`{"type":"response.append","previous_response_id":"r1","input":[ ]}`))
	checkBody(t, body, `{"model":"next","instructions":"new","stream":true,"input":[`+all+`]}`)
	complete(t, &h, []byte(done))

	for _, reset := range []string{create, `{"type":"response.create","previous_response_id":null,"model":"example","input":[{"role":"user","content":"one"}]}`} {
		body = prepareHTTP(t, &h, []byte(reset))
		checkBody(t, body, `{"model":"example","stream":true,"input":[{"role":"user","content":"one"}]}`)
		complete(t, &h, []byte(done))
	}
}

func TestPrewarm(t *testing.T) {
	var h History
	body := prepareHTTP(t, &h, padded(`{"type":"response.create","model":"example","instructions":"guide","generate":false}`, Threshold))
	checkBody(t, body, `{"model":"example","instructions":"guide","input":[],"stream":true}`)
	complete(t, &h, []byte(done))
	body = prepareHTTP(t, &h, []byte(`{"type":"response.create","previous_response_id":"r1","generate":false,"input":"context"}`))
	checkBody(t, body, `{"model":"example","instructions":"guide","stream":true,"input":[{"role":"user","content":"context"}]}`)
	complete(t, &h, []byte(`{"type":"response.completed","response":{"id":"r2","output":[]}}`))
	body = prepareHTTP(t, &h, []byte(`{"type":"response.create","previous_response_id":"r2","input":"go"}`))
	checkBody(t, body, `{"model":"example","instructions":"guide","stream":true,"input":[{"role":"user","content":"context"},{"role":"user","content":"go"}]}`)
}

func TestRejectInvalidTurns(t *testing.T) {
	var h History
	if _, _, err := h.Prepare([]byte(`{"type":"response.append","input":[]}`)); err != ErrUnavailable {
		t.Fatalf("append without history, err=%v", err)
	}
	prepareHTTP(t, &h, padded(create, Threshold))
	if _, _, err := h.Prepare([]byte(create)); err != errPending {
		t.Fatalf("accepted overlapping turn, err=%v", err)
	}
	for _, event := range []string{
		`{`, `null`, `{"type":"response.failed","response":{"id":"r1","output":[]}}`,
		`{"type":"response.completed","response":{"id":"r1","status":"incomplete","output":[]}}`,
		`{"type":"response.completed","response":{"id":"r1","error":{"message":"sensitive"},"output":[]}}`,
		`{"type":"response.completed","response":{"id":"r1"}}`,
		`{"type":"response.completed","response":{"id":"r1","output":[null]}}`,
		`{"type":"response.completed","response":{"id":"r1","output":null}}`,
		`{"type":"response.completed","response":{"output":[]}}`,
	} {
		if err := h.Complete([]byte(event)); err == nil || strings.Contains(err.Error(), "sensitive") {
			t.Fatal("invalid completion accepted or data leaked")
		}
	}
	complete(t, &h, []byte(done))
	if err := h.Complete([]byte(done)); err == nil {
		t.Fatal("duplicate completion accepted")
	}
	for i, frame := range []string{
		`{`, `[]`, `null`, `{}`, create + `{}`, `{"type":"response.cancel"}`,
		`{"type":"response.create","model":"example","input":"` + "\xff" + `"}`,
		`{"type":"response.create","model":"example"}`,
		`{"type":"response.create","input":[]}`,
		`{"type":"response.create","previous_response_id":"sensitive","input":[]}`,
		`{"type":"response.append","previous_response_id":"sensitive","input":[]}`,
		`{"type":"response.append","previous_response_id":"sensitive","previous_response_\u0069d":"r1","input":[]}`,
		`{"type":"response.append","input":[],"input":[]}`,
		`{"type":"response.append","previous_response_id":1,"input":[]}`,
		`{"type":"response.append","previous_response_id":"","input":[]}`,
		`{"type":"response.append","model":null,"input":[]}`,
		`{"type":"response.append","instructions":5,"input":[]}`,
		`{"type":"response.append","generate":"false","input":[]}`,
		`{"type":"response.append"}`, `{"type":"response.append","input":{}}`,
		`{"type":"response.append","input":null}`, `{"type":"response.append","input":[1]}`,
	} {
		if body, _, err := h.Prepare([]byte(frame)); err == nil || body != nil || strings.Contains(err.Error(), "sensitive") {
			t.Fatalf("invalid frame %d accepted or data leaked", i)
		}
	}
	body := prepareHTTP(t, &h, []byte(`{"type":"response.append","input":[]}`))
	checkBody(t, body, `{"model":"example","stream":true,"input":[{"role":"user","content":"one"}]}`)
}

func TestBounds(t *testing.T) {
	var h History
	keys := []byte(`{"type":"response.create"`)
	for i := range maxFields {
		keys = append(keys, `,"`+strconv.Itoa(i)+`":0`...)
	}
	if _, _, err := h.Prepare(append(keys, '}')); err != errTooLarge {
		t.Fatalf("excessive field count, err=%v", err)
	}
	large := make([]byte, MaxBytes+1)
	if _, _, err := h.Prepare(large); err != errTooLarge {
		t.Fatalf("oversized frame, err=%v", err)
	}
	// Seed the retained byte count directly to avoid encoding multiple
	// large fixtures. Each individual part fits but their sum does not.
	h = History{state: pending, model: json.RawMessage(`"example"`), chunks: [][]byte{large[:MaxBytes-16]}, inputLen: MaxBytes - 16}
	if err := h.Complete(large); err != errTooLarge {
		t.Fatalf("oversized completion, err=%v", err)
	}
	if err := h.Complete([]byte(`{"type":"response.completed","response":{"id":"r1","output":[{"role":"assistant"}]}}`)); err != errTooLarge {
		t.Fatalf("oversized retained history, err=%v", err)
	}
	complete(t, &h, []byte(done))
	if body, _, err := h.Prepare([]byte(`{"type":"response.append","input":[]}`)); err != errTooLarge || body != nil {
		t.Fatalf("reconstructed request including envelope exceeded limit, err=%v", err)
	}
	prepareHTTP(t, &h, []byte(create))
}

func TestFrameDecoderParity(t *testing.T) {
	deep := strings.Repeat("[", 300) + "1" + strings.Repeat("]", 300)
	for _, f := range []string{
		`{"type":"response.create","model":"test","input":[ {} , {"text":"[,{}]"} ]}`,
		`{"type":"response.create","model":"test","inp\u0075t":[{}]}`,
		`{"model":"test","input":[{"nested":` + deep + `}]}`,
		`{"model":"test","input":[{"nested":` + deep + `},null]}`,
		`{"input":[{}],"inpu\u0074":[{}]}`,
		`{"input":[{},[]]}`, `{"input":[{},1]}`,
		`{"input":[{}],"input":[]}`, `{"input":[{},]}`,
		`{"input":[{},{"text":"{}"}]} trailing`,
	} {
		raw := []byte(f)
		got, err := decodeFrame(raw)
		want, refErr := decodeFields(raw)
		if refErr == nil {
			want, refErr = validateFields(want)
		}
		if err != refErr || len(got) != len(want) {
			t.Fatalf("frame parser disagrees with decoder: %v vs %v", err, refErr)
		}
		for k, v := range want {
			if !bytes.Equal(got[k], v) {
				t.Fatalf("value changed for %q", k)
			}
		}
	}
}

func TestReplacementRequiresFreshInput(t *testing.T) {
	var h History
	for _, frame := range []string{
		`{"type":"response.create","model":"example"}`,
		`{"type":"response.create","model":"example","input":[ ]}`,
		`{"type":"response.create","model":"example","input":""}`,
		`{"type":"response.create","model":"example","input":"x","generate":false}`,
		`{"type":"response.create","model":"example","input":"x","previous_response_id":"r1"}`,
		`{"type":"response.append","model":"example","input":[{}]}`,
	} {
		if _, _, err := h.PrepareReplacement([]byte(frame)); err == nil {
			t.Fatalf("accepted replacement %s", frame)
		}
	}
	if got, http, err := h.PrepareReplacement([]byte(create)); err != nil || http || string(got) != create {
		t.Fatalf("full replacement failed: %v", err)
	}
}

func TestChunkCompactionPreservesOrderAndNonAliasing(t *testing.T) {
	var h History
	seed := padded(`{"type":"response.create","model":"example","input":[{"role":"user","content":"turn-0"}]}`, Threshold)
	body := prepareHTTP(t, &h, seed)
	clear(seed)
	clear(body)

	want := []string{`{"role":"user","content":"turn-0"}`}
	// Exceed maxHistoryChunks by running more turns than the chunk cap.
	const turns = maxHistoryChunks + 16
	for i := 1; i <= turns; i++ {
		id := "r" + strconv.Itoa(i)
		outItem := `{"role":"assistant","content":"out-` + strconv.Itoa(i) + `"}`
		ev := []byte(`{"type":"response.completed","response":{"id":"` + id + `","output":[` + outItem + `]}}`)
		complete(t, &h, ev)
		clear(ev)
		want = append(want, outItem)

		inItem := `{"role":"user","content":"in-` + strconv.Itoa(i) + `"}`
		frame := []byte(`{"type":"response.create","previous_response_id":"` + id + `","input":[` + inItem + `]}`)
		body = prepareHTTP(t, &h, frame)
		clear(frame)
		want = append(want, inItem)

		if len(h.chunks) > maxHistoryChunks {
			t.Fatalf("turn %d: chunk count %d exceeded cap %d", i, len(h.chunks), maxHistoryChunks)
		}
		if i == turns {
			checkBody(t, body, `{"model":"example","stream":true,"input":[`+strings.Join(want, ",")+`]}`)
		}
		clear(body)
	}
}
