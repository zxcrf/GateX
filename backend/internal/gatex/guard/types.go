// Package guard is the enterprise in-process security guard: the data layer
// (the global policy, the rule store, the per-API-key overrides, the published
// snapshots and the audit events) and the detection engine that runs on top of
// it (normalisation, the AC automaton, the builtin recognisers, regex, masking,
// grading and the hot-reloaded runtime snapshot).
//
// It must not import internal/service or internal/gatex/store: the engine runs
// on the request path, and those two drag in the Ent client and the whole
// upstream service layer. github.com/redis/go-redis/v9 is allowed, but only for
// the hot-reload broadcast, and a nil client must degrade to polling.
//
// Boundary with upstream's own content safety: upstream keeps
// prompt_audit_jobs / prompt_audit_events and content_moderation_logs for
// prompt content moderation. The guard owns data grading, PII/secret
// recognition, the enterprise word lists and compliance routing. The two never
// share an event table and never write each other's rows.
package guard

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/gatex/domain"
)

// RuleType is how a rule recognises text.
type RuleType string

const (
	// RuleTypeKeyword is a single word-list entry (sensitive words, business
	// classification words, prompt-injection markers), told apart by Category.
	RuleTypeKeyword RuleType = "keyword"
	// RuleTypeWhitelist is a covering word: a legitimate long word that must
	// win over a shorter keyword. Its action is always allow.
	RuleTypeWhitelist RuleType = "whitelist"
	// RuleTypeBuiltin is a Go recogniser bound by DetectorCode. It cannot be
	// deleted.
	RuleTypeBuiltin RuleType = "builtin"
	// RuleTypeRegex is a custom RE2 expression for enterprise identifiers.
	RuleTypeRegex RuleType = "regex"
)

// Action is what the guard does with a hit. The values form a total order from
// least to most severe (see ActionSeverity), which is what lets the engine
// arbitrate several hits into one final action.
type Action string

const (
	// ActionAllow lets the request through untouched (whitelist hits).
	ActionAllow Action = "allow"
	// ActionShadow records the hit and changes nothing.
	ActionShadow Action = "shadow"
	// ActionWarn records the hit and raises an alert.
	ActionWarn Action = "warn"
	// ActionMask masks the hit in place and lets the request through.
	ActionMask Action = "mask"
	// ActionHardFilter lets the request through but routes it to the internal
	// compliance model instead of the public one. It is a policy disposition
	// (the sensitive threshold and attachments), never a rule action.
	ActionHardFilter Action = "hard_filter"
	// ActionBlock rejects the request with the policy's status and message.
	ActionBlock Action = "block"
)

// ActionSeverity orders actions from least (0) to most (5) severe. An unknown
// action is -1. The engine keeps the most severe action of a request: a routed
// request is contained more than a masked one, and a rejected one more than
// both.
func ActionSeverity(a Action) int {
	switch a {
	case ActionAllow:
		return 0
	case ActionShadow:
		return 1
	case ActionWarn:
		return 2
	case ActionMask:
		return 3
	case ActionHardFilter:
		return 4
	case ActionBlock:
		return 5
	}
	return -1
}

func (a Action) valid() bool { return ActionSeverity(a) >= 0 }

// MaskStyle is how a masked hit is rewritten.
type MaskStyle string

const (
	MaskStyleReplace    MaskStyle = "replace"
	MaskStyleKeep34     MaskStyle = "keep_3_4"
	MaskStyleKeepLast4  MaskStyle = "keep_last_4"
	MaskStyleKeepDomain MaskStyle = "keep_domain"
)

func (m MaskStyle) valid() bool {
	switch m {
	case MaskStyleReplace, MaskStyleKeep34, MaskStyleKeepLast4, MaskStyleKeepDomain:
		return true
	}
	return false
}

// MatchMode is how a keyword is matched against text.
type MatchMode string

const (
	MatchModeAuto         MatchMode = "auto"
	MatchModeWordBoundary MatchMode = "word_boundary"
	MatchModeSubstring    MatchMode = "substring"
)

func (m MatchMode) valid() bool {
	switch m {
	case MatchModeAuto, MatchModeWordBoundary, MatchModeSubstring:
		return true
	}
	return false
}

// FailMode is what the guard does when it cannot decide.
type FailMode string

