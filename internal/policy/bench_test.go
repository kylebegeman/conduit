package policy

import (
	"bytes"
	"context"
	"fmt"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/kylebegeman/conduit/internal/config"
)

func newBenchManager(b *testing.B, persistent bool) *Manager {
	b.Helper()
	stateDir := ""
	if persistent {
		stateDir = b.TempDir()
	}
	allowed := []string{"gpt-6.2-sol", "gpt-6-luna", "gemini-4-neon", "claude-opus-4-6"}
	fc := &config.FileConfig{
		Version:  1,
		StateDir: stateDir,
		Listeners: config.ListenersConfig{
			Local: config.LocalListenerConfig{Addr: "127.0.0.1:8317", DefaultClient: "personal"},
		},
		Upstreams: map[string]config.UpstreamConfig{
			"cliproxy": {Kind: "cliproxyapi", URL: "http://127.0.0.1:8316"},
		},
		Resources: config.ResourcesConfig{
			MaxConcurrent:       128,
			InteractiveReserved: 16,
		},
		Clients: map[string]config.ClientConfig{
			"personal": {
				Key:                  "bench-key-personal",
				Interactive:          true,
				AllowedModels:        &allowed,
				ForbidModelSubstring: []string{"legacy", "deprecated"},
				ProviderPins:         map[string]string{"gpt-*": "office-codex/", "gemini-*": "app-ag/"},
				MaxConcurrent:        128,
				RequestsPerDay:       10_000_000,
				TokensPerDay:         10_000_000_000,
				MaxOutputTokens:      4096,
			},
			"app-a": {
				Key:                  "bench-key-app-a",
				Interactive:          false,
				AllowedModels:        &allowed,
				ForbidModelSubstring: []string{"claude"},
				ProviderPins:         map[string]string{"gpt-*": "office-codex/"},
				MaxConcurrent:        64,
				RequestsPerDay:       10_000_000,
				TokensPerDay:         10_000_000_000,
				MaxOutputTokens:      2048,
			},
			"app-b": {
				Key:             "bench-key-app-b",
				Interactive:     false,
				AllowedModels:   &allowed,
				MaxConcurrent:   64,
				RequestsPerDay:  10_000_000,
				TokensPerDay:    10_000_000_000,
				MaxOutputTokens: 2048,
			},
			"app-c": {
				Key:             "bench-key-app-c",
				Interactive:     true,
				MaxConcurrent:   64,
				RequestsPerDay:  10_000_000,
				TokensPerDay:    10_000_000_000,
				MaxOutputTokens: 4096,
			},
		},
	}
	fc.ApplyDefaults()
	mgr, err := NewManager(context.Background(), fc, nil)
	if err != nil {
		b.Fatal(err)
	}
	return mgr
}

func BenchmarkPolicyAdmitSettlePersistent(b *testing.B) {
	mgr := newBenchManager(b, true)
	actual := int64(512)
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		cl, ok := mgr.Authenticate("bench-key-personal")
		if !ok {
			b.Fatal("auth failed")
		}
		lease, rErr := mgr.Admit(cl, 2048)
		if rErr != nil {
			b.Fatalf("admit: %v", rErr)
		}
		lease.Settle(&actual, true)
	}
}

func BenchmarkPolicyAdmitSettleParallel(b *testing.B) {
	mgr := newBenchManager(b, true)
	keys := []string{"bench-key-personal", "bench-key-app-a", "bench-key-app-b", "bench-key-app-c"}
	var workerSeq atomic.Uint64
	actual := int64(512)
	b.SetParallelism(4)
	b.ReportAllocs()
	b.ResetTimer()
	b.RunParallel(func(pb *testing.PB) {
		k := keys[int(workerSeq.Add(1)-1)%len(keys)]
		for pb.Next() {
			cl, ok := mgr.Authenticate(k)
			if !ok {
				b.Fatal("auth failed")
			}
			lease, rErr := mgr.Admit(cl, 2048)
			if rErr != nil {
				b.Fatalf("admit: %v", rErr)
			}
			lease.Settle(&actual, true)
		}
	})
}

func buildLargeChatPayload(sizeBytes int) []byte {
	var buf bytes.Buffer
	buf.WriteString(`{"model":"gpt-6.2-sol","max_completion_tokens":1024,"temperature":0.2,"stream":true,"messages":[`)
	msgCount := max(4, sizeBytes/1024)
	chunk := strings.Repeat("Structured multi-turn prompt content with code and instructions. ", 14)
	for i := 0; i < msgCount; i++ {
		if i > 0 {
			buf.WriteByte(',')
		}
		role := "user"
		if i%2 == 1 {
			role = "assistant"
		}
		fmt.Fprintf(&buf, `{"role":%q,"content":%q}`, role, chunk)
	}
	buf.WriteString(`]}`)
	return buf.Bytes()
}

func BenchmarkProcessJSONBody64KB(b *testing.B) {
	raw := buildLargeChatPayload(64 * 1024)
	allowed := []string{"gpt-6.2-sol", "gpt-6-luna", "gemini-4-neon"}

	b.Run("Passthrough", func(b *testing.B) {
		var cl *Client
		b.SetBytes(int64(len(raw)))
		b.ReportAllocs()
		for i := 0; i < b.N; i++ {
			_, m, rErr := cl.ProcessJSONBody(raw, "chat")
			if rErr != nil || m != "gpt-6.2-sol" {
				b.Fatalf("unexpected: m=%q err=%v", m, rErr)
			}
		}
	})

	b.Run("PolicyInspect", func(b *testing.B) {
		cl := &Client{
			Name:                 "personal",
			AllowedModels:        &allowed,
			ForbidModelSubstring: []string{"claude", "deprecated"},
			MaxOutputTokens:      4096,
			StrictRoutingFields:  true,
		}
		b.SetBytes(int64(len(raw)))
		b.ReportAllocs()
		for i := 0; i < b.N; i++ {
			_, m, rErr := cl.ProcessJSONBody(raw, "chat")
			if rErr != nil || m != "gpt-6.2-sol" {
				b.Fatalf("unexpected: m=%q err=%v", m, rErr)
			}
		}
	})

	b.Run("Canonicalize", func(b *testing.B) {
		cl := &Client{
			Name:                 "app",
			AllowedModels:        &allowed,
			ForbidModelSubstring: []string{"claude"},
			ProviderPins:         map[string]string{"gpt-*": "office-codex/"},
			MaxOutputTokens:      2048,
			CanonicalizeJSON:     true,
		}
		b.SetBytes(int64(len(raw)))
		b.ReportAllocs()
		for i := 0; i < b.N; i++ {
			out, m, rErr := cl.ProcessJSONBody(raw, "chat")
			if rErr != nil || m != "gpt-6.2-sol" || len(out) == 0 {
				b.Fatalf("unexpected: m=%q err=%v len=%d", m, rErr, len(out))
			}
		}
	})
}
