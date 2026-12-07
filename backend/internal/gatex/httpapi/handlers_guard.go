package httpapi

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"math"
	"net/http"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/gin-gonic/gin"

	"github.com/Wei-Shaw/sub2api/internal/gatex/guard"
	"github.com/Wei-Shaw/sub2api/internal/gatex/reqlog"
	"github.com/Wei-Shaw/sub2api/internal/gatex/store"
	"github.com/Wei-Shaw/sub2api/internal/gatex/teamsvc"
	"github.com/Wei-Shaw/sub2api/internal/gatex/usage"
	"github.com/Wei-Shaw/sub2api/internal/pkg/response"
	"github.com/Wei-Shaw/sub2api/internal/server/middleware"
	"github.com/Wei-Shaw/sub2api/internal/service"
)

// GuardModerator is the evaluation surface. It is embedded in GuardAdmin so a
// single Deps field serves both the console and /api/v1/moderations.
type GuardModerator interface {
	Evaluate(ctx context.Context, in guard.EvalInput) (guard.EvalResult, error)
}

// GuardAdmin is the guard's admin surface. *guard.Service satisfies it; the
// interface exists so the handler tests can run without a database.
type GuardAdmin interface {
	GuardModerator
	GetPolicy(ctx context.Context) (guard.Policy, error)
	UpdatePolicy(ctx context.Context, actorUserID int64, in guard.PolicyInput, expectedVersion int64) (guard.Policy, error)
	ListRules(ctx context.Context, filter guard.RuleFilter, page guard.Page) ([]guard.Rule, int, error)
	RuleSummary(ctx context.Context) (guard.RuleSummary, error)
	GetRule(ctx context.Context, id int64) (guard.Rule, error)
	CreateRule(ctx context.Context, actorUserID int64, in guard.RuleInput) (guard.Rule, error)
	UpdateRule(ctx context.Context, actorUserID int64, id int64, in guard.RuleInput) (guard.Rule, error)
	DeleteRule(ctx context.Context, id int64) error
	BatchDeleteRules(ctx context.Context, ids []int64) (int64, error)
	BatchImportRules(ctx context.Context, actorUserID int64, items []guard.RuleInput) (guard.BatchResult, error)
	// SetCategoryEnabled flips the draft enabled flag of every rule in one
	// category and reports how many rows moved.
	SetCategoryEnabled(ctx context.Context, actorUserID int64, category string, enabled bool) (int64, error)
	PublishSnapshot(ctx context.Context, actorUserID int64, note string) (guard.SnapshotRecord, error)
	ListSnapshots(ctx context.Context, page guard.Page) ([]guard.SnapshotRecord, int, error)
	ListKeyPolicies(ctx context.Context, page guard.Page) ([]guard.KeyPolicy, int, error)
	UpsertKeyPolicy(ctx context.Context, actorUserID int64, kp guard.KeyPolicy) (guard.KeyPolicy, error)
	DeleteKeyPolicy(ctx context.Context, apiKeyID int64) error
	GetAccountCompliance(ctx context.Context, accountID int64) (guard.AccountCompliance, error)
	UpdateAccountCompliance(ctx context.Context, accountID int64, maxDataLevel int16, isInternal bool) (guard.AccountCompliance, error)
	ListEvents(ctx context.Context, filter guard.EventFilter, page guard.Page) ([]guard.AuditEvent, int, error)
	// ListEventGroups is the grouped audit read behind GET /guard/events?view=grouped.
	ListEventGroups(ctx context.Context, filter guard.EventFilter, page guard.Page) ([]guard.EventGroup, int, error)
	GetEvent(ctx context.Context, id int64) (guard.AuditEvent, error)
	DryRun(ctx context.Context, in guard.EvalInput) (guard.EvalResult, error)
	RuntimeStatus() guard.RuntimeStatus
	// Policy is the policy the engine is serving; ok is false before the first
	// snapshot loads.
	Policy() (guard.Policy, bool)
	// RecordAuditEvent queues one bypass-audit row without blocking.
	RecordAuditEvent(ev guard.AuditEvent)
}

// The service is the production implementation of the surface above.
var _ GuardAdmin = (*guard.Service)(nil)

// Bounds of the guard's bulk endpoints and of the free-text fields.
const (
	// MaxGuardBatchDelete bounds POST /admin/guard/rules/batch-delete.
	MaxGuardBatchDelete = guard.MaxBatchDeleteRules
	// MaxGuardBatchImport bounds POST /admin/guard/rules/batch-import.
	MaxGuardBatchImport = guard.MaxBatchImport
	// MaxGuardSnapshotNote bounds the note of a published snapshot.
	MaxGuardSnapshotNote = 500
	// MaxGuardKeyword bounds the rule-list search term.
	MaxGuardKeyword = 200
)

// failGuard answers a guard error. The generic errTable message would hide the
// detail the service already computed — which row of a batch import was
// rejected, which column of a rule is wrong — and the console shows that
// message verbatim, so the detail is carried through as the message.
func failGuard(c *gin.Context, err error) {
	if errors.Is(err, guard.ErrInvalidInput) {
		if detail := strings.TrimPrefix(err.Error(), guard.ErrInvalidInput.Error()+": "); detail != err.Error() {
			failReason(c, http.StatusBadRequest, "GATEX_GUARD_INVALID_INPUT", detail)
			return
		}
	}
	fail(c, err, nil)
}

// guardActor is the upstream user id of the platform administrator behind the
// request. The /admin chain already authenticated it; 0 means "unknown" and the
// service stores it as NULL.
func guardActor(c *gin.Context) int64 {
	sub, ok := middleware.GetAuthSubjectFromContext(c)
	if !ok {
		return 0
	}
	return sub.UserID
}

func guardPage(pg pageParams) guard.Page {
	return guard.Page{Limit: pg.Size, Offset: (pg.Page - 1) * pg.Size}
}

// --- policy

type guardAttachmentDTO struct {
	MIMEPrefixes []string `json:"mime_prefixes"`
	Extensions   []string `json:"extensions"`
	Action       string   `json:"action"`
	DataLevel    int16    `json:"data_level"`
}

func toGuardAttachment(a guard.AttachmentConfig) guardAttachmentDTO {
	out := guardAttachmentDTO{MIMEPrefixes: a.MIMEPrefixes, Extensions: a.Extensions,
		Action: string(a.Action), DataLevel: a.DataLevel}
	if out.MIMEPrefixes == nil {
		out.MIMEPrefixes = []string{}
	}
	if out.Extensions == nil {
		out.Extensions = []string{}
	}
	return out
}

func fromGuardAttachment(a *guardAttachmentDTO) guard.AttachmentConfig {
	if a == nil {
		return guard.AttachmentConfig{}
	}
	return guard.AttachmentConfig{MIMEPrefixes: a.MIMEPrefixes, Extensions: a.Extensions,
		Action: guard.Action(a.Action), DataLevel: a.DataLevel}
}

type guardPolicyDTO struct {
	Enabled                   bool               `json:"enabled"`
	FailMode                  string             `json:"fail_mode"`
	SensitiveLevelThreshold   int16              `json:"sensitive_level_threshold"`
	SensitiveDefaultAction    string             `json:"sensitive_default_action"`
	RecalculateLevelAfterMask bool               `json:"recalculate_level_after_mask"`
	HeaderLevelEnabled        bool               `json:"header_level_enabled"`
	HeaderLevelName           string             `json:"header_level_name"`
	PIIEnabled                bool               `json:"pii_enabled"`
	AttachmentEnabled         bool               `json:"attachment_enabled"`
	AttachmentConfig          guardAttachmentDTO `json:"attachment_config"`
	BlockHTTPStatus           int                `json:"block_http_status"`
	BlockMessage              string             `json:"block_message"`
	AuditSampleRate           int16              `json:"audit_sample_rate"`
	AuditRetentionDays        int                `json:"audit_retention_days"`
	AuditExcerptMode          string             `json:"audit_excerpt_mode"`
	PolicyVersion             int64              `json:"policy_version"`
	ActiveSnapshotVersion     int64              `json:"active_snapshot_version"`
	UpdatedAt                 time.Time          `json:"updated_at"`
	UpdatedBy                 *int64             `json:"updated_by"`
}

func toGuardPolicy(p guard.Policy) guardPolicyDTO {
	return guardPolicyDTO{Enabled: p.Enabled, FailMode: string(p.FailMode),
		SensitiveLevelThreshold: p.SensitiveLevelThreshold, SensitiveDefaultAction: string(p.SensitiveDefaultAction),
		RecalculateLevelAfterMask: p.RecalculateLevelAfterMask, HeaderLevelEnabled: p.HeaderLevelEnabled,
		HeaderLevelName: p.HeaderLevelName, PIIEnabled: p.PIIEnabled, AttachmentEnabled: p.AttachmentEnabled,
		AttachmentConfig: toGuardAttachment(p.Attachment), BlockHTTPStatus: p.BlockHTTPStatus,
		BlockMessage: p.BlockMessage, AuditSampleRate: p.AuditSampleRate, AuditRetentionDays: p.AuditRetentionDays,
		AuditExcerptMode: string(p.AuditExcerptMode),
		PolicyVersion:    p.PolicyVersion, ActiveSnapshotVersion: p.ActiveSnapshotVersion,
		UpdatedAt: p.UpdatedAt, UpdatedBy: p.UpdatedBy}
}

