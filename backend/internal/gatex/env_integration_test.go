//go:build integration

package gatex_test

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"entgo.io/ent/dialect"
	entsql "entgo.io/ent/dialect/sql"
	"github.com/alicebob/miniredis/v2"
	"github.com/gin-gonic/gin"
	"github.com/redis/go-redis/v9"
	"github.com/stretchr/testify/require"
	"golang.org/x/crypto/bcrypt"

	dbent "github.com/Wei-Shaw/sub2api/ent"
	_ "github.com/Wei-Shaw/sub2api/ent/runtime"
	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/gatex"
	"github.com/Wei-Shaw/sub2api/internal/gatex/authsvc"
	"github.com/Wei-Shaw/sub2api/internal/gatex/bootstrap"
	"github.com/Wei-Shaw/sub2api/internal/gatex/httpapi"
	"github.com/Wei-Shaw/sub2api/internal/gatex/internal/testharness"
	"github.com/Wei-Shaw/sub2api/internal/gatex/sharedsession"
	"github.com/Wei-Shaw/sub2api/internal/middleware"
	"github.com/Wei-Shaw/sub2api/internal/pkg/usagestats"
	"github.com/Wei-Shaw/sub2api/internal/repository"
	servermiddleware "github.com/Wei-Shaw/sub2api/internal/server/middleware"
	"github.com/Wei-Shaw/sub2api/internal/service"
)

func TestMain(m *testing.M) { os.Exit(testharness.Run(m)) }

const (
	adminEmail = "admin@aistack.gatex"
	adminPW    = "admin-password-1"
	goodPW     = "correct-horse-1"
	totpCode   = "123456"
)

// testSettings serves both authsvc.Settings and teamsvc.Settings.
type testSettings struct{ backend, binding, ungrouped, register atomic.Bool }

func (s *testSettings) IsBackendModeEnabled(context.Context) bool    { return s.backend.Load() }
func (s *testSettings) IsSessionBindingEnabled(context.Context) bool { return s.binding.Load() }
func (s *testSettings) GetDefaultConcurrency(context.Context) int    { return 3 }
func (s *testSettings) IsUngroupedKeySchedulingAllowed(context.Context) bool {
	return s.ungrouped.Load()
}
func (s *testSettings) IsRegistrationEnabled(context.Context) bool { return s.register.Load() }

type testTotp struct {
	mu      sync.Mutex
	enabled map[int64]bool
}

func (f *testTotp) IsTotpEnabledForUser(_ context.Context, id int64) (bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.enabled[id], nil
}

func (f *testTotp) VerifyCode(_ context.Context, _ int64, code string) error {
	if code == totpCode {
		return nil
	}
	return service.ErrTotpInvalidCode
}

func (f *testTotp) set(id int64) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.enabled[id] = true
}

// noopCache stands in for the upstream auth cache and the billing cache (both
// need Redis plumbing the test does not exercise).
type noopCache struct{}

func (noopCache) InvalidateAuthCacheByKey(context.Context, string)    {}
func (noopCache) InvalidateAuthCacheByGroupID(context.Context, int64) {}
func (noopCache) InvalidateAuthCacheByUserID(context.Context, int64)  {}
func (noopCache) InvalidateUserBalance(context.Context, int64) error  { return nil }
func (noopCache) DeleteUserPlatformQuotaCache(context.Context, int64, string) error {
	return nil
}

// fakeStats is the batch usage source: cost = 1.5 per upstream id, so usage
// is attributable to exactly the ids the service asked for.
type fakeStats struct {
	mu    sync.Mutex
	asked [][]int64
}

func (f *fakeStats) GetBatchUserUsageStats(_ context.Context, ids []int64, _, _ time.Time) (map[int64]*usagestats.BatchUserUsageStats, error) {
	f.mu.Lock()
	f.asked = append(f.asked, append([]int64(nil), ids...))
	f.mu.Unlock()
	out := map[int64]*usagestats.BatchUserUsageStats{}
	for _, id := range ids {
		out[id] = &usagestats.BatchUserUsageStats{UserID: id, TotalActualCost: 1.5, TodayActualCost: 1.5}
	}
	return out, nil
}

type fakeCaptcha struct {
	provider  string
	extra     map[string]string
	lastProof atomic.Pointer[service.CaptchaProof]
	accept    atomic.Bool
	verified  atomic.Int32
}

