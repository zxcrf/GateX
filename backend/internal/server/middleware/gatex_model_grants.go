package middleware

// GateX member-level model grants (GateX-owned file; docs/gatex/models-catalog-design.md
// §1 A′ and §5a). The one marked line in routes/gateway.go wraps upstream's
// group allowlist with GatexModelGrants; the one in the OpenAI WebSocket
// handler re-projects the allowlist on every turn (GatexProjectGroup).
//
// For a key on the GateX public group, the request's APIKey is replaced in the
// gin keys by a shallow copy whose Group copy carries the caller's own
// allowlist: every published code open to everybody plus the codes the member
// was granted. Every allowlist reader (admission, the WebSocket first frame and
// later turns, the model listings) reads the APIKey from the gin keys and so
// sees the projection. The request context group (ctxkey.Group: scheduling,
// pricing) keeps the original object; none of those readers looks at the
// allowlist. The cached APIKey and Group are shared by the auth cache and are
// never written.
//
// Keys on any other group pass through untouched.

import (
	"fmt"
	"net/http"
	"strings"
	"sync/atomic"

	"github.com/gin-gonic/gin"

	"github.com/Wei-Shaw/sub2api/internal/pkg/httputil"
	"github.com/Wei-Shaw/sub2api/internal/pkg/requestmodel"
	"github.com/Wei-Shaw/sub2api/internal/service"
)

// GatexModelGrantSource answers the projection. The GateX module installs it.
type GatexModelGrantSource interface {
	// PublicGroup reports the public group: its id (0 while none exists) and,
	// while the id could not be read yet, known=false with name the group name
	// the public group is created under.
	PublicGroup() (id int64, name string, known bool)
	// Allowlist returns the codes the upstream user may call through the
	// public group. ready=false while the snapshot is not loaded. The slice
	// is shared: callers must not modify it.
	Allowlist(userID int64) (codes []string, ready bool)
}

var gatexModelGrantSource atomic.Pointer[GatexModelGrantSource]

// SetGatexModelGrantSource installs the projection source (nil removes it).
// It is read on every request, so it may be set after the routes are built.
func SetGatexModelGrantSource(src GatexModelGrantSource) {
	if src == nil {
		gatexModelGrantSource.Store(nil)
		return
	}
	gatexModelGrantSource.Store(&src)
}

// GatexModelGrantSourceInstalled reports whether a source is installed.
func GatexModelGrantSourceInstalled() bool { return gatexModelGrantSource.Load() != nil }

func loadGatexModelGrantSource() GatexModelGrantSource {
	if p := gatexModelGrantSource.Load(); p != nil {
		return *p
	}
	return nil
}

// GatexPublicGroupName is the name the public group is created under
// (catalog.PublicGroupName; a test keeps the two equal). The name is a second
// way to recognise the group, next to its id: a stale or unreadable id must
// never turn the public group into an unprojected one.
const GatexPublicGroupName = "gatex-public"

// gatexIsPublicGroup reports whether g is the public group: its id, or its
// name (fail closed while the id is unknown or out of date). src may be nil.
func gatexIsPublicGroup(src GatexModelGrantSource, g *service.Group) bool {
	if g == nil {
		return false
	}
	if g.Name == GatexPublicGroupName {
		return true
	}
	if src == nil {
		return false
	}
	id, name, known := src.PublicGroup()
	if known && id > 0 && g.ID == id {
		return true
	}
	return name != "" && g.Name == name
}

// gatexProjectGroup returns a copy of g whose allowlist is the user's, and
// whether the snapshot was ready (not ready: an enabled, empty allowlist).
func gatexProjectGroup(src GatexModelGrantSource, g *service.Group, userID int64) (*service.Group, bool) {
	codes, ready := src.Allowlist(userID)
	cp := *g
	cp.ModelAllowlist = service.GroupModelAllowlist{Enabled: true, Models: codes}
	if cp.ModelAllowlist.Models == nil {
		cp.ModelAllowlist.Models = []string{}
	}
	return &cp, ready
}

// attachGatexRequestQoSContext seeds shared slot state (APIKeyID, resolved
// PolicyID, IsVIP) and extracts the requested public model into ctx for all
// requests before allowlist / composite rewrites run.
func attachGatexRequestQoSContext(c *gin.Context, apiKey *service.APIKey) {
	if c == nil || c.Request == nil || apiKey == nil {
		return
	}
	ctx, state := service.EnsureGatexSlotState(c.Request.Context())
	state.SetAPIKeyID(apiKey.ID)
	if admitter := service.LoadGatexQoSAdmitter(); admitter != nil {
		eff := admitter.ResolveContext(apiKey.UserID, apiKey.ID)
		if eff.PolicyID > 0 {
			state.SetPolicyID(eff.PolicyID)
		}
		if eff.IsVIP {
			state.SetVIP(true)
		}
	}
	if model := extractGatexRequestModelHint(c); model != "" {
		ctx = service.WithGatexRequestedModel(ctx, model)
	}
	c.Request = c.Request.WithContext(ctx)
}

func extractGatexRequestModelHint(c *gin.Context) string {
	if c == nil || c.Request == nil || isResponsesWebSocketRoute(c) {
		return ""
	}
	if model := groupModelAllowlistModelFromParams(c); model != "" {
		return model
	}
	if model := strings.TrimSpace(c.Query("model")); model != "" {
		return model
	}
	switch c.Request.Method {
	case http.MethodPost, http.MethodPut, http.MethodPatch:
		ct := strings.ToLower(c.GetHeader("Content-Type"))
		if c.Request.Body != nil && (strings.Contains(ct, "json") || strings.Contains(ct, "multipart") || ct == "") {
			if body, err := httputil.ReadRequestBodyWithPrealloc(c.Request); err == nil {
				requestmodel.ResetRequestBody(c.Request, body)
				for _, cand := range requestmodel.FromBodyCandidates(c.FullPath(), c.GetHeader("Content-Type"), body) {
					if m := strings.TrimSpace(cand); m != "" {
						return m
					}
				}
			}
		}
	}
	return ""
}

