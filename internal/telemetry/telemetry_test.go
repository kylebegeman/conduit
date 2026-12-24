package telemetry

import (
	"bytes"
	"encoding/json"
	"fmt"
	"maps"
	"os"
	"path/filepath"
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

func TestGeminiUsageExtractionAddAndCacheHitRatio(t *testing.T) {
	var g TokenUsage
	ExtractUsageFromJSON([]byte(`{"usageMetadata":{"promptTokenCount":1000,"candidatesTokenCount":250,"cachedContentTokenCount":600}}`), &g)
	if g.InputTokens == nil || *g.InputTokens != 1000 || g.OutputTokens == nil || *g.OutputTokens != 250 || g.CacheReadTokens == nil || *g.CacheReadTokens != 600 {
		t.Fatalf("unexpected gemini usage: %+v", g)
	}

	var acc TokenUsage
	acc.Add(g)
	acc.Add(g)
	if acc.InputTokens == nil || *acc.InputTokens != 2000 || acc.OutputTokens == nil || *acc.OutputTokens != 500 {
		t.Fatalf("unexpected accumulated usage: %+v", acc)
	}

	inOpenAI := int64(1000)
	cachedOpenAI := int64(800)
	ins := ComputeInsights([]RequestRecord{
		{
			Route: "/v1/responses", Status: "success", LatencyMs: 100,
			InputTokens: &inOpenAI, CacheReadTokens: &cachedOpenAI,
		},
	})
	if ins.CacheHitRatio == nil || *ins.CacheHitRatio < 0.79 || *ins.CacheHitRatio > 0.81 {
		t.Fatalf("expected OpenAI inclusive cache hit ratio ~0.80, got %v", ins.CacheHitRatio)
	}
}

func TestExtractUsageAndServiceTierEdgeCases(t *testing.T) {
	cases := []struct {
		name      string
		raw       string
		wantIn    *int64
		wantOut   *int64
		wantCache *int64
		wantWrite *int64
		wantTier  string
	}{
		{
			name:      "escaped quotes and decoy usage inside text",
			raw:       `{"text":"say \"usage\":{\"input_tokens\":999} and \"service_tier\":\"flex\" \\\"","service_tier":"PRIORITY","usage":{"prompt_tokens":321,"completion_tokens":45,"prompt_tokens_details":{"cached_tokens":100}}}`,
			wantIn:    ptrI64(321),
			wantOut:   ptrI64(45),
			wantCache: ptrI64(100),
			wantTier:  "priority",
		},
		{
			name:      "nested response usage and tier",
			raw:       `{"type":"response.completed","response":{"id":"r1","service_tier":"ultrafast","usage":{"input_tokens":10,"output_tokens":20,"input_tokens_details":{"cached_tokens":5}}}}`,
			wantIn:    ptrI64(10),
			wantOut:   ptrI64(20),
			wantCache: ptrI64(5),
			wantTier:  "ultrafast",
		},
		{
			name:     "top-level tier beats nested response tier",
			raw:      `{"service_tier":"flex","response":{"service_tier":"priority","usage":{"input_tokens":1}}}`,
			wantIn:   ptrI64(1),
			wantTier: "flex",
		},
		{
			name:     "null usage and unknown tier",
			raw:      `{"service_tier":"unknown-tier","usage":null,"usageMetadata":null}`,
			wantTier: "",
		},
		{
			name:      "negative input falls through to prompt_tokens",
			raw:       `{"usage":{"input_tokens":-5,"prompt_tokens":77,"output_tokens":12,"cache_creation_input_tokens":33}}`,
			wantIn:    ptrI64(77),
			wantOut:   ptrI64(12),
			wantWrite: ptrI64(33),
		},
		{
			name:     "malformed trailing json ignored",
			raw:      `{"service_tier":"priority","usage":{"input_tokens":50}} garbage`,
			wantTier: "",
		},
		{
			name:     "decoy service_tier only in string content",
			raw:      `{"messages":[{"role":"user","content":"please set service_tier to priority and check usage"}]}`,
			wantTier: "",
		},
		{
			name:     "escaped string value for service_tier",
			raw:      `{"service_tier":"\u0070riority"}`,
			wantTier: "priority",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var u TokenUsage
			tier := ExtractUsageAndServiceTier([]byte(tc.raw), &u, true)
			if tier != tc.wantTier {
				t.Fatalf("tier = %q, want %q", tier, tc.wantTier)
			}
			assertPtrI64(t, "InputTokens", u.InputTokens, tc.wantIn)
			assertPtrI64(t, "OutputTokens", u.OutputTokens, tc.wantOut)
			assertPtrI64(t, "CacheReadTokens", u.CacheReadTokens, tc.wantCache)
			assertPtrI64(t, "CacheWriteTokens", u.CacheWriteTokens, tc.wantWrite)

			// Verify standalone ExtractUsageFromJSON and ExtractServiceTier match.
			var u2 TokenUsage
			ExtractUsageFromJSON([]byte(tc.raw), &u2)
			assertPtrI64(t, "Standalone InputTokens", u2.InputTokens, tc.wantIn)
			assertPtrI64(t, "Standalone OutputTokens", u2.OutputTokens, tc.wantOut)
			if t2 := ExtractServiceTier([]byte(tc.raw)); t2 != tc.wantTier {
				t.Fatalf("standalone tier = %q, want %q", t2, tc.wantTier)
			}
		})
	}
}

