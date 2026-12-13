package proxy

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/json"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/coder/websocket"
	"github.com/kylebegeman/conduit/internal/engine"
	"github.com/kylebegeman/conduit/internal/policy"
	"github.com/kylebegeman/conduit/internal/replay"
	"github.com/kylebegeman/conduit/internal/router"
	"github.com/kylebegeman/conduit/internal/telemetry"
)

type conversation struct {
	gateway        *Server
	request        *http.Request
	client         *policy.Client
	up             *router.Upstream
	local, native  *websocket.Conn
	session        engine.Session
	history        replay.History
	model, account string
	incoming       chan []byte
}

func (s *Server) socketReadLimit(client *policy.Client) int64 {
	limit := min(wsMaxMessageBytes, s.maxBodyBytes)
	if client != nil && client.MaxBodyBytes > 0 {
		limit = min(limit, client.MaxBodyBytes)
	}
	return limit
}

func (s *Server) routedSocket(w http.ResponseWriter, r *http.Request, client *policy.Client, multiple bool) {
	if s.policies == nil || s.policies.IsDraining() {
		w.WriteHeader(http.StatusServiceUnavailable)
		return
	}
	// The gateway CORS middleware has already checked Origin.
	ws, err := websocket.Accept(w, r, &websocket.AcceptOptions{InsecureSkipVerify: true})
	if err != nil {
		return
	}
	defer ws.CloseNow()
	ws.SetReadLimit(s.socketReadLimit(client))
	var first []byte
	up := s.router.Default()
	if multiple {
		read, cancel := context.WithTimeout(r.Context(), s.fc.Timeouts.StreamIdle.Duration)
		typ, b, err := ws.Read(read)
		cancel()
		var envelope struct{ Model string }
		if err != nil || typ != websocket.MessageText || json.Unmarshal(b, &envelope) != nil || strings.TrimSpace(envelope.Model) == "" {
			return
		}
		resolved, err := s.router.Resolve(envelope.Model)
		if err != nil {
			return
		}
		if !resolved.Embedded {
			s.externalSocket(w, r, client, resolved, ws, b)
			return
		}
		up, first = resolved, b
	}
	c := &conversation{gateway: s, request: r, client: client, up: up, local: ws, incoming: make(chan []byte)}
	defer c.closeNative()
	defer c.history.Reset()
	ctx, cancel := context.WithCancel(r.Context())
	defer cancel()
	idle := time.AfterFunc(s.fc.Timeouts.StreamIdle.Duration, cancel)
	defer idle.Stop()
	go func() {
		defer cancel()
		if first != nil {
			select {
			case c.incoming <- first:
			case <-ctx.Done():
				return
			}
		}
		for {
			typ, b, err := ws.Read(ctx)
			if err != nil || typ != websocket.MessageText {
				return
			}
			select {
			case c.incoming <- b:
			case <-ctx.Done():
				return
			}
		}
	}()
	for {
		select {
		case <-ctx.Done():
			return
		case frame := <-c.incoming:
			idle.Reset(s.fc.Timeouts.StreamIdle.Duration)
			if !c.process(ctx, frame, idle) {
				return
			}
		}
	}
}

func (c *conversation) closeNative() {
	if c.native != nil {
		c.native.CloseNow()
		c.native = nil
	}
}

func (c *conversation) fail(ctx context.Context, status int, code string) bool {
	data, _ := json.Marshal(map[string]any{"type": "error", "status": status, "error": map[string]string{"type": code, "message": http.StatusText(status) + ". Start a new turn with a complete conversation."}})
	_ = c.local.Write(ctx, websocket.MessageText, data)
	return false
}

