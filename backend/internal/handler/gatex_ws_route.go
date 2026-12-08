package handler

import (
	"context"
	"fmt"

	"github.com/gin-gonic/gin"

	"github.com/Wei-Shaw/sub2api/internal/server/middleware"
	"github.com/Wei-Shaw/sub2api/internal/service"
)

// GateX: the public group's route check on an OpenAI Responses WebSocket
// session (the two marked hook lines in openai_gateway_handler.go call it).
// A composite session resolves its route once, from the first frame, and
// keeps it for the connection; the HTTP form of the check
// (middleware.GatexRefuseRoute in the composite route middleware) never sees
// it. The first frame's route is checked like an HTTP request's, and every
// later turn checks the session's route again against the caller's names of
// that moment, so a revoked grant or an alias moved away from a held model
// closes the session on its next turn.

// gatexWSRouteRefusal returns the close reason when route may not serve the
// caller (middleware.GatexResolvedAllowed), "" when it may or the group is
// not composite. A refusal is marked like an admission refusal.
func gatexWSRouteRefusal(c *gin.Context, apiKey *service.APIKey, model string, route service.CompositeRouteDecision) string {
	if apiKey == nil || apiKey.Group == nil || apiKey.Group.Platform != service.PlatformComposite || middleware.GatexResolvedAllowed(apiKey, route) {
		return ""
	}
	service.MarkOpsClientBusinessLimited(c, service.OpsClientBusinessLimitedReasonLocalModelConfiguration)
	middleware.MarkIngressRejected(c, middleware.IngressRejectModelNotAllowed)
	return fmt.Sprintf("Model %q is not available for this group", model)
}

// gatexWSSessionRoute is the route the first frame put into the session's
// context (service.WithCompositeRouteDecision); not matched when there is none.
func gatexWSSessionRoute(ctx context.Context) service.CompositeRouteDecision {
	platform, ok := service.ResolvedTargetPlatformFromContext(ctx)
	if !ok {
		return service.CompositeRouteDecision{}
	}
	d := service.CompositeRouteDecision{Matched: true, TargetPlatform: platform}
	d.Source, _ = service.CompositeRouteSourceFromContext(ctx)
	d.UpstreamModel, _ = service.ResolvedUpstreamModelFromContext(ctx)
	d.PublicModel, _ = service.RequestedPublicModelFromContext(ctx)
	return d
}