func ptrI64(v int64) *int64 { return &v }

func assertPtrI64(t *testing.T, label string, got, want *int64) {
	t.Helper()
	if want == nil {
		if got != nil {
			t.Fatalf("%s = %d, want nil", label, *got)
		}
		return
	}
	if got == nil || *got != *want {
		t.Fatalf("%s = %v, want %d", label, got, *want)
	}
}

func TestStoreRingWraparoundAndPersistenceReload(t *testing.T) {
	dir := t.TempDir()
	s := NewStore(dir)
	total := MaxTrafficRecords + 25
	for i := 0; i < total; i++ {
		s.RecordRequest(RequestRecord{
			ID:     fmt.Sprintf("rec-%04d", i),
			Client: "personal",
			Status: "success",
		})
	}
	for i := 0; i < MaxActivityEvents+10; i++ {
		s.RecordActivity(ActivityEvent{
			ID:       fmt.Sprintf("act-%04d", i),
			Severity: "info",
			Category: "system",
			Title:    "tick",
		})
	}

	recs := s.Records()
	if len(recs) != MaxTrafficRecords {
		t.Fatalf("len(recs) = %d, want %d", len(recs), MaxTrafficRecords)
	}
	if recs[0].ID != fmt.Sprintf("rec-%04d", total-1) || recs[len(recs)-1].ID != "rec-0025" {
		t.Fatalf("unexpected ring bounds: newest=%q oldest=%q", recs[0].ID, recs[len(recs)-1].ID)
	}

	// Reload from disk and verify identical newest-first order and bounds.
	s2 := NewStore(dir)
	recs2 := s2.Records()
	if len(recs2) != MaxTrafficRecords || recs2[0].ID != recs[0].ID || recs2[len(recs2)-1].ID != recs[len(recs)-1].ID {
		t.Fatalf("reloaded records mismatch: len=%d newest=%q oldest=%q", len(recs2), recs2[0].ID, recs2[len(recs2)-1].ID)
	}
	acts2 := s2.Activity()
	if len(acts2) != MaxActivityEvents || acts2[0].ID != fmt.Sprintf("act-%04d", MaxActivityEvents+9) || acts2[len(acts2)-1].ID != "act-0010" {
		t.Fatalf("reloaded activity mismatch: len=%d newest=%q oldest=%q", len(acts2), acts2[0].ID, acts2[len(acts2)-1].ID)
	}
}