// guardPolicyReq is the editable policy. policy_version is the optimistic lock
// and is required: a stale console must not overwrite a newer policy.
type guardPolicyReq struct {
	PolicyVersion             *int64              `json:"policy_version"`
	Enabled                   bool                `json:"enabled"`
	FailMode                  string              `json:"fail_mode"`
	SensitiveLevelThreshold   int16               `json:"sensitive_level_threshold"`
	SensitiveDefaultAction    string              `json:"sensitive_default_action"`
	RecalculateLevelAfterMask bool                `json:"recalculate_level_after_mask"`
	HeaderLevelEnabled        bool                `json:"header_level_enabled"`
	HeaderLevelName           string              `json:"header_level_name"`
	PIIEnabled                bool                `json:"pii_enabled"`
	AttachmentEnabled         bool                `json:"attachment_enabled"`
	AttachmentConfig          *guardAttachmentDTO `json:"attachment_config"`
	BlockHTTPStatus           int                 `json:"block_http_status"`
	BlockMessage              string              `json:"block_message"`
	AuditSampleRate           int16               `json:"audit_sample_rate"`
	AuditRetentionDays        int                 `json:"audit_retention_days"`
	AuditExcerptMode          string              `json:"audit_excerpt_mode"`
}

func (r guardPolicyReq) input() guard.PolicyInput {
	return guard.PolicyInput{Enabled: r.Enabled, FailMode: guard.FailMode(r.FailMode),
		SensitiveLevelThreshold: r.SensitiveLevelThreshold, SensitiveDefaultAction: guard.Action(r.SensitiveDefaultAction),
		RecalculateLevelAfterMask: r.RecalculateLevelAfterMask, HeaderLevelEnabled: r.HeaderLevelEnabled,
		HeaderLevelName: r.HeaderLevelName, PIIEnabled: r.PIIEnabled, AttachmentEnabled: r.AttachmentEnabled,
		Attachment: fromGuardAttachment(r.AttachmentConfig), BlockHTTPStatus: r.BlockHTTPStatus,
		BlockMessage: r.BlockMessage, AuditSampleRate: r.AuditSampleRate, AuditRetentionDays: r.AuditRetentionDays,
		AuditExcerptMode: guard.ExcerptMode(r.AuditExcerptMode)}
}

func (a *API) getGuardPolicy(c *gin.Context) {
	p, err := a.d.Guard.GetPolicy(c.Request.Context())
	if err != nil {
		failGuard(c, err)
		return
	}
	response.Success(c, toGuardPolicy(p))
}

func (a *API) putGuardPolicy(c *gin.Context) {
	var req guardPolicyReq
	if !bindJSON(c, &req) {
		return
	}
	if req.PolicyVersion == nil {
		failReason(c, http.StatusBadRequest, ReasonInvalidRequest, "policy_version is required")
		return
	}
	p, err := a.d.Guard.UpdatePolicy(c.Request.Context(), guardActor(c), req.input(), *req.PolicyVersion)
	if err != nil {
		failGuard(c, err)
		return
	}
	response.Success(c, toGuardPolicy(p))
}

// --- rules

type guardRuleDTO struct {
	ID              int64     `json:"id"`
	RuleType        string    `json:"rule_type"`
	Category        string    `json:"category"`
	Name            string    `json:"name"`
	Pattern         string    `json:"pattern"`
	DetectorCode    string    `json:"detector_code"`
	AnchorPrefix    string    `json:"anchor_prefix"`
	MatchMode       string    `json:"match_mode"`
	Action          string    `json:"action"`
	MaskStyle       string    `json:"mask_style"`
	MaskReplacement string    `json:"mask_replacement"`
	DataLevel       int16     `json:"data_level"`
	Priority        int16     `json:"priority"`
	Enabled         bool      `json:"enabled"`
	Source          string    `json:"source"`
	Remark          string    `json:"remark"`
	Version         int64     `json:"version"`
	CreatedAt       time.Time `json:"created_at"`
	UpdatedAt       time.Time `json:"updated_at"`
	CreatedBy       *int64    `json:"created_by"`
	UpdatedBy       *int64    `json:"updated_by"`
}

func toGuardRule(r guard.Rule) guardRuleDTO {
	return guardRuleDTO{ID: r.ID, RuleType: string(r.RuleType), Category: r.Category, Name: r.Name,
		Pattern: r.Pattern, DetectorCode: string(r.DetectorCode), AnchorPrefix: r.AnchorPrefix,
		MatchMode: string(r.MatchMode), Action: string(r.Action), MaskStyle: string(r.MaskStyle),
		MaskReplacement: r.MaskReplacement, DataLevel: r.DataLevel, Priority: r.Priority, Enabled: r.Enabled,
		Source: string(r.Source), Remark: r.Remark, Version: r.Version, CreatedAt: r.CreatedAt,
		UpdatedAt: r.UpdatedAt, CreatedBy: r.CreatedBy, UpdatedBy: r.UpdatedBy}
}

// guardRuleReq is the editable rule. version is read by PUT only.
type guardRuleReq struct {
	RuleType        string `json:"rule_type"`
	Category        string `json:"category"`
	Name            string `json:"name"`
	Pattern         string `json:"pattern"`
	DetectorCode    string `json:"detector_code"`
	AnchorPrefix    string `json:"anchor_prefix"`
	MatchMode       string `json:"match_mode"`
	Action          string `json:"action"`
	MaskStyle       string `json:"mask_style"`
	MaskReplacement string `json:"mask_replacement"`
	DataLevel       int16  `json:"data_level"`
	Priority        int16  `json:"priority"`
	Enabled         bool   `json:"enabled"`
	Remark          string `json:"remark"`
	Version         *int64 `json:"version"`
}

func (r guardRuleReq) input() guard.RuleInput {
	in := guard.RuleInput{RuleType: guard.RuleType(r.RuleType), Category: r.Category, Name: r.Name,
		Pattern: r.Pattern, DetectorCode: guard.DetectorCode(r.DetectorCode), AnchorPrefix: r.AnchorPrefix,
		MatchMode: guard.MatchMode(r.MatchMode), Action: guard.Action(r.Action), MaskStyle: guard.MaskStyle(r.MaskStyle),
		MaskReplacement: r.MaskReplacement, DataLevel: r.DataLevel, Priority: r.Priority, Enabled: r.Enabled,
		Remark: r.Remark}
	if r.Version != nil {
		in.Version = *r.Version
	}
	return in
}

// editableRuleType reports whether a console may create this kind of rule. A
// builtin rule is bound to a Go recogniser and is seeded, never created here.
func editableRuleType(t string) bool {
	switch guard.RuleType(t) {
	case guard.RuleTypeKeyword, guard.RuleTypeWhitelist, guard.RuleTypeRegex:
		return true
	}
	return false
}

// knownRuleType and knownAction reject a misspelt filter instead of returning
// an empty page: a typo in a console query string is a client error.
func knownRuleType(t guard.RuleType) bool {
	switch t {
	case guard.RuleTypeKeyword, guard.RuleTypeWhitelist, guard.RuleTypeBuiltin, guard.RuleTypeRegex:
		return true
	}
	return false
}

func knownAction(a guard.Action) bool {
	switch a {
	case guard.ActionAllow, guard.ActionShadow, guard.ActionWarn, guard.ActionMask,
		guard.ActionHardFilter, guard.ActionBlock:
		return true
	}
	return false
}

// guardRuleFilter reads the rule-list filters.
func guardRuleFilter(c *gin.Context) (guard.RuleFilter, bool) {
	f := guard.RuleFilter{Category: strings.TrimSpace(c.Query("category")),
		Keyword: strings.TrimSpace(c.Query("keyword"))}
	if utf8.RuneCountInString(f.Keyword) > MaxGuardKeyword {
		failReason(c, http.StatusBadRequest, ReasonInvalidRequest, "invalid keyword")
		return f, false
	}
	if raw := c.Query("rule_type"); raw != "" {
		t := guard.RuleType(raw)
		if !knownRuleType(t) {
			failReason(c, http.StatusBadRequest, ReasonInvalidRequest, "invalid rule_type")
			return f, false
		}
		f.RuleType = &t
	}
	if raw := c.Query("action"); raw != "" {
		v := guard.Action(raw)
		if !knownAction(v) {
			failReason(c, http.StatusBadRequest, ReasonInvalidRequest, "invalid action")
			return f, false
		}
		f.Action = &v
	}
	if raw := c.Query("data_level"); raw != "" {
		v, ok := parseID(raw)
		if !ok || v > 7 {
			failReason(c, http.StatusBadRequest, ReasonInvalidRequest, "invalid data_level")
			return f, false
		}
		lvl := int16(v)
		f.DataLevel = &lvl
	}
	enabled, ok := queryOptionalBool(c, "enabled")
	if !ok {
		return f, false
	}
	f.Enabled = enabled
	return f, true
}