func (f *fakeCaptcha) Info(context.Context) httpapi.CaptchaInfo {
	if f.provider == "" {
		return httpapi.CaptchaInfo{}
	}
	return httpapi.CaptchaInfo{Provider: f.provider, SiteKey: "site-key-1", Extra: f.extra}
}

func (f *fakeCaptcha) Verify(_ context.Context, p service.CaptchaProof, _ string) error {
	f.lastProof.Store(&p)
	f.verified.Add(1)
	if f.accept.Load() {
		return nil
	}
	return service.ErrTurnstileVerificationFailed
}

// failingUsers wraps the upstream user repository; once armed, every GetByID
// after the first Create fails with a plain (driver-looking) error, which hits
// the post-commit step of create-member.
type failingUsers struct {
	service.UserRepository
	armed   atomic.Bool
	created atomic.Bool
}

func (f *failingUsers) Create(ctx context.Context, u *service.User) error {
	err := f.UserRepository.Create(ctx, u)
	if err == nil {
		f.created.Store(true)
	}
	return err
}

func (f *failingUsers) GetByID(ctx context.Context, id int64) (*service.User, error) {
	if f.armed.Load() && f.created.Load() {
		return nil, errors.New("pq: connection refused to 10.1.2.3:5432 password=hunter2")
	}
	return f.UserRepository.GetByID(ctx, id)
}

type envOpts struct {
	noAdmin bool
	// viaSetup creates the admin and the root team the way internal/setup does
	// (bootstrap.CreateRoot in one transaction) instead of leaving it to the backfill.
	viaSetup bool
	pool     int
	opt      gatex.Options
	// noLoginLimit leaves the per-IP login route limiter out, so a test can reach
	// the login handler while Redis is down.
	noLoginLimit bool
	// catalogUpstream wires publication to upstream's real admin and channel
	// services over the test database (catalog.UpstreamServices).
	catalogUpstream bool
	// plans wires the subscription plans to upstream's real admin service
	// (group quota, key group) and subscription service.
	plans bool
	// shared turns the sign-in shared with AIStack on.
	shared bool
}

// aistackKey is AIStack's auth.signing_key under envOpts.shared.
const aistackKey = "aistack-signing-key-aistack-signing-key"

// sharedSession makes the database look like the shared one: AIStack's
// auth_refresh_tokens.
func sharedSession(t *testing.T, db *sql.DB) *sharedsession.Manager {
	t.Helper()
	_, err := db.Exec(`CREATE TABLE IF NOT EXISTS auth_refresh_tokens (id UUID PRIMARY KEY, user_id UUID NOT NULL REFERENCES users(id),
		token_hash BYTEA NOT NULL UNIQUE, auth_source TEXT NOT NULL, expires_at TIMESTAMPTZ NOT NULL, revoked_at TIMESTAMPTZ,
		created_at TIMESTAMPTZ NOT NULL, updated_at TIMESTAMPTZ NOT NULL)`)
	require.NoError(t, err)
	m, err := sharedsession.New(context.Background(), sharedsession.Config{Enabled: true, SigningKey: aistackKey,
		Issuer: sharedsession.DefaultIssuer, AccessTTL: sharedsession.DefaultAccessTTL, RefreshTTL: sharedsession.DefaultRefreshTTL,
		AccessCookie: sharedsession.DefaultAccessCookie, RefreshCookie: sharedsession.DefaultRefreshCookie, CookieSecure: true}, db)
	require.NoError(t, err)
	return m
}

type env struct {
	t          *testing.T
	db         *testharness.DB
	svcDB      *sql.DB
	rdb        *redis.Client
	mr         *miniredis.Miniredis
	settings   *testSettings
	totp       *testTotp
	captcha    *fakeCaptcha
	stats      *fakeStats
	users      service.UserRepository
	auth       *service.AuthService
	module     *gatex.Module
	upUsers    *failingUsers
	settingSvc *service.SettingService
	// subs is upstream's subscription service (envOpts.plans).
	subs   *service.SubscriptionService
	router *gin.Engine
	deps   gatex.ModuleDeps
	// jar holds each caller's cookies by the token it sends (envOpts.shared).
	// All session tokens are the same word: that entry is the last login's.
	jar map[string][]*http.Cookie
}

