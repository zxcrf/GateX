package httpapi

import (
	"errors"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/Wei-Shaw/sub2api/internal/gatex/aistack"
	"github.com/Wei-Shaw/sub2api/internal/gatex/sso"
	"github.com/Wei-Shaw/sub2api/internal/pkg/response"
)

// Reasons of the AIStack GPUStack source.
const (
	// ReasonAIStackOff: gatex.aistack.base_url or gatex.sso is not configured.
	ReasonAIStackOff = "GATEX_AISTACK_NOT_CONFIGURED"
	// ReasonAIStackRefused: AIStack refused GateX's ticket for this administrator.
	ReasonAIStackRefused = "GATEX_AISTACK_REFUSED"
	// ReasonAIStackUnavailable: AIStack could not be reached or failed.
	ReasonAIStackUnavailable = "GATEX_AISTACK_UNAVAILABLE"
	// ReasonAIStackNotReady: the deployment is not ready or has no route.
	ReasonAIStackNotReady = "GATEX_AISTACK_DEPLOYMENT_NOT_READY"
)

// registerAIStack mounts the GPUStack source on the /admin chain. The routes
// are always there, so the page can tell "not configured" from "not found".
func (a *API) registerAIStack(ad gin.IRouter) {
	g := ad.Group("/aistack/gpustack")
	g.GET("/connections", a.aistackConnections)
	g.GET("/deployments", a.aistackDeployments)
}

// aistackTicket signs a ticket for the caller, so AIStack sees the acting
// administrator. False: the answer was written.
func (a *API) aistackTicket(c *gin.Context) (string, bool) {
	if a.d.AIStack == nil || a.d.SSO == nil {
		failReason(c, http.StatusServiceUnavailable, ReasonAIStackOff, "AIStack is not configured")
		return "", false
	}
	sc := scopeOf(c)
	if !sc.Platform || sc.Detail == nil {
		failReason(c, http.StatusForbidden, ReasonForbidden, "only platform administrators can read AIStack")
		return "", false
	}
	token, _, err := a.d.SSO.Sign(ssoSubject(sc), time.Now())
	if err != nil {
		fail(c, err, nil)
		return "", false
	}
	return token, true
}

// ssoSubject is the ticket subject of the caller in the selected team.
func ssoSubject(sc Scope) sso.Subject {
	d := sc.Detail
	return sso.Subject{
		UserID: d.User.ID,
		Email:  d.User.Email,
		Name:   d.User.DisplayName,
		Role:   roleOf(sc),
		Team:   sso.Team{ID: d.Team.ID, Code: d.Team.Code, Name: d.Team.Name},
	}
}

// aistackFail maps a client error to a fixed answer.
func aistackFail(c *gin.Context, err error) {
	switch {
	case errors.Is(err, aistack.ErrRefused):
		failReason(c, http.StatusBadGateway, ReasonAIStackRefused, "AIStack refused the request")
	case errors.Is(err, aistack.ErrNotFound):
		failReason(c, http.StatusNotFound, ReasonNotFound, "no such GPUStack connection or deployment")
	case errors.Is(err, aistack.ErrNotReady):
		failReason(c, http.StatusConflict, ReasonAIStackNotReady, "the deployment is not ready to be called")
	default:
		failReason(c, http.StatusBadGateway, ReasonAIStackUnavailable, "AIStack is unavailable")
	}
}

func (a *API) aistackConnections(c *gin.Context) {
	token, ok := a.aistackTicket(c)
	if !ok {
		return
	}
	items, err := a.d.AIStack.Connections(c.Request.Context(), token)
	if err != nil {
		aistackFail(c, err)
		return
	}
	if items == nil {
		items = []aistack.Connection{}
	}
	response.Success(c, gin.H{"items": items})
}

func (a *API) aistackDeployments(c *gin.Context) {
	conn := strings.TrimSpace(c.Query("connection_id"))
	if conn == "" {
		failReason(c, http.StatusBadRequest, ReasonInvalidRequest, "connection_id is required")
		return
	}
	q := aistack.DeploymentQuery{ConnectionID: conn, Search: c.Query("search")}
	for _, p := range []struct {
		name string
		dst  *int
		max  int
	}{{"page", &q.Page, 10000}, {"page_size", &q.PageSize, 100}} {
		raw := c.Query(p.name)
		if raw == "" {
			continue
		}
		n, err := strconv.Atoi(raw)
		if err != nil || n < 1 || n > p.max {
			failReason(c, http.StatusBadRequest, ReasonInvalidRequest, "invalid "+p.name)
			return
		}
		*p.dst = n
	}
	token, ok := a.aistackTicket(c)
	if !ok {
		return
	}
	page, err := a.d.AIStack.Deployments(c.Request.Context(), token, q)
	if err != nil {
		aistackFail(c, err)
		return
	}
	response.Success(c, page)
}

// providerAIStackReq names a GPUStack deployment in AIStack as the source of
// a new provider: its gateway address and key are read on the server and
// never pass through the browser.
type providerAIStackReq struct {
	ConnectionID string `json:"connection_id" binding:"required"`
	ModelID      int64  `json:"model_id" binding:"required,min=1"`
}

// applyAIStackSource fills a create request from the deployment it names. The
// address and key always come from AIStack; a model list left empty becomes
// the deployment's call name. False: the answer was written.
func (a *API) applyAIStackSource(c *gin.Context, req *providerCreateReq) bool {
	src := req.AIStack
	token, ok := a.aistackTicket(c)
	if !ok {
		return false
	}
	t, err := a.d.AIStack.Target(c.Request.Context(), token, strings.TrimSpace(src.ConnectionID), src.ModelID)
	if err != nil {
		aistackFail(c, err)
		return false
	}
	req.BaseURL, req.APIKey = t.BaseURL, t.APIKey
	if req.Platform == "" {
		req.Platform = "openai"
	}
	if strings.TrimSpace(req.Name) == "" {
		req.Name = "GPUStack · " + t.Name
	}
	if len(req.Models) == 0 {
		req.Models = []providerModelReq{{Code: t.CallName, Upstream: t.CallName}}
	}
	return true
}
