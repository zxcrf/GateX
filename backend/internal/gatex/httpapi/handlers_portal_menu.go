package httpapi

import (
	"log/slog"

	"github.com/gin-gonic/gin"

	"github.com/Wei-Shaw/sub2api/internal/gatex/portalmenu"
	"github.com/Wei-Shaw/sub2api/internal/pkg/response"
	"github.com/Wei-Shaw/sub2api/internal/server/middleware"
)

const (
	AuditActionPortalMenuCreate = "gatex.portal_menu.create"
	AuditActionPortalMenuUpdate = "gatex.portal_menu.update"
	AuditActionPortalMenuDelete = "gatex.portal_menu.delete"
)

type portalMenuInput struct {
	ParentID    *int64            `json:"parent_id"`
	Key         string            `json:"key"`
	Labels      map[string]string `json:"labels"`
	Icon        string            `json:"icon"`
	Description string            `json:"description"`
	App         string            `json:"app"`
	Path        *string           `json:"path"`
	Roles       []string          `json:"roles"`
	PathFor     map[string]string `json:"path_for"`
	ActiveFor   []string          `json:"active_for"`
	Capability  string            `json:"capability"`
	SortOrder   int               `json:"sort_order"`
	Enabled     bool              `json:"enabled"`
}

func (r portalMenuInput) item() portalmenu.Item {
	return portalmenu.Item{ParentID: r.ParentID, Key: r.Key, Labels: r.Labels, Icon: r.Icon,
		Description: r.Description, App: r.App, Path: r.Path, Roles: r.Roles, PathFor: r.PathFor, ActiveFor: r.ActiveFor,
		Capability: r.Capability, SortOrder: r.SortOrder, Enabled: r.Enabled}
}

func (a *API) listPortalMenus(c *gin.Context) {
	items, err := a.d.PortalMenus.List(c.Request.Context())
	if err != nil {
		fail(c, err, nil)
		return
	}
	if items == nil {
		items = []portalmenu.Item{}
	}
	response.Success(c, struct {
		Items []portalmenu.Item `json:"items"`
	}{Items: items})
}

func (a *API) createPortalMenu(c *gin.Context) {
	var req portalMenuInput
	if !bindJSON(c, &req) {
		return
	}
	middleware.SetAuditAction(c, AuditActionPortalMenuCreate)
	item, err := a.d.PortalMenus.Create(c.Request.Context(), req.item())
	if err != nil {
		fail(c, err, nil)
		return
	}
	slog.Info("gatex: portal menu created", "audit", true, "action", AuditActionPortalMenuCreate,
		"menu_id", item.ID, "key", item.Key, "request_id", requestID(c))
	response.Success(c, item)
}

func (a *API) updatePortalMenu(c *gin.Context) {
	id, ok := pathID(c, "id")
	if !ok {
		return
	}
	var req portalMenuInput
	if !bindJSON(c, &req) {
		return
	}
	middleware.SetAuditAction(c, AuditActionPortalMenuUpdate)
	item, err := a.d.PortalMenus.Update(c.Request.Context(), id, req.item())
	if err != nil {
		fail(c, err, nil)
		return
	}
	slog.Info("gatex: portal menu updated", "audit", true, "action", AuditActionPortalMenuUpdate,
		"menu_id", item.ID, "key", item.Key, "request_id", requestID(c))
	response.Success(c, item)
}

func (a *API) deletePortalMenu(c *gin.Context) {
	id, ok := pathID(c, "id")
	if !ok {
		return
	}
	middleware.SetAuditAction(c, AuditActionPortalMenuDelete)
	if err := a.d.PortalMenus.Delete(c.Request.Context(), id); err != nil {
		fail(c, err, nil)
		return
	}
	slog.Info("gatex: portal menu deleted", "audit", true, "action", AuditActionPortalMenuDelete,
		"menu_id", id, "request_id", requestID(c))
	response.Success(c, gin.H{"deleted": true})
}
