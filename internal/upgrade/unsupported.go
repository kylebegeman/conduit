//go:build !darwin && !linux

package upgrade

import (
	"context"
	"fmt"
	"runtime"
)

func replace(context.Context, Request) (Result, error) {
	return Result{}, fmt.Errorf("local upgrades and rollback are not supported on %s", runtime.GOOS)
}
