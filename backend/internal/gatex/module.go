// Package gatex wires the GateX team system into the server process: it builds
// the services from the upstream ones, installs the token-issue guard, runs the
// startup sequence and the background projection drain, and mounts the HTTP
// API. See wire.go for the injection points.
package gatex

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"math/rand/v2"
	"net/url"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/redis/go-redis/v9"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/gatex/aistack"
	"github.com/Wei-Shaw/sub2api/internal/gatex/audit"
	"github.com/Wei-Shaw/sub2api/internal/gatex/authsvc"
	"github.com/Wei-Shaw/sub2api/internal/gatex/bootstrap"
	"github.com/Wei-Shaw/sub2api/internal/gatex/calltrace"
	"github.com/Wei-Shaw/sub2api/internal/gatex/catalog"
	"github.com/Wei-Shaw/sub2api/internal/gatex/domain"
	"github.com/Wei-Shaw/sub2api/internal/gatex/externalsync"
	"github.com/Wei-Shaw/sub2api/internal/gatex/grants"
	"github.com/Wei-Shaw/sub2api/internal/gatex/higressimport"
	"github.com/Wei-Shaw/sub2api/internal/gatex/httpapi"
	"github.com/Wei-Shaw/sub2api/internal/gatex/jobs"
	"github.com/Wei-Shaw/sub2api/internal/gatex/live"
	"github.com/Wei-Shaw/sub2api/internal/gatex/logincaptcha"
	"github.com/Wei-Shaw/sub2api/internal/gatex/logmirror"
	"github.com/Wei-Shaw/sub2api/internal/gatex/opsagent"
	"github.com/Wei-Shaw/sub2api/internal/gatex/pauseprobe"
	"github.com/Wei-Shaw/sub2api/internal/gatex/portalmenu"
	"github.com/Wei-Shaw/sub2api/internal/gatex/providers"
	"github.com/Wei-Shaw/sub2api/internal/gatex/qos"
	"github.com/Wei-Shaw/sub2api/internal/gatex/ratelimit"
	"github.com/Wei-Shaw/sub2api/internal/gatex/reqlog"
	"github.com/Wei-Shaw/sub2api/internal/gatex/routing"
	"github.com/Wei-Shaw/sub2api/internal/gatex/session"
	"github.com/Wei-Shaw/sub2api/internal/gatex/sharedsession"
	"github.com/Wei-Shaw/sub2api/internal/gatex/store"
	"github.com/Wei-Shaw/sub2api/internal/gatex/subplans"
	"github.com/Wei-Shaw/sub2api/internal/gatex/syssettings"
	"github.com/Wei-Shaw/sub2api/internal/gatex/tasktag"
	"github.com/Wei-Shaw/sub2api/internal/gatex/teamsvc"
	"github.com/Wei-Shaw/sub2api/internal/gatex/usage"
	"github.com/Wei-Shaw/sub2api/internal/gatex/usage/rollup"
	servermiddleware "github.com/Wei-Shaw/sub2api/internal/server/middleware"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/Wei-Shaw/sub2api/internal/util/logredact"
)

// minPoolConns is the smallest database pool teamsvc accepts.
const minPoolConns = 4

// Settings is the part of upstream's setting service used by the services.
type Settings interface {
	authsvc.Settings
	teamsvc.Settings
}

// ModuleDeps are the upstream collaborators of the module. In production they
// are the real upstream services (see ProvideModule); tests may substitute any
// of them.
type ModuleDeps struct {
	Config *config.Config
	DB     *sql.DB
	Redis  *redis.Client

	Users         service.UserRepository // must join the ctx transaction (Create / AdjustBalance)
	Admin         teamsvc.AdminUsers
	Auth          authsvc.AuthAPI // *service.AuthService; also the teamsvc session revoker
	Settings      Settings
	APIKeys       teamsvc.APIKeyLister
	AuthCache     teamsvc.AuthCacheInvalidator
	BillingCache  teamsvc.BalanceCacheInvalidator
	Totp          authsvc.Totp
	RefreshTokens authsvc.RefreshTokens
	Dashboard     usage.BatchStatsSource
	RedeemCodes   teamsvc.RedeemCodeWriter // optional
	// Quotas and QuotaCache: per-platform cost quota writes, as upstream's admin
	// handler makes them (service.UserPlatformQuotaRepository, service.BillingCache).
	Quotas     teamsvc.PlatformQuotaStore
	QuotaCache teamsvc.PlatformQuotaCache
	// Accounts reads upstream accounts for the model catalog (service.AdminService).
	// Optional: without it the catalog routes are not mounted.
	Accounts catalog.Accounts
	// CatalogUpstream writes the public gateway when a model is published
	// (catalog.UpstreamServices). Optional: without it publication answers 503.
	CatalogUpstream catalog.Upstream
	// PlanAdmin writes a subscription plan's quota and moves keys between
	// plans (service.AdminService). Optional: without it the plan routes are
	// not mounted.
	PlanAdmin subplans.Admin
	// Providers creates and edits upstream accounts for the 模型供应商 page
	// (service.AdminService). Optional: without it the provider routes are not
	// mounted.
	Providers providers.Accounts
	// ProviderRecoveryCleaner clears Redis/in-process caches after manual
	// provider recovery ("恢复调度"). Optional.
	ProviderRecoveryCleaner providers.RecoveryCacheCleaner
	// ModelFetcher reads the models an upstream offers for the provider form
	// (service.AccountTestService). Optional: without it that route answers 503.
	ModelFetcher providers.ModelFetcher
	// AccountLoad reads the accounts' current concurrency for the provider list
	// (service.ConcurrencyService). Optional.
	AccountLoad httpapi.AccountLoad
	// UserRPM reads a user's current-minute base RPM counter (read-only). Optional.
	UserRPM httpapi.UserRPMReader
	// The pause probe (pauseprobe): ProbeTester runs the connection test
	// (service.AccountTestService), ProbeClearer ends a disproved pause
	// (service.RateLimitService), ProbeAccounts loads the paused accounts
	// (service.AccountRepository). Optional: without all three it does not run.
	ProbeTester   pauseprobe.Tester
	ProbeClearer  pauseprobe.Clearer
	ProbeAccounts pauseprobe.Accounts

	Captcha httpapi.Captcha

	// SystemSettings is upstream's setting service for the 系统设置 page
	// (syssettings). Optional: nil leaves GET/PATCH /admin/settings unmounted.
	SystemSettings syssettings.Store

	// CanonicalizeSettings backs GET/PUT /admin/canonicalize-tool-args (对话重排开关). Optional.
	CanonicalizeSettings httpapi.CanonicalizeSettings

	// KeyImporter is upstream's API key service, for the platform admin's key
	// import (POST /admin/members/:id/keys). Optional: without it that route
	// answers 503.
	KeyImporter teamsvc.KeyImporter
	// KeyManager is upstream's API key service (*service.APIKeyService), used by
	// POST /api/v1/external-sync for lookup, in-place update, and deletion.
	KeyManager externalsync.APIKeyManager

	// Upstream middleware and limiters used by the routes.
	JWTAuth           gin.HandlerFunc
	AdminAuth         gin.HandlerFunc
	AuditLog          gin.HandlerFunc // optional
	LoginLimit        gin.HandlerFunc
	ExternalSyncLimit gin.HandlerFunc // optional rate limiter for POST /api/v1/external-sync
	Heavy             gin.HandlerFunc
	// Global, BackendModeGuard and AdminCompliance: see httpapi.Deps.
	Global           gin.HandlerFunc
	BackendModeGuard gin.HandlerFunc
	AdminCompliance  gin.HandlerFunc
}

