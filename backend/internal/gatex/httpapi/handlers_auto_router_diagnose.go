package httpapi

import (
	"context"
	"encoding/json"

	"github.com/gin-gonic/gin"

	"github.com/Wei-Shaw/sub2api/internal/gatex/autorouter"
	"github.com/Wei-Shaw/sub2api/internal/pkg/response"
	"github.com/Wei-Shaw/sub2api/internal/server/middleware"
)

// DiagnoseService runs the deterministic 12-scenario diagnosis matrix.
type DiagnoseService interface {
	Diagnose(ctx context.Context, in autorouter.DiagnoseInput) (autorouter.DiagnoseResult, error)
}

// AuditActionAutoRouterDiagnose is the audit action of the diagnose endpoint.
const AuditActionAutoRouterDiagnose = "gatex.auto_router.diagnose"

// autoRouterDiagnose serves POST /admin/auto-router/diagnose: the fixed
// 12-scenario × 3-protocol matrix through the same stateless dry-run the
// console exposes, so a saved or drafted configuration can be reviewed before
// it is applied.
func (a *API) autoRouterDiagnose(c *gin.Context) {
	var in autorouter.DiagnoseInput
	dec := json.NewDecoder(c.Request.Body)
	dec.DisallowUnknownFields()
	if err := dec.Decode(&in); err != nil {
		bindFailed(c, err)
		return
	}
	middleware.SetAuditAction(c, AuditActionAutoRouterDiagnose)
	res, err := a.d.Diagnose.Diagnose(c.Request.Context(), in)
	if err != nil {
		failAutoRouterDryRun(c, err)
		return
	}
	response.Success(c, res)
}
