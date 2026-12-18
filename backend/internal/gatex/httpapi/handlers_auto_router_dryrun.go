package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"

	"github.com/gin-gonic/gin"

	"github.com/Wei-Shaw/sub2api/internal/gatex/autorouter"
	"github.com/Wei-Shaw/sub2api/internal/gatex/domain"
	"github.com/Wei-Shaw/sub2api/internal/pkg/response"
	"github.com/Wei-Shaw/sub2api/internal/server/middleware"
	"github.com/Wei-Shaw/sub2api/internal/service"
)

// DryRunService simulates an auto-router decision and lists the catalog models
// the console may put in a tier pool.
type DryRunService interface {
	DryRun(ctx context.Context, in autorouter.DryRunInput) (autorouter.DryRunResult, error)
	CatalogModels(ctx context.Context) ([]autorouter.CatalogModel, error)
}

// AuditActionAutoRouterDryRun is the audit action of the dry-run endpoint.
const AuditActionAutoRouterDryRun = "gatex.auto_router.dry_run"

// failAutoRouterDryRun renders an invalid dry-run input as 400, a missing group
// as 404 and an unavailable service as 503; anything else through the common
// mapper.
func failAutoRouterDryRun(c *gin.Context, err error) {
	var ie *autorouter.InvalidError
	if errors.As(err, &ie) {
		failReason(c, http.StatusBadRequest, ReasonInvalidRequest, ie.Field+": "+ie.Message)
		return
	}
	if errors.Is(err, domain.ErrNotFound) || errors.Is(err, service.ErrGroupNotFound) {
		failReason(c, http.StatusNotFound, ReasonNotFound, "not found")
		return
	}
	if errors.Is(err, autorouter.ErrDryRunUnavailable) {
		failReason(c, http.StatusServiceUnavailable, ReasonUnavailable, "the auto router dry-run is not available on this server")
		return
	}
	fail(c, err, nil)
}

// autoRouterDryRun serves POST /admin/auto-router/dry-run: a stateless
// simulation through the same router and candidate evaluator as the gateway.
// It reads and writes no session state, keeps a circuit breaker of its own and
// only ever asks the saved classifier address.
func (a *API) autoRouterDryRun(c *gin.Context) {
	var in autorouter.DryRunInput
	dec := json.NewDecoder(c.Request.Body)
	dec.DisallowUnknownFields()
	if err := dec.Decode(&in); err != nil {
		bindFailed(c, err)
		return
	}
	middleware.SetAuditAction(c, AuditActionAutoRouterDryRun)
	res, err := a.d.DryRun.DryRun(c.Request.Context(), in)
	if err != nil {
		failAutoRouterDryRun(c, err)
		return
	}
	response.Success(c, res)
}

// autoRouterCatalogModels serves GET /admin/auto-router/catalog-models: the
// published catalog models and aliases, with a static protocol heuristic that
// the console must label as a hint (the dry-run is the final word).
func (a *API) autoRouterCatalogModels(c *gin.Context) {
	models, err := a.d.DryRun.CatalogModels(c.Request.Context())
	if err != nil {
		failAutoRouterDryRun(c, err)
		return
	}
	if models == nil {
		models = []autorouter.CatalogModel{}
	}
	response.Success(c, gin.H{"models": models})
}