// Options tune the startup sequence and the background loop. The zero value
// selects the defaults. Only LoginCaptcha, LoginCaptchaExpire, RequestLog, LogMirror
// and HigressImport come from configuration (see ProvideModule).
type Options struct {
	// StartupBudget bounds how long New waits for the startup drain and the
	// reconcile; the work then continues in the background (default 30s).
	StartupBudget time.Duration
	// DrainInterval is the nominal period of the background drain (default 20s,
	// jittered by +-20%).
	DrainInterval time.Duration
	// DrainBatch is the number of queued rows projected per pass (default 500).
	DrainBatch int
	// PendingWarnAge and PendingWarnAttempts raise the monitoring warning
	// (defaults 2 minutes and 10 attempts).
	PendingWarnAge      time.Duration
	PendingWarnAttempts int
	// BodyLimit caps request bodies (default httpapi.DefaultBodyLimit).
	BodyLimit int64
	// Throttle overrides the login throttle (zero value = authsvc.DefaultThrottle).
	Throttle authsvc.ThrottleConfig
	// LoginCaptcha selects the CAPTCHA of the GateX login (see LoginCaptchaMode).
	// The zero value is off: no challenge is demanded and no proof is verified,
	// whatever provider upstream has configured. The deployed default (the
	// gatex.login_captcha setting, wire.go) is math.
	LoginCaptcha LoginCaptchaMode
	// LoginCaptchaExpire is the lifetime of a math challenge (default 2 minutes).
	LoginCaptchaExpire time.Duration
	// RequestLog configures the gateway request-body log (off by default). A
	// misconfiguration leaves it off; it never stops the server.
	RequestLog reqlog.Config
	// TaskTag is the deployment configuration of the task labels, the declared
	// application and the sampled classification of the gateway requests
	// (gatex_response_ids.task_* / app_*, gatex_task_samples, tasktag). The
	// zero value is off with the default headers and sample; the deployed
	// default (wire.go) is on. The platform administrator can change it at
	// runtime (系统设置 · 任务打标).
	TaskTag tasktag.Config
	// TaskTagPoll overrides how often its runtime setting is read (default
	// tasktag.PollInterval; tests shorten it).
	TaskTagPoll time.Duration
	// LogMirror is the deployment configuration of the site log mirror (off by
	// default; the platform administrator can switch it at runtime). It is
	// independent of RequestLog.
	LogMirror logmirror.Config
	// SharedSession is the sign-in shared with AIStack (gatex.shared_session.*);
	// nil when off.
	SharedSession *sharedsession.Manager
	// AIStack is the GPUStack source for new providers (gatex.aistack.*); nil
	// when off.
	AIStack *aistack.Client
	// LogMirrorPoll overrides how often the runtime setting is read (default
	// logmirror.PollInterval; tests shorten it).
	LogMirrorPoll time.Duration
	// RateLimits tunes the policy snapshot refresh (zero value = defaults).
	RateLimits RateLimitOptions
	// DriftInterval is the period of the public gateway drift check, which only
	// logs (default 5 minutes).
	DriftInterval time.Duration
	// Grants tunes the model grants snapshot refresh (zero value = defaults:
	// poll 2s, full reload 30s).
	Grants grants.Options
	// Routing tunes the scheduling policy snapshot refresh.
	Routing RoutingOptions
	// QoS tunes scenario concurrency queue snapshot refresh and admission bounds.
	QoS QoSOptions
	// HigressImport turns the Higress import on (/admin/higress-import and the
	// 「系统 → Higress 迁移」 menu; the gatex.higress_import.enabled setting,
	// wire.go). Off by default: the routes are not mounted and the team context
	// tells the console to hide the menu.
	HigressImport bool
	// ExternalSync configures POST /api/v1/external-sync (off by default).
	ExternalSync externalsync.Config
	// Jobs configures the platform job queue (gatex.jobs.*). The zero value is
	// disabled so unit and unrelated integration tests never start River;
	// wire.go enables it for the real process.
	Jobs jobs.Options
	// UsageRollup configures the usage rollup schedules (#179). The zero value
	// still maintains the rollup on its schedules; it only leaves the one-shot
	// cold-start backfill off, which wire.go turns on for the real process.
	UsageRollup UsageRollupOptions
	// OpsAgent configures the embedded platform-admin operations agent.
	OpsAgent opsagent.Config
	Logger   *slog.Logger
}

// UsageRollupOptions configures the usage rollup (#179), see
// docs/gatex/design/usage-rollup.md.
type UsageRollupOptions struct {
	// AutoBackfillOnStartup replays the raw history into the rollup the first
	// time a deployment starts (gatex.usage.auto_backfill_on_startup). It only
	// runs on a genuinely cold start (both rollup tables empty and no claim
	// yet), bounded by what usage_logs still holds, and it never blocks startup:
	// a failure is logged and the next restart resumes the claim.
	AutoBackfillOnStartup bool
	// ReadEnabled makes the operations report read the closed slices from the
	// rollup (gatex.usage.hourly_rollup_enabled, #180). Off keeps every report
	// read on usage_logs, the one-way fallback.
	ReadEnabled bool
}

// QoSOptions are qos.Options without the logger (the module's).
type QoSOptions qos.Options

func (o QoSOptions) withLogger(l *slog.Logger) qos.Options {
	opt := qos.Options(o)
	if opt.Logger == nil {
		opt.Logger = l
	}
	return opt
}

// RoutingOptions are routing.Options without the logger (the module's).
type RoutingOptions routing.Options

func (o RoutingOptions) withLogger(l *slog.Logger) routing.Options {
	opt := routing.Options(o)
	if opt.Logger == nil {
		opt.Logger = l
	}
	return opt
}

// RateLimitOptions are ratelimit.Options without the logger (the module's).
type RateLimitOptions ratelimit.Options

func (o RateLimitOptions) withLogger(l *slog.Logger) ratelimit.Options {
	opt := ratelimit.Options(o)
	if opt.Logger == nil {
		opt.Logger = l
	}
	return opt
}

func (o *Options) defaults() {
	if o.StartupBudget <= 0 {
		o.StartupBudget = 30 * time.Second
	}
	if o.DrainInterval <= 0 {
		o.DrainInterval = 20 * time.Second
	}
	if o.DrainBatch <= 0 {
		o.DrainBatch = 500
	}
	if o.PendingWarnAge <= 0 {
		o.PendingWarnAge = 2 * time.Minute
	}
	if o.PendingWarnAttempts <= 0 {
		o.PendingWarnAttempts = 10
	}
	if o.DriftInterval <= 0 {
		o.DriftInterval = 5 * time.Minute
	}
	if o.Logger == nil {
		o.Logger = slog.Default()
	}
}

// ErrGuardNotInstalled is returned by RegisterRoutes when the token-issue
// guard is missing: routes must never be served without it.
var ErrGuardNotInstalled = errors.New("gatex: the token-issue guard is not installed")

// ErrGrantSourceNotInstalled is returned by RegisterRoutes when the member
// model grant source is missing: the public group's per-member allowlist would
// fall back to the group's own, so the process must not come up.
var ErrGrantSourceNotInstalled = errors.New("gatex: the member model grant source is not installed")

