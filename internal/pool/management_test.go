package pool

import (
	"bytes"
	"context"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"testing/iotest"
	"time"
)

type failingManagementRead struct{ cancel context.CancelFunc }

func (f failingManagementRead) RoundTrip(*http.Request) (*http.Response, error) {
	if f.cancel != nil {
		f.cancel()
	}
	return &http.Response{StatusCode: 200, Body: io.NopCloser(iotest.ErrReader(errors.New("private-fixture")))}, nil
}

func TestManagementReadFailuresStayPrivate(t *testing.T) {
	var logs bytes.Buffer
	dir := t.TempDir()
	client := &http.Client{Transport: failingManagementRead{}}
	m := NewManagementClient("http://fixture.invalid", "fixture", client)
	c := NewController(m, DefaultPolicySettings(), dir, false, slog.New(slog.NewTextHandler(&logs, nil)), nil)
	err := c.RunPass(t.Context(), true)
	if err == nil {
		t.Fatal("missing failure")
	}
	data, readErr := os.ReadFile(filepath.Join(dir, "state", "status.json"))
	if readErr != nil {
		t.Fatal(readErr)
	}
	for _, diagnostic := range []string{err.Error(), logs.String(), c.Snapshot().Health.Error, string(data)} {
		if strings.Contains(diagnostic, "private-fixture") || !strings.Contains(diagnostic, "management") {
			t.Error("unsafe or missing management diagnostic")
		}
	}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	client.Transport = failingManagementRead{cancel}
	m = NewManagementClient("http://fixture.invalid", "fixture", client)
	if _, err := m.Credentials(ctx); !errors.Is(err, context.Canceled) {
		t.Error("lost cancellation")
	}
}

func TestUsageHonorsDirectManagementRetryAfter(t *testing.T) {
	for _, status := range []int{429, 502, 503} {
		t.Run(http.StatusText(status), func(t *testing.T) {
			var calls atomic.Int32
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				calls.Add(1)
				w.Header().Set("Retry-After", "720")
				w.WriteHeader(status)
			}))
			defer srv.Close()
			m := NewManagementClient(srv.URL, "fixture", srv.Client())
			_, err := m.Usage(t.Context(), Credential{Provider: ProviderAntigravity, AuthIndex: "fixture"})
			var pause *RateLimitedError
			if !errors.As(err, &pause) || pause.Status != status || pause.RetryAfter != 12*time.Minute || calls.Load() != 1 {
				t.Errorf("management pause not respected, made %d reads", calls.Load())
			}
		})
	}
}

func TestUsageIgnoresRepeatedRetryHints(t *testing.T) {
	for _, fields := range []string{
		`"header":{"Retry-After":"20","Retry-After":"40"}`,
		`"header":{"Retry-After":"20"},"header":{"Retry-After":"40"}`,
		`"header":{"Retry-After":["20","40"]}`,
	} {
		m := NewManagementClient("http://engine.invalid", "fixture", &http.Client{Transport: quotaTransport(func(*http.Request) string {
			return `{"status_code":429,` + fields + `}`
		})})
		_, err := m.Usage(t.Context(), Credential{Provider: ProviderAntigravity, AuthIndex: "fixture"})
		var pause *RateLimitedError
		if !errors.As(err, &pause) || pause.Status != 429 || pause.RetryAfter != 0 {
			t.Error("expected standard 429 backoff without ambiguous timing")
		}
	}
}
