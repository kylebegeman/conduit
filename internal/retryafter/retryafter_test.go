package retryafter

import (
	"net/http"
	"testing"
	"time"
)

func TestSingleBoundedRetryHint(t *testing.T) {
	now := time.Date(2026, 12, 19, 14, 0, 0, 500000000, time.UTC)
	for _, tc := range []struct {
		values []string
		delay  time.Duration
		ok     bool
	}{
		{nil, 0, false}, {[]string{"1", "3"}, 0, false}, {[]string{"-1"}, 0, false},
		{[]string{"922337203685477580799x"}, 0, false}, {[]string{"922337203685477580799"}, time.Hour, true},
		{[]string{" 0 "}, 0, true}, {[]string{" 54 "}, 54 * time.Second, true},
		{[]string{now.Add(8 * time.Second).Format(http.TimeFormat)}, 7500 * time.Millisecond, true},
		{[]string{now.Add(-time.Minute).Format(http.TimeFormat)}, 0, true},
		{[]string{now.Add(2 * time.Hour).Format(http.TimeFormat)}, time.Hour, true},
	} {
		delay, ok := Header(http.Header{"Retry-After": tc.values}, now, time.Hour)
		if delay != tc.delay || ok != tc.ok {
			t.Fatalf("header %v: got %v %v", tc.values, delay, ok)
		}
	}
}
