package proxy

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/coder/websocket"
	"github.com/kylebegeman/conduit/internal/engine"
	"github.com/kylebegeman/conduit/internal/jsonscan"
	"github.com/kylebegeman/conduit/internal/policy"
	"github.com/kylebegeman/conduit/internal/replay"
	"github.com/kylebegeman/conduit/internal/router"
	"github.com/kylebegeman/conduit/internal/telemetry"
)

// Responses sockets have a one-hour lifetime. Leave room for a long generation
// and rotate only between turns, never on a timer during a stream.
const nativeSocketMaxAge = 55 * time.Minute

type conversation struct {
	gateway        *Server
	request        *http.Request
	client         *policy.Client
	up             *router.Upstream
	local, native  *websocket.Conn
	nativeSince    time.Time
	session        engine.Session
	history        replay.History
	model, account string
	lastResponse   [sha256.Size]byte
	recoveryModel  string
	incoming       chan []byte
}

func (s *Server) socketReadLimit(client *policy.Client) int64 {
	limit := min(replay.MaxBytes, s.maxBodyBytes)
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
		c.nativeSince = time.Time{}
	}
}

func socketError(status int, detail map[string]any, retry int, until time.Time) []byte {
	out := map[string]any{"type": "error", "status": status, "error": detail}
	if retry > 0 {
		headers := map[string]string{"Retry-After": strconv.Itoa(retry)}
		if !until.IsZero() {
			headers["X-Conduit-Cooldown-Until"] = until.UTC().Format(time.RFC3339Nano)
			detail["cooldown_until"] = headers["X-Conduit-Cooldown-Until"]
		}
		out["headers"] = headers
		detail["retry_after_secs"] = retry
	}
	data, _ := json.Marshal(out)
	return data
}

func (c *conversation) fail(ctx context.Context, status int, code string) bool {
	detail := map[string]any{"type": code, "message": http.StatusText(status) + ". Start a new turn with a complete conversation."}
	if status >= 500 {
		detail["message"] = "The response could not be verified. Check for completed work before retrying."
	}
	_ = c.local.Write(ctx, websocket.MessageText, socketError(status, detail, 0, time.Time{}))
	return false
}

type responseInterrupt struct {
	Type string `json:"type"`
	ID   string `json:"response_id,omitempty"`
	Mode string `json:"mode,omitempty"`
}

func (i *responseInterrupt) parse(frame []byte) bool {
	if json.Unmarshal(frame, i) != nil || i.Type != "response.interrupt" {
		return false
	}
	if i.Mode != "discard_partial_items" {
		i.Mode = ""
	}
	return true
}

func (c *conversation) lateInterrupt(id string) bool {
	return id != "" && sha256.Sum256([]byte(id)) == c.lastResponse
}

// The sanitized event drops the ID and can display "interrupted" for an
// unknown reason. Check the original terminal against the forwarded target.
func confirmedInterrupt(data []byte, id string) bool {
	if strings.TrimSpace(id) == "" {
		return false
	}
	top := refusalFields(data, "type", "response", "response_id", "sequence_number", "event_id")
	if eventValue(top["type"]) != "response.incomplete" {
		return false
	}
	if other, _ := decodeSimpleJSONString(top["response_id"]); top["response_id"] != nil && other != id {
		return false
	}
	// Allow ordinary response metadata and partial output, but reject
	// conflicting outcomes and duplicate evidence.
	response := top["response"]
	var responseID, details []byte
	valid := true
	ok, _, _ := jsonscan.WalkObject(response, func(key []byte, start, end int) {
		value := response[start:end]
		switch strings.ToLower(string(key)) {
		case "id":
			valid = valid && responseID == nil
			responseID = value
		case "incomplete_details":
			valid = valid && details == nil
			details = value
		case "status":
			valid = valid && eventValue(value) == "incomplete"
		case "error":
			valid = valid && string(value) == "null"
		case "code", "status_code", "type":
			valid = false
		}
	})
	got, _ := decodeSimpleJSONString(responseID)
	return ok && valid && got == id && eventValue(refusalFields(details, "reason")["reason"]) == "interrupted"
}

