package replay

import (
	"bytes"
	"fmt"
	"strings"
	"testing"
)

func buildReplayFrame(sizeBytes int) []byte {
	var b bytes.Buffer
	b.WriteString(`{"type":"response.create","model":"gpt-6.2-sol","instructions":"You are a coding assistant.","input":[`)
	itemChunk := strings.Repeat("Multi-turn tool call output and source code context for large WebSocket replay. ", 40)
	// Each item is ~3.2 KB
	count := max(4, sizeBytes/(len(itemChunk)+40))
	for i := 0; i < count; i++ {
		if i > 0 {
			b.WriteByte(',')
		}
		role := "user"
		if i%2 == 1 {
			role = "assistant"
		}
		fmt.Fprintf(&b, `{"role":%q,"content":%q}`, role, itemChunk)
	}
	b.WriteString(`]}`)
	return b.Bytes()
}

func BenchmarkReplayLargeTurn16MB(b *testing.B) {
	frame := buildReplayFrame(Threshold + 128*1024)
	if len(frame) < Threshold {
		b.Fatalf("frame too small: %d < %d", len(frame), Threshold)
	}
	doneEv := []byte(`{"type":"response.completed","response":{"id":"resp_bench_1","status":"completed","error":null,"output":[{"type":"message","role":"assistant","content":[{"type":"output_text","text":"Completed turn summary."}]}]}}`)
	appendFrame := []byte(`{"type":"response.create","previous_response_id":"resp_bench_1","input":[{"role":"user","content":"Follow-up question on the previous turn."}]}`)

	b.SetBytes(int64(len(frame)))
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		var h History
		body, useHTTP, err := h.Prepare(frame)
		if err != nil || !useHTTP || len(body) < Threshold {
			b.Fatalf("prepare failed: useHTTP=%v err=%v len=%d", useHTTP, err, len(body))
		}
		if err := h.Complete(doneEv); err != nil {
			b.Fatalf("complete failed: %v", err)
		}
		body2, useHTTP2, err := h.Prepare(appendFrame)
		if err != nil || !useHTTP2 || len(body2) < len(body) {
			b.Fatalf("append prepare failed: useHTTP=%v err=%v len=%d", useHTTP2, err, len(body2))
		}
	}
}

func BenchmarkReplayNativeTurn64KB(b *testing.B) {
	frame := buildReplayFrame(64 * 1024)
	b.SetBytes(int64(len(frame)))
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		var h History
		payload, useHTTP, err := h.Prepare(frame)
		if err != nil || useHTTP || len(payload) != len(frame) {
			b.Fatalf("native prepare failed: useHTTP=%v err=%v", useHTTP, err)
		}
	}
}
