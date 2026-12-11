package telemetry

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"math"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"
)

const (
	MaxTrafficRecords = 500
	MaxActivityEvents = 250
	MaxRouteAttempts  = 16
)

// RouteAttempt records one upstream attempt without prompts or credentials.
type RouteAttempt struct {
	Upstream         string `json:"upstream"`
	Status           string `json:"status"` // success | failed
	Transport        string `json:"transport"`
	Reason           string `json:"reason"` // none | authentication | rate-limit | upstream
	HTTPStatus       int    `json:"httpStatus,omitempty"`
	LatencyMs        int64  `json:"latencyMs"`
	InputTokens      *int64 `json:"inputTokens"`
	OutputTokens     *int64 `json:"outputTokens"`
	CacheReadTokens  *int64 `json:"cacheReadTokens"`
	CacheWriteTokens *int64 `json:"cacheWriteTokens"`
}

// RequestRecord stores privacy-safe metadata for a single completed request.
// Prompts, response text, and credentials are never stored.
type RequestRecord struct {
	ID               string         `json:"id"`
	StartedAt        string         `json:"startedAt"`
	CompletedAt      string         `json:"completedAt"`
	LatencyMs        int64          `json:"latencyMs"`
	Client           string         `json:"client"`
	Device           string         `json:"device,omitempty"`
	ThreadKey        string         `json:"threadKey,omitempty"`
	Method           string         `json:"method"`
	Route            string         `json:"route"`
	Transport        string         `json:"transport"` // http | websocket
	Upstream         string         `json:"upstream,omitempty"`
	Model            string         `json:"model,omitempty"`
	Status           string         `json:"status"` // success | failed | refused | aborted
	HTTPStatus       int            `json:"httpStatus"`
	Reason           string         `json:"reason"` // none | policy | concurrency | requests | tokens | cooldown | maintenance | authentication | rate-limit | upstream | aborted
	Attempts         int            `json:"attempts"`
	Failovers        int            `json:"failovers"`
	InputTokens      *int64         `json:"inputTokens"`
	OutputTokens     *int64         `json:"outputTokens"`
	CacheReadTokens  *int64         `json:"cacheReadTokens"`
	CacheWriteTokens *int64         `json:"cacheWriteTokens"`
	RouteAttempts    []RouteAttempt `json:"routeAttempts,omitempty"`
}

// ActivityEvent records bounded operational events (no secrets or prompts).
type ActivityEvent struct {
	ID       string `json:"id"`
	At       string `json:"at"`
	Severity string `json:"severity"` // info | warn | error
	Category string `json:"category"` // system | cooldown | policy | client | upstream
	Title    string `json:"title"`
	Detail   string `json:"detail,omitempty"`
	Model    string `json:"model,omitempty"`
	Client   string `json:"client,omitempty"`
	Upstream string `json:"upstream,omitempty"`
}

// TokenUsage holds extracted numeric counters; nil fields remain unknown (not zero).
type TokenUsage struct {
	InputTokens      *int64
	OutputTokens     *int64
	CacheReadTokens  *int64
	CacheWriteTokens *int64
}

// Total returns input + output when both are known (or nil if neither is reported).
func (u TokenUsage) Total() *int64 {
	if u.InputTokens == nil && u.OutputTokens == nil {
		return nil
	}
	var sum int64
	if u.InputTokens != nil {
		sum += *u.InputTokens
	}
	if u.OutputTokens != nil {
		sum += *u.OutputTokens
	}
	return &sum
}

// Add accumulates non-nil counters from other into u (used for multi-turn WebSockets).
func (u *TokenUsage) Add(other TokenUsage) {
	if u == nil {
		return
	}
	addPtr := func(dst **int64, src *int64) {
		if src == nil || *src < 0 {
			return
		}
		if *dst == nil {
			v := *src
			*dst = &v
			return
		}
		v := **dst + *src
		*dst = &v
	}
	addPtr(&u.InputTokens, other.InputTokens)
	addPtr(&u.OutputTokens, other.OutputTokens)
	addPtr(&u.CacheReadTokens, other.CacheReadTokens)
	addPtr(&u.CacheWriteTokens, other.CacheWriteTokens)
}

// HashThreadKey derives an opaque short fingerprint from a thread/session identifier.
func HashThreadKey(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return ""
	}
	sum := sha256.Sum256([]byte("conduit-thread:" + trimmed))
	return "th_" + hex.EncodeToString(sum[:6])
}

// Store maintains bounded request telemetry and operational activity rings.
type Store struct {
	mu           sync.Mutex
	records      []RequestRecord
	activity     []ActivityEvent
	serviceTiers []ServiceTierDecision
	trafficPath  string
	activityPath string
	seq          uint64
}

