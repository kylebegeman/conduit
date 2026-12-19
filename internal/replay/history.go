// Package replay adapts large Responses WebSocket turns for streaming HTTP.
package replay

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"strings"
	"unicode/utf8"

	"github.com/kylebegeman/conduit/internal/jsonscan"
)

// Threshold is the inclusive size of a client frame that requires HTTP.
const Threshold = 16 << 20

const (
	// MaxBytes bounds client frames, reconstructed requests and retained history.
	MaxBytes         = 128 << 20
	maxFields        = 1024 // Top-level client fields.
	maxHistoryChunks = 64   // Caps per-turn chunk slice metadata on long histories.
)

var (
	errInvalid = errors.New("invalid Responses request")
	// ErrUnavailable means a valid continuation has no usable local parent.
	ErrUnavailable = errors.New("response history unavailable")
	errPending     = errors.New("previous response is still pending")
	errCompletion  = errors.New("invalid response completion")
	errTooLarge    = errors.New("response history too large")
)

type state uint8

const (
	initial state = iota
	native
	pending
	completed
)

// History belongs to one connection. Its zero value is ready to use. Call
// methods serially and discard or Reset the history if an HTTP turn fails.
type History struct {
	state               state
	id                  string
	model, instructions json.RawMessage
	chunks              [][]byte // Validated JSON array interiors (without brackets), never aliased.
	inputLen            int      // Exact byte length when chunks are joined with ','.
	output              []byte   // Validated output JSON array interior, without brackets.
}

// Reset releases the transcript and restores native WebSocket selection.
func (h *History) Reset() { *h = History{} }

// Prepare returns the original frame for native WebSocket delivery or a
// streaming POST /v1/responses body. Small native turns leave continuation
// IDs to the upstream socket after the first create. Switching to HTTP
// requires a self-contained create with a model and input. A generate:false
// prewarm may omit input, which defaults to an empty array.
//
// In HTTP mode a response.create without a previous_response_id (or with
// null) replaces the entire history, including model and instructions. A
// create with an ID and every response.append extend the last completed
// turn, inheriting omitted model and instructions. Any supplied ID must
// match that turn. HTTP mode lasts until Reset. For generate:false the
// caller supplies a synthetic completion with empty output via Complete.
func (h *History) Prepare(frame []byte) (payload []byte, useHTTP bool, err error) {
	return h.prepare(frame, false)
}

// PrepareReplacement accepts only a fresh create with explicit, nonempty
// input. The SDK otherwise defaults omitted input to an empty array.
func (h *History) PrepareReplacement(frame []byte) ([]byte, bool, error) {
	return h.prepare(frame, true)
}