// queryOptionalBool reads a tri-state flag: absent means "do not filter".
func queryOptionalBool(c *gin.Context, name string) (*bool, bool) {
	switch strings.ToLower(strings.TrimSpace(c.Query(name))) {
	case "":
		return nil, true
	case "1", "true":
		v := true
		return &v, true
	case "0", "false":
		v := false
		return &v, true
	}
	failReason(c, http.StatusBadRequest, ReasonInvalidRequest, "invalid "+name)
	return nil, false
}

func (a *API) listGuardRules(c *gin.Context) {
	pg, ok := parsePage(c)
	if !ok {
		return
	}
	f, ok := guardRuleFilter(c)
	if !ok {
		return
	}
	rs, total, err := a.d.Guard.ListRules(c.Request.Context(), f, guardPage(pg))
	if err != nil {
		failGuard(c, err)
		return
	}
	response.Paginated(c, mapSlice(rs, toGuardRule), int64(total), pg.Page, pg.Size)
}

// getGuardRulesSummary reports the rule store's counts by type and, for the
// word list, by category. The console's segmented switch and its category
// cards read it, so it must stay a single aggregate query.
func (a *API) getGuardRulesSummary(c *gin.Context) {
	sum, err := a.d.Guard.RuleSummary(c.Request.Context())
	if err != nil {
		failGuard(c, err)
		return
	}
	response.Success(c, sum)
}

func (a *API) getGuardRule(c *gin.Context) {
	id, ok := pathID(c, "id")
	if !ok {
		return
	}
	r, err := a.d.Guard.GetRule(c.Request.Context(), id)
	if err != nil {
		failGuard(c, err)
		return
	}
	response.Success(c, toGuardRule(r))
}

func (a *API) createGuardRule(c *gin.Context) {
	var req guardRuleReq
	if !bindJSON(c, &req) {
		return
	}
	if !editableRuleType(req.RuleType) {
		failReason(c, http.StatusBadRequest, ReasonInvalidRequest, "rule_type must be keyword, whitelist or regex")
		return
	}
	r, err := a.d.Guard.CreateRule(c.Request.Context(), guardActor(c), req.input())
	if err != nil {
		failGuard(c, err)
		return
	}
	response.Created(c, toGuardRule(r))
}

func (a *API) updateGuardRule(c *gin.Context) {
	id, ok := pathID(c, "id")
	if !ok {
		return
	}
	var req guardRuleReq
	if !bindJSON(c, &req) {
		return
	}
	if req.Version == nil {
		failReason(c, http.StatusBadRequest, ReasonInvalidRequest, "version is required")
		return
	}
	r, err := a.d.Guard.UpdateRule(c.Request.Context(), guardActor(c), id, req.input())
	if err != nil {
		failGuard(c, err)
		return
	}
	response.Success(c, toGuardRule(r))
}

func (a *API) deleteGuardRule(c *gin.Context) {
	id, ok := pathID(c, "id")
	if !ok {
		return
	}
	if err := a.d.Guard.DeleteRule(c.Request.Context(), id); err != nil {
		failGuard(c, err)
		return
	}
	response.Success(c, gin.H{"deleted": true})
}

// guardRuleCategoryStatusReq is the body of PUT /guard/rules/category-status.
// enabled is a pointer so a missing field is refused instead of read as false:
// "no enabled" and "disable" must not be the same request.
type guardRuleCategoryStatusReq struct {
	Category string `json:"category"`
	Enabled  *bool  `json:"enabled"`
}

// guardRuleCategoryStatusDTO is the answer: what moved, and how many rows.
type guardRuleCategoryStatusDTO struct {
	Category string `json:"category"`
	Enabled  bool   `json:"enabled"`
	Updated  int64  `json:"updated"`
}

// setGuardRuleCategoryStatus flips the draft enabled flag of a whole keyword
// category in one statement. It publishes no snapshot: publication stays its own
// explicit action, so a category switch never reaches production by itself.
func (a *API) setGuardRuleCategoryStatus(c *gin.Context) {
	var req guardRuleCategoryStatusReq
	if !bindJSON(c, &req) {
		return
	}
	category := strings.TrimSpace(req.Category)
	if category == "" {
		failGuard(c, fmt.Errorf("%w: category is required", guard.ErrInvalidInput))
		return
	}
	if req.Enabled == nil {
		failGuard(c, fmt.Errorf("%w: enabled is required", guard.ErrInvalidInput))
		return
	}
	n, err := a.d.Guard.SetCategoryEnabled(c.Request.Context(), guardActor(c), category, *req.Enabled)
	if err != nil {
		failGuard(c, err)
		return
	}
	response.Success(c, guardRuleCategoryStatusDTO{Category: category, Enabled: *req.Enabled, Updated: n})
}

type guardBatchDeleteReq struct {
	IDs []int64 `json:"ids"`
}

func (a *API) batchDeleteGuardRules(c *gin.Context) {
	var req guardBatchDeleteReq
	if !bindJSON(c, &req) {
		return
	}
	if len(req.IDs) == 0 || len(req.IDs) > MaxGuardBatchDelete {
		failReason(c, http.StatusBadRequest, ReasonInvalidRequest, "ids must hold 1 to 500 rule ids")
		return
	}
	n, err := a.d.Guard.BatchDeleteRules(c.Request.Context(), req.IDs)
	if err != nil {
		failGuard(c, err)
		return
	}
	response.Success(c, gin.H{"deleted": n})
}

type guardBatchImportReq struct {
	Items []guardRuleReq `json:"items"`
}

func (a *API) batchImportGuardRules(c *gin.Context) {
	var req guardBatchImportReq
	if !bindJSON(c, &req) {
		return
	}
	if len(req.Items) == 0 || len(req.Items) > MaxGuardBatchImport {
		failReason(c, http.StatusBadRequest, ReasonInvalidRequest, "items must hold 1 to 10000 rules")
		return
	}
	items := make([]guard.RuleInput, 0, len(req.Items))
	for _, it := range req.Items {
		items = append(items, it.input())
	}
	res, err := a.d.Guard.BatchImportRules(c.Request.Context(), guardActor(c), items)
	if err != nil {
		failGuard(c, err)
		return
	}
	response.Success(c, gin.H{"inserted": res.Inserted, "updated": res.Updated, "total": res.Inserted + res.Updated})
}

// --- snapshots

type guardSnapshotDTO struct {
	Version      int64      `json:"version"`
	RuleCount    int        `json:"rule_count"`
	Checksum     string     `json:"checksum"`
	Status       string     `json:"status"`
	Note         string     `json:"note"`
	PublishedAt  time.Time  `json:"published_at"`
	PublishedBy  *int64     `json:"published_by"`
	RolledBackAt *time.Time `json:"rolled_back_at"`
	RolledBackBy *int64     `json:"rolled_back_by"`
}

// toGuardSnapshot never carries the payload: it is the whole rule set.
func toGuardSnapshot(s guard.SnapshotRecord) guardSnapshotDTO {
	return guardSnapshotDTO{Version: s.Version, RuleCount: s.RuleCount, Checksum: s.Checksum,
		Status: string(s.Status), Note: s.Note, PublishedAt: s.PublishedAt, PublishedBy: s.PublishedBy,
		RolledBackAt: s.RolledBackAt, RolledBackBy: s.RolledBackBy}
}

type guardPublishReq struct {
	Note string `json:"note"`
}

func (a *API) publishGuardSnapshot(c *gin.Context) {
	var req guardPublishReq
	if !bindOptionalJSON(c, &req) {
		return
	}
	if utf8.RuneCountInString(req.Note) > MaxGuardSnapshotNote {
		failReason(c, http.StatusBadRequest, ReasonInvalidRequest, "note must be at most 500 characters")
		return
	}
	s, err := a.d.Guard.PublishSnapshot(c.Request.Context(), guardActor(c), req.Note)
	if err != nil {
		failGuard(c, err)
		return
	}
	response.Created(c, toGuardSnapshot(s))
}

func (a *API) listGuardSnapshots(c *gin.Context) {
	pg, ok := parsePage(c)
	if !ok {
		return
	}
	ss, total, err := a.d.Guard.ListSnapshots(c.Request.Context(), guardPage(pg))
	if err != nil {
		failGuard(c, err)
		return
	}
	response.Paginated(c, mapSlice(ss, toGuardSnapshot), int64(total), pg.Page, pg.Size)
}

// --- per-key policies

type guardKeyPolicyDTO struct {
	APIKeyID         int64     `json:"api_key_id"`
	DefaultDataLevel int16     `json:"default_data_level"`
	ExemptMode       string    `json:"exempt_mode"`
	ExemptCategories []string  `json:"exempt_categories"`
	Remark           string    `json:"remark"`
	UpdatedAt        time.Time `json:"updated_at"`
	UpdatedBy        *int64    `json:"updated_by"`
}

