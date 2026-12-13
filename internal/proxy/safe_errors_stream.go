package proxy

import (
	"bufio"
	"bytes"
	"encoding/json"
	"io"
	"strconv"

	"github.com/kylebegeman/conduit/internal/jsonscan"
	"github.com/kylebegeman/conduit/internal/telemetry"
)

// Bound a whole event, including all its data lines. An oversized event
// aborts the stream before any of that event has reached the client.
const maxSafeEventBytes = 32 << 20

type safeStreamReader struct {
	scanner           *bufio.Scanner
	route             string
	passthrough       bool
	offset, lineStart int
	pending           []byte
	result            eventResult
	usage             *telemetry.TokenUsage
	observedTier      *string
}

// Read on demand so a caller that stops copying can close src directly.
// No background reader owns the body or can outlive the request.
func safeEventStream(src io.Reader, route string) *safeStreamReader {
	r := &safeStreamReader{scanner: bufio.NewScanner(src), route: route}
	r.scanner.Buffer(make([]byte, 16<<10), maxSafeEventBytes)
	r.scanner.Split(r.scanEvent)
	return r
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
		if !r.scanner.Scan() {
			if err := r.scanner.Err(); err != nil {
				return err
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

// Recognize LF, CRLF and bare CR. Resume at the last inspected byte when a
// long event is split over many reads, including a split inside CRLF.
func (r *safeStreamReader) scanEvent(data []byte, atEOF bool) (int, []byte, error) {
	for r.offset < len(data) {
		i := bytes.IndexAny(data[r.offset:], "\r\n")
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

// plainTextDelta recognizes only ordinary Responses text chunks. Unknown,
// escaped, nested or outcome fields always go through the full event decoder.
func plainTextDelta(data []byte, name string) bool {
	const kind = "response.output_text.delta"
	if name != "" && name != kind {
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
			_, err := strconv.ParseUint(string(value), 10, 64)
			other = err != nil
		case "logprobs":
			other = string(value) != "[]"
		default:
			other = true
		}
	})
	return ok && typed && text && !other
}

func (r *safeStreamReader) inspect(data []byte, name string) (eventResult, []byte) {
	if r.route == "responses" && plainTextDelta(data, name) {
		return eventResult{}, nil
	}
	var result eventResult
	var replacement []byte
	if r.passthrough {
		result = reportedFailure(data, name)
	} else {
		result, replacement = sanitizeEvent(data, r.route, name)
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
	rest := bytes.TrimPrefix(frame, []byte("\xef\xbb\xbf"))
	if route == "gemini" && bytes.HasPrefix(bytes.TrimSpace(rest), []byte("{")) {
		result, replacement := r.inspect(rest, "")
		if replacement != nil {
			return append(replacement, '\n', '\n'), result
		}
		return frame, result
	}

	name, data, ok := frameData(rest)
	if !ok {
		return frame, eventResult{}
	}
	result, replacement := r.inspect(data, name)
	if replacement == nil {
		return frame, result
	}
	// Discard the entire original failure, including comments and IDs.
	var out []byte
	if name != "" || claudeRoute(route) || route == "responses" {
		out = append(out, "event: "+result.kind+"\n"...)
	}
	out = append(out, "data: "...)
	out = append(out, replacement...)
	return append(out, '\n', '\n'), result
}

// Parse a complete frame for both public SSE and Responses replay. A named
// failure still counts if a provider omits data or labels it as a success.
func frameData(rest []byte) (string, []byte, bool) {
	var name string
	var data []byte
	hasData, unknown := false, false
	for len(rest) != 0 {
		line := rest
		if i := bytes.IndexAny(rest, "\r\n"); i >= 0 {
			line, rest = rest[:i], rest[i+1:]
		} else {
			rest = nil
		}
		field, value, _ := bytes.Cut(line, []byte(":"))
		value = bytes.TrimPrefix(value, []byte(" "))
		switch string(field) {
		case "data":
			if !hasData {
				data, hasData = value[:len(value):len(value)], true
			} else {
				// Join without modifying the original frame on the success path.
				data = append(append(data, '\n'), value...)
			}
		case "event":
			name = string(bytes.TrimSpace(value))
		case "", "id", "retry":
			// Blank lines, heartbeats and SSE metadata.
		default:
			unknown = true
		}
	}

	return name, data, hasData || unknown || failureType(name)
}

// External providers own their wire formats. Classify only explicit failures
// and leave both the payload and the usage counters intact.
func reportedFailure(data []byte, name string) eventResult {
	if !failureType(name) {
		// Status can be numeric. Inspect just the outcome fields so a success
		// never needs a copy of the provider's message or output.
		var e struct {
			eventOutcome
			Response, Body eventOutcome
		}
		if json.Unmarshal(data, &e) != nil {
			return eventResult{}
		}
		if !e.eventOutcome.failed() && !e.Response.failed() && !e.Body.failed() {
			return eventResult{}
		}
	}
	result, _ := sanitizeEvent(data, "", name)
	return result
}