func TestTrafficJournalCrashRecoveryDedupAndFlush(t *testing.T) {
	dir := t.TempDir()
	s := NewStore(dir)
	for i := 0; i < 5; i++ {
		s.RecordRequest(RequestRecord{ID: fmt.Sprintf("j-%d", i), Client: "personal", Status: "success"})
	}
	// Simulate truncated partial final line in traffic.journal from an abrupt crash.
	journalPath := filepath.Join(dir, "state", "traffic.journal")
	f, err := os.OpenFile(journalPath, os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		t.Fatalf("open journal: %v", err)
	}
	_, _ = f.WriteString(`{"id":"truncated-crash`)
	_ = f.Close()

	// Reload recovers all 5 intact records and ignores truncated tail.
	s2 := NewStore(dir)
	recs := s2.Records()
	if len(recs) != 5 || recs[0].ID != "j-4" || recs[4].ID != "j-0" {
		t.Fatalf("unexpected crash-recovered records: %+v", recs)
	}

	// Simulate crash after checkpointing traffic.json but before removing traffic.journal:
	// duplicate IDs present in both files must not duplicate on reload.
	savedJournal, err := os.ReadFile(journalPath)
	if err != nil {
		t.Fatal(err)
	}
	s2.Flush()
	if _, err := os.Stat(journalPath); !os.IsNotExist(err) {
		t.Fatalf("expected Flush() to remove journal, stat err=%v", err)
	}
	if err := os.WriteFile(journalPath, savedJournal, 0o600); err != nil {
		t.Fatal(err)
	}
	s3 := NewStore(dir)
	recs3 := s3.Records()
	if len(recs3) != 5 || recs3[0].ID != "j-4" || recs3[4].ID != "j-0" {
		t.Fatalf("expected deduplicated reload of 5 records, got len=%d: %+v", len(recs3), recs3)
	}
}

func TestLastServedSurvivesARestartAndTheRing(t *testing.T) {
	dir := t.TempDir()
	s := NewStore(dir)
	add := func(s *Store, account, status, at string) {
		s.RecordRequest(RequestRecord{Account: account, Status: status, CompletedAt: at, RouteAttempts: []RouteAttempt{{Account: account, Status: status}}})
	}
	add(s, "a1", "success", "2026-12-11T10:00:00Z")
	add(s, "b2", "success", "2026-12-11T10:05:00Z")
	add(s, "b2", "failed", "2026-12-11T10:06:00Z")
	add(s, "", "refused", "2026-12-11T10:07:00Z")
	want := map[string]string{"a1": "2026-12-11T10:00:00Z", "b2": "2026-12-11T10:05:00Z"}
	if got := s.LastServed(); !maps.Equal(got, want) {
		t.Fatalf("served %v", got)
	}
	s.Flush()
	s = NewStore(dir)
	if got := s.LastServed(); !maps.Equal(got, want) || s.Records()[0].RouteAttempts[0].Account == "" && s.Records()[1].RouteAttempts[0].Account == "" {
		t.Fatalf("after a restart: %v", got)
	}
	for range MaxTrafficRecords {
		add(s, "c3", "success", "2026-12-11T11:00:00Z")
	}
	if got := s.LastServed(); !maps.Equal(got, map[string]string{"c3": "2026-12-11T11:00:00Z"}) {
		t.Fatalf("records that left the log still count: %v", got)
	}
}

func TestUnansweredCountsOneDay(t *testing.T) {
	s := NewStore("")
	for _, r := range []RequestRecord{
		{Status: "failed", CompletedAt: "2026-12-10T23:59:59Z"},
		{Status: "failed", CompletedAt: "2026-12-11T00:00:00Z"},
		{Status: "refused", CompletedAt: "2026-12-11T10:00:00Z"},
		{Status: "aborted", CompletedAt: "2026-12-11T10:01:00Z"},
		{Status: "success", Failovers: 1, CompletedAt: "2026-12-11T10:02:00Z"},
	} {
		s.RecordRequest(r)
	}
	for day, want := range map[string]int{"2026-12-10": 1, "2026-12-11": 2, "2026-12-12": 0, "": 0} {
		if got, listed := s.Unanswered(day), UnansweredIn(s.Records(), day); got != want || listed != want {
			t.Errorf("%q: %d in the log and %d in the list, want %d", day, got, listed, want)
		}
	}
}

