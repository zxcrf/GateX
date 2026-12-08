package httpapi

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"strings"

	"github.com/gin-gonic/gin"

	"github.com/Wei-Shaw/sub2api/internal/gatex/higressimport"
	"github.com/Wei-Shaw/sub2api/internal/gatex/teamsvc"
	"github.com/Wei-Shaw/sub2api/internal/pkg/response"
	"github.com/Wei-Shaw/sub2api/internal/server/middleware"
)

// HigressImport is the Higress import (*higressimport.Service).
type HigressImport interface {
	View(ctx context.Context) (higressimport.View, error)
	SetConfig(ctx context.Context, in higressimport.ConfigInput) (higressimport.ConfigView, error)
	Test(ctx context.Context, in higressimport.ConfigInput) error
	Extract(ctx context.Context) (higressimport.ExtractResult, error)
	List(ctx context.Context, f higressimport.ListFilter) ([]higressimport.KeyRow, int, error)
	Resolve(ctx context.Context, id int64, d higressimport.Decision) (higressimport.KeyRow, error)
	ResolveBulk(ctx context.Context, issue, status, note string) (int, error)
	RetryFailed(ctx context.Context) (int, error)
	Sync(ctx context.Context, a teamsvc.Actor, actorMemberID int64) (higressimport.SyncResult, error)
}

// Audit actions of the Higress import endpoints.
const (
	AuditActionHigressImportConfig  = "gatex.higress_import.config"
	AuditActionHigressImportExtract = "gatex.higress_import.extract"
	AuditActionHigressImportResolve = "gatex.higress_import.resolve"
	AuditActionHigressImportRetry   = "gatex.higress_import.retry"
	AuditActionHigressImportSync    = "gatex.higress_import.sync"
)

// Reasons of the Higress import endpoints.
const (
	// ReasonHigressImportInvalid: a field is refused; data.field names it.
	ReasonHigressImportInvalid = "GATEX_HIGRESS_IMPORT_INVALID"
	// ReasonHigressImportSource: the Higress database refused or failed; the
	// message is the database's.
	ReasonHigressImportSource = "GATEX_HIGRESS_IMPORT_SOURCE"
	// ReasonHigressImportBusy: an extraction or a sync is running.
	ReasonHigressImportBusy = "GATEX_HIGRESS_IMPORT_BUSY"
	// ReasonHigressImportNotConfigured: nothing was saved yet.
	ReasonHigressImportNotConfigured = "GATEX_HIGRESS_IMPORT_NOT_CONFIGURED"
)

func (a *API) registerHigressImport(ad gin.IRoutes) {
	if a.d.HigressImport == nil {
		return
	}
	ad.GET("/higress-import", a.getHigressImport)
	ad.PUT("/higress-import", a.putHigressImport)
	ad.POST("/higress-import/test", a.testHigressImport)
	ad.POST("/higress-import/extract", a.extractHigressImport)
	ad.GET("/higress-import/keys", a.listHigressImportKeys)
	ad.PATCH("/higress-import/keys/:id", a.resolveHigressImportKey)
	ad.POST("/higress-import/keys/bulk", a.resolveHigressImportBulk)
	ad.POST("/higress-import/retry", a.retryHigressImport)
	ad.POST("/higress-import/sync", a.syncHigressImport)
}

func failHigressImport(c *gin.Context, err error) {
	var ie *higressimport.InvalidError
	var se *higressimport.SourceError
	switch {
	case errors.As(err, &ie):
		c.AbortWithStatusJSON(http.StatusBadRequest, response.Response{Code: http.StatusBadRequest, Message: ie.Error(),
			Reason: ReasonHigressImportInvalid, Data: gin.H{"field": ie.Field}})
	case errors.As(err, &se):
		failReason(c, http.StatusBadGateway, ReasonHigressImportSource, se.Message)
	case errors.Is(err, higressimport.ErrBusy):
		failReason(c, http.StatusConflict, ReasonHigressImportBusy, "an extraction or a sync is already running")
	case errors.Is(err, higressimport.ErrNotConfigured):
		failReason(c, http.StatusConflict, ReasonHigressImportNotConfigured, "save the connection and the target team first")
	case errors.Is(err, higressimport.ErrNotFound):
		failReason(c, http.StatusNotFound, ReasonNotFound, "staged key not found")
	default:
		fail(c, err, nil)
	}
}

