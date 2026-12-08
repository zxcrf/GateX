package middleware

import (
	"strings"

	"github.com/Wei-Shaw/sub2api/internal/pkg/httputil"
	"github.com/Wei-Shaw/sub2api/internal/service"

	"github.com/gin-gonic/gin"
	"github.com/tidwall/gjson"
)

// GatexCompositeModelUnreadable reports whether a call on a composite group
// (the public group gatex-public is one) carries no model its handler can read:
// an empty body, a body that is not JSON, or no non-blank string "model".
//
// A composite group learns its target platform from that model
// (compositeTargetPlatformMiddleware in routes/gateway.go), so such a call
// resolves no platform, and the platform gate of an OpenAI-only endpoint
// (/v1/embeddings, /v1/rerank) used to answer it 404 "… API is not supported
// for this platform". That is a misleading answer to a client error. The gate
// now lets exactly these calls through (the marked line of
// isOpenAIOnlyEndpointGatewayPlatform), and the handler answers 400
// ("Request body is empty", "Failed to parse request body", "model is
// required").
//
// The conditions are the handler's own first checks (OpenAIGatewayHandler.
// embeddingsLike, which serves Embeddings and Rerank), so a call let through
// here is rejected before anything is scheduled, billed or forwarded. A
// handler put behind the same gate must reject these bodies the same way,
// before anything else.
//
// It is false for any other group, for a call whose platform was resolved
// (a resolved call keeps the gate's answer), and when the body was not
// buffered by the composite middleware (nothing to inspect: the gate's
// answer stands).
func GatexCompositeModelUnreadable(c *gin.Context) bool {
	if c == nil || c.Request == nil {
		return false
	}
	apiKey, ok := GetAPIKeyFromContext(c)
	if !ok || apiKey == nil || apiKey.Group == nil || apiKey.Group.Platform != service.PlatformComposite {
		return false
	}
	if _, resolved := service.ResolvedTargetPlatformFromContext(c.Request.Context()); resolved {
		return false
	}
	pre, ok := c.Request.Body.(*httputil.PrereadBody)
	if !ok {
		return false
	}
	return gatexModelUnreadable(pre.Bytes())
}

// gatexModelUnreadable mirrors the body checks OpenAIGatewayHandler.
// embeddingsLike makes before it reads the model.
func gatexModelUnreadable(body []byte) bool {
	if len(body) == 0 || !gjson.ValidBytes(body) {
		return true
	}
	m := gjson.GetBytes(body, "model")
	return !m.Exists() || m.Type != gjson.String || strings.TrimSpace(m.String()) == ""
}
