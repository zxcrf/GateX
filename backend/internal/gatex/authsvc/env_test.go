//go:build integration

package authsvc_test

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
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

	dbent "github.com/Wei-Shaw/sub2api/ent"
	_ "github.com/Wei-Shaw/sub2api/ent/runtime"
	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/gatex/authsvc"
	"github.com/Wei-Shaw/sub2api/internal/gatex/domain"
	"github.com/Wei-Shaw/sub2api/internal/gatex/internal/testharness"
	"github.com/Wei-Shaw/sub2api/internal/gatex/session"
	"github.com/Wei-Shaw/sub2api/internal/gatex/store"
	"github.com/Wei-Shaw/sub2api/internal/repository"
	"github.com/Wei-Shaw/sub2api/internal/server/middleware"
	"github.com/Wei-Shaw/sub2api/internal/service"
)

const (
	sessionTTL = 7 * 24 * time.Hour
	goodPW     = "correct-horse-1"
)

type fakeSettings struct{ backend, binding atomic.Bool }

func (f *fakeSettings) IsBackendModeEnabled(context.Context) bool    { return f.backend.Load() }
func (f *fakeSettings) IsSessionBindingEnabled(context.Context) bool { return f.binding.Load() }

type fakeTotp struct {
	mu      sync.Mutex
	enabled map[int64]bool
}

func (f *fakeTotp) IsTotpEnabledForUser(_ context.Context, id int64) (bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.enabled[id], nil
}

func (f *fakeTotp) VerifyCode(_ context.Context, _ int64, code string) error {
	if code == "123456" {
		return nil
	}
	return service.ErrTotpInvalidCode
}

type env struct {
	t        *testing.T
	db       *testharness.DB
	st       *store.Store
	mr       *miniredis.Miniredis
	rdb      *redis.Client
	users    service.UserRepository
	auth     *service.AuthService
	refresh  service.RefreshTokenCache
	sessions *session.Store
	svc      *authsvc.Service
	emailSvc *service.EmailService
	settings *fakeSettings
	totp     *fakeTotp
	router   *gin.Engine
	rootTeam *domain.Team
	seq      int
}

func newEnv(t *testing.T, thr authsvc.ThrottleConfig) *env {
	t.Helper()
	db := testharness.New(t)
	mr := miniredis.RunT(t)
	rdb := redis.NewClient(&redis.Options{Addr: mr.Addr()})
	t.Cleanup(func() { _ = rdb.Close() })

	ent := dbent.NewClient(dbent.Driver(entsql.OpenDB(dialect.Postgres, db.DB)))
	t.Cleanup(func() { _ = ent.Close() })
	users := repository.NewUserRepository(ent, db.DB)
	refresh := repository.NewRefreshTokenCache(rdb)

	cfg := &config.Config{}
	cfg.JWT.Secret = "test-jwt-secret-test-jwt-secret-1234"
	cfg.JWT.AccessTokenExpireMinutes = 15
	cfg.JWT.RefreshTokenExpireDays = 7
	settingRepo := repository.NewSettingRepository(ent)
	settingSvc := service.NewSettingService(settingRepo, cfg)
	emailSvc := service.NewEmailService(settingRepo, repository.NewEmailCache(rdb))
	auth := service.NewAuthService(ent, users, nil, refresh, cfg, settingSvc, emailSvc, nil, nil, nil, nil, nil, nil)

	st := store.New(db.DB)
	sessions, err := session.New(rdb, sessionTTL)
	require.NoError(t, err)
	e := &env{t: t, db: db, st: st, mr: mr, rdb: rdb, users: users, auth: auth, refresh: refresh,
		sessions: sessions, emailSvc: emailSvc, settings: &fakeSettings{}, totp: &fakeTotp{enabled: map[int64]bool{}}}
	e.svc, err = authsvc.New(authsvc.Deps{Store: st, Sessions: sessions, Redis: rdb, Auth: auth, Users: users,
		Settings: e.settings, Totp: e.totp, RefreshTokens: refresh, Throttle: thr})
	require.NoError(t, err)

	gin.SetMode(gin.TestMode)
	r := gin.New()
	userSvc := service.NewUserService(users, nil, nil, nil)
	r.GET("/whoami", gin.HandlerFunc(middleware.NewJWTAuthMiddleware(auth, userSvc, nil, nil)), func(c *gin.Context) {
		sub, _ := middleware.GetAuthSubjectFromContext(c)
		c.JSON(http.StatusOK, gin.H{"user_id": sub.UserID})
	})
	e.router = r

	e.rootTeam, err = st.CreateRootTeam(context.Background(), "Root")
	require.NoError(t, err)
	t.Cleanup(func() { service.SetGatexTokenGuard(nil) })
	return e
}