func toGuardKeyPolicy(k guard.KeyPolicy) guardKeyPolicyDTO {
	out := guardKeyPolicyDTO{APIKeyID: k.APIKeyID, DefaultDataLevel: k.DefaultDataLevel,
		ExemptMode: string(k.ExemptMode), ExemptCategories: k.ExemptCategories, Remark: k.Remark,
		UpdatedAt: k.UpdatedAt, UpdatedBy: k.UpdatedBy}
	if out.ExemptCategories == nil {
		out.ExemptCategories = []string{}
	}
	return out
}

type guardKeyPolicyReq struct {
	DefaultDataLevel int16    `json:"default_data_level"`
	ExemptMode       string   `json:"exempt_mode"`
	ExemptCategories []string `json:"exempt_categories"`
	Remark           string   `json:"remark"`
}

func (a *API) listGuardKeyPolicies(c *gin.Context) {
	pg, ok := parsePage(c)
	if !ok {
		return
	}
	ks, total, err := a.d.Guard.ListKeyPolicies(c.Request.Context(), guardPage(pg))
	if err != nil {
		failGuard(c, err)
		return
	}
	response.Paginated(c, mapSlice(ks, toGuardKeyPolicy), int64(total), pg.Page, pg.Size)
}

func (a *API) putGuardKeyPolicy(c *gin.Context) {
	id, ok := pathID(c, "api_key_id")
	if !ok {
		return
	}
	var req guardKeyPolicyReq
	if !bindJSON(c, &req) {
		return
	}
	k, err := a.d.Guard.UpsertKeyPolicy(c.Request.Context(), guardActor(c), guard.KeyPolicy{
		APIKeyID: id, DefaultDataLevel: req.DefaultDataLevel, ExemptMode: guard.ExemptMode(req.ExemptMode),
		ExemptCategories: req.ExemptCategories, Remark: req.Remark})
	if err != nil {
		failGuard(c, err)
		return
	}
	response.Success(c, toGuardKeyPolicy(k))
}

func (a *API) deleteGuardKeyPolicy(c *gin.Context) {
	id, ok := pathID(c, "api_key_id")
	if !ok {
		return
	}
	if err := a.d.Guard.DeleteKeyPolicy(c.Request.Context(), id); err != nil {
		failGuard(c, err)
		return
	}
	response.Success(c, gin.H{"deleted": true})
}

// --- account compliance

type guardAccountComplianceDTO struct {
	AccountID    int64 `json:"account_id"`
	MaxDataLevel int16 `json:"max_data_level"`
	IsInternal   bool  `json:"is_internal"`
	Configured   bool  `json:"configured"`
}

func toGuardAccountCompliance(a guard.AccountCompliance) guardAccountComplianceDTO {
	return guardAccountComplianceDTO{AccountID: a.AccountID, MaxDataLevel: a.MaxDataLevel,
		IsInternal: a.IsInternal, Configured: a.Configured}
}

func (a *API) getGuardAccountCompliance(c *gin.Context) {
	id, ok := pathID(c, "account_id")
	if !ok {
		return
	}
	v, err := a.d.Guard.GetAccountCompliance(c.Request.Context(), id)
	if err != nil {
		failGuard(c, err)
		return
	}
	response.Success(c, toGuardAccountCompliance(v))
}

type guardAccountComplianceReq struct {
	MaxDataLevel int16 `json:"max_data_level"`
	IsInternal   bool  `json:"is_internal"`
}

func (a *API) putGuardAccountCompliance(c *gin.Context) {
	id, ok := pathID(c, "account_id")
	if !ok {
		return
	}
	var req guardAccountComplianceReq
	if !bindJSON(c, &req) {
		return
	}
	if req.MaxDataLevel < 1 || req.MaxDataLevel > 7 {
		failReason(c, http.StatusBadRequest, ReasonInvalidRequest, "max_data_level must be between 1 and 7")
		return
	}
	v, err := a.d.Guard.UpdateAccountCompliance(c.Request.Context(), id, req.MaxDataLevel, req.IsInternal)
	if err != nil {
		failGuard(c, err)
		return
	}
	response.Success(c, toGuardAccountCompliance(v))
}

// --- audit events

type guardEventDTO struct {
	ID               int64            `json:"id"`
	RequestID        string           `json:"request_id"`
	Source           string           `json:"source"`
	APIKeyID         *int64           `json:"api_key_id"`
	UserID           *int64           `json:"user_id"`
	GroupID          *int64           `json:"group_id"`
	Protocol         string           `json:"protocol"`
	Endpoint         string           `json:"endpoint"`
	Model            string           `json:"model"`
	FinalAction      string           `json:"final_action"`
	DataLevel        int16            `json:"data_level"`
	SensitiveContent bool             `json:"sensitive_content"`
	HitCount         int              `json:"hit_count"`
	Hits             []guard.AuditHit `json:"hits"`
	InputExcerpt     string           `json:"input_excerpt"`
	// ExcerptMode is the retention mode that produced InputExcerpt. An empty
	// value is a row written before the mode existed; the console reads it as
	// masked.
	ExcerptMode string `json:"excerpt_mode"`
	// ExcerptWithheld reports that the row's excerpt was kept out of this
	// response because the policy stored it raw. The console must call the
	// reveal endpoint, which records who looked.
	ExcerptWithheld bool `json:"excerpt_withheld"`
	// HitFieldCount is how many distinct fields the row's hits point at. Zero
	// means the row hit nothing, or every hit predates the field path.
	HitFieldCount   int   `json:"hit_field_count"`
	LatencyUS       int   `json:"latency_us"`
	SnapshotVersion int64 `json:"snapshot_version"`
	PolicyVersion   int64 `json:"policy_version"`
	AttachmentHit   bool  `json:"attachment_hit"`
	// ExemptMode is the exemption that was in force for this request, empty when
	// none applied. It is read off the decision document, which is the only place
	// the verdict is stored whole.
	ExemptMode string `json:"exempt_mode"`
	// HeaderLevel is the trusted request-header level the engine raised the
	// verdict to, 0 when the header was absent or disabled.
	HeaderLevel int16     `json:"header_level"`
	CreatedAt   time.Time `json:"created_at"`
	// DedupKey groups the repeats of one hit. It is empty for a clean pass,
	// which is never grouped.
	DedupKey string `json:"dedup_key"`
	// GroupCount is how many requests share DedupKey. It is non-zero only on a
	// grouped row (view=grouped); a detail row always reports 0.
	GroupCount int `json:"group_count"`
	// FirstSeenAt is when the oldest request of the group was decided. It is
	// present only on a grouped row; the representative row's CreatedAt is the
	// newest one, so the pair is the group's window.
	FirstSeenAt *time.Time `json:"first_seen_at,omitempty"`
	// The six display fields below are read-only joins, filled by
	// enrichGuardEvents. A deleted user or key leaves the names empty;
	// APIKeyDeleted is the only trace of a soft-deleted key.
	UserDisplayName string `json:"user_display_name"`
	UserEmail       string `json:"user_email"`
	TeamName        string `json:"team_name"`
	APIKeyName      string `json:"api_key_name"`
	APIKeyPrefix    string `json:"api_key_prefix"`
	APIKeyDeleted   bool   `json:"api_key_deleted"`
}

// hitFieldCount is how many distinct fields the row's hits point at.
//
// The payload store is gone, so the count is derived from the hits themselves
// rather than from a stored pointer list. A hit with no field path is not a
// field: a row written before the path existed carries none, and a moderation
// batch has no fields at all — its inputs are a flat list.
func hitFieldCount(hits []guard.AuditHit) int {
	seen := make(map[string]bool, len(hits))
	for _, h := range hits {
		if h.FieldPath == "" {
			continue
		}
		seen[h.FieldPath] = true
	}
	return len(seen)
}

func toGuardEvent(e guard.AuditEvent) guardEventDTO {
	out := guardEventDTO{ID: e.ID, RequestID: e.RequestID, Source: string(e.Source), APIKeyID: e.APIKeyID,
		UserID: e.UserID, GroupID: e.GroupID, Protocol: e.Protocol, Endpoint: e.Endpoint, Model: e.Model,
		FinalAction: string(e.FinalAction), DataLevel: e.DataLevel, SensitiveContent: e.SensitiveContent,
		HitCount: e.HitCount, Hits: e.Hits, InputExcerpt: e.InputExcerpt, ExcerptMode: string(e.ExcerptMode),
		HitFieldCount: hitFieldCount(e.Hits),
		LatencyUS:     e.LatencyUS, SnapshotVersion: e.SnapshotVersion, PolicyVersion: e.PolicyVersion,
		AttachmentHit: e.AttachmentHit, CreatedAt: e.CreatedAt, DedupKey: e.DedupKey,
		ExemptMode: e.Decision.ExemptApplied, HeaderLevel: e.Decision.HeaderLevel}
	if out.Hits == nil {
		out.Hits = []guard.AuditHit{}
	}
	// A row holds raw input text whenever nothing was masked: either the policy
	// stored the raw window on purpose, or the request was clean and the sample
	// kept a snippet of it. Both must go through the reveal endpoint.
	//
	// The second case is not hypothetical. audit_sample_rate defaults to 100, so
	// every clean pass writes a row whose excerpt is the head of the request
	// text, and a row written before the mode column existed has the same shape
	// with an empty mode. AttachmentHit is deliberately not part of the test: a
	// request with no text hit but an attachment hit also falls through to the
	// clean sample.
	//
	// A marker is not text. A row with no text hit can still hold [REDACTED]
	// (an attachment hit under strict_redacted) or [BLOCKED] (a level-only
	// block), and withholding those would tell the console the row holds raw
	// input when it does not — and write a reveal log line for nothing.
	rawStored := e.InputExcerpt != "" && e.HitCount == 0 && !guard.IsExcerptMarker(e.InputExcerpt)
	if e.ExcerptMode == guard.ExcerptRawExcerpt || rawStored {
		out.InputExcerpt = ""
		out.ExcerptWithheld = true
	}
	return out
}

