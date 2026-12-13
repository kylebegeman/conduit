package proxy

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/coder/websocket"
	"github.com/kylebegeman/conduit/internal/policy"
	"github.com/kylebegeman/conduit/internal/router"
	"github.com/kylebegeman/conduit/internal/telemetry"
)

const wsMaxMessageBytes = 32 << 20 // 32 MiB accommodates large Codex histories

var errWSPolicyViolation = errors.New("websocket policy violation")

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

	for _, up := range s.router.All() {
		if up.Embedded {
			s.embeddedSocket(w, r, client, up)
			return
		}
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

	s.externalSocket(w, r, client, up, nil, nil)
}

// A mixed configuration needs the first frame before it can resolve a model.
// External-only configurations retain their original HTTP handshake behavior.
func (s *Server) externalSocket(w http.ResponseWriter, r *http.Request, client *policy.Client, up *router.Upstream, downConn *websocket.Conn, first []byte) {
	start := time.Now()
	clientName, device, threadKey := clientLabel(client), extractDevice(r, client), extractThreadKey(r, client)
	var lease *policy.Lease
	if s.policies != nil {
		var rErr *policy.RefusalError
		lease, rErr = s.policies.Admit(client, 0)
		if rErr != nil {
			s.recordRefusal(start, r, clientName, device, threadKey, "websocket", "", rErr.HTTPStatus, rErr.Reason)
			if downConn != nil {
				_ = downConn.Close(websocket.StatusPolicyViolation, "Request denied")
				return
			}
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
		if downConn != nil {
			_ = downConn.Close(websocket.StatusInternalError, "Upstream unavailable")
			return
		}
		writeJSON(w, status, map[string]any{
			"error": map[string]any{"message": "Could not connect upstream WebSocket.", "type": "upstream_unreachable"},
		})
		return
	}
	defer func() { _ = upConn.CloseNow() }()
	upConn.SetReadLimit(wsMaxMessageBytes)

	if downConn == nil {
		downConn, err = websocket.Accept(w, r, &websocket.AcceptOptions{
			InsecureSkipVerify: true, // Origin policy already enforced by CORSConfig.Wrap
		})
		if err != nil {
			return
		}
		defer func() { _ = downConn.CloseNow() }()
		downConn.SetReadLimit(wsMaxMessageBytes)
	}

	ctx, cancel := context.WithCancel(r.Context())
	defer cancel()

	var idleTimeout time.Duration
	if s.fc != nil {
		idleTimeout = s.fc.Timeouts.StreamIdle.Duration
	}
	var idleMu sync.Mutex
	var idleTimer *time.Timer
	var idleTimedOut bool
	if idleTimeout > 0 {
		idleTimer = time.AfterFunc(idleTimeout, func() {
			idleMu.Lock()
			idleTimedOut = true
			idleMu.Unlock()
			cancel()
		})
		defer func() {
			idleMu.Lock()
			idleTimer.Stop()
			idleMu.Unlock()
		}()
	}
	touchIdle := func() {
		if idleTimer == nil {
			return
		}
		idleMu.Lock()
		idleTimer.Reset(idleTimeout)
		idleMu.Unlock()
	}

	var usage telemetry.TokenUsage
	var usageMu sync.Mutex
	var wsModel, wsRequestedTier, wsObservedTier string
	var wsRecordedTier bool
	sessionIDs := extractSessionIDs(r)

	recordWSTier := func(model, reqTier, obsTier string) {
		if s.telemetry == nil || len(sessionIDs) == 0 || model == "" || (reqTier == "" && obsTier == "") {
			return
		}
		if reqTier == "" {
			reqTier = "default"
		}
		var obsPtr *string
		if obsTier != "" {
			t := obsTier
			obsPtr = &t
		}
		dec := telemetry.ServiceTierDecision{
			Model:     model,
			Requested: reqTier,
			Effective: reqTier,
			Observed:  obsPtr,
			At:        time.Now().UnixMilli(),
		}
		for _, sid := range sessionIDs {
			s.telemetry.RecordServiceTier(sid, dec)
		}
	}

	errCh := make(chan error, 2)
	// Downstream -> Upstream (enforce client model policy + extract model & requested service_tier metadata)
	go func() {
		errCh <- pumpWS(ctx, downConn, upConn, first, touchIdle, func(msg []byte) ([]byte, error) {
			if first == nil && !bytes.Contains(msg, []byte(`"model"`)) && !bytes.Contains(msg, []byte(`"service_tier"`)) {
				return msg, nil
			}
			var env struct {
				Model       string `json:"model"`
				ServiceTier string `json:"service_tier"`
				Response    struct {
					Model string `json:"model"`
				} `json:"response"`
			}
			if err := json.Unmarshal(msg, &env); err != nil {
				if first != nil {
					return nil, errWSPolicyViolation
				}
				return msg, nil
			}
			model := strings.TrimSpace(env.Model)
			if model == "" {
				model = strings.TrimSpace(env.Response.Model)
			}
			if first != nil && model != "" {
				if resolved, err := s.router.Resolve(model); err != nil || resolved != up {
					return nil, errWSPolicyViolation
				}
			}
			if model != "" && client != nil {
				if _, rErr := client.ValidateModel(model); rErr != nil {
					return nil, fmt.Errorf("%w: %s", errWSPolicyViolation, rErr.Message)
				}
				if blocked, _ := s.creditPreserveBlocked(client, model); blocked {
					return nil, fmt.Errorf("%w: model requires credits, which client policy preserves", errWSPolicyViolation)
				}
			}
			reqTier := telemetry.ExtractServiceTier(msg)
			var prevModel, prevReq, prevObs string
			usageMu.Lock()
			if model != "" {
				if !wsRecordedTier && wsModel != "" && (wsRequestedTier != "" || wsObservedTier != "") {
					prevModel, prevReq, prevObs = wsModel, wsRequestedTier, wsObservedTier
				}
				wsModel = model
				wsRequestedTier = reqTier
				wsObservedTier = ""
				wsRecordedTier = false
			} else if reqTier != "" {
				wsRequestedTier = reqTier
				wsRecordedTier = false
			}
			usageMu.Unlock()
			if prevModel != "" {
				recordWSTier(prevModel, prevReq, prevObs)
			}
			return msg, nil
		})
	}()
	// Upstream -> Downstream (extract numeric usage counters & observed service_tier only)
	go func() {
		errCh <- pumpWS(ctx, upConn, downConn, nil, touchIdle, func(msg []byte) ([]byte, error) {
			var frameUsage telemetry.TokenUsage
			obsTier := telemetry.ExtractUsageAndServiceTier(msg, &frameUsage, true)
			var flushModel, flushReq, flushObs string
			usageMu.Lock()
			usage.Add(frameUsage)
			if obsTier != "" {
				wsObservedTier = obsTier
				if wsModel != "" {
					flushModel, flushReq, flushObs = wsModel, wsRequestedTier, wsObservedTier
					wsRecordedTier = true
				}
			}
			usageMu.Unlock()
			if flushModel != "" {
				recordWSTier(flushModel, flushReq, flushObs)
			}
			return msg, nil
		})
	}()

	pumpErr := <-errCh
	cancel()
	_ = upConn.Close(websocket.StatusNormalClosure, "")
	_ = downConn.Close(websocket.StatusNormalClosure, "")
	<-errCh

	idleMu.Lock()
	timedOut := idleTimedOut
	idleMu.Unlock()

	status := "success"
	reason := "none"
	succeeded := true
	if errors.Is(pumpErr, errWSPolicyViolation) {
		status = "refused"
		reason = "policy"
		succeeded = false
	} else if timedOut {
		status = "aborted"
		reason = "timeout"
		succeeded = false
	} else if pumpErr != nil && !isNormalWSClose(pumpErr) {
		status = "aborted"
		reason = "aborted"
		succeeded = false
	}

	usageMu.Lock()
	tot := usage.Total()
	uCopy := usage
	lastModel := wsModel
	unflushedModel, unflushedReq, unflushedObs := "", "", ""
	if !wsRecordedTier && wsModel != "" && (wsRequestedTier != "" || wsObservedTier != "") {
		unflushedModel, unflushedReq, unflushedObs = wsModel, wsRequestedTier, wsObservedTier
	}
	usageMu.Unlock()

	if unflushedModel != "" {
		recordWSTier(unflushedModel, unflushedReq, unflushedObs)
	}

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
		Model:            lastModel,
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

func pumpWS(ctx context.Context, src, dst *websocket.Conn, first []byte, onActivity func(), inspect func([]byte) ([]byte, error)) error {
	for {
		typ, data := websocket.MessageText, first
		first = nil
		var err error
		if data == nil {
			typ, data, err = src.Read(ctx)
		}
		if err != nil {
			return err
		}
		if onActivity != nil {
			onActivity()
		}
		if inspect != nil && typ == websocket.MessageText {
			out, iErr := inspect(data)
			if iErr != nil {
				_ = src.Close(websocket.StatusPolicyViolation, iErr.Error())
				return iErr
			}
			data = out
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
