package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/kylebegeman/conduit/internal/config"
	"github.com/kylebegeman/conduit/internal/secrets"
	"github.com/kylebegeman/conduit/internal/statefile"
)

// Rotation is intentionally local. The control API never receives the old
// credential, the new credential or a filesystem path.
func runRotateKey(args []string) {
	if len(args) < 1 {
		fatalf("usage: conduit rotate-key <client> [--device name] [--apply]")
	}
	fs := flag.NewFlagSet("rotate-key", flag.ExitOnError)
	cfg := fs.String("config", config.DefaultConfigPath(), "Configuration file")
	device := fs.String("device", "", "Rotate a single device credential")
	apply := fs.Bool("apply", false, "Replace the credential and reload the running gateway")
	url := fs.String("url", "", "Primary loopback control origin")
	_ = fs.Parse(args[1:])
	if fs.NArg() != 0 {
		fatalf("unexpected arguments")
	}
	fc, err := config.LoadFile(*cfg)
	if err != nil {
		fatalf("load configuration: %v", err)
	}
	if err := rotateKey(context.Background(), fc, args[0], *device, *apply); err != nil {
		fatalf("rotate-key: %v", err)
	}
	if !*apply {
		fmt.Println("Credential can be rotated. Run again with --apply to replace it and reload Conduit.")
		return
	}
	if *url == "" {
		*url = defaultControlURL()
		if os.Getenv("CONDUIT_CONTROL_URL") == "" {
			c := fc.Listeners.Control
			if !c.IsLoopback() || c.BasicAuthKey != "" || c.CloudflareAccess != nil || c.ReadOnly {
				fatalf("key replaced on disk. Reload via SIGHUP or restart the service to revoke the old key")
			}
			scheme := "http"
			if c.TLS != nil {
				scheme = "https"
			}
			*url = scheme + "://" + c.Addr
		}
	}
	if err := requestReload(*url); err != nil {
		fatalf("credential replaced in storage, reload unconfirmed. The old key may still work. Run conduit reload or restart the service. %v", err)
	}
	fmt.Println("Credential rotated and configuration reloaded. Reconnect using the new key.")
}

func rotateKey(ctx context.Context, fc *config.FileConfig, name, device string, apply bool) error {
	cl, ok := fc.Clients[name]
	if !ok {
		return errors.New("unknown client")
	}
	if !fc.Listeners.Local.RequireAuth && len(fc.Clients) == 1 && fc.Listeners.Local.DefaultClient == name && len(cl.DeviceKeys) == 0 {
		return errors.New("the local listener allows access without a key. Set require_auth and restart before rotating")
	}
	target := cl.Key
	if device != "" {
		target = cl.DeviceKeys[device]
	}
	scheme, ref, _ := strings.Cut(strings.TrimSpace(target), ":")
	scheme = strings.ToLower(strings.TrimSpace(scheme))
	if ref == "" || (scheme != "file" && scheme != "store") {
		return errors.New("rotation requires a dedicated file: or store: reference")
	}
	var path, service, account string
	var original os.FileInfo
	if scheme == "file" {
		path = config.ExpandPath(ref)
		if !filepath.IsAbs(path) {
			return errors.New("rotation requires an absolute key file path")
		}
		info, err := os.Lstat(path)
		if err != nil || !info.Mode().IsRegular() || !statefile.Private(info) {
			return errors.New("key file must be an existing private regular file (0600)")
		}
		original = info
	} else {
		var err error
		service, account, err = secrets.SplitServiceAccount(ref)
		if err != nil || os.Getenv("CREDENTIALS_DIRECTORY") != "" {
			return errors.New("rotation requires an OS store reference without credential directory overrides")
		}
	}
	refs := []string{}
	for _, c := range fc.Clients {
		refs = append(refs, c.Key, c.UpstreamKey)
		for _, v := range c.DeviceKeys {
			refs = append(refs, v)
		}
	}
	for _, up := range fc.Upstreams {
		refs = append(refs, up.APIKey, up.ManagementKey)
	}
	for _, listener := range fc.Listeners.Controls() {
		refs = append(refs, listener.BasicAuthKey)
	}
	count := 0
	for _, r := range refs {
		kind, spec, _ := strings.Cut(strings.TrimSpace(r), ":")
		kind = strings.ToLower(strings.TrimSpace(kind))
		if scheme == "file" && kind == "file" {
			if info, err := os.Stat(config.ExpandPath(spec)); err == nil && os.SameFile(info, original) {
				count++
			}
		} else if scheme == "store" && (kind == "store" || kind == "keychain" || kind == "secret-service") {
			if svc, acct, err := secrets.SplitServiceAccount(spec); err == nil && svc == service && acct == account {
				count++
			}
		}
	}
	if count != 1 {
		return errors.New("rotation requires an unshared credential reference")
	}
	if !apply {
		return nil
	}
	key, err := secrets.GenerateHexKey()
	if err != nil {
		return err
	}
	if scheme == "store" {
		if _, err := secrets.Resolve(ctx, target); err != nil {
			return errors.New("existing key unavailable")
		}
		return secrets.Store(ctx, service, account, key)
	}
	return replacePrivateFile(path, original, []byte(key+"\n"))
}

func replacePrivateFile(path string, original os.FileInfo, data []byte) error {
	tmp, err := os.CreateTemp(filepath.Dir(path), ".conduit-*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	if _, err = tmp.Write(data); err == nil {
		err = tmp.Sync()
	}
	if closeErr := tmp.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return err
	}
	// Rotation already requires a private key. Init --force can also repair
	// a readable config. In either case reject a change since validation.
	if st, err := os.Lstat(path); err != nil || !os.SameFile(st, original) ||
		st.Mode() != original.Mode() || statefile.Private(st) != statefile.Private(original) {
		return errors.New("file changed during replacement")
	}
	return os.Rename(tmp.Name(), path)
}
