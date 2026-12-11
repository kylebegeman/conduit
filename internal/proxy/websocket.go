package proxy

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/coder/websocket"
	"github.com/kylebegeman/conduit/internal/policy"
	"github.com/kylebegeman/conduit/internal/telemetry"
)

const wsMaxMessageBytes = 32 << 20 // 32 MiB accommodates large Codex histories

// handleResponsesWS proxies GET /v1/responses WebSocket upgrades bidirectionally
// to the resolved upstream while enforcing client WebSocket policy, concurrency
// admission, idle timeouts, and privacy-safe telemetry.
func (s *Server) handleResponsesWS(w http.ResponseWriter, r *http.Request, client *policy.Client) {
	start := time.Now()
	clientName := clientLabel(client)
	device := extractDevice(r, client)
	threadKey := extractThreadKey(r, client)

	if client != nil && (!client.AllowWebSockets || !client.AllowsRoute("responses")) {
		s.recordRefusal(start, r, clientName, device, threadKey, "websocket", "", http.StatusForbidden, "policy")
		writeJSON(w, http.StatusForbidden, map[string]any{
			"error": map[string]any{
				"message": "WebSocket upgrades are not permitted for this client.",
				"type":    "websocket_forbidden",
			},
		})
		return
	}

	var lease *policy.Lease
	if s.policies != nil {
		var rErr *policy.RefusalError
		lease, rErr = s.policies.Admit(client, 0)
		if rErr != nil {
			s.recordRefusal(start, r, clientName, device, threadKey, "websocket", "", rErr.HTTPStatus, rErr.Reason)
			writeJSON(w, rErr.HTTPStatus, map[string]any{
				"error": map[string]any{"message": rErr.Message, "type": rErr.Type},
			})
			return
		}
		defer func() {
			if lease != nil {
				lease.Settle(nil, true)
			}
		}()
	}

	// Pick upstream for OpenAI Responses WebSockets (prefer a gpt-* match if routed, else default).
	up, err := s.router.Resolve("gpt-responses")
	if err != nil {
		up = s.router.Default()
	}
	if up == nil {
		writeJSON(w, http.StatusBadGateway, map[string]any{
			"error": map[string]any{"message": "No upstream available for Responses WebSocket.", "type": "upstream_unreachable"},
		})
		return
	}

	wsURL := up.WebSocketURL("/responses")
	upHdr := make(http.Header)
	for _, h := range []string{"OpenAI-Beta", "Originator", "X-Conduit-Session", "Session_id", "Conversation_id", "User-Agent"} {
		if v := strings.TrimSpace(r.Header.Get(h)); v != "" {
			upHdr.Set(h, v)
		}
	}
	if client != nil && client.UpstreamKey != "" {
		upHdr.Set("Authorization", "Bearer "+client.UpstreamKey)
	} else if up.APIKey != "" {
		upHdr.Set("Authorization", "Bearer "+up.APIKey)
	} else if !s.requireAuthFlag && s.policies != nil && !s.policies.HasAuthClients() {
		if auth := strings.TrimSpace(r.Header.Get("Authorization")); auth != "" {
			upHdr.Set("Authorization", auth)
		}
	}

	dialCtx, dialCancel := context.WithTimeout(r.Context(), 15*time.Second)
	upConn, upResp, err := websocket.Dial(dialCtx, wsURL, &websocket.DialOptions{
		HTTPHeader: upHdr,
		HTTPClient: up.Client,
	})
	dialCancel()
	if err != nil {
		status := http.StatusBadGateway
		if upResp != nil && upResp.StatusCode >= 400 {
			status = upResp.StatusCode
		}
		if lease != nil {
			lease.Settle(nil, false)
			lease = nil
		}
		s.recordTelemetry(telemetry.RequestRecord{
			StartedAt:   start.UTC().Format(time.RFC3339),
			CompletedAt: time.Now().UTC().Format(time.RFC3339),
			LatencyMs:   time.Since(start).Milliseconds(),
			Client:      clientName,
			Device:      device,
			ThreadKey:   threadKey,
			Method:      http.MethodGet,
			Route:       "/v1/responses",
			Transport:   "websocket",
			Upstream:    up.Name,
			Status:      "failed",
			HTTPStatus:  status,
			Reason:      "upstream",
			Attempts:    1,
		})
		writeJSON(w, status, map[string]any{
			"error": map[string]any{"message": "Could not connect upstream WebSocket.", "type": "upstream_unreachable"},
		})
		return
	}
	defer func() { _ = upConn.CloseNow() }()
	upConn.SetReadLimit(wsMaxMessageBytes)

	downConn, err := websocket.Accept(w, r, &websocket.AcceptOptions{
		InsecureSkipVerify: true, // Origin policy already enforced by CORSConfig.Wrap
	})
	if err != nil {
		return
	}
	defer func() { _ = downConn.CloseNow() }()
	downConn.SetReadLimit(wsMaxMessageBytes)

	ctx, cancel := context.WithCancel(r.Context())
	defer cancel()

	var usage telemetry.TokenUsage
	var usageMu sync.Mutex

	errCh := make(chan error, 2)
	// Downstream -> Upstream
	go func() {
		errCh <- pumpWS(ctx, downConn, upConn, nil)
	}()
	// Upstream -> Downstream (extract numeric usage counters only, never prompt/response text)
	go func() {
		errCh <- pumpWS(ctx, upConn, downConn, func(msg []byte) {
			usageMu.Lock()
			telemetry.ExtractUsageFromJSON(msg, &usage)
			usageMu.Unlock()
		})
	}()

	pumpErr := <-errCh
	cancel()
	_ = upConn.Close(websocket.StatusNormalClosure, "")
	_ = downConn.Close(websocket.StatusNormalClosure, "")
	<-errCh

	status := "success"
	reason := "none"
	succeeded := true
	if pumpErr != nil && !isNormalWSClose(pumpErr) {
		status = "aborted"
		reason = "aborted"
		succeeded = false
	}

	usageMu.Lock()
	tot := usage.Total()
	uCopy := usage
	usageMu.Unlock()

	if lease != nil {
		lease.Settle(tot, succeeded)
		lease = nil
	}

	s.recordTelemetry(telemetry.RequestRecord{
		StartedAt:        start.UTC().Format(time.RFC3339),
		CompletedAt:      time.Now().UTC().Format(time.RFC3339),
		LatencyMs:        time.Since(start).Milliseconds(),
		Client:           clientName,
		Device:           device,
		ThreadKey:        threadKey,
		Method:           http.MethodGet,
		Route:            "/v1/responses",
		Transport:        "websocket",
		Upstream:         up.Name,
		Status:           status,
		HTTPStatus:       http.StatusSwitchingProtocols,
		Reason:           reason,
		Attempts:         1,
		InputTokens:      uCopy.InputTokens,
		OutputTokens:     uCopy.OutputTokens,
		CacheReadTokens:  uCopy.CacheReadTokens,
		CacheWriteTokens: uCopy.CacheWriteTokens,
	})
}

func pumpWS(ctx context.Context, src, dst *websocket.Conn, sniff func([]byte)) error {
	for {
		typ, data, err := src.Read(ctx)
		if err != nil {
			return err
		}
		if sniff != nil && typ == websocket.MessageText {
			sniff(data)
		}
		if err := dst.Write(ctx, typ, data); err != nil {
			return err
		}
	}
}

func isNormalWSClose(err error) bool {
	if err == nil || errors.Is(err, context.Canceled) {
		return true
	}
	status := websocket.CloseStatus(err)
	return status == websocket.StatusNormalClosure || status == websocket.StatusGoingAway
}