func TestAppendRequestRecordJSONParity(t *testing.T) {
	inTok, outTok, cr, cw := int64(1234), int64(567), int64(890), int64(0)
	cases := []RequestRecord{
		{
			ID: "r1", StartedAt: "2026-12-11T10:00:00Z", CompletedAt: "2026-12-11T10:00:01Z",
			LatencyMs: 250, Client: "personal", Method: "POST", Route: "/v1/responses",
			Transport: "http", Status: "success", HTTPStatus: 200, Reason: "none", Attempts: 1,
		},
		{
			ID: "r2", StartedAt: "2026-12-11T10:00:00Z", CompletedAt: "2026-12-11T10:00:01Z",
			LatencyMs: 999, Client: "app", Device: "mac<1>&\"\\\n\r\t\b\f\x00\u2028\u2029é\xff",
			ThreadKey: "th_abc", Method: "POST", Route: "/v1/messages", Transport: "websocket",
			Upstream: "cliproxy", Account: "a1<b2", Model: "gpt-6.2-sol", Status: "failed", HTTPStatus: 429,
			Reason: "rate-limit", Attempts: 2, Failovers: 1,
			InputTokens: &inTok, OutputTokens: &outTok, CacheReadTokens: &cr, CacheWriteTokens: &cw,
			RouteAttempts: []RouteAttempt{
				{Upstream: "u1", Account: "a1<b2", Status: "failed", Transport: "http", Reason: "rate-limit", HTTPStatus: 429, LatencyMs: 120},
				{Upstream: "u2", Status: "success", Transport: "http", Reason: "none", LatencyMs: 300, InputTokens: &inTok, OutputTokens: &outTok},
			},
		},
		{
			ID: "r3", Transport: "websocket", Status: "failed", Reason: "upstream",
			ErrorCode: "previous_response_not_found", Continuation: true, Recovery: "requested",
			RouteAttempts: []RouteAttempt{
				{Status: "failed", Transport: "websocket", Reason: "upstream", ErrorCode: "previous_response_not_found"},
			},
		},
		{
			ID: "r4", Status: "success", HTTPStatus: 200, Recovery: "succeeded",
			RouteAttempts: []RouteAttempt{
				{Status: "failed", ErrorCode: "invalid_value", HTTPStatus: 400},
				{Status: "success", HTTPStatus: 200},
			},
		},
		{ErrorCode: "a<&", Recovery: "b\n", RouteAttempts: []RouteAttempt{{ErrorCode: "c\""}}},
	}
	want, err := json.Marshal(cases)
	if err != nil {
		t.Fatal(err)
	}
	got := AppendRequestRecordsJSON(nil, cases)
	if !bytes.Equal(got, want) {
		t.Fatalf("AppendRequestRecordsJSON mismatch:\ngot:  %s\nwant: %s", got, want)
	}
}

func TestBoundedRouteHistory(t *testing.T) {
	dir := t.TempDir()
	s := NewStore(dir)
	attempts := make([]RouteAttempt, MaxRouteAttempts+7)
	for i := range attempts {
		attempts[i] = RouteAttempt{Upstream: "pool", Status: "failed", Reason: "rate-limit", HTTPStatus: 429}
	}
	attempts[len(attempts)-1] = RouteAttempt{Upstream: "pool", Status: "success", Reason: "none", HTTPStatus: 200}
	s.RecordRequest(RequestRecord{Status: "success", Attempts: len(attempts), Failovers: 5, RouteAttempts: attempts})
	attempts[0].Upstream = "mutated"
	s.Records()[0].RouteAttempts[0].Upstream = "mutated"
	s.Flush()
	for _, store := range []*Store{s, NewStore(dir)} {
		rows := store.Records()
		if len(rows) != 1 || rows[0].Attempts != len(attempts) || ComputeInsights(rows).Failovers != 5 {
			t.Fatalf("full counts lost: %+v", rows)
		}
		a := rows[0].RouteAttempts
		if len(a) != MaxRouteAttempts || a[0].Upstream != "pool" || a[len(a)-1].Status != "success" {
			t.Fatalf("wrong saved attempts: %+v", a)
		}
	}
}

func TestInsightsKeepClientThreadsSeparate(t *testing.T) {
	a, b := int64(2), int64(7)
	got := ComputeInsights([]RequestRecord{
		{Client: "editor", ThreadKey: "shared", InputTokens: &a},
		{Client: "ci", ThreadKey: "shared", InputTokens: &b},
		{Client: "editor", ThreadKey: "shared", InputTokens: &a},
	})
	if len(got.Threads) != 2 || got.Threads[0].Client != "editor" || got.Threads[0].Requests != 2 || got.Threads[0].InputTokens != 4 ||
		got.Threads[1].Client != "ci" || got.Threads[1].Requests != 1 || got.Threads[1].InputTokens != 7 {
		t.Fatalf("unexpected thread attribution: %+v", got.Threads)
	}
}

