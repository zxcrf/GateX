package gatex

import (
	"context"
	"database/sql"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/google/wire"
	"github.com/redis/go-redis/v9"
	"github.com/spf13/viper"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/gatex/aistack"
	"github.com/Wei-Shaw/sub2api/internal/gatex/catalog"
	"github.com/Wei-Shaw/sub2api/internal/gatex/externalsync"
	"github.com/Wei-Shaw/sub2api/internal/gatex/httpapi"
	"github.com/Wei-Shaw/sub2api/internal/gatex/jobs"
	"github.com/Wei-Shaw/sub2api/internal/gatex/logmirror"
	"github.com/Wei-Shaw/sub2api/internal/gatex/opsagent"
	"github.com/Wei-Shaw/sub2api/internal/gatex/pauseprobe"
	"github.com/Wei-Shaw/sub2api/internal/gatex/providers"
	"github.com/Wei-Shaw/sub2api/internal/gatex/reqlog"
	"github.com/Wei-Shaw/sub2api/internal/gatex/sharedsession"
	"github.com/Wei-Shaw/sub2api/internal/gatex/tasktag"
	"github.com/Wei-Shaw/sub2api/internal/handler"
	"github.com/Wei-Shaw/sub2api/internal/middleware"
	"github.com/Wei-Shaw/sub2api/internal/repository"
	"github.com/Wei-Shaw/sub2api/internal/server"
	servermiddleware "github.com/Wei-Shaw/sub2api/internal/server/middleware"
	"github.com/Wei-Shaw/sub2api/internal/service"
)

// ServerProviderSet replaces server.ProviderSet: the router provider depends on
// the module, so the dependency graph builds the module (guard installed,
// backfill done) before any route exists.
var ServerProviderSet = wire.NewSet(
	ProvideModule,
	ProvideRouter,
	server.ProvideHTTPServer,
)

// LoginCaptchaKey is the config key of the login CAPTCHA mode (config.yaml
// gatex.login_captcha, or env GATEX_LOGIN_CAPTCHA): off, challenge or math (see
// LoginCaptchaMode). Default math; read once at startup from the process-wide
// viper that config.Load populates.
const LoginCaptchaKey = "gatex.login_captcha"

// LoginCaptchaExpireKey is the lifetime of a math challenge (gatex.login_captcha_expire,
// env GATEX_LOGIN_CAPTCHA_EXPIRE, a Go duration WITH a unit, 30s to 10m; see
// ParseLoginCaptchaExpire). Default 2m; math mode only.
const LoginCaptchaExpireKey = "gatex.login_captcha_expire"

// HigressImportKey switches the Higress import on (gatex.higress_import.enabled,
// env GATEX_HIGRESS_IMPORT_ENABLED). Default false: no /admin/higress-import
// routes and no 「Higress 迁移」 menu. Read once at startup.
const HigressImportKey = "gatex.higress_import.enabled"

// LoadHigressImport reads HigressImportKey: true only when it is set to true.
func LoadHigressImport(v *viper.Viper) bool {
	return v != nil && v.GetBool(HigressImportKey)
}

// JobsWorkerEnabledKey switches the job workers and the schedule dispatcher
// (gatex.jobs.worker_enabled, env GATEX_JOBS_WORKER_ENABLED). It defaults to
// true; false keeps the queue usable for inserts only, for a future split
// between gateway replicas and worker replicas.
const JobsWorkerEnabledKey = "gatex.jobs.worker_enabled"

// LoadJobsWorkerEnabled reads JobsWorkerEnabledKey with its documented default.
func LoadJobsWorkerEnabled(v *viper.Viper) bool {
	if v == nil || !v.IsSet(JobsWorkerEnabledKey) {
		return true
	}
	return v.GetBool(JobsWorkerEnabledKey)
}

// Retention keys bound the growth of river_job. They are explicit so an
// operator can raise the window for audit, not silent defaults.
const (
	JobsCompletedRetentionKey = "gatex.jobs.completed_retention"
	JobsDiscardedRetentionKey = "gatex.jobs.discarded_retention"
)

// LoadJobRetention reads a retention duration, falling back to the default.
func LoadJobRetention(v *viper.Viper, key string, fallback time.Duration) time.Duration {
	if v != nil {
		if d := v.GetDuration(key); d > 0 {
			return d
		}
	}
	return fallback
}

