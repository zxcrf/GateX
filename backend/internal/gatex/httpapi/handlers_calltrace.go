package httpapi

import (
	"log/slog"
	"net/http"
	"strings"

	"github.com/gin-gonic/gin"

	"github.com/Wei-Shaw/sub2api/internal/pkg/response"
	"github.com/Wei-Shaw/sub2api/internal/server/middleware"
)

// AuditActionCallTraceSettingsUpdate is the audit action of PUT /admin/call-trace/settings.
const AuditActionCallTraceSettingsUpdate = "gatex.call_trace.settings.update"

type callTraceSettingsInput struct {
	SamplingMode string `json:"sampling_mode" binding:"required"`
}

func (a *API) registerCallTrace(ad, mgr *gin.RouterGroup) {
	if a == nil || a.d.CallTrace == nil {
		return
	}
	if ad != nil {
		ad.GET("/call-traces/:request_id", a.adminCallTrace)
		ad.GET("/call-trace/settings", a.getCallTraceSettings)
		ad.PUT("/call-trace/settings", a.putCallTraceSettings)
	}
	if mgr != nil {
		mgr.GET("/call-traces/:request_id", a.teamCallTrace)
	}
}

func callTraceRequestIDParam(c *gin.Context) (string, bool) {
	id := strings.TrimPrefix(strings.TrimSpace(c.Param("request_id")), "client:")
	if id == "" {
		failReason(c, http.StatusBadRequest, ReasonInvalidRequest, "request_id is required")
		return "", false
	}
	return id, true
}

// adminCallTrace serves GET /admin/call-traces/:request_id (full unredacted view).
func (a *API) adminCallTrace(c *gin.Context) {
	reqID, ok := callTraceRequestIDParam(c)
	if !ok {
		return
	}
	view, err := a.d.CallTrace.GetForPlatform(c.Request.Context(), reqID)
	if err != nil {
		fail(c, err, nil)
		return
	}
	response.Success(c, view)
}

// teamCallTrace serves GET /team/call-traces/:request_id (team-scoped, backend-redacted).
func (a *API) teamCallTrace(c *gin.Context) {
	reqID, ok := callTraceRequestIDParam(c)
	if !ok {
		return
	}
	sc := scopeOf(c)
	scopePath := sc.Actor.Scope()
	if scopePath == "" && sc.Detail != nil {
		scopePath = sc.Detail.Team.Path
	}
	view, err := a.d.CallTrace.GetForTeam(c.Request.Context(), reqID, scopePath)
	if err != nil {
		fail(c, err, nil)
		return
	}
	response.Success(c, view)
}

// getCallTraceSettings serves GET /admin/call-trace/settings.
func (a *API) getCallTraceSettings(c *gin.Context) {
	view, err := a.d.CallTrace.GetSettings(c.Request.Context())
	if err != nil {
		fail(c, err, nil)
		return
	}
	response.Success(c, view)
}

// putCallTraceSettings serves PUT /admin/call-trace/settings.
func (a *API) putCallTraceSettings(c *gin.Context) {
	var in callTraceSettingsInput
	if !bindJSON(c, &in) {
		return
	}
	middleware.SetAuditAction(c, AuditActionCallTraceSettingsUpdate)
	view, err := a.d.CallTrace.SetSamplingMode(c.Request.Context(), in.SamplingMode)
	if err != nil {
		fail(c, err, nil)
		return
	}
	subject, _ := middleware.GetAuthSubjectFromContext(c)
	slog.Info("gatex: call trace sampling mode updated", "audit", true, "action", AuditActionCallTraceSettingsUpdate,
		"actor_user_id", subject.UserID, "sampling_mode", view.SamplingMode, "request_id", requestID(c))
	response.Success(c, view)
}