const (
	FailModeOpen   FailMode = "fail_open"
	FailModeClosed FailMode = "fail_closed"
)

func (f FailMode) valid() bool { return f == FailModeOpen || f == FailModeClosed }

// ExemptMode is how an API key is exempted from the guard.
type ExemptMode string

const (
	ExemptModeNone           ExemptMode = "none"
	ExemptModeFullBypass     ExemptMode = "full_bypass"
	ExemptModeShadowOnly     ExemptMode = "shadow_only"
	ExemptModeCategoryExempt ExemptMode = "category_exempt"
)

func (e ExemptMode) valid() bool {
	switch e {
	case ExemptModeNone, ExemptModeFullBypass, ExemptModeShadowOnly, ExemptModeCategoryExempt:
		return true
	}
	return false
}

// DetectorCode names a builtin Go recogniser.
type DetectorCode string

const (
	DetectorCodePhoneCN    DetectorCode = "phone_cn"
	DetectorCodeIDCardCN   DetectorCode = "id_card_cn"
	DetectorCodeBankCard   DetectorCode = "bank_card"
	DetectorCodeEmail      DetectorCode = "email"
	DetectorCodePrivateKey DetectorCode = "private_key"
	DetectorCodeCloudAKSK  DetectorCode = "cloud_ak_sk"

	// The Chinese enterprise market additions. Only uscc_cn is on by default:
	// it is a checksum-verified identifier with no false positives, while the
	// rest either describe developer credentials an agent legitimately passes
	// around (jwt_token, db_conn_uri, the webhook and token shapes) or need a
	// customer to decide the trade-off (internal_ip, cn_plate, cn_travel_id).
	DetectorCodeUSCCCN     DetectorCode = "uscc_cn"
	DetectorCodeJWTToken   DetectorCode = "jwt_token"
	DetectorCodeDBConnURI  DetectorCode = "db_conn_uri"
	DetectorCodeInternalIP DetectorCode = "internal_ip"
	DetectorCodeCNPlate    DetectorCode = "cn_plate"
	DetectorCodeCNTravelID DetectorCode = "cn_travel_id"
)

// valid reports whether the code names a recogniser the engine actually has.
// A builtin rule bound to an unknown code would be loaded by every instance and
// then silently match nothing.
func (d DetectorCode) valid() bool {
	switch d {
	case DetectorCodePhoneCN, DetectorCodeIDCardCN, DetectorCodeBankCard,
		DetectorCodeEmail, DetectorCodePrivateKey, DetectorCodeCloudAKSK,
		DetectorCodeUSCCCN, DetectorCodeJWTToken, DetectorCodeDBConnURI,
		DetectorCodeInternalIP, DetectorCodeCNPlate, DetectorCodeCNTravelID:
		return true
	}
	return false
}

// RuleSource records where a rule came from.
type RuleSource string

const (
	RuleSourceManual  RuleSource = "manual"
	RuleSourceImport  RuleSource = "import"
	RuleSourceBuiltin RuleSource = "builtin"
)

func (s RuleSource) valid() bool {
	return s == RuleSourceManual || s == RuleSourceImport || s == RuleSourceBuiltin
}

// EventSource records which entry produced an audit event.
type EventSource string

const (
	EventSourceGateway       EventSource = "gateway"
	EventSourceModerationAPI EventSource = "moderation_api"
)

// SnapshotStatus is the lifecycle of a published rule snapshot.
type SnapshotStatus string

const (
	SnapshotStatusPublished  SnapshotStatus = "published"
	SnapshotStatusRolledBack SnapshotStatus = "rolled_back"
)

// Keys the guard reads from the upstream accounts.extra JSONB. They need no
// DDL: an absent key means the default.
const (
	// ExtraKeyGuardMaxDataLevel is an int in 1..7; absent means 1.
	ExtraKeyGuardMaxDataLevel = "guard_max_data_level"
	// ExtraKeyGuardIsInternal is a bool; absent means false.
	ExtraKeyGuardIsInternal = "guard_is_internal"
)

