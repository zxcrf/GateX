package httpapi

import (
	"context"
	"errors"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/Wei-Shaw/sub2api/internal/gatex/audit"
	"github.com/Wei-Shaw/sub2api/internal/pkg/response"
	"github.com/Wei-Shaw/sub2api/internal/server/middleware"
)

// Audit actions of the usage audit's writes.
const (
	AuditActionUsageAuditSettings = "gatex.usage_audit.settings"
	AuditActionUsageAuditRun      = "gatex.usage_audit.run"
	AuditActionUsageAuditCancel   = "gatex.usage_audit.cancel"
	AuditActionUsageAuditReview   = "gatex.usage_audit.review"
	AuditActionUsageAuditAllow    = "gatex.usage_audit.allowlist"
)

// UsageAudit is the token-farming audit (*audit.Service).
type UsageAudit interface {
	Available() bool
	Settings(ctx context.Context) (audit.View, error)
	SetSettings(ctx context.Context, u audit.Update) (audit.View, error)
	TestModel(ctx context.Context, u audit.Update) error
	CreateRun(ctx context.Context, start, end time.Time, by int64) (*audit.Run, error)
	ListRuns(ctx context.Context, limit int, beforeID int64) ([]audit.Run, error)
	GetRun(ctx context.Context, id int64) (*audit.Run, error)
	CancelRun(ctx context.Context, id int64) (*audit.Run, error)
	ListSources(ctx context.Context, runID int64, f audit.SourceFilter) ([]audit.SourceRow, error)
	ReviewSource(ctx context.Context, runID, sourceID int64) (*audit.SourceRow, error)
	Allowlist(ctx context.Context) ([]audit.AllowEntry, error)
	Allow(ctx context.Context, fp, note string, by int64) (*audit.AllowEntry, error)
	Disallow(ctx context.Context, fp string) error
}

// failAudit renders an audit error: a refused field names itself, a model
// failure its cause (status, timeout; never a key or body).
func failAudit(c *gin.Context, err error) {
	var fe *audit.FieldError
	switch {
	case errors.As(err, &fe):
		fail(c, err, gin.H{"field": fe.Field})
	case errors.Is(err, audit.ErrLLM):
		fail(c, err, gin.H{"cause": strings.TrimPrefix(strings.TrimPrefix(err.Error(), audit.ErrLLM.Error()), ": ")})
	default:
		fail(c, err, nil)
	}
}

// usageAuditView is GET /admin/usage-audit: whether runs can read the request
// log, and the settings (never the key).
type usageAuditView struct {
	Available bool       `json:"available"`
	Settings  audit.View `json:"settings"`
}

func (a *API) getUsageAudit(c *gin.Context) {
	v, err := a.d.UsageAudit.Settings(c.Request.Context())
	if err != nil {
		failAudit(c, err)
		return
	}
	response.Success(c, usageAuditView{Available: a.d.UsageAudit.Available(), Settings: v})
}

// usageAuditSettingsRequest is the body of PUT /admin/usage-audit/settings and
// POST …/settings/test: every field; llm_api_key absent keeps the stored key
// (while the address keeps its scheme and host), "" clears it; keep_days and
// keep_request_days absent keep the stored retention.
type usageAuditSettingsRequest struct {
	LLMBaseURL      string  `json:"llm_base_url"`
	LLMModel        string  `json:"llm_model"`
	LLMAPIKey       *string `json:"llm_api_key"`
	Samples         int     `json:"samples"`
	Top             int     `json:"top"`
	MinScore        int     `json:"min_score"`
	Biggest         int     `json:"biggest"`
	MaxDocs         int     `json:"max_docs"`
	ScheduleEnabled bool    `json:"schedule_enabled"`
	ScheduleHour    int     `json:"schedule_hour"`
	KeepDays        int     `json:"keep_days"`
	KeepRequestDays int     `json:"keep_request_days"`
}

func (r usageAuditSettingsRequest) update() audit.Update {
	return audit.Update{Settings: audit.Settings{LLMBaseURL: r.LLMBaseURL, LLMModel: r.LLMModel, Samples: r.Samples, Top: r.Top,
		MinScore: r.MinScore, Biggest: r.Biggest, MaxDocs: r.MaxDocs, ScheduleEnabled: r.ScheduleEnabled, ScheduleHour: r.ScheduleHour,
		KeepDays: r.KeepDays, KeepRequestDays: r.KeepRequestDays},
		APIKey: r.LLMAPIKey}
}

func (a *API) putUsageAuditSettings(c *gin.Context) {
	var req usageAuditSettingsRequest
	if !bindJSON(c, &req) {
		return
	}
	middleware.SetAuditAction(c, AuditActionUsageAuditSettings)
	v, err := a.d.UsageAudit.SetSettings(c.Request.Context(), req.update())
	if err != nil {
		failAudit(c, err)
		return
	}
	response.Success(c, usageAuditView{Available: a.d.UsageAudit.Available(), Settings: v})
}

func (a *API) testUsageAuditModel(c *gin.Context) {
	var req usageAuditSettingsRequest
	if !bindJSON(c, &req) {
		return
	}
	if err := a.d.UsageAudit.TestModel(c.Request.Context(), req.update()); err != nil {
		failAudit(c, err)
		return
	}
	response.Success(c, gin.H{"ok": true})
}

