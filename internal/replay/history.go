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
	MaxBytes  = 128 << 20
	maxFields = 1024 // Top-level client fields.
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
	input, output       []byte // Contents of validated JSON arrays, without brackets.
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

	var prior, output []byte
	if incremental {
		if h.state != completed || previous != "" && previous != h.id {
			return nil, false, ErrUnavailable
		}
		prior, output = h.input, h.output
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
	body, input, err := request(fields, prior, output, delta)
	if err != nil {
		return nil, false, err
	}
	*h = History{state: pending, input: input, model: bytes.Clone(fields["model"]), instructions: bytes.Clone(fields["instructions"])}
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
	fields := make(map[string]json.RawMessage)
	var err error
	ok, fallback, _ := jsonscan.WalkObject(frame, func(key []byte, start, end int) {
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
	} else if !ok {
		return nil, errInvalid
	}
	return validateFields(fields)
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
	if raw := fields["input"]; raw != nil && raw[0] != '"' && !validItems(raw) {
		return nil, errInvalid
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
	if len(h.model)+len(h.instructions)+len(h.input)+len(r.Output)+len(r.ID) > MaxBytes {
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
func request(fields map[string]json.RawMessage, groups ...[]byte) (body, input []byte, err error) {
	var options bytes.Buffer
	enc := json.NewEncoder(&options)
	enc.SetEscapeHTML(false)
	if enc.Encode(fields) != nil {
		return nil, nil, errInvalid
	}
	// stream is always present, so the object has at least one member.
	head := bytes.TrimSuffix(options.Bytes(), []byte("}\n"))
	const start = `,"input":[`
	size := len(head) + len(start) + 2 // trailing ]}
	parts := groups[:0]
	for _, group := range groups {
		if len(group) != 0 {
			if len(parts) != 0 {
				size++ // separating comma
			}
			size += len(group)
			parts = append(parts, group)
		}
	}
	if size > MaxBytes {
		return nil, nil, errTooLarge
	}
	input = bytes.Join(parts, []byte(","))
	body = make([]byte, 0, size)
	body = append(body, head...)
	body = append(body, start...)
	body = append(body, input...)
	return append(body, ']', '}'), input, nil
}