// GatexModelGrants returns inner wrapped by the projection. Without an
// installed source every request goes straight to inner.
func GatexModelGrants(inner gin.HandlerFunc) gin.HandlerFunc {
	return func(c *gin.Context) {
		src := loadGatexModelGrantSource()
		apiKey, ok := GetAPIKeyFromContext(c)
		if ok && apiKey != nil {
			attachGatexRequestQoSContext(c, apiKey)
		}
		if !ok || apiKey == nil || apiKey.Group == nil || !gatexIsPublicGroup(src, apiKey.Group) {
			inner(c)
			return
		}
		// The public group without a source (or with its id not read yet) is
		// refused, never passed through.
		if src == nil {
			groupModelAllowlistErrorWriter(c)(c, http.StatusServiceUnavailable, "model access is not loaded yet, retry shortly")
			c.Abort()
			return
		}
		if _, _, known := src.PublicGroup(); !known {
			groupModelAllowlistErrorWriter(c)(c, http.StatusServiceUnavailable, "model access is not loaded yet, retry shortly")
			c.Abort()
			return
		}
		group, ready := gatexProjectGroup(src, apiKey.Group, apiKey.UserID)
		if !ready {
			groupModelAllowlistErrorWriter(c)(c, http.StatusServiceUnavailable, "model access is not loaded yet, retry shortly")
			c.Abort()
			return
		}
		projected := *apiKey
		projected.Group = group
		c.Set(string(ContextKeyAPIKey), &projected)
		if blocked, handled := gatexCheckExactModelCase(c, group.ModelAllowlist.Models); handled {
			return
		} else if blocked != "" {
			service.MarkOpsClientBusinessLimited(c, service.OpsClientBusinessLimitedReasonLocalModelConfiguration)
			MarkIngressRejected(c, IngressRejectModelNotAllowed)
			groupModelAllowlistErrorWriter(c)(c, http.StatusNotFound, fmt.Sprintf("Model %q is not available for this group", blocked))
			c.Abort()
			return
		}
		inner(c)
	}
}

func gatexCheckExactModelCase(c *gin.Context, allowed []string) (blocked string, handled bool) {
	if c == nil || c.Request == nil || isResponsesWebSocketRoute(c) {
		return "", false
	}
	var models []string
	if model := groupModelAllowlistModelFromParams(c); model != "" {
		models = []string{model}
	} else {
		switch c.Request.Method {
		case http.MethodPost, http.MethodPut, http.MethodPatch:
			candidates, done := groupModelAllowlistModelsFromBody(c)
			if !done {
				return "", true
			}
			models = candidates
		}
		if len(models) == 0 {
			if model := strings.TrimSpace(c.Query("model")); model != "" {
				models = []string{model}
			}
		}
	}
	for _, candidate := range models {
		if !gatexExactAllowlistAllows(allowed, candidate) {
			return candidate, false
		}
	}
	return "", false
}

// GatexBlockedExactModelCandidate returns the first candidate rejected by strict
// case-sensitive allowlist matching when group is the GateX public group.
func GatexBlockedExactModelCandidate(group *service.Group, candidates []string) string {
	src := loadGatexModelGrantSource()
	if group == nil || !group.ModelAllowlistEnabled() || !gatexIsPublicGroup(src, group) {
		return ""
	}
	for _, candidate := range candidates {
		if !gatexExactAllowlistAllows(group.ModelAllowlist.Models, candidate) {
			return candidate
		}
	}
	return ""
}

func gatexExactAllowlistAllows(allowed []string, model string) bool {
	model = strings.TrimSpace(model)
	if model == "" {
		return true
	}
	trimmed := strings.TrimPrefix(model, "models/")
	for _, entry := range allowed {
		entry = strings.TrimSpace(entry)
		if entry == "" {
			continue
		}
		if gatexExactPatternMatches(entry, model) || (trimmed != model && gatexExactPatternMatches(entry, trimmed)) {
			return true
		}
	}
	return false
}

func gatexExactPatternMatches(pattern, model string) bool {
	parts := strings.Split(pattern, "*")
	if len(parts) == 1 {
		return pattern == model
	}
	if !strings.HasPrefix(model, parts[0]) {
		return false
	}
	model = model[len(parts[0]):]
	for _, part := range parts[1 : len(parts)-1] {
		index := strings.Index(model, part)
		if index < 0 {
			return false
		}
		model = model[index+len(part):]
	}
	return strings.HasSuffix(model, parts[len(parts)-1])
}

// GatexProjectGroup re-projects g for userID from the current snapshot (the
// OpenAI WebSocket handler calls it for every later turn, so a revoke applies
// on the next turn). Groups other than the public group are returned as they
// are; while the snapshot is not ready the allowlist is empty.
func GatexProjectGroup(g *service.Group, userID int64) *service.Group {
	src := loadGatexModelGrantSource()
	if g == nil || !gatexIsPublicGroup(src, g) {
		return g
	}
	if src == nil {
		cp := *g
		cp.ModelAllowlist = service.GroupModelAllowlist{Enabled: true, Models: []string{}}
		return &cp
	}
	if _, _, known := src.PublicGroup(); !known {
		cp := *g
		cp.ModelAllowlist = service.GroupModelAllowlist{Enabled: true, Models: []string{}}
		return &cp
	}
	out, _ := gatexProjectGroup(src, g, userID)
	return out
}