// parseUserIDs reads the comma-separated user_ids filter: positive ids only,
// trimmed, deduplicated, at most guard.MaxEventUserIDs.
func parseUserIDs(raw string) ([]int64, bool) {
	parts := strings.Split(raw, ",")
	out := make([]int64, 0, len(parts))
	seen := make(map[int64]bool, len(parts))
	for _, p := range parts {
		v, ok := parseID(strings.TrimSpace(p))
		if !ok {
			return nil, false
		}
		if seen[v] {
			continue
		}
		seen[v] = true
		out = append(out, v)
	}
	if len(out) > guard.MaxEventUserIDs {
		return nil, false
	}
	return out, true
}

// guardEventFilter reads the audit-event filters. person_id is handed back
// unresolved: turning it into upstream user ids needs the caller's actor, which
// only the handler has.
func guardEventFilter(c *gin.Context) (guard.EventFilter, *int64, bool) {
	f := guard.EventFilter{RequestID: strings.TrimSpace(c.Query("request_id")),
		DedupKey: strings.TrimSpace(c.Query("dedup_key"))}
	if raw := c.Query("final_action"); raw != "" {
		v := guard.Action(raw)
		if !knownAction(v) {
			failReason(c, http.StatusBadRequest, ReasonInvalidRequest, "invalid final_action")
			return f, nil, false
		}
		f.FinalAction = &v
	}
	if raw := c.Query("data_level"); raw != "" {
		v, ok := parseID(raw)
		if !ok || v > 7 {
			failReason(c, http.StatusBadRequest, ReasonInvalidRequest, "invalid data_level")
			return f, nil, false
		}
		lvl := int16(v)
		f.DataLevel = &lvl
	}
	if raw := c.Query("user_ids"); raw != "" {
		ids, ok := parseUserIDs(raw)
		if !ok {
			failReason(c, http.StatusBadRequest, ReasonInvalidRequest, "invalid user_ids")
			return f, nil, false
		}
		f.UserIDs = ids
	}
	for _, p := range []struct {
		name string
		dst  **int64
	}{{"api_key_id", &f.APIKeyID}, {"user_id", &f.UserID}, {"group_id", &f.GroupID}} {
		raw := c.Query(p.name)
		if raw == "" {
			continue
		}
		v, ok := parseID(raw)
		if !ok {
			failReason(c, http.StatusBadRequest, ReasonInvalidRequest, "invalid "+p.name)
			return f, nil, false
		}
		*p.dst = &v
	}
	var personID *int64
	if raw := c.Query("person_id"); raw != "" {
		v, ok := parseID(raw)
		if !ok {
			failReason(c, http.StatusBadRequest, ReasonInvalidRequest, "invalid person_id")
			return f, nil, false
		}
		personID = &v
	}
	for _, p := range []struct {
		name string
		dst  **time.Time
	}{{"from", &f.From}, {"to", &f.To}} {
		raw := c.Query(p.name)
		if raw == "" {
			continue
		}
		v, err := time.Parse(time.RFC3339, raw)
		if err != nil {
			failReason(c, http.StatusBadRequest, ReasonInvalidRequest, "invalid "+p.name)
			return f, nil, false
		}
		*p.dst = &v
	}
	return f, personID, true
}

// guardPersonUserIDs resolves a person id to every upstream user id ever
// attached to them, purged members and deleted teams included: the audit display
// resolves names for those rows, so a filter that skipped them would report
// "never happened" for an event it still shows. ok is false when the response has
// already been written.
func (a *API) guardPersonUserIDs(c *gin.Context, personID int64) ([]int64, bool) {
	if a.d.GuardPeople == nil {
		return nil, true
	}
	ids, err := a.d.GuardPeople.NativeUserIDsByPerson(c.Request.Context(), scopeOf(c).Actor, personID)
	if err != nil {
		failGuard(c, err)
		return nil, false
	}
	if len(ids) > guard.MaxEventUserIDsDerived {
		// Truncating would answer a narrower question than the one asked, and the
		// console could not tell the difference from "no rows". Refuse instead.
		failReason(c, http.StatusBadRequest, ReasonInvalidRequest,
			fmt.Sprintf("person_id resolves to more than %d upstream users; narrow the filter with a time range",
				guard.MaxEventUserIDsDerived))
		return nil, false
	}
	return ids, true
}

// distinctEventIDs collects the non-nil ids one page of events points at, in
// first-seen order.
func distinctEventIDs(es []guard.AuditEvent, pick func(guard.AuditEvent) *int64) []int64 {
	seen := make(map[int64]bool, len(es))
	out := make([]int64, 0, len(es))
	for _, e := range es {
		id := pick(e)
		if id == nil || *id == 0 || seen[*id] {
			continue
		}
		seen[*id] = true
		out = append(out, *id)
	}
	return out
}

// guardEventUsers resolves the upstream user ids of one page in batches of
// teamsvc.MaxResolveIDs. A failed lookup is logged and degrades to no names:
// these are display fields and must not fail the audit query.
func (a *API) guardEventUsers(ctx context.Context, actor teamsvc.Actor, es []guard.AuditEvent) map[int64]store.ResolvedNativeUser {
	out := map[int64]store.ResolvedNativeUser{}
	ids := distinctEventIDs(es, func(e guard.AuditEvent) *int64 { return e.UserID })
	for start := 0; start < len(ids); start += teamsvc.MaxResolveIDs {
		end := start + teamsvc.MaxResolveIDs
		if end > len(ids) {
			end = len(ids)
		}
		res, err := a.d.GuardPeople.ResolveNativeUsers(ctx, actor, ids[start:end])
		if err != nil {
			slog.Warn("gatex: guard audit user names unavailable", "error", err)
			return out
		}
		for _, u := range res.Resolved {
			out[u.NativeUserID] = u
		}
	}
	return out
}

// guardEventKeys resolves the API keys of one page in a single query. A failed
// lookup is logged and degrades to no names, like guardEventUsers.
func (a *API) guardEventKeys(ctx context.Context, es []guard.AuditEvent) map[int64]store.KeySummary {
	if a.d.GuardKeys == nil {
		return nil
	}
	ids := distinctEventIDs(es, func(e guard.AuditEvent) *int64 { return e.APIKeyID })
	if len(ids) == 0 {
		return nil
	}
	out, err := a.d.GuardKeys.KeySummariesByIDs(ctx, ids)
	if err != nil {
		slog.Warn("gatex: guard audit key names unavailable", "error", err)
		return nil
	}
	return out
}

// enrichGuardEvents fills the read-only display fields of one page of events.
// Two batched lookups, never one per row; a deleted user or key degrades to "".
func (a *API) enrichGuardEvents(ctx context.Context, actor teamsvc.Actor, es []guard.AuditEvent) []guardEventDTO {
	out := mapSlice(es, toGuardEvent)
	if len(out) == 0 {
		return out
	}
	var users map[int64]store.ResolvedNativeUser
	if a.d.GuardPeople != nil {
		users = a.guardEventUsers(ctx, actor, es)
	}
	keys := a.guardEventKeys(ctx, es)
	for i := range out {
		if id := out[i].UserID; id != nil {
			if u, ok := users[*id]; ok {
				out[i].UserDisplayName = u.PersonDisplayName
				out[i].UserEmail = u.PersonEmail
				out[i].TeamName = u.TeamName
			}
		}
		if id := out[i].APIKeyID; id != nil {
			if k, ok := keys[*id]; ok {
				out[i].APIKeyName = k.Name
				out[i].APIKeyPrefix = k.KeyPrefix
				out[i].APIKeyDeleted = k.Deleted
			}
		}
	}
	return out
}

// The two shapes of GET /guard/events. Pass 1 defaults to detail: the grouped
// view is wired but the console does not switch to it yet.
const (
	guardEventViewDetail  = "detail"
	guardEventViewGrouped = "grouped"
)