// Errors. The not-found and conflict cases wrap the shared GateX errors, so a
// caller may test either the guard error or the domain one.
var (
	ErrNotFound              = fmt.Errorf("guard: %w", domain.ErrNotFound)
	ErrDuplicateRule         = fmt.Errorf("guard: duplicate rule: %w", domain.ErrConflict)
	ErrDuplicateDetectorCode = fmt.Errorf("guard: duplicate builtin detector code: %w", domain.ErrConflict)
	ErrVersionConflict       = fmt.Errorf("guard: version conflict: %w", domain.ErrConflict)
	ErrBuiltinRuleProtected  = errors.New("guard: builtin rules cannot be deleted or imported")
	ErrInvalidInput          = errors.New("guard: invalid input")

	// Service-level errors. They are declared here so the HTTP layer can map
	// every guard failure from one table.
	ErrInvalidRegex            = errors.New("guard: invalid regular expression")
	ErrTooManyUnanchoredRegex  = errors.New("guard: too many enabled regex rules without an anchor prefix")
	ErrBatchTooLarge           = errors.New("guard: batch is too large")
	ErrAccountNotFound         = fmt.Errorf("guard: account: %w", domain.ErrNotFound)
	ErrAPIKeyNotFound          = fmt.Errorf("guard: api key: %w", domain.ErrNotFound)
	ErrAccountStoreUnavailable = errors.New("guard: the account store is not configured")
	ErrAccountUpdateFailed     = errors.New("guard: the account could not be updated")

	// Engine errors.
	ErrEngineNotReady          = errors.New("guard: the engine has no snapshot yet")
	ErrModerationInputTooLarge = errors.New("guard: the moderation input is too large")
)

// AttachmentMeta is what the caller knows about an attachment. The guard never
// reads the bytes: the policy matches the MIME type and the extension.
type AttachmentMeta struct {
	Filename string `json:"filename"`
	MIMEType string `json:"mime_type"`
}

// EvalInput is one text to evaluate.
type EvalInput struct {
	Text        string
	Attachments []AttachmentMeta
	// APIKeyID is 0 when the caller has no key (a dry run without one).
	APIKeyID int64
	// HeaderLevel is the trusted request-header level, 0 when absent.
	HeaderLevel int16
	// IgnoreEnabled runs the engine even when the policy is switched off. Only
	// the admin dry run sets it.
	IgnoreEnabled bool
}

// MatchHit is one hit. Offset and Length are byte offsets into the original
// text, so a caller can mask the original without re-encoding it.
type MatchHit struct {
	RuleID          int64     `json:"rule_id"`
	RuleType        RuleType  `json:"rule_type"`
	RuleName        string    `json:"rule_name"`
	Category        string    `json:"category"`
	DetectorCode    string    `json:"detector_code,omitempty"`
	Action          Action    `json:"action"`
	MaskStyle       MaskStyle `json:"mask_style"`
	MaskReplacement string    `json:"-"`
	DataLevel       int16     `json:"data_level"`
	Priority        int16     `json:"priority"`
	Offset          int       `json:"offset"`
	Length          int       `json:"length"`
	// Preview is always masked: no plaintext secret, key or word leaves here.
	Preview string `json:"preview"`
}

// ExcerptMode is how much of a hit the audit row keeps.
type ExcerptMode string

const (
	// ExcerptStrictRedacted keeps no input text at all.
	ExcerptStrictRedacted ExcerptMode = "strict_redacted"
	// ExcerptMaskedContext keeps a window around the first hit with the hit
	// spans replaced by a marker.
	ExcerptMaskedContext ExcerptMode = "masked_context"
	// ExcerptRawExcerpt keeps the raw window around the first hit.
	ExcerptRawExcerpt ExcerptMode = "raw_excerpt"
)

// ValidExcerptMode reports whether m is one of the three modes.
func ValidExcerptMode(m ExcerptMode) bool {
	switch m {
	case ExcerptStrictRedacted, ExcerptMaskedContext, ExcerptRawExcerpt:
		return true
	}
	return false
}

// FieldHit is one scanned field with its verdict, as the excerpt builder
// needs it. Hits carry byte offsets into Text.
type FieldHit struct {
	Path string
	Role string
	Text string
	// ScannedLen is how many bytes of Text the engine actually graded. It is
	// len(Text) unless the request-level scan budget cut this field short, and
	// it is what the payload stores: text past it was never checked.
	ScannedLen int
	Hits       []MatchHit
}