func (a *API) getHigressImport(c *gin.Context) {
	v, err := a.d.HigressImport.View(c.Request.Context())
	if err != nil {
		failHigressImport(c, err)
		return
	}
	response.Success(c, v)
}

// higressImportConfigReq is the body of PUT /admin/higress-import and of the
// connection test. password absent keeps the stored one.
type higressImportConfigReq struct {
	Host        string            `json:"host"`
	Port        int               `json:"port"`
	Username    string            `json:"username"`
	Password    *string           `json:"password"`
	Database    string            `json:"database"`
	Query       string            `json:"query"`
	TeamID      int64             `json:"team_id"`
	GroupID     int64             `json:"group_id"`
	EmailDomain string            `json:"email_domain"`
	ModelMap    map[string]string `json:"model_map"`
}

func (r higressImportConfigReq) input() higressimport.ConfigInput {
	return higressimport.ConfigInput{Host: r.Host, Port: r.Port, Username: r.Username, Password: r.Password, Database: r.Database,
		Query: r.Query, TeamID: r.TeamID, GroupID: r.GroupID, EmailDomain: r.EmailDomain, ModelMap: r.ModelMap}
}

// putHigressImport serves PUT /admin/higress-import. The audit row comes from
// upstream's audit middleware, whose body redaction drops the password.
func (a *API) putHigressImport(c *gin.Context) {
	var req higressImportConfigReq
	if !bindJSON(c, &req) {
		return
	}
	middleware.SetAuditAction(c, AuditActionHigressImportConfig)
	v, err := a.d.HigressImport.SetConfig(c.Request.Context(), req.input())
	if err != nil {
		failHigressImport(c, err)
		return
	}
	subject, _ := middleware.GetAuthSubjectFromContext(c)
	slog.Info("gatex: higress import settings updated", "audit", true, "action", AuditActionHigressImportConfig,
		"actor_user_id", subject.UserID, "host", v.Host, "port", v.Port, "database", v.Database, "team_id", v.TeamID,
		"group_id", v.GroupID, "password_changed", req.Password != nil, "request_id", requestID(c))
	response.Success(c, v)
}

// testHigressImport serves POST /admin/higress-import/test: it connects with
// what the form holds and runs the query for one row. Nothing is saved.
func (a *API) testHigressImport(c *gin.Context) {
	var req higressImportConfigReq
	if !bindJSON(c, &req) {
		return
	}
	if err := a.d.HigressImport.Test(c.Request.Context(), req.input()); err != nil {
		failHigressImport(c, err)
		return
	}
	response.Success(c, gin.H{"ok": true})
}

func (a *API) extractHigressImport(c *gin.Context) {
	middleware.SetAuditAction(c, AuditActionHigressImportExtract)
	res, err := a.d.HigressImport.Extract(c.Request.Context())
	if err != nil {
		failHigressImport(c, err)
		return
	}
	subject, _ := middleware.GetAuthSubjectFromContext(c)
	slog.Info("gatex: higress import extracted", "audit", true, "action", AuditActionHigressImportExtract,
		"actor_user_id", subject.UserID, "rows", res.Rows, "keys", res.Keys, "new", res.New, "refreshed", res.Refreshed,
		"kept", res.Kept, "request_id", requestID(c))
	response.Success(c, res)
}

