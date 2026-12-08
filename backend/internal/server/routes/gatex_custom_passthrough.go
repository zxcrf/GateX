package routes

import (
	"fmt"
	"net/http"
	"slices"
	"strings"

	"github.com/Wei-Shaw/sub2api/internal/handler"
	"github.com/Wei-Shaw/sub2api/internal/pkg/logger"
	"github.com/Wei-Shaw/sub2api/internal/server/middleware"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
	"github.com/spf13/viper"
	"go.uber.org/zap"
)

// gatexFixedPassthroughConfig is gatex.fixed_passthrough: private-protocol
// small models served at their own upstream paths, so callers change nothing
// but the address. Each path names a catalog model code; the upstream (its
// full service address, its key) is that model's provider account
// (openai_protocol passthrough), set in the console.
//
// The customer's paths are built in (gatexFixedPassthroughDefaultRoutes); a
// deployment only switches them on:
//
//	gatex:
//	  fixed_passthrough:
//	    enabled: true            # or GATEX_FIXED_PASSTHROUGH_ENABLED=true
//	    # routes: [...]          # optional: replaces the built-in list
type gatexFixedPassthroughConfig struct {
	Enabled bool
	Routes  []gatexFixedPassthroughRoute
}

type gatexFixedPassthroughRoute struct {
	Path  string `mapstructure:"path"`
	Model string `mapstructure:"model"`
}

const gatexFixedPassthroughKey = "gatex.fixed_passthrough"

// gatexFixedPassthroughDefaultRoutes are the customer's private small models
// (飞书表格「小模型汇总」, 16 models, read 2026-12-05, plus ocr-base64 added
// 2026-12-08): each served at its own upstream path under its catalog code.
var gatexFixedPassthroughDefaultRoutes = []gatexFixedPassthroughRoute{
	{Path: "/v1/asr", Model: "funasr-audio"},
	{Path: "/tuling/asr/v21/ist/async/process", Model: "asr-async-process"},
	{Path: "/tuling/asrc/v3/process", Model: "asr-process"},
	{Path: "/gc_tele/asr", Model: "whisper-asr"},
	{Path: "/gc_telegpt/imageOCR", Model: "pic-imageocr"},
	{Path: "/gc_telegpt/sn_mac", Model: "sn-mac"},
	{Path: "/gc_telecv/fiberDetailDet", Model: "pic-fiberdetaildet"},
	{Path: "/gc_telecv/port_status_detect", Model: "pic-portstatusdetect"},
	{Path: "/gc_telecv/opticalBoxDet", Model: "pic-opticalboxdet"},
	{Path: "/gc_telecv/fttrImgQuality", Model: "pic-fttrimgquality"},
	{Path: "/gc_telecv/fiberFullDet", Model: "pic-fiberfulldet"},
	{Path: "/gc_telecv/fiberBoxDet", Model: "pic-fiberboxdet"},
	{Path: "/apiaccess/textembedding/embeddings", Model: "pangu-s-text-embedding"},
	{Path: "/image_feature", Model: "pg-image-feature"},
	{Path: "/qwen3/v1/embeddings", Model: "qwen3-embedding-0.6b"},
	{Path: "/qwen3/v1/rerank", Model: "qwen3-reranker-0.6b"},
	{Path: "/ocr/ocr_base64", Model: "ocr-base64"},
}

// loadGatexFixedPassthroughConfig reads gatex.fixed_passthrough (enabled also
// from GATEX_FIXED_PASSTHROUGH_ENABLED). Without a routes list in the
// configuration file the built-in list is used.
func loadGatexFixedPassthroughConfig(v *viper.Viper) (gatexFixedPassthroughConfig, error) {
	c := gatexFixedPassthroughConfig{Routes: slices.Clone(gatexFixedPassthroughDefaultRoutes)}
	if v == nil {
		return c, c.validate()
	}
	c.Enabled = v.GetBool(gatexFixedPassthroughKey + ".enabled")
	if v.IsSet(gatexFixedPassthroughKey + ".routes") {
		c.Routes = nil
		if err := v.UnmarshalKey(gatexFixedPassthroughKey+".routes", &c.Routes); err != nil {
			return c, fmt.Errorf("%s.routes: %w", gatexFixedPassthroughKey, err)
		}
	}
	return c, c.validate()
}

// validate checks the routes: a static absolute path (no gin wildcard, query,
// fragment or dot segment), used once, and a model code.
func (c *gatexFixedPassthroughConfig) validate() error {
	seen := make(map[string]bool, len(c.Routes))
	for i := range c.Routes {
		r := &c.Routes[i]
		r.Path = strings.TrimSpace(r.Path)
		r.Model = strings.ToLower(strings.TrimSpace(r.Model))
		field := fmt.Sprintf("%s.routes[%d]", gatexFixedPassthroughKey, i)
		switch {
		case !strings.HasPrefix(r.Path, "/") || len(r.Path) < 2 || strings.ContainsAny(r.Path, ":*?# \t\\") ||
			strings.Contains(r.Path, "//") || strings.Contains(r.Path, "/./") || strings.Contains(r.Path, "/../") ||
			strings.HasSuffix(r.Path, "/.") || strings.HasSuffix(r.Path, "/.."):
			return fmt.Errorf("%s.path %q: a static absolute path", field, r.Path)
		case r.Model == "":
			return fmt.Errorf("%s.model: required (the catalog model code)", field)
		case seen[r.Path]:
			return fmt.Errorf("%s.path %q: listed twice", field, r.Path)
		}
		seen[r.Path] = true
	}
	return nil
}