// EvalResult is the engine's verdict for one input.
type EvalResult struct {
	FinalAction      Action     `json:"final_action"`
	DataLevel        int16      `json:"data_level"`
	SensitiveContent bool       `json:"sensitive_content"`
	AttachmentHit    bool       `json:"attachment_hit"`
	Masked           bool       `json:"masked"`
	MaskedText       string     `json:"masked_text,omitempty"`
	HitCount         int        `json:"hit_count"`
	Hits             []MatchHit `json:"hits"`
	SnapshotVersion  int64      `json:"snapshot_version"`
	PolicyVersion    int64      `json:"policy_version"`
	LatencyUS        int64      `json:"latency_us"`
	ExemptApplied    ExemptMode `json:"exempt_applied,omitempty"`
}

// RuntimeStatus is the engine's observable state.
type RuntimeStatus struct {
	Ready           bool       `json:"ready"`
	Enabled         bool       `json:"enabled"`
	FailMode        FailMode   `json:"fail_mode"`
	SnapshotVersion int64      `json:"snapshot_version"`
	PolicyVersion   int64      `json:"policy_version"`
	LoadedRules     int        `json:"loaded_rules"`
	KeywordCount    int        `json:"keyword_count"`
	WhitelistCount  int        `json:"whitelist_count"`
	BuiltinCount    int        `json:"builtin_count"`
	RegexCount      int        `json:"regex_count"`
	ACNodes         int        `json:"ac_nodes"`
	KeyPolicyCount  int        `json:"key_policy_count"`
	LastReloadAt    *time.Time `json:"last_reload_at,omitempty"`
	LastBuildMS     int64      `json:"last_build_ms"`
	LastError       string     `json:"last_error"`
	LastErrorAt     *time.Time `json:"last_error_at,omitempty"`

	// Audit trail counters. The queue length is a gauge; the rest are totals
	// since the process started.
	AuditQueueLen     int   `json:"audit_queue_len"`
	AuditDroppedTotal int64 `json:"audit_dropped_total"`
	AuditFlushedTotal int64 `json:"audit_flushed_total"`
	AuditErrorsTotal  int64 `json:"audit_errors_total"`

	// GATEX-HOOK: field cache
	// Clean-field cache counters, totals since the process started. L1 is the
	// in-process tier, L2 the shared Redis one; RedisErrors counts the L2
	// operations that fell back to a miss.
	CacheL1Hits      int64 `json:"cache_l1_hits"`
	CacheL2Hits      int64 `json:"cache_l2_hits"`
	CacheMisses      int64 `json:"cache_misses"`
	CacheRedisErrors int64 `json:"cache_redis_errors"`
}

// AccountCompliance is the guard's view of an upstream account: the two keys it
// owns in accounts.extra, plus the rest of that map so a write can preserve it.
type AccountCompliance struct {
	AccountID    int64
	MaxDataLevel int16
	IsInternal   bool
	// Configured reports whether either guard key is present in Extra.
	Configured bool
	// Extra is the account's whole extra map, copied by the caller before it
	// writes the two guard keys back.
	Extra map[string]any
}

// AccountStore reads and writes the guard keys of an upstream account. The
// adapter lives in the composition root: this package must not import
// internal/service.
type AccountStore interface {
	GetAccountCompliance(ctx context.Context, id int64) (AccountCompliance, error)
	// UpdateAccountExtra merges updates into accounts.extra at key level: keys
	// the map does not carry are left untouched.
	UpdateAccountExtra(ctx context.Context, id int64, updates map[string]any) error
}

// APIKeyLookup reports whether an API key exists. It returns (false, nil) only
// when the key is absent; a database failure must come back as an error.
type APIKeyLookup interface {
	Exists(ctx context.Context, apiKeyID int64) (bool, error)
}

// PolicyInput is the editable part of the policy. The version, the active
// snapshot and the audit columns are not here: they belong to the store.
type PolicyInput struct {
	Enabled                   bool
	FailMode                  FailMode
	SensitiveLevelThreshold   int16
	SensitiveDefaultAction    Action
	RecalculateLevelAfterMask bool
	HeaderLevelEnabled        bool
	HeaderLevelName           string
	PIIEnabled                bool
	AttachmentEnabled         bool
	Attachment                AttachmentConfig
	BlockHTTPStatus           int
	BlockMessage              string
	AuditSampleRate           int16
	AuditRetentionDays        int
	AuditExcerptMode          ExcerptMode
}