func (c *conversation) interrupted(activeID string) bool {
	_ = c.local.Write(c.request.Context(), websocket.MessageText, []byte(fmt.Sprintf(`{"type":"response.interrupt.accepted","response_id":%q}`, activeID)))
	_ = c.local.Write(c.request.Context(), websocket.MessageText, []byte(fmt.Sprintf(`{"type":"response.incomplete","response":{"id":%q,"status":"incomplete","incomplete_details":{"reason":"interrupted"},"output":[]}}`, activeID)))
	return false
}

func (c *conversation) lost(ctx context.Context, rec *telemetry.RequestRecord, native bool) bool {
	if ctx.Err() != nil {
		return false
	}
	rec.ErrorCode = "upstream_interrupted"
	if native {
		rec.ErrorCode = "upstream_websocket_lost"
	}
	detail := publicErrorFor(502, 0, "responses", rec.ErrorCode)
	if !native {
		detail["message"] = "The response stream ended early. Check for completed work before retrying."
	}
	data, _ := json.Marshal(map[string]any{"type": "error", "status": 502, "error": detail})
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
		ID       string `json:"response_id"`
		Generate *bool
	}
	var model string
	recovering := c.recoveryModel != ""
	rec := telemetry.RequestRecord{
		StartedAt: start.UTC().Format(time.RFC3339), Client: clientLabel(c.client),
		Method: "GET", Route: "/v1/responses", Transport: "websocket",
	}
	var retry int
	var until time.Time
	message := ""
	refuse := func(status int, code, reason string) bool {
		rec.Device, rec.ThreadKey = extractDevice(c.request, c.client), extractThreadKey(c.request, c.client)
		rec.Status, rec.Reason, rec.HTTPStatus, rec.Model = "refused", reason, status, model
		rec.CompletedAt, rec.LatencyMs = time.Now().UTC().Format(time.RFC3339), time.Since(start).Milliseconds()
		if recovering {
			rec.ErrorCode, rec.Recovery = code, "failed"
		}
		s.recordTelemetry(rec)
		if retry > 0 || message != "" {
			detail := publicErrorFor(status, retry, "responses", code)
			switch {
			case message != "":
				detail["message"] = message
			case code != poolStarting && code != usageCheckPending:
				detail["type"] = code
			}
			_ = c.local.Write(ctx, websocket.MessageText, socketError(status, detail, retry, until))
			return false
		}
		return c.fail(ctx, status, code)
	}
	if json.Unmarshal(frame, &msg) != nil {
		return refuse(400, "invalid_request_error", "policy")
	}
	if msg.Type == "response.interrupt" && c.lateInterrupt(msg.ID) {
		return true
	}
	if msg.Type != "response.create" && msg.Type != "response.append" {
		return refuse(400, "invalid_request_error", "policy")
	}
	rec.Continuation = msg.Previous != "" || msg.Type == "response.append"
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
	// Same-socket replacements keep the previous account. Ordinary
	// self-contained resets can select an eligible alternate.
	if rec.Continuation || recovering {
		turn.Pinned = c.account
	}
	ready := s.pool.WaitForInitialCheck(ctx)
	var unread time.Duration
	move := false
	if held, _, _, _ := s.cooldowns.Active(model); ready && !held {
		move = s.mustMove != nil && s.mustMove(turn)
		if move && recovering {
			// This one brings the whole conversation, so any account will do.
			move, turn.Pinned, c.account = false, "", ""
		}
		if !move {
			if after, waiting := s.pool.WaitForReading(ctx, turn.Route()); waiting {
				unread = after
				// Another account may have become free, or may be readable sooner.
				move = s.mustMove != nil && rec.Continuation && !recovering && s.mustMove(turn)
				free := turn.Route()
				free.Account = ""
				if sooner, waiting := s.pool.AwaitsReading(free, s.cooldowns.nowFn()); waiting {
					unread = min(unread, sooner)
				}
			}
		}
	}
	if ctx.Err() != nil {
		return false
	}
	// An interrupt may have arrived while a collection was running.
	// Honor it before reserving a turn or sending anything to the provider.