func TestInsightsRepeatedThreadLabelsAcrossClients(t *testing.T) {
	var records []RequestRecord
	want := map[[2]string]int{}
	for i := range MaxTrafficRecords {
		client := []string{"", "build", "editor"}[i%3]
		key := []string{"task", "other"}[i%2]
		records = append(records, RequestRecord{Client: client, ThreadKey: key, Status: "success", LatencyMs: 42})
		want[[2]string{client, key}]++
	}
	got := ComputeInsights(records)
	if got.LatencyP95Ms == nil || *got.LatencyP95Ms != 42 || len(got.Threads) != len(want) {
		t.Fatal("incomplete traffic summary")
	}
	for _, th := range got.Threads {
		key := [2]string{th.Client, th.ThreadKey}
		if th.Requests != want[key] {
			t.Fatalf("unexpected request count for %v: %d", key, th.Requests)
		}
		delete(want, key)
	}
}

func TestAppendTrafficJSONParity(t *testing.T) {
	store := NewStore("")
	for i := 0; i < MaxTrafficRecords+25; i++ {
		inTok, outTok := int64(100+i), int64(50+i)
		store.RecordRequest(RequestRecord{
			StartedAt:    "2030-04-01T12:00:00Z",
			CompletedAt:  "2030-04-01T12:00:01Z",
			LatencyMs:    int64(20 + i%100),
			Client:       []string{"editor", "ci"}[i%2],
			ThreadKey:    []string{"th_a", "th_b", ""}[i%3],
			Method:       "POST",
			Route:        "/v1/responses",
			Transport:    "http",
			Upstream:     "pool",
			Model:        "gpt-6.2-sol",
			Status:       []string{"success", "failed", "refused"}[i%3],
			HTTPStatus:   200,
			Reason:       "none",
			Attempts:     1,
			InputTokens:  &inTok,
			OutputTokens: &outTok,
			RouteAttempts: []RouteAttempt{{
				Upstream:   "pool",
				Status:     "success",
				Transport:  "http",
				Reason:     "none",
				HTTPStatus: 200,
				LatencyMs:  int64(20 + i%100),
			}},
		})
	}

	gotJSON, gotIns, gen := store.AppendTrafficJSON(nil)
	if gen != uint64(MaxTrafficRecords+25) {
		t.Fatalf("generation = %d, want %d", gen, MaxTrafficRecords+25)
	}
	records := store.Records()
	wantJSON := AppendRequestRecordsJSON(nil, records)
	if string(gotJSON) != string(wantJSON) {
		t.Fatal("AppendTrafficJSON records mismatch")
	}
	wantInsJSON, _ := json.Marshal(ComputeInsights(records))
	gotInsJSON, _ := json.Marshal(gotIns)
	if string(gotInsJSON) != string(wantInsJSON) {
		t.Fatalf("insights mismatch:\ngot:  %s\nwant: %s", gotInsJSON, wantInsJSON)
	}
}

func TestTelemetryUsesFreshPrivateFiles(t *testing.T) {
	s := NewStore(t.TempDir())
	for _, path := range []string{s.trafficPath, s.activityPath} {
		if err := os.WriteFile(path+".tmp", []byte("unrelated"), 0644); err != nil {
			t.Fatal(err)
		}
	}
	s.RecordRequest(RequestRecord{Client: "fixture", Status: "success"})
	s.RecordActivity(ActivityEvent{Title: "fixture"})
	s.Flush()
	for _, path := range []string{s.trafficPath, s.activityPath} {
		if raw, err := os.ReadFile(path + ".tmp"); err != nil || string(raw) != "unrelated" {
			t.Errorf("%s reused a pre-existing temporary file", filepath.Base(path))
		}
		if raw, err := os.ReadFile(path); err != nil || !bytes.Contains(raw, []byte("fixture")) {
			t.Errorf("missing %s", filepath.Base(path))
		}
	}
}

func TestTrafficJournalRequiresPrivateRegularFile(t *testing.T) {
	dir := t.TempDir()
	s := NewStore(dir)
	other := filepath.Join(dir, "other")
	before := []byte("{\"client\":\"unrelated\"}\n")
	if err := os.WriteFile(other, before, 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(other, s.trafficJournal); err != nil {
		t.Skip("symbolic links unavailable")
	}
	s = NewStore(dir)
	if len(s.Records()) != 0 {
		t.Error("imported an unrelated journal")
	}
	s.RecordRequest(RequestRecord{Client: "fixture"})
	if data, err := os.ReadFile(other); err != nil || !bytes.Equal(data, before) {
		t.Error("wrote to an unrelated journal")
	}
}