// guardEventView reads the view parameter.
//
// The server default is always detail and does not flip with the console: a
// caller that wants the aggregated shape has to ask for view=grouped explicitly,
// so turning the console's default on cannot silently change the shape of an
// existing caller's response.
func guardEventView(c *gin.Context) (string, bool) {
	switch v := strings.TrimSpace(c.Query("view")); v {
	case "", guardEventViewDetail:
		return guardEventViewDetail, true
	case guardEventViewGrouped:
		return guardEventViewGrouped, true
	}
	failReason(c, http.StatusBadRequest, ReasonInvalidRequest, "invalid view")
	return "", false
}

// guardStorageMode reports the capability of the audit trail: whether the request
// log runs, and therefore whether the full request/response bodies are available
// for a row. It is NOT the source of the rows in this response — the list always
// reads PostgreSQL, whatever this says.
//
// It is also not a live health check: while the Elasticsearch circuit is open the
// mode still reports es_full, because the capability is configured, not observed.
// A caller that then asks for a body degrades on its own (the reveal endpoint
// answers the stored excerpt, and the request-log read reports the outage).
func (a *API) guardStorageMode() string {
	if a.d.RequestLogEnabled != nil && a.d.RequestLogEnabled() {
		return "es_full"
	}
	return "pg_fallback"
}

// guardEventPage is response.PaginatedData plus the storage mode of the audit
// trail. response.Paginated cannot carry an extra field and internal/pkg/response
// is shared with the console, so the envelope is rebuilt here.
type guardEventPage struct {
	Items       any    `json:"items"`
	Total       int64  `json:"total"`
	Page        int    `json:"page"`
	PageSize    int    `json:"page_size"`
	Pages       int    `json:"pages"`
	StorageMode string `json:"storage_mode"`
}

// paginatedGuardEvents answers one page of the audit trail. It mirrors
// response.Paginated's arithmetic so the console reads the same envelope.
func paginatedGuardEvents(c *gin.Context, items any, total int64, page, pageSize int, storageMode string) {
	pages := int(math.Ceil(float64(total) / float64(pageSize)))
	if pages < 1 {
		pages = 1
	}
	response.Success(c, guardEventPage{Items: items, Total: total, Page: page, PageSize: pageSize,
		Pages: pages, StorageMode: storageMode})
}

// enrichGuardEventGroups fills the display fields of one page of groups and
// stamps the group columns onto the representative row's DTO. The representative
// is the newest row of the group, so its CreatedAt is the group's last sighting
// and FirstSeenAt is the other end of the window.
func (a *API) enrichGuardEventGroups(ctx context.Context, actor teamsvc.Actor, gs []guard.EventGroup) []guardEventDTO {
	events := make([]guard.AuditEvent, len(gs))
	for i, g := range gs {
		events[i] = g.Event
	}
	out := a.enrichGuardEvents(ctx, actor, events)
	for i, g := range gs {
		first := g.FirstSeenAt
		out[i].DedupKey = g.DedupKey
		out[i].GroupCount = g.GroupCount
		out[i].FirstSeenAt = &first
	}
	return out
}

func (a *API) listGuardEvents(c *gin.Context) {
	pg, ok := parsePage(c)
	if !ok {
		return
	}
	view, ok := guardEventView(c)
	if !ok {
		return
	}
	f, personID, ok := guardEventFilter(c)
	if !ok {
		return
	}
	// person_id wins over user_ids, which wins over user_id: each is the
	// narrower statement of the same question.
	if personID != nil {
		ids, ok := a.guardPersonUserIDs(c, *personID)
		if !ok {
			return
		}
		if len(ids) == 0 {
			paginatedGuardEvents(c, []guardEventDTO{}, 0, pg.Page, pg.Size, a.guardStorageMode())
			return
		}
		f.UserIDs, f.UserID = ids, nil
	}
	ctx := c.Request.Context()
	actor := scopeOf(c).Actor
	if view == guardEventViewGrouped {
		gs, total, err := a.d.Guard.ListEventGroups(ctx, f, guardPage(pg))
		if err != nil {
			failGuard(c, err)
			return
		}
		paginatedGuardEvents(c, a.enrichGuardEventGroups(ctx, actor, gs), int64(total), pg.Page, pg.Size,
			a.guardStorageMode())
		return
	}
	es, total, err := a.d.Guard.ListEvents(ctx, f, guardPage(pg))
	if err != nil {
		failGuard(c, err)
		return
	}
	paginatedGuardEvents(c, a.enrichGuardEvents(ctx, actor, es), int64(total), pg.Page, pg.Size, a.guardStorageMode())
}

func (a *API) getGuardEvent(c *gin.Context) {
	id, ok := pathID(c, "id")
	if !ok {
		return
	}
	e, err := a.d.Guard.GetEvent(c.Request.Context(), id)
	if err != nil {
		failGuard(c, err)
		return
	}
	response.Success(c, a.enrichGuardEvents(c.Request.Context(), scopeOf(c).Actor, []guard.AuditEvent{e})[0])
}

// AuditActionGuardEventReveal is the audit action of POST
// /admin/guard/events/:id/reveal.
const AuditActionGuardEventReveal = "gatex.guard.event.reveal"

// ReasonGuardRevealAuditFailed: the excerpt was found but the audit entry could
// not be written, so no text is handed out.
const ReasonGuardRevealAuditFailed = "GATEX_GUARD_REVEAL_AUDIT_FAILED"

// revealGuardEvent hands out the stored excerpt of one audit row and records who
// asked for it.
//
// The list and the detail withhold a raw excerpt (see toGuardEvent), so this is
// the only way to read one. The audit entry is written before the answer: who
// read a raw excerpt is the point of the endpoint, so a reveal that cannot be
// recorded is refused with a 503 rather than served unlogged. The entry is
// written before Elasticsearch is asked anything, so a reveal that is refused
// never costs a document read.
//
// A row that was not stored raw is answered the same way — its excerpt is
// already in the GET response, so returning it here exposes nothing new — and the
// entry is written all the same, so the trail does not depend on the mode. The
// event is looked up first so a reveal of a row that does not exist is a 404
// rather than an audit entry about nothing.
//
// source says where the text came from:
//   - es_full: the request log answered with the document of this request, and
//     fields is the body's hit fields rebuilt into highlightable segments;
//   - pg_fallback: the request log is off, the document is gone, or the read
//     failed. fields is empty and the console renders the plain excerpt, which
//     is the settled "PG fallback does not highlight" behaviour.
//
// input_excerpt is always the PostgreSQL one: it is the summary the row was
// written with, and it is what the console shows when there is nothing to
// highlight.
func (a *API) revealGuardEvent(c *gin.Context) {
	id, ok := pathID(c, "id")
	if !ok {
		return
	}
	e, err := a.d.Guard.GetEvent(c.Request.Context(), id)
	if err != nil {
		failGuard(c, err)
		return
	}
	if !a.auditGuardReveal(c, e) {
		failReason(c, http.StatusServiceUnavailable, ReasonGuardRevealAuditFailed,
			"the reveal could not be audited; try again")
		return
	}
	source := "pg_fallback"
	fields := []guard.RevealField{}
	// The offsets in the row's hits are byte offsets into the text as it arrived.
	// They only line up with the stored body when that body is the pre-mask
	// original: raw_excerpt always stores it, and any other mode stores it only
	// when nothing was masked. Masking rewrites spans in place and changes their
	// length, so highlighting a masked body would land on the wrong bytes — or
	// past the end of the field, which drops the hit entirely.
	highlightable := e.ExcerptMode == guard.ExcerptRawExcerpt || !e.Decision.Masked
	if a.d.RequestLog != nil && e.RequestID != "" && highlightable {
		fields, source = a.revealFromRequestLog(c, e)
	}
	response.Success(c, gin.H{"source": source, "input_excerpt": e.InputExcerpt, "fields": fields})
}