// Module is the constructed team system.
type Module struct {
	cfg  *config.Config
	opt  Options
	log  *slog.Logger
	deps ModuleDeps

	Store *store.Store
	Auth  *authsvc.Service
	Team  *teamsvc.Service
	Usage *usage.Service
	// opsAgent is the embedded AgentKit platform-operations assistant (or disabled stub).
	opsAgent *opsagent.Service

	// Rollup maintains the two usage rollup tables of #179 and the coverage
	// watermarks; nil without a database.
	Rollup *rollup.Store
	// Catalog is the model catalog; nil without ModuleDeps.Accounts.
	Catalog *catalog.Service
	// Plans is the subscription plans (订阅套餐); nil without ModuleDeps.PlanAdmin.
	Plans *subplans.Service
	// Providers onboards model providers; nil without ModuleDeps.Providers.
	Providers *providers.Service
	api       *httpapi.API
	// loginCaptcha is the built-in login CAPTCHA; nil unless the mode is math.
	loginCaptcha *logincaptcha.Service

	// reqlog is the gateway request-body log; nil while the feature is off.
	reqlog *reqlog.Service
	// responses records the response id, the status and whether the client
	// left of every call (gatex_response_ids) whenever there is a database,
	// with or without the request log; nil otherwise.
	responses *reqlog.ResponseStore
	// responseTap feeds responses while the request log does not run (its own
	// tap does while it runs); nil without responses.
	responseTap *reqlog.ResponseTap
	// tagger labels the task of every recorded call (both taps); nil while
	// task tagging is off.
	tagger *tasktag.Tagger
	// taskSettings are the effective task tagging settings (deployment
	// configuration under the runtime setting); nil without a database.
	taskSettings *tasktag.Settings
	// taskSampler classifies the sampled calls (stage 2); nil without a
	// database.
	taskSampler *tasktag.SamplerOne
	// retentionStore holds the body-log retention policy and round state (nil
	// in unit tests without a database); retention is the daily round worker
	// registered by jobs_wiring.go while the request log and the job queue are
	// on.
	retentionStore reqlog.RetentionStore
	retention      *reqlog.Retention
	// logMirror is the site log mirror (always built by New; its tap costs one
	// atomic load per request while it is off). nil in unit tests.
	logMirror *logmirror.Mirror

	// live tracks the gateway requests in flight (always built by New, its tap
	// always installed); liveCluster publishes them to Redis and merges every
	// instance's for /admin/dashboard/live. nil in unit tests.
	live        *live.Tracker
	liveCluster *live.Cluster

	// probeStore holds the pause probe's shared state; probeStop ends its
	// worker. Both nil while the probe does not run.
	probeStore *pauseprobe.Store
	probeStop  func(context.Context)

	// audit is the usage audit (用量审计); nil without a database.
	audit *audit.Service
	// sysSettings backs the 系统设置 page; nil without ModuleDeps.SystemSettings.
	sysSettings *syssettings.Service

	// RateLimits holds the rate-limit policies; installed as the gateway's
	// limiter unless the server runs in simple mode.
	RateLimits *ratelimit.Service

	// Grants holds the member model grants; its snapshot is the gateway's
	// model grant source (server/middleware/gatex_model_grants.go).
	Grants *grants.Service

	// Routing manages routing policy templates, account health metrics, and
	// unified candidate ranking across all protocols.
	Routing       *routing.Service
	RoutingHealth *routing.HealthStore
	RoutingEngine *routing.Engine

	// QoS manages tiered scenario concurrency queues, VIP fast-track, and model C_m slots.
	QoS *qos.Service

	// CallTrace persists bounded per-request call trace snapshots for troubleshooting.
	CallTrace *calltrace.Service

	// externalSync backs POST /api/v1/external-sync and its background log pruning.
	externalSync *externalsync.Service

	// Jobs is the platform-wide asynchronous queue and periodic scheduler
	// (gatex/jobs). Nil only when a test builds the module without it.
	Jobs       *jobs.Service
	jobsCancel context.CancelFunc

	// ctxRedis is a single shared context-timeout-enabled Redis client reused across
	// GateX hot subsystems (rate limits, routing, health store, QoS) to avoid 4x idle pool bloat.
	ctxRedis *redis.Client

	// unavailable is set when the backfill found no usable admin: every GateX
	// route then answers 503 while the rest of the server runs.
	unavailable atomic.Pointer[error]

	registered atomic.Bool
	cancel     context.CancelFunc
	done       chan struct{}
	stopOnce   sync.Once
}

// CheckPool fails unless db is a bounded pool of at least minPoolConns
// connections: teamsvc shares the pool with the gateway and refuses less.
func CheckPool(db *sql.DB) error {
	if db == nil {
		return errors.New("gatex: no database")
	}
	n := db.Stats().MaxOpenConnections
	switch {
	case n <= 0:
		return errors.New("gatex: the database pool is unbounded; set database.max_open_conns to at least 4 (24 or more recommended)")
	case n < minPoolConns:
		return fmt.Errorf("gatex: database.max_open_conns is %d; GateX needs at least %d (24 or more recommended)", n, minPoolConns)
	}
	return nil
}

