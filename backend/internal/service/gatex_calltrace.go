package service

import (
	"context"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

const (
	GatexCallTraceSamplingAll      = "all"
	GatexCallTraceSamplingAbnormal = "abnormal"
	GatexCallTraceSamplingOff      = "off"

	defaultGatexCallTraceSlowMs   = int64(5000)
	defaultGatexCallTraceSlowTTFT = int64(3000)
)

const (
	samplingCodeAbnormal int32 = 0
	samplingCodeAll      int32 = 1
	samplingCodeOff      int32 = 2
)

var (
	gatexCallTraceSamplingMode atomic.Int32
	gatexCallTraceSlowMs       atomic.Int64
)

func init() {
	gatexCallTraceSlowMs.Store(defaultGatexCallTraceSlowMs)
}

// SetGatexCallTraceSamplingMode updates the process-wide sampling mode ("all" | "abnormal" | "off").
func SetGatexCallTraceSamplingMode(mode string) {
	switch strings.ToLower(strings.TrimSpace(mode)) {
	case GatexCallTraceSamplingAll:
		gatexCallTraceSamplingMode.Store(samplingCodeAll)
	case GatexCallTraceSamplingOff:
		gatexCallTraceSamplingMode.Store(samplingCodeOff)
	default:
		gatexCallTraceSamplingMode.Store(samplingCodeAbnormal)
	}
}

// LoadGatexCallTraceSamplingMode returns the active sampling mode ("all" | "abnormal" | "off").
func LoadGatexCallTraceSamplingMode() string {
	switch gatexCallTraceSamplingMode.Load() {
	case samplingCodeAll:
		return GatexCallTraceSamplingAll
	case samplingCodeOff:
		return GatexCallTraceSamplingOff
	default:
		return GatexCallTraceSamplingAbnormal
	}
}

// SetGatexCallTraceSlowThresholdMs sets the total latency threshold (ms) treated as slow in abnormal mode.
func SetGatexCallTraceSlowThresholdMs(ms int64) {
	if ms <= 0 {
		ms = defaultGatexCallTraceSlowMs
	}
	gatexCallTraceSlowMs.Store(ms)
}

// LoadGatexCallTraceSlowThresholdMs returns the configured slow-request threshold in ms.
func LoadGatexCallTraceSlowThresholdMs() int64 {
	v := gatexCallTraceSlowMs.Load()
	if v <= 0 {
		return defaultGatexCallTraceSlowMs
	}
	return v
}

// GatexCallTraceSink receives completed per-request call trace snapshots for
// async persistence (implemented by internal/gatex/calltrace.Service via adapter).
type GatexCallTraceSink interface {
	EnqueueTrace(payload *GatexCallTraceSnapshot)
}

var gatexCallTraceSink atomic.Pointer[GatexCallTraceSink]

// SetGatexCallTraceSink installs or clears the process-wide call trace sink.
func SetGatexCallTraceSink(sink GatexCallTraceSink) {
	if sink == nil {
		gatexCallTraceSink.Store(nil)
		return
	}
	gatexCallTraceSink.Store(&sink)
}

// LoadGatexCallTraceSink returns the installed sink, or nil when disabled.
func LoadGatexCallTraceSink() GatexCallTraceSink {
	p := gatexCallTraceSink.Load()
	if p == nil {
		return nil
	}
	return *p
}

// GatexCallTraceSnapshot is the transport-neutral trace payload collected during
// a single gateway request and handed off to GatexCallTraceSink on completion.
type GatexCallTraceSnapshot struct {
	RequestID      string
	NativeUserID   int64
	APIKeyID       int64
	GroupID        *int64
	RequestedModel string
	RoutingMode    string
	StatusCode     int
	TotalMs        int64
	CreatedAt      time.Time

	OutcomePills []GatexTracePill
	Timeline     []GatexTraceTimelineSeg
	Stage1       *GatexTraceStage1
	Stage2       *GatexTraceStage2
	Stage3       *GatexTraceStage3
	Stage4       *GatexTraceStage4
	Stage5       *GatexTraceStage5
	ShortCircuit string
}

type GatexTracePill struct {
	Text string
	Tone string
}

type GatexTraceTimelineSeg struct {
	Label string
	Ms    int64
	Color string
}

type GatexTraceStage1 struct {
	DurationMs       int64
	Tone             string
	Summary          string
	RequestedModel   string
	ChannelMapped    bool
	ChannelID        int64
	MappedModel      string
	BillingSource    string
	CompositeMatched bool
	CompositeSource  string
	TargetPlatform   string
	UpstreamModel    string
	Endpoint         string
	CompositeDetail  string
	AllowlistStatus  string
}

type GatexTraceStage2 struct {
	DurationMs          int64
	Tone                string
	Summary             string
	Enabled             bool
	CyberSessionBlocked bool
	ModerationMode      string
	ModerationAction    string
	ModerationDetail    string
	PromptGuardMode     string
	PromptGuardDecision string
	PromptGuardDetail   string
}

type GatexTraceStage3 struct {
	DurationMs        int64
	Tone              string
	Summary           string
	QueueID           int64
	QueueCode         string
	IsVIP             bool
	Mode              string
	Level             string
	Path              string
	PathTone          string
	WaitMs            int64
	MaxWaitMs         int64
	Rank              int
	QueueUsed         int
	QueueMinSlots     int
	QueueMaxSlots     int
	PoolUsed          int
	PoolCapacity      int
	HardReserveNote   string
	OverflowPolicy    string
	RejectKind        string
	BillingMultiplier float64
	BillingChecked    bool
	BillingOK         bool
	BillingDetail     string
}

type GatexTraceStage4 struct {
	DurationMs int64
	Tone       string
	Summary    string
	Rounds     []GatexTraceRoutingRound
}

type GatexTraceRoutingRound struct {
	Label           string
	PoolTag         string
	ModelCode       string
	Mode            string
	Formula         string
	CandidateCount  int
	Pipeline        []GatexTraceFilterStep
	Candidates      []GatexTraceCandidate
	SoftDriftSticky bool
	TTFTP99Overflow bool
}

type GatexTraceFilterStep struct {
	Name  string
	Val   string
	Hit   bool
	Final bool
}

type GatexTraceCandidate struct {
	AccountID   int64
	AccountName string
	Status      string
	Priority    string
	Metric1     string
	Metric2     string
	Reason      string
}

type GatexTraceStage5 struct {
	DurationMs int64
	Tone       string
	Summary    string
	Attempts   []GatexTraceAttempt
}

type GatexTraceAttempt struct {
	Index          int
	Pool           string
	AccountID      int64
	AccountName    string
	Kind           string
	HTTPStatus     string
	Banner         string
	UpstreamModel  string
	Endpoint       string
	TTFTMs         *int64
	StreamMs       *int64
	TotalMs        int64
	CyberPolicy    string
	DecisionTone   string
	DecisionTitle  string
	DecisionDetail string
}

// GatexCallTraceCollector accumulates per-stage trace events for one request.
// All methods are nil-safe and goroutine-safe.
type GatexCallTraceCollector struct {
	mu    sync.Mutex
	snap  GatexCallTraceSnapshot
	start time.Time
	done  bool
}

type gatexCallTraceCtxKey struct{}

// WithGatexCallTrace attaches a new collector to ctx when a sink is installed and sampling is enabled.
func WithGatexCallTrace(ctx context.Context, requestID string, nativeUserID, apiKeyID int64, groupID *int64) (context.Context, *GatexCallTraceCollector) {
	if LoadGatexCallTraceSink() == nil || requestID == "" || LoadGatexCallTraceSamplingMode() == GatexCallTraceSamplingOff {
		return ctx, nil
	}
	col := &GatexCallTraceCollector{
		start: time.Now(),
		snap: GatexCallTraceSnapshot{
			RequestID:    strings.TrimPrefix(strings.TrimSpace(requestID), "client:"),
			NativeUserID: nativeUserID,
			APIKeyID:     apiKeyID,
			GroupID:      groupID,
			CreatedAt:    time.Now().UTC(),
		},
	}
	return context.WithValue(ctx, gatexCallTraceCtxKey{}, col), col
}

// GatexCallTraceFromContext retrieves the active collector, or nil.
func GatexCallTraceFromContext(ctx context.Context) *GatexCallTraceCollector {
	if ctx == nil {
		return nil
	}
	col, _ := ctx.Value(gatexCallTraceCtxKey{}).(*GatexCallTraceCollector)
	return col
}

func (c *GatexCallTraceCollector) SetRequestedModel(model string) {
	if c == nil {
		return
	}
	c.mu.Lock()
	c.snap.RequestedModel = model
	c.mu.Unlock()
}

func (c *GatexCallTraceCollector) SetStage1(s *GatexTraceStage1) {
	if c == nil || s == nil {
		return
	}
	c.mu.Lock()
	c.snap.Stage1 = s
	if c.snap.RequestedModel == "" {
		c.snap.RequestedModel = s.RequestedModel
	}
	c.mu.Unlock()
}

func (c *GatexCallTraceCollector) SetStage2(s *GatexTraceStage2) {
	if c == nil || s == nil {
		return
	}
	c.mu.Lock()
	c.snap.Stage2 = s
	c.mu.Unlock()
}

func (c *GatexCallTraceCollector) UpdateStage2CyberBlocked(detail string) {
	if c == nil {
		return
	}
	c.mu.Lock()
	if c.snap.Stage2 == nil {
		c.snap.Stage2 = &GatexTraceStage2{
			Enabled: true,
			Tone:    "err",
			Summary: "会话安全封禁拦截",
		}
	}
	c.snap.Stage2.Enabled = true
	c.snap.Stage2.CyberSessionBlocked = true
	c.snap.Stage2.Tone = "err"
	c.snap.Stage2.Summary = "会话安全封禁拦截"
	if c.snap.ShortCircuit == "" && detail != "" {
		c.snap.ShortCircuit = detail
	}
	c.mu.Unlock()
}

func (c *GatexCallTraceCollector) SetStage3(s *GatexTraceStage3) {
	if c == nil || s == nil {
		return
	}
	c.mu.Lock()
	cp := *s
	if prev := c.snap.Stage3; prev != nil && prev.BillingChecked && !cp.BillingChecked {
		cp.BillingChecked = prev.BillingChecked
		cp.BillingOK = prev.BillingOK
		cp.BillingDetail = prev.BillingDetail
		if !prev.BillingOK {
			cp.Tone = "err"
			cp.PathTone = "red"
		}
	}
	c.snap.Stage3 = &cp
	c.mu.Unlock()
}

func (c *GatexCallTraceCollector) SetBillingCheck(ok bool, detail string) {
	if c == nil {
		return
	}
	c.mu.Lock()
	if c.snap.Stage3 == nil {
		c.snap.Stage3 = &GatexTraceStage3{Mode: "off", Tone: "ok"}
	}
	c.snap.Stage3.BillingChecked = true
	c.snap.Stage3.BillingOK = ok
	c.snap.Stage3.BillingDetail = detail
	if !ok {
		c.snap.Stage3.Tone = "err"
		c.snap.Stage3.PathTone = "red"
	}
	c.mu.Unlock()
}

func (c *GatexCallTraceCollector) RoutingRoundCount() int {
	if c == nil {
		return 0
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.snap.Stage4 == nil {
		return 0
	}
	return len(c.snap.Stage4.Rounds)
}

func (c *GatexCallTraceCollector) LastRoutingPoolTag() string {
	if c == nil {
		return ""
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.snap.Stage4 == nil || len(c.snap.Stage4.Rounds) == 0 {
		return ""
	}
	return c.snap.Stage4.Rounds[len(c.snap.Stage4.Rounds)-1].PoolTag
}

func (c *GatexCallTraceCollector) AddRoutingRound(r GatexTraceRoutingRound, elapsedMs int64) {
	if c == nil {
		return
	}
	c.mu.Lock()
	if c.snap.Stage4 == nil {
		c.snap.Stage4 = &GatexTraceStage4{Tone: "ok"}
	}
	c.snap.Stage4.DurationMs += elapsedMs
	c.snap.Stage4.Rounds = append(c.snap.Stage4.Rounds, r)
	if c.snap.RoutingMode == "" && r.Mode != "" {
		c.snap.RoutingMode = r.Mode
	}
	c.mu.Unlock()
}

func (c *GatexCallTraceCollector) AddAttempt(a GatexTraceAttempt) {
	if c == nil {
		return
	}
	c.mu.Lock()
	if c.snap.Stage5 == nil {
		c.snap.Stage5 = &GatexTraceStage5{Tone: "ok"}
	}
	if a.Index == 0 {
		a.Index = len(c.snap.Stage5.Attempts) + 1
	}
	c.snap.Stage5.DurationMs += a.TotalMs
	c.snap.Stage5.Attempts = append(c.snap.Stage5.Attempts, a)
	c.mu.Unlock()
}

func (c *GatexCallTraceCollector) SetShortCircuit(msg string) {
	if c == nil {
		return
	}
	c.mu.Lock()
	c.snap.ShortCircuit = msg
	c.mu.Unlock()
}

// FinalizeAndFlush computes final timeline/pills/summaries and submits the trace asynchronously.
// Safe to call via defer; subsequent calls are no-ops.
func (c *GatexCallTraceCollector) FinalizeAndFlush(statusCode int) {
	if c == nil {
		return
	}
	c.mu.Lock()
	if c.done {
		c.mu.Unlock()
		return
	}
	c.done = true
	c.snap.StatusCode = statusCode
	c.snap.TotalMs = time.Since(c.start).Milliseconds()
	if c.snap.TotalMs < 0 {
		c.snap.TotalMs = 0
	}
	c.buildSummaryLocked()
	snapCopy := c.snap
	c.mu.Unlock()

	mode := LoadGatexCallTraceSamplingMode()
	if mode == GatexCallTraceSamplingOff {
		return
	}
	if mode == GatexCallTraceSamplingAbnormal && !isGatexCallTraceAbnormal(&snapCopy, LoadGatexCallTraceSlowThresholdMs()) {
		return
	}
	if sink := LoadGatexCallTraceSink(); sink != nil {
		sink.EnqueueTrace(&snapCopy)
	}
}

func isGatexCallTraceAbnormal(s *GatexCallTraceSnapshot, slowMs int64) bool {
	if s == nil {
		return false
	}
	// 1. 异常与拦截
	if s.StatusCode == 0 || s.StatusCode >= 400 || s.ShortCircuit != "" {
		return true
	}
	if s.Stage1 != nil && (s.Stage1.Tone == "err" || s.Stage1.Tone == "warn") {
		return true
	}
	if s.Stage2 != nil && (s.Stage2.CyberSessionBlocked || s.Stage2.Tone == "err" || s.Stage2.Tone == "warn") {
		return true
	}
	// 2. 排队 / 溢出 / 降级 / 拒绝
	if s.Stage3 != nil {
		st3 := s.Stage3
		if st3.Tone == "err" || st3.Tone == "warn" ||
			st3.WaitMs > 0 || st3.Rank > 0 || st3.RejectKind != "" ||
			!st3.BillingOK && st3.BillingChecked ||
			st3.Path == "overflow_fallback" || st3.Path == "fail_open_degraded" ||
			strings.HasPrefix(st3.Path, "rejected_") || strings.HasPrefix(st3.Path, "queued_") {
			return true
		}
	}
	// 3. 切源 / 多轮路由 / 回退
	if s.Stage4 != nil {
		if s.Stage4.Tone == "err" || s.Stage4.Tone == "warn" || len(s.Stage4.Rounds) > 1 {
			return true
		}
		for i := range s.Stage4.Rounds {
			r := &s.Stage4.Rounds[i]
			if r.SoftDriftSticky || r.TTFTP99Overflow {
				return true
			}
		}
	}
	if s.Stage5 != nil {
		if s.Stage5.Tone == "err" || s.Stage5.Tone == "warn" || len(s.Stage5.Attempts) > 1 {
			return true
		}
		for i := range s.Stage5.Attempts {
			a := &s.Stage5.Attempts[i]
			if a.Kind != "" && a.Kind != "ok" {
				return true
			}
			if a.TTFTMs != nil && *a.TTFTMs >= defaultGatexCallTraceSlowTTFT {
				return true
			}
		}
	}
	// 4. 慢请求
	if slowMs > 0 && s.TotalMs >= slowMs {
		return true
	}
	return false
}

func gatexRoutingModeDisplayName(mode string) string {
	switch strings.TrimSpace(mode) {
	case "ModeDefault":
		return "默认亲和均衡"
	case "ModeTTFT":
		return "首字速度优先"
	case "ModeTPOT":
		return "吞吐速度优先"
	case "ModeWeight":
		return "平滑权重分配"
	case "FallbackOrder":
		return "兜底备源顺序"
	case "StickyHit":
		return "会话粘性直达"
	default:
		return strings.TrimSpace(mode)
	}
}

func (c *GatexCallTraceCollector) buildSummaryLocked() {
	s := &c.snap
	// Timeline segments
	var tl []GatexTraceTimelineSeg
	if s.Stage1 != nil && s.Stage1.DurationMs > 0 {
		tl = append(tl, GatexTraceTimelineSeg{Label: "请求接入", Ms: s.Stage1.DurationMs, Color: "#64748b"})
	}
	if s.Stage2 != nil && s.Stage2.Enabled {
		col := "#7c3aed"
		if s.Stage2.Tone == "err" {
			col = "#dc2626"
		}
		tl = append(tl, GatexTraceTimelineSeg{Label: "安全审核", Ms: s.Stage2.DurationMs, Color: col})
	}
	if s.Stage3 != nil && s.Stage3.Mode != "" && s.Stage3.Mode != "off" {
		col := "#10b981"
		switch s.Stage3.Tone {
		case "warn":
			col = "#f59e0b"
		case "err":
			col = "#dc2626"
		}
		tl = append(tl, GatexTraceTimelineSeg{Label: "准入预检", Ms: s.Stage3.DurationMs, Color: col})
	}
	if s.Stage4 != nil && len(s.Stage4.Rounds) > 0 {
		tl = append(tl, GatexTraceTimelineSeg{Label: "路由选源", Ms: s.Stage4.DurationMs, Color: "#2563eb"})
		if len(s.Stage4.Rounds) > 1 {
			s.Stage4.Tone = "warn"
		}
		if s.Stage4.Summary == "" {
			strat := gatexRoutingModeDisplayName(s.RoutingMode)
			lastRound := s.Stage4.Rounds[len(s.Stage4.Rounds)-1]
			selectedName := ""
			for _, cand := range lastRound.Candidates {
				if cand.Status == "selected" {
					selectedName = cand.AccountName
					break
				}
			}
			if len(s.Stage4.Rounds) > 1 {
				s.Stage4.Summary = strat + " · 共 " + itoaSmall(len(s.Stage4.Rounds)) + " 轮选源"
			} else if selectedName != "" {
				s.Stage4.Summary = strat + " · 选中 " + selectedName
			} else if strat != "" {
				s.Stage4.Summary = strat
			}
		}
	}
	if s.Stage5 != nil && len(s.Stage5.Attempts) > 0 {
		hasFail := false
		for _, a := range s.Stage5.Attempts {
			col := "#10b981"
			switch a.Kind {
			case "fail":
				col = "#ef4444"
				hasFail = true
			case "veto":
				col = "#f59e0b"
				hasFail = true
			case "cancel":
				col = "#64748b"
			}
			tl = append(tl, GatexTraceTimelineSeg{
				Label: a.Pool + " #" + itoaSmall(a.Index),
				Ms:    a.TotalMs,
				Color: col,
			})
		}
		if s.StatusCode >= 400 {
			s.Stage5.Tone = "err"
		} else if hasFail {
			s.Stage5.Tone = "warn"
		}
		if s.Stage5.Summary == "" {
			n := len(s.Stage5.Attempts)
			last := s.Stage5.Attempts[n-1]
			if s.StatusCode >= 400 {
				s.Stage5.Summary = "上游调用失败 · 共 " + itoaSmall(n) + " 次尝试"
			} else if n > 1 {
				s.Stage5.Summary = "切源重试后成功 · 共 " + itoaSmall(n) + " 次尝试"
			} else if last.AccountName != "" {
				s.Stage5.Summary = "成功（200）· " + last.AccountName
			} else {
				s.Stage5.Summary = "成功（200）"
			}
		}
	}
	s.Timeline = tl

	// Outcome pills
	var pills []GatexTracePill
	if s.Stage3 != nil && s.Stage3.Mode != "" && s.Stage3.Mode != "off" && s.Stage3.QueueCode != "" {
		pills = append(pills, GatexTracePill{Text: "归属队列: " + s.Stage3.QueueCode, Tone: "blue"})
	}
	if s.RoutingMode != "" {
		pills = append(pills, GatexTracePill{Text: "策略: " + gatexRoutingModeDisplayName(s.RoutingMode), Tone: "slate"})
	}
	if s.Stage5 != nil && len(s.Stage5.Attempts) > 1 {
		pills = append(pills, GatexTracePill{Text: "重试 " + itoaSmall(len(s.Stage5.Attempts)-1) + " 次", Tone: "amber"})
	}
	stTone := "green"
	if s.StatusCode == 499 {
		stTone = "slate"
	} else if s.StatusCode == 429 || s.StatusCode == 402 {
		stTone = "amber"
	} else if s.StatusCode >= 400 {
		stTone = "red"
	}
	if s.StatusCode > 0 {
		pills = append(pills, GatexTracePill{Text: "HTTP " + itoaSmall(s.StatusCode), Tone: stTone})
	}
	s.OutcomePills = pills
}

func itoaSmall(n int) string {
	if n == 0 {
		return "0"
	}
	neg := n < 0
	if neg {
		n = -n
	}
	var buf [20]byte
	i := len(buf)
	for n > 0 {
		i--
		buf[i] = byte('0' + n%10)
		n /= 10
	}
	if neg {
		i--
		buf[i] = '-'
	}
	return string(buf[i:])
}