func newEnv(t *testing.T, eo envOpts) *env {
	t.Helper()
	db := testharness.New(t)
	pool := eo.pool
	if pool == 0 {
		pool = 24
	}
	svcDB, err := sql.Open("postgres", db.DSN)
	require.NoError(t, err)
	svcDB.SetMaxOpenConns(pool)
	t.Cleanup(func() { _ = svcDB.Close() })

	mr := miniredis.RunT(t)
	rdb := redis.NewClient(&redis.Options{Addr: mr.Addr()})
	t.Cleanup(func() { _ = rdb.Close() })

	ent := dbent.NewClient(dbent.Driver(entsql.OpenDB(dialect.Postgres, svcDB)))
	t.Cleanup(func() { _ = ent.Close() })
	users := repository.NewUserRepository(ent, svcDB)
	apiKeys := repository.NewAPIKeyRepository(ent, svcDB)
	redeem := repository.NewRedeemCodeRepository(ent)
	refresh := repository.NewRefreshTokenCache(rdb)

	cfg := &config.Config{}
	cfg.JWT.Secret = "test-jwt-secret-test-jwt-secret-1234"
	cfg.JWT.AccessTokenExpireMinutes = 15
	cfg.Ops.Enabled = true // the error log of the provider statistics counts as available
	cfg.JWT.RefreshTokenExpireDays = 7
	cfg.Database.MaxOpenConns = pool
	settingRepo := repository.NewSettingRepository(ent)
	settingSvc := service.NewSettingService(settingRepo, cfg)
	e0 := settingSvc
	emailSvc := service.NewEmailService(settingRepo, repository.NewEmailCache(rdb))
	auth := service.NewAuthService(ent, users, nil, refresh, cfg, settingSvc, emailSvc, nil, nil, nil, nil, nil, nil)
	userSvc := service.NewUserService(users, nil, nil, nil)
	cache := noopCache{}
	admin := service.NewAdminService(nil, users, nil, nil, nil, apiKeys, redeem, nil, nil, nil, nil, nil,
		cache, ent, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil)

	if !eo.noAdmin {
		h, err := bcrypt.GenerateFromPassword([]byte(adminPW), bcrypt.MinCost)
		require.NoError(t, err)
		if eo.viaSetup {
			tx, err := db.Begin()
			require.NoError(t, err)
			var id int64
			require.NoError(t, tx.QueryRow(`INSERT INTO gatex_gateway_users (email, password_hash, role) VALUES ($1,$2,'admin') RETURNING id`, adminEmail, string(h)).Scan(&id))
			_, err = bootstrap.CreateRoot(context.Background(), tx, bootstrap.RootInput{NativeUserID: id, Email: adminEmail, PasswordHash: string(h)})
			require.NoError(t, err)
			require.NoError(t, tx.Commit())
		} else {
			_, err = db.Exec(`INSERT INTO gatex_gateway_users (email, password_hash, role) VALUES ($1,$2,'admin')`, adminEmail, string(h))
			require.NoError(t, err)
		}
	}

	e := &env{t: t, db: db, svcDB: svcDB, rdb: rdb, mr: mr, settings: &testSettings{},
		totp: &testTotp{enabled: map[int64]bool{}}, captcha: &fakeCaptcha{}, stats: &fakeStats{}, users: users, auth: auth, settingSvc: e0}
	service.SetGatexTokenGuard(nil)
	t.Cleanup(func() { service.SetGatexTokenGuard(nil) })

	jwtAuth := gin.HandlerFunc(servermiddleware.NewJWTAuthMiddleware(auth, userSvc, nil, nil))
	adminAuth := gin.HandlerFunc(servermiddleware.NewAdminAuthMiddleware(auth, userSvc, nil, nil))
	loginLimit := middleware.NewRateLimiter(rdb).LimitWithOptions("gatex-login", 1000, time.Minute, middleware.RateLimitOptions{FailureMode: middleware.RateLimitFailClose})
	noop := func(c *gin.Context) { c.Next() }
	if eo.noLoginLimit {
		loginLimit = noop
	}
	// Same rule as upstream's BackendModeUserGuard, reading the test setting
	// (upstream's reads a process-wide 60s cache that tests cannot flip).
	backendGuard := func(c *gin.Context) {
		if role, _ := servermiddleware.GetUserRoleFromContext(c); e.settings.backend.Load() && role != "admin" {
			c.AbortWithStatusJSON(http.StatusForbidden, gin.H{"code": 403, "message": "Backend mode is active. User self-service is disabled."})
			return
		}
		c.Next()
	}

	eo.opt.Logger = nil
	if eo.shared {
		eo.opt.SharedSession = sharedSession(t, svcDB)
		e.jar = map[string][]*http.Cookie{}
		t.Cleanup(func() {
			servermiddleware.SetGatexMemberResolver(nil)
			service.SetGatexSharedSession(false)
		})
	}
	e.upUsers = &failingUsers{UserRepository: users}
	// The model catalog and the providers reach accounts through upstream's
	// admin service and account repository, as in production.
	accounts := service.NewAdminService(nil, nil, nil, repository.NewAdminAccountRepository(ent, svcDB, nil), nil, nil, nil, nil, nil, nil, nil, nil,
		nil, ent, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil)
	e.deps = gatex.ModuleDeps{
		Config: cfg, DB: svcDB, Redis: rdb, Users: e.upUsers, Admin: admin, Auth: auth, Settings: e.settings,
		APIKeys: apiKeys, AuthCache: cache, BillingCache: cache, Totp: e.totp, RefreshTokens: refresh,
		Dashboard: e.stats, RedeemCodes: redeem, Captcha: e.captcha, SystemSettings: settingSvc,
		Quotas: repository.NewUserPlatformQuotaServiceAdapter(repository.NewUserPlatformQuotaRepository(ent)), QuotaCache: cache,
		JWTAuth: jwtAuth, AdminAuth: adminAuth, LoginLimit: loginLimit, Heavy: noop, Global: noop, BackendModeGuard: backendGuard,
		AdminCompliance: servermiddleware.AdminComplianceGuard(settingSvc),
		Accounts:        accounts,
		Providers:       accounts,
	}
	// The platform admin's key import goes through upstream's key creation.
	keySvc := service.NewAPIKeyService(apiKeys, users, repository.NewGroupRepository(ent, svcDB), nil, nil, nil, &config.Config{})
	e.deps.KeyImporter = keySvc
	// External sync (envOpts.opt.ExternalSync) looks a key up and renames it
	// through upstream's key service.
	e.deps.KeyManager = keySvc
	if eo.catalogUpstream {
		e.deps.CatalogUpstream = newCatalogUpstream(cfg, ent, svcDB, users, apiKeys, redeem, cache)
	}
	if eo.plans {
		userSubs := repository.NewUserSubscriptionRepository(ent)
		e.deps.PlanAdmin = service.NewAdminService(cfg, users, repository.NewAdminGroupRepository(ent, svcDB), nil, nil, apiKeys, redeem, nil, nil, nil, nil, nil,
			cache, ent, nil, nil, userSubs, nil, nil, nil, nil, nil, nil, nil)
		e.subs = service.NewSubscriptionService(repository.NewGroupRepository(ent, svcDB), userSubs, nil, ent, cfg)
	}
	e.module, err = gatex.New(context.Background(), e.deps, eo.opt)
	require.NoError(t, err)
	if e.subs != nil {
		e.module.UseSubscriptions(e.subs)
	}

	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		e.module.Stop(ctx)
	})

	gin.SetMode(gin.TestMode)
	r := gin.New()
	require.NoError(t, e.module.RegisterRoutes(r))
	// Stand-ins for upstream routes protected by the real upstream middleware.
	r.GET("/api/v1/user/whoami", jwtAuth, func(c *gin.Context) {
		sub, _ := servermiddleware.GetAuthSubjectFromContext(c)
		c.JSON(http.StatusOK, gin.H{"user_id": sub.UserID})
	})
	r.GET("/api/v1/admin/ping", adminAuth, func(c *gin.Context) { c.JSON(http.StatusOK, gin.H{"ok": true}) })
	e.router = r
	return e
}