// RuleInput is the editable part of a rule. Version is read by UpdateRule only.
type RuleInput struct {
	RuleType        RuleType
	Category        string
	Name            string
	Pattern         string
	DetectorCode    DetectorCode
	AnchorPrefix    string
	MatchMode       MatchMode
	Action          Action
	MaskStyle       MaskStyle
	MaskReplacement string
	DataLevel       int16
	Priority        int16
	Enabled         bool
	Remark          string
	Version         int64
}

// AttachmentConfig is the attachment recognition policy. It is the only source
// of the attachment action and level: attachments are not text rules and never
// appear in gatex_guard_rules.
type AttachmentConfig struct {
	MIMEPrefixes []string `json:"mime_prefixes"`
	Extensions   []string `json:"extensions"`
	Action       Action   `json:"action"`
	DataLevel    int16    `json:"data_level"`
}

// Policy is the single global policy row (id = 1).
type Policy struct {
	Enabled                   bool
	FailMode                  FailMode
	SensitiveLevelThreshold   int16
	SensitiveDefaultAction    Action
	RecalculateLevelAfterMask bool
	HeaderLevelEnabled        bool
	HeaderLevelName           string
	PIIEnabled                bool
	AttachmentEnabled         bool
	Attachment                AttachmentConfig
	BlockHTTPStatus           int
	BlockMessage              string
	AuditSampleRate           int16
	AuditRetentionDays        int
	// AuditExcerptMode is how much of a hit the audit row keeps.
	AuditExcerptMode ExcerptMode
	// PolicyVersion is the optimistic lock. UpdatePolicy bumps it.
	PolicyVersion int64
	// ActiveSnapshotVersion is the published snapshot every instance aligns on.
	// It is written by PublishSnapshot only, never by UpdatePolicy, and 0 means
	// "nothing published yet". It carries no foreign key on purpose: snapshots
	// are append-only and the 0 sentinel has no row to point at.
	ActiveSnapshotVersion int64
	UpdatedAt             time.Time
	UpdatedBy             *int64
}

// Rule is one row of the rule store.
type Rule struct {
	ID              int64
	RuleType        RuleType
	Category        string
	Name            string
	Pattern         string
	DetectorCode    DetectorCode
	AnchorPrefix    string
	MatchMode       MatchMode
	Action          Action
	MaskStyle       MaskStyle
	MaskReplacement string
	DataLevel       int16
	// Priority: a lower number wins when two rules disagree.
	Priority int16
	Enabled  bool
	Source   RuleSource
	Remark   string
	// Version is the optimistic lock. UpdateRule bumps it.
	Version   int64
	CreatedAt time.Time
	UpdatedAt time.Time
	CreatedBy *int64
	UpdatedBy *int64
}

// KeyPolicy is the per-API-key default level and exemption.
type KeyPolicy struct {
	APIKeyID         int64
	DefaultDataLevel int16
	ExemptMode       ExemptMode
	ExemptCategories []string
	Remark           string
	UpdatedAt        time.Time
	UpdatedBy        *int64
}

// SnapshotRecord is one published rule snapshot.
type SnapshotRecord struct {
	Version   int64
	RuleCount int
	Checksum  string
	// Payload is the rule set as published, so a version can be restored.
	Payload     json.RawMessage
	Status      SnapshotStatus
	Note        string
	PublishedAt time.Time
	PublishedBy *int64
	// RolledBackAt and RolledBackBy are set when this version is rolled back.
	RolledBackAt *time.Time
	RolledBackBy *int64
}

// AuditHit is one hit inside an audit event. Preview is already masked.
//
// RuleName, FieldPath and Role are the hit's location metadata. They are
// omitempty because a row written before they existed carries none of them, and
// the console then shows "-" rather than an empty label.
type AuditHit struct {
	RuleID    int64     `json:"rule_id"`
	RuleType  RuleType  `json:"rule_type"`
	RuleName  string    `json:"rule_name,omitempty"`
	Category  string    `json:"category"`
	FieldPath string    `json:"field_path,omitempty"`
	Role      string    `json:"role,omitempty"`
	Action    Action    `json:"action"`
	MaskStyle MaskStyle `json:"mask_style"`
	DataLevel int16     `json:"data_level"`
	Offset    int       `json:"offset"`
	Length    int       `json:"length"`
	Preview   string    `json:"preview"`
}