// UsageRollupBackfillKey switches the one-shot cold-start backfill of the usage
// rollup (gatex.usage.auto_backfill_on_startup, env
// GATEX_USAGE_AUTO_BACKFILL_ON_STARTUP, docs/gatex/design/usage-rollup.md).
// Default true: a deployment that upgrades with months of usage_logs should
// have its report filled without an operator Backfill. It only runs on a
// genuinely cold start (both rollup tables empty, no claim yet), replays only
// the days usage_logs still holds, and never blocks startup; set it false to
// leave the history to the schedules alone.
const UsageRollupBackfillKey = "gatex.usage.auto_backfill_on_startup"

// LoadUsageRollupBackfill reads UsageRollupBackfillKey with its documented
// default (on).
func LoadUsageRollupBackfill(v *viper.Viper) bool {
	if v == nil || !v.IsSet(UsageRollupBackfillKey) {
		return true
	}
	return v.GetBool(UsageRollupBackfillKey)
}

// UsageRollupReadKey switches the three-layer operations-report read path
// (gatex.usage.hourly_rollup_enabled, env GATEX_USAGE_HOURLY_ROLLUP_ENABLED,
// #180). Default true: the closed slices are read from the rollup and only the
// open hour, its 10m delay and any hole fall back to usage_logs. Set it false to
// put every report read back on the raw table with no behaviour change, the
// one-way fallback for a rolling upgrade.
const UsageRollupReadKey = "gatex.usage.hourly_rollup_enabled"

// LoadUsageRollupRead reads UsageRollupReadKey with its documented default (on).
func LoadUsageRollupRead(v *viper.Viper) bool {
	if v == nil || !v.IsSet(UsageRollupReadKey) {
		return true
	}
	return v.GetBool(UsageRollupReadKey)
}

// moduleStartTimeout bounds the construction-time database work (backfill).
const moduleStartTimeout = 2 * time.Minute