// revealFromRequestLog reads the stored document and rebuilds the highlightable
// fields. It answers the empty field list and "pg_fallback" whenever the body is
// not there, not readable, or carries no field the row's hits point at — the
// stored excerpt is then the whole answer, and saying "es_full" over an empty
// field list would promise a highlight the console cannot draw.
//
// The read is charged to the same per-caller slots as the body endpoint: it
// pulls a whole document, and an admin refreshing the drawer must not be able to
// pull an unbounded number of them.
func (a *API) revealFromRequestLog(c *gin.Context, e guard.AuditEvent) ([]guard.RevealField, string) {
	empty := []guard.RevealField{}
	caller := guardBodyCaller(c)
	if !a.bodyReads.take(caller) {
		slog.Warn("gatex: guard reveal skipped the request log; the caller is at its read limit",
			"event_id", e.ID, "actor_user_id", caller, "request_id", requestID(c))
		return empty, "pg_fallback"
	}
	defer a.bodyReads.give(caller)
	doc, err := a.d.RequestLog.FetchByRequestID(c.Request.Context(), e.RequestID, e.CreatedAt)
	if err != nil {
		// A document that was never written is ordinary: the request log may have
		// been off when the request ran, or the index may have aged out. Anything
		// else is an outage and must not read as "this request was not recorded".
		if errors.Is(err, reqlog.ErrNotRecorded) {
			slog.Info("gatex: guard reveal found no stored document", "event_id", e.ID,
				"event_request_id", e.RequestID, "request_id", requestID(c))
		} else {
			slog.Warn("gatex: guard reveal could not read the request log", "event_id", e.ID,
				"event_request_id", e.RequestID, "request_id", requestID(c), "error", err)
		}
		return empty, "pg_fallback"
	}
	if doc == nil {
		return empty, "pg_fallback"
	}
	defer doc.Release()
	if doc.RequestBody == "" {
		return empty, "pg_fallback"
	}
	fields := guard.BuildRevealFields(e.Endpoint, []byte(doc.RequestBody), doc.RequestBodyTruncated, e.Hits)
	if len(fields) == 0 {
		// The body is there but nothing in it matches the row's hits: a truncated
		// document, an unparseable one, or a route the extractor does not know.
		slog.Info("gatex: guard reveal rebuilt no field from the stored body", "event_id", e.ID,
			"event_request_id", e.RequestID, "request_id", requestID(c),
			"body_truncated", doc.RequestBodyTruncated)
		return empty, "pg_fallback"
	}
	return fields, "es_full"
}

// auditGuardReveal writes the audit entry of one reveal and reports whether it
// exists.
func (a *API) auditGuardReveal(c *gin.Context, e guard.AuditEvent) bool {
	return a.auditGuardRead(c, AuditActionGuardEventReveal, e, map[string]any{
		"event_id":     e.ID,
		"request_id":   e.RequestID,
		"excerpt_mode": string(e.ExcerptMode),
	})
}

// auditGuardRead writes the audit entry of one read of an event's stored text
// and reports whether it exists. A missing writer is a failure, not a silent
// pass: these endpoints exist to leave a trail.
func (a *API) auditGuardRead(c *gin.Context, action string, e guard.AuditEvent, extra map[string]any) bool {
	if a.d.Audit == nil {
		slog.Error("gatex: guard read NOT audited; no audit writer", "action", action,
			"event_id", e.ID, "request_id", requestID(c))
		return false
	}
	sc := scopeOf(c)
	var actorUserID int64
	if sc.Detail != nil {
		actorUserID = sc.Detail.NativeUserID
	}
	role, _ := middleware.GetUserRoleFromContext(c)
	authMethod := c.GetString("auth_method")
	if authMethod == "" {
		authMethod = service.AuditAuthMethodJWT
	}
	entry := &store.AuditEntry{
		CreatedAt:        time.Now().UTC(),
		ActorUserID:      actorUserID,
		ActorEmail:       c.GetString(middleware.ContextKeyAuthEmail),
		ActorRole:        role,
		AuthMethod:       authMethod,
		CredentialMasked: middleware.MaskedRequestCredential(c),
		Action:           action,
		Method:           c.Request.Method,
		Path:             c.FullPath(),
		RequestID:        requestID(c),
		ClientIP:         middleware.SecurityClientIP(c),
		UserAgent:        c.Request.UserAgent(),
		StatusCode:       http.StatusOK,
		// The entry records the attempt, not the answer: the read may still be
		// refused after this write (no document, a busy caller), and a trail that
		// says 200 for a refused read is a trail that lies.
		Extra: withAuditOutcome(extra),
	}
	if err := a.d.Audit.InsertAuditLog(c.Request.Context(), entry); err != nil {
		slog.Error("gatex: guard read NOT audited; the text is withheld", "action", action,
			"event_id", e.ID, "request_id", requestID(c), "error", err)
		return false
	}
	return true
}

// withAuditOutcome stamps the entry as an attempt, so a read that was audited and
// then refused is not indistinguishable from one that was served.
func withAuditOutcome(extra map[string]any) map[string]any {
	out := make(map[string]any, len(extra)+1)
	for k, v := range extra {
		out[k] = v
	}
	out["outcome"] = "attempt"
	return out
}

// AuditActionGuardEventBodyRead is the audit action of GET
// /admin/guard/events/:id/body.
const AuditActionGuardEventBodyRead = "gatex.guard.event.body.read"

// ReasonGuardBodyAuditFailed: the event was found but the audit entry could not
// be written, so no body is handed out.
const ReasonGuardBodyAuditFailed = "GATEX_GUARD_BODY_AUDIT_FAILED"

// ReasonGuardBodyUnavailable: there is no stored body to hand out — the request
// log is off, or Elasticsearch holds no document for this request. It is never
// answered with an empty body: an empty 200 would read as "the request carried
// no body".
const ReasonGuardBodyUnavailable = "GATEX_GUARD_BODY_UNAVAILABLE"

// guardEventBodyGuard is the guard verdict stamped onto a full-body answer, so
// the console can label the text as the pre-mask original.
type guardEventBodyGuard struct {
	FinalAction guard.Action `json:"final_action"`
	DataLevel   int16        `json:"data_level"`
	Masked      bool         `json:"masked"`
	HitCount    int          `json:"hit_count"`
}

// guardEventBodyDTO is the stored document of one audited request plus the
// verdict the guard reached on it. The document fields are callBodyDTO's, so the
// console reads one shape for both body endpoints.
type guardEventBodyDTO struct {
	callBodyDTO
	Guard guardEventBodyGuard `json:"guard"`
}

// encodeGuardBodyAnswer is response.Success's answer for dto, without HTML
// escaping: stored bodies are often markup, and the six bytes \u003c for every
// < would make the answer up to six times the document.
func encodeGuardBodyAnswer(dto guardEventBodyDTO) ([]byte, error) {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(response.Response{Code: 0, Message: "success", Data: dto}); err != nil {
		return nil, err
	}
	return bytes.TrimSuffix(buf.Bytes(), []byte("\n")), nil
}

// guardBodyCaller is the id the body-read slots are counted against: the
// caller's GateX person when the scope resolved one, else the upstream user id.
func guardBodyCaller(c *gin.Context) int64 {
	if sc := scopeOf(c); sc.Detail != nil {
		return sc.Detail.NativeUserID
	}
	return guardActor(c)
}

// guardEventBody serves GET /admin/guard/events/:id/body: the full request body
// the request log stored for one audited request, as it arrived — before the
// guard masked it in place.
//
// The audit entry comes first, exactly as on the reveal endpoint: a body that
// cannot be recorded is not handed out, and a refused read never costs a
// document read. The answer is written the way the request-log body endpoint
// writes one (chunked, bounded in time, charged to the answer budget), because
// it is the same document.
func (a *API) guardEventBody(c *gin.Context) {
	id, ok := pathID(c, "id")
	if !ok {
		return
	}
	ctx := c.Request.Context()
	e, err := a.d.Guard.GetEvent(ctx, id)
	if err != nil {
		failGuard(c, err)
		return
	}
	if !a.auditGuardBodyRead(c, e) {
		failReason(c, http.StatusServiceUnavailable, ReasonGuardBodyAuditFailed,
			"the read could not be audited; try again")
		return
	}
	if a.d.RequestLog == nil {
		failReason(c, http.StatusServiceUnavailable, ReasonGuardBodyUnavailable,
			"the request log is off; the full body is not available")
		return
	}
	caller := guardBodyCaller(c)
	if !a.bodyReads.take(caller) {
		fail(c, usage.ErrBodyBusy, nil)
		return
	}
	defer a.bodyReads.give(caller)
	doc, err := a.d.RequestLog.FetchByRequestID(ctx, e.RequestID, e.CreatedAt)
	if err != nil {
		slog.Info("gatex: guard body read found no document", "event_id", e.ID,
			"event_request_id", e.RequestID, "request_id", requestID(c), "error", err)
		if errors.Is(err, reqlog.ErrBusy) {
			fail(c, usage.ErrBodyBusy, nil)
			return
		}
		status := http.StatusServiceUnavailable
		if errors.Is(err, reqlog.ErrNotRecorded) {
			status = http.StatusNotFound
		}
		failReason(c, status, ReasonGuardBodyUnavailable, "no stored body for this event")
		return
	}
	// The document holds the read budget until its answer is encoded.
	defer doc.Release()
	payload, err := encodeGuardBodyAnswer(guardEventBodyDTO{
		callBodyDTO: toCallBodyDTO(doc),
		Guard: guardEventBodyGuard{FinalAction: e.FinalAction, DataLevel: e.DataLevel,
			Masked: e.Decision.Masked, HitCount: e.HitCount},
	})
	if err != nil {
		fail(c, err, nil)
		return
	}
	// The answer is all that is left of the read: the read budget is traded for
	// the answer budget before a write that may be slow.
	written, ok := doc.HoldAnswer(len(payload))
	if !ok {
		fail(c, usage.ErrBodyBusy, nil)
		return
	}
	defer written()
	if err := writeBodyAnswer(c, payload, bodyWriteTimeout(len(payload))); err != nil {
		slog.Info("gatex: guard body answer not delivered", "event_id", e.ID,
			"actor_user_id", caller, "bytes", len(payload), "request_id", requestID(c), "error", err)
	}
}

