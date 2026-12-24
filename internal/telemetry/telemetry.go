package telemetry

import (
	"bytes"
	"cmp"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"math"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode/utf8"

	"github.com/kylebegeman/conduit/internal/statefile"
)

const (
	MaxTrafficRecords = 500
	MaxActivityEvents = 250
	MaxRouteAttempts  = 16
)

// RouteAttempt records one upstream attempt without prompts or credentials.
type RouteAttempt struct {
	Upstream string `json:"upstream"`
	// Account is the engine's hashed index for the login that was tried. It matches
	// authIndex in the pool snapshot and holds no name, email or file path.
	Account          string `json:"account,omitempty"`
	Status           string `json:"status"` // success | failed
	Transport        string `json:"transport"`
	Reason           string `json:"reason"` // none | authentication | rate-limit | upstream | aborted
	ErrorCode        string `json:"errorCode,omitempty"`
	HTTPStatus       int    `json:"httpStatus,omitempty"`
	LatencyMs        int64  `json:"latencyMs"`
	InputTokens      *int64 `json:"inputTokens"`
	OutputTokens     *int64 `json:"outputTokens"`
	CacheReadTokens  *int64 `json:"cacheReadTokens"`
	CacheWriteTokens *int64 `json:"cacheWriteTokens"`
}

// FailureReason maps provider statuses to the fixed traffic vocabulary.
func FailureReason(status int) string {
	switch status {
	case http.StatusUnauthorized, http.StatusForbidden:
		return "authentication"
	case http.StatusTooManyRequests:
		return "rate-limit"
	default:
		return "upstream"
	}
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
	Account          string         `json:"account,omitempty"` // The last login tried, as in RouteAttempt.
	Model            string         `json:"model,omitempty"`
	Status           string         `json:"status"` // success | failed | refused | aborted
	HTTPStatus       int            `json:"httpStatus"`
	Reason           string         `json:"reason"`              // none | policy | concurrency | requests | tokens | cooldown | maintenance | authentication | rate-limit | upstream | aborted
	ErrorCode        string         `json:"errorCode,omitempty"` // Fixed code only, never an upstream message.
	Continuation     bool           `json:"continuation,omitempty"`
	Recovery         string         `json:"recovery,omitempty"` // Full-context resubmission: requested | succeeded | failed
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
		v := **dst + min(*src, math.MaxInt64-**dst)
		*dst = &v
	}
	addPtr(&u.InputTokens, other.InputTokens)
	addPtr(&u.OutputTokens, other.OutputTokens)
	addPtr(&u.CacheReadTokens, other.CacheReadTokens)
	addPtr(&u.CacheWriteTokens, other.CacheWriteTokens)
}

const hexDigits = "0123456789abcdef"

// HashThreadKey derives an opaque short fingerprint from a thread/session identifier.
func HashThreadKey(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return ""
	}
	const prefix = "conduit-thread:"
	var sum [32]byte
	if len(prefix)+len(trimmed) <= 128 {
		var buf [128]byte
		n := copy(buf[:], prefix)
		n += copy(buf[n:], trimmed)
		sum = sha256.Sum256(buf[:n])
	} else {
		h := sha256.New()
		_, _ = h.Write([]byte(prefix))
		_, _ = h.Write([]byte(trimmed))
		h.Sum(sum[:0])
	}
	var out [15]byte
	out[0], out[1], out[2] = 't', 'h', '_'
	hex.Encode(out[3:], sum[:6])
	return string(out[:])
}

func formatRecordID(now time.Time, seq uint64) string {
	var buf [32]byte
	b := now.UTC().AppendFormat(buf[:0], "20060102T150405.000Z")
	hi, lo := byte(seq>>8), byte(seq)
	b = append(b, '-', hexDigits[hi>>4], hexDigits[hi&0x0f], hexDigits[lo>>4], hexDigits[lo&0x0f])
	return string(b)
}

func formatActivityID(now time.Time, seq uint64) string {
	var buf [24]byte
	b := append(buf[:0], 'e', 'v', '-')
	b = now.UTC().AppendFormat(b, "150405")
	hi, lo := byte(seq>>8), byte(seq)
	b = append(b, '-', hexDigits[hi>>4], hexDigits[hi&0x0f], hexDigits[lo>>4], hexDigits[lo&0x0f])
	return string(b)
}

