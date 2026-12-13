package ops

import (
	"compress/gzip"
	"encoding/json"
	"github.com/kylebegeman/conduit/internal/telemetry"
	"net/http"
	"net/http/httptest"
	"strconv"
	"testing"
)

func TestTrafficCacheInvalidatesOnFullRing(t *testing.T) {
	store := telemetry.NewStore("")
	for i := range telemetry.MaxTrafficRecords {
		store.RecordRequest(telemetry.RequestRecord{ID: strconv.Itoa(i), Status: "success", Client: "fixture"})
	}
	srv := NewServer(ServerOptions{Telemetry: store})
	read := func() string {
		r := httptest.NewRequest("GET", "http://localhost/api/traffic", nil)
		r.Header.Set("Accept-Encoding", "gzip")
		w := httptest.NewRecorder()
		srv.ServeHTTP(w, r)
		if w.Header().Get("Cache-Control") != "no-store" {
			t.Fatal("sensitive data was cacheable by clients")
		}
		zr, err := gzip.NewReader(w.Body)
		if err != nil {
			t.Fatal(err)
		}
		defer zr.Close()
		var out struct{ Records []telemetry.RequestRecord }
		if err = json.NewDecoder(zr).Decode(&out); err != nil || len(out.Records) != telemetry.MaxTrafficRecords {
			t.Fatal("invalid traffic body", err)
		}
		return out.Records[0].ID
	}
	first := read()
	cached := srv.trafficCache.Load()
	if first != read() || cached == nil || srv.trafficCache.Load() != cached {
		t.Fatal("unchanged response was not reused")
	}
	store.RecordRequest(telemetry.RequestRecord{ID: "latest"})
	if read() != "latest" {
		t.Fatal("stale traffic")
	}
	w := httptest.NewRecorder()
	srv.ServeHTTP(w, httptest.NewRequest("GET", "http://localhost/api/traffic", nil))
	if !json.Valid(w.Body.Bytes()) {
		t.Fatal("sent gzip to client without support")
	}
}

func BenchmarkOpsChangingTraffic500(b *testing.B) {
	srv, _, _ := newBenchOpsServer(b)
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		srv.telemetry.RecordRequest(telemetry.RequestRecord{
			Client: "personal", Method: "POST", Model: "gpt-test", Route: "/v1/responses", Status: "success", HTTPStatus: 200, LatencyMs: int64(i % 500), Attempts: 1,
			RouteAttempts: []telemetry.RouteAttempt{{Upstream: "local", Transport: "http", Status: "success", HTTPStatus: 200}},
		})
		req := httptest.NewRequest(http.MethodGet, "http://127.0.0.1:8318/api/traffic", nil)
		req.Header.Set("Accept-Encoding", "gzip")
		rec := httptest.NewRecorder()
		srv.ServeHTTP(rec, req)
		if rec.Code != 200 {
			b.Fatal(rec.Code)
		}
	}
}
