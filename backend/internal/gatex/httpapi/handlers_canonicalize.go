package httpapi

import (
	"context"
	"log/slog"
	"net/http"

	"github.com/gin-gonic/gin"

	"github.com/Wei-Shaw/sub2api/internal/pkg/jsoncanon"
	"github.com/Wei-Shaw/sub2api/internal/pkg/response"
	"github.com/Wei-Shaw/sub2api/internal/server/middleware"
	"github.com/Wei-Shaw/sub2api/internal/service"
)

// AuditActionCanonicalizeUpdate is the audit action of saving the 对话重排 switch.
const AuditActionCanonicalizeUpdate = "gatex.canonicalize_tool_args.update"

// CanonicalizeSettings reads and writes the 对话重排 (Chat Completions tool
// argument JSON key-order canonicalization) switch (*service.SettingService).
type CanonicalizeSettings interface {
	GetCanonicalizeToolCallArgumentsSettings(ctx context.Context) (*service.CanonicalizeToolCallArgumentsSettings, error)
	SetCanonicalizeToolCallArgumentsSettings(ctx context.Context, settings *service.CanonicalizeToolCallArgumentsSettings) (*service.CanonicalizeToolCallArgumentsSettings, error)
}

type canonicalizeSettingsView struct {
	Mode      string  `json:"mode"`
	APIKeyIDs []int64 `json:"api_key_ids"`
}

type updateCanonicalizeSettingsRequest struct {
	Mode      string  `json:"mode"`
	APIKeyIDs []int64 `json:"api_key_ids"`
}

func toCanonicalizeSettingsView(s *service.CanonicalizeToolCallArgumentsSettings) canonicalizeSettingsView {
	ids := s.APIKeyIDs
	if ids == nil {
		ids = []int64{}
	}
	return canonicalizeSettingsView{Mode: string(s.Mode), APIKeyIDs: ids}
}

func (a *API) registerCanonicalize(ad *gin.RouterGroup) {
	if a == nil || a.d.CanonicalizeSettings == nil || ad == nil {
		return
	}
	ad.GET("/canonicalize-tool-args", a.getCanonicalizeSettings)
	ad.PUT("/canonicalize-tool-args", a.putCanonicalizeSettings)
}

// getCanonicalizeSettings serves GET /gatex/admin/canonicalize-tool-args.
func (a *API) getCanonicalizeSettings(c *gin.Context) {
	settings, err := a.d.CanonicalizeSettings.GetCanonicalizeToolCallArgumentsSettings(c.Request.Context())
	if err != nil {
		fail(c, err, nil)
		return
	}
	response.Success(c, toCanonicalizeSettingsView(settings))
}

// putCanonicalizeSettings serves PUT /gatex/admin/canonicalize-tool-args.
func (a *API) putCanonicalizeSettings(c *gin.Context) {
	var req updateCanonicalizeSettingsRequest
	if !bindJSON(c, &req) {
		return
	}
	mode, valid := jsoncanon.ParseMode(req.Mode)
	if !valid || mode == jsoncanon.ModeShadow {
		failReason(c, http.StatusBadRequest, ReasonInvalidRequest, "invalid mode: must be off, allowlist or all")
		return
	}
	middleware.SetAuditAction(c, AuditActionCanonicalizeUpdate)
	updated, err := a.d.CanonicalizeSettings.SetCanonicalizeToolCallArgumentsSettings(c.Request.Context(), &service.CanonicalizeToolCallArgumentsSettings{
		Mode:      mode,
		APIKeyIDs: req.APIKeyIDs,
	})
	if err != nil {
		failReason(c, http.StatusBadRequest, ReasonInvalidRequest, err.Error())
		return
	}
	subject, _ := middleware.GetAuthSubjectFromContext(c)
	slog.Info("gatex: canonicalize tool call arguments settings updated",
		"actor_user_id", subject.UserID,
		"mode", string(updated.Mode),
		"api_key_ids", updated.APIKeyIDs,
		"request_id", requestID(c),
	)
	response.Success(c, toCanonicalizeSettingsView(updated))
}