// ProvideModule builds the module from the real upstream services.
func ProvideModule(
	cfg *config.Config,
	db *sql.DB,
	rdb *redis.Client,
	users service.UserRepository,
	admin service.AdminService,
	authService *service.AuthService,
	settings *service.SettingService,
	apiKeys service.APIKeyRepository,
	authCache service.APIKeyAuthCacheInvalidator,
	billingCache *service.BillingCacheService,
	totp *service.TotpService,
	refreshTokens service.RefreshTokenCache,
	dashboard *service.DashboardService,
	redeemCodes service.RedeemCodeRepository,
	quotas service.UserPlatformQuotaRepository,
	quotaCache service.BillingCache,
	jwtAuth servermiddleware.JWTAuthMiddleware,
	adminAuth servermiddleware.AdminAuthMiddleware,
	auditLog servermiddleware.AuditLogMiddleware,
	channels *service.ChannelService,
	accountTest *service.AccountTestService,
	rateLimit *service.RateLimitService,
	accountRepo service.AccountRepository,
	apiKeyService *service.APIKeyService,
) (*Module, error) {
	ctx, cancel := context.WithTimeout(context.Background(), moduleStartTimeout)
	defer cancel()
	mode, err := ParseLoginCaptchaMode(viper.GetString(LoginCaptchaKey))
	if err != nil {
		return nil, err
	}
	captchaExpire, err := ParseLoginCaptchaExpire(viper.GetString(LoginCaptchaExpireKey))
	if err != nil {
		return nil, err
	}
	// Switched on but misconfigured stops the server: people would otherwise
	// fail one sign-in at a time.
	sharedCfg, err := sharedsession.LoadConfig(viper.GetViper())
	if err != nil {
		return nil, err
	}
	shared, err := sharedsession.New(ctx, sharedCfg, db)
	if err != nil {
		return nil, err
	}
	aistackCfg, err := aistack.LoadConfig(viper.GetViper())
	if err != nil {
		return nil, err
	}
	aistackClient, err := aistack.New(aistackCfg)
	if err != nil {
		return nil, err
	}
	if d := viper.GetDuration("gatex.qos.strong_sticky_wait_timeout"); d > 0 {
		service.SetGatexStrongStickyWaitTimeout(d)
	}
	extSyncCfg, err := externalsync.LoadConfig(viper.GetViper())
	if err != nil {
		return nil, err
	}
	var extSyncLimit gin.HandlerFunc
	if extSyncCfg.Enabled && rdb != nil {
		extSyncLimit = httpapi.NewExternalSyncRateLimit(
			externalSyncRateAllower{rl: middleware.NewRateLimiter(rdb)},
			extSyncCfg.EffectiveRateLimitRPM(),
		)
	}
	panel := servermiddleware.NewPanelRateLimiter(rdb, settings)
	// Publication writes a composite group, which upstream refuses in simple
	// mode: there the catalog stays read/write but cannot publish.
	var catalogUp catalog.Upstream
	if cfg.RunMode != config.RunModeSimple && channels != nil {
		catalogUp = catalog.UpstreamServices{Admin: admin, Channels: channels}
	}
	// The pause probe: upstream's connection test, the rate-limit service's
	// GateX clears (service/gatex_pause_probe.go), the account repository.
	var probeTester pauseprobe.Tester
	var probeClearer pauseprobe.Clearer
	var probeAccounts pauseprobe.Accounts
	if accountTest != nil && rateLimit != nil && accountRepo != nil {
		probeTester, probeClearer, probeAccounts = accountTest, rateLimit, accountRepo
	}
	var providerRecoveryCleaner providers.RecoveryCacheCleaner
	if rateLimit != nil {
		providerRecoveryCleaner = rateLimit
	}
	var userRPM httpapi.UserRPMReader
	if rdb != nil {
		userRPM = repository.NewUserRPMCache(rdb)
	}
	return New(ctx, ModuleDeps{
		Config: cfg, DB: db, Redis: rdb,
		Users: users, Admin: admin, Auth: authService, Settings: settings, APIKeys: apiKeys, KeyImporter: apiKeyService, KeyManager: apiKeyService,
		AuthCache: authCache, BillingCache: billingCache, Totp: totp, RefreshTokens: refreshTokens,
		Dashboard: dashboard, RedeemCodes: redeemCodes, Quotas: quotas, QuotaCache: quotaCache,
		Accounts:                admin,
		CatalogUpstream:         catalogUp,
		PlanAdmin:               admin,
		Providers:               admin,
		ProviderRecoveryCleaner: providerRecoveryCleaner,
		ModelFetcher:            accountTest,
		// The provider list shows each account's in-flight requests, read from
		// the same Redis slots the gateway's concurrency limiter keeps.
		AccountLoad:          service.NewConcurrencyService(repository.ProvideConcurrencyCache(rdb, cfg)),
		UserRPM:              userRPM,
		ProbeTester:          probeTester,
		ProbeClearer:         probeClearer,
		ProbeAccounts:        probeAccounts,
		Captcha:              &captchaAdapter{auth: authService, settings: settings},
		SystemSettings:       settings,
		CanonicalizeSettings: settings,
		JWTAuth:              gin.HandlerFunc(jwtAuth),
		AdminAuth:            gin.HandlerFunc(adminAuth),
		AuditLog:             gin.HandlerFunc(auditLog),
		LoginLimit: middleware.NewRateLimiter(rdb).LimitWithOptions("gatex-login", 20, time.Minute, middleware.RateLimitOptions{
			FailureMode: middleware.RateLimitFailClose,
		}),
		ExternalSyncLimit: extSyncLimit,
		Heavy:             panel.Heavy(),
		// Upstream's compliance guard; the platform admin's acknowledgement is
		// recorded at initialization (bootstrap/compliance.go).
		AdminCompliance:  servermiddleware.AdminComplianceGuard(settings),
		Global:           panel.Global(),
		BackendModeGuard: servermiddleware.BackendModeUserGuard(settings),
	}, Options{LoginCaptcha: mode, LoginCaptchaExpire: captchaExpire,
		Jobs: jobs.Options{
			Enabled:       true,
			WorkerEnabled: LoadJobsWorkerEnabled(viper.GetViper()),
			// The LISTEN pool connects directly to PostgreSQL with pgx while the
			// queue keeps using the shared lib/pq pool.
			ListenerDSN:        cfg.Database.DSN(),
			CompletedRetention: LoadJobRetention(viper.GetViper(), JobsCompletedRetentionKey, jobs.DefaultCompletedRetention),
			DiscardedRetention: LoadJobRetention(viper.GetViper(), JobsDiscardedRetentionKey, jobs.DefaultDiscardedRetention),
		},
		RequestLog: reqlog.LoadConfig(viper.GetViper()),
		UsageRollup: UsageRollupOptions{
			AutoBackfillOnStartup: LoadUsageRollupBackfill(viper.GetViper()),
			ReadEnabled:           LoadUsageRollupRead(viper.GetViper()),
		},
		TaskTag:       tasktag.LoadConfig(viper.GetViper()),
		LogMirror:     logmirror.LoadConfig(viper.GetViper()),
		HigressImport: LoadHigressImport(viper.GetViper()),
		ExternalSync:  extSyncCfg,
		SharedSession: shared,
		AIStack:       aistackClient,
		OpsAgent:      opsagent.LoadConfig(viper.GetViper())})
}

