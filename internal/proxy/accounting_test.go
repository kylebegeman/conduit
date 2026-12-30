package proxy

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/kylebegeman/conduit/internal/config"
	"github.com/kylebegeman/conduit/internal/policy"
	"github.com/kylebegeman/conduit/internal/router"
)

func TestHealthSaysWhenRequestsCannotBeCounted(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"usage":{"prompt_tokens":1,"completion_tokens":1}}`)
	}))
	defer upstream.Close()
	fc := &config.FileConfig{StateDir: t.TempDir(), Upstreams: map[string]config.UpstreamConfig{"one": {Kind: "openai", URL: upstream.URL + "/v1"}}}
	fc.ApplyDefaults()
	now := time.Unix(1_700_000_000, 0)
	rtr, err := router.New(t.Context(), fc, nil)
	if err != nil {
		t.Fatal(err)
	}
	policies, err := policy.NewManager(t.Context(), fc, func() time.Time { return now })
	if err != nil {
		t.Fatal(err)
	}
	gw, err := NewGateway(GatewayOptions{Config: fc, Router: rtr, Policies: policies})
	if err != nil {
		t.Fatal(err)
	}
	ask := func() int {
		rec := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodPost, "http://localhost/v1/chat/completions", strings.NewReader(`{"model":"m","messages":[]}`))
		req.Header.Set("Content-Type", "application/json")
		gw.ServeHTTP(rec, req)
		return rec.Code
	}
	health := func(ok bool, accounting string) {
		t.Helper()
		rec := httptest.NewRecorder()
		gw.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "http://localhost/healthz", nil))
		var got struct {
			OK         bool   `json:"ok"`
			Accounting string `json:"accounting"`
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil || rec.Code != 200 || got.OK != ok || got.Accounting != accounting {
			t.Fatalf("health: %d %s", rec.Code, rec.Body)
		}
		if strings.Contains(rec.Body.String(), fc.StateDir) {
			t.Fatal("health names a path on this computer")
		}
	}

	health(true, "ok")
	// Something in the way of the journal fails every write, like a full disk.
	block := filepath.Join(fc.StateDir, "state", "ledger.journal")
	if err := os.MkdirAll(filepath.Join(block, "x"), 0o700); err != nil {
		t.Fatal(err)
	}
	if code := ask(); code != http.StatusServiceUnavailable {
		t.Fatalf("served a request that could not be counted: %d", code)
	}
	health(false, "unsaved")
	if err := os.RemoveAll(block); err != nil {
		t.Fatal(err)
	}
	now = now.Add(time.Minute)
	if code := ask(); code != http.StatusOK {
		t.Fatalf("still refused after the disk recovered: %d", code)
	}
	health(true, "ok")
}
