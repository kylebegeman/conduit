package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"net/http"
	"reflect"
	"strings"
	"sync"

	"github.com/kylebegeman/conduit/internal/config"
	"github.com/kylebegeman/conduit/internal/policy"
	"github.com/kylebegeman/conduit/internal/router"
)

func configReloader(original config.FileConfig, mgr *policy.Manager, routes *router.Router, logger *slog.Logger) func(context.Context) error {
	var mu sync.Mutex
	return func(ctx context.Context) error {
		mu.Lock()
		defer mu.Unlock()
		fc, err := config.LoadForServing(original.ConfigPath)
		if err != nil {
			logger.Warn("reload rejected: invalid configuration. The running configuration is unchanged", "err", err)
			return err
		}
		immutable := *fc
		immutable.Clients, immutable.Resources, immutable.Routes = original.Clients, original.Resources, original.Routes
		immutable.Unknown = original.Unknown
		if !reflect.DeepEqual(immutable, original) {
			logger.Warn("reload rejected: settings outside clients, resources and routes require restart")
			return errors.New("restart required")
		}
		if err := mgr.ReloadClients(ctx, fc); err != nil {
			logger.Warn("reload rejected: client credentials or saved policies are invalid")
			return err
		}
		routes.ReplaceRoutes(fc.Routes)
		warnUnknown(logger, fc)
		warnShortKeys(logger, mgr)
		logger.Info("reloaded client profiles and routes", "clients", len(fc.Clients))
		return nil
	}
}

// warnUnknown names the settings that a configuration has and Conduit ignores.
func warnUnknown(logger *slog.Logger, fc *config.FileConfig) {
	for _, u := range fc.Unknown {
		logger.Warn("config file has a setting Conduit does not know. It is ignored", "path", fc.ConfigPath, "problem", u.String())
	}
}

func requestReload(origin string) error {
	body, status, err := doControlMutation(http.MethodPost, strings.TrimRight(origin, "/"), "/api/v1/reload", nil)
	if err != nil {
		return err
	}
	if status != http.StatusOK {
		return errors.New(extractAPIError(body))
	}
	var result struct {
		Reloaded bool `json:"reloaded"`
	}
	if json.Unmarshal(body, &result) != nil || !result.Reloaded {
		return errors.New("unconfirmed control response")
	}
	return nil
}

func runReload(args []string) {
	fs := flag.NewFlagSet("reload", flag.ExitOnError)
	url := endpointFlag(fs, "url", defaultControlURL(), "Primary loopback control origin")
	_ = fs.Parse(args)
	if err := requestReload(*url); err != nil {
		fatalf("reload: %v", err)
	}
	fmt.Println("Reloaded client profiles, credentials, resource limits and routes.")
}
