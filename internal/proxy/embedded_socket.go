package proxy

import (
	"bufio"
	"bytes"
	"context"
	"crypto/rand"
	"encoding/json"
	"fmt"
	"net/http"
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

func (s *Server) embeddedSocket(w http.ResponseWriter, r *http.Request, client *policy.Client, up *router.Upstream) {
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
	limit := min(wsMaxMessageBytes, s.maxBodyBytes)
	if client != nil && client.MaxBodyBytes > 0 {
		limit = min(limit, client.MaxBodyBytes)
	}
	ws.SetReadLimit(limit)
	var first []byte
	if len(s.router.All()) > 1 {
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
		first = b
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
	if json.Unmarshal(frame, &msg) != nil || (msg.Type != "response.create" && msg.Type != "response.append") {
		return c.fail(ctx, 400, "invalid_request_error")
	}
	if c.client != nil {
		fresh, ok := s.policies.CurrentClient(c.client.Name)
		if !ok || !fresh.AllowWebSockets || !fresh.AllowsRoute("responses") {
			return c.fail(ctx, 403, "policy_denied")
		}
		c.client = fresh
		if fresh.MaxBodyBytes > 0 && int64(len(frame)) > fresh.MaxBodyBytes {
			return c.fail(ctx, 413, "request_too_large")
		}
	}
	if msg.Model == "" && c.model != "" {
		var obj map[string]json.RawMessage
		if json.Unmarshal(frame, &obj) != nil {
			return c.fail(ctx, 400, "invalid_request_error")
		}
		obj["model"], _ = json.Marshal(c.model)
		frame, _ = json.Marshal(obj)
	}
	body, model, refusal := c.client.ProcessJSONBody(frame, "responses")
	if refusal != nil {
		return c.fail(ctx, refusal.HTTPStatus, refusal.Type)
	}
	body, turn, err := embeddedRequest(body, model, "responses", c.client)
	if err != nil {
		return c.fail(ctx, 400, "invalid_request_error")
	}
	if up, err := s.router.Resolve(model); err != nil || up != c.up {
		return c.fail(ctx, 403, "route_changed")
	}
	if blocked, _ := s.creditPreserveBlocked(c.client, model); blocked {
		return c.fail(ctx, 429, "credits_preserve")
	}
	if active, _, _, _ := s.cooldowns.Active(model); active {
		return c.fail(ctx, 429, "cooldown")
	}
	payload, useHTTP, err := c.history.Prepare(body)
	if err != nil {
		return c.fail(ctx, 409, "replay_required")
	}
	if msg.Previous != "" || msg.Type == "response.append" || useHTTP {
		turn.Pinned = c.account
	}
	lease, refusal := s.policies.Admit(c.client, estimateTokenReserve(c.client, len(payload)))
	if refusal != nil {
		return c.fail(ctx, refusal.HTTPStatus, refusal.Type)
	}
	turn.Check = func() bool { return lease.Revalidate(model) == nil }
	c.session.Set(turn)
	defer c.session.Set(nil)
	ctx, cancel := context.WithCancel(engine.WithSession(ctx, &c.session))
	defer cancel()
	var usage telemetry.TokenUsage
	var observed string
	success := false
	defer func() {
		lease.Settle(completeUsage(usage), success)
		account, tier, attempts := turn.Result()
		if success {
			c.model = model
			if account != "" {
				c.account = account
			}
		}
		status, reason := "failed", "upstream"
		if success {
			status, reason = "success", "none"
		}
		s.recordTelemetry(telemetry.RequestRecord{
			StartedAt: start.UTC().Format(time.RFC3339), CompletedAt: time.Now().UTC().Format(time.RFC3339),
			LatencyMs: time.Since(start).Milliseconds(), Client: clientLabel(c.client), Device: extractDevice(c.request, c.client), ThreadKey: extractThreadKey(c.request, c.client),
			Method: "GET", Route: "/v1/responses", Transport: "websocket", Upstream: c.up.Name, Model: model, Status: status, Reason: reason, Attempts: attempts,
			InputTokens: usage.InputTokens, OutputTokens: usage.OutputTokens, CacheReadTokens: usage.CacheReadTokens, CacheWriteTokens: usage.CacheWriteTokens,
		})
		if s.telemetry != nil && (turn.Tier != "" || observed != "") {
			d := telemetry.ServiceTierDecision{Model: model, Requested: turn.Tier, Effective: tier, At: time.Now().UnixMilli()}
			if observed != "" {
				d.Observed = &observed
			}
			for _, id := range extractSessionIDs(c.request) {
				s.telemetry.RecordServiceTier(id, d)
			}
		}
	}()
	events := make(chan []byte)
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
			success = true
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
				Type string
				ID   string `json:"response_id"`
			}
			if json.Unmarshal(next, &interrupt) != nil || interrupt.Type != "response.interrupt" || (interrupt.ID != "" && interrupt.ID != activeID) {
				return c.fail(ctx, 409, "turn_in_progress")
			}
			if !useHTTP {
				if c.native.Write(ctx, websocket.MessageText, next) != nil {
					return false
				}
				continue
			}
			cancel()
			_ = c.local.Write(c.request.Context(), websocket.MessageText, []byte(fmt.Sprintf(`{"type":"response.interrupt.accepted","response_id":%q}`, activeID)))
			_ = c.local.Write(c.request.Context(), websocket.MessageText, []byte(fmt.Sprintf(`{"type":"response.incomplete","response":{"id":%q,"status":"incomplete","incomplete_details":{"reason":"interrupted"},"output":[]}}`, activeID)))
			return false
		case event, ok := <-events:
			if !ok {
				return c.fail(ctx, 502, "upstream_error")
			}
			idle.Reset(s.fc.Timeouts.StreamIdle.Duration)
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
			if env.Type == "response.completed" && useHTTP && c.history.Complete(event) != nil {
				return c.fail(ctx, 409, "replay_required")
			}
			if tier := telemetry.ExtractUsageAndServiceTier(event, &usage, true); tier != "" {
				observed = tier
			}
			if c.local.Write(ctx, websocket.MessageText, safeResponseEvent(event, "responses")) != nil {
				return false
			}
			switch env.Type {
			case "response.completed":
				success = true
				return true
			case "response.incomplete":
				return !useHTTP
			case "response.failed", "error":
				return false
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

func readNative(ctx context.Context, conn *websocket.Conn, events chan<- []byte) {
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
		case events <- b:
		case <-ctx.Done():
			return
		}
		switch env.Type {
		case "response.completed", "response.incomplete", "error", "response.failed":
			return
		}
	}
}

func (c *conversation) replayHTTP(ctx context.Context, payload []byte, events chan<- []byte) {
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
		event, _ := json.Marshal(map[string]any{"type": "error", "status": status, "error": publicError(status, retry, "responses")})
		select {
		case events <- event:
		case <-ctx.Done():
		}
		return
	}
	scan := bufio.NewScanner(resp.Body)
	scan.Buffer(nil, wsMaxMessageBytes)
	for scan.Scan() {
		line := scan.Text()
		if !strings.HasPrefix(line, "data:") {
			continue
		}
		value := strings.TrimSpace(strings.TrimPrefix(line, "data:"))
		if value == "[DONE]" {
			return
		}
		select {
		case events <- []byte(value):
		case <-ctx.Done():
			return
		}
	}
}
