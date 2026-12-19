package proxy

import (
	"bufio"
	"bytes"
	"encoding/binary"
	"encoding/json"
	"io"
	"strconv"
	"sync"

	"github.com/kylebegeman/conduit/internal/jsonscan"
	"github.com/kylebegeman/conduit/internal/telemetry"
)

// Bound a whole event, including all its data lines. An oversized event
// aborts the stream before any of that event has reached the client.
const (
	maxSafeEventBytes = 32 << 20
	safeScanBufSize   = 16 << 10
)

var (
	utf8BOM         = []byte("\xef\xbb\xbf")
	safeScanBufPool = sync.Pool{
		New: func() any {
			b := make([]byte, safeScanBufSize)
			return &b
		},
	}
)

type safeStreamReader struct {
	scanner           *bufio.Scanner
	bufPtr            *[]byte
	route             string
	passthrough       bool
	done              bool
	err               error
	offset, lineStart int
	pending           []byte
	result            eventResult
	usage             *telemetry.TokenUsage
	observedTier      *string
}

// Read on demand so a caller that stops copying can close src directly.
// No background reader owns the body or can outlive the request.
func safeEventStream(src io.Reader, route string) *safeStreamReader {
	bp := safeScanBufPool.Get().(*[]byte)
	r := &safeStreamReader{
		scanner: bufio.NewScanner(src),
		bufPtr:  bp,
		route:   route,
	}
	r.scanner.Buffer(*bp, maxSafeEventBytes)
	r.scanner.Split(r.scanEvent)
	return r
}

func (r *safeStreamReader) release() {
	r.done = true
	r.scanner = nil
	r.pending = nil
	if bp := r.bufPtr; bp != nil {
		r.bufPtr = nil
		safeScanBufPool.Put(bp)
	}
}

func (r *safeStreamReader) Read(p []byte) (int, error) {
	if len(p) == 0 {
		return 0, nil
	}
	if err := r.nextFrame(); err != nil {
		return 0, err
	}
	n := copy(p, r.pending)
	r.pending = r.pending[n:]
	return n, nil
}

// nextFrame keeps the scanner buffer valid until the pending event is
// consumed, whether through Read or a direct write to the client.
func (r *safeStreamReader) nextFrame() error {
	for len(r.pending) == 0 {
		if r.done {
			if r.err != nil {
				return r.err
			}
			return io.EOF
		}
		if !r.scanner.Scan() {
			r.err = r.scanner.Err()
			r.release()
			if r.err != nil {
				return r.err
			}
			return io.EOF
		}
		// The wire may already be committed as 200 when an error arrives.
		var result eventResult
		r.pending, result = r.safeFrame(r.scanner.Bytes())
		if r.result.status == 0 && (result.status != 0 || result.complete) {
			r.result = result
		}
	}
	return nil
}

// indexLineBreak finds the earliest CR or LF in a single pass using SWAR.
func indexLineBreak(b []byte) int {
	const (
		lo = 0x0101010101010101
		hi = 0x8080808080808080
		lf = 0x0a0a0a0a0a0a0a0a
		cr = 0x0d0d0d0d0d0d0d0d
	)
	i := 0
	for ; i+8 <= len(b); i += 8 {
		w := binary.LittleEndian.Uint64(b[i:])
		x := w ^ lf
		y := w ^ cr
		if (((x-lo)&^x)|((y-lo)&^y))&hi != 0 {
			for j := i; j < i+8; j++ {
				if b[j] == '\n' || b[j] == '\r' {
					return j
				}
			}
		}
	}
	for ; i < len(b); i++ {
		if b[i] == '\n' || b[i] == '\r' {
			return i
		}
	}
	return -1
}

// Recognize LF, CRLF and bare CR. Resume at the last inspected byte when a
// long event is split over many reads, including a split inside CRLF.
func (r *safeStreamReader) scanEvent(data []byte, atEOF bool) (int, []byte, error) {
	for r.offset < len(data) {
		i := indexLineBreak(data[r.offset:])
		if i < 0 {
			r.offset = len(data)
			break
		}
		end := r.offset + i
		blank := end == r.lineStart
		if data[end] == '\r' {
			if end+1 == len(data) && !atEOF {
				r.offset = end
				return 0, nil, nil
			}
			if end+1 < len(data) && data[end+1] == '\n' {
				end++
			}
		}
		r.offset = end + 1
		r.lineStart = r.offset
		if blank {
			r.offset, r.lineStart = 0, 0
			return end + 1, data[:end+1], nil
		}
	}
	if atEOF && len(data) > 0 {
		r.offset, r.lineStart = 0, 0
		return len(data), data, nil
	}
	return 0, nil, nil
}

func isUint64Digits(b []byte) bool {
	if len(b) == 0 {
		return false
	}
	for _, c := range b {
		if c < '0' || c > '9' {
			return false
		}
	}
	if len(b) <= 19 {
		return true
	}
	_, err := strconv.ParseUint(string(b), 10, 64)
	return err == nil
}

// plainTextDelta recognizes only ordinary Responses text chunks. Unknown,
// escaped, nested or outcome fields always go through the full event decoder.
func plainTextDelta(data []byte, name string) bool {
	return plainTextDeltaBytes(data, []byte(name))
}