// auditGuardBodyRead writes the audit entry of one full-body read.
func (a *API) auditGuardBodyRead(c *gin.Context, e guard.AuditEvent) bool {
	return a.auditGuardRead(c, AuditActionGuardEventBodyRead, e, map[string]any{
		"event_id":   e.ID,
		"request_id": e.RequestID,
	})
}

// --- api keys (read-only)

// guardAPIKeyDTO is one row of the guard's key picker. The key value is never
// part of it: KeyPrefix is the masked form the database produced.
type guardAPIKeyDTO struct {
	ID        int64  `json:"id"`
	Name      string `json:"name"`
	KeyPrefix string `json:"key_prefix"`
	UserID    int64  `json:"user_id"`
	GroupID   *int64 `json:"group_id"`
	Deleted   bool   `json:"deleted"`
}

// listGuardAPIKeys searches the upstream API keys for the audit filters. It is
// read-only and never returns a key value.
func (a *API) listGuardAPIKeys(c *gin.Context) {
	limit := 20
	if raw := c.Query("limit"); raw != "" {
		v, ok := parseID(raw)
		if !ok || v > 50 {
			failReason(c, http.StatusBadRequest, ReasonInvalidRequest, "invalid limit")
			return
		}
		limit = int(v)
	}
	f := store.KeySearchFilter{Query: strings.TrimSpace(c.Query("search"))}
	if utf8.RuneCountInString(f.Query) > 100 {
		failReason(c, http.StatusBadRequest, ReasonInvalidRequest, "invalid search")
		return
	}
	// api_key_id matches one key exactly and, unlike a search, also finds a
	// soft-deleted key: the audit filter must be able to confirm a key the audit
	// rows still reference.
	if raw := c.Query("api_key_id"); raw != "" {
		v, ok := parseID(raw)
		if !ok {
			failReason(c, http.StatusBadRequest, ReasonInvalidRequest, "invalid api_key_id")
			return
		}
		f.KeyID = v
	}
	// person_id wins over user_id: it is the narrower statement of the same
	// question.
	if raw := c.Query("person_id"); raw != "" {
		personID, ok := parseID(raw)
		if !ok {
			failReason(c, http.StatusBadRequest, ReasonInvalidRequest, "invalid person_id")
			return
		}
		ids, ok := a.guardPersonUserIDs(c, personID)
		if !ok {
			return
		}
		if len(ids) == 0 {
			response.Success(c, gin.H{"items": []guardAPIKeyDTO{}})
			return
		}
		f.NativeUserIDs = ids
	} else if raw := c.Query("user_id"); raw != "" {
		v, ok := parseID(raw)
		if !ok {
			failReason(c, http.StatusBadRequest, ReasonInvalidRequest, "invalid user_id")
			return
		}
		f.NativeUserIDs = []int64{v}
	}
	if a.d.GuardKeys == nil {
		response.Success(c, gin.H{"items": []guardAPIKeyDTO{}})
		return
	}
	keys, err := a.d.GuardKeys.SearchKeys(c.Request.Context(), f, limit)
	if err != nil {
		fail(c, err, nil)
		return
	}
	items := make([]guardAPIKeyDTO, len(keys))
	for i, k := range keys {
		items[i] = guardAPIKeyDTO{ID: k.ID, Name: k.Name, KeyPrefix: k.KeyPrefix, UserID: k.UserID,
			GroupID: k.GroupID, Deleted: k.Deleted}
	}
	response.Success(c, gin.H{"items": items})
}

// --- evaluation

const (
	// MaxGuardDryRunText bounds the text of one dry run. The route's body cap is
	// 512 KiB; the text is half of that, so the JSON envelope and the attachment
	// list fit beside it.
	MaxGuardDryRunText = 256 << 10
	// MaxGuardDryRunAttachments bounds the attachment list of one dry run.
	MaxGuardDryRunAttachments = 32
)

// guardDryRunReq is one rehearsal. api_key_id lets an administrator see what a
// given key's exemption would do; 0 means "no key".
type guardDryRunReq struct {
	Text        string                 `json:"text"`
	Attachments []guard.AttachmentMeta `json:"attachments"`
	APIKeyID    int64                  `json:"api_key_id"`
	HeaderLevel int16                  `json:"header_level"`
}

// guardDryRunDTO is the verdict plus the two switches the console needs to read
// it: a dry run always evaluates (ignore_enabled is true by construction), and
// policy_enabled says whether the live policy would have evaluated the same
// text at all.
type guardDryRunDTO struct {
	guard.EvalResult
	IgnoreEnabled bool `json:"ignore_enabled"`
	PolicyEnabled bool `json:"policy_enabled"`
}

// dryRunGuard rehearses the rule set over one text. It writes nothing: no
// gatex_guard_events row, no counter, no snapshot. The engine runs even when the
// policy is switched off, so a rule set can be checked before it is enabled.
func (a *API) dryRunGuard(c *gin.Context) {
	var req guardDryRunReq
	if !bindJSON(c, &req) {
		return
	}
	switch {
	case len(req.Text) > MaxGuardDryRunText:
		failReason(c, http.StatusBadRequest, ReasonInvalidRequest, "text must be at most 256 KiB")
		return
	case len(req.Attachments) > MaxGuardDryRunAttachments:
		failReason(c, http.StatusBadRequest, ReasonInvalidRequest, "attachments must hold at most 32 entries")
		return
	case req.HeaderLevel < 0 || req.HeaderLevel > 7:
		failReason(c, http.StatusBadRequest, ReasonInvalidRequest, "header_level must be between 0 and 7")
		return
	case req.Text == "" && len(req.Attachments) == 0:
		failReason(c, http.StatusBadRequest, ReasonInvalidRequest, "text or attachments is required")
		return
	}
	res, err := a.d.Guard.DryRun(c.Request.Context(), guard.EvalInput{
		Text: req.Text, Attachments: req.Attachments, APIKeyID: req.APIKeyID, HeaderLevel: req.HeaderLevel})
	if err != nil {
		failGuard(c, err)
		return
	}
	if res.Hits == nil {
		res.Hits = []guard.MatchHit{}
	}
	response.Success(c, guardDryRunDTO{EvalResult: res, IgnoreEnabled: true,
		PolicyEnabled: a.d.Guard.RuntimeStatus().Enabled})
}

// getGuardRuntime reports the engine's observable state: whether a snapshot is
// loaded, which versions it carries, and the last reload error.
func (a *API) getGuardRuntime(c *gin.Context) {
	response.Success(c, a.d.Guard.RuntimeStatus())
}

// registerGuard mounts the guard's admin surface. /guard/rules/summary,
// /guard/rules/category-status and the two batch routes are registered before
// /guard/rules/:id so gin does not read "summary", "category-status" or
// "batch-delete" as an id.
func (a *API) registerGuard(ad *gin.RouterGroup) {
	if a.d.Guard == nil {
		return
	}
	ad.GET("/guard/policy", a.getGuardPolicy)
	ad.PUT("/guard/policy", a.putGuardPolicy)
	ad.POST("/guard/dry-run", a.dryRunGuard)
	ad.GET("/guard/runtime", a.getGuardRuntime)
	ad.GET("/guard/rules", a.listGuardRules)
	ad.GET("/guard/rules/summary", a.getGuardRulesSummary)
	ad.POST("/guard/rules", a.createGuardRule)
	ad.POST("/guard/rules/batch-delete", a.batchDeleteGuardRules)
	ad.POST("/guard/rules/batch-import", a.batchImportGuardRules)
	ad.PUT("/guard/rules/category-status", a.setGuardRuleCategoryStatus)
	ad.GET("/guard/rules/:id", a.getGuardRule)
	ad.PUT("/guard/rules/:id", a.updateGuardRule)
	ad.DELETE("/guard/rules/:id", a.deleteGuardRule)
	ad.POST("/guard/snapshots/publish", a.d.Heavy, a.publishGuardSnapshot)
	ad.GET("/guard/snapshots", a.listGuardSnapshots)
	ad.GET("/guard/key-policies", a.listGuardKeyPolicies)
	ad.PUT("/guard/key-policies/:api_key_id", a.putGuardKeyPolicy)
	ad.DELETE("/guard/key-policies/:api_key_id", a.deleteGuardKeyPolicy)
	ad.GET("/guard/accounts/:account_id/compliance", a.getGuardAccountCompliance)
	ad.PUT("/guard/accounts/:account_id/compliance", a.putGuardAccountCompliance)
	ad.GET("/guard/events", a.d.Heavy, a.listGuardEvents)
	ad.GET("/guard/events/:id", a.getGuardEvent)
	ad.POST("/guard/events/:id/reveal", a.revealGuardEvent)
	ad.GET("/guard/events/:id/body", a.d.Heavy, a.guardEventBody)
	ad.GET("/guard/api-keys", a.d.Heavy, a.listGuardAPIKeys)
}