func (a *API) listUsageAuditRuns(c *gin.Context) {
	limit := 20
	if raw := c.Query("limit"); raw != "" {
		n, err := strconv.Atoi(raw)
		if err != nil || n < 1 || n > 100 {
			failReason(c, http.StatusBadRequest, ReasonInvalidRequest, "invalid limit")
			return
		}
		limit = n
	}
	var before int64
	if raw := c.Query("before_id"); raw != "" {
		var ok bool
		if before, ok = parseID(raw); !ok {
			failReason(c, http.StatusBadRequest, ReasonInvalidRequest, "invalid before_id")
			return
		}
	}
	runs, err := a.d.UsageAudit.ListRuns(c.Request.Context(), limit, before)
	if err != nil {
		failAudit(c, err)
		return
	}
	response.Success(c, gin.H{"runs": runs, "has_more": len(runs) == limit})
}

func (a *API) createUsageAuditRun(c *gin.Context) {
	var req struct {
		Start time.Time `json:"start"`
		End   time.Time `json:"end"`
	}
	if !bindJSON(c, &req) {
		return
	}
	middleware.SetAuditAction(c, AuditActionUsageAuditRun)
	subject, _ := middleware.GetAuthSubjectFromContext(c)
	run, err := a.d.UsageAudit.CreateRun(c.Request.Context(), req.Start, req.End, subject.UserID)
	if err != nil {
		failAudit(c, err)
		return
	}
	response.Success(c, run)
}

func (a *API) auditRunID(c *gin.Context) (int64, bool) {
	id, ok := parseID(c.Param("id"))
	if !ok {
		failReason(c, http.StatusBadRequest, ReasonInvalidRequest, "invalid run id")
	}
	return id, ok
}

func (a *API) getUsageAuditRun(c *gin.Context) {
	id, ok := a.auditRunID(c)
	if !ok {
		return
	}
	run, err := a.d.UsageAudit.GetRun(c.Request.Context(), id)
	if err != nil {
		failAudit(c, err)
		return
	}
	response.Success(c, run)
}

func (a *API) cancelUsageAuditRun(c *gin.Context) {
	id, ok := a.auditRunID(c)
	if !ok {
		return
	}
	middleware.SetAuditAction(c, AuditActionUsageAuditCancel)
	run, err := a.d.UsageAudit.CancelRun(c.Request.Context(), id)
	if err != nil {
		failAudit(c, err)
		return
	}
	response.Success(c, run)
}

func (a *API) listUsageAuditSources(c *gin.Context) {
	id, ok := a.auditRunID(c)
	if !ok {
		return
	}
	limit := 200
	if raw := c.Query("limit"); raw != "" {
		n, err := strconv.Atoi(raw)
		if err != nil || n < 1 || n > 500 {
			failReason(c, http.StatusBadRequest, ReasonInvalidRequest, "invalid limit")
			return
		}
		limit = n
	}
	rows, err := a.d.UsageAudit.ListSources(c.Request.Context(), id, audit.SourceFilter{View: c.Query("view"), Limit: limit})
	if err != nil {
		failAudit(c, err)
		return
	}
	response.Success(c, gin.H{"sources": rows})
}

func (a *API) reviewUsageAuditSource(c *gin.Context) {
	id, ok := a.auditRunID(c)
	if !ok {
		return
	}
	sid, ok := parseID(c.Param("sid"))
	if !ok {
		failReason(c, http.StatusBadRequest, ReasonInvalidRequest, "invalid source id")
		return
	}
	middleware.SetAuditAction(c, AuditActionUsageAuditReview)
	row, err := a.d.UsageAudit.ReviewSource(c.Request.Context(), id, sid)
	if err != nil {
		failAudit(c, err)
		return
	}
	response.Success(c, row)
}

func (a *API) listUsageAuditAllowlist(c *gin.Context) {
	list, err := a.d.UsageAudit.Allowlist(c.Request.Context())
	if err != nil {
		failAudit(c, err)
		return
	}
	response.Success(c, gin.H{"entries": list})
}

func (a *API) putUsageAuditAllowlist(c *gin.Context) {
	var req struct {
		Note string `json:"note"`
	}
	if !bindOptionalJSON(c, &req) {
		return
	}
	middleware.SetAuditAction(c, AuditActionUsageAuditAllow)
	subject, _ := middleware.GetAuthSubjectFromContext(c)
	e, err := a.d.UsageAudit.Allow(c.Request.Context(), c.Param("fingerprint"), req.Note, subject.UserID)
	if err != nil {
		failAudit(c, err)
		return
	}
	response.Success(c, e)
}

func (a *API) deleteUsageAuditAllowlist(c *gin.Context) {
	middleware.SetAuditAction(c, AuditActionUsageAuditAllow)
	if err := a.d.UsageAudit.Disallow(c.Request.Context(), c.Param("fingerprint")); err != nil {
		failAudit(c, err)
		return
	}
	response.Success(c, gin.H{"deleted": true})
}