// reply is the decoded response envelope.
type reply struct {
	Status int
	Header http.Header
	Code   int             `json:"code"`
	Msg    string          `json:"message"`
	Reason string          `json:"reason"`
	Meta   map[string]any  `json:"metadata"`
	Data   json.RawMessage `json:"data"`
	raw    string
}

func (r *reply) into(t *testing.T, v any) {
	t.Helper()
	require.NoError(t, json.Unmarshal(r.Data, v), r.raw)
}

func (r *reply) field(t *testing.T, name string) any {
	t.Helper()
	var m map[string]any
	r.into(t, &m)
	return m[name]
}

func (r *reply) id(t *testing.T, name string) int64 {
	t.Helper()
	v, ok := r.field(t, name).(float64)
	require.True(t, ok, "%s in %s", name, r.raw)
	return int64(v)
}

type opt func(*http.Request)

func hdr(k, v string) opt { return func(r *http.Request) { r.Header.Set(k, v) } }

func (e *env) do(method, path, token string, body any, opts ...opt) *reply {
	e.t.Helper()
	var rdr *bytes.Reader
	switch b := body.(type) {
	case nil:
		rdr = bytes.NewReader(nil)
	case []byte:
		rdr = bytes.NewReader(b)
	case string:
		rdr = bytes.NewReader([]byte(b))
	default:
		raw, err := json.Marshal(body)
		require.NoError(e.t, err)
		rdr = bytes.NewReader(raw)
	}
	req := httptest.NewRequest(method, path, rdr)
	req.Header.Set("Content-Type", "application/json")
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	for _, o := range opts {
		o(req)
	}
	for _, ck := range e.jar[token] {
		req.AddCookie(ck)
	}
	w := httptest.NewRecorder()
	e.router.ServeHTTP(w, req)
	out := &reply{Status: w.Code, Header: w.Header(), raw: w.Body.String()}
	_ = json.Unmarshal(w.Body.Bytes(), out)
	if e.jar != nil {
		if set := w.Result().Cookies(); len(set) > 0 { //nolint:bodyclose // recorder
			e.jar[authsvc.SharedSessionToken] = set
		}
		var sel struct {
			AccessToken string `json:"access_token"`
		}
		if json.Unmarshal(out.Data, &sel) == nil && sel.AccessToken != "" {
			e.jar[sel.AccessToken] = e.jar[authsvc.SharedSessionToken]
		}
	}
	return out
}