func (c *conversation) process(ctx context.Context, frame []byte, idle *time.Timer) bool {
	s := c.gateway
	start := time.Now()
	var msg struct {
		Type     string
		Model    string
		Previous string `json:"previous_response_id"`
		Generate *bool
	}
	var model string
	refuse := func(status int, code, reason string) bool {
		s.recordRefusal(start, c.request, clientLabel(c.client), extractDevice(c.request, c.client), extractThreadKey(c.request, c.client), "websocket", model, status, reason)
		return c.fail(ctx, status, code)
	}
	if json.Unmarshal(frame, &msg) != nil || (msg.Type != "response.create" && msg.Type != "response.append") {
		return refuse(400, "invalid_request_error", "policy")
	}
	if c.client != nil {
		fresh, ok := s.policies.RefreshClient(c.client)
		if !ok || !fresh.AllowWebSockets || !fresh.AllowsRoute("responses") {
			return refuse(403, "policy_denied", "policy")
		}
		c.client = fresh
		if fresh.MaxBodyBytes > 0 && int64(len(frame)) > fresh.MaxBodyBytes {
			return refuse(413, "request_too_large", "policy")
		}
	}
	if msg.Model == "" && c.model != "" {
		var obj map[string]json.RawMessage
		if json.Unmarshal(frame, &obj) != nil {
			return refuse(400, "invalid_request_error", "policy")
		}
		obj["model"], _ = json.Marshal(c.model)
		frame, _ = json.Marshal(obj)
	}
	body, model, refusal := c.client.ProcessJSONBody(frame, "responses")
	if refusal != nil {
		return refuse(refusal.HTTPStatus, refusal.Type, refusal.Reason)
	}
	body, turn, err := embeddedRequest(body, model, "responses", c.client, true)
	if err != nil {
		return refuse(400, "invalid_request_error", "policy")
	}
	if up, err := s.router.Resolve(model); err != nil || up != c.up {
		return refuse(403, "route_changed", "policy")
	}
	if blocked, _ := s.creditPreserveBlocked(c.client, model, c.up); blocked {
		return refuse(429, "credits_preserve", "policy")
	}
	if active, _, _, _ := s.cooldowns.Active(model); active {
		return refuse(429, "cooldown", "cooldown")
	}
	payload, useHTTP, err := c.history.Prepare(body)
	if err != nil {
		return refuse(409, "replay_required", "policy")
	}
	// Only continuations depend on the prior account. A self-contained
	// reset can select an eligible alternate even when it switches to HTTP.
	if msg.Previous != "" || msg.Type == "response.append" {
		turn.Pinned = c.account
	}
	lease, refusal := s.policies.Admit(c.client, c.client.TokenReserve(len(payload)))
	if refusal != nil {
		return refuse(refusal.HTTPStatus, refusal.Type, refusal.Reason)
	}
	turn.Check = s.dispatchCheck(lease, model, c.up)
	c.session.Set(turn)
	defer c.session.Set(nil)
	ctx, cancel := context.WithCancel(engine.WithSession(ctx, &c.session))
	defer cancel()
	var usage telemetry.TokenUsage
	var observed string
	rec := telemetry.RequestRecord{
		StartedAt: start.UTC().Format(time.RFC3339), Client: clientLabel(c.client),
		Device: extractDevice(c.request, c.client), ThreadKey: extractThreadKey(c.request, c.client),
		Method: "GET", Route: "/v1/responses", Transport: "websocket", Upstream: c.up.Name,
		Model: model, Status: "failed", Reason: "upstream",
	}
	defer func() {
		rec.CompletedAt, rec.LatencyMs = time.Now().UTC().Format(time.RFC3339), time.Since(start).Milliseconds()
		rec.InputTokens, rec.OutputTokens = usage.InputTokens, usage.OutputTokens
		rec.CacheReadTokens, rec.CacheWriteTokens = usage.CacheReadTokens, usage.CacheWriteTokens
		if ctx.Err() != nil && rec.Status != "success" {
			rec.Status, rec.Reason = "aborted", "aborted"
		}
		account, tier := turn.Finish(&rec)
		settleUsage(lease, usage, rec.Status == "success")
		if rec.Status == "success" {
			c.model, c.account = model, account
		}
		if rec.Attempts > 0 {
			s.recordTier(c.request, model, turn.Tier, tier, observed)
		}
		s.recordTelemetry(rec)
	}()
	events := make(chan socketEvent)
	if useHTTP {
		c.closeNative()
		if msg.Generate != nil && !*msg.Generate {
			id := "resp_" + rand.Text()
			for _, name := range []string{"response.created", "response.completed"} {
				event := []byte(fmt.Sprintf(`{"type":%q,"response":{"id":%q,"output":[],"usage":{"input_tokens":0,"output_tokens":0}}}`, name, id))
				if name == "response.completed" && c.history.Complete(event) != nil {
					return c.fail(ctx, 409, "replay_required")
				}
				if c.local.Write(ctx, websocket.MessageText, event) != nil {
					return false
				}
			}
			zero := int64(0)
			usage.InputTokens, usage.OutputTokens = &zero, &zero
			rec.Status, rec.Reason = "success", "none"
			return true
		}
		go c.replayHTTP(ctx, payload, events)
	} else {
		if err := c.writeNative(ctx, payload); err != nil {
			return c.fail(ctx, 502, "upstream_error")
		}
		go readNative(ctx, c.native, events)
	}
	var activeID string
	for {
		select {
		case <-ctx.Done():
			return false
		case next := <-c.incoming:
			var interrupt struct {
				Type string `json:"type"`
				ID   string `json:"response_id,omitempty"`
			}
			if json.Unmarshal(next, &interrupt) != nil || interrupt.Type != "response.interrupt" || (interrupt.ID != "" && interrupt.ID != activeID) {
				return c.fail(ctx, 409, "turn_in_progress")
			}
			if !useHTTP {
				// Forward only the control fields we validated. The SDK and Go
				// may disagree about duplicate keys on the original frame.
				control, _ := json.Marshal(interrupt)
				if c.native.Write(ctx, websocket.MessageText, control) != nil {
					return false
				}
				continue
			}
			cancel()
			_ = c.local.Write(c.request.Context(), websocket.MessageText, []byte(fmt.Sprintf(`{"type":"response.interrupt.accepted","response_id":%q}`, activeID)))
			_ = c.local.Write(c.request.Context(), websocket.MessageText, []byte(fmt.Sprintf(`{"type":"response.incomplete","response":{"id":%q,"status":"incomplete","incomplete_details":{"reason":"interrupted"},"output":[]}}`, activeID)))
			return false
		case frame, ok := <-events:
			if !ok {
				return c.fail(ctx, 502, "upstream_error")
			}
			idle.Reset(s.fc.Timeouts.StreamIdle.Duration)
			event := frame.data
			result, replacement := sanitizeEvent(event, "responses", frame.name)
			if replacement != nil {
				event = replacement
				rec.HTTPStatus, rec.Reason = result.status, telemetry.FailureReason(result.status)
				s.eventCooldown(model, c.up.Name, result)
			}
			var env struct {
				Type     string
				Response struct{ ID string }
			}
			if json.Unmarshal(event, &env) != nil {
				return c.fail(ctx, 502, "invalid_upstream_event")
			}
			if env.Type == "response.created" {
				activeID = env.Response.ID
			}
			if tier := telemetry.ExtractUsageAndServiceTier(event, &usage, true); tier != "" {
				observed = tier
			}
			if result.complete && useHTTP && c.history.Complete(event) != nil {
				return c.fail(ctx, 409, "replay_required")
			}
			if c.local.Write(ctx, websocket.MessageText, event) != nil {
				rec.Status, rec.Reason = "aborted", "aborted"
				return false
			}
			switch {
			case result.complete:
				rec.Status, rec.Reason = "success", "none"
				return true
			case result.status != 0:
				return result.kind == "response.incomplete" && !useHTTP
			}
		}
	}
}

