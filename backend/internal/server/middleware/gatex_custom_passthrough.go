package middleware

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"sync"
	"sync/atomic"

	"github.com/Wei-Shaw/sub2api/internal/pkg/logger"
	"github.com/Wei-Shaw/sub2api/internal/pkg/pagination"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
	"go.uber.org/zap"
)

// GateX fixed-path passthrough (routes/gatex_custom_passthrough.go): private-
// protocol small models served at their own upstream paths (/gc_tele/asr,
// /qwen3/v1/rerank, ...), listed in the configuration. Callers keep their
// requests as they are: a valid GateX key is used when present, any other
// caller is let through on the configured bookkeeping key.

var gatexFixedPassthrough struct {
	sync.RWMutex
	paths map[string]struct{}
}

// SetGatexFixedPassthroughPaths records the route templates registered as
// fixed-path passthrough (called once at route registration; nil clears).
func SetGatexFixedPassthroughPaths(paths []string) {
	set := make(map[string]struct{}, len(paths))
	for _, p := range paths {
		set[p] = struct{}{}
	}
	gatexFixedPassthrough.Lock()
	gatexFixedPassthrough.paths = set
	gatexFixedPassthrough.Unlock()
}

// IsGatexFixedPassthroughPath reports whether a route template (gin's
// FullPath) is a fixed-path passthrough route. The request log stores no body
// for them.
func IsGatexFixedPassthroughPath(fullPath string) bool {
	if fullPath == "" {
		return false
	}
	gatexFixedPassthrough.RLock()
	defer gatexFixedPassthrough.RUnlock()
	_, ok := gatexFixedPassthrough.paths[fullPath]
	return ok
}

// isCustomPassthroughRoute reports a fixed-path passthrough call. Its calls are
// recorded at zero cost, so the API key middleware does not gate them on the
// caller's balance (the marked line in api_key_auth.go); every other key check
// (status, expiry, quota, IP rules, group, model grants) still does.
func isCustomPassthroughRoute(c *gin.Context) bool {
	return c != nil && IsGatexFixedPassthroughPath(c.FullPath())
}

// gatexCallerKeyHeaders are where the API key middleware reads a key from.
var gatexCallerKeyHeaders = []string{"Authorization", "x-api-key", "x-goog-api-key"}

// gatexCallerKey reads the caller's credential the way the API key middleware
// does: Authorization Bearer, then x-api-key, then x-goog-api-key.
func gatexCallerKey(c *gin.Context) string {
	if parts := strings.SplitN(c.GetHeader("Authorization"), " ", 2); len(parts) == 2 && strings.EqualFold(parts[0], "Bearer") {
		if k := strings.TrimSpace(parts[1]); k != "" {
			return k
		}
	}
	if k := strings.TrimSpace(c.GetHeader("x-api-key")); k != "" {
		return k
	}
	return strings.TrimSpace(c.GetHeader("x-goog-api-key"))
}

// GatexFixedPassthroughAccount is the system account keyless calls are
// recorded on (gatex/fixedpass, installed by the GateX module): its upstream
// user id and the public group id, created when missing.
type GatexFixedPassthroughAccount interface {
	Ensure(ctx context.Context) (userID, groupID int64, err error)
}

var gatexFixedPassthroughAccount atomic.Pointer[GatexFixedPassthroughAccount]

// SetGatexFixedPassthroughAccount installs the system account (nil removes it).
func SetGatexFixedPassthroughAccount(a GatexFixedPassthroughAccount) {
	if a == nil {
		gatexFixedPassthroughAccount.Store(nil)
		return
	}
	gatexFixedPassthroughAccount.Store(&a)
}

// gatexFixedFallbackCtxKey marks a call let through on the system key.
const gatexFixedFallbackCtxKey = "gatex_fixed_passthrough_fallback"

// IsGatexFixedPassthroughFallback reports a call let through on the system
// key (no GateX key of the caller's own).
func IsGatexFixedPassthroughFallback(c *gin.Context) bool {
	return c != nil && c.GetBool(gatexFixedFallbackCtxKey)
}

// gatexSystemKeyName names the system account's key.
const gatexSystemKeyName = "小模型固定入口"

// GatexKeyStore is upstream's API key service (*service.APIKeyService).
type GatexKeyStore interface {
	GetByKey(ctx context.Context, key string) (*service.APIKey, error)
	List(ctx context.Context, userID int64, params pagination.PaginationParams, filters service.APIKeyListFilters) ([]service.APIKey, *pagination.PaginationResult, error)
	Create(ctx context.Context, userID int64, req service.CreateAPIKeyRequest) (*service.APIKey, error)
}

// gatexSystemKey caches the system account's key.
type gatexSystemKey struct {
	keys GatexKeyStore
	mu   sync.Mutex
	// key, userID, groupID: the last key handed out and whose it is.
	key             string
	userID, groupID int64
}

// gatexSystemKeyUsable reports an active key of userID on groupID whose user
// may still use the group.
func gatexSystemKeyUsable(k *service.APIKey, userID, groupID int64) bool {
	return k != nil && k.UserID == userID && k.GroupID != nil && *k.GroupID == groupID &&
		k.Status == service.StatusAPIKeyActive && (k.User == nil || slices.Contains(k.User.AllowedGroups, groupID))
}

