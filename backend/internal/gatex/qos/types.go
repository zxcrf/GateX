// Package qos implements GateX's tiered scenario concurrency queues, VIP
// fast-track admission with lockless virtual-deadline aging, Redis Cluster
// single-slot Lua admission control, capacity debouncing, and PostgreSQL store.
package qos

import (
	"context"
	"errors"
	"fmt"
	"math"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"
)

// Rollout modes (global default and per-model override).
const (
	ModeOff     = "off"
	ModeShadow  = "shadow"
	ModeEnforce = "enforce"
	ModeInherit = "inherit"
)

// Overflow modes when a waiting queue times out, reaches wait depth, or C_m == 0.
const (
	OverflowFallback  = "fallback"
	OverflowRetryPool = "retry_pool"
	OverflowFailFast  = "fail_fast"
)

// Wait depth modes controlling how max waiting queue length is computed.
const (
	WaitDepthModePct      = "pct"
	WaitDepthModeFixed    = "fixed"
	DefaultWaitDepthMode  = WaitDepthModePct
	DefaultWaitDepthValue = 50
	MaxWaitDepthPct       = 500
)

// Billing multiplier preset tiers (0.5x economy, 1.0x standard default, 1.5x premium)
// and custom range bounds (0.10 ~ 10.00, up to 2 decimal places).
const (
	BillingMultiplierEconomy  = 0.5
	BillingMultiplierStandard = 1.0
	BillingMultiplierPremium  = 1.5
	BillingMultiplierMin      = 0.10
	BillingMultiplierMax      = 10.00
)

// Redis queue metadata states.
const (
	StateActive   = "active"
	StateDraining = "draining"
)

// Limits and defaults aligned with the routing-qos technical specification.
const (
	MaxCodeLen     = 64
	MaxNameLen     = 100
	MaxDescLen     = 500
	MaxGroupTagLen = 64
	MinPriority    = 1
	MaxPriority    = 4
	MinWaitSeconds = 1
	MaxWaitSeconds = 300
	MaxAgeDelayMs  = int64(10_000)

	StreamPingDelay                  = 12 * time.Second
	DefaultLeaseTTL                  = 60 * time.Second
	DefaultHeartbeatInterval         = 20 * time.Second
	DefaultAdmitTimeout              = 350 * time.Millisecond
	DefaultWaitLivenessTTL           = 3 * time.Second
	DefaultMetricsCacheTTL           = 1 * time.Second
	DefaultWakeupPoll                = 100 * time.Millisecond
	DefaultPollInterval              = 2 * time.Second
	DefaultRefreshInterval           = 10 * time.Second
	DefaultCapacityReconcileInterval = 5 * time.Second
	DefaultCapacityUpDebounce        = 30 * time.Second
	DefaultChangeDebounce            = 250 * time.Millisecond
	DefaultStatsFlushInterval        = 5 * time.Second
	DefaultStatsRetention            = 7 * 24 * time.Hour
	DefaultStaleCfgReloadCooldown    = 2 * time.Second
	DefaultUsageMetaRetentionDays    = 31
	DefaultUsageMetaCleanupInterval  = 1 * time.Hour
	defaultUsageMetaCleanupBatch     = 2000
	defaultUsageMetaCleanupMaxBatch  = 20
)