// decisionSchemaVersion is the version of the Decision document. It is fixed at
// 1: decision_json is JSONB, so a later shape change is a new version rather than
// a migration.
const decisionSchemaVersion = 1

// Decision is the request-level disposition of one audited request, stored whole
// in gatex_guard_events.decision_json.
//
// It repeats the scalar columns on purpose: the columns are what the console
// filters and sorts on, and the document is what an incident review reads as one
// object. Both are written from the same EvalResult by NewDecision, which is the
// only builder, so the two cannot disagree.
//
// It carries no hits. The hits are gatex_guard_events.hits_json, and a second
// copy here would double the row for no reader.
type Decision struct {
	SchemaVersion    int    `json:"schema_version"`
	FinalAction      Action `json:"final_action"`
	DataLevel        int16  `json:"data_level"`
	SensitiveContent bool   `json:"sensitive_content"`
	AttachmentHit    bool   `json:"attachment_hit"`
	Masked           bool   `json:"masked"`
	ExemptApplied    string `json:"exempt_applied"`
	HeaderLevel      int16  `json:"header_level"`
	SnapshotVersion  int64  `json:"snapshot_version"`
	PolicyVersion    int64  `json:"policy_version"`
	ExcerptMode      string `json:"excerpt_mode"`
	LatencyUS        int64  `json:"latency_us"`
	HitCount         int    `json:"hit_count"`
}

// NewDecision builds the document from the engine's verdict. headerLevel is the
// trusted request-header level: the engine reads it from EvalInput and does not
// report it back, so the caller that built the input is the only one that can
// hand it over.
func NewDecision(agg EvalResult, headerLevel int16, mode ExcerptMode) Decision {
	return Decision{
		SchemaVersion:    decisionSchemaVersion,
		FinalAction:      agg.FinalAction,
		DataLevel:        agg.DataLevel,
		SensitiveContent: agg.SensitiveContent,
		AttachmentHit:    agg.AttachmentHit,
		Masked:           agg.Masked,
		ExemptApplied:    string(agg.ExemptApplied),
		HeaderLevel:      headerLevel,
		SnapshotVersion:  agg.SnapshotVersion,
		PolicyVersion:    agg.PolicyVersion,
		ExcerptMode:      string(mode),
		LatencyUS:        agg.LatencyUS,
		HitCount:         agg.HitCount,
	}
}

// NewAuditEvent builds the audit row of one gateway request from the verdict the
// engine returned and the Decision the request log published.
//
// It is the single place the row's scalar columns and its document are written
// from the same verdict, which is what keeps the two from disagreeing: the
// columns are what the console filters and sorts on, decision_json is what an
// incident review reads as one object. The caller fills the request identity
// afterwards (request_id, source, endpoint, model, hits, excerpt, dedup key,
// actor) — none of it comes from the verdict.
func NewAuditEvent(agg EvalResult, decision Decision, mode ExcerptMode) AuditEvent {
	return AuditEvent{
		FinalAction:      agg.FinalAction,
		DataLevel:        agg.DataLevel,
		SensitiveContent: agg.SensitiveContent,
		HitCount:         agg.HitCount,
		ExcerptMode:      mode,
		LatencyUS:        int(agg.LatencyUS),
		SnapshotVersion:  agg.SnapshotVersion,
		PolicyVersion:    agg.PolicyVersion,
		AttachmentHit:    agg.AttachmentHit,
		Decision:         decision,
	}
}

// AuditEvent is one bypass audit row.
type AuditEvent struct {
	ID               int64
	RequestID        string
	Source           EventSource
	APIKeyID         *int64
	UserID           *int64
	GroupID          *int64
	Protocol         string
	Endpoint         string
	Model            string
	FinalAction      Action
	DataLevel        int16
	SensitiveContent bool
	// HitCount is the true number of hits; Hits is capped, so the two may differ.
	HitCount int
	Hits     []AuditHit
	// InputExcerpt is rendered under ExcerptMode, the policy's retention mode at
	// the time the row was written. An empty ExcerptMode is a row written before
	// the mode existed; the console reads it as masked.
	InputExcerpt    string
	ExcerptMode     ExcerptMode
	LatencyUS       int
	SnapshotVersion int64
	PolicyVersion   int64
	AttachmentHit   bool
	CreatedAt       time.Time

	// Decision is the request-level disposition as one document, stored in
	// decision_json. It repeats the scalar columns above; NewDecision is the only
	// builder, so the two cannot disagree.
	Decision Decision

	// DedupKey groups the repeats of one hit. It is empty for a clean pass, which
	// is never grouped, and it is derived from the key, the rule set, the policy,
	// the endpoint, the model and the protocol, so a rule or policy update starts
	// a new group instead of inflating an old one.
	DedupKey string
}