// NewStore creates a Store backed by stateDir/state/{traffic,activity}.json when stateDir != "".
func NewStore(stateDir string) *Store {
	s := &Store{
		records:  make([]RequestRecord, 0, 64),
		activity: make([]ActivityEvent, 0, 64),
	}
	if stateDir != "" {
		dir := filepath.Join(stateDir, "state")
		if err := os.MkdirAll(dir, 0o700); err == nil {
			s.trafficPath = filepath.Join(dir, "traffic.json")
			s.activityPath = filepath.Join(dir, "activity.json")
			s.loadLocked()
		}
	}
	return s
}

// RecordRequest appends a completed request record to the ring buffer.
func (s *Store) RecordRequest(rec RequestRecord) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if rec.ID == "" {
		s.seq++
		rec.ID = time.Now().UTC().Format("20060102T150405.000Z") + "-" + hex.EncodeToString([]byte{byte(s.seq >> 8), byte(s.seq)})
	}
	if len(rec.RouteAttempts) > MaxRouteAttempts {
		rec.RouteAttempts = rec.RouteAttempts[:MaxRouteAttempts]
	}
	s.records = append(s.records, rec)
	if len(s.records) > MaxTrafficRecords {
		s.records = s.records[len(s.records)-MaxTrafficRecords:]
	}
	s.persistTrafficLocked()
}

// RecordActivity appends an operational event to the bounded activity log.
func (s *Store) RecordActivity(ev ActivityEvent) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if ev.At == "" {
		ev.At = time.Now().UTC().Format(time.RFC3339)
	}
	if ev.ID == "" {
		s.seq++
		ev.ID = "ev-" + time.Now().UTC().Format("150405") + "-" + hex.EncodeToString([]byte{byte(s.seq >> 8), byte(s.seq)})
	}
	s.activity = append(s.activity, ev)
	if len(s.activity) > MaxActivityEvents {
		s.activity = s.activity[len(s.activity)-MaxActivityEvents:]
	}
	s.persistActivityLocked()
}

// Records returns a newest-first copy of retained request records.
func (s *Store) Records() []RequestRecord {
	s.mu.Lock()
	defer s.mu.Unlock()
	n := len(s.records)
	out := make([]RequestRecord, n)
	for i := 0; i < n; i++ {
		out[i] = s.records[n-1-i]
	}
	return out
}

// Activity returns a newest-first copy of retained activity events.
func (s *Store) Activity() []ActivityEvent {
	s.mu.Lock()
	defer s.mu.Unlock()
	n := len(s.activity)
	out := make([]ActivityEvent, n)
	for i := 0; i < n; i++ {
		out[i] = s.activity[n-1-i]
	}
	return out
}

// ThreadSummary aggregates reported usage by hashed thread/session fingerprint.
type ThreadSummary struct {
	ThreadKey        string `json:"threadKey"`
	Client           string `json:"client"`
	Requests         int    `json:"requests"`
	ReportedCount    int    `json:"reportedCount"`
	InputTokens      int64  `json:"inputTokens"`
	OutputTokens     int64  `json:"outputTokens"`
	CacheReadTokens  int64  `json:"cacheReadTokens"`
	CacheWriteTokens int64  `json:"cacheWriteTokens"`
	LastSeenAt       string `json:"lastSeenAt"`
}

// TrafficInsights summarizes latency, failovers, cache efficiency, and thread usage.
type TrafficInsights struct {
	TotalRequests    int             `json:"totalRequests"`
	Succeeded        int             `json:"succeeded"`
	Failed           int             `json:"failed"`
	Refused          int             `json:"refused"`
	Aborted          int             `json:"aborted"`
	Failovers        int             `json:"failovers"`
	LatencyP50Ms     *int64          `json:"latencyP50Ms"`
	LatencyP95Ms     *int64          `json:"latencyP95Ms"`
	MeasuredCount    int             `json:"measuredCount"`
	UsageReported    int             `json:"usageReported"`
	InputTokens      int64           `json:"inputTokens"`
	OutputTokens     int64           `json:"outputTokens"`
	CacheReadTokens  int64           `json:"cacheReadTokens"`
	CacheWriteTokens int64           `json:"cacheWriteTokens"`
	CacheHitRatio    *float64        `json:"cacheHitRatio"`
	Threads          []ThreadSummary `json:"threads"`
}