// New builds the services, installs the guard, runs the backfill and the
// startup tasks and starts the background drain. It returns an error only for
// conditions that must stop the server (misconfigured pool or session TTL, a
// database failure). A missing admin leaves the module unavailable instead.
func New(ctx context.Context, d ModuleDeps, o Options) (*Module, error) {
	o.defaults()
	// The pool must be bounded before teamsvc.New and before anything else
	// touches the database.
	if err := CheckPool(d.DB); err != nil {
		return nil, err
	}
	if err := d.validate(); err != nil {
		return nil, err
	}
	ttl := time.Duration(d.Config.JWT.RefreshTokenExpireDays) * 24 * time.Hour
	if ttl <= 0 {
		return nil, errors.New("gatex: jwt.refresh_token_expire_days must be positive")
	}

	st := store.New(d.DB)
	// Fail closed from here on: upstream logins of member rows are denied.
	// GateX login is the only sanctioned entry, in every login CAPTCHA mode: the
	// platform administrator may not sign in through upstream's own paths either.
	authsvc.MustInstallGuard(st, authsvc.BlockPlatformAdmin())
	// An administrator's "key off" must hold against the key's owner.
	teamsvc.InstallKeyStatusGuard(st)

	sessions, err := session.New(d.Redis, ttl)
	if err != nil {
		return nil, fmt.Errorf("gatex: session store: %w", err)
	}
	auth, err := authsvc.New(authsvc.Deps{Store: st, Sessions: sessions, Redis: d.Redis, Auth: d.Auth, Users: d.Users,
		Settings: d.Settings, Totp: d.Totp, RefreshTokens: d.RefreshTokens, Throttle: o.Throttle,
		// The failure-pressure challenge exists only with an upstream provider
		// (challenge); math verifies a CAPTCHA on every login instead.
		ChallengeDisabled: o.LoginCaptcha != LoginCaptchaChallenge,
		Shared:            o.SharedSession})
	if err != nil {
		return nil, fmt.Errorf("gatex: auth service: %w", err)
	}
	servermiddleware.SetGatexMemberResolver(memberResolver(auth, o.SharedSession))
	service.SetGatexSharedSession(o.SharedSession != nil)
	service.SetGatexRegistrationClosed(true)
	team, err := teamsvc.New(st, teamsvc.Deps{Users: d.Users, Admin: d.Admin, Sessions: d.Auth, Settings: d.Settings,
		APIKeys: d.APIKeys, AuthCache: d.AuthCache, BillingCache: d.BillingCache, PersonSessions: auth, RedeemCodes: d.RedeemCodes,
		Quotas: d.Quotas, QuotaCache: d.QuotaCache, KeyImporter: d.KeyImporter})
	if err != nil {
		return nil, fmt.Errorf("gatex: team service: %w", err)
	}

	redisHot := d.Redis
	var ctxRedis *redis.Client
	if d.Redis != nil && !d.Redis.Options().ContextTimeoutEnabled {
		o := *d.Redis.Options()
		o.ContextTimeoutEnabled = true
		if o.MinIdleConns > 16 {
			o.MinIdleConns = 16
		}
		ctxRedis = redis.NewClient(&o)
		redisHot = ctxRedis
	}

	m := &Module{cfg: d.Config, opt: o, log: o.Logger, deps: d, Store: st, Auth: auth, Team: team,
		Usage: usage.New(st, d.Dashboard), done: make(chan struct{}),
		Rollup:     rollup.New(d.DB, rollup.Options{Logger: o.Logger}),
		ctxRedis:   ctxRedis,
		RateLimits: ratelimit.New(d.DB, redisHot, o.RateLimits.withLogger(o.Logger)),
		Routing:    routing.New(d.DB, redisHot, o.Routing.withLogger(o.Logger)),
		QoS:        qos.New(d.DB, redisHot, o.QoS.withLogger(o.Logger)),
		CallTrace:  calltrace.New(d.DB, calltrace.Options{Logger: o.Logger})}
	m.RoutingHealth = routing.NewHealthStore(redisHot, nil, o.Logger)
	m.RoutingEngine = routing.NewEngine(m.Routing, m.RoutingHealth)
	m.Routing.SetReferenceChecker(m.QoS.RoutingPolicyRefs)
	// Whether ops_error_logs can be trusted (the south-bound provider statistics).
	m.Usage.SetOpsPolicy(usage.OpsPolicy{HardEnabled: d.Config.Ops.Enabled, CleanupEnabled: d.Config.Ops.Cleanup.Enabled,
		RetentionDays: d.Config.Ops.Cleanup.ErrorLogRetentionDays})
	m.Usage.SetUsageRollupEnabled(o.UsageRollup.ReadEnabled)
	captcha := d.Captcha
	if o.LoginCaptcha != LoginCaptchaChallenge {
		captcha = noCaptcha{}
	}
	var math httpapi.MathCaptcha
	switch o.LoginCaptcha {
	case LoginCaptchaMath:
		mc, merr := logincaptcha.New(d.Redis, d.Config.JWT.Secret, o.LoginCaptchaExpire)
		if merr != nil {
			return nil, fmt.Errorf("gatex: login captcha: %w", merr)
		}
		math = mc
		m.loginCaptcha = mc
	case "", LoginCaptchaOff, LoginCaptchaChallenge: // the zero value is off
	default:
		return nil, fmt.Errorf("gatex: unknown login captcha mode %q", string(o.LoginCaptcha))
	}
	var sys httpapi.SystemSettings
	var smtp httpapi.SMTPSettings
	if d.SystemSettings != nil {
		m.sysSettings = syssettings.New(d.SystemSettings, !d.Config.Ops.Enabled)
		sys = m.sysSettings
		smtp = m.sysSettings
	}
	gopt := o.Grants
	if gopt.Logger == nil {
		gopt.Logger = o.Logger
	}
	m.Grants = grants.New(d.DB, d.Redis, gopt)
	if d.Accounts != nil {
		if m.Catalog, err = catalog.New(d.DB, d.Accounts, d.CatalogUpstream, o.Logger); err != nil {
			return nil, fmt.Errorf("gatex: catalog: %w", err)
		}
		m.Catalog.AddChangeHook(m.Grants.Changed)
		m.Catalog.AddChangeHook(m.Routing.Changed)
		m.Catalog.AddChangeHook(m.QoS.Changed)
		m.Catalog.SetOverflowFallbackChecker(m.QoS.HasOverflowFallbackQueue)
	}
	if d.PlanAdmin != nil {
		var cat subplans.Catalog
		if m.Catalog != nil {
			cat = m.Catalog
		}
		m.Plans = subplans.New(d.DB, d.PlanAdmin, cat, o.Logger)
	}
	if d.Providers != nil {
		var drafts providers.Drafts
		if m.Catalog != nil {
			drafts = m.Catalog
		}
		var cat providers.Catalog
		if m.Catalog != nil {
			cat = publishLock{db: d.DB}
		}
		if m.Providers, err = providers.New(d.DB, d.Providers, drafts, cat, o.Logger); err != nil {
			return nil, fmt.Errorf("gatex: providers: %w", err)
		}
		if d.ModelFetcher != nil {
			m.Providers.SetModelFetcher(d.ModelFetcher)
		}
		if d.ProviderRecoveryCleaner != nil {
			m.Providers.SetRecoveryCacheCleaner(d.ProviderRecoveryCleaner)
		}
		m.Providers.SetChangeHook(m.Routing.Changed)
		m.Providers.AddChangeHook(m.QoS.Changed)
	}
	if d.DB != nil {
		m.retentionStore = reqlog.NewRetentionStore(d.DB)
	}
	var mirrorStore logmirror.Store
	if d.DB != nil {
		mirrorStore = logmirror.NewSQLStore(d.DB)
	}
	m.logMirror = logmirror.New(o.LogMirror, mirrorStore, o.Logger)
	if o.LogMirrorPoll > 0 {
		m.logMirror.SetPollInterval(o.LogMirrorPoll)
	}
	if d.DB != nil {
		m.taskSettings = newTaskSettings(o.TaskTag, d.DB, o.Logger)
		if o.TaskTagPoll > 0 {
			m.taskSettings.SetPollInterval(o.TaskTagPoll)
		}
	}
	m.live = live.NewTracker()
	// A catalog alias (映射) is counted under its standard model.
	m.live.SetCanonical(m.Grants.CanonicalModel)
	m.liveCluster = live.NewCluster(m.live, d.Redis, o.Logger)
	// The usage audit: its runs read the request log, given once it starts
	// (startRequestLog); without it settings and past runs stay readable.
	var usageAudit httpapi.UsageAudit
	if d.DB != nil {
		m.audit = audit.New(audit.NewStore(d.DB), audit.NewSettingsStore(d.DB), nil, o.Logger)
		usageAudit = m.audit
	}
	var probes httpapi.PauseProbes
	if d.probeEnabled() {
		m.probeStore = pauseprobe.NewStore(d.Redis)
		probes = m.probeStore
	}
	var higress httpapi.HigressImport
	if o.HigressImport && d.DB != nil {
		higress = higressimport.New(d.DB, team, m.Grants)
		o.Logger.Info("gatex.higress_import: enabled")
	}
	var extSync httpapi.ExternalSync
	if o.ExternalSync.Enabled && d.DB != nil && d.KeyManager != nil {
		extSvc, serr := externalsync.New(o.ExternalSync, externalsync.Deps{
			DB:             d.DB,
			Team:           team,
			Store:          st,
			APIKeys:        d.KeyManager,
			Admins:         d.Users,
			PublicGroup:    m.Grants,
			OnMemberChange: func(context.Context) { m.QoS.ScheduleChanged() },
			Logger:         o.Logger,
		})
		if serr != nil {
			return nil, fmt.Errorf("gatex: external sync: %w", serr)
		}
		m.externalSync = extSvc
		extSync = extSvc
		o.Logger.Info("gatex.external_sync: enabled", "sources", len(o.ExternalSync.Sources))
	}
	// The job queue is built (not started) before the HTTP API: the operation
	// surface (#141 /admin/jobs) consumes it as an optional narrow port, so the
	// container has to exist first. It only needs d.DB and o.Jobs (no cycle).
	// Start happens after registration, on its own long-lived context (see
	// startJobs).
	if o.Jobs.Logger == nil {
		o.Jobs.Logger = o.Logger
	}
	m.Jobs, err = jobs.New(d.DB, o.Jobs)
	if err != nil {
		return nil, fmt.Errorf("gatex: job queue: %w", err)
	}
	m.api, err = httpapi.New(httpapi.Deps{Live: m.liveCluster, LogMirror: m.logMirror, TaskTag: taskTagDeps(m.taskSettings), HigressImport: higress, ExternalSync: extSync, ExternalSyncLimit: d.ExternalSyncLimit, Auth: auth, Team: team, Usage: m.Usage, RateLimits: m.RateLimits, PortalMenus: portalmenu.New(st), Store: st, Users: d.Users,
		Captcha: captcha, MathCaptcha: math, Ready: m.ready, Preflight: m.preflight,
		JWTAuth: d.JWTAuth, AdminAuth: d.AdminAuth, AuditLog: d.AuditLog, LoginLimit: d.LoginLimit, Heavy: d.Heavy,
		Global: d.Global, BackendModeGuard: d.BackendModeGuard, AdminCompliance: d.AdminCompliance,
		BodyLimit: o.BodyLimit, Audit: st, RequestLogStats: m.RequestLogStats, RequestLogEnabled: m.requestLogEnabled,
		RequestLogRetention: m.retentionStore, SystemSettings: sys, SMTP: smtp, UsageAudit: usageAudit, Catalog: m.Catalog,
		Providers: m.Providers, AccountLoad: d.AccountLoad, UserRPM: d.UserRPM, PauseProbes: probes, Grants: m.Grants, Plans: m.Plans,
		Routing: m.Routing, RoutingHealthDropped: m.RoutingHealth.DroppedSamples, QoS: m.QoS, SharedSession: o.SharedSession, AIStack: o.AIStack, CallTrace: m.CallTrace,
		CanonicalizeSettings: d.CanonicalizeSettings, Jobs: m.Jobs})
	if err != nil {
		return nil, fmt.Errorf("gatex: http api: %w", err)
	}
	// A key's application name labels cached dashboard answers (the business
	// board and the usage pivot): invalidate them from the team service, so
	// every write path — PUT /team/keys/:id/app and external sync alike — drops
	// them, not just the HTTP handler.
	team.SetOnKeyAppChanged(m.api.InvalidateKeyAppCache)
	m.initOpsAgent(o, d)

	if err := m.backfill(ctx); err != nil {
		return nil, err
	}
	m.logPreflight(ctx)
	// The response records, the live tracker, the request log, the log mirror
	// and the rate limits belong to the gateway, not to the team system: they run even when the
	// team endpoints are unavailable.
	m.startResponses(ctx)
	m.startLive()
	m.startLogMirror(ctx)
	m.startRequestLog()
	if m.audit != nil {
		m.audit.Start()
	}
	m.startRateLimits(ctx)
	m.startGrants(ctx)
	m.startRouting(ctx)
	m.startQoS(ctx)
	if m.externalSync != nil {
		m.externalSync.Start()
	}
	m.startCallTrace()
	m.startFixedPassthrough()
	m.startPauseProbe()
	if err := m.startJobs(ctx); err != nil {
		return nil, err
	}

	if m.unavailable.Load() != nil {
		close(m.done)
		return m, nil
	}

	bg, cancel := context.WithCancel(context.Background())
	m.cancel = cancel
	startupDone := make(chan struct{})
	go m.run(bg, startupDone)
	select {
	case <-startupDone:
	case <-time.After(o.StartupBudget):
		m.log.Warn("gatex: startup tasks still running; continuing in the background", "budget", o.StartupBudget)
	case <-ctx.Done():
	}
	return m, nil
}