func (h *History) prepare(frame []byte, replacement bool) (payload []byte, useHTTP bool, err error) {
	if h.state == pending {
		return nil, false, errPending
	}
	fields, err := decodeFrame(frame)
	if err != nil {
		return nil, false, err
	}
	var kind, previous string
	if json.Unmarshal(fields["type"], &kind) != nil || (kind != "response.create" && kind != "response.append") {
		return nil, false, errInvalid
	}
	if raw := fields["previous_response_id"]; raw != nil && string(raw) != "null" {
		if json.Unmarshal(raw, &previous) != nil || strings.TrimSpace(previous) == "" {
			return nil, false, errInvalid
		}
	}
	raw := fields["input"]
	if replacement && (kind != "response.create" || previous != "" || string(fields["generate"]) == "false" ||
		len(raw) < 2 || len(bytes.TrimSpace(raw[1:len(raw)-1])) == 0) {
		return nil, false, errInvalid
	}
	if raw == nil {
		if kind == "response.append" {
			return nil, false, errInvalid
		}
		if string(fields["generate"]) == "false" {
			raw = json.RawMessage("[]")
		}
	}

	incremental := kind == "response.append" || previous != ""
	if h.state != completed && len(frame) < Threshold {
		if incremental && h.state == initial {
			return nil, false, ErrUnavailable
		}
		h.state = native
		return frame, false, nil
	}
	if raw == nil {
		return nil, false, errInvalid
	}

	var priorChunks [][]byte
	var priorLen int
	var output []byte
	if incremental {
		if h.state != completed || previous != "" && previous != h.id {
			return nil, false, ErrUnavailable
		}
		priorChunks, priorLen, output = h.chunks, h.inputLen, h.output
		if fields["model"] == nil {
			fields["model"] = h.model
		}
		if fields["instructions"] == nil && h.instructions != nil {
			fields["instructions"] = h.instructions
		}
	}
	if fields["model"] == nil {
		return nil, false, errInvalid
	}

	delete(fields, "type")
	delete(fields, "generate")
	delete(fields, "previous_response_id")
	delete(fields, "input")
	fields["stream"] = json.RawMessage("true")
	var delta []byte
	if raw[0] == '"' {
		// String input is shorthand for a user message.
		delta = append(append([]byte(`{"role":"user","content":`), raw...), '}')
	} else {
		delta = bytes.TrimSpace(raw[1 : len(raw)-1])
	}
	body, nextChunks, nextLen, err := request(fields, priorChunks, priorLen, output, delta)
	if err != nil {
		return nil, false, err
	}
	*h = History{
		state:        pending,
		chunks:       nextChunks,
		inputLen:     nextLen,
		model:        bytes.Clone(fields["model"]),
		instructions: bytes.Clone(fields["instructions"]),
	}
	return body, true, nil
}

// decodeFrame rejects ambiguous routing fields and caps the number of map
// entries so that many tiny keys cannot amplify a bounded frame into a huge
// map. Nested content remains opaque.
func decodeFrame(frame []byte) (map[string]json.RawMessage, error) {
	if len(frame) > MaxBytes {
		return nil, errTooLarge
	}
	if !utf8.Valid(frame) {
		return nil, errInvalid
	}

	// Borrow the frame until Prepare returns. Never retain slices of a
	// large input for the small options inherited by later turns.
	fields := make(map[string]json.RawMessage, 8)
	var err error
	var inputChecked, inputInvalid bool
	ok, fallback, _ := jsonscan.WalkObjectWithValue(frame, func(key []byte, pos int) (start, end int, vOk, vDeep, handled bool) {
		if string(key) != "input" || pos >= len(frame) || frame[pos] != '[' {
			return 0, 0, false, false, false
		}
		end, vOk, vDeep, nonObj := scanObjectArray(frame, pos)
		if vOk {
			inputChecked = true
			if nonObj {
				inputInvalid = true
			}
		}
		return pos, end, vOk, vDeep, true
	}, func(key []byte, start, end int) {
		if err != nil {
			return
		}
		if len(fields) >= maxFields {
			err = errTooLarge
			return
		}
		if fields[string(key)] != nil {
			err = errInvalid
			return
		}
		fields[string(key)] = frame[start:end:end]
	})
	if err != nil {
		return nil, err
	}
	if fallback {
		fields, err = decodeFields(frame)
		if err != nil {
			return nil, err
		}
		return validateFields(fields)
	}
	if !ok {
		return nil, errInvalid
	}
	return validateFieldsChecked(fields, inputChecked, inputInvalid)
}

// scanObjectArray validates a JSON array starting at b[i] == '[' and reports
// whether any element is not a JSON object.
func scanObjectArray(b []byte, i int) (end int, ok, deep, nonObject bool) {
	n := len(b)
	i = jsonscan.SkipSpace(b, i+1)
	if i >= n {
		return 0, false, false, false
	}
	if b[i] == ']' {
		return i + 1, true, false, false
	}
	for {
		if i >= n {
			return 0, false, false, false
		}
		if b[i] != '{' {
			nonObject = true
		}
		_, vEnd, vOk, vDeep := jsonscan.Value(b, i, 2)
		if !vOk {
			return 0, false, vDeep, nonObject
		}
		i = jsonscan.SkipSpace(b, vEnd)
		if i >= n {
			return 0, false, false, false
		}
		if b[i] == ',' {
			i = jsonscan.SkipSpace(b, i+1)
			continue
		}
		if b[i] == ']' {
			return i + 1, true, false, nonObject
		}
		return 0, false, false, false
	}
}