// Store maintains bounded request telemetry and operational activity rings.
type Store struct {
	mu sync.Mutex

	// Circular ring buffers (oldest at head, count entries total).
	records    []RequestRecord
	recordJSON [][]byte
	recHead    int
	recCount   int

	activity     []ActivityEvent
	activityJSON [][]byte
	actHead      int
	actCount     int

	serviceTiers []ServiceTierDecision
	tierHead     int
	tierCount    int

	trafficPath    string
	trafficJournal string
	activityPath   string
	seq            atomic.Uint64

	trafficGen       uint64
	trafficPersisted uint64
	trafficFlushing  bool
	trafficCond      *sync.Cond
	trafficPending   [][]byte
	trafficJCount    int
	trafficBatch     [][]byte
	trafficScratch   [][]byte
	trafficWriteBuf  []byte

	activityGen       uint64
	activityPersisted uint64
	activityFlushing  bool
	activityCond      *sync.Cond
	activityScratch   [][]byte
	activityWriteBuf  []byte
}

// NewStore creates a Store backed by stateDir/state/{traffic,activity}.json when stateDir != "".
func NewStore(stateDir string) *Store {
	s := &Store{
		records:      make([]RequestRecord, 0, 64),
		recordJSON:   make([][]byte, 0, 64),
		activity:     make([]ActivityEvent, 0, 64),
		activityJSON: make([][]byte, 0, 64),
	}
	s.trafficCond = sync.NewCond(&s.mu)
	s.activityCond = sync.NewCond(&s.mu)
	if stateDir != "" {
		dir := filepath.Join(stateDir, "state")
		if err := os.MkdirAll(dir, 0o700); err == nil {
			s.trafficPath = filepath.Join(dir, "traffic.json")
			s.trafficJournal = filepath.Join(dir, "traffic.journal")
			s.activityPath = filepath.Join(dir, "activity.json")
			s.loadLocked()
		}
	}
	return s
}

// Keep the terminal outcome even if the request exhausted the detail limit.
// Copy only retained entries so an oversized backing array cannot stay live.
func boundedAttempts(attempts []RouteAttempt) []RouteAttempt {
	if len(attempts) <= MaxRouteAttempts {
		return slices.Clone(attempts)
	}
	out := slices.Clone(attempts[:MaxRouteAttempts])
	out[MaxRouteAttempts-1] = attempts[len(attempts)-1]
	return out
}

// RecordRequest appends a completed request record to the ring buffer.
func (s *Store) RecordRequest(rec RequestRecord) {
	if rec.ID == "" {
		rec.ID = formatRecordID(time.Now(), s.seq.Add(1))
	}
	rec.RouteAttempts = boundedAttempts(rec.RouteAttempts)
	var encoded []byte
	if s.trafficPath != "" {
		encoded = AppendRequestRecordJSON(make([]byte, 0, 448), &rec)
	}

	s.mu.Lock()
	if s.recCount < MaxTrafficRecords {
		if len(s.records) < MaxTrafficRecords {
			s.records = append(s.records, rec)
			s.recordJSON = append(s.recordJSON, encoded)
		} else {
			idx := (s.recHead + s.recCount) % MaxTrafficRecords
			s.records[idx] = rec
			s.recordJSON[idx] = encoded
		}
		s.recCount++
	} else {
		s.records[s.recHead] = rec
		s.recordJSON[s.recHead] = encoded
		s.recHead++
		if s.recHead == MaxTrafficRecords {
			s.recHead = 0
		}
	}
	if s.trafficPath != "" {
		s.trafficPending = append(s.trafficPending, encoded)
	}
	s.trafficGen++
	targetGen := s.trafficGen
	s.mu.Unlock()

	if s.trafficPath != "" {
		s.flushTraffic(targetGen)
	}
}

// RecordActivity appends an operational event to the bounded activity log.
func (s *Store) RecordActivity(ev ActivityEvent) {
	now := time.Now()
	if ev.At == "" {
		ev.At = now.UTC().Format(time.RFC3339)
	}
	if ev.ID == "" {
		ev.ID = formatActivityID(now, s.seq.Add(1))
	}
	var encoded []byte
	if s.activityPath != "" {
		encoded, _ = json.Marshal(ev)
	}

	s.mu.Lock()
	if s.actCount < MaxActivityEvents {
		if len(s.activity) < MaxActivityEvents {
			s.activity = append(s.activity, ev)
			s.activityJSON = append(s.activityJSON, encoded)
		} else {
			idx := (s.actHead + s.actCount) % MaxActivityEvents
			s.activity[idx] = ev
			s.activityJSON[idx] = encoded
		}
		s.actCount++
	} else {
		s.activity[s.actHead] = ev
		s.activityJSON[s.actHead] = encoded
		s.actHead++
		if s.actHead == MaxActivityEvents {
			s.actHead = 0
		}
	}
	s.activityGen++
	targetGen := s.activityGen
	s.mu.Unlock()

	if s.activityPath != "" {
		s.flushActivity(targetGen)
	}
}

