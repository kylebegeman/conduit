package proxy

import (
	"encoding/json"
	"strings"
	"sync"
	"time"

	"github.com/kylebegeman/conduit/internal/policy"
	"github.com/kylebegeman/conduit/internal/router"
	"github.com/kylebegeman/conduit/internal/telemetry"
)

// External Responses sockets have one outstanding turn. Charge creates and
// appends independently and release capacity on a terminal event, even if the
// caller keeps the connection open. Only the downstream reader writes model.
type socketPolicy struct {
	gateway        *Server
	client         *policy.Client
	upstream       *router.Upstream
	model          string
	mu             sync.Mutex
	lease          *policy.Lease
	active, failed bool
	usage, total   telemetry.TokenUsage
}

type socketCooldown struct {
	model string
	retry int
	until time.Time
}

func (*socketCooldown) Error() string { return "model cooldown" }

func (p *socketPolicy) prepare(frame []byte) ([]byte, string, error) {
	s := p.gateway
	c := p.client
	if c == nil && s.policies != nil && !s.policies.AllowsAnonymous() {
		return nil, "", errWSPolicyViolation
	}
	if c != nil && s.policies != nil {
		current, ok := s.policies.RefreshClient(c)
		if !ok || !current.AllowWebSockets || !current.AllowsRoute("responses") {
			return nil, "", errWSPolicyViolation
		}
		c = current
	}
	if c != nil && c.MaxBodyBytes > 0 && int64(len(frame)) > c.MaxBodyBytes {
		return nil, "", errWSPolicyViolation
	}
	var envelope struct {
		Type     string          `json:"type"`
		Model    string          `json:"model"`
		Response json.RawMessage `json:"response"`
	}
	if json.Unmarshal(frame, &envelope) != nil {
		return nil, "", errWSPolicyViolation
	}
	switch envelope.Type {
	case "response.cancel", "ping":
		if c != nil {
			// Emit just the control event. A duplicate type or embedded body must
			// never be able to turn a free control message into inference.
			frame, _ = json.Marshal(map[string]string{"type": envelope.Type})
		}
		return frame, "", nil
	case "response.create", "response.append":
	default:
		if c != nil {
			return nil, "", errWSPolicyViolation
		}
		return frame, envelope.Model, nil
	}
	if len(envelope.Response) != 0 && c != nil {
		return nil, "", errWSPolicyViolation
	}
	model := strings.TrimSpace(envelope.Model)
	if model == "" {
		model = p.model
	}
	if model == "" {
		return nil, "", errWSPolicyViolation
	}
	if up, err := s.router.Resolve(model); err != nil || up != p.upstream {
		return nil, "", errWSPolicyViolation
	}
	if c != nil {
		var obj map[string]json.RawMessage
		if json.Unmarshal(frame, &obj) != nil {
			return nil, "", errWSPolicyViolation
		}
		obj["model"], _ = json.Marshal(model)
		obj["type"], _ = json.Marshal(envelope.Type)
		for key := range obj {
			if (key != "model" && strings.EqualFold(key, "model")) || (key != "type" && strings.EqualFold(key, "type")) {
				return nil, "", errWSPolicyViolation
			}
		}
		frame, _ = json.Marshal(obj)
		body, _, refusal := c.ProcessJSONBody(frame, "responses")
		if refusal != nil {
			return nil, "", errWSPolicyViolation
		}
		frame = body
		if blocked, _ := s.creditPreserveBlocked(c, model, p.upstream); blocked {
			return nil, "", errWSPolicyViolation
		}
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.active {
		return nil, "", errWSPolicyViolation
	}
	if s.cooldowns != nil {
		if active, retry, until, _ := s.cooldowns.Active(model); active {
			return nil, "", &socketCooldown{model, retry, until}
		}
	}
	if s.policies != nil {
		l, refusal := s.policies.Admit(c, c.TokenReserve(len(frame)))
		if refusal != nil {
			return nil, "", errWSPolicyViolation
		}
		if !s.dispatchCheck(l, model, p.upstream)() {
			l.Settle(nil, false)
			return nil, "", errWSPolicyViolation
		}
		p.lease = l
	}
	p.model, p.active = model, true
	return frame, model, nil
}

// Responses usage is cumulative within a turn. Keep one value per counter,
// including partial usage on disconnect, and add it to the session just once.
func (p *socketPolicy) observe(msg []byte, usage telemetry.TokenUsage) {
	var event struct {
		eventOutcome
		Response eventOutcome
	}
	if json.Unmarshal(msg, &event) != nil {
		return
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if !p.active {
		return
	}
	if usage.InputTokens != nil {
		p.usage.InputTokens = usage.InputTokens
	}
	if usage.OutputTokens != nil {
		p.usage.OutputTokens = usage.OutputTokens
	}
	if usage.CacheReadTokens != nil {
		p.usage.CacheReadTokens = usage.CacheReadTokens
	}
	if usage.CacheWriteTokens != nil {
		p.usage.CacheWriteTokens = usage.CacheWriteTokens
	}
	switch event.Type {
	case "response.completed", "response.done":
		if !event.eventOutcome.failed() && !event.Response.failed() &&
			(event.Response.Status == nil || eventValue(event.Response.Status) == "completed") {
			p.finishLocked(true)
			return
		}
	case "response.failed", "response.error", "response.incomplete", "response.cancelled", "response.canceled", "error":
	default:
		return
	}
	if p.gateway.cooldowns != nil {
		p.gateway.eventCooldown(p.model, p.upstream.Name, reportedFailure(msg, ""))
	}
	p.finishLocked(false)
}

func (p *socketPolicy) finish(success bool) (telemetry.TokenUsage, bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.finishLocked(success)
	return p.total, p.failed
}

func (p *socketPolicy) finishLocked(success bool) {
	if !p.active {
		return
	}
	p.failed = p.failed || !success
	p.total.Add(p.usage)
	if p.lease != nil {
		settleUsage(p.lease, p.usage, success)
	}
	p.active, p.lease, p.usage = false, nil, telemetry.TokenUsage{}
}