// Escaped keys must be compared after decoding. The standard decoder
// also handles nesting beyond the fast scanner's recursion bound.
func decodeFields(frame []byte) (map[string]json.RawMessage, error) {
	dec := json.NewDecoder(bytes.NewReader(frame))
	if token, err := dec.Token(); err != nil || token != json.Delim('{') {
		return nil, errInvalid
	}
	fields := make(map[string]json.RawMessage)
	for dec.More() {
		if len(fields) >= maxFields {
			return nil, errTooLarge
		}
		token, err := dec.Token()
		key, ok := token.(string)
		if err != nil || !ok || fields[key] != nil {
			return nil, errInvalid
		}
		var value json.RawMessage
		if dec.Decode(&value) != nil {
			return nil, errInvalid
		}
		fields[key] = value
	}
	if token, err := dec.Token(); err != nil || token != json.Delim('}') {
		return nil, errInvalid
	}
	if _, err := dec.Token(); err != io.EOF {
		return nil, errInvalid
	}
	return fields, nil
}

func validateFields(fields map[string]json.RawMessage) (map[string]json.RawMessage, error) {
	return validateFieldsChecked(fields, false, false)
}

func validateFieldsChecked(fields map[string]json.RawMessage, inputChecked, inputInvalid bool) (map[string]json.RawMessage, error) {
	if raw := fields["model"]; raw != nil {
		var model string
		if json.Unmarshal(raw, &model) != nil || strings.TrimSpace(model) == "" {
			return nil, errInvalid
		}
	}
	if raw := fields["instructions"]; raw != nil && raw[0] != '"' && string(raw) != "null" {
		return nil, errInvalid
	}
	if raw := fields["generate"]; raw != nil && string(raw) != "false" && string(raw) != "true" {
		return nil, errInvalid
	}
	if raw := fields["input"]; raw != nil && raw[0] != '"' {
		if inputChecked {
			if inputInvalid {
				return nil, errInvalid
			}
		} else if !validItems(raw) {
			return nil, errInvalid
		}
	}
	return fields, nil
}

// Complete records only a successful response.completed event for a pending
// HTTP turn. Native WebSocket events are ignored and never retained.
func (h *History) Complete(event []byte) error {
	if h.state == initial || h.state == native {
		return nil
	}
	if h.state != pending {
		return errCompletion
	}
	if len(event) > MaxBytes {
		return errTooLarge
	}
	var e struct {
		Type     string `json:"type"`
		Response struct {
			ID     string          `json:"id"`
			Status string          `json:"status"`
			Error  json.RawMessage `json:"error"`
			Output json.RawMessage `json:"output"`
		} `json:"response"`
	}
	if !utf8.Valid(event) || json.Unmarshal(event, &e) != nil || e.Type != "response.completed" {
		return errCompletion
	}
	r := e.Response
	if strings.TrimSpace(r.ID) == "" || (r.Status != "" && r.Status != "completed") ||
		(r.Error != nil && string(r.Error) != "null") || !validItems(r.Output) {
		return errCompletion
	}
	if len(h.model)+len(h.instructions)+h.inputLen+len(r.Output)+len(r.ID) > MaxBytes {
		return errTooLarge
	}
	h.id = r.ID
	h.output = bytes.TrimSpace(r.Output[1 : len(r.Output)-1])
	h.state = completed
	return nil
}

// Check item shapes without allocating a slice of raw messages or decoding
// tool arguments, reasoning items or provider-specific fields.
type item struct{}