// TrafficGeneration changes on each append, including when the ring is full.
func (s *Store) TrafficGeneration() uint64 {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.trafficGen
}

// LastServed says when each login last answered a request that is still in the traffic
// log. Logins are named by the engine's hashed index, as in RequestRecord.Account.
func (s *Store) LastServed() map[string]string {
	s.mu.Lock()
	defer s.mu.Unlock()
	served := make(map[string]string)
	for i := range s.recCount {
		noteServed(served, &s.records[(s.recHead+i)%len(s.records)])
	}
	return served
}

// LastServedIn is LastServed for a list of records, oldest or newest first.
func LastServedIn(records []RequestRecord) map[string]string {
	served := make(map[string]string)
	for i := range records {
		noteServed(served, &records[i])
	}
	return served
}

// Unanswered counts the requests completed on a day, in UTC and written "2026-12-11", that
// failed or were refused, among those still in the traffic log. One that its sender gave up
// on is not counted, because nothing went wrong on this side.
func (s *Store) Unanswered(day string) int {
	s.mu.Lock()
	defer s.mu.Unlock()
	n := 0
	for i := range s.recCount {
		if wentUnanswered(&s.records[(s.recHead+i)%len(s.records)], day) {
			n++
		}
	}
	return n
}

// UnansweredIn is Unanswered for a list of records.
func UnansweredIn(records []RequestRecord, day string) int {
	n := 0
	for i := range records {
		if wentUnanswered(&records[i], day) {
			n++
		}
	}
	return n
}

func wentUnanswered(r *RequestRecord, day string) bool {
	return (r.Status == "failed" || r.Status == "refused") && day != "" && strings.HasPrefix(r.CompletedAt, day)
}

func noteServed(served map[string]string, r *RequestRecord) {
	// Both times are UTC in one fixed layout, so they compare as text.
	if r.Account != "" && r.Status == "success" && r.CompletedAt > served[r.Account] {
		served[r.Account] = r.CompletedAt
	}
}

// Records returns a newest-first copy of retained request records.
func (s *Store) Records() []RequestRecord {
	s.mu.Lock()
	defer s.mu.Unlock()
	n := s.recCount
	out := make([]RequestRecord, n)
	ringLen := len(s.records)
	for i := 0; i < n; i++ {
		idx := s.recHead + n - 1 - i
		if idx >= ringLen {
			idx -= ringLen
		}
		out[i] = s.records[idx]
		out[i].RouteAttempts = slices.Clone(out[i].RouteAttempts)
	}
	return out
}

// AppendTrafficJSON appends the store's newest-first retained request records
// as a compact JSON array matching AppendRequestRecordsJSON(dst, s.Records()),
// computes matching TrafficInsights in the same pass without copying records or
// RouteAttempts slices, and returns the exact traffic generation observed.
func (s *Store) AppendTrafficJSON(dst []byte) ([]byte, TrafficInsights, uint64) {
	s.mu.Lock()
	n := s.recCount
	gen := s.trafficGen
	need := len(dst) + n*460 + 2
	if cap(dst) < need {
		grown := make([]byte, len(dst), need)
		copy(grown, dst)
		dst = grown
	}
	var acc insightsAccum
	acc.init(n)
	dst = append(dst, '[')
	ringLen := len(s.records)
	for i := 0; i < n; i++ {
		if i > 0 {
			dst = append(dst, ',')
		}
		idx := s.recHead + n - 1 - i
		if idx >= ringLen {
			idx -= ringLen
		}
		r := &s.records[idx]
		acc.add(r)
		dst = AppendRequestRecordJSON(dst, r)
	}
	dst = append(dst, ']')
	s.mu.Unlock()
	return dst, acc.finish(), gen
}

