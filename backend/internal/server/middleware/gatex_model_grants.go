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
	"slices"
	"strings"
	"sync/atomic"

	"github.com/gin-gonic/gin"

	"github.com/Wei-Shaw/sub2api/internal/gatex/autorouter"
	"github.com/Wei-Shaw/sub2api/internal/pkg/claude"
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
	// PublicNames returns the names open to everybody: the published codes
	// whose access is all and their aliases (what the model plaza shows an
	// anonymous visitor). ready=false while the snapshot is not loaded. The
	// slice is shared: callers must not modify it.
	PublicNames() (names []string, ready bool)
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

// GatexSubscriptionGroupName starts the name of every subscription plan's
// group (catalog.SubscriptionGroupName, SubscriptionGroupNameFor: the first
// plan's is exactly it): the same catalog, of upstream's subscription type
// (订阅). They are projected exactly like the public group.
const GatexSubscriptionGroupName = "gatex-public-sub"

// GatexSubscriptionGroupSource is implemented by a source that also knows
// the subscription plans' group ids (known=false while they could not be read
// yet, when the groups are recognised by their names).
type GatexSubscriptionGroupSource interface {
	SubscriptionGroups() (ids []int64, known bool)
}

// gatexIsPublicGroup reports whether g is one of the public groups (the
// public group or a subscription plan's): its id, or its name (fail closed
// while the id is unknown or out of date). src may be nil.
func gatexIsPublicGroup(src GatexModelGrantSource, g *service.Group) bool {
	if g == nil {
		return false
	}
	if g.Name == GatexPublicGroupName || strings.HasPrefix(g.Name, GatexSubscriptionGroupName) {
		return true
	}
	if src == nil {
		return false
	}
	id, name, known := src.PublicGroup()
	if known && id > 0 && g.ID == id {
		return true
	}
	if sub, ok := src.(GatexSubscriptionGroupSource); ok {
		if ids, known := sub.SubscriptionGroups(); known && slices.Contains(ids, g.ID) {
			return true
		}
	}

	return name != "" && g.Name == name
}

// GatexIsPublicGroup reports whether g is GateX's public group, by id (from
// the installed source) or by name.
func GatexIsPublicGroup(g *service.Group) bool {
	return gatexIsPublicGroup(loadGatexModelGrantSource(), g)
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
		if !ok || apiKey == nil || apiKey.Group == nil {
			inner(c)
			return
		}
		if !gatexIsPublicGroup(src, apiKey.Group) {
			// GATEX-HOOK: ordinary groups also hand pure auto* requests to the
			// auto router; the group allowlist would otherwise reject "auto"
			// before the router can pick a concrete model.
			if router := gatexAutoRouter.Load(); router != nil && router.Config().Mode != autorouter.ModeOff && autorouter.SupportedEndpoint(c.FullPath()) {
				models, done := gatexModelCheckCandidates(c)
				if !done {
					return
				}
				if gatexAutoRouterSkipsAllowlist(router, c, models) {
					c.Next()
					return
				}
			}
			inner(c)
			return
		}
		if gatexUnservedEndpoint(c) {
			service.MarkOpsClientBusinessLimited(c, service.OpsClientBusinessLimitedReasonLocalModelConfiguration)
			MarkIngressRejected(c, IngressRejectModelNotAllowed)
			groupModelAllowlistErrorWriter(c)(c, http.StatusNotFound, "Model is not available for this group")
			c.Abort()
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
		models, done := gatexModelCheckCandidates(c)
		if !done {
			return
		}
		// GATEX-HOOK: the auto router owns the request when every candidate is a
		// name of an enabled profile: "auto" is never in the allowlist, so
		// admission must hand it over instead of rejecting it.
		if gatexAutoRouterSkipsAllowlist(gatexAutoRouter.Load(), c, models) {
			c.Next()
			return
		}
		if blocked := gatexFirstBlockedExactModel(group.ModelAllowlist.Models, models); blocked != "" {
			service.MarkOpsClientBusinessLimited(c, service.OpsClientBusinessLimitedReasonLocalModelConfiguration)
			MarkIngressRejected(c, IngressRejectModelNotAllowed)
			groupModelAllowlistErrorWriter(c)(c, http.StatusNotFound, fmt.Sprintf("Model %q is not available for this group", blocked))
			c.Abort()
			return
		}
		inner(c)
	}
}