const base = "/api/v1/gatex"

type session struct {
	gxs      string // GateX session
	jwt      string // upstream access token (after select-team)
	refresh  string
	memberID int64
	native   int64
	teamID   int64
}

func (e *env) login(email, pw string) *reply {
	return e.do("POST", base+"/auth/login", "", gin.H{"email": email, "password": pw})
}

func (e *env) loginOK(email, pw string) *session {
	e.t.Helper()
	r := e.login(email, pw)
	require.Equal(e.t, 200, r.Status, r.raw)
	var d struct {
		SessionToken string `json:"session_token"`
	}
	r.into(e.t, &d)
	require.NotEmpty(e.t, d.SessionToken)
	return &session{gxs: d.SessionToken}
}

func (e *env) memberships(s *session) []map[string]any {
	e.t.Helper()
	r := e.do("GET", base+"/auth/memberships", s.gxs, nil)
	require.Equal(e.t, 200, r.Status, r.raw)
	var ms []map[string]any
	r.into(e.t, &ms)
	return ms
}

func (e *env) selectTeam(s *session, memberID int64) *reply {
	return e.do("POST", base+"/auth/select-team", s.gxs, gin.H{"member_id": memberID})
}

func (e *env) selectOK(s *session, memberID int64) {
	e.t.Helper()
	r := e.selectTeam(s, memberID)
	require.Equal(e.t, 200, r.Status, r.raw)
	var d struct {
		AccessToken  string `json:"access_token"`
		RefreshToken string `json:"refresh_token"`
		User         struct {
			ID int64 `json:"id"`
		} `json:"user"`
		Member struct {
			ID           int64 `json:"id"`
			NativeUserID int64 `json:"native_user_id"`
		} `json:"member"`
		Team struct {
			ID int64 `json:"id"`
		} `json:"team"`
	}
	r.into(e.t, &d)
	require.Equal(e.t, d.User.ID, d.Member.NativeUserID)
	s.jwt, s.refresh, s.memberID, s.native, s.teamID = d.AccessToken, d.RefreshToken, memberID, d.User.ID, d.Team.ID
}

