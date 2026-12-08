package httpapi

import (
	"context"
	"errors"
	"log/slog"
	"net/http"

	"github.com/gin-gonic/gin"

	"github.com/Wei-Shaw/sub2api/internal/gatex/logmirror"
	"github.com/Wei-Shaw/sub2api/internal/pkg/response"
	"github.com/Wei-Shaw/sub2api/internal/server/middleware"
)

// LogMirror is the runtime manager of the site log mirror (*logmirror.Mirror).
type LogMirror interface {
	View(ctx context.Context) (logmirror.View, error)
	Update(ctx context.Context, rt logmirror.Runtime) (logmirror.View, error)
	Reset(ctx context.Context) (logmirror.View, error)
	Test(ctx context.Context, urls []string) ([]logmirror.TestResult, error)
}

// Audit actions of the log mirror endpoints.
const (
	AuditActionLogMirrorUpdate = "gatex.log_mirror.update"
	AuditActionLogMirrorReset  = "gatex.log_mirror.reset"
	AuditActionLogMirrorTest   = "gatex.log_mirror.test"
)

// failLogMirror renders a refused setting as 400 GATEX_INVALID_REQUEST with
// its message; anything else through the common mapper.
func failLogMirror(c *gin.Context, err error) {
	var ie *logmirror.InvalidError
	if errors.As(err, &ie) {
		failReason(c, http.StatusBadRequest, ReasonInvalidRequest, ie.Message)
		return
	}
	if errors.Is(err, logmirror.ErrStoreUnavailable) {
		failReason(c, http.StatusServiceUnavailable, ReasonUnavailable, "the log mirror settings cannot be saved on this server")
		return
	}
	fail(c, err, nil)
}

// getLogMirror serves GET /admin/log-mirror. The status part is the state of
// the instance that answers.
func (a *API) getLogMirror(c *gin.Context) {
	view, err := a.d.LogMirror.View(c.Request.Context())
	if err != nil {
		failLogMirror(c, err)
		return
	}
	response.Success(c, view)
}

// logMirrorInput is PUT /admin/log-mirror. enabled and index_prefix are
// required here, timezone by the validation; an empty route_name_template
// means the group name.
type logMirrorInput struct {
	Enabled           *bool    `json:"enabled"`
	URLs              []string `json:"urls"`
	IndexPrefix       *string  `json:"index_prefix"`
	Timezone          string   `json:"timezone"`
	RouteNameTemplate string   `json:"route_name_template"`
}

// putLogMirror serves PUT /admin/log-mirror: it saves the runtime setting,
// applies it on this instance and returns the view; the other instances
// follow within logmirror.PollInterval.
func (a *API) putLogMirror(c *gin.Context) {
	var in logMirrorInput
	if !bindJSON(c, &in) {
		return
	}
	if in.Enabled == nil || in.IndexPrefix == nil {
		failReason(c, http.StatusBadRequest, ReasonInvalidRequest, "enabled and index_prefix are required")
		return
	}
	middleware.SetAuditAction(c, AuditActionLogMirrorUpdate)
	rt := logmirror.Runtime{Enabled: *in.Enabled, URLs: in.URLs, IndexPrefix: *in.IndexPrefix, Timezone: in.Timezone, RouteNameTemplate: in.RouteNameTemplate}
	view, err := a.d.LogMirror.Update(c.Request.Context(), rt)
	if err != nil {
		failLogMirror(c, err)
		return
	}
	subject, _ := middleware.GetAuthSubjectFromContext(c)
	slog.Info("gatex: log mirror settings updated", "audit", true, "action", AuditActionLogMirrorUpdate,
		"actor_user_id", subject.UserID, "enabled", view.Enabled, "urls", len(view.URLs), "index_prefix", view.IndexPrefix,
		"timezone", view.Timezone, "route_name_template", view.RouteNameTemplate, "request_id", requestID(c))
	response.Success(c, view)
}

// deleteLogMirror serves DELETE /admin/log-mirror: the runtime setting is
// removed and the deployment configuration applies again.
func (a *API) deleteLogMirror(c *gin.Context) {
	middleware.SetAuditAction(c, AuditActionLogMirrorReset)
	view, err := a.d.LogMirror.Reset(c.Request.Context())
	if err != nil {
		failLogMirror(c, err)
		return
	}
	subject, _ := middleware.GetAuthSubjectFromContext(c)
	slog.Info("gatex: log mirror settings reset to the deployment configuration", "audit", true, "action", AuditActionLogMirrorReset,
		"actor_user_id", subject.UserID, "enabled", view.Enabled, "request_id", requestID(c))
	response.Success(c, view)
}

type logMirrorTestInput struct {
	URLs []string `json:"urls"`
}

type logMirrorTestDTO struct {
	Results []logmirror.TestResult `json:"results"`
}

// testLogMirror serves POST /admin/log-mirror/test {urls}: every URL is asked
// for its Elasticsearch version. No body or an empty list: the deployment
// URLs (with the deployment credentials, which go to no other URL).
func (a *API) testLogMirror(c *gin.Context) {
	var in logMirrorTestInput
	if !bindOptionalJSON(c, &in) {
		return
	}
	middleware.SetAuditAction(c, AuditActionLogMirrorTest)
	results, err := a.d.LogMirror.Test(c.Request.Context(), in.URLs)
	if err != nil {
		failLogMirror(c, err)
		return
	}
	if results == nil {
		results = []logmirror.TestResult{}
	}
	response.Success(c, logMirrorTestDTO{Results: results})
}
