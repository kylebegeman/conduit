package proxy

import (
	"bufio"
	"bytes"
	"io"
)

// Bound a whole event, including all its data lines. An oversized event
// aborts the stream before any of that event has reached the client.
const maxSafeEventBytes = 32 << 20

type safeStreamReader struct {
	scanner           *bufio.Scanner
	route             string
	offset, lineStart int
	pending           []byte
	failed            bool
}

// Read on demand so a caller that stops copying can close src directly.
// No background reader owns the body or can outlive the request.
func safeEventStream(src io.Reader, route string) io.Reader {
	r := &safeStreamReader{scanner: bufio.NewScanner(src), route: route}
	r.scanner.Buffer(make([]byte, 16<<10), maxSafeEventBytes)
	r.scanner.Split(r.scanEvent)
	return r
}

func (r *safeStreamReader) Read(p []byte) (int, error) {
	if len(p) == 0 {
		return 0, nil
	}
	for len(r.pending) == 0 {
		if !r.scanner.Scan() {
			if err := r.scanner.Err(); err != nil {
				return 0, err
			}
			return 0, io.EOF
		}
		// The wire may already be committed as 200 when an error arrives.
		var failure bool
		r.pending, failure = safeFrame(r.scanner.Bytes(), r.route)
		r.failed = r.failed || failure
	}
	n := copy(p, r.pending)
	r.pending = r.pending[n:]
	return n, nil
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

func safeFrame(frame []byte, route string) ([]byte, bool) {
	// Gemini's stream handler writes a bare API error between SSE records.
	rest := bytes.TrimPrefix(frame, []byte("\xef\xbb\xbf"))
	if route == "gemini" && bytes.HasPrefix(bytes.TrimSpace(rest), []byte("{")) {
		if _, replacement := sanitizeEvent(rest, route, ""); replacement != nil {
			return append(replacement, '\n', '\n'), true
		}
		return frame, false
	}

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

	if !hasData && !unknown && !failureType(name) {
		return frame, false
	}
	kind, replacement := sanitizeEvent(data, route, name)
	if replacement == nil {
		return frame, false
	}
	// Discard the entire original failure, including comments and IDs.
	var out []byte
	if name != "" || claudeRoute(route) || route == "responses" {
		out = append(out, "event: "+kind+"\n"...)
	}
	out = append(out, "data: "...)
	out = append(out, replacement...)
	return append(out, '\n', '\n'), true
}