// get returns the system key: the cached one while it is still usable (one
// lookup through the auth cache), otherwise the account is ensured again and
// an active key of it on the public group found or created. A key deleted,
// disabled or moved in the console, or the group taken from the account, is
// put right on the next call.
func (s *gatexSystemKey) get(ctx context.Context) (string, error) {
	s.mu.Lock()
	key, userID, groupID := s.key, s.userID, s.groupID
	s.mu.Unlock()
	if key != "" {
		k, err := s.keys.GetByKey(ctx, key)
		if err == nil && gatexSystemKeyUsable(k, userID, groupID) {
			return key, nil
		}
		if err != nil && !errors.Is(err, service.ErrAPIKeyNotFound) {
			return "", err
		}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.key != key { // another request put it right meanwhile
		return s.key, nil
	}
	s.key = ""
	p := gatexFixedPassthroughAccount.Load()
	if p == nil {
		return "", errors.New("gatex fixed passthrough: no system account installed")
	}
	userID, groupID, err := (*p).Ensure(ctx)
	if err != nil {
		return "", err
	}
	usable := func(k *service.APIKey) bool {
		return k != nil && k.UserID == userID && k.GroupID != nil && *k.GroupID == groupID && k.Status == service.StatusAPIKeyActive
	}
	s.userID, s.groupID = userID, groupID
	list, _, err := s.keys.List(ctx, userID, pagination.PaginationParams{Page: 1, PageSize: 50},
		service.APIKeyListFilters{Status: service.StatusAPIKeyActive, GroupID: &groupID})
	if err != nil {
		return "", err
	}
	for i := range list {
		if usable(&list[i]) {
			s.key = list[i].Key
			return s.key, nil
		}
	}
	gid := groupID
	k, err := s.keys.Create(ctx, userID, service.CreateAPIKeyRequest{Name: gatexSystemKeyName, GroupID: &gid})
	if err != nil {
		return "", err
	}
	s.key = k.Key
	return s.key, nil
}

// GatexFixedPassthroughCaller decides whose call a fixed-path passthrough
// request is, before the API key middleware runs. A key that is a GateX key is
// left as it is (and judged by the usual rules, so a disabled or expired GateX
// key is refused, not let through). No key, or one GateX does not know (an old
// gateway's key, the upstream's own key), is replaced by the system account's
// key (created when missing): the call is let through and recorded on it, and
// is marked so that member model grants are not asked (the model only has to
// be published).
//
// The caller's credential headers are dropped when replaced; the upstream
// never receives the caller's credentials anyway (its account key, if any, is
// sent instead).
func GatexFixedPassthroughCaller(apiKeyService GatexKeyStore) gin.HandlerFunc {
	system := &gatexSystemKey{keys: apiKeyService}
	return func(c *gin.Context) {
		if key := gatexCallerKey(c); key != "" && apiKeyService != nil {
			_, err := apiKeyService.GetByKey(c.Request.Context(), key)
			if err == nil || !errors.Is(err, service.ErrAPIKeyNotFound) {
				// A GateX key, or the lookup failed: the API key middleware decides.
				c.Next()
				return
			}
		}
		if apiKeyService == nil {
			c.Next()
			return
		}
		key, err := system.get(c.Request.Context())
		if err != nil {
			logger.L().Warn("gatex.fixed_passthrough: system key unavailable", zap.Error(err))
			AbortWithError(c, http.StatusServiceUnavailable, "SERVICE_UNAVAILABLE", "service is not ready, retry shortly")
			return
		}
		for _, h := range gatexCallerKeyHeaders {
			c.Request.Header.Del(h)
		}
		c.Request.Header.Set("Authorization", "Bearer "+key)
		c.Set(gatexFixedFallbackCtxKey, true)
		c.Next()
	}
}

// GatexSkipForFallback runs next only for calls made with the caller's own
// GateX key: a call let through on the system key has no member whose model
// grants could be asked.
func GatexSkipForFallback(next gin.HandlerFunc) gin.HandlerFunc {
	return func(c *gin.Context) {
		if IsGatexFixedPassthroughFallback(c) {
			c.Next()
			return
		}
		next(c)
	}
}

// GatexRefuseFallbackRoute answers a call let through on the system key whose
// model has no explicit route to that very code (not published) the way
// admission refuses a model: 404 with the name. It reports whether it answered.
func GatexRefuseFallbackRoute(c *gin.Context, model string, d service.CompositeRouteDecision) bool {
	if d.Matched && d.Source == service.CompositeRouteSourceExplicit && strings.TrimSpace(d.UpstreamModel) == model {
		return false
	}
	service.MarkOpsClientBusinessLimited(c, service.OpsClientBusinessLimitedReasonLocalModelConfiguration)
	MarkIngressRejected(c, IngressRejectModelNotAllowed)
	groupModelAllowlistErrorWriter(c)(c, http.StatusNotFound, fmt.Sprintf("Model %q is not available for this group", model))
	c.Abort()
	return true
}