// registerGatexCustomPassthrough mounts the fixed-path passthrough routes when
// gatex.fixed_passthrough.enabled is on. An invalid configuration, or a path
// that collides with an existing route, stops the process at start.
func registerGatexCustomPassthrough(r *gin.Engine, h *handler.Handlers, bodyLimit, clientRequestID, opsErrorLogger, endpointNorm, apiKeyAuth, groupModelAllowlist, requireGroup gin.HandlerFunc, apiKeyService *service.APIKeyService, compositeResolver *service.CompositeRouteResolver) {
	cfg, err := loadGatexFixedPassthroughConfig(viper.GetViper())
	if err != nil {
		panic(err)
	}
	registerGatexFixedPassthroughRoutes(r, h, cfg, bodyLimit, clientRequestID, opsErrorLogger, endpointNorm, apiKeyAuth, groupModelAllowlist, requireGroup, apiKeyService, compositeResolver)
}

// registerGatexFixedPassthroughRoutes registers ANY <path> for every route.
// The model is in the configuration, the body is forwarded unchanged to an
// account with the passthrough capability, and each call leaves one usage row
// at zero cost (no billing, no balance gate, no content audit; the request log
// keeps metadata only).
//
// The chain is the gateway's (body limit, request id with the GateX taps, ops
// error log, inbound endpoint, API key, group allowlist with the member model
// grants) minus the conflicting-field refusal: that one rewrites a BOM and
// refuses duplicate JSON keys, which would break forwarding a private body
// unchanged, and it guards nothing here (no model is read from the body).
func registerGatexFixedPassthroughRoutes(r *gin.Engine, h *handler.Handlers, cfg gatexFixedPassthroughConfig, bodyLimit, clientRequestID, opsErrorLogger, endpointNorm, apiKeyAuth, groupModelAllowlist, requireGroup gin.HandlerFunc, apiKeyService *service.APIKeyService, compositeResolver *service.CompositeRouteResolver) {
	if !cfg.Enabled {
		middleware.SetGatexFixedPassthroughPaths(nil)
		return
	}
	var keys middleware.GatexKeyStore
	if apiKeyService != nil {
		keys = apiKeyService
	}
	caller := middleware.GatexFixedPassthroughCaller(keys)
	grants := middleware.GatexSkipForFallback(groupModelAllowlist)
	composite := compositePassthroughTargetMiddleware(compositeResolver)
	paths := make([]string, 0, len(cfg.Routes))
	for _, route := range cfg.Routes {
		func() {
			defer func() {
				if rec := recover(); rec != nil {
					panic(fmt.Sprintf("%s: path %q cannot be registered: %v", gatexFixedPassthroughKey, route.Path, rec))
				}
			}()
			r.Any(route.Path, bodyLimit, clientRequestID, opsErrorLogger, endpointNorm,
				handler.GatexFixedPassthroughRoute(route.Path, route.Model), caller, apiKeyAuth,
				grants, composite, requireGroup, h.OpenAIGateway.CustomPassthrough)
		}()
		paths = append(paths, route.Path)
	}
	middleware.SetGatexFixedPassthroughPaths(paths)
	logger.L().Info("gatex.fixed_passthrough: enabled", zap.Int("routes", len(paths)))
}

// compositePassthroughTargetMiddleware resolves the composite route of a
// passthrough call from its configured model (the body is private protocol and
// carries no model the gateway reads). Without a matching route the handler
// refuses the call: passthrough models are never guessed by name. The public
// group serves explicit routes to the caller's own codes only (GatexRefuseRoute,
// as in the two upstream composite middlewares); a call let through on the
// system key has no member grants and is served through the explicit route of
// the configured code, i.e. a published model (GatexRefuseFallbackRoute).
func compositePassthroughTargetMiddleware(resolver *service.CompositeRouteResolver) gin.HandlerFunc {
	if resolver == nil {
		resolver = service.NewCompositeRouteResolver(nil)
	}
	return func(c *gin.Context) {
		apiKey, ok := middleware.GetAPIKeyFromContext(c)
		if ok && apiKey != nil && apiKey.Group != nil && apiKey.Group.Platform == service.PlatformComposite {
			if model := strings.TrimSpace(c.Param("model")); model != "" {
				decision, err := resolver.Resolve(c.Request.Context(), apiKey.Group.ID, model, service.CompositeRouteEndpointPassthrough)
				if err != nil {
					c.JSON(http.StatusInternalServerError, gin.H{"error": gin.H{"type": "server_error", "message": "Failed to resolve composite model route"}})
					c.Abort()
					return
				}
				if middleware.IsGatexFixedPassthroughFallback(c) {
					if middleware.GatexRefuseFallbackRoute(c, model, decision) {
						return
					}
				} else if middleware.GatexRefuseRoute(c, apiKey, model, decision) {
					return
				}
				if decision.Matched {
					c.Request = c.Request.WithContext(service.WithCompositeRouteDecision(c.Request.Context(), decision))
				}
			}
		}
		c.Next()
	}
}