func (e *env) team(parent int64, code string) *domain.Team {
	e.t.Helper()
	tm, err := e.st.CreateChildTeam(context.Background(), parent, code, code)
	require.NoError(e.t, err)
	return tm
}

func (e *env) hash(pw string) string {
	e.t.Helper()
	h, err := e.auth.HashPassword(pw)
	require.NoError(e.t, err)
	return h
}

// native inserts an upstream users row (random unusable password) and returns its id.
func (e *env) native(email, role string) int64 {
	e.t.Helper()
	var id int64
	require.NoError(e.t, e.db.QueryRow(
		`INSERT INTO gatex_gateway_users (email, password_hash, role) VALUES ($1,$2,$3) RETURNING id`,
		email, e.hash(fmt.Sprintf("unusable-%d-%s", time.Now().UnixNano(), email)), role).Scan(&id))
	return id
}

type person struct {
	User   *domain.User
	Member *domain.Member
}

// person creates a GateX user (password goodPW) with a first membership.
func (e *env) person(email string, team int64, role string) *person {
	e.t.Helper()
	u := &domain.User{Email: email, PasswordHash: e.hash(goodPW), DisplayName: email}
	m := e.join(u, team, role, "member")
	return &person{User: u, Member: m}
}

// join adds a membership (creating the user first when u.ID == 0). nativeRole is
// the upstream row's role ("member" means the normal upstream "user" role).
func (e *env) join(u *domain.User, team int64, role, nativeRole string) *domain.Member {
	e.t.Helper()
	e.seq++
	return e.joinAs(u, team, role, nativeRole, fmt.Sprintf("t%d-%d-%s", team, e.seq, u.Email))
}

// platformAdmin creates a genuine platform admin: a GateX person in the root
// team whose upstream row is role=admin with the person's real email.
func (e *env) platformAdmin(email string) *person {
	e.t.Helper()
	u := &domain.User{Email: email, PasswordHash: e.hash(goodPW), DisplayName: email}
	m := e.joinAs(u, e.rootTeam.ID, domain.RoleTeamAdmin, service.RoleAdmin, email)
	return &person{User: u, Member: m}
}

func (e *env) joinAs(u *domain.User, team int64, role, nativeRole, nativeEmail string) *domain.Member {
	e.t.Helper()
	if nativeRole == "member" {
		nativeRole = service.RoleUser
	}
	nid := e.native(nativeEmail, nativeRole)
	m := &domain.Member{TeamID: team, Role: role, NativeUserID: nid}
	err := e.st.WithTx(context.Background(), func(ctx context.Context) error {
		if u.ID == 0 {
			if err := e.st.CreateUser(ctx, u); err != nil {
				return err
			}
		}
		m.GatexUserID = u.ID
		return e.st.CreateMember(ctx, m)
	})
	require.NoError(e.t, err)
	return m
}

func (e *env) login(email, ip string) *authsvc.LoginResult {
	e.t.Helper()
	if ip == "" {
		ip = "203.0.113.7"
	}
	r, err := e.svc.Login(context.Background(), authsvc.LoginInput{Email: email, Password: goodPW, ClientIP: ip})
	require.NoError(e.t, err)
	return r
}

func (e *env) sel(token string, memberID int64) *authsvc.SelectTeamResult {
	e.t.Helper()
	r, err := e.svc.SelectTeam(context.Background(), token, authsvc.SelectTeamInput{MemberID: memberID})
	require.NoError(e.t, err)
	return r
}

// whoami sends the access token through the real JWT middleware.
func (e *env) whoami(access string) (int, int64) {
	req := httptest.NewRequest(http.MethodGet, "/whoami", nil)
	req.Header.Set("Authorization", "Bearer "+access)
	w := httptest.NewRecorder()
	e.router.ServeHTTP(w, req)
	var out struct {
		UserID int64 `json:"user_id"`
	}
	if w.Code == http.StatusOK {
		require.NoError(e.t, jsonUnmarshal(w.Body.Bytes(), &out))
	}
	return w.Code, out.UserID
}

func (e *env) setting(key, value string) {
	e.t.Helper()
	e.exec(`INSERT INTO settings (key, value) VALUES ($1,$2) ON CONFLICT (key) DO UPDATE SET value=EXCLUDED.value`, key, value)
}

func (e *env) refreshable(rt string) bool {
	_, err := e.auth.RefreshTokenPair(context.Background(), rt)
	return err == nil
}

func (e *env) exec(q string, args ...any) {
	e.t.Helper()
	_, err := e.db.Exec(q, args...)
	require.NoError(e.t, err)
}