pending:
	for {
		select {
		case next := <-c.incoming:
			var interrupt responseInterrupt
			if !interrupt.parse(next) {
				return refuse(409, "turn_in_progress", "policy")
			}
			if c.lateInterrupt(interrupt.ID) {
				continue
			}
			if interrupt.ID != "" {
				return refuse(409, "turn_in_progress", "policy")
			}
			rec.Device, rec.ThreadKey = extractDevice(c.request, c.client), extractThreadKey(c.request, c.client)
			rec.Model, rec.Status, rec.Reason, rec.ErrorCode = model, "aborted", "aborted", "interrupted"
			rec.CompletedAt, rec.LatencyMs = time.Now().UTC().Format(time.RFC3339), time.Since(start).Milliseconds()
			s.recordTelemetry(rec)
			return c.interrupted("")
		default:
			break pending
		}
	}
	if !ready {
		rec.ErrorCode, retry = poolStarting, 1
		return refuse(503, poolStarting, "maintenance")
	}
	if message = s.missingAccount(model); message != "" {
		rec.ErrorCode = modelNotFound
		return refuse(400, modelNotFound, "policy")
	}
	if active, seconds, deadline, _ := s.cooldowns.Active(model); active {
		retry, until = seconds, deadline
		return refuse(429, "cooldown", "cooldown")
	}
	// askAgain has the client send the whole conversation, which any account can take. No
	// dispatch or reservation has taken place.
	askAgain := func(reason string) bool {
		rec.Device, rec.ThreadKey = extractDevice(c.request, c.client), extractThreadKey(c.request, c.client)
		rec.Model, rec.Upstream = model, c.up.Name
		rec.Status, rec.Reason, rec.HTTPStatus = "refused", reason, 409
		rec.ErrorCode, rec.Recovery = missingPrevious, "requested"
		rec.CompletedAt, rec.LatencyMs = time.Now().UTC().Format(time.RFC3339), time.Since(start).Milliseconds()
		s.recordTelemetry(rec)
		c.requestFullInput(model)
		return c.local.Write(ctx, websocket.MessageText, continuationError(409, nil, true)) == nil
	}
	if move {
		c.account = "" // Let the replacement go to the next account.
		return askAgain("policy")
	}
	if unread > 0 {
		rec.ErrorCode, retry = usageCheckPending, retrySeconds(unread)
		return refuse(503, usageCheckPending, "maintenance")
	}
	if blocked, seconds := s.creditPreserveBlocked(c.client, model, c.up); blocked {
		retry = seconds
		return refuse(429, "credits_preserve", "policy")
	}
	rec.Device, rec.ThreadKey = extractDevice(c.request, c.client), extractThreadKey(c.request, c.client)
	rec.Model, rec.Upstream, rec.Status, rec.Reason = model, c.up.Name, "failed", "upstream"
	originalSize := len(body)
	body = compressToolImages(ctx, c.client, body)
	now := s.cooldowns.nowFn()
	if !c.nativeSince.IsZero() && now.Sub(c.nativeSince) >= nativeSocketMaxAge {
		// A previous_response_id belongs to the old socket. Let Prepare
		// request full input before reserving or dispatching a delta.
		c.closeNative()
		c.history.Reset()
		s.log.Info("responses_socket_rotated", "continuation", rec.Continuation)
	}
	prepare := c.history.Prepare
	if recovering {
		if c.recoveryModel != model {
			return refuse(409, "replay_required", "policy")
		}
		prepare = c.history.PrepareReplacement
	}
	payload, useHTTP, err := prepare(body)
	if err == replay.ErrUnavailable && rec.Continuation && !recovering {
		// A reconnected client can replace the missing parent with its own full input.
		return askAgain("history")
	}
	if err != nil {
		return refuse(409, "replay_required", "policy")
	}
	lease, refusal := s.policies.Admit(c.client, c.client.TokenReserve(len(payload)+originalSize-len(body)))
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
	defer func() {
		rec.CompletedAt, rec.LatencyMs = time.Now().UTC().Format(time.RFC3339), time.Since(start).Milliseconds()
		rec.InputTokens, rec.OutputTokens = usage.InputTokens, usage.OutputTokens
		rec.CacheReadTokens, rec.CacheWriteTokens = usage.CacheReadTokens, usage.CacheWriteTokens
		if ctx.Err() != nil && rec.Status != "success" && rec.ErrorCode == "" {
			rec.Status, rec.Reason = "aborted", "aborted"
		}
		account, tier := turn.Finish(&rec)
		// The SDK can translate our local WebSocket to HTTP. Only age a
		// session once it has actually used a provider WebSocket.
		if n := len(rec.RouteAttempts); c.native != nil && n > 0 {
			if rec.RouteAttempts[n-1].Transport != "websocket" {
				c.nativeSince = time.Time{}
			} else if c.nativeSince.IsZero() {
				c.nativeSince = now
			}
		}
		if recovering {
			c.recoveryModel = ""
			rec.Recovery = "failed"
			if rec.Status == "success" {
				rec.Recovery = "succeeded"
			}
		}
		settleTurn(lease, usage, &rec)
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
		go c.replayHTTP(ctx, payload, turn, events)
	} else {
		if err := c.writeNative(ctx, payload); err != nil {
			return c.lost(ctx, &rec, true)
		}
		go readNative(ctx, c.native, events)
	}
	var activeID, interruptID string
	canRecover := !useHTTP && rec.Continuation
	var eventSeen, outputSeen bool
	var interruptSent, interruptAccepted bool
	for {
		select {
		case <-ctx.Done():
			return false
		case next := <-c.incoming:
			var interrupt responseInterrupt
			if !interrupt.parse(next) {
				return c.fail(ctx, 409, "turn_in_progress")
			}
			if interrupt.ID != "" && interrupt.ID != activeID {
				if c.lateInterrupt(interrupt.ID) {
					continue
				}
				return c.fail(ctx, 409, "turn_in_progress")
			}
			canRecover = false
			if !useHTTP {
				if interruptSent {
					continue
				}
				// Forward only the control fields we validated. The SDK and Go
				// may disagree about duplicate keys on the original frame.
				interrupt.ID = activeID
				control, _ := json.Marshal(interrupt)
				if c.native.Write(ctx, websocket.MessageText, control) != nil {
					return false
				}
				interruptSent = true
				interruptID = activeID
				continue
			}
			rec.Status, rec.Reason, rec.ErrorCode = "aborted", "aborted", "interrupted"
			cancel()
			return c.interrupted(activeID)
		case frame, ok := <-events:
			if rec.Continuation && activeID == "" && !outputSeen && !interruptSent {
				// An account can run out between turns. The provider refused
				// this one before it started, so nothing can be paid twice.
				const status = http.StatusTooManyRequests
				limited, another := turn.Limited()
				if limited && another {
					rec.HTTPStatus, rec.Reason = status, telemetry.FailureReason(status)
					rec.ErrorCode, rec.Recovery = classifyError(status).code, "requested"
					c.requestFullInput(model)
					c.account = "" // Let the replacement go to the next account.
					return c.local.Write(ctx, websocket.MessageText, continuationError(409, nil, true)) == nil
				}
				// The engine may close the connection without a word.
				if limited && !ok {
					frame.data, ok = socketError(status, publicErrorFor(status, 0, "responses", ""), 0, time.Time{}), true
				}
			}
			if !ok {
				return c.lost(ctx, &rec, !useHTTP)
			}
			idle.Reset(s.fc.Timeouts.StreamIdle.Duration)
			event := frame.data
			result, replacement := sanitizeEvent(event, "responses", frame.name)
			if replacement != nil {
				if !useHTTP && result.codeSource != "" && s.log != nil {
					s.log.Info("responses_invalid_request", "field", result.field, "code_source", result.codeSource,
						"continuation", rec.Continuation, "prior_event", eventSeen, "output_seen", outputSeen)
				}
				event = replacement
				rec.HTTPStatus, rec.Reason = result.status, telemetry.FailureReason(result.status)
				rec.ErrorCode = result.code
				if result.kind == "response.incomplete" {
					rec.HTTPStatus = 0
					// The terminal itself can confirm a stop. Socket reuse
					// still requires the separate acceptance below.
					if result.code == "interrupted" && interruptID == activeID && confirmedInterrupt(frame.data, interruptID) {
						rec.Status, rec.Reason = "aborted", "aborted"
					}
				}
				if _, waiting := turn.AwaitsReading(); waiting && result.status == http.StatusServiceUnavailable {
					rec.ErrorCode = usageCheckPending
				} else {
					s.eventCooldown(model, c.up.Name, result)
				}
			}
			var env struct {
				Type       string
				Sequence   *uint64 `json:"sequence_number"`
				ResponseID string  `json:"response_id"`
				Response   struct{ ID string }
			}
			if json.Unmarshal(event, &env) != nil {
				return c.fail(ctx, 502, "invalid_upstream_event")
			}
			eventSeen = true
			switch env.Type {
			case "response.created":
				activeID = env.Response.ID
			case "response.interrupt.accepted":
				if interruptSent && activeID != "" && env.ResponseID == activeID {
					interruptAccepted = true
				} else {
					interruptID = ""
				}
			case "response.output_item.added", "response.output_item.done", "response.output_text.delta", "response.function_call_arguments.delta":
				outputSeen = true
			}
			if tier := telemetry.ExtractUsageAndServiceTier(event, &usage, true); tier != "" {
				observed = tier
			}
			if result.code == missingPrevious {
				confirmed := canRecover && confirmedMissingPrevious(frame.data)
				event = continuationError(result.status, env.Sequence, confirmed)
				if confirmed {
					c.requestFullInput(model)
					rec.Recovery = "requested"
				}
			}
			canRecover = false
			if result.complete && useHTTP && c.history.Complete(event) != nil {
				return c.fail(ctx, 409, "replay_required")
			}
			if result.complete || result.kind == "response.incomplete" {
				if env.Response.ID != "" {
					activeID = env.Response.ID
				}
				c.lastResponse = sha256.Sum256([]byte(activeID))
				// Completion can overtake an interrupt rejection. Retire that
				// socket before another create can inherit the delayed error.
				// A delta will request full input before admission or dispatch.
				if interruptSent && !interruptAccepted {
					c.closeNative()
					c.history.Reset()
					if s.log != nil {
						s.log.Info("responses_interrupt_unacknowledged", "terminal", env.Type)
					}
				}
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
				return rec.Recovery == "requested" || result.kind == "response.incomplete" && !useHTTP
			}
		}
	}
}

// Drop the failed SDK connection before accepting one full replacement.
// The gateway never resubmits a frame. The new create passes the normal
// policy, account, size and budget checks, even after a configuration reload.
func (c *conversation) requestFullInput(model string) {
	c.closeNative()
	c.history.Reset()
	c.recoveryModel = model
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
		conn.SetReadLimit(wsMaxUpstreamMessageBytes)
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

func (c *conversation) replayHTTP(ctx context.Context, payload []byte, turn *engine.Turn, events chan<- socketEvent) {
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
		retry := retrySeconds(responseRetryDelay(resp, turn, time.Now()))
		code := httpFailureCode(status, "responses", resp.Body)
		detail := publicErrorFor(status, retry, "responses", code)
		if message := signedOutMessage(status, turn.Model); message != "" {
			detail["message"] = message
		}
		event := socketError(status, detail, retry, time.Time{})
		select {
		case events <- socketEvent{data: event}:
		case <-ctx.Done():
		}
		return
	}
	stream := safeEventStream(resp.Body, "responses")
	defer stream.release()
	scan := stream.scanner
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
