package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"

	"github.com/gin-gonic/gin"

	"github.com/Wei-Shaw/sub2api/internal/gatex/tasktag"
	"github.com/Wei-Shaw/sub2api/internal/pkg/response"
	"github.com/Wei-Shaw/sub2api/internal/server/middleware"
)

// TaskTag is the runtime manager of task tagging (*tasktag.Settings): the
// declared application headers and the sampled classification (系统设置 ·
// 任务打标).
type TaskTag interface {
	View(ctx context.Context) tasktag.View
	Update(ctx context.Context, rt tasktag.Runtime) (tasktag.View, error)
	Reset(ctx context.Context) (tasktag.View, error)
	Current() tasktag.Effective
}

// Audit actions of the task tagging endpoints.
const (
	AuditActionTaskTagUpdate = "gatex.task_tag.update"
	AuditActionTaskTagReset  = "gatex.task_tag.reset"
)

// failTaskTag renders a refused setting as 400 GATEX_INVALID_REQUEST naming
// its field; anything else through the common mapper.
func failTaskTag(c *gin.Context, err error) {
	var ie *tasktag.InvalidError
	if errors.As(err, &ie) {
		failReason(c, http.StatusBadRequest, ReasonInvalidRequest, ie.Field+": "+ie.Message)
		return
	}
	if errors.Is(err, tasktag.ErrNoStore) {
		failReason(c, http.StatusServiceUnavailable, ReasonUnavailable, "the task tagging settings cannot be saved on this server")
		return
	}
	fail(c, err, nil)
}

// getTaskTag serves GET /admin/task-tag: every setting with the value that
// applies, its source (runtime_setting, deployment_config, default) and the
// deployment value; whether the deployment holds the classifier's key (never
// the key); and this instance's sample counters.
func (a *API) getTaskTag(c *gin.Context) {
	response.Success(c, a.d.TaskTag.View(c.Request.Context()))
}

// putTaskTag serves PUT /admin/task-tag: the runtime settings, every field
// optional (absent: the deployment value applies). It applies on this
// instance at once, on the others within tasktag.PollInterval. There is no
// key field: the classifier's credential is deployment configuration only.
func (a *API) putTaskTag(c *gin.Context) {
	var in tasktag.Runtime
	dec := json.NewDecoder(c.Request.Body)
	// An unknown field (a key, a misspelt setting) is refused, not dropped:
	// a PUT replaces every runtime setting.
	dec.DisallowUnknownFields()
	if err := dec.Decode(&in); err != nil {
		bindFailed(c, err)
		return
	}
	middleware.SetAuditAction(c, AuditActionTaskTagUpdate)
	view, err := a.d.TaskTag.Update(c.Request.Context(), in)
	if err != nil {
		failTaskTag(c, err)
		return
	}
	subject, _ := middleware.GetAuthSubjectFromContext(c)
	e := a.d.TaskTag.Current()
	slog.Info("gatex: task tagging settings updated", "audit", true, "action", AuditActionTaskTagUpdate,
		"actor_user_id", subject.UserID, "enabled", e.Enabled, "sample_rate", e.Sample.Rate,
		"sample_max_per_minute", e.Sample.MaxPerMinute, "llm_model", e.LLM.Model, "request_id", requestID(c))
	response.Success(c, view)
}

// deleteTaskTag serves DELETE /admin/task-tag: the runtime settings are
// removed and the deployment configuration applies again.
func (a *API) deleteTaskTag(c *gin.Context) {
	middleware.SetAuditAction(c, AuditActionTaskTagReset)
	view, err := a.d.TaskTag.Reset(c.Request.Context())
	if err != nil {
		failTaskTag(c, err)
		return
	}
	subject, _ := middleware.GetAuthSubjectFromContext(c)
	slog.Info("gatex: task tagging settings reset to the deployment configuration", "audit", true, "action", AuditActionTaskTagReset,
		"actor_user_id", subject.UserID, "request_id", requestID(c))
	response.Success(c, view)
}

// dashboardTaskApps answers the labelled calls of the window by application
// (usage.TaskApps), with the estimate of each application's classified
// samples once it has the minimum of them (tasktag sample.min_samples).
func (a *API) dashboardTaskApps(c *gin.Context) {
	start, end, loc, ok := dashboardRange(c)
	if !ok {
		return
	}
	f, ok := dashboardFilter(c)
	if !ok {
		return
	}
	minSamples := tasktag.DefaultSampleMinSamples
	if a.d.TaskTag != nil {
		minSamples = a.d.TaskTag.Current().Sample.MinSamples
	}
	a.dashboardServe(c, dashboardKey("task-apps", start, end, loc, f, minSamples), func(ctx context.Context) (any, error) {
		return a.d.Usage.TaskApps(ctx, start, end, f, minSamples)
	})
}
