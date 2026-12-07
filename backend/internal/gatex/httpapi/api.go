// Package httpapi is the HTTP layer of the GateX team system: DTOs, the single
// service-error mapper, the scope middleware and the handlers. Handlers bind
// and validate a request, build the caller from the upstream identity and call
// exactly one service method; no business rule lives here.
package httpapi

import (
	"context"
	"errors"
	"sync/atomic"

	"github.com/gin-gonic/gin"

	"github.com/Wei-Shaw/sub2api/internal/gatex/authsvc"
	"github.com/Wei-Shaw/sub2api/internal/gatex/catalog"
	"github.com/Wei-Shaw/sub2api/internal/gatex/grants"
	"github.com/Wei-Shaw/sub2api/internal/gatex/providers"
	"github.com/Wei-Shaw/sub2api/internal/gatex/qos"
	"github.com/Wei-Shaw/sub2api/internal/gatex/ratelimit"
	"github.com/Wei-Shaw/sub2api/internal/gatex/reqlog"
	"github.com/Wei-Shaw/sub2api/internal/gatex/routing"
	"github.com/Wei-Shaw/sub2api/internal/gatex/teamsvc"
	"github.com/Wei-Shaw/sub2api/internal/gatex/usage"
	"github.com/Wei-Shaw/sub2api/internal/service"
)

// Prefix is the mount point of every GateX route.
const Prefix = "/api/v1/gatex"

// CaptchaInfo describes the configured CAPTCHA provider (Provider "" = none).
// Only public values (site keys) are ever exposed.
type CaptchaInfo struct {
	Provider string
	SiteKey  string
	Extra    map[string]string
}

// Captcha verifies the CAPTCHA proof of a login with upstream's verifier.
type Captcha interface {
	Info(ctx context.Context) CaptchaInfo
	Verify(ctx context.Context, proof service.CaptchaProof, clientIP string) error
}

// Deps are the collaborators of the API. Every field except AuditLog is required.
type Deps struct {
	Auth  *authsvc.Service
	Team  *teamsvc.Service
	Usage *usage.Service
	// RateLimits manages the rate-limit policies (admin routes).
	RateLimits *ratelimit.Service
	Store      ScopeStore
	Users      NativeUsers
	Captcha    Captcha
	// MathCaptcha is the built-in arithmetic login CAPTCHA. Optional: set (the
	// math mode), every login must carry a solved challenge and Captcha is not
	// asked for proofs; nil, login CAPTCHAs are Captcha's business.
	MathCaptcha MathCaptcha
	// Ready returns an error while the team system is unavailable.
	Ready func() error
	// Preflight lists the startup warnings (authsvc + teamsvc).
	Preflight func(ctx context.Context) []WarningDTO

	// Upstream middleware.
	JWTAuth    gin.HandlerFunc
	AdminAuth  gin.HandlerFunc
	AuditLog   gin.HandlerFunc // optional
	LoginLimit gin.HandlerFunc
	Heavy      gin.HandlerFunc
	// Global is the panel per-user limiter (/team and /admin); BackendModeGuard
	// is upstream's BackendModeUserGuard (/team, after JWT auth).
	Global           gin.HandlerFunc
	BackendModeGuard gin.HandlerFunc
	// AdminCompliance is upstream's AdminComplianceGuard (/admin).
	AdminCompliance gin.HandlerFunc

	// BodyLimit caps request bodies (default DefaultBodyLimit).
	BodyLimit int64

	// Audit writes the audit entry of a stored-body read into upstream's audit
	// log. Optional: without it only the structured log line is written.
	Audit AuditWriter
	// RequestLogStats returns the request-log counters; ok is false while the
	// feature is off. Optional.
	RequestLogStats func() (stats reqlog.Stats, ok bool)
	// RequestLogEnabled reports whether the request log runs (the retention
	// rounds with it). Optional: without it the request log counts as off.
	RequestLogEnabled func() bool
	// RequestLogRetention backs GET/PUT /admin/request-log/retention. Optional:
	// without it the routes are not mounted.
	RequestLogRetention reqlog.RetentionStore
	// SystemSettings backs GET/PATCH /admin/settings. Optional: without it the
	// routes are not mounted.
	SystemSettings SystemSettings
	// Catalog is the model catalog. Optional: without it the /admin/catalog
	// routes are not mounted.
	Catalog *catalog.Service
	// Providers onboards model providers. Optional: without it the
	// /admin/providers routes are not mounted.
	Providers *providers.Service
	// AccountLoad reads the accounts' current concurrency for the provider list.
	// Optional: without it the figure is 0.
	AccountLoad AccountLoad
	// Grants manages the member model grants. Optional: without it the
	// /team/model-grants routes are not mounted.
	Grants *grants.Service
	// Routing manages scheduling policy templates. Optional: without it the
	// /admin/routing-policies routes are not mounted.
	Routing *routing.Service
	// RoutingHealthDropped reports cumulative dropped routing health samples. Optional.
	RoutingHealthDropped func() int64
	// QoS manages scenario concurrency queues, VIPs, and per-model quotas.
	// Optional: without it the /admin/qos and /team/qos routes are not mounted.
	QoS *qos.Service
}