func (c *conversation) writeNative(ctx context.Context, payload []byte) error {
	if c.native == nil {
		dial, cancel := context.WithTimeout(ctx, 15*time.Second)
		defer cancel()
		// The SDK indexes its tool-call repair cache by this header.
		// Never share caller-provided cache keys across connections.
		headers := http.Header{"X-Client-Request-Id": {rand.Text()}}
		for _, name := range []string{"Originator", "OpenAI-Beta", "User-Agent", "Session_id", "Conversation_id"} {
			if c.client != nil && !c.client.Interactive && (name == "Session_id" || name == "Conversation_id") {
				continue
			}
			if v := c.request.Header.Get(name); v != "" {
				headers.Set(name, v)
			}
		}
		conn, _, err := websocket.Dial(dial, c.up.WebSocketURL("/responses"), &websocket.DialOptions{HTTPClient: c.up.Client, HTTPHeader: headers})
		if err != nil {
			return err
		}
		conn.SetReadLimit(wsMaxMessageBytes)
		c.native = conn
	}
	return c.native.Write(ctx, websocket.MessageText, payload)
}

type socketEvent struct {
	name string
	data []byte
}

func readNative(ctx context.Context, conn *websocket.Conn, events chan<- socketEvent) {
	defer close(events)
	for {
		_, b, err := conn.Read(ctx)
		if err != nil {
			return
		}
		var env struct{ Type string }
		if json.Unmarshal(b, &env) != nil {
			return
		}
		select {
		case events <- socketEvent{data: b}:
		case <-ctx.Done():
			return
		}
		switch env.Type {
		case "response.completed", "response.done", "response.incomplete", "error", "response.failed", "response.error":
			return
		}
	}
}

func (c *conversation) replayHTTP(ctx context.Context, payload []byte, events chan<- socketEvent) {
	defer close(events)
	req, err := http.NewRequestWithContext(ctx, "POST", c.up.V1URL("/responses"), bytes.NewReader(payload))
	if err != nil {
		return
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "text/event-stream")
	resp, err := c.up.Client.Do(req)
	if err != nil {
		return
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		status := resp.StatusCode
		if status < 400 || status > 599 {
			status = 502
		}
		retry := 0
		if values := resp.Header.Values("Retry-After"); len(values) == 1 && retryableStatus(status) {
			retry = retrySeconds(ParseRetryAfter(values[0], time.Now(), -1))
		}
		data := map[string]any{"type": "error", "status": status}
		if retry > 0 {
			data["headers"] = map[string]string{"Retry-After": strconv.Itoa(retry)}
		}
		event, _ := json.Marshal(data)
		select {
		case events <- socketEvent{data: event}:
		case <-ctx.Done():
		}
		return
	}
	scan := safeEventStream(resp.Body, "responses").scanner
	for scan.Scan() {
		name, data, ok := frameData(scan.Bytes())
		if !ok {
			continue
		}
		if bytes.Equal(bytes.TrimSpace(data), []byte("[DONE]")) {
			return
		}
		select {
		case events <- socketEvent{name: name, data: bytes.Clone(data)}:
		case <-ctx.Done():
			return
		}
	}
}
