package httpapi

import (
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/Wei-Shaw/sub2api/internal/gatex/autorouter"
	"github.com/Wei-Shaw/sub2api/internal/pkg/response"
	"github.com/Wei-Shaw/sub2api/internal/server/middleware"
)

// ShadowStats backs the shadow observation endpoints (cluster Redis or instance fallback).
type ShadowStats interface {
	Stats(profile string, limit int) autorouter.ShadowStats
	Reset(profile string) time.Time
}

// AuditActionAutoRouterShadowStatsReset is the audit action of the shadow
// observation reset endpoint.
const AuditActionAutoRouterShadowStatsReset = "gatex.auto_router.shadow_stats.reset"

// getAutoRouterShadowStats serves GET /admin/auto-router/shadow-stats: the
// shadow observation aggregate and recent samples.
func (a *API) getAutoRouterShadowStats(c *gin.Context) {
	profile := strings.TrimSpace(c.Query("profile"))
	limit := 20
	if raw, ok := c.GetQuery("limit"); ok {
		n, err := strconv.Atoi(strings.TrimSpace(raw))
		if err != nil {
			failReason(c, http.StatusBadRequest, ReasonInvalidRequest, "limit must be an integer")
			return
		}
		limit = n
	}
	if limit <= 0 {
		limit = 20
	}
	if limit > 100 {
		limit = 100
	}
	response.Success(c, a.d.ShadowStats.Stats(profile, limit))
}

// resetAutoRouterShadowStats serves POST /admin/auto-router/shadow-stats/reset:
// clear all samples (empty body / empty profile) or one profile's samples.
func (a *API) resetAutoRouterShadowStats(c *gin.Context) {
	var in struct {
		Profile string `json:"profile"`
	}
	if c.Request.Body != nil {
		dec := json.NewDecoder(c.Request.Body)
		dec.DisallowUnknownFields()
		if err := dec.Decode(&in); err != nil && !errors.Is(err, io.EOF) {
			bindFailed(c, err)
			return
		}
	}
	profile := strings.TrimSpace(in.Profile)
	middleware.SetAuditAction(c, AuditActionAutoRouterShadowStatsReset)
	resetAt := a.d.ShadowStats.Reset(profile)
	subject, _ := middleware.GetAuthSubjectFromContext(c)
	slog.Info("gatex: auto router shadow stats reset", "audit", true, "action", AuditActionAutoRouterShadowStatsReset,
		"actor_user_id", subject.UserID, "profile", profile, "request_id", requestID(c))
	response.Success(c, gin.H{"ok": true, "reset_at": resetAt.UTC().Format(time.RFC3339)})
}
