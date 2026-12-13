package proxy

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"time"

	"github.com/kylebegeman/conduit/internal/policy"
	"github.com/kylebegeman/conduit/internal/router"
)

// Only explicitly configured external legacy engines use signed attribution.
// The embedded engine receives an in-process session instead.
func signedIdentity(headers http.Header, r *http.Request, up *router.Upstream, client *policy.Client) {
	if up == nil || up.Embedded || up.Kind != "cliproxyapi" || client == nil || client.NativeIdentity == "" || client.UpstreamKey == "" {
		return
	}
	var id [16]byte
	_, _ = rand.Read(id[:])
	id[6] = id[6]&0x0f | 0x40
	id[8] = id[8]&0x3f | 0x80
	uuid := fmt.Sprintf("%x-%x-%x-%x-%x", id[:4], id[4:6], id[6:8], id[8:10], id[10:])
	data, _ := json.Marshal(struct {
		Version int    `json:"version"`
		Client  string `json:"client"`
		ID      string `json:"id"`
		At      int64  `json:"at"`
		Device  string `json:"device,omitempty"`
	}{1, client.NativeIdentity, uuid, time.Now().UnixMilli(), extractDevice(r, client)})
	identity := base64.RawURLEncoding.EncodeToString(data)
	mac := hmac.New(sha256.New, []byte(client.UpstreamKey))
	_, _ = mac.Write([]byte(identity))
	headers.Set("X-Switchboard-Identity", identity)
	headers.Set("X-Switchboard-Signature", hex.EncodeToString(mac.Sum(nil)))
}
