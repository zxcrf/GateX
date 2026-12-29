// Package calltrace implements sidecar per-request call trace persistence,
// bounded async batch writing, retention cleanup, and role-based redaction.
package calltrace

import "time"

// TraceRecord is the persisted JSONB payload for a single gateway request.
type TraceRecord struct {
	RequestID      string            `json:"request_id"`
	NativeUserID   int64             `json:"native_user_id"`
	APIKeyID       int64             `json:"api_key_id"`
	GroupID        *int64            `json:"group_id,omitempty"`
	RequestedModel string            `json:"requested_model"`
	RoutingMode    string            `json:"routing_mode,omitempty"`
	StatusCode     int               `json:"status_code"`
	TotalMs        int64             `json:"total_ms"`
	CreatedAt      time.Time         `json:"created_at"`
	OutcomePills   []OutcomePill     `json:"outcome_pills,omitempty"`
	Timeline       []TimelineSeg     `json:"timeline,omitempty"`
	Stage1         *Stage1Ingress    `json:"stage1,omitempty"`
	Stage2         *Stage2Security   `json:"stage2,omitempty"`
	Stage3         *Stage3Admission  `json:"stage3,omitempty"`
	Stage4         *Stage4Routing    `json:"stage4,omitempty"`
	Stage5         *Stage5Southbound `json:"stage5,omitempty"`
	ShortCircuit   string            `json:"short_circuit,omitempty"`
}

// OutcomePill is a compact status badge rendered at the top of the drawer.
type OutcomePill struct {
	Text string `json:"text"`
	Tone string `json:"tone"` // green | amber | red | blue | purple | slate
}

// TimelineSeg represents one proportional latency segment in the top bar.
type TimelineSeg struct {
	Label string `json:"label"`
	Ms    int64  `json:"ms"`
	Color string `json:"color"`
}

// Stage1Ingress captures ingress validation, channel model mapping, composite routing, and allowlist.
type Stage1Ingress struct {
	DurationMs       int64  `json:"duration_ms"`
	Tone             string `json:"tone"`
	Summary          string `json:"summary"`
	RequestedModel   string `json:"requested_model"`
	ChannelMapped    bool   `json:"channel_mapped"`
	ChannelID        int64  `json:"channel_id,omitempty"`
	MappedModel      string `json:"mapped_model,omitempty"`
	BillingSource    string `json:"billing_source,omitempty"`
	CompositeMatched bool   `json:"composite_matched"`
	CompositeSource  string `json:"composite_source,omitempty"`
	TargetPlatform   string `json:"target_platform,omitempty"`
	UpstreamModel    string `json:"upstream_model,omitempty"`
	Endpoint         string `json:"endpoint,omitempty"`
	CompositeDetail  string `json:"composite_detail,omitempty"`
	AllowlistStatus  string `json:"allowlist_status,omitempty"`
}

// Stage2Security captures input security audit (ContentModeration, PromptGuard, cyber session block).
type Stage2Security struct {
	DurationMs          int64  `json:"duration_ms"`
	Tone                string `json:"tone"`
	Summary             string `json:"summary"`
	Enabled             bool   `json:"enabled"`
	CyberSessionBlocked bool   `json:"cyber_session_blocked"`
	ModerationMode      string `json:"moderation_mode,omitempty"`
	ModerationAction    string `json:"moderation_action,omitempty"`
	ModerationDetail    string `json:"moderation_detail,omitempty"`
	PromptGuardMode     string `json:"prompt_guard_mode,omitempty"`
	PromptGuardDecision string `json:"prompt_guard_decision,omitempty"`
	PromptGuardDetail   string `json:"prompt_guard_detail,omitempty"`
}

// Stage3Admission captures QoS queue admission + billing eligibility / inflight balance reservation.
type Stage3Admission struct {
	DurationMs        int64   `json:"duration_ms"`
	Tone              string  `json:"tone"`
	Summary           string  `json:"summary"`
	QueueID           int64   `json:"queue_id,omitempty"`
	QueueCode         string  `json:"queue_code,omitempty"`
	IsVIP             bool    `json:"is_vip"`
	Mode              string  `json:"mode,omitempty"` // enforce | shadow | off
	Level             string  `json:"level,omitempty"`
	Path              string  `json:"path,omitempty"`
	PathTone          string  `json:"path_tone,omitempty"`
	WaitMs            int64   `json:"wait_ms"`
	MaxWaitMs         int64   `json:"max_wait_ms,omitempty"`
	Rank              int     `json:"rank,omitempty"`
	QueueUsed         int     `json:"queue_used,omitempty"`
	QueueMinSlots     int     `json:"queue_min_slots,omitempty"`
	QueueMaxSlots     int     `json:"queue_max_slots,omitempty"`
	PoolUsed          int     `json:"pool_used,omitempty"`
	PoolCapacity      int     `json:"pool_capacity,omitempty"`
	HardReserveNote   string  `json:"hard_reserve_note,omitempty"`
	OverflowPolicy    string  `json:"overflow_policy,omitempty"`
	RejectKind        string  `json:"reject_kind,omitempty"`
	BillingMultiplier float64 `json:"billing_multiplier,omitempty"`
	BillingChecked    bool    `json:"billing_checked"`
	BillingOK         bool    `json:"billing_ok"`
	BillingDetail     string  `json:"billing_detail,omitempty"`
}