func (a *API) listHigressImportKeys(c *gin.Context) {
	pg, ok := parsePage(c)
	if !ok {
		return
	}
	p := pg.store()
	rows, total, err := a.d.HigressImport.List(c.Request.Context(), higressimport.ListFilter{
		Status: c.Query("status"), Issue: c.Query("issue"), Query: strings.TrimSpace(c.Query("q")), Limit: p.Limit, Offset: p.Offset})
	if err != nil {
		failHigressImport(c, err)
		return
	}
	response.Paginated(c, rows, int64(total), pg.Page, pg.Size)
}

type higressImportResolveReq struct {
	Status      string   `json:"status" binding:"required"`
	KeyName     string   `json:"key_name"`
	Email       string   `json:"email"`
	DisplayName string   `json:"display_name"`
	Models      []string `json:"models"`
	Decision    string   `json:"decision"`
}

func (a *API) resolveHigressImportKey(c *gin.Context) {
	id, ok := pathID(c, "id")
	if !ok {
		return
	}
	var req higressImportResolveReq
	if !bindJSON(c, &req) {
		return
	}
	middleware.SetAuditAction(c, AuditActionHigressImportResolve)
	row, err := a.d.HigressImport.Resolve(c.Request.Context(), id, higressimport.Decision{Status: req.Status, KeyName: req.KeyName,
		Email: req.Email, DisplayName: req.DisplayName, Models: req.Models, Note: req.Decision})
	if err != nil {
		failHigressImport(c, err)
		return
	}
	response.Success(c, row)
}

type higressImportBulkReq struct {
	Issue    string `json:"issue" binding:"required"`
	Status   string `json:"status" binding:"required"`
	Decision string `json:"decision"`
}

// resolveHigressImportBulk serves POST /admin/higress-import/keys/bulk: one
// decision for every key on hold with the issue.
func (a *API) resolveHigressImportBulk(c *gin.Context) {
	var req higressImportBulkReq
	if !bindJSON(c, &req) {
		return
	}
	middleware.SetAuditAction(c, AuditActionHigressImportResolve)
	n, err := a.d.HigressImport.ResolveBulk(c.Request.Context(), req.Issue, req.Status, req.Decision)
	if err != nil {
		failHigressImport(c, err)
		return
	}
	subject, _ := middleware.GetAuthSubjectFromContext(c)
	slog.Info("gatex: higress import keys decided in bulk", "audit", true, "action", AuditActionHigressImportResolve,
		"actor_user_id", subject.UserID, "issue", req.Issue, "status", req.Status, "updated", n, "request_id", requestID(c))
	response.Success(c, gin.H{"updated": n})
}

func (a *API) retryHigressImport(c *gin.Context) {
	middleware.SetAuditAction(c, AuditActionHigressImportRetry)
	n, err := a.d.HigressImport.RetryFailed(c.Request.Context())
	if err != nil {
		failHigressImport(c, err)
		return
	}
	response.Success(c, gin.H{"retried": n})
}

// syncHigressImport serves POST /admin/higress-import/sync: one round. The
// temporary passwords of the people it created are in the answer and nowhere
// else, so the answer must not be cached or logged.
func (a *API) syncHigressImport(c *gin.Context) {
	middleware.SetAuditAction(c, AuditActionHigressImportSync)
	s := scopeOf(c)
	var actorMember int64
	if s.Detail != nil {
		actorMember = s.Detail.ID
	}
	res, err := a.d.HigressImport.Sync(c.Request.Context(), s.Actor, actorMember)
	if err != nil {
		failHigressImport(c, err)
		return
	}
	subject, _ := middleware.GetAuthSubjectFromContext(c)
	slog.Info("gatex: higress import synced", "audit", true, "action", AuditActionHigressImportSync,
		"actor_user_id", subject.UserID, "people", res.People, "members_created", res.MembersCreated, "keys_created", res.KeysCreated,
		"keys_existing", res.KeysExisting, "keys_failed", res.KeysFailed, "grants", res.Grants, "remaining", res.Remaining,
		"request_id", requestID(c))
	c.Header("Cache-Control", "no-store")
	response.Success(c, res)
}
