//go:build unix

package main

import (
	"context"
	"os"
	"os/signal"
	"syscall"
)

func listenReload(ctx context.Context, reload func(context.Context) error) {
	signals := make(chan os.Signal, 1)
	signal.Notify(signals, syscall.SIGHUP)
	go func() {
		defer signal.Stop(signals)
		for {
			select {
			case <-ctx.Done():
				return
			case <-signals:
				_ = reload(ctx)
			}
		}
	}()
}