// API registers the GateX routes.
type API struct {
	d     Deps
	scope *ScopeResolver

	// Rate limit of the refused-body-read warning (handlers_reqlog.go).
	bodyRefusalAt      atomic.Int64
	bodyRefusalSkipped atomic.Int64
	// Body reads in progress per caller (handlers_reqlog.go).
	bodyReads bodyReadSlots

	// dash caches the platform dashboard answers (handlers_dashboard.go).
	dash dashboardCache
}

// New validates the dependencies.
func New(d Deps) (*API, error) {
	switch {
	case d.Auth == nil, d.Team == nil, d.Usage == nil, d.RateLimits == nil, d.Store == nil, d.Users == nil,
		d.Captcha == nil, d.Ready == nil, d.Preflight == nil,
		d.JWTAuth == nil, d.AdminAuth == nil, d.LoginLimit == nil, d.Heavy == nil,
		d.Global == nil, d.BackendModeGuard == nil, d.AdminCompliance == nil:
		return nil, errors.New("httpapi: missing dependency")
	}
	return &API{d: d, scope: &ScopeResolver{Store: d.Store, Users: d.Users, Platform: d.Auth}}, nil
}

// Register mounts /api/v1/gatex/{auth,team,admin} on r.
func (a *API) Register(r gin.IRouter) {
	root := r.Group(Prefix)
	root.Use(NoStore(), Gate(a.d.Ready), BodyLimit(a.d.BodyLimit))

	au := root.Group("/auth")
	au.POST("/login", a.d.LoginLimit, a.login)
	au.GET("/login-options", a.loginOptions)
	au.POST("/captcha", a.createCaptcha)
	authed := au.Group("", SessionAuth())
	authed.GET("/memberships", a.memberships)
	authed.POST("/select-team", a.selectTeam)
	authed.POST("/logout", a.logout)
	authed.POST("/change-password", a.changePassword)
	authed.GET("/me", a.me)
	authed.PATCH("/me", a.updateMe)

	// Same guards and order as upstream's user routes: JWT, backend mode, limiter.
	tm := root.Group("/team", a.d.JWTAuth, a.d.BackendModeGuard, a.d.Global)
	if a.d.AuditLog != nil {
		tm.Use(a.d.AuditLog)
	}
	tm.Use(a.scope.TeamScope())
	tm.GET("/context", a.context)
	// Open to every team identity, members included: who may read which body is
	// decided per record (usage.Service.RecordBody), not by role.
	tm.GET("/usage-records/:id/body", a.d.Heavy, a.usageRecordBody)
	tm.GET("/error-records/:id/body", a.d.Heavy, a.errorRecordBody)
	// The caller's own ledger: open to members too.
	tm.GET("/me/transfers", a.ownTransfers)
	// What GateX adds to the caller's own usage rows (upstream's GET /usage).
	tm.GET("/me/usage-extras", a.ownUsageExtras)
	mgr := tm.Group("", RequireTeamAdmin())
	mgr.GET("/teams", a.listTeams)
	mgr.POST("/teams", a.createTeam)
	mgr.GET("/teams/:id", a.getTeam)
	mgr.PATCH("/teams/:id", a.patchTeam)
	mgr.POST("/teams/:id/move", a.moveTeam)
	mgr.DELETE("/teams/:id", a.deleteTeam)
	mgr.GET("/teams/:id/members", a.listMembers)
	mgr.POST("/teams/:id/members", a.createMember)
	mgr.GET("/teams/:id/transfers", a.teamTransfers)
	mgr.GET("/teams/:id/balances", a.teamBalances)
	mgr.GET("/teams/:id/groups", a.getGroups)
	mgr.PUT("/teams/:id/groups", a.putGroups)
	mgr.GET("/teams/:id/usage", a.d.Heavy, a.teamUsage)
	mgr.GET("/teams/:id/usage/trend", a.d.Heavy, a.usageTrend)
	mgr.GET("/teams/:id/usage/models", a.d.Heavy, a.usageModels)
	mgr.GET("/teams/:id/usage-records", a.d.Heavy, a.usageRecords)
	mgr.GET("/usage-records/:id", a.usageRecord)
	mgr.GET("/teams/:id/counts", a.teamCounts)
	mgr.GET("/teams/:id/keys", a.teamKeys)
	mgr.PATCH("/keys/:id", a.patchKey)
	mgr.GET("/teams/:id/limits", a.teamLimits)
	mgr.GET("/members/:id/limits", a.memberLimits)
	mgr.PATCH("/members/:id/limits", a.patchMemberLimits)
	mgr.POST("/members/:id/limits/reset-quota", a.resetMemberQuota)
	mgr.GET("/members/:id", a.getMember)
	mgr.PATCH("/members/:id", a.patchMember)
	mgr.DELETE("/members/:id", a.removeMember)
	mgr.POST("/members/:id/force-logout", a.forceLogoutMember)
	mgr.GET("/members/:id/keys", a.memberKeys)
	mgr.POST("/members/:id/balance", a.memberBalance)
	mgr.GET("/members/:id/transfers", a.memberTransfers)
	a.registerGrants(mgr)

	ad := root.Group("/admin", a.d.AdminAuth, a.d.Global)
	if a.d.AuditLog != nil {
		ad.Use(a.d.AuditLog)
	}
	ad.Use(a.d.AdminCompliance)
	ad.Use(a.scope.AdminScope())
	ad.GET("/users", a.listUsers)
	ad.POST("/users", a.createUser)
	ad.PATCH("/users/:id", a.patchUser)
	ad.DELETE("/users/:id", a.deleteUser)
	ad.GET("/users/:id/memberships", a.userMemberships)
	ad.POST("/users/:id/reset-password", a.resetPassword)
	ad.POST("/users/:id/force-logout", a.forceLogoutUser)
	ad.POST("/members/:id/mint", a.mint)
	ad.POST("/members/:id/deduct", a.deduct)
	ad.POST("/members/:id/contain", a.contain)
	ad.POST("/members/:id/settle", a.settleMember)
	ad.GET("/native-users/resolve", a.resolveNativeUsers)
	ad.GET("/transfers", a.adminTransfers)
	ad.GET("/leftovers", a.leftovers)
	ad.POST("/reconcile", a.reconcile)
	ad.GET("/pending", a.pending)
	ad.POST("/pending/drain", a.drain)
	ad.GET("/preflight", a.preflight)
	ad.GET("/request-log/stats", a.requestLogStats)
	if a.d.RequestLogRetention != nil {
		ad.GET("/request-log/retention", a.getRequestLogRetention)
		ad.PUT("/request-log/retention", a.putRequestLogRetention)
	}
	if a.d.SystemSettings != nil {
		ad.GET("/settings", a.getSystemSettings)
		ad.PATCH("/settings", a.patchSystemSettings)
	}
	ad.GET("/usage-records", a.d.Heavy, a.adminUsageRecords)
	// Rate-limit policies and their bindings to members and API keys.
	ad.GET("/rate-policies", a.listRatePolicies)
	ad.POST("/rate-policies", a.createRatePolicy)
	ad.GET("/rate-policies/:id", a.getRatePolicy)
	ad.PUT("/rate-policies/:id", a.updateRatePolicy)
	ad.DELETE("/rate-policies/:id", a.deleteRatePolicy)
	ad.GET("/rate-bindings", a.listRateBindings)
	ad.PUT("/rate-bindings", a.putRateBinding)
	ad.DELETE("/rate-bindings/:id", a.deleteRateBinding)
	ad.GET("/rate-limits/effective", a.effectiveRateLimits)
	// Platform dashboard reads: percentile_cont over a range is heavy.
	ad.GET("/dashboard/latency-summary", a.d.Heavy, a.dashboardLatency)
	ad.GET("/dashboard/latency-trend", a.d.Heavy, a.dashboardLatencyTrend)
	ad.GET("/dashboard/models", a.d.Heavy, a.dashboardModels)
	ad.GET("/dashboard/model-providers", a.d.Heavy, a.modelProviders)
	ad.GET("/dashboard/model-providers/:account_id", a.d.Heavy, a.modelProviderDetail)
	ad.GET("/dashboard/active-members", a.d.Heavy, a.activeMembers)
	ad.GET("/dashboard/error-days", a.d.Heavy, a.errorDays)
	ad.GET("/dashboard/users-ranking", a.d.Heavy, a.dashboardUserRanking)
	a.registerCatalog(ad)
	a.registerProviders(ad)
	a.registerRouting(ad)
	a.registerQoS(ad, mgr)
}