func (d ModuleDeps) validate() error {
	switch {
	case d.Config == nil, d.DB == nil, d.Redis == nil, d.Users == nil, d.Admin == nil, d.Auth == nil,
		d.Settings == nil, d.APIKeys == nil, d.AuthCache == nil, d.BillingCache == nil, d.Totp == nil,
		d.RefreshTokens == nil, d.Dashboard == nil, d.Captcha == nil, d.Quotas == nil, d.QuotaCache == nil,
		d.JWTAuth == nil, d.AdminAuth == nil, d.LoginLimit == nil, d.Heavy == nil,
		d.Global == nil, d.BackendModeGuard == nil, d.AdminCompliance == nil:
		return errors.New("gatex: missing module dependency")
	}
	return nil
}

func (m *Module) ready() error {
	if p := m.unavailable.Load(); p != nil {
		return *p
	}
	return nil
}

// Available reports whether the GateX endpoints answer (false after a backfill
// that found no usable admin).
func (m *Module) Available() bool { return m.ready() == nil }

// backfill maps the existing admins on first start. No admin leaves the module
// unavailable; every other failure aborts startup. It runs once and is never
// retried.
func (m *Module) backfill(ctx context.Context) error {
	res, err := bootstrap.EnsureBackfill(ctx, m.deps.DB)
	if res != nil {
		for _, s := range res.SkippedInvalid {
			m.log.Warn("gatex: admin skipped by the backfill", "native_user_id", s.NativeUserID, "email", s.Email, "reason", s.Reason)
		}
		if len(res.UnmappedAdmins) > 0 {
			emails := make([]string, 0, len(res.UnmappedAdmins))
			for _, u := range res.UnmappedAdmins {
				emails = append(emails, u.Email)
			}
			m.log.Warn("gatex: upstream admins without a GateX person (map them explicitly; they cannot use GateX)",
				"count", len(emails), "emails", strings.Join(emails, ", "))
		}
		if res.RootCreated {
			m.log.Info("gatex: root team created by the backfill", "root_team_id", res.RootTeamID, "admins_mapped", len(res.MembersCreated))
		}
	}
	switch {
	case err == nil:
		return nil
	case errors.Is(err, bootstrap.ErrNoAdmin), errors.Is(err, bootstrap.ErrNoUsableAdmin):
		m.unavailable.Store(&err)
		m.log.Error("gatex: the team system is unavailable (GATEX_UNAVAILABLE); fix the admin accounts and restart", "error", err)
		return nil
	default:
		return fmt.Errorf("gatex: backfill: %w", err)
	}
}

// warnings collects the findings of both services.
func (m *Module) warnings(ctx context.Context) []httpapi.WarningDTO {
	var out []httpapi.WarningDTO
	for _, w := range authsvc.Preflight(m.cfg) {
		out = append(out, httpapi.WarningDTO{Source: "authsvc", Code: w.Code, Message: w.Message})
	}
	for _, w := range m.Team.Preflight(ctx) {
		out = append(out, httpapi.WarningDTO{Source: "teamsvc", Code: w.Code, Message: w.Message, Count: w.Count})
	}
	return out
}

func (m *Module) preflight(ctx context.Context) []httpapi.WarningDTO { return m.warnings(ctx) }

func (m *Module) logPreflight(ctx context.Context) {
	for _, w := range m.warnings(ctx) {
		m.log.Warn("gatex preflight: "+w.Message, "source", w.Source, "code", w.Code)
	}
}

// run is the single background goroutine: startup tasks, then the drain loop.
func (m *Module) run(ctx context.Context, startupDone chan<- struct{}) {
	defer close(m.done)
	var watchers sync.WaitGroup
	defer watchers.Wait()
	m.startupTasks(ctx)
	close(startupDone)
	if m.Catalog != nil && m.deps.CatalogUpstream != nil {
		watchers.Add(1)
		go func() {
			defer watchers.Done()
			// A publication left unapplied (a failure, a stop mid-way) converges
			// at startup; drift is only ever reported. So does a subscription
			// plan whose group is not made yet (gatex_0031): the run makes it
			// and serves the catalog there too.
			if st, err := m.Catalog.Gateway(ctx); err == nil && (st.PendingModels > 0 || st.DesiredRev > st.AppliedRev ||
				(st.GroupID != nil && st.PendingPlans > 0)) {

				if _, err := m.Catalog.Reconcile(ctx); err != nil {
					m.log.Error("gatex: startup catalog reconcile failed", "error", err)
				}
			}
			m.Catalog.WatchDrift(ctx, m.opt.DriftInterval)
		}()
	}
	for {
		timer := time.NewTimer(jitter(m.opt.DrainInterval))
		select {
		case <-ctx.Done():
			timer.Stop()
			return
		case <-timer.C:
		}
		m.drainOnce(ctx)
	}
}

// jitter spreads instances: d * [0.8, 1.2).
func jitter(d time.Duration) time.Duration {
	return time.Duration(float64(d) * (0.8 + 0.4*rand.Float64())) //nolint:gosec // not security relevant
}

// maxStartupDrainPasses bounds the startup drain: rows that keep failing stay
// queued and must not hold startup.
const maxStartupDrainPasses = 50

func (m *Module) startupTasks(ctx context.Context) {
	for i := 0; i < maxStartupDrainPasses && ctx.Err() == nil; i++ {
		rep, err := m.Team.DrainPending(ctx, m.opt.DrainBatch)
		if err != nil {
			m.log.Error("gatex: startup drain failed", "error", err)
			break
		}
		if rep.Attempted > 0 {
			m.log.Info("gatex: startup drain", "attempted", rep.Attempted, "drained", rep.Drained, "failed", rep.Failed, "remaining", rep.Remaining)
		}
		if rep.Remaining == 0 || rep.Drained == 0 {
			break
		}
	}
	root, err := m.Store.GetTeamByCode(ctx, domain.RootCode)
	if err != nil {
		m.log.Error("gatex: startup reconcile skipped: no root team", "error", err)
		return
	}
	rep, err := m.Team.Reconcile(ctx, teamsvc.PlatformActor(root.Path, 0), root.Path)
	if err != nil {
		m.log.Error("gatex: startup reconcile failed", "error", err)
		return
	}
	attrs := []any{"scanned", rep.Scanned, "status_fixed", len(rep.StatusFixed), "overridden_upstream_disable", len(rep.OverriddenUpstreamDisable),
		"groups_fixed", len(rep.GroupsFixed), "purged", len(rep.Purged), "failed", len(rep.Failed), "tampered", len(rep.Tampered),
		"admin_row_anomalies", len(rep.AdminRowAnomalies), "contained_tampered", len(rep.ContainedTampered),
		"dangling_grants_removed", len(rep.DanglingGrants)}
	if len(rep.Failed) > 0 || len(rep.Tampered) > 0 || len(rep.AdminRowAnomalies) > 0 {
		m.log.Warn("gatex: startup reconcile finished with findings", attrs...)
		return
	}
	m.log.Info("gatex: startup reconcile finished", attrs...)
}

