package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/kylebegeman/conduit/internal/config"
	"github.com/kylebegeman/conduit/internal/policy"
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
	apply := fs.Bool("apply", false, "Replace the credential, or create a missing key file, and reload the running gateway")
	url := fs.String("url", "", "Primary loopback control origin")
	_ = fs.Parse(args[1:])
	if fs.NArg() != 0 {
		fatalf("unexpected arguments")
	}
	// A file that Conduit would not reload must not get a new key first.
	fc, err := config.LoadForServing(*cfg)
	if err != nil {
		fatalf("load configuration: %v", err)
	}
	creating := missingKeyFile(clientKeyRef(fc, args[0], *device))
	if err := rotateKey(context.Background(), fc, args[0], *device, *apply); err != nil {
		fatalf("rotate-key: %v", err)
	}
	if !*apply {
		if creating {
			fmt.Println("The key file does not exist yet. Run again with --apply to create it and reload Conduit.")
			return
		}
		fmt.Println("Credential can be rotated. Run again with --apply to replace it and reload Conduit.")
		return
	}
	if creating {
		fmt.Printf("Created a random key for %s. Only you can read its file. To copy it: %s\n",
			args[0], asTyped(clientCommand(fc, "conduit key --client", args[0], *device)+" --copy"))
	}
	if *url == "" {
		*url = defaultControlURL()
		if os.Getenv("CONDUIT_CONTROL_URL") == "" {
			c := fc.Listeners.Control
			if !c.IsLoopback() || c.BasicAuthKey != "" || c.CloudflareAccess != nil || c.ReadOnly {
				if creating {
					fmt.Println("Start or restart Conduit to use it.")
					return
				}
				fatalf("key replaced on disk. Reload via SIGHUP or restart the service to revoke the old key")
			}
			scheme := "http"
			if c.TLS != nil {
				scheme = "https"
			}
			*url = scheme + "://" + c.Addr
		}
	}
	if creating && !answersJSON(strings.TrimRight(*url, "/")+"/api/v1/health") {
		fmt.Println(asTyped("Conduit is not running. To use the key, start it with conduit serve."))
		return
	}
	if err := requestReload(*url); err != nil {
		if creating {
			fatalf("the key is saved, but Conduit does not use it yet. %v", err)
		}
		fatalf("credential replaced in storage, reload unconfirmed. The old key may still work. Run conduit reload or restart the service. %v", err)
	}
	if creating {
		fmt.Println("Conduit has reloaded and accepts it now.")
		return
	}
	fmt.Println("Credential rotated and configuration reloaded. Reconnect using the new key.")
}

func clientKeyRef(fc *config.FileConfig, name, device string) string {
	if device != "" {
		return fc.Clients[name].DeviceKeys[device]
	}
	return fc.Clients[name].Key
}

func keyScheme(ref string) (scheme, rest string) {
	scheme, rest, _ = strings.Cut(strings.TrimSpace(ref), ":")
	return strings.ToLower(strings.TrimSpace(scheme)), rest
}

// missingKeyFile reports a file: reference to a file that is not there.
func missingKeyFile(ref string) bool {
	scheme, path := keyScheme(ref)
	if scheme != "file" || !filepath.IsAbs(config.ExpandPath(path)) {
		return false
	}
	_, err := os.Lstat(config.ExpandPath(path))
	return errors.Is(err, os.ErrNotExist)
}

// clientCommand addresses a client, or one of its devices, in this configuration.
func clientCommand(fc *config.FileConfig, start, name, device string) string {
	command := start + " " + name
	if device != "" {
		command += " --device " + device
	}
	if fc.ConfigPath != config.DefaultConfigPath() {
		command += " --config " + shellWord(fc.ConfigPath)
	}
	return command
}

// rotateCommand gives a client, or one of its devices, a new random key.
func rotateCommand(fc *config.FileConfig, name, device string) string {
	return clientCommand(fc, "conduit rotate-key", name, device) + " --apply"
}

// missingKeyHint names the first client whose key file is not there, with the command for it.
func missingKeyHint(fc *config.FileConfig) string {
	for _, name := range slices.Sorted(maps.Keys(fc.Clients)) {
		for _, device := range append([]string{""}, slices.Sorted(maps.Keys(fc.Clients[name].DeviceKeys))...) {
			if missingKeyFile(clientKeyRef(fc, name, device)) {
				return ". Create the missing key: " + rotateCommand(fc, name, device)
			}
		}
	}
	return ""
}

func clientKeyRepair(fc *config.FileConfig, name, device string) string {
	ref := clientKeyRef(fc, name, device)
	if missingKeyFile(ref) {
		return "Create it: " + rotateCommand(fc, name, device)
	}
	return secretRepair(ref)
}

const shortKey = "Its key is shorter than 16 characters, so it could be guessed"

func shortKeyRepair(fc *config.FileConfig, name, device string) string {
	if scheme, _ := keyScheme(clientKeyRef(fc, name, device)); scheme == "file" || scheme == "store" {
		return "Replace it with a random one: " + rotateCommand(fc, name, device)
	}
	return "Use a random key of 32 characters or more"
}

func rotateKey(ctx context.Context, fc *config.FileConfig, name, device string, apply bool) error {
	cl, ok := fc.Clients[name]
	if !ok {
		return errors.New("unknown client")
	}
	if !fc.Listeners.Local.RequireAuth && len(fc.Clients) == 1 && fc.Listeners.Local.DefaultClient == name && len(cl.DeviceKeys) == 0 {
		return errors.New("the local listener allows access without a key. Set require_auth and restart before rotating")
	}
	target := clientKeyRef(fc, name, device)
	scheme, ref := keyScheme(target)
	if ref == "" || (scheme != "file" && scheme != "store") {
		return errors.New("rotation requires a dedicated file: or store: reference")
	}
	var path, service, account string
	var original os.FileInfo // nil while the key file does not exist
	if scheme == "file" {
		path = config.ExpandPath(ref)
		if !filepath.IsAbs(path) {
			return errors.New("rotation requires an absolute key file path")
		}
		info, err := os.Lstat(path)
		if err == nil && info.Mode().IsRegular() && statefile.Private(info) {
			original = info
		} else if !errors.Is(err, os.ErrNotExist) {
			return errors.New("key file must be a private regular file (0600)")
		}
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
			if original == nil {
				if realPath(config.ExpandPath(spec)) == realPath(path) {
					count++
				}
			} else if info, err := os.Stat(config.ExpandPath(spec)); err == nil && os.SameFile(info, original) {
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
	if original == nil {
		return writeExclusiveSnapshot(path, []byte(key+"\n"))
	}
	return replacePrivateFile(path, original, []byte(key+"\n"))
}

// realPath compares references to a file that does not exist yet, through linked folders.
func realPath(path string) string {
	if dir, err := filepath.EvalSymlinks(filepath.Dir(path)); err == nil {
		return filepath.Join(dir, filepath.Base(path))
	}
	return filepath.Clean(path)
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

// warnShortKeys tells the log which keys could be guessed, and never what they are.
func warnShortKeys(logger *slog.Logger, mgr *policy.Manager) {
	for _, k := range mgr.ShortKeys() {
		about := []any{"client", k.Client}
		if k.Device != "" {
			about = append(about, "device", k.Device)
		}
		logger.Warn("client key is shorter than 16 characters and could be guessed. See conduit doctor", about...)
	}
}