// EventGroup is one dedup_key group of the audit trail: how many requests share
// the key, when the first and the last of them were decided, and the newest row
// of the group as the representative the console renders.
type EventGroup struct {
	DedupKey    string
	GroupCount  int
	FirstSeenAt time.Time
	LastSeenAt  time.Time
	Event       AuditEvent
}

// BatchResult counts what BatchUpsertRules did.
type BatchResult struct {
	Inserted int
	Updated  int
}

// Page is a LIMIT / OFFSET window. A zero Limit means DefaultPageSize.
type Page struct {
	Limit  int
	Offset int
}

const (
	// DefaultPageSize applies when Page.Limit is zero.
	DefaultPageSize = 50
	// MaxPageSize caps Page.Limit.
	MaxPageSize = 500
)

func (p Page) norm() (limit, offset int) {
	limit, offset = p.Limit, p.Offset
	if limit <= 0 {
		limit = DefaultPageSize
	}
	if limit > MaxPageSize {
		limit = MaxPageSize
	}
	if offset < 0 {
		offset = 0
	}
	return limit, offset
}

// RuleFilter selects rules for the admin console. A nil field does not filter.
type RuleFilter struct {
	RuleType  *RuleType
	Category  string
	Action    *Action
	DataLevel *int16
	Enabled   *bool
	// Keyword matches the name or the pattern, case-insensitively.
	Keyword string
}

// RuleTypeSummary is the count of the rules of one type.
type RuleTypeSummary struct {
	Total   int `json:"total"`
	Enabled int `json:"enabled"`
}

// CategorySummary is the count of the keyword rules of one category.
type CategorySummary struct {
	Category string `json:"category"`
	Total    int    `json:"total"`
	Enabled  int    `json:"enabled"`
}

// RuleSummary is the aggregate the console's segmented switch and word-list
// category cards read: one row per rule type, plus one row per keyword
// category. Every rule type is present even when it holds no rule, so the
// console never has to tell "absent" from "zero".
type RuleSummary struct {
	ByType            map[RuleType]RuleTypeSummary `json:"by_type"`
	KeywordCategories []CategorySummary            `json:"keyword_categories"`
}

// EventFilter selects audit events. A nil field does not filter.
type EventFilter struct {
	RequestID   string
	FinalAction *Action
	DataLevel   *int16
	APIKeyID    *int64
	UserID      *int64
	// UserIDs narrows to any of these upstream user ids. When non-empty it wins
	// over UserID.
	UserIDs []int64
	GroupID *int64
	// DedupKey narrows to the rows of one dedup group. It is the exact key, not a
	// prefix: the console gets it from a grouped row.
	DedupKey string
	From     *time.Time
	To       *time.Time
}

// NormalizePattern is the canonical form a pattern is stored in. keyword and
// whitelist entries are trimmed and lower-cased, so the engine must lower-case
// the text before matching them; regex patterns are only trimmed, because a
// regular expression is case-sensitive by design.
func NormalizePattern(t RuleType, pattern string) string {
	p := strings.TrimSpace(pattern)
	if t == RuleTypeKeyword || t == RuleTypeWhitelist {
		return strings.ToLower(p)
	}
	return p
}

// IsContentModerationCategory reports whether category names a content-moderation
// word list rather than a business data classification.
//
// Content rules decide what to do with a request (block, mask, warn, shadow);
// they do not say how sensitive the data is. A slur or a political phrase is not
// a trade secret, and giving it a business level made a warn-only rule raise the
// request's level past the compliance-routing threshold.
func IsContentModerationCategory(category string) bool {
	return strings.HasPrefix(category, "content_") || category == "prompt_injection"
}