func (m *Module) drainOnce(ctx context.Context) {
	if _, err := m.Team.DrainPending(ctx, m.opt.DrainBatch); err != nil && ctx.Err() == nil {
		m.log.Error("gatex: pending drain failed", "error", err)
	}
	st, err := m.Team.PendingStats(ctx)
	if err != nil {
		if ctx.Err() == nil {
			m.log.Error("gatex: pending stats failed", "error", err)
		}
		return
	}
	if st.Count > 0 && (st.OldestAge > m.opt.PendingWarnAge || st.MaxAttempts > m.opt.PendingWarnAttempts) {
		m.log.Warn("gatex: projection queue is not draining", "count", st.Count, "oldest_age", st.OldestAge.Round(time.Second), "max_attempts", st.MaxAttempts)
	}
}

// RegisterRoutes mounts /api/v1/gatex on r. It refuses to run while the
// token-issue guard is not installed.
func (m *Module) RegisterRoutes(r gin.IRouter) error {
	if !service.GatexTokenGuardInstalled() {
		return ErrGuardNotInstalled
	}
	if !servermiddleware.GatexModelGrantSourceInstalled() {
		return ErrGrantSourceNotInstalled
	}
	if !m.registered.CompareAndSwap(false, true) {
		return errors.New("gatex: routes are already registered")
	}
	m.api.Register(r)
	if m.opsAgent != nil {
		// Mounted on r directly: this bypasses httpapi's 64 KiB BodyLimit, and
		// binding r lets model agents reach /v1/chat/completions in-process.
		m.opsAgent.RegisterRoutes(r)
	}
	return nil
}

func (m *Module) opsAgentDeps(o Options, d ModuleDeps) opsagent.Deps {
	tv, _ := d.Auth.(opsagent.TokenValidator)
	authDeps := opsagent.AuthDeps{Tokens: tv}
	if d.Users != nil {
		// UserRepository leaves TokenVersion unresolved; UserService.GetByID
		// normalizes it the same way AuthService signs the JWT.
		authDeps.Users = service.NewUserService(d.Users, nil, nil, nil)
	}
	if m.Auth != nil {
		authDeps.Platform = m.Auth
	}
	if m.Store != nil {
		authDeps.Scope = m.Store
	}
	deps := opsagent.Deps{
		AppConfig:         d.Config,
		DB:                d.DB,
		Auth:              authDeps,
		RequestLogEnabled: m.requestLogEnabled,
		ESChannels:        m.esChannels,
		UpstreamAccount:   m.upstreamProbeTarget,
		Logger:            o.Logger,
	}
	if m.Catalog != nil {
		deps.Catalog = m.Catalog
	}
	if m.Grants != nil {
		deps.Grants = m.Grants
	}
	if d.APIKeys != nil {
		deps.APIKeys = d.APIKeys
	}
	return deps
}

// upstreamProbeTarget resolves a registered upstream account's service address
// for the network probe. Only the address and non-secret labels leave the
// resolver; credentials never enter the target.
func (m *Module) upstreamProbeTarget(ctx context.Context, id int64) (opsagent.UpstreamAccountTarget, error) {
	if m == nil || id <= 0 || m.deps.Providers == nil {
		return opsagent.UpstreamAccountTarget{}, errors.New("upstream account resolver unavailable")
	}
	acc, err := m.deps.Providers.GetAccount(ctx, id)
	if err != nil || acc == nil {
		return opsagent.UpstreamAccountTarget{}, errors.New("upstream account not found")
	}
	rawURL := strings.TrimSpace(acc.GetCredential("base_url"))
	if rawURL == "" {
		rawURL = strings.TrimSpace(acc.GetBaseURL())
	}
	if rawURL == "" {
		return opsagent.UpstreamAccountTarget{}, errors.New("upstream account has no service address")
	}
	u, err := url.Parse(rawURL)
	if err != nil || u.Host == "" {
		return opsagent.UpstreamAccountTarget{}, errors.New("upstream account service address is invalid")
	}
	// Strip any embedded userinfo/query/fragment so credentials never enter the probe target.
	u.User = nil
	u.RawQuery = ""
	u.Fragment = ""
	return opsagent.UpstreamAccountTarget{
		AccountID:   acc.ID,
		Platform:    acc.Platform,
		AccountType: acc.Type,
		URL:         u.String(),
	}, nil
}

// esChannels maps both GateX ES log channels to the ops agent's in-process view.
// The log mirror is read fresh on every call so runtime switches and target
// overrides flow through; credentials stay in process memory.
func (m *Module) esChannels() []opsagent.ESChannel {
	reqCfg := m.opt.RequestLog
	reqURLs := reqCfg.ES.URLs
	if len(reqURLs) == 0 && strings.TrimSpace(reqCfg.ES.URL) != "" {
		reqURLs = []string{strings.TrimSpace(reqCfg.ES.URL)}
	}
	requestLog := opsagent.ESChannel{
		Name:          opsagent.ESChannelRequestLog,
		Enabled:       m != nil && m.reqlog != nil,
		URLs:          append([]string(nil), reqURLs...),
		Username:      reqCfg.ES.Username,
		Password:      reqCfg.ES.Password,
		APIKey:        reqCfg.ES.APIKey,
		TLSSkipVerify: reqCfg.ES.TLSSkipVerify,
		CAFile:        reqCfg.ES.CAFile,
		ProxyURL:      reqCfg.ES.ProxyURL,
		IndexPatterns: reqlogWildcardPatterns(reqCfg.IndexPattern, reqCfg.LegacyIndexPatterns),
		TimeField:     "@timestamp",
	}
	mirrorCfg := logmirror.DefaultConfig()
	if m != nil && m.logMirror != nil {
		mirrorCfg = m.logMirror.EffectiveConfig()
	}
	var mirrorPatterns []string
	if prefix := strings.TrimSpace(mirrorCfg.IndexPrefix); prefix != "" {
		mirrorPatterns = []string{prefix + "*"}
	}
	mirror := opsagent.ESChannel{
		Name:          opsagent.ESChannelLogMirror,
		Enabled:       m != nil && m.logMirror != nil && mirrorCfg.Enabled && len(mirrorCfg.URLs) > 0,
		URLs:          append([]string(nil), mirrorCfg.URLs...),
		Username:      mirrorCfg.Username,
		Password:      mirrorCfg.Password,
		APIKey:        mirrorCfg.APIKey,
		TLSSkipVerify: mirrorCfg.InsecureSkipVerify,
		IndexPatterns: mirrorPatterns,
		TimeField:     "sTime",
	}
	return []opsagent.ESChannel{requestLog, mirror}
}

// reqlogWildcardPatterns turns the reqlog monthly patterns into ES wildcard
// patterns (gatex-body-log-{yyyy.mm} -> gatex-body-log-*).
func reqlogWildcardPatterns(current string, legacy []string) []string {
	const monthPlaceholder = "{yyyy.mm}"
	current = strings.TrimSpace(current)
	if current == "" {
		current = reqlog.DefaultIndexPattern
	}
	out := []string{strings.TrimSuffix(current, monthPlaceholder) + "*"}
	for _, p := range legacy {
		p = strings.TrimSpace(p)
		if p == "" {
			continue
		}
		w := strings.TrimSuffix(p, monthPlaceholder) + "*"
		seen := false
		for _, existing := range out {
			if existing == w {
				seen = true
				break
			}
		}
		if !seen {
			out = append(out, w)
		}
	}
	return out
}

func (m *Module) initOpsAgent(o Options, d ModuleDeps) {
	deps := m.opsAgentDeps(o, d)
	svc, err := opsagent.New(o.OpsAgent, deps)
	if err != nil {
		m.log.Error("gatex: ops agent failed to initialize; leaving it disabled", "error", logredact.RedactText(err.Error()))
		m.opsAgent = opsagent.NewDisabled(opsagent.ReasonDisabled, "运维智能体初始化失败或配置无效，请检查服务端配置。")
		return
	}
	m.opsAgent = svc
}

// OpsRuntime is the part of upstream's *service.OpsService that keeps a
// snapshot of ops_monitoring_enabled.
type OpsRuntime interface {
	RefreshRuntimeSettings(ctx context.Context) error
}

