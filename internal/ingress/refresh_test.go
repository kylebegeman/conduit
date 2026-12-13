package ingress

import (
	"net/http"
	"net/http/httptest"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestKeyRefreshBackoffIncludesColdStartAndWaiters(t *testing.T) {
	var calls atomic.Int32
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		w.WriteHeader(http.StatusServiceUnavailable)
	}))
	defer srv.Close()
	now := time.Date(2030, 1, 1, 0, 0, 0, 0, time.UTC)
	ca, err := NewCloudflareAccess(CloudflareAccessConfig{TeamOrigin: srv.URL, Audience: "fixture", HTTPClient: srv.Client(), NowFn: func() time.Time { return now }})
	if err != nil {
		t.Fatal(err)
	}
	batch := func(want int32) {
		var wg sync.WaitGroup
		for range 6 {
			wg.Go(func() {
				if _, err := ca.publicKey(t.Context(), "fixture"); err == nil {
					t.Error("accepted key during outage")
				}
			})
		}
		wg.Wait()
		if got := calls.Load(); got != want {
			t.Errorf("got %d fetches, want %d", got, want)
		}
	}
	batch(1)
	now = now.Add(time.Second)
	batch(1)
	now = now.Add(5 * time.Second)
	batch(2)
}
