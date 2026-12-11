package telemetry

import (
	"testing"
)

func TestUsageExtractionAndInsights(t *testing.T) {
	var u1 TokenUsage
	ExtractUsageFromJSON([]byte(`{"type":"response.completed","response":{"usage":{"input_tokens":1200,"output_tokens":340,"input_tokens_details":{"cached_tokens":800}}}}`), &u1)
	if u1.InputTokens == nil || *u1.InputTokens != 1200 || u1.OutputTokens == nil || *u1.OutputTokens != 340 || u1.CacheReadTokens == nil || *u1.CacheReadTokens != 800 {
		t.Fatalf("unexpected responses usage: %+v", u1)
	}

	var u2 TokenUsage
	ExtractUsageFromJSON([]byte(`{"type":"message_start","message":{"usage":{"input_tokens":500,"cache_read_input_tokens":1500,"cache_creation_input_tokens":200}}}`), &u2)
	ExtractUsageFromJSON([]byte(`{"type":"message_delta","usage":{"output_tokens":250}}`), &u2)
	if u2.InputTokens == nil || *u2.InputTokens != 500 || u2.OutputTokens == nil || *u2.OutputTokens != 250 || u2.CacheReadTokens == nil || *u2.CacheReadTokens != 1500 || u2.CacheWriteTokens == nil || *u2.CacheWriteTokens != 200 {
		t.Fatalf("unexpected claude usage: %+v", u2)
	}

	store := NewStore(t.TempDir())
	tk := HashThreadKey("thread-alpha")
	store.RecordRequest(RequestRecord{
		Client: "personal", ThreadKey: tk, Status: "success", LatencyMs: 420,
		InputTokens: u1.InputTokens, OutputTokens: u1.OutputTokens, CacheReadTokens: u1.CacheReadTokens,
		CompletedAt: "2026-12-11T10:00:00Z",
	})
	store.RecordRequest(RequestRecord{
		Client: "personal", ThreadKey: tk, Status: "refused", LatencyMs: 5, Reason: "policy",
		CompletedAt: "2026-12-11T10:01:00Z",
	})
	store.RecordRequest(RequestRecord{
		Client: "personal", ThreadKey: tk, Status: "success", LatencyMs: 1200,
		InputTokens: u2.InputTokens, OutputTokens: u2.OutputTokens, CacheReadTokens: u2.CacheReadTokens, CacheWriteTokens: u2.CacheWriteTokens,
		CompletedAt: "2026-12-11T10:02:00Z",
	})

	ins := ComputeInsights(store.Records())
	if ins.TotalRequests != 3 || ins.Succeeded != 2 || ins.Refused != 1 || ins.MeasuredCount != 2 {
		t.Fatalf("unexpected counts: %+v", ins)
	}
	if ins.LatencyP50Ms == nil || *ins.LatencyP50Ms != 420 || ins.LatencyP95Ms == nil || *ins.LatencyP95Ms != 1200 {
		t.Fatalf("unexpected latency percentiles: p50=%v p95=%v", ins.LatencyP50Ms, ins.LatencyP95Ms)
	}
	if len(ins.Threads) != 1 || ins.Threads[0].Requests != 3 || ins.Threads[0].InputTokens != 1700 {
		t.Fatalf("unexpected thread summary: %+v", ins.Threads)
	}
}