// UseOpsRuntime lets a 系统设置 write of ops_monitoring_enabled reload the ops
// snapshot at once instead of on its 30s loop. A no-op without the settings page.
func (m *Module) UseOpsRuntime(ops OpsRuntime) {
	if m == nil || m.sysSettings == nil || ops == nil {
		return
	}
	m.sysSettings.SetOpsRefresher(ops.RefreshRuntimeSettings)
}

// UseSubscriptions hands the subscription plans upstream's subscription
// service, which is built after the module (ProvideRouter).
func (m *Module) UseSubscriptions(subs subplans.Subscriptions) {
	if m == nil || m.Plans == nil || subs == nil {
		return
	}
	m.Plans.UseSubscriptions(subs)
}

// closeTimeout bounds Close. It covers the two-phase job drain (20s graceful +
// 5s hard stop) plus the remaining subsystems (10s), still far below the 660s
// terminationGracePeriodSeconds of gatex-k8s.yaml.
const closeTimeout = 35 * time.Second

// jobsDrainBudget is the graceful phase of the job drain inside Stop.
const jobsDrainBudget = 20 * time.Second

// Close is Stop with the standard shutdown bound; it is what main defers.
func (m *Module) Close() {
	ctx, cancel := context.WithTimeout(context.Background(), closeTimeout)
	defer cancel()
	m.Stop(ctx)
}

// Stop ends the background loop and waits for it (bounded by ctx). It is safe
// to call more than once and on a nil module.
func (m *Module) Stop(ctx context.Context) {
	if m == nil {
		return
	}
	m.stopOnce.Do(func() {
		// Jobs drain first: in-flight work must finish before the downstream
		// resources (DB, ES, Redis) it uses go away.
		m.stopJobs(ctx)
		if m.cancel != nil {
			m.cancel()
		}
		m.stopRequestLog(ctx)
		m.stopLogMirror(ctx)
		m.stopResponses(ctx)
		m.liveCluster.Stop(ctx)
		m.stopRateLimits(ctx)
		m.Grants.Stop(ctx)
		m.stopQoS(ctx)
		if m.externalSync != nil {
			m.externalSync.Stop(ctx)
		}
		m.stopRouting(ctx)
		m.stopCallTrace(ctx)
		if m.ctxRedis != nil {
			_ = m.ctxRedis.Close()
		}
		m.stopPauseProbe(ctx)
		if m.opsAgent != nil {
			_ = m.opsAgent.Close()
		}
	})
	select {
	case <-m.done:
	case <-ctx.Done():
		m.log.Warn("gatex: the drain loop did not stop in time")
	}
}

// startRequestLog starts the request-body log and installs its gateway tap when
// the feature is enabled. It must run before the gateway routes are registered
// (ProvideRouter depends on the module). Disabled, or enabled with an unusable
// configuration, it installs nothing and the gateway chains stay untouched.
func (m *Module) startRequestLog() {
	cfg := m.opt.RequestLog
	// Off (or unusable): stored bodies cannot be read either. The read rule for
	// team admins is still published to the UI (GET /team/context).
	m.setBodyAccess(nil, cfg.TeamAdminRead)
	if !cfg.Enabled {
		return
	}
	svc, err := reqlog.New(cfg, m.log)
	if err != nil {
		// The error never carries credentials (see reqlog.Config.validate).
		m.log.Error("gatex: the request log is enabled but misconfigured; it stays off", "error", err)
		return
	}
	if m.responses != nil {
		// While it runs, the request log's tap records the call lists' rows
		// (installGatewayTap puts it in responseTap's place).
		svc.SetResponseSink(m.responses)
		svc.SetTagger(m.tagger)
	}
	svc.Start()
	m.reqlog = svc
	m.installGatewayTap()
	// The reader uses the writer's Elasticsearch client and settings.
	m.setBodyAccess(svc, cfg.TeamAdminRead)
	if m.audit != nil {
		m.audit.SetScanner(svc)
	}
	if m.retentionStore != nil {
		m.retention = svc.NewRetention(m.retentionStore)
	}
	m.log.Info("gatex: request log enabled", "index_pattern", cfg.IndexPattern, "legacy_index_patterns", cfg.LegacyIndexPatterns, "team_admin_read", cfg.TeamAdminRead,
		"body_scope", cfg.BodyScope, "request_headers", cfg.RequestHeaders, "request_header_prefixes", cfg.RequestHeaderPrefixes)
	if cfg.BodyScope == reqlog.BodyScopeSampled && m.tagger == nil {
		m.log.Warn("gatex: request log body_scope is sampled but task tagging has no database: no body is stored")
	}
}

// startResponses starts recording the response id, the status and whether the
// client left of every gateway call (gatex_response_ids, the call lists), and
// installs the bodiless tap that does it while the request log is off. It needs
// the database, nothing else. It must run before startRequestLog (which hands
// the store to the request log's tap) and before the gateway routes are
// registered.
func (m *Module) startResponses(ctx context.Context) {
	if m.deps.DB == nil {
		return
	}
	m.responses = reqlog.NewResponseStore(m.deps.DB, m.log)
	m.responses.Start()
	m.tagger = m.newTagger(ctx)
	m.responseTap = reqlog.NewResponseTap(m.responses)
	m.responseTap.SetTagger(m.tagger)
	m.installGatewayTap()
}

// taskTagDeps is the settings for the API, nil (no routes) without them: a
// nil *tasktag.Settings in the interface would not be nil.
func taskTagDeps(s *tasktag.Settings) httpapi.TaskTag {
	if s == nil {
		return nil
	}
	return s
}

// newTaskSettings are the task tagging settings of the deployment
// configuration cfg over the runtime setting row (gatex_task_tag). A zero cfg
// (unit tests, embedders) is off with the default headers and sample. An empty
// classifier model falls back to the usage audit's (with its key).
func newTaskSettings(cfg tasktag.Config, db *sql.DB, log *slog.Logger) *tasktag.Settings {
	if cfg.Sample.TurnChars == 0 && cfg.TitleHeaders == nil {
		on := cfg.Enabled
		cfg = tasktag.DefaultConfig()
		cfg.Enabled = on
	}
	if err := cfg.Validate(); err != nil {
		log.Error("gatex: task tagging deployment configuration is invalid; task tagging stays off until the runtime setting turns it on", "error", err)
		cfg = tasktag.DefaultConfig()
		cfg.Enabled = false
	}
	s := tasktag.NewSettings(cfg, tasktag.NewSQLStore(db), log)
	auditSettings := audit.NewSettingsStore(db)
	s.SetAuditModel(func(ctx context.Context) (tasktag.LLMConfig, bool) {
		a, err := auditSettings.Get(ctx)
		if err != nil || !a.Reviewable() || a.LLMAPIKey == "" {
			return tasktag.LLMConfig{}, false
		}
		return tasktag.LLMConfig{BaseURL: a.LLMBaseURL, Model: a.LLMModel, APIKey: a.LLMAPIKey}, true
	})
	return s
}

// newTagger starts the task tagging settings and the stage 2 sampler and
// returns the tagger of both. The tagger exists whenever there is a database:
// the runtime setting may turn tagging on or off at any time, and Tag reads it
// per call.
func (m *Module) newTagger(ctx context.Context) *tasktag.Tagger {
	if m.taskSettings == nil {
		return nil
	}
	m.taskSettings.Start(ctx)
	e := m.taskSettings.Current()
	m.taskSampler = tasktag.NewSampler(m.taskSettings, tasktag.NewSQLSampleStore(m.deps.DB), m.opt.TaskTag.Sample.QueueSize, m.log)
	m.taskSampler.Start()
	m.log.Info("gatex: task tagging", "enabled", e.Enabled, "rules_version", tasktag.Version, "sample_rate", e.Sample.Rate,
		"sample_max_per_minute", e.Sample.MaxPerMinute)
	return tasktag.New(m.taskSettings, m.taskSampler)
}

// stopResponses stops the bodiless tap and writes what is queued (bounded by
// ctx). It runs after stopRequestLog: a request still in flight in either tap
// may hand over its record.
func (m *Module) stopResponses(ctx context.Context) {
	if m.responses == nil {
		return
	}
	servermiddleware.SetGatexGatewayTap(nil)
	m.responseTap.Stop()
	m.responses.Stop(ctx)
	m.taskSampler.Stop()
	m.taskSettings.Stop()
}

