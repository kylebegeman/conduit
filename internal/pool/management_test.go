package pool

import (
	"bytes"
	"context"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"testing/iotest"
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