func (item) UnmarshalJSON(raw []byte) error {
	if raw[0] != '{' {
		return errInvalid
	}
	return nil
}

func validItems(raw []byte) bool {
	// Both callers already validated JSON syntax, so only the element
	// shapes need checking. Skip each opaque object without decoding it.
	if len(raw) < 2 || raw[0] != '[' || raw[len(raw)-1] != ']' {
		return false
	}
	for i := jsonscan.SkipSpace(raw, 1); i < len(raw)-1; {
		if raw[i] != '{' {
			return false
		}
		_, end, ok, deep := jsonscan.Value(raw, i, 1)
		if deep {
			var items []item
			return json.Unmarshal(raw, &items) == nil
		}
		if !ok {
			return false
		}
		i = jsonscan.SkipSpace(raw, end)
		if i == len(raw)-1 {
			return true
		}
		if i >= len(raw) || raw[i] != ',' {
			return false
		}
		i = jsonscan.SkipSpace(raw, i+1)
		if i == len(raw)-1 {
			return false
		}
	}
	return true
}

// request joins array interiors directly, keeping the original JSON numbers
// and opaque item contents intact. The returned payload and history never alias.
func request(fields map[string]json.RawMessage, priorChunks [][]byte, priorLen int, added ...[]byte) (body []byte, chunks [][]byte, inputLen int, err error) {
	var options bytes.Buffer
	enc := json.NewEncoder(&options)
	enc.SetEscapeHTML(false)
	if enc.Encode(fields) != nil {
		return nil, nil, 0, errInvalid
	}
	// stream is always present, so the object has at least one member.
	head := bytes.TrimSuffix(options.Bytes(), []byte("}\n"))
	const start = `,"input":[`
	inputLen = priorLen
	extraCount := 0
	for _, group := range added {
		if len(group) == 0 {
			continue
		}
		if inputLen != 0 {
			inputLen++ // separating comma
		}
		inputLen += len(group)
		extraCount++
	}
	size := len(head) + len(start) + inputLen + 2 // trailing ]}
	if size > MaxBytes {
		return nil, nil, 0, errTooLarge
	}
	body = make([]byte, 0, size)
	body = append(body, head...)
	body = append(body, start...)
	wrote := false
	for _, chunk := range priorChunks {
		if wrote {
			body = append(body, ',')
		}
		wrote = true
		body = append(body, chunk...)
	}
	chunks = priorChunks
	if extraCount > 0 {
		// Copy the slice header if growing so a caller never aliases prior state.
		next := make([][]byte, len(priorChunks), len(priorChunks)+extraCount)
		copy(next, priorChunks)
		for _, group := range added {
			if len(group) == 0 {
				continue
			}
			if wrote {
				body = append(body, ',')
			}
			wrote = true
			body = append(body, group...)
			next = append(next, bytes.Clone(group))
		}
		chunks = compactChunks(next)
	}
	return append(body, ']', '}'), chunks, inputLen, nil
}

// compactChunks keeps retained chunk metadata bounded on long connections by
// merging the smallest adjacent pair while preserving order, exact joined
// byte length, and non-aliasing.
func compactChunks(chunks [][]byte) [][]byte {
	for len(chunks) > maxHistoryChunks {
		best := 0
		bestLen := len(chunks[0]) + len(chunks[1])
		for i := 1; i+1 < len(chunks); i++ {
			if n := len(chunks[i]) + len(chunks[i+1]); n < bestLen {
				best = i
				bestLen = n
			}
		}
		merged := make([]byte, 0, bestLen+1)
		merged = append(merged, chunks[best]...)
		merged = append(merged, ',')
		merged = append(merged, chunks[best+1]...)
		chunks[best] = merged
		copy(chunks[best+1:], chunks[best+2:])
		chunks[len(chunks)-1] = nil
		chunks = chunks[:len(chunks)-1]
	}
	return chunks
}