// gatexUnservedEndpoint reports the entries the public group does not serve,
// whatever the model: they would reach an account without the composite route
// check (GatexResolvedAllowed) that keeps a caller to its own codes.
//   - The routes forced to one platform (/antigravity/v1, /antigravity/v1beta):
//     upstream schedules them on that platform's accounts directly; GateX does
//     not serve the public group that way.
//   - Gemini explicit caching (/v1beta/cachedContents and its records): the
//     model is in the body of the create call, which no composite middleware
//     resolves; the records only exist through that call.
func gatexUnservedEndpoint(c *gin.Context) bool {
	return HasForcePlatform(c) || strings.HasPrefix(c.FullPath(), "/v1beta/cachedContents")
}

// gatexModelCheckCandidates collects every model value the request may bind to.
// done=false means the response was already written (body read failure).
func gatexModelCheckCandidates(c *gin.Context) (models []string, done bool) {
	if c == nil || c.Request == nil || isResponsesWebSocketRoute(c) {
		return nil, true
	}
	if model := groupModelAllowlistModelFromParams(c); model != "" {
		return []string{model}, true
	}
	switch c.Request.Method {
	case http.MethodPost, http.MethodPut, http.MethodPatch:
		candidates, read := groupModelAllowlistModelsFromBody(c)
		if !read {
			return nil, false
		}
		models = candidates
	}
	if len(models) == 0 {
		if model := strings.TrimSpace(c.Query("model")); model != "" {
			models = []string{model}
		}
	}
	return models, true
}

// gatexFirstBlockedExactModel returns the first candidate the strict allowlist
// rejects, or "" when all pass.
func gatexFirstBlockedExactModel(allowed, models []string) string {
	for _, candidate := range models {
		if !gatexExactAllowlistAllows(allowed, candidate) {
			return candidate
		}
	}
	return ""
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
	candidates := gatexExactAllowlistCandidates(model)
	for _, entry := range allowed {
		entry = strings.TrimSpace(entry)
		if entry == "" {
			continue
		}
		for _, cand := range candidates {
			if gatexExactPatternMatches(entry, cand) {
				return true
			}
		}
	}
	return false
}