var (
	codeRegexp = regexp.MustCompile(`^[a-z][a-z0-9_-]{1,63}$`)
	// queueCodeRegexp: queue codes keep their case and may hold single spaces ("Tier 1").
	queueCodeRegexp = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9 _-]{0,62}[A-Za-z0-9_-]$`)

	ErrInvalidInput            = errors.New("gatex qos: invalid input")
	ErrQueueNotFound           = errors.New("gatex qos: queue not found")
	ErrQueueCodeTaken          = errors.New("gatex qos: queue code already exists")
	ErrQueueNameTaken          = errors.New("gatex qos: queue name already exists")
	ErrDefaultQueueLocked      = errors.New("gatex qos: default queue cannot be disabled, deleted, or modified in min_pct")
	ErrMinPctExceeded          = errors.New("gatex qos: sum of enabled non-default min_pct exceeds 100")
	ErrTemplateNotFound        = errors.New("gatex qos: template not found")
	ErrTemplateCodeTaken       = errors.New("gatex qos: template code already exists")
	ErrTemplateNameTaken       = errors.New("gatex qos: template name already exists")
	ErrPolicyNotFound          = errors.New("gatex qos: routing policy not found")
	ErrUserNotFound            = errors.New("gatex qos: user not found")
	ErrAPIKeyNotFound          = errors.New("gatex qos: api key not found")
	ErrModelNotFound           = errors.New("gatex qos: model not found")
	ErrFallbackSourceUnlimited = errors.New("gatex qos: overflow_mode fallback requires all enabled fallback sources to configure concurrency > 0")
)

// InputError identifies a single invalid request field; it wraps ErrInvalidInput.
type InputError struct {
	Field  string
	Reason string
}

func (e *InputError) Error() string {
	return fmt.Sprintf("gatex qos: invalid %s: %s", e.Field, e.Reason)
}

func (e *InputError) Unwrap() error { return ErrInvalidInput }

func invalid(field, reason string) error { return &InputError{Field: field, Reason: reason} }

// OverflowFallbackError is mapped into service execution by the admitter adapter.
type OverflowFallbackError struct{}

func (OverflowFallbackError) Error() string { return "gatex qos: overflow to fallback" }

// Settings holds the global QoS rollout configuration.
type Settings struct {
	GlobalMode string    `json:"global_mode"`
	UpdatedAt  time.Time `json:"updated_at"`
}

// Template defines reusable default settings for newly created queues.
type Template struct {
	ID                       int64     `json:"id"`
	Code                     string    `json:"code"`
	Name                     string    `json:"name"`
	Description              string    `json:"description"`
	DefaultPriority          int       `json:"default_priority"`
	DefaultMaxWaitSeconds    int       `json:"default_max_wait_seconds"`
	DefaultWaitDepthMode     string    `json:"default_wait_depth_mode"`
	DefaultWaitDepthValue    int       `json:"default_wait_depth_value"`
	DefaultPerUserMax        int       `json:"default_per_user_max"`
	DefaultOverflowMode      string    `json:"default_overflow_mode"`
	DefaultRoutingPolicyID   *int64    `json:"default_routing_policy_id"`
	DefaultRoutingPolicyCode string    `json:"default_routing_policy_code,omitempty"`
	DefaultRoutingPolicyName string    `json:"default_routing_policy_name,omitempty"`
	DefaultProfileISL        int       `json:"default_profile_isl"`
	DefaultProfileOSL        int       `json:"default_profile_osl"`
	DefaultProfileCacheHit   int       `json:"default_profile_cache_hit_pct"`
	DefaultMinPct            int       `json:"default_min_pct"`
	DefaultMaxPct            int       `json:"default_max_pct"`
	IsBuiltin                bool      `json:"is_builtin"`
	CreatedAt                time.Time `json:"created_at"`
	UpdatedAt                time.Time `json:"updated_at"`
}

// Queue represents a global scenario concurrency queue.
type Queue struct {
	ID                int64     `json:"id"`
	Code              string    `json:"code"`
	Name              string    `json:"name"`
	Description       string    `json:"description"`
	TemplateID        *int64    `json:"template_id"`
	TemplateCode      string    `json:"template_code,omitempty"`
	TemplateName      string    `json:"template_name,omitempty"`
	Priority          int       `json:"priority"`
	MaxWaitSeconds    int       `json:"max_wait_seconds"`
	WaitDepthMode     string    `json:"wait_depth_mode"`
	WaitDepthValue    int       `json:"wait_depth_value"`
	OverflowMode      string    `json:"overflow_mode"`
	MinPct            int       `json:"min_pct"`
	MaxPct            int       `json:"max_pct"`
	HardReserve       bool      `json:"hard_reserve"`
	PerKeyMax         int       `json:"per_key_max"`
	PerUserMax        int       `json:"per_user_max"`
	GroupTag          string    `json:"group_tag"`
	RoutingPolicyID   *int64    `json:"routing_policy_id"`
	RoutingPolicyCode string    `json:"routing_policy_code,omitempty"`
	RoutingPolicyName string    `json:"routing_policy_name,omitempty"`
	ProfileISL        int       `json:"profile_isl"`
	ProfileOSL        int       `json:"profile_osl"`
	ProfileCacheHit   int       `json:"profile_cache_hit_pct"`
	BillingMultiplier float64   `json:"billing_multiplier"`
	Enabled           bool      `json:"enabled"`
	IsDefault         bool      `json:"is_default"`
	BoundKeyCount     int       `json:"bound_key_count"`
	BoundUserCount    int       `json:"bound_user_count"`
	CreatedAt         time.Time `json:"created_at"`
	UpdatedAt         time.Time `json:"updated_at"`
}

// BindableKey describes an API key eligible for queue assignment or inspection.
type BindableKey struct {
	APIKeyID          int64      `json:"api_key_id"`
	KeyName           string     `json:"key_name"`
	MaskedKey         string     `json:"masked_key"`
	Status            string     `json:"status"`
	TeamID            int64      `json:"team_id"`
	TeamCode          string     `json:"team_code"`
	TeamName          string     `json:"team_name"`
	MemberID          int64      `json:"member_id"`
	GatexUserID       int64      `json:"gatex_user_id"`
	UserEmail         string     `json:"user_email"`
	UserDisplayName   string     `json:"user_display_name"`
	UserIsVIP         bool       `json:"user_is_vip"`
	QueueID           *int64     `json:"queue_id"`
	QueueCode         string     `json:"queue_code"`
	QueueName         string     `json:"queue_name"`
	InheritedFromUser bool       `json:"inherited_from_user,omitempty"`
	UserQueueID       *int64     `json:"user_queue_id,omitempty"`
	UserQueueName     string     `json:"user_queue_name,omitempty"`
	KeyIsVIP          bool       `json:"key_is_vip"`
	VIPGrantedAt      *time.Time `json:"vip_granted_at,omitempty"`
	PerKeyMaxOverride *int       `json:"per_key_max_override,omitempty"`
	RoutingPolicyID   *int64     `json:"routing_policy_id,omitempty"`
	RoutingPolicyName string     `json:"routing_policy_name,omitempty"`
}

// KeyQuery filters bindable key listings.
type KeyQuery struct {
	TeamID               int64
	QueueID              *int64 // 0 filters default/unbound keys when positive pointer == 0
	Unbound              bool
	AssignableForQueueID int64
	Search               string
	Page                 int
	PageSize             int
}

// BindableUser describes a GateX user eligible for default queue binding.
type BindableUser struct {
	UserID      int64    `json:"user_id"`
	Email       string   `json:"email"`
	DisplayName string   `json:"display_name"`
	Status      string   `json:"status"`
	IsVIP       bool     `json:"is_vip"`
	Teams       []string `json:"teams"`
	KeyCount    int      `json:"key_count"`
	QueueID     *int64   `json:"queue_id"`
	QueueCode   string   `json:"queue_code"`
	QueueName   string   `json:"queue_name"`
	IsDefault   bool     `json:"is_default"`
}

// UserQuery filters bindable user listings.
type UserQuery struct {
	QueueID              *int64
	Unbound              bool
	AssignableForQueueID int64
	Search               string
	Page                 int
	PageSize             int
}

// VIPUserItem represents a user with VIP priority enabled.
type VIPUserItem struct {
	UserID       int64      `json:"user_id"`
	Email        string     `json:"email"`
	DisplayName  string     `json:"display_name"`
	Status       string     `json:"status"`
	IsVIP        bool       `json:"is_vip"`
	VIPGrantedAt *time.Time `json:"vip_granted_at,omitempty"`
	Teams        []string   `json:"teams"`
}

// VIPKeyItem represents an API key with VIP priority enabled.
type VIPKeyItem struct {
	APIKeyID     int64      `json:"api_key_id"`
	KeyName      string     `json:"key_name"`
	MaskedKey    string     `json:"masked_key"`
	Status       string     `json:"status"`
	TeamID       int64      `json:"team_id"`
	TeamName     string     `json:"team_name"`
	UserEmail    string     `json:"user_email"`
	QueueID      *int64     `json:"queue_id"`
	QueueName    string     `json:"queue_name"`
	IsVIP        bool       `json:"is_vip"`
	VIPGrantedAt *time.Time `json:"vip_granted_at,omitempty"`
}

// VIPList bundles both VIP dimensions managed from one tab.
type VIPList struct {
	Users []VIPUserItem `json:"users"`
	Keys  []VIPKeyItem  `json:"keys"`
}

// UserVIPState exposes the person's VIP attributes.
type UserVIPState struct {
	UserID       int64
	IsVIP        bool
	VIPGrantedAt *time.Time
}

// ModelOverrideEntry represents one queue's custom quota on a specific model.
type ModelOverrideEntry struct {
	QueueID                 int64   `json:"queue_id"`
	QueueCode               string  `json:"queue_code"`
	QueueName               string  `json:"queue_name"`
	Priority                int     `json:"priority"`
	IsDefault               bool    `json:"is_default"`
	MinPct                  int     `json:"min_pct"`
	MaxPct                  int     `json:"max_pct"`
	EffectiveMin            int     `json:"effective_min_slots"`
	EffectiveMax            int     `json:"effective_max_slots"`
	GlobalMinPct            int     `json:"global_min_pct"`
	GlobalMaxPct            int     `json:"global_max_pct"`
	HardReserve             bool    `json:"hard_reserve"`
	HardReserveConfigured   bool    `json:"hard_reserve_configured"`
	WaitDepthMode           *string `json:"wait_depth_mode,omitempty"`
	WaitDepthValue          *int    `json:"wait_depth_value,omitempty"`
	GlobalWaitDepthMode     string  `json:"global_wait_depth_mode"`
	GlobalWaitDepthValue    int     `json:"global_wait_depth_value"`
	EffectiveWaitDepthMode  string  `json:"effective_wait_depth_mode"`
	EffectiveWaitDepthValue int     `json:"effective_wait_depth_value"`
	EffectiveWaitDepth      int     `json:"effective_wait_depth"`
	PerKeyMax               int     `json:"per_key_max"`
	PerUserMax              int     `json:"per_user_max"`
	MaxWaitSeconds          int     `json:"max_wait_seconds"`
	OverflowMode            string  `json:"overflow_mode"`
}

// SharedProviderModelRef identifies one published model sharing a primary provider account.
type SharedProviderModelRef struct {
	ModelID     int64  `json:"model_id"`
	ModelCode   string `json:"model_code"`
	EffectiveCM int    `json:"effective_cm"`
	CappedCM    int    `json:"capped_cm"`
	Passthrough bool   `json:"passthrough"`
}

// SharedProviderWarning flags a finite-concurrency primary provider shared by
// multiple published models whose effective capacities exceed the provider cap.
type SharedProviderWarning struct {
	AccountID           int64                    `json:"account_id"`
	AccountName         string                   `json:"account_name"`
	ProviderConcurrency int                      `json:"provider_concurrency"`
	SumEffectiveCM      int                      `json:"sum_effective_cm"`
	HasUnlimitedModel   bool                     `json:"has_unlimited_model,omitempty"`
	Models              []SharedProviderModelRef `json:"models"`
}

// IsolationWarning flags a mixed primary source pool paired with an active hard-filter policy.
type IsolationWarning struct {
	Kind        string   `json:"kind"` // "region_hard_filter" | "vip_hard_filter"
	PolicyNames []string `json:"policy_names"`
	Detail      string   `json:"detail"`
}

// ModelPrimarySourceCapacity shows each enabled primary source's concurrency contribution.
type ModelPrimarySourceCapacity struct {
	AccountID        int64    `json:"account_id"`
	AccountName      string   `json:"account_name"`
	Concurrency      int      `json:"concurrency"`
	Health           string   `json:"health"`
	Counted          bool     `json:"counted"`
	Region           string   `json:"region,omitempty"`
	PerformanceTier  string   `json:"performance_tier,omitempty"`
	SharedOtherCM    int      `json:"shared_other_cm,omitempty"`
	SharedModelCodes []string `json:"shared_model_codes,omitempty"`
}

// ModelCapacityDetail combines a catalog model's C_m breakdown with queue allocations.
type ModelCapacityDetail struct {
	ModelID                int64                        `json:"model_id"`
	ModelCode              string                       `json:"model_code"`
	CappedCM               int                          `json:"capped_cm"`
	RawCM                  int                          `json:"raw_cm"`
	EffectiveCM            int                          `json:"effective_cm"`
	Passthrough            bool                         `json:"passthrough"`
	QoSMode                string                       `json:"qos_mode"`
	GlobalMode             string                       `json:"global_mode"`
	EffectiveMode          string                       `json:"effective_mode"`
	QoSOverrideEnabled     bool                         `json:"qos_override_enabled"`
	RowVersion             int64                        `json:"row_version"`
	PrimarySources         []ModelPrimarySourceCapacity `json:"primary_sources"`
	Allocations            []ModelOverrideEntry         `json:"allocations"`
	SharedProviderWarnings []SharedProviderWarning      `json:"shared_provider_warnings,omitempty"`
	IsolationWarnings      []IsolationWarning           `json:"isolation_warnings,omitempty"`
}

// QueueMetrics reports real-time and cumulative QoS stats for one queue on a model.
type QueueMetrics struct {
	QueueID                 int64   `json:"queue_id"`
	QueueCode               string  `json:"queue_code"`
	QueueName               string  `json:"queue_name"`
	Priority                int     `json:"priority"`
	IsDefault               bool    `json:"is_default"`
	MinPct                  int     `json:"min_pct"`
	MaxPct                  int     `json:"max_pct"`
	MinSlots                int     `json:"min_slots"`
	MaxSlots                int     `json:"max_slots"`
	MaxWaitDepth            int     `json:"max_wait_depth"`
	OverflowMode            string  `json:"overflow_mode"`
	PerUserMax              int     `json:"per_user_max"`
	GroupTag                string  `json:"group_tag"`
	HardReserve             bool    `json:"hard_reserve"`
	HardReserveConfigured   bool    `json:"hard_reserve_configured"`
	Inflight                int64   `json:"inflight"`
	Waiting                 int64   `json:"waiting"`
	AdmittedTotal           int64   `json:"admitted_total"`
	EnqueuedTotal           int64   `json:"enqueued_total"`
	TimeoutTotal            int64   `json:"timeout_total"`
	OverflowTotal           int64   `json:"overflow_total"`
	QueueFullTotal          int64   `json:"queue_full_total"`
	RejectedTotal           int64   `json:"rejected_total"`
	TimeoutRejectedTotal    int64   `json:"timeout_rejected_total"`
	BusyRejectedTotal       int64   `json:"busy_rejected_total"`
	NoCapacityRejectedTotal int64   `json:"no_capacity_rejected_total"`
	ShadowTotal             int64   `json:"shadow_total"`
	ShadowWouldBlock        int64   `json:"shadow_would_block_total"`
	ShadowWouldBlockRate    float64 `json:"shadow_would_block_rate"`
	WaitP50Ms               int64   `json:"wait_p50_ms"`
	WaitP95Ms               int64   `json:"wait_p95_ms"`
}

// ModelMetrics reports live concurrency and queue metrics for one published model.
type ModelMetrics struct {
	ModelID                int64                   `json:"model_id"`
	ModelCode              string                  `json:"model_code"`
	EffectiveCM            int                     `json:"effective_cm"`
	RawCM                  int                     `json:"raw_cm"`
	Passthrough            bool                    `json:"passthrough"`
	DebouncePending        bool                    `json:"debounce_pending"`
	EffectiveMode          string                  `json:"effective_mode"`
	QoSOverrideEnabled     bool                    `json:"qos_override_enabled"`
	InflightTotal          int64                   `json:"inflight_total"`
	WaitingTotal           int64                   `json:"waiting_total"`
	CMChangesTotal         int64                   `json:"cm_changes_total"`
	Queues                 []QueueMetrics          `json:"queues"`
	SharedProviderWarnings []SharedProviderWarning `json:"shared_provider_warnings,omitempty"`
	IsolationWarnings      []IsolationWarning      `json:"isolation_warnings,omitempty"`
}

// MetricsSnapshot is returned by GET /admin/qos/metrics.
type MetricsSnapshot struct {
	GlobalMode             string                  `json:"global_mode"`
	CollectedAt            time.Time               `json:"collected_at"`
	StatsScope             string                  `json:"stats_scope,omitempty"`
	StatsDate              string                  `json:"stats_date,omitempty"`
	RuntimeGoroutines      int                     `json:"runtime_goroutines"`
	HealthDroppedSamples   int64                   `json:"health_dropped_samples"`
	SharedProviderWarnings []SharedProviderWarning `json:"shared_provider_warnings,omitempty"`
	Models                 []ModelMetrics          `json:"models"`
}

// TeamKeyQoSInfo describes a team's own API key's QoS assignment (read-only).
type TeamKeyQoSInfo struct {
	APIKeyID   int64  `json:"api_key_id"`
	KeyName    string `json:"key_name"`
	MaskedKey  string `json:"masked_key"`
	Status     string `json:"status"`
	QueueID    int64  `json:"queue_id"`
	QueueCode  string `json:"queue_code"`
	QueueName  string `json:"queue_name"`
	Priority   int    `json:"priority"`
	IsDefault  bool   `json:"is_default"`
	IsVIP      bool   `json:"is_vip"`
	PerKeyMax  int    `json:"per_key_max"`
	PerUserMax int    `json:"per_user_max"`
}

// TeamModelWaterline exposes non-sensitive public model capacity/saturation to teams.
type TeamModelWaterline struct {
	ModelCode     string `json:"model_code"`
	EffectiveCM   int    `json:"effective_cm"`
	Passthrough   bool   `json:"passthrough"`
	EffectiveMode string `json:"effective_mode"`
	InflightTotal int64  `json:"inflight_total"`
	WaitingTotal  int64  `json:"waiting_total"`
}

// TeamQoSSummary is returned by GET /team/qos/summary.
type TeamQoSSummary struct {
	TeamID     int64                `json:"team_id"`
	GlobalMode string               `json:"global_mode"`
	Keys       []TeamKeyQoSInfo     `json:"keys"`
	Models     []TeamModelWaterline `json:"models"`
}

// EffectiveContext holds request-scoped resolved queue, VIP, per_key_max, per_user_max, and routing policy.
type EffectiveContext struct {
	QueueID           int64
	QueueCode         string
	RoutingPolicyID   int64
	IsVIP             bool
	PerKeyMax         int
	PerUserMax        int
	GatexUserID       int64
	BillingMultiplier float64
}

// EffectiveDetail describes the resolved QoS queue, source, VIP status,
// concurrency caps, and scheduling parameters for read-only governance views.
type EffectiveDetail struct {
	GlobalMode        string
	Enabled           bool
	QueueID           int64
	QueueCode         string
	QueueName         string
	QueuePriority     int
	QueueIsDefault    bool
	QueueSource       string // "key_binding" | "user_binding" | "default"
	IsVIP             bool
	VIPSource         string // "key" | "user" | "none"
	PerKeyMax         int
	PerKeyOverridden  bool
	PerUserMax        int
	MinPct            int
	MaxPct            int
	HardReserve       bool
	OverflowMode      string
	RoutingPolicyName string
}

// UsageMetaRecord captures the locked QoS queue and billing multiplier written
// to the gatex_qos_usage_meta sidecar table alongside usage_logs.
type UsageMetaRecord struct {
	RequestID         string
	QueueID           int64
	QueueCode         string
	BillingMultiplier float64
}

/* ---------------- Write Inputs ---------------- */

type CreateQueueInput struct {
	Code            string
	Name            string
	Description     string
	TemplateID      *int64
	Priority        int
	MaxWaitSeconds  int
	WaitDepthMode   string
	WaitDepthValue  *int
	OverflowMode    string
	MinPct          int
	MaxPct          int
	HardReserve     bool
	PerKeyMax       int
	PerUserMax      int
	GroupTag        string
	RoutingPolicyID *int64
	ProfileISL      int
	ProfileOSL      int
	ProfileCacheHit int
	Enabled         *bool
	APIKeyIDs       []int64

	// BillingMultiplier is one of the BillingMultiplier* tiers; nil means 1.0x.
	BillingMultiplier *float64
}

type UpdateQueueInput struct {
	Code            *string
	Name            string
	Description     string
	TemplateID      *int64
	Priority        int
	MaxWaitSeconds  int
	WaitDepthMode   *string
	WaitDepthValue  *int
	OverflowMode    string
	MinPct          *int
	MaxPct          int
	HardReserve     bool
	PerKeyMax       int
	PerUserMax      int
	GroupTag        string
	RoutingPolicyID *int64
	ProfileISL      int
	ProfileOSL      int
	ProfileCacheHit int

	// BillingMultiplier is one of the BillingMultiplier* tiers; nil keeps the queue's current one.
	BillingMultiplier *float64
}

type BindKeysInput struct {
	APIKeyIDs []int64
	Mode      string // "add" | "replace"
}

type BindUsersInput struct {
	UserIDs []int64
	Mode    string // "add" | "replace"
}

type CreateTemplateInput struct {
	Code                   string
	Name                   string
	Description            string
	DefaultPriority        int
	DefaultMaxWaitSeconds  int
	DefaultWaitDepthMode   string
	DefaultWaitDepthValue  *int
	DefaultPerUserMax      int
	DefaultOverflowMode    string
	DefaultRoutingPolicyID *int64
	DefaultProfileISL      int
	DefaultProfileOSL      int
	DefaultProfileCacheHit int
	DefaultMinPct          int
	DefaultMaxPct          int
}

type UpdateTemplateInput struct {
	Code                   *string
	Name                   string
	Description            string
	DefaultPriority        int
	DefaultMaxWaitSeconds  int
	DefaultWaitDepthMode   *string
	DefaultWaitDepthValue  *int
	DefaultPerUserMax      int
	DefaultOverflowMode    string
	DefaultRoutingPolicyID *int64
	DefaultProfileISL      int
	DefaultProfileOSL      int
	DefaultProfileCacheHit int
	DefaultMinPct          int
	DefaultMaxPct          int
}

type APIKeyQoSInput struct {
	QueueID           *int64
	IsVIP             *bool
	PerKeyMaxOverride *int
	ClearPerKeyMax    bool
	RoutingPolicyID   *int64
}

type ModelOverrideInput struct {
	QueueID        int64
	MinPct         int
	MaxPct         int
	WaitDepthMode  *string
	WaitDepthValue *int
}

type SetModelOverridesInput struct {
	RowVersion         int64
	QoSOverrideEnabled bool
	Overrides          []ModelOverrideInput
}

/* ---------------- Validation Helpers ---------------- */

func ValidGlobalMode(mode string) bool {
	return mode == ModeOff || mode == ModeShadow || mode == ModeEnforce
}

func ValidOverflowMode(mode string) bool {
	return mode == OverflowFallback || mode == OverflowRetryPool || mode == OverflowFailFast
}

func ValidWaitDepthMode(mode string) bool {
	return mode == WaitDepthModePct || mode == WaitDepthModeFixed
}

// NormalizeWaitDepth fills default ("pct", 50) when mode is empty (legacy fixtures).
func NormalizeWaitDepth(mode string, value int) (string, int) {
	m := strings.ToLower(strings.TrimSpace(mode))
	if m == "" {
		return DefaultWaitDepthMode, DefaultWaitDepthValue
	}
	if value < 0 {
		value = 0
	}
	return m, value
}

func validateWaitDepthPair(modeField, valField, mode string, value int) (string, error) {
	m := strings.ToLower(strings.TrimSpace(mode))
	if !ValidWaitDepthMode(m) {
		return "", invalid(modeField, "must be pct or fixed")
	}
	if m == WaitDepthModePct {
		if value < 0 || value > MaxWaitDepthPct {
			return "", invalid(valField, "must be between 0 and 500 when mode is pct")
		}
	} else if value < 0 {
		return "", invalid(valField, "must be non-negative")
	}
	return m, nil
}

func validateCreateWaitDepth(modeField, valField, mode string, value *int) (string, *int, error) {
	m := strings.ToLower(strings.TrimSpace(mode))
	if m == "" && value == nil {
		defVal := DefaultWaitDepthValue
		return DefaultWaitDepthMode, &defVal, nil
	}
	if m == "" {
		m = DefaultWaitDepthMode
	}
	v := DefaultWaitDepthValue
	if value != nil {
		v = *value
	}
	norm, err := validateWaitDepthPair(modeField, valField, m, v)
	if err != nil {
		return "", nil, err
	}
	cp := v
	return norm, &cp, nil
}

func validateOptionalWaitDepth(modeField, valField string, mode *string, value *int) (*string, *int, error) {
	if mode == nil && value == nil {
		return nil, nil, nil
	}
	if mode == nil || value == nil {
		return nil, nil, invalid(valField, modeField+" and "+valField+" must both be set or both omitted")
	}
	norm, err := validateWaitDepthPair(modeField, valField, *mode, *value)
	if err != nil {
		return nil, nil, err
	}
	cp := *value
	return &norm, &cp, nil
}

func validateGroupTag(tag string) (string, error) {
	t := strings.TrimSpace(tag)
	if utf8.RuneCountInString(t) > MaxGroupTagLen {
		return "", invalid("group_tag", "too long")
	}
	return t, nil
}

// ValidBillingMultiplier reports whether v is a finite multiplier in [0.10, 10.00]
// with at most two decimal places.
func ValidBillingMultiplier(v float64) bool {
	if math.IsNaN(v) || math.IsInf(v, 0) {
		return false
	}
	if v < BillingMultiplierMin-1e-9 || v > BillingMultiplierMax+1e-9 {
		return false
	}
	return math.Abs(v*100-math.Round(v*100)) < 1e-6
}

func validateBillingMultiplier(v *float64) error {
	if v == nil {
		return nil
	}
	if !ValidBillingMultiplier(*v) {
		return invalid("billing_multiplier", "must be between 0.10 and 10.00 with at most 2 decimal places")
	}
	*v = math.Round(*v*100) / 100
	return nil
}

func validateCode(code string) (string, error) {
	c := strings.ToLower(strings.TrimSpace(code))
	if c == "" {
		return "", invalid("code", "required")
	}
	if utf8.RuneCountInString(c) > MaxCodeLen || !codeRegexp.MatchString(c) {
		return "", invalid("code", "must start with a-z and contain 2-64 chars of a-z, 0-9, _, -")
	}
	return c, nil
}

// validateQueueCode checks a queue code written the standard way, e.g. "Tier 1":
// it keeps its case, surrounding whitespace is trimmed and inner runs of
// whitespace become one space; it starts with a letter and has 2-64 chars of
// letters, digits, spaces, _ and -. Uniqueness is case-insensitive
// (gatex_qos_queues_code_uidx is on lower(code), migration gatex_0034).
func validateQueueCode(code string) (string, error) {
	c := strings.Join(strings.Fields(code), " ")
	if c == "" {
		return "", invalid("code", "required")
	}
	if len(c) > MaxCodeLen || !queueCodeRegexp.MatchString(c) {
		return "", invalid("code", "must start with a letter and contain 2-64 chars of letters, digits, spaces, _, -")
	}
	return c, nil
}

func validateName(name string) (string, error) {
	n := strings.TrimSpace(name)
	if n == "" {
		return "", invalid("name", "required")
	}
	if utf8.RuneCountInString(n) > MaxNameLen {
		return "", invalid("name", "too long")
	}
	return n, nil
}

func validateDesc(desc string) (string, error) {
	d := strings.TrimSpace(desc)
	if utf8.RuneCountInString(d) > MaxDescLen {
		return "", invalid("description", "too long")
	}
	return d, nil
}

func validateQueueCommon(prio, waitSec int, overflow string, minPct, maxPct, perKeyMax, perUserMax, isl, osl, cacheHit int) (string, error) {
	if prio < MinPriority || prio > MaxPriority {
		return "", invalid("priority", "must be between 1 and 4")
	}
	if waitSec < MinWaitSeconds || waitSec > MaxWaitSeconds {
		return "", invalid("max_wait_seconds", "must be between 1 and 300")
	}
	ov := strings.ToLower(strings.TrimSpace(overflow))
	if !ValidOverflowMode(ov) {
		return "", invalid("overflow_mode", "must be fallback, retry_pool, or fail_fast")
	}
	if minPct < 0 || minPct > 100 {
		return "", invalid("min_pct", "must be between 0 and 100")
	}
	if maxPct < minPct || maxPct > 100 {
		return "", invalid("max_pct", "must be between min_pct and 100")
	}
	if perKeyMax < 0 {
		return "", invalid("per_key_max", "must be non-negative")
	}
	if perUserMax < 0 {
		return "", invalid("per_user_max", "must be non-negative")
	}
	if isl < 0 {
		return "", invalid("profile_isl", "must be non-negative")
	}
	if osl < 0 {
		return "", invalid("profile_osl", "must be non-negative")
	}
	if cacheHit < 0 || cacheHit > 100 {
		return "", invalid("profile_cache_hit_pct", "must be between 0 and 100")
	}
	return ov, nil
}

func ValidateCreateQueue(in *CreateQueueInput) error {
	c, err := validateQueueCode(in.Code)
	if err != nil {
		return err
	}
	n, err := validateName(in.Name)
	if err != nil {
		return err
	}
	d, err := validateDesc(in.Description)
	if err != nil {
		return err
	}
	tag, err := validateGroupTag(in.GroupTag)
	if err != nil {
		return err
	}
	ov, err := validateQueueCommon(in.Priority, in.MaxWaitSeconds, in.OverflowMode, in.MinPct, in.MaxPct, in.PerKeyMax, in.PerUserMax, in.ProfileISL, in.ProfileOSL, in.ProfileCacheHit)
	if err != nil {
		return err
	}
	wdMode, wdVal, err := validateCreateWaitDepth("wait_depth_mode", "wait_depth_value", in.WaitDepthMode, in.WaitDepthValue)
	if err != nil {
		return err
	}
	if err := validateBillingMultiplier(in.BillingMultiplier); err != nil {
		return err
	}
	if in.BillingMultiplier == nil {
		std := float64(BillingMultiplierStandard)
		in.BillingMultiplier = &std
	}
	in.Code = c
	in.Name = n
	in.Description = d
	in.GroupTag = tag
	in.OverflowMode = ov
	in.WaitDepthMode = wdMode
	in.WaitDepthValue = wdVal
	return nil
}

func ValidateUpdateQueue(in *UpdateQueueInput, isDefault bool) error {
	if in.Code != nil {
		c, err := validateQueueCode(*in.Code)
		if err != nil {
			return err
		}
		in.Code = &c
	}
	n, err := validateName(in.Name)
	if err != nil {
		return err
	}
	d, err := validateDesc(in.Description)
	if err != nil {
		return err
	}
	tag, err := validateGroupTag(in.GroupTag)
	if err != nil {
		return err
	}
	minCheck := 0
	if in.MinPct != nil {
		if isDefault {
			return ErrDefaultQueueLocked
		}
		minCheck = *in.MinPct
	}
	ov, err := validateQueueCommon(in.Priority, in.MaxWaitSeconds, in.OverflowMode, minCheck, in.MaxPct, in.PerKeyMax, in.PerUserMax, in.ProfileISL, in.ProfileOSL, in.ProfileCacheHit)
	if err != nil {
		return err
	}
	wdMode, wdVal, err := validateOptionalWaitDepth("wait_depth_mode", "wait_depth_value", in.WaitDepthMode, in.WaitDepthValue)
	if err != nil {
		return err
	}
	if err := validateBillingMultiplier(in.BillingMultiplier); err != nil {
		return err
	}
	in.Name = n
	in.Description = d
	in.GroupTag = tag
	in.OverflowMode = ov
	in.WaitDepthMode = wdMode
	in.WaitDepthValue = wdVal
	return nil
}

func ValidateCreateTemplate(in *CreateTemplateInput) error {
	c, err := validateCode(in.Code)
	if err != nil {
		return err
	}
	n, err := validateName(in.Name)
	if err != nil {
		return err
	}
	d, err := validateDesc(in.Description)
	if err != nil {
		return err
	}
	ov, err := validateQueueCommon(in.DefaultPriority, in.DefaultMaxWaitSeconds, in.DefaultOverflowMode,
		in.DefaultMinPct, in.DefaultMaxPct, 0, in.DefaultPerUserMax, in.DefaultProfileISL, in.DefaultProfileOSL, in.DefaultProfileCacheHit)
	if err != nil {
		return err
	}
	wdMode, wdVal, err := validateCreateWaitDepth("default_wait_depth_mode", "default_wait_depth_value", in.DefaultWaitDepthMode, in.DefaultWaitDepthValue)
	if err != nil {
		return err
	}
	in.Code = c
	in.Name = n
	in.Description = d
	in.DefaultOverflowMode = ov
	in.DefaultWaitDepthMode = wdMode
	in.DefaultWaitDepthValue = wdVal
	return nil
}

func ValidateUpdateTemplate(in *UpdateTemplateInput) error {
	if in.Code != nil {
		c, err := validateCode(*in.Code)
		if err != nil {
			return err
		}
		in.Code = &c
	}
	n, err := validateName(in.Name)
	if err != nil {
		return err
	}
	d, err := validateDesc(in.Description)
	if err != nil {
		return err
	}
	ov, err := validateQueueCommon(in.DefaultPriority, in.DefaultMaxWaitSeconds, in.DefaultOverflowMode,
		in.DefaultMinPct, in.DefaultMaxPct, 0, in.DefaultPerUserMax, in.DefaultProfileISL, in.DefaultProfileOSL, in.DefaultProfileCacheHit)
	if err != nil {
		return err
	}
	wdMode, wdVal, err := validateOptionalWaitDepth("default_wait_depth_mode", "default_wait_depth_value", in.DefaultWaitDepthMode, in.DefaultWaitDepthValue)
	if err != nil {
		return err
	}
	in.Name = n
	in.Description = d
	in.DefaultOverflowMode = ov
	in.DefaultWaitDepthMode = wdMode
	in.DefaultWaitDepthValue = wdVal
	return nil
}

// ValidateContext carries caller context needed when validating key QoS updates.
func CheckCanceled(ctx context.Context) error {
	if ctx != nil && ctx.Err() != nil {
		return ctx.Err()
	}
	return nil
}