// Activity returns a newest-first copy of retained activity events.
func (s *Store) Activity() []ActivityEvent {
	s.mu.Lock()
	defer s.mu.Unlock()
	n := s.actCount
	out := make([]ActivityEvent, n)
	ringLen := len(s.activity)
	for i := 0; i < n; i++ {
		idx := s.actHead + n - 1 - i
		if idx >= ringLen {
			idx -= ringLen
		}
		out[i] = s.activity[idx]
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
	var acc insightsAccum
	acc.init(len(records))
	for i := range records {
		acc.add(&records[i])
	}
	return acc.finish()
}

type threadOwnerKey struct{ client, key string }

type insightsAccum struct {
	ins        TrafficInsights
	samples    [MaxTrafficRecords]int64
	latencies  []int64
	first      map[string]int
	shared     map[threadOwnerKey]int
	cacheDenom int64
	expected   int
}

func (a *insightsAccum) init(n int) {
	a.ins = TrafficInsights{
		TotalRequests: n,
		Threads:       []ThreadSummary{},
	}
	a.latencies = a.samples[:0]
	a.expected = n
}

func (a *insightsAccum) add(r *RequestRecord) {
	switch r.Status {
	case "success":
		a.ins.Succeeded++
		a.latencies = append(a.latencies, r.LatencyMs)
	case "failed":
		a.ins.Failed++
		a.latencies = append(a.latencies, r.LatencyMs)
	case "refused":
		a.ins.Refused++
	case "aborted":
		a.ins.Aborted++
	}
	a.ins.Failovers += r.Failovers

	hasUsage := r.InputTokens != nil || r.OutputTokens != nil || r.CacheReadTokens != nil || r.CacheWriteTokens != nil
	if hasUsage {
		a.ins.UsageReported++
	}
	var recIn, recCacheRead, recCacheWrite int64
	if r.InputTokens != nil {
		recIn = *r.InputTokens
		a.ins.InputTokens += recIn
	}
	if r.OutputTokens != nil {
		a.ins.OutputTokens += *r.OutputTokens
	}
	if r.CacheReadTokens != nil {
		recCacheRead = *r.CacheReadTokens
		a.ins.CacheReadTokens += recCacheRead
	}
	if r.CacheWriteTokens != nil {
		recCacheWrite = *r.CacheWriteTokens
		a.ins.CacheWriteTokens += recCacheWrite
	}
	// Anthropic /v1/messages reports uncached input_tokens separately from cache read/write;
	// OpenAI & Gemini input/prompt tokens already include cached tokens when input >= cacheRead.
	if recIn > 0 || recCacheRead > 0 || recCacheWrite > 0 {
		if strings.HasPrefix(r.Route, "/v1/messages") || recCacheWrite > 0 || recCacheRead > recIn {
			a.cacheDenom += recIn + recCacheRead + recCacheWrite
		} else {
			a.cacheDenom += recIn
		}
	}

	if r.ThreadKey != "" {
		if a.first == nil {
			a.first = make(map[string]int, min(a.expected, 32))
			a.ins.Threads = make([]ThreadSummary, 0, min(a.expected, 25))
		}
		idx, ok := a.first[r.ThreadKey]
		other := ok && a.ins.Threads[idx].Client != r.Client
		if other {
			idx, ok = a.shared[threadOwnerKey{r.Client, r.ThreadKey}]
		}
		if !ok {
			idx = len(a.ins.Threads)
			if other {
				if a.shared == nil {
					a.shared = make(map[threadOwnerKey]int)
				}
				a.shared[threadOwnerKey{r.Client, r.ThreadKey}] = idx
			} else {
				a.first[r.ThreadKey] = idx
			}
			a.ins.Threads = append(a.ins.Threads, ThreadSummary{
				ThreadKey:  r.ThreadKey,
				Client:     r.Client,
				LastSeenAt: r.CompletedAt,
			})
		}
		ts := &a.ins.Threads[idx]
		ts.Requests++
		if r.CompletedAt > ts.LastSeenAt {
			ts.LastSeenAt = r.CompletedAt
		}
		if hasUsage {
			ts.ReportedCount++
		}
		if r.InputTokens != nil {
			ts.InputTokens += recIn
		}
		if r.OutputTokens != nil {
			ts.OutputTokens += *r.OutputTokens
		}
		if r.CacheReadTokens != nil {
			ts.CacheReadTokens += recCacheRead
		}
		if r.CacheWriteTokens != nil {
			ts.CacheWriteTokens += recCacheWrite
		}
	}
}

func (a *insightsAccum) finish() TrafficInsights {
	if len(a.latencies) > 0 {
		slices.Sort(a.latencies)
		a.ins.MeasuredCount = len(a.latencies)
		p50 := a.latencies[int(math.Floor(float64(len(a.latencies)-1)*0.50))]
		p95 := a.latencies[int(math.Ceil(float64(len(a.latencies)-1)*0.95))]
		a.ins.LatencyP50Ms = &p50
		a.ins.LatencyP95Ms = &p95
	}

	if a.cacheDenom > 0 && a.ins.CacheReadTokens > 0 {
		ratio := float64(a.ins.CacheReadTokens) / float64(a.cacheDenom)
		if ratio > 1 {
			ratio = 1
		}
		a.ins.CacheHitRatio = &ratio
	}

	if len(a.ins.Threads) > 1 {
		slices.SortFunc(a.ins.Threads, func(x, y ThreadSummary) int {
			if x.Requests != y.Requests {
				return cmp.Compare(y.Requests, x.Requests)
			}
			return cmp.Compare(y.LastSeenAt, x.LastSeenAt)
		})
	}
	if len(a.ins.Threads) > 25 {
		a.ins.Threads = a.ins.Threads[:25]
	}

	return a.ins
}

// ExtractUsageFromJSON inspects only numeric usage counters in an OpenAI,
// Anthropic, or Gemini JSON response or SSE data payload. It never retains message text.
func ExtractUsageFromJSON(raw []byte, dst *TokenUsage) {
	if dst == nil || len(raw) == 0 {
		return
	}
	ExtractUsageAndServiceTier(raw, dst, false)
}

type geminiUsageShape struct {
	TotalTokenCount         *int64 `json:"totalTokenCount"`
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
	// Total includes billed reasoning tokens omitted from candidates.
	if u.TotalTokenCount != nil && u.PromptTokenCount != nil && *u.PromptTokenCount >= 0 && *u.TotalTokenCount >= *u.PromptTokenCount {
		output := *u.TotalTokenCount - *u.PromptTokenCount
		if u.CandidatesTokenCount == nil || output > *u.CandidatesTokenCount {
			dst.OutputTokens = &output
		}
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

func (s *Store) pushLoadedRecordLocked(rec RequestRecord, rawJSON []byte) {
	if len(rec.RouteAttempts) > MaxRouteAttempts {
		rec.RouteAttempts = boundedAttempts(rec.RouteAttempts)
		rawJSON = AppendRequestRecordJSON(nil, &rec)
	}
	if s.recCount < MaxTrafficRecords {
		if len(s.records) < MaxTrafficRecords {
			s.records = append(s.records, rec)
			s.recordJSON = append(s.recordJSON, rawJSON)
		} else {
			idx := (s.recHead + s.recCount) % MaxTrafficRecords
			s.records[idx] = rec
			s.recordJSON[idx] = rawJSON
		}
		s.recCount++
	} else {
		s.records[s.recHead] = rec
		s.recordJSON[s.recHead] = rawJSON
		s.recHead++
		if s.recHead == MaxTrafficRecords {
			s.recHead = 0
		}
	}
}

func (s *Store) loadLocked() {
	var seenBase map[string]int
	if raw, err := statefile.Read(s.trafficPath, 0); err == nil {
		var saved []RequestRecord
		if err := json.Unmarshal(raw, &saved); err == nil {
			if len(saved) > MaxTrafficRecords {
				saved = saved[len(saved)-MaxTrafficRecords:]
			}
			s.records = make([]RequestRecord, 0, max(64, len(saved)))
			s.recordJSON = make([][]byte, 0, max(64, len(saved)))
			seenBase = make(map[string]int, len(saved))
			for i := range saved {
				b, _ := json.Marshal(saved[i])
				s.pushLoadedRecordLocked(saved[i], b)
				if saved[i].ID != "" {
					seenBase[saved[i].ID]++
				}
			}
		}
	}
	if s.trafficJournal != "" {
		if raw, err := statefile.Read(s.trafficJournal, 0); err == nil {
			for _, line := range bytes.Split(raw, []byte{'\n'}) {
				trimmed := bytes.TrimSpace(line)
				if len(trimmed) == 0 {
					continue
				}
				var rec RequestRecord
				if err := json.Unmarshal(trimmed, &rec); err != nil {
					continue // Ignore truncated final line after an abrupt crash.
				}
				if rec.ID != "" && seenBase != nil && seenBase[rec.ID] > 0 {
					seenBase[rec.ID]--
					continue
				}
				b := append([]byte(nil), trimmed...)
				s.pushLoadedRecordLocked(rec, b)
				s.trafficJCount++
			}
		}
	}
	if raw, err := statefile.Read(s.activityPath, 0); err == nil {
		var saved []ActivityEvent
		if err := json.Unmarshal(raw, &saved); err == nil {
			if len(saved) > MaxActivityEvents {
				saved = saved[len(saved)-MaxActivityEvents:]
			}
			s.activity = make([]ActivityEvent, len(saved))
			s.activityJSON = make([][]byte, len(saved))
			copy(s.activity, saved)
			for i := range s.activity {
				s.activityJSON[i], _ = json.Marshal(s.activity[i])
			}
			s.actHead = 0
			s.actCount = len(saved)
		}
	}
}

// Flush compacts any pending append-only traffic journal entries cleanly into
// state/traffic.json (typically called during graceful process shutdown).
func (s *Store) Flush() {
	if s.trafficPath == "" {
		return
	}
	s.mu.Lock()
	for s.trafficFlushing {
		s.trafficCond.Wait()
	}
	if s.trafficJCount == 0 && len(s.trafficPending) == 0 {
		s.mu.Unlock()
		return
	}
	s.trafficFlushing = true
	writeGen := s.trafficGen
	s.trafficPending = s.trafficPending[:0]
	n := s.recCount
	if cap(s.trafficScratch) < n {
		s.trafficScratch = make([][]byte, n)
	} else {
		s.trafficScratch = s.trafficScratch[:n]
	}
	ringLen := len(s.recordJSON)
	for i := 0; i < n; i++ {
		idx := s.recHead + i
		if idx >= ringLen {
			idx -= ringLen
		}
		s.trafficScratch[i] = s.recordJSON[idx]
	}
	path := s.trafficPath
	journalPath := s.trafficJournal
	s.mu.Unlock()

	s.trafficWriteBuf = assembleJSONArray(s.trafficWriteBuf[:0], s.trafficScratch)
	if err := writeAtomicFast(path, s.trafficWriteBuf); err == nil {
		_ = os.Remove(journalPath)
	}

	s.mu.Lock()
	s.trafficJCount = 0
	if writeGen > s.trafficPersisted {
		s.trafficPersisted = writeGen
	}
	s.trafficFlushing = false
	s.trafficCond.Broadcast()
	s.mu.Unlock()
}

func (s *Store) flushTraffic(targetGen uint64) {
	const compactThreshold = MaxTrafficRecords / 2

	s.mu.Lock()
	for {
		if s.trafficPersisted >= targetGen {
			s.mu.Unlock()
			return
		}
		if s.trafficFlushing {
			s.trafficCond.Wait()
			continue
		}
		s.trafficFlushing = true
		writeGen := s.trafficGen
		batch := s.trafficPending
		s.trafficPending = s.trafficBatch[:0]
		s.trafficBatch = batch

		compact := s.trafficJCount+len(batch) >= compactThreshold
		if compact {
			n := s.recCount
			if cap(s.trafficScratch) < n {
				s.trafficScratch = make([][]byte, n)
			} else {
				s.trafficScratch = s.trafficScratch[:n]
			}
			ringLen := len(s.recordJSON)
			for i := 0; i < n; i++ {
				idx := s.recHead + i
				if idx >= ringLen {
					idx -= ringLen
				}
				s.trafficScratch[i] = s.recordJSON[idx]
			}
		}
		path := s.trafficPath
		journalPath := s.trafficJournal
		s.mu.Unlock()

		if compact {
			s.trafficWriteBuf = assembleJSONArray(s.trafficWriteBuf[:0], s.trafficScratch)
			if err := writeAtomicFast(path, s.trafficWriteBuf); err == nil {
				_ = os.Remove(journalPath)
			}
		} else if len(batch) > 0 {
			s.trafficWriteBuf = assembleNDJSON(s.trafficWriteBuf[:0], batch)
			_ = appendFileFast(journalPath, s.trafficWriteBuf)
		}

		s.mu.Lock()
		if compact {
			s.trafficJCount = 0
		} else {
			s.trafficJCount += len(batch)
		}
		if writeGen > s.trafficPersisted {
			s.trafficPersisted = writeGen
		}
		s.trafficFlushing = false
		s.trafficCond.Broadcast()
	}
}

func assembleNDJSON(dst []byte, items [][]byte) []byte {
	total := 0
	for _, b := range items {
		if len(b) > 0 {
			total += len(b) + 1
		}
	}
	if cap(dst) < total {
		dst = make([]byte, 0, total)
	}
	for _, b := range items {
		if len(b) == 0 {
			continue
		}
		dst = append(dst, b...)
		dst = append(dst, '\n')
	}
	return dst
}

func appendFileFast(path string, data []byte) error {
	f, err := statefile.Append(path)
	if os.IsNotExist(err) {
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			return err
		}
		f, err = os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL|os.O_APPEND, 0o600)
	}
	if err != nil {
		return err
	}
	_, wErr := f.Write(data)
	cErr := f.Close()
	if wErr != nil {
		return wErr
	}
	return cErr
}

func (s *Store) flushActivity(targetGen uint64) {
	s.mu.Lock()
	for {
		if s.activityPersisted >= targetGen {
			s.mu.Unlock()
			return
		}
		if s.activityFlushing {
			s.activityCond.Wait()
			continue
		}
		s.activityFlushing = true
		writeGen := s.activityGen
		n := s.actCount
		if cap(s.activityScratch) < n {
			s.activityScratch = make([][]byte, n)
		} else {
			s.activityScratch = s.activityScratch[:n]
		}
		ringLen := len(s.activityJSON)
		for i := 0; i < n; i++ {
			idx := s.actHead + i
			if idx >= ringLen {
				idx -= ringLen
			}
			s.activityScratch[i] = s.activityJSON[idx]
		}
		path := s.activityPath
		s.mu.Unlock()

		s.activityWriteBuf = assembleJSONArray(s.activityWriteBuf[:0], s.activityScratch)
		_ = writeAtomicFast(path, s.activityWriteBuf)

		s.mu.Lock()
		if writeGen > s.activityPersisted {
			s.activityPersisted = writeGen
		}
		s.activityFlushing = false
		s.activityCond.Broadcast()
	}
}

func assembleJSONArray(dst []byte, items [][]byte) []byte {
	total := 2
	for _, b := range items {
		if len(b) > 0 {
			total += len(b) + 1
		}
	}
	if cap(dst) < total {
		dst = make([]byte, 0, total)
	}
	dst = append(dst, '[')
	first := true
	for _, b := range items {
		if len(b) == 0 {
			continue
		}
		if !first {
			dst = append(dst, ',')
		}
		first = false
		dst = append(dst, b...)
	}
	dst = append(dst, ']')
	return dst
}

func writeAtomicFast(target string, data []byte) error {
	dir := filepath.Dir(target)
	f, err := os.CreateTemp(dir, ".telemetry-*")
	if os.IsNotExist(err) {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			return err
		}
		f, err = os.CreateTemp(dir, ".telemetry-*")
	}
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	if _, err := f.Write(data); err != nil {
		_ = f.Close()
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	return os.Rename(f.Name(), target)
}

// AppendRequestRecordsJSON appends records as a compact JSON array matching encoding/json.Marshal.
func AppendRequestRecordsJSON(dst []byte, records []RequestRecord) []byte {
	dst = append(dst, '[')
	for i := range records {
		if i > 0 {
			dst = append(dst, ',')
		}
		dst = AppendRequestRecordJSON(dst, &records[i])
	}
	dst = append(dst, ']')
	return dst
}

// AppendRequestRecordJSON appends r as compact JSON matching encoding/json.Marshal byte-for-byte.
func AppendRequestRecordJSON(dst []byte, r *RequestRecord) []byte {
	dst = append(dst, `{"id":`...)
	dst = appendJSONString(dst, r.ID)
	dst = append(dst, `,"startedAt":`...)
	dst = appendJSONString(dst, r.StartedAt)
	dst = append(dst, `,"completedAt":`...)
	dst = appendJSONString(dst, r.CompletedAt)
	dst = append(dst, `,"latencyMs":`...)
	dst = strconv.AppendInt(dst, r.LatencyMs, 10)
	dst = append(dst, `,"client":`...)
	dst = appendJSONString(dst, r.Client)
	if r.Device != "" {
		dst = append(dst, `,"device":`...)
		dst = appendJSONString(dst, r.Device)
	}
	if r.ThreadKey != "" {
		dst = append(dst, `,"threadKey":`...)
		dst = appendJSONString(dst, r.ThreadKey)
	}
	dst = append(dst, `,"method":`...)
	dst = appendJSONString(dst, r.Method)
	dst = append(dst, `,"route":`...)
	dst = appendJSONString(dst, r.Route)
	dst = append(dst, `,"transport":`...)
	dst = appendJSONString(dst, r.Transport)
	if r.Upstream != "" {
		dst = append(dst, `,"upstream":`...)
		dst = appendJSONString(dst, r.Upstream)
	}
	if r.Account != "" {
		dst = append(dst, `,"account":`...)
		dst = appendJSONString(dst, r.Account)
	}
	if r.Model != "" {
		dst = append(dst, `,"model":`...)
		dst = appendJSONString(dst, r.Model)
	}
	dst = append(dst, `,"status":`...)
	dst = appendJSONString(dst, r.Status)
	dst = append(dst, `,"httpStatus":`...)
	dst = strconv.AppendInt(dst, int64(r.HTTPStatus), 10)
	dst = append(dst, `,"reason":`...)
	dst = appendJSONString(dst, r.Reason)
	if r.ErrorCode != "" {
		dst = append(dst, `,"errorCode":`...)
		dst = appendJSONString(dst, r.ErrorCode)
	}
	if r.Continuation {
		dst = append(dst, `,"continuation":true`...)
	}
	if r.Recovery != "" {
		dst = append(dst, `,"recovery":`...)
		dst = appendJSONString(dst, r.Recovery)
	}
	dst = append(dst, `,"attempts":`...)
	dst = strconv.AppendInt(dst, int64(r.Attempts), 10)
	dst = append(dst, `,"failovers":`...)
	dst = strconv.AppendInt(dst, int64(r.Failovers), 10)
	dst = append(dst, `,"inputTokens":`...)
	dst = appendOptInt64(dst, r.InputTokens)
	dst = append(dst, `,"outputTokens":`...)
	dst = appendOptInt64(dst, r.OutputTokens)
	dst = append(dst, `,"cacheReadTokens":`...)
	dst = appendOptInt64(dst, r.CacheReadTokens)
	dst = append(dst, `,"cacheWriteTokens":`...)
	dst = appendOptInt64(dst, r.CacheWriteTokens)
	if len(r.RouteAttempts) > 0 {
		dst = append(dst, `,"routeAttempts":[`...)
		for i := range r.RouteAttempts {
			if i > 0 {
				dst = append(dst, ',')
			}
			a := &r.RouteAttempts[i]
			dst = append(dst, `{"upstream":`...)
			dst = appendJSONString(dst, a.Upstream)
			if a.Account != "" {
				dst = append(dst, `,"account":`...)
				dst = appendJSONString(dst, a.Account)
			}
			dst = append(dst, `,"status":`...)
			dst = appendJSONString(dst, a.Status)
			dst = append(dst, `,"transport":`...)
			dst = appendJSONString(dst, a.Transport)
			dst = append(dst, `,"reason":`...)
			dst = appendJSONString(dst, a.Reason)
			if a.ErrorCode != "" {
				dst = append(dst, `,"errorCode":`...)
				dst = appendJSONString(dst, a.ErrorCode)
			}
			if a.HTTPStatus != 0 {
				dst = append(dst, `,"httpStatus":`...)
				dst = strconv.AppendInt(dst, int64(a.HTTPStatus), 10)
			}
			dst = append(dst, `,"latencyMs":`...)
			dst = strconv.AppendInt(dst, a.LatencyMs, 10)
			dst = append(dst, `,"inputTokens":`...)
			dst = appendOptInt64(dst, a.InputTokens)
			dst = append(dst, `,"outputTokens":`...)
			dst = appendOptInt64(dst, a.OutputTokens)
			dst = append(dst, `,"cacheReadTokens":`...)
			dst = appendOptInt64(dst, a.CacheReadTokens)
			dst = append(dst, `,"cacheWriteTokens":`...)
			dst = appendOptInt64(dst, a.CacheWriteTokens)
			dst = append(dst, '}')
		}
		dst = append(dst, ']')
	}
	dst = append(dst, '}')
	return dst
}

func appendOptInt64(dst []byte, v *int64) []byte {
	if v == nil {
		return append(dst, "null"...)
	}
	return strconv.AppendInt(dst, *v, 10)
}

func appendJSONString(dst []byte, s string) []byte {
	const hexDigits = "0123456789abcdef"
	base := len(dst)
	dst = append(dst, '"')
	start := 0
	for i := 0; i < len(s); {
		b := s[i]
		if b < utf8.RuneSelf {
			if b >= 0x20 && b != '"' && b != '\\' && b != '<' && b != '>' && b != '&' {
				i++
				continue
			}
			if start < i {
				dst = append(dst, s[start:i]...)
			}
			switch b {
			case '\\', '"':
				dst = append(dst, '\\', b)
			case '\b':
				dst = append(dst, '\\', 'b')
			case '\f':
				dst = append(dst, '\\', 'f')
			case '\n':
				dst = append(dst, '\\', 'n')
			case '\r':
				dst = append(dst, '\\', 'r')
			case '\t':
				dst = append(dst, '\\', 't')
			default:
				dst = append(dst, '\\', 'u', '0', '0', hexDigits[b>>4], hexDigits[b&0x0f])
			}
			i++
			start = i
			continue
		}
		r, size := utf8.DecodeRuneInString(s[i:])
		if r == utf8.RuneError && size == 1 {
			// Go 1.26 and 1.27 escape invalid UTF-8 differently. Let the
			// current encoder handle just this malformed string.
			quoted, _ := json.Marshal(s)
			return append(dst[:base], quoted...)
		}
		if r == '\u2028' || r == '\u2029' {
			if start < i {
				dst = append(dst, s[start:i]...)
			}
			dst = append(dst, `\u202`...)
			dst = append(dst, hexDigits[r&0x0f])
			i += size
			start = i
			continue
		}
		i += size
	}
	if start < len(s) {
		dst = append(dst, s[start:]...)
	}
	dst = append(dst, '"')
	return dst
}