// startLogMirror applies the log mirror's current setting, starts its poll and
// installs its gateway tap. Like the request log it must run before the
// gateway routes are registered; it is installed whether it is on or off,
// because the platform administrator can switch it at runtime.
func (m *Module) startLogMirror(ctx context.Context) {
	if m.logMirror == nil {
		return
	}
	m.logMirror.Start(ctx)
	m.installGatewayTap()
}

// startLive starts publishing the in-flight requests and installs the
// tracker's gateway tap. Like the other taps it must run before the gateway
// routes are registered.
func (m *Module) startLive() {
	if m.live == nil {
		return
	}
	m.liveCluster.Start()
	m.installGatewayTap()
}

// installGatewayTap installs the composition of the gateway taps that run:
// the live tracker outermost (a request is in flight from the moment it
// reaches the gateway), then the log mirror, the request log inside it, or in
// its place, while it does not run, the bodiless response tap (the request
// log's tap records the same rows). Each tap passes the request, the answer
// and its flushing through unchanged, so the order only decides which one
// starts its clock first. With none, no tap is installed.
func (m *Module) installGatewayTap() {
	tracker, rl, mirror, ids := m.live, m.reqlog, m.logMirror, m.responseTap
	if tracker == nil && rl == nil && mirror == nil && ids == nil {
		servermiddleware.SetGatexGatewayTap(nil)
		return
	}
	servermiddleware.SetGatexGatewayTap(func(inner gin.HandlerFunc) gin.HandlerFunc {
		h := inner
		switch {
		case rl != nil:
			h = rl.Tap(h)
		case ids != nil:
			h = ids.Tap(h)
		}
		if mirror != nil {
			h = mirror.Tap(h)
		}
		if tracker != nil {
			h = tracker.Tap(h)
		}
		return h
	})
}

// stopLogMirror stops the log mirror and writes what it queued (bounded by
// ctx). The chains keep its tap, which passes everything through once stopped.
func (m *Module) stopLogMirror(ctx context.Context) {
	if m.logMirror == nil {
		return
	}
	servermiddleware.SetGatexGatewayTap(nil)
	m.logMirror.Stop(ctx)
}

// requestLogEnabled reports whether the request log runs.
func (m *Module) requestLogEnabled() bool { return m != nil && m.reqlog != nil }

// startRateLimits loads the rate-limit policies and installs the gateway's
// limiter. In simple mode upstream skips every billing-eligibility check (its
// own RPM included) and so does GateX: the policies can still be managed but
// are not enforced.
func (m *Module) startRateLimits(ctx context.Context) {
	m.RateLimits.Start(ctx)
	if m.cfg.RunMode == config.RunModeSimple {
		m.log.Warn("gatex: simple run mode: rate-limit policies are not enforced")
		return
	}
	service.SetGatexRateLimiter(m.RateLimits)
}

// startGrants loads the member model grants and installs them as the
// gateway's model grant source. The source stays installed after Stop: the
// gateway keeps serving the last snapshot, and the public group must never
// fall back to the group-wide allowlist (which lists granted codes too).
func (m *Module) startGrants(ctx context.Context) {
	m.Grants.Start(ctx)
	servermiddleware.SetGatexModelGrantSource(m.Grants)
}

func (m *Module) startRouting(ctx context.Context) {
	m.Routing.Start(ctx)
	m.RoutingHealth.Start()
	service.SetGatexRoutingEngine(newRoutingEngineAdapter(m.RoutingEngine))
}

func (m *Module) stopRouting(ctx context.Context) {
	service.SetGatexRoutingEngine(nil)
	m.Routing.Stop(ctx)
	m.RoutingHealth.Stop(ctx)
}

func (m *Module) startQoS(ctx context.Context) {
	m.QoS.Start(ctx)
	service.SetGatexQoSAdmitter(newQoSAdmitterAdapter(m.QoS, m.Routing))
	service.SetGatexQoSWaitingTotalHook(m.QoS.LiveWaitingTotal)
	service.SetGatexAccountChangeHook(func(_ context.Context) { m.QoS.ScheduleChanged() })
	service.SetGatexQoSUsageMetaHook(func(hctx context.Context, rec service.GatexQoSUsageMetaRecord) {
		m.QoS.RecordUsageMeta(hctx, qos.UsageMetaRecord{
			RequestID:         rec.RequestID,
			QueueID:           rec.QueueID,
			QueueCode:         rec.QueueCode,
			BillingMultiplier: rec.BillingMultiplier,
		})
	})
}

func (m *Module) stopQoS(ctx context.Context) {
	service.SetGatexQoSUsageMetaHook(nil)
	service.SetGatexAccountChangeHook(nil)
	service.SetGatexQoSWaitingTotalHook(nil)
	service.SetGatexQoSAdmitter(nil)
	m.QoS.Stop(ctx)
}

func (m *Module) startCallTrace() {
	if m.CallTrace == nil {
		return
	}
	m.CallTrace.SetModeChangeHook(func(mode calltrace.SamplingMode) {
		service.SetGatexCallTraceSamplingMode(string(mode))
	})
	service.SetGatexCallTraceSlowThresholdMs(m.CallTrace.SlowThresholdMs())
	m.CallTrace.Start()
	service.SetGatexCallTraceSink(newCallTraceAdapter(m.CallTrace))
}

func (m *Module) stopCallTrace(ctx context.Context) {
	service.SetGatexCallTraceSink(nil)
	if m.CallTrace != nil {
		m.CallTrace.Stop(ctx)
	}
}

func (m *Module) stopRateLimits(ctx context.Context) {
	service.SetGatexRateLimiter(nil)
	m.RateLimits.Stop(ctx)
}

// setBodyAccess tells the usage service how stored request bodies are read; a
// nil fetcher disables the read endpoint.
func (m *Module) setBodyAccess(fetcher usage.BodyFetcher, teamAdminRead bool) {
	if m.Usage != nil {
		m.Usage.SetBodyAccess(usage.BodyAccess{Fetcher: fetcher, TeamAdminRead: teamAdminRead})
	}
}

// stopRequestLog stops the request log and flushes its writer (bounded, about
// 3s). The gateway chains were built once and keep the tap: after Stop it
// passes every request straight through. Clearing the hook only matters for
// chains built later (tests that build routers in one process).
func (m *Module) stopRequestLog(ctx context.Context) {
	if m.reqlog == nil {
		return
	}
	servermiddleware.SetGatexGatewayTap(nil)
	m.audit.Stop(ctx)
	m.reqlog.Stop(ctx)
	// The response store stops after it (stopResponses): a request still in
	// flight may hand over its record.
}

// RequestLogStats returns the request-log counters; ok is false while the
// feature is off.
func (m *Module) RequestLogStats() (stats reqlog.Stats, ok bool) {
	if m == nil || m.reqlog == nil {
		return reqlog.Stats{}, false
	}
	return m.reqlog.Stats(), true
}

// noCaptcha is the Captcha used unless Options.LoginCaptcha is challenge.
type noCaptcha struct{}

func (noCaptcha) Info(context.Context) httpapi.CaptchaInfo { return httpapi.CaptchaInfo{} }

func (noCaptcha) Verify(context.Context, service.CaptchaProof, string) error { return nil }

// publishLock is providers.Catalog over the catalog's publication helpers.
type publishLock struct{ db *sql.DB }

// WithPublishLock runs fn in a transaction holding catalog.LockPublish. fn
// undoes its own account write before it returns an error; the transaction
// then rolls back.
func (p publishLock) WithPublishLock(ctx context.Context, fn func(tx *sql.Tx) error) error {
	tx, err := p.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("gatex: provider edit: begin: %w", err)
	}
	if err := catalog.LockPublish(ctx, tx); err != nil {
		_ = tx.Rollback()
		return err
	}
	if err := fn(tx); err != nil {
		_ = tx.Rollback()
		return err
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("gatex: provider edit: commit: %w", err)
	}
	return nil
}

func (publishLock) PublishedCodesOnAccount(ctx context.Context, q catalog.Querier, accountID int64) (map[string]string, error) {
	return catalog.PublishedCodesOnAccount(ctx, q, accountID)
}