func plainTextDeltaBytes(data, name []byte) bool {
	const kind = "response.output_text.delta"
	if len(name) != 0 && string(name) != kind {
		return false
	}
	var typed, text, other bool
	ok, _, _ := jsonscan.WalkObject(data, func(key []byte, start, end int) {
		if other {
			return
		}
		value := data[start:end]
		switch string(key) {
		case "type":
			other = typed || string(value) != `"response.output_text.delta"`
			typed = true
		case "delta":
			other = text || value[0] != '"'
			text = true
		case "item_id", "obfuscation":
			other = value[0] != '"'
		case "output_index", "content_index", "sequence_number":
			other = !isUint64Digits(value)
		case "logprobs":
			other = string(value) != "[]"
		default:
			other = true
		}
	})
	return ok && typed && text && !other
}

func (r *safeStreamReader) inspect(data, name []byte) (eventResult, []byte) {
	if r.route == "responses" && plainTextDeltaBytes(data, name) {
		return eventResult{}, nil
	}
	var result eventResult
	var replacement []byte
	if r.passthrough {
		result = reportedFailureBytes(data, name)
	} else {
		result, replacement = sanitizeEvent(data, r.route, string(name))
	}
	if replacement != nil {
		data = replacement
	}
	if tier := telemetry.ExtractUsageAndServiceTier(data, r.usage, r.observedTier != nil); tier != "" && r.observedTier != nil {
		*r.observedTier = tier
	}
	return result, replacement
}

func (r *safeStreamReader) safeFrame(frame []byte) ([]byte, eventResult) {
	route := r.route
	// Gemini's stream handler writes a bare API error between SSE records.
	rest := frame
	if len(rest) >= len(utf8BOM) && rest[0] == utf8BOM[0] && rest[1] == utf8BOM[1] && rest[2] == utf8BOM[2] {
		rest = rest[len(utf8BOM):]
	}
	if route == "gemini" {
		if trimmed := bytes.TrimSpace(rest); len(trimmed) > 0 && trimmed[0] == '{' {
			result, replacement := r.inspect(rest, nil)
			if replacement != nil {
				return append(replacement, '\n', '\n'), result
			}
			return frame, result
		}
	}

	name, data, ok := frameDataBytes(rest)
	if !ok {
		return frame, eventResult{}
	}
	result, replacement := r.inspect(data, name)
	if replacement == nil {
		return frame, result
	}
	// Discard the entire original failure, including comments and IDs.
	var out []byte
	if len(name) != 0 || claudeRoute(route) || route == "responses" {
		out = append(out, "event: "...)
		out = append(out, result.kind...)
		out = append(out, '\n')
	}
	out = append(out, "data: "...)
	out = append(out, replacement...)
	return append(out, '\n', '\n'), result
}

// Parse a complete frame for both public SSE and Responses replay. A named
// failure still counts if a provider omits data or labels it as a success.
func frameData(rest []byte) (string, []byte, bool) {
	name, data, ok := frameDataBytes(rest)
	return string(name), data, ok
}

func frameDataBytes(rest []byte) (name, data []byte, ok bool) {
	hasData, unknown := false, false
	for len(rest) != 0 {
		line := rest
		if i := indexLineBreak(rest); i >= 0 {
			line = rest[:i]
			if rest[i] == '\r' && i+1 < len(rest) && rest[i+1] == '\n' {
				rest = rest[i+2:]
			} else {
				rest = rest[i+1:]
			}
		} else {
			rest = nil
		}
		if len(line) == 0 {
			continue
		}
		field := line
		var value []byte
		if colon := bytes.IndexByte(line, ':'); colon >= 0 {
			field = line[:colon]
			value = line[colon+1:]
			if len(value) > 0 && value[0] == ' ' {
				value = value[1:]
			}
		}
		switch string(field) {
		case "data":
			if !hasData {
				data, hasData = value[:len(value):len(value)], true
			} else {
				// Join without modifying the original frame on the success path.
				data = append(append(data, '\n'), value...)
			}
		case "event":
			name = bytes.TrimSpace(value)
		case "", "id", "retry":
			// Blank lines, heartbeats and SSE metadata.
		default:
			unknown = true
		}
	}

	return name, data, hasData || unknown || failureTypeBytes(name)
}

// External providers own their wire formats. Classify only explicit failures
// and leave both the payload and the usage counters intact.
func reportedFailure(data []byte, name string) eventResult {
	return reportedFailureBytes(data, []byte(name))
}

func reportedFailureBytes(data, name []byte) eventResult {
	if !failureTypeBytes(name) {
		trimmed := bytes.TrimSpace(data)
		if len(trimmed) == 0 || trimmed[0] != '{' {
			return eventResult{}
		}
		// Status can be numeric. Inspect just the outcome fields so a success
		// never needs a copy of the provider's message or output.
		var e struct {
			eventOutcome
			Response, Body eventOutcome
		}
		if json.Unmarshal(trimmed, &e) != nil {
			return eventResult{}
		}
		if !e.eventOutcome.failed() && !e.Response.failed() && !e.Body.failed() {
			return eventResult{}
		}
	}
	result, _ := sanitizeEvent(data, "", string(name))
	return result
}
