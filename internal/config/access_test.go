package config

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestProtectedControlConfiguration(t *testing.T) {
	fc := &FileConfig{Upstreams: map[string]UpstreamConfig{"local": {URL: "http://127.0.0.1:8000"}}}
	fc.Listeners.Control.Addr = "127.0.0.1:8318"
	fc.Listeners.AdditionalControls = []ControlListenerConfig{{Addr: "0.0.0.0:9418", BasicAuthKey: "env:CONDUIT_TEST_PASSWORD", TLS: &ControlTLSConfig{CertFile: "cert", KeyFile: "key"}}}
	fc.Clients = map[string]ClientConfig{"ci": {DeviceKeys: map[string]string{"build": "env:BUILD_SECRET"}}}
	fc.ApplyDefaults()
	if err := fc.Validate(); err != nil {
		t.Fatal(err)
	}
	data, _ := json.Marshal(fc)
	if strings.Contains(string(data), "CONDUIT_TEST_PASSWORD") || strings.Contains(string(data), "BUILD_SECRET") {
		t.Fatal("secret references leaked to JSON")
	}
	for _, c := range []ControlListenerConfig{{Addr: "127.0.0.1:8318", BasicAuthKey: "env:TEST"}, {Addr: "0.0.0.0:9400"}, {Addr: "127.0.0.1:9400"}, {Addr: "0.0.0.0:9400", BasicAuthKey: "env:TEST"}, {Addr: "127.0.0.1:9400", BasicAuthKey: "env"}} {
		fc.Listeners.AdditionalControls[0] = c
		if err := fc.Validate(); err == nil {
			t.Errorf("unsafe configuration accepted for %s", c.Addr)
		}
	}
}
