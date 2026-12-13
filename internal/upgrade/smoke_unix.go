//go:build darwin || linux

package upgrade

import (
	"bytes"
	"context"
	"errors"
	"os"
	"regexp"
	"strings"
	"time"
)

var versionLine = regexp.MustCompile("^conduit [a-zA-Z0-9][a-zA-Z0-9._+-]{0,127}\\n?$")

type versionOutput struct{ buf bytes.Buffer }

func (out *versionOutput) Write(p []byte) (int, error) {
	if out.buf.Len()+len(p) > 256 {
		return 0, errors.New("excess version output")
	}
	return out.buf.Write(p)
}

func smokeVersion(ctx context.Context, f *os.File) (string, error) {
	home, err := os.MkdirTemp("", "conduit-version-*")
	if err != nil {
		return "", err
	}
	defer os.RemoveAll(home)
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	cmd, err := versionCommand(ctx, f)
	if err != nil {
		return "", err
	}
	cmd.Dir = home
	cmd.Env = []string{"HOME=" + home, "TMPDIR=" + home, "CONDUIT_STATE_DIR=" + home}
	cmd.WaitDelay = time.Second
	var out versionOutput
	cmd.Stdout = &out
	if err := cmd.Run(); err != nil {
		return "", errors.Join(ctx.Err(), err)
	}
	if !versionLine.Match(out.buf.Bytes()) {
		return "", errors.New("expected a single Conduit version line")
	}
	return strings.TrimSpace(out.buf.String()), nil
}