func gatexExactAllowlistCandidates(model string) []string {
	candidates := make([]string, 0, 4)
	add := func(value string) {
		value = strings.TrimSpace(value)
		if value == "" {
			return
		}
		for _, existing := range candidates {
			if existing == value {
				return
			}
		}
		candidates = append(candidates, value)
	}

	add(model)
	trimmed := strings.TrimPrefix(model, "models/")
	add(trimmed)
	add(claude.NormalizeModelID(strings.TrimSuffix(model, "-thinking")))
	if trimmed != model {
		add(claude.NormalizeModelID(strings.TrimSuffix(trimmed, "-thinking")))
	}
	if norm := service.NormalizeOpenAICompatRequestedModel(model); norm != "" && norm != model {
		// Only accept OpenAI compat normalization when the requested model
		// preserves exact case of the normalized base model (never fold e.g. "GPT-5-high" -> "gpt-5").
		baseSource := trimmed
		if idx := strings.LastIndex(baseSource, "/"); idx >= 0 {
			baseSource = baseSource[idx+1:]
		}
		if strings.HasPrefix(baseSource, norm) {
			add(norm)
		}
	}
	return candidates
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

// GatexResolvedAllowed reports whether the composite route decision d may
// serve apiKey's caller. Admission (GatexModelGrants) reads the name the
// client wrote together with upstream's candidate forms of it (the Claude
// -thinking suffix, a reasoning-effort suffix, a models/ prefix), while the
// route that then serves the call is matched on the name alone. On the public
// group a call is therefore served only through an explicit route (the
// catalog writes one per published code and alias) whose target code is
// exactly one of the caller's own names right now: a name admitted as a
// variant of one code can never be rewritten to another code the caller does
// not hold, and an alias whose route still points at its old model (a
// reconcile not done yet, or failed) serves only the callers of that model.
// A decision of the fallbacks (account ownership, the model-name detector)
// or no decision is refused there; as is everything while the snapshot is not
// loaded. Other groups: always true.
func GatexResolvedAllowed(apiKey *service.APIKey, d service.CompositeRouteDecision) bool {
	if apiKey == nil || apiKey.Group == nil || !gatexIsPublicGroup(loadGatexModelGrantSource(), apiKey.Group) {
		return true
	}
	if !d.Matched || d.Source != service.CompositeRouteSourceExplicit {
		return false
	}
	code := strings.TrimSpace(d.UpstreamModel)
	return code != "" && slices.Contains(GatexProjectGroup(apiKey.Group, apiKey.UserID).ModelAllowlist.Models, code)
}

// GatexRefuseRoute answers a request on the public group whose route
// GatexResolvedAllowed refuses (the marked lines of the composite route
// middlewares in routes/gateway.go) the way admission refuses a model: 404
// with the protocol's error shape and the name the client wrote, so a refusal
// says nothing about which models exist. It reports whether it answered.
func GatexRefuseRoute(c *gin.Context, apiKey *service.APIKey, model string, d service.CompositeRouteDecision) bool {
	if GatexResolvedAllowed(apiKey, d) {
		return false
	}
	service.MarkOpsClientBusinessLimited(c, service.OpsClientBusinessLimitedReasonLocalModelConfiguration)
	MarkIngressRejected(c, IngressRejectModelNotAllowed)
	groupModelAllowlistErrorWriter(c)(c, http.StatusNotFound, fmt.Sprintf("Model %q is not available for this group", model))
	c.Abort()
	return true
}

// GatexPlazaGroups narrows the model plaza (GET /model-plaza; the one marked
// line in handler/model_plaza_handler.go) to what the caller may call. Upstream
// lists every priced name of a group's channels, so on the public group
// anybody who can see the group (an anonymous visitor too while the plaza does
// not require a login) would see the codes granted to some members only and
// their aliases (映射), with prices. The public group keeps only the names the
// caller may call, exactly as written: for a signed-in caller its projection
// (the published codes open to everybody and the codes the member holds, each
// with its aliases), for an anonymous one (userID 0) the names open to
// everybody. It is dropped without a source, while the public group id or the
// snapshot is not loaded, and when nothing is left (fail closed). Other groups
// are returned as they are. groups is not modified.
func GatexPlazaGroups(groups []service.PlazaGroup, userID int64) []service.PlazaGroup {
	src := loadGatexModelGrantSource()
	out := make([]service.PlazaGroup, 0, len(groups))
	for _, g := range groups {
		if !gatexIsPublicGroup(src, &service.Group{ID: g.ID, Name: g.Name}) {
			out = append(out, g)
			continue
		}
		allowed, ok := gatexCallerNames(src, userID)
		if !ok {
			continue
		}
		models := make([]service.PlazaModel, 0, len(g.Models))
		for _, m := range g.Models {
			if _, ok := allowed[m.Name]; ok {
				models = append(models, m)
			}
		}
		if len(models) == 0 {
			continue
		}
		g.Models = models
		out = append(out, g)
	}
	return out
}

// gatexCallerNames is the set of public-group names the caller may call,
// exactly as written: a signed-in user's projection, or (userID 0) the names
// open to everybody. ok=false without a source, while the public group id or
// the snapshot is not loaded: the caller shows nothing of the public group.
func gatexCallerNames(src GatexModelGrantSource, userID int64) (map[string]struct{}, bool) {
	if src == nil {
		return nil, false
	}
	if _, _, known := src.PublicGroup(); !known {
		return nil, false
	}
	var names []string
	var ready bool
	if userID > 0 {
		names, ready = src.Allowlist(userID)
	} else {
		names, ready = src.PublicNames()
	}
	if !ready {
		return nil, false
	}
	allowed := make(map[string]struct{}, len(names))
	for _, n := range names {
		allowed[n] = struct{}{}
	}
	return allowed, true
}

// GatexAvailableChannels narrows the 可用渠道 page (GET /api/v1/channels/
// available; the one marked line in handler/available_channel_handler.go) as
// GatexPlazaGroups narrows the plaza: upstream lists every priced name of a
// channel with its price, so a channel bound to the public group would show
// every signed-in user the codes granted to others and their aliases. Such a
// channel keeps only the names of the caller's projection, exactly as written;
// it is dropped without a source, while the public group id or the snapshot is
// not loaded, and when nothing is left (fail closed). Other channels are
// returned as they are. channels is not modified.
func GatexAvailableChannels(channels []service.AvailableChannel, userID int64) []service.AvailableChannel {
	src := loadGatexModelGrantSource()
	out := make([]service.AvailableChannel, 0, len(channels))
	for _, ch := range channels {
		public := false
		for _, g := range ch.Groups {
			if gatexIsPublicGroup(src, &service.Group{ID: g.ID, Name: g.Name}) {
				public = true
				break
			}
		}
		if !public {
			out = append(out, ch)
			continue
		}
		allowed, ok := gatexCallerNames(src, userID)
		if !ok || userID <= 0 {
			continue
		}
		models := make([]service.SupportedModel, 0, len(ch.SupportedModels))
		for _, m := range ch.SupportedModels {
			if _, ok := allowed[m.Name]; ok {
				models = append(models, m)
			}
		}
		if len(models) == 0 {
			continue
		}
		ch.SupportedModels = models
		out = append(out, ch)
	}
	return out
}