// ComputeInsights derives aggregate metrics from a slice of RequestRecords.
func ComputeInsights(records []RequestRecord) TrafficInsights {
	ins := TrafficInsights{
		TotalRequests: len(records),
		Threads:       []ThreadSummary{},
	}
	latencies := make([]int64, 0, len(records))
	threads := make(map[string]*ThreadSummary)
	var cacheDenom int64

	for _, r := range records {
		switch r.Status {
		case "success":
			ins.Succeeded++
			latencies = append(latencies, r.LatencyMs)
		case "failed":
			ins.Failed++
			latencies = append(latencies, r.LatencyMs)
		case "refused":
			ins.Refused++
		case "aborted":
			ins.Aborted++
		}
		ins.Failovers += r.Failovers

		hasUsage := r.InputTokens != nil || r.OutputTokens != nil || r.CacheReadTokens != nil || r.CacheWriteTokens != nil
		if hasUsage {
			ins.UsageReported++
		}
		var recIn, recCacheRead, recCacheWrite int64
		if r.InputTokens != nil {
			recIn = *r.InputTokens
			ins.InputTokens += recIn
		}
		if r.OutputTokens != nil {
			ins.OutputTokens += *r.OutputTokens
		}
		if r.CacheReadTokens != nil {
			recCacheRead = *r.CacheReadTokens
			ins.CacheReadTokens += recCacheRead
		}
		if r.CacheWriteTokens != nil {
			recCacheWrite = *r.CacheWriteTokens
			ins.CacheWriteTokens += recCacheWrite
		}
		// Anthropic /v1/messages reports uncached input_tokens separately from cache read/write;
		// OpenAI & Gemini input/prompt tokens already include cached tokens when input >= cacheRead.
		if recIn > 0 || recCacheRead > 0 || recCacheWrite > 0 {
			if strings.HasPrefix(r.Route, "/v1/messages") || recCacheWrite > 0 || recCacheRead > recIn {
				cacheDenom += recIn + recCacheRead + recCacheWrite
			} else {
				cacheDenom += recIn
			}
		}

		if r.ThreadKey != "" {
			ts, ok := threads[r.ThreadKey]
			if !ok {
				ts = &ThreadSummary{ThreadKey: r.ThreadKey, Client: r.Client, LastSeenAt: r.CompletedAt}
				threads[r.ThreadKey] = ts
			}
			ts.Requests++
			if r.CompletedAt > ts.LastSeenAt {
				ts.LastSeenAt = r.CompletedAt
			}
			if hasUsage {
				ts.ReportedCount++
			}
			if r.InputTokens != nil {
				ts.InputTokens += *r.InputTokens
			}
			if r.OutputTokens != nil {
				ts.OutputTokens += *r.OutputTokens
			}
			if r.CacheReadTokens != nil {
				ts.CacheReadTokens += *r.CacheReadTokens
			}
			if r.CacheWriteTokens != nil {
				ts.CacheWriteTokens += *r.CacheWriteTokens
			}
		}
	}

	if len(latencies) > 0 {
		sort.Slice(latencies, func(i, j int) bool { return latencies[i] < latencies[j] })
		ins.MeasuredCount = len(latencies)
		p50 := latencies[int(math.Floor(float64(len(latencies)-1)*0.50))]
		p95 := latencies[int(math.Ceil(float64(len(latencies)-1)*0.95))]
		ins.LatencyP50Ms = &p50
		ins.LatencyP95Ms = &p95
	}

	if cacheDenom > 0 && ins.CacheReadTokens > 0 {
		ratio := float64(ins.CacheReadTokens) / float64(cacheDenom)
		if ratio > 1 {
			ratio = 1
		}
		ins.CacheHitRatio = &ratio
	}

	for _, ts := range threads {
		ins.Threads = append(ins.Threads, *ts)
	}
	sort.Slice(ins.Threads, func(i, j int) bool {
		if ins.Threads[i].Requests != ins.Threads[j].Requests {
			return ins.Threads[i].Requests > ins.Threads[j].Requests
		}
		return ins.Threads[i].LastSeenAt > ins.Threads[j].LastSeenAt
	})
	if len(ins.Threads) > 25 {
		ins.Threads = ins.Threads[:25]
	}

	return ins
}

// ExtractUsageFromJSON inspects only numeric usage counters in an OpenAI,
// Anthropic, or Gemini JSON response or SSE data payload. It never retains message text.
func ExtractUsageFromJSON(raw []byte, dst *TokenUsage) {
	if dst == nil || len(raw) == 0 {
		return
	}
	s := string(raw)
	if !strings.Contains(s, "usage") && !strings.Contains(s, "usageMetadata") {
		return
	}
	var env struct {
		Usage    *usageShape `json:"usage"`
		Response *struct {
			Usage *usageShape `json:"usage"`
		} `json:"response"`
		Message *struct {
			Usage *usageShape `json:"usage"`
		} `json:"message"`
		UsageMetadata *geminiUsageShape `json:"usageMetadata"`
	}
	if err := json.Unmarshal(raw, &env); err != nil {
		return
	}
	applyUsageShape(env.Usage, dst)
	if env.Response != nil {
		applyUsageShape(env.Response.Usage, dst)
	}
	if env.Message != nil {
		applyUsageShape(env.Message.Usage, dst)
	}
	applyGeminiUsageShape(env.UsageMetadata, dst)
}