// Stage4Routing holds one or more routing rounds (initial primary, fallback switch, profit veto re-select, cross-model).
type Stage4Routing struct {
	DurationMs int64          `json:"duration_ms"`
	Tone       string         `json:"tone"`
	Summary    string         `json:"summary"`
	Rounds     []RoutingRound `json:"rounds,omitempty"`
}

// RoutingRound captures one invocation of routing selection.
type RoutingRound struct {
	Label           string              `json:"label"`
	PoolTag         string              `json:"pool_tag"`
	ModelCode       string              `json:"model_code,omitempty"`
	Mode            string              `json:"mode"`
	Formula         string              `json:"formula"`
	CandidateCount  int                 `json:"candidate_count"`
	Pipeline        []FilterStep        `json:"pipeline,omitempty"`
	Candidates      []CandidateSnapshot `json:"candidates,omitempty"`
	SoftDriftSticky bool                `json:"soft_drift_sticky,omitempty"`
	TTFTP99Overflow bool                `json:"ttft_p99_overflow,omitempty"`
}

// FilterStep summarizes one stage in the candidate filter pipeline.
type FilterStep struct {
	Name  string `json:"name"`
	Val   string `json:"val"`
	Hit   bool   `json:"hit,omitempty"`
	Final bool   `json:"final,omitempty"`
}

// CandidateSnapshot records one candidate's ranking metrics or exclusion reason.
type CandidateSnapshot struct {
	AccountID   int64  `json:"account_id,omitempty"`
	AccountName string `json:"account_name"`
	Status      string `json:"status"` // selected | backup | excluded
	Priority    string `json:"priority"`
	Metric1     string `json:"metric1"`
	Metric2     string `json:"metric2"`
	Reason      string `json:"reason"`
}

// Stage5Southbound records every southbound execution / veto / retry / failover attempt.
type Stage5Southbound struct {
	DurationMs int64           `json:"duration_ms"`
	Tone       string          `json:"tone"`
	Summary    string          `json:"summary"`
	Attempts   []AttemptRecord `json:"attempts,omitempty"`
}

// AttemptRecord captures one attempt inside the southbound forwarding loop.
type AttemptRecord struct {
	Index          int    `json:"index"`
	Pool           string `json:"pool"`
	AccountID      int64  `json:"account_id,omitempty"`
	AccountName    string `json:"account_name"`
	Kind           string `json:"kind"` // ok | fail | veto | cancel
	HTTPStatus     string `json:"http_status"`
	Banner         string `json:"banner,omitempty"`
	UpstreamModel  string `json:"upstream_model,omitempty"`
	Endpoint       string `json:"endpoint,omitempty"`
	TTFTMs         *int64 `json:"ttft_ms,omitempty"`
	StreamMs       *int64 `json:"stream_ms,omitempty"`
	TotalMs        int64  `json:"total_ms"`
	CyberPolicy    string `json:"cyber_policy,omitempty"`
	DecisionTone   string `json:"decision_tone"` // ok | retry | stop | cancel
	DecisionTitle  string `json:"decision_title"`
	DecisionDetail string `json:"decision_detail"`
}

// ViewResponse is the HTTP DTO returned by GET /call-traces/:request_id.
type ViewResponse struct {
	Found           bool         `json:"found"`
	Expired         bool         `json:"expired"`
	Redacted        bool         `json:"redacted"`
	RetentionDays   int          `json:"retention_days"`
	SamplingMode    SamplingMode `json:"sampling_mode,omitempty"`
	SlowThresholdMs int64        `json:"slow_threshold_ms,omitempty"`
	Trace           *TraceRecord `json:"trace,omitempty"`
}

// SamplingMode controls which gateway requests are persisted to gatex_call_traces.
type SamplingMode string

const (
	SamplingAll      SamplingMode = "all"
	SamplingAbnormal SamplingMode = "abnormal"
	SamplingOff      SamplingMode = "off"
)

// SettingsView is the HTTP DTO returned by GET/PUT /admin/call-trace/settings.
type SettingsView struct {
	SamplingMode    SamplingMode `json:"sampling_mode"`
	SlowThresholdMs int64        `json:"slow_threshold_ms"`
	RetentionDays   int          `json:"retention_days"`
	Stats           Stats        `json:"stats"`
}