// admin logs in as the platform admin and selects the root membership.
func (e *env) admin() *session {
	e.t.Helper()
	s := e.loginOK(adminEmail, adminPW)
	ms := e.memberships(s)
	require.Len(e.t, ms, 1)
	mid, ok := ms[0]["member_id"].(float64)
	require.True(e.t, ok)
	e.selectOK(s, int64(mid))
	return s
}

func (e *env) createTeam(s *session, parent int64, code string) int64 {
	e.t.Helper()
	r := e.do("POST", base+"/team/teams", s.jwt, gin.H{"parent_id": parent, "code": code, "name": code})
	require.Equal(e.t, 201, r.Status, r.raw)
	return r.id(e.t, "id")
}

type created struct {
	MemberID     int64
	NativeUserID int64
	PersonID     int64
	Email        string
	TempPassword string
	NewPerson    bool
}

func (e *env) createMember(s *session, team int64, email, role string) created {
	e.t.Helper()
	r := e.do("POST", fmt.Sprintf("%s/team/teams/%d/members", base, team), s.jwt, gin.H{"email": email, "display_name": email, "role": role})
	require.Equal(e.t, 201, r.Status, r.raw)
	var d struct {
		Member struct {
			ID           int64 `json:"id"`
			NativeUserID int64 `json:"native_user_id"`
		} `json:"member"`
		Person struct {
			ID int64 `json:"id"`
		} `json:"person"`
		NewPerson    bool   `json:"new_person"`
		TempPassword string `json:"temp_password"`
	}
	r.into(e.t, &d)
	return created{MemberID: d.Member.ID, NativeUserID: d.Member.NativeUserID, PersonID: d.Person.ID, Email: email, TempPassword: d.TempPassword, NewPerson: d.NewPerson}
}

// firstLogin takes a new person through the forced password change.
func (e *env) firstLogin(c created) *session {
	e.t.Helper()
	s := e.loginOK(c.Email, c.TempPassword)
	r := e.selectTeam(s, c.MemberID)
	require.Equal(e.t, 403, r.Status, r.raw)
	require.Equal(e.t, "PASSWORD_CHANGE_REQUIRED", r.Reason)
	ch := e.do("POST", base+"/auth/change-password", s.gxs, gin.H{"old": c.TempPassword, "new": goodPW})
	require.Equal(e.t, 200, ch.Status, ch.raw)
	e.selectOK(s, c.MemberID)
	return s
}

func (e *env) whoami(jwt string) (int, int64) {
	r := e.do("GET", "/api/v1/user/whoami", jwt, nil)
	if r.Status != 200 {
		return r.Status, 0
	}
	var v struct {
		UserID int64 `json:"user_id"`
	}
	require.NoError(e.t, json.Unmarshal([]byte(r.raw), &v))
	return r.Status, v.UserID
}

func (e *env) count(q string, args ...any) int {
	e.t.Helper()
	var n int
	require.NoError(e.t, e.db.QueryRow(q, args...).Scan(&n))
	return n
}

func (e *env) balance(native int64) float64 {
	e.t.Helper()
	var b float64
	require.NoError(e.t, e.db.QueryRow(`SELECT balance FROM gatex_gateway_users WHERE id=$1`, native).Scan(&b))
	return b
}

// rdbPressure records one failed login for an email in the throttle's own
// counter, to reach the challenge threshold without 50 bcrypt rounds.
func (e *env) rdbPressure(email string) {
	e.t.Helper()
	_ = e.login(email, "wrong-password-"+fmt.Sprint(time.Now().UnixNano()))
}

// restart builds a second module over the same database and Redis, as a
// process restart would (the first one keeps running, like a second instance).
func (e *env) restart() *gatex.Module {
	e.t.Helper()
	return e.replica(gatex.Options{DrainInterval: time.Hour})
}

// replica builds another module over the same database and Redis with opt, as
// a second process instance of a rolling deployment would.
func (e *env) replica(opt gatex.Options) *gatex.Module {
	e.t.Helper()
	m, err := gatex.New(context.Background(), e.deps, opt)
	require.NoError(e.t, err)
	if e.subs != nil {
		m.UseSubscriptions(e.subs)
	}
	e.t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		m.Stop(ctx)
	})
	return m
}