type geminiUsageShape struct {
	PromptTokenCount        *int64 `json:"promptTokenCount"`
	CandidatesTokenCount    *int64 `json:"candidatesTokenCount"`
	CachedContentTokenCount *int64 `json:"cachedContentTokenCount"`
}

func applyGeminiUsageShape(u *geminiUsageShape, dst *TokenUsage) {
	if u == nil {
		return
	}
	if u.PromptTokenCount != nil && *u.PromptTokenCount >= 0 {
		v := *u.PromptTokenCount
		dst.InputTokens = &v
	}
	if u.CandidatesTokenCount != nil && *u.CandidatesTokenCount >= 0 {
		v := *u.CandidatesTokenCount
		dst.OutputTokens = &v
	}
	if u.CachedContentTokenCount != nil && *u.CachedContentTokenCount >= 0 {
		v := *u.CachedContentTokenCount
		dst.CacheReadTokens = &v
	}
}

type usageShape struct {
	InputTokens              *int64 `json:"input_tokens"`
	OutputTokens             *int64 `json:"output_tokens"`
	PromptTokens             *int64 `json:"prompt_tokens"`
	CompletionTokens         *int64 `json:"completion_tokens"`
	CacheReadInputTokens     *int64 `json:"cache_read_input_tokens"`
	CacheCreationInputTokens *int64 `json:"cache_creation_input_tokens"`
	InputTokensDetails       *struct {
		CachedTokens *int64 `json:"cached_tokens"`
	} `json:"input_tokens_details"`
	PromptTokensDetails *struct {
		CachedTokens *int64 `json:"cached_tokens"`
	} `json:"prompt_tokens_details"`
}

func applyUsageShape(u *usageShape, dst *TokenUsage) {
	if u == nil {
		return
	}
	if u.InputTokens != nil && *u.InputTokens >= 0 {
		v := *u.InputTokens
		dst.InputTokens = &v
	} else if u.PromptTokens != nil && *u.PromptTokens >= 0 {
		v := *u.PromptTokens
		dst.InputTokens = &v
	}
	if u.OutputTokens != nil && *u.OutputTokens >= 0 {
		v := *u.OutputTokens
		dst.OutputTokens = &v
	} else if u.CompletionTokens != nil && *u.CompletionTokens >= 0 {
		v := *u.CompletionTokens
		dst.OutputTokens = &v
	}
	if u.CacheReadInputTokens != nil && *u.CacheReadInputTokens >= 0 {
		v := *u.CacheReadInputTokens
		dst.CacheReadTokens = &v
	} else if u.InputTokensDetails != nil && u.InputTokensDetails.CachedTokens != nil && *u.InputTokensDetails.CachedTokens >= 0 {
		v := *u.InputTokensDetails.CachedTokens
		dst.CacheReadTokens = &v
	} else if u.PromptTokensDetails != nil && u.PromptTokensDetails.CachedTokens != nil && *u.PromptTokensDetails.CachedTokens >= 0 {
		v := *u.PromptTokensDetails.CachedTokens
		dst.CacheReadTokens = &v
	}
	if u.CacheCreationInputTokens != nil && *u.CacheCreationInputTokens >= 0 {
		v := *u.CacheCreationInputTokens
		dst.CacheWriteTokens = &v
	}
}

func (s *Store) loadLocked() {
	if raw, err := os.ReadFile(s.trafficPath); err == nil {
		var saved []RequestRecord
		if err := json.Unmarshal(raw, &saved); err == nil {
			if len(saved) > MaxTrafficRecords {
				saved = saved[len(saved)-MaxTrafficRecords:]
			}
			s.records = saved
		}
	}
	if raw, err := os.ReadFile(s.activityPath); err == nil {
		var saved []ActivityEvent
		if err := json.Unmarshal(raw, &saved); err == nil {
			if len(saved) > MaxActivityEvents {
				saved = saved[len(saved)-MaxActivityEvents:]
			}
			s.activity = saved
		}
	}
}

func (s *Store) persistTrafficLocked() {
	if s.trafficPath == "" {
		return
	}
	if b, err := json.Marshal(s.records); err == nil {
		_ = writeAtomic(s.trafficPath, b)
	}
}

func (s *Store) persistActivityLocked() {
	if s.activityPath == "" {
		return
	}
	if b, err := json.Marshal(s.activity); err == nil {
		_ = writeAtomic(s.activityPath, b)
	}
}

func writeAtomic(target string, data []byte) error {
	dir := filepath.Dir(target)
	tmp, err := os.CreateTemp(dir, ".conduit-tel-*")
	if err != nil {
		return err
	}
	name := tmp.Name()
	defer func() { _ = os.Remove(name) }()
	_ = tmp.Chmod(0o600)
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(name, target)
}
