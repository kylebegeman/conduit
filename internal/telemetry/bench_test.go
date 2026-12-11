package telemetry

import (
	"bytes"
	"fmt"
	"strings"
	"testing"
)

func buildTelemetryPayload(sizeBytes int, includeUsage, includeTier bool) []byte {
	var b bytes.Buffer
	b.WriteString(`{"id":"resp_bench","object":"response","model":"gpt-6.2-sol"`)
	if includeTier {
		b.WriteString(`,"service_tier":"priority"`)
	}
	b.WriteString(`,"output":[{"type":"message","role":"assistant","content":[{"type":"output_text","text":"`)
	pad := max(64, sizeBytes-320)
	b.WriteString(strings.Repeat("Benchmark model response body text with realistic JSON structure. ", pad/66+1)[:pad])
	b.WriteString(`"}]}]`)
	if includeUsage {
		b.WriteString(`,"usage":{"input_tokens":12400,"output_tokens":980,"input_tokens_details":{"cached_tokens":9200}}`)
	}
	b.WriteByte('}')
	return b.Bytes()
}

func BenchmarkExtractUsageAndServiceTier64KB(b *testing.B) {
	hitPayload := buildTelemetryPayload(64*1024, true, true)
	missPayload := buildTelemetryPayload(64*1024, false, false)

	b.Run("Hit64KB", func(b *testing.B) {
		b.SetBytes(int64(len(hitPayload)))
		b.ReportAllocs()
		for i := 0; i < b.N; i++ {
			var u TokenUsage
			ExtractUsageFromJSON(hitPayload, &u)
			tier := ExtractServiceTier(hitPayload)
			if u.InputTokens == nil || *u.InputTokens != 12400 || tier != "priority" {
				b.Fatalf("unexpected usage=%+v tier=%q", u, tier)
			}
		}
	})

	b.Run("Miss64KB", func(b *testing.B) {
		b.SetBytes(int64(len(missPayload)))
		b.ReportAllocs()
		for i := 0; i < b.N; i++ {
			var u TokenUsage
			ExtractUsageFromJSON(missPayload, &u)
			tier := ExtractServiceTier(missPayload)
			if u.InputTokens != nil || tier != "" {
				b.Fatalf("unexpected usage=%+v tier=%q", u, tier)
			}
		}
	})
}

func BenchmarkStoreRecordRequestPersistent500(b *testing.B) {
	store := NewStore(b.TempDir())
	inTok, outTok, cacheRead := int64(4200), int64(850), int64(3100)
	sample := RequestRecord{
		StartedAt:       "2026-12-11T10:00:00Z",
		CompletedAt:     "2026-12-11T10:00:02Z",
		LatencyMs:       412,
		Client:          "personal",
		Device:          "macbook-pro",
		ThreadKey:       "th_aabbccddeeff",
		Method:          "POST",
		Route:           "/v1/responses",
		Transport:       "http",
		Upstream:        "cliproxy",
		Model:           "gpt-6.2-sol",
		Status:          "success",
		HTTPStatus:      200,
		Reason:          "none",
		Attempts:        1,
		InputTokens:     &inTok,
		OutputTokens:    &outTok,
		CacheReadTokens: &cacheRead,
		RouteAttempts: []RouteAttempt{
			{
				Upstream:        "cliproxy",
				Status:          "success",
				Transport:       "http",
				Reason:          "none",
				HTTPStatus:      200,
				LatencyMs:       412,
				InputTokens:     &inTok,
				OutputTokens:    &outTok,
				CacheReadTokens: &cacheRead,
			},
		},
	}
	for i := 0; i < MaxTrafficRecords; i++ {
		store.RecordRequest(sample)
	}

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		store.RecordRequest(sample)
	}
}

func BenchmarkComputeInsights500(b *testing.B) {
	records := make([]RequestRecord, MaxTrafficRecords)
	for i := range records {
		in := int64(1000 + (i%50)*100)
		out := int64(200 + (i%20)*25)
		cr := int64((i % 10) * 80)
		status := "success"
		if i%25 == 0 {
			status = "failed"
		} else if i%40 == 0 {
			status = "refused"
		}
		records[i] = RequestRecord{
			ID:              fmt.Sprintf("rec-%04d", i),
			StartedAt:       "2026-12-11T10:00:00Z",
			CompletedAt:     fmt.Sprintf("2026-12-11T10:%02d:%02dZ", (i/60)%60, i%60),
			LatencyMs:       int64(80 + (i*37)%1500),
			Client:          "personal",
			ThreadKey:       fmt.Sprintf("th_%06d", i%40),
			Route:           "/v1/responses",
			Status:          status,
			InputTokens:     &in,
			OutputTokens:    &out,
			CacheReadTokens: &cr,
		}
	}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		ins := ComputeInsights(records)
		if ins.TotalRequests != MaxTrafficRecords {
			b.Fatalf("total=%d", ins.TotalRequests)
		}
	}
}