// ProvideRouter is server.ProvideRouter plus the GateX routes. Depending on the
// module is what orders the guard installation before route registration.
func ProvideRouter(
	m *Module,
	cfg *config.Config,
	handlers *handler.Handlers,
	jwtAuth servermiddleware.JWTAuthMiddleware,
	optionalJWTAuth servermiddleware.OptionalJWTAuthMiddleware,
	adminAuth servermiddleware.AdminAuthMiddleware,
	apiKeyAuth servermiddleware.APIKeyAuthMiddleware,
	auditLog servermiddleware.AuditLogMiddleware,
	stepUpAuth servermiddleware.StepUpAuthMiddleware,
	apiKeyService *service.APIKeyService,
	subscriptionService *service.SubscriptionService,
	opsService *service.OpsService,
	settingService *service.SettingService,
	compositeResolver *service.CompositeRouteResolver,
	redisClient *redis.Client,
) (*gin.Engine, error) {
	m.UseOpsRuntime(opsService)
	if subscriptionService != nil {
		m.UseSubscriptions(subscriptionService)
	}
	r := server.ProvideRouter(cfg, handlers, jwtAuth, optionalJWTAuth, adminAuth, apiKeyAuth, auditLog, stepUpAuth,
		apiKeyService, subscriptionService, opsService, settingService, compositeResolver, redisClient)
	if err := m.RegisterRoutes(r); err != nil {
		return nil, err
	}
	return r, nil
}

// captchaAdapter reuses upstream's CAPTCHA verifier and settings.
type captchaAdapter struct {
	auth     *service.AuthService
	settings *service.SettingService
}

func (a *captchaAdapter) Verify(ctx context.Context, proof service.CaptchaProof, ip string) error {
	return a.auth.VerifyCaptcha(ctx, proof, ip)
}

// Info reports the configured provider and its PUBLIC identifiers only.
func (a *captchaAdapter) Info(ctx context.Context) httpapi.CaptchaInfo {
	cfg, err := a.settings.GetCaptchaProviderConfig(ctx)
	if err != nil {
		return httpapi.CaptchaInfo{}
	}
	switch {
	case cfg.Tencent.Enabled:
		return httpapi.CaptchaInfo{Provider: "tencent", SiteKey: cfg.Tencent.AppID, Extra: map[string]string{"region": cfg.Tencent.Region}}
	case cfg.Aliyun.Enabled:
		info := httpapi.CaptchaInfo{Provider: "aliyun", Extra: map[string]string{"scene_id": cfg.Aliyun.SceneID, "region": cfg.Aliyun.Region}}
		if ps, err := a.settings.GetPublicSettings(ctx); err == nil && ps != nil {
			info.Extra["prefix"] = ps.AliyunCaptchaPrefix
		}
		return info
	case cfg.TurnstileEnabled:
		info := httpapi.CaptchaInfo{Provider: "turnstile"}
		if ps, err := a.settings.GetPublicSettings(ctx); err == nil && ps != nil {
			info.SiteKey = ps.TurnstileSiteKey
		}
		return info
	}
	return httpapi.CaptchaInfo{}
}

type externalSyncRateAllower struct {
	rl *middleware.RateLimiter
}

func (a externalSyncRateAllower) Allow(ctx context.Context, key string, limit int, window time.Duration) (bool, time.Duration, error) {
	res, err := a.rl.Allow(ctx, key, limit, window)
	if err != nil {
		return false, 0, err
	}
	return res.Allowed, res.RetryAfter, nil
}
