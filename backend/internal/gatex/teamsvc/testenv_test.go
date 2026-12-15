//go:build integration

package teamsvc_test

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"runtime"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"entgo.io/ent/dialect"
	entsql "entgo.io/ent/dialect/sql"
	"github.com/stretchr/testify/require"
	"golang.org/x/crypto/bcrypt"

	dbent "github.com/Wei-Shaw/sub2api/ent"
	_ "github.com/Wei-Shaw/sub2api/ent/runtime" // registers ent hooks and interceptors (soft delete)
	"github.com/Wei-Shaw/sub2api/internal/gatex/authsvc"
	"github.com/Wei-Shaw/sub2api/internal/gatex/domain"
	"github.com/Wei-Shaw/sub2api/internal/gatex/internal/testharness"
	"github.com/Wei-Shaw/sub2api/internal/gatex/store"
	"github.com/Wei-Shaw/sub2api/internal/gatex/teamsvc"
	"github.com/Wei-Shaw/sub2api/internal/repository"
	"github.com/Wei-Shaw/sub2api/internal/service"
)

func TestMain(m *testing.M) { os.Exit(testharness.Run(m)) }

// fakeSessions records RevokeAllUserSessions (a real AuthService needs Redis
// and half the application; the contract is a single call).
type fakeSessions struct {
	mu   sync.Mutex
	ids  []int64
	fail error
}

func (f *fakeSessions) RevokeAllUserSessions(ctx context.Context, id int64) error {
	// Like the real one (Redis), it does nothing for a cancelled context.
	if err := ctx.Err(); err != nil {
		return err
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.fail != nil {
		return f.fail
	}
	f.ids = append(f.ids, id)
	return nil
}

func (f *fakeSessions) revoked(id int64) int {
	f.mu.Lock()
	defer f.mu.Unlock()
	n := 0
	for _, v := range f.ids {
		if v == id {
			n++
		}
	}
	return n
}

type fakeSettings struct {
	n                         int
	ungrouped, register, back bool
}

func (f fakeSettings) GetDefaultConcurrency(context.Context) int            { return f.n }
func (f fakeSettings) IsUngroupedKeySchedulingAllowed(context.Context) bool { return f.ungrouped }
func (f fakeSettings) IsRegistrationEnabled(context.Context) bool           { return f.register }
func (f fakeSettings) IsBackendModeEnabled(context.Context) bool            { return f.back }

// fakeCache stands in for the upstream auth cache invalidator and the billing
// cache; the real ones need Redis.
type fakeCache struct {
	mu      sync.Mutex
	users   []int64
	balance []int64
	keys    []string // InvalidateAuthCacheByKey calls
	quota   []string // DeleteUserPlatformQuotaCache calls, "userID/platform"
	// quotaErr fails every quota invalidation (the write itself must still stand).
	quotaErr error
}

func (f *fakeCache) DeleteUserPlatformQuotaCache(_ context.Context, userID int64, platform string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.quota = append(f.quota, fmt.Sprintf("%d/%s", userID, platform))
	return f.quotaErr
}

// takeQuota returns and clears the recorded quota invalidations.
func (f *fakeCache) takeQuota() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := f.quota
	f.quota = nil
	return out
}

func (f *fakeCache) InvalidateAuthCacheByKey(_ context.Context, key string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.keys = append(f.keys, key)
}

func (f *fakeCache) keyInvalidations(key string) int {
	f.mu.Lock()
	defer f.mu.Unlock()
	n := 0
	for _, k := range f.keys {
		if k == key {
			n++
		}
	}
	return n
}
func (f *fakeCache) InvalidateAuthCacheByGroupID(context.Context, int64) {}
func (f *fakeCache) InvalidateAuthCacheByUserID(_ context.Context, id int64) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.users = append(f.users, id)
}
func (f *fakeCache) InvalidateUserBalance(_ context.Context, id int64) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.balance = append(f.balance, id)
	return nil
}
func (f *fakeCache) userInvalidations(id int64) int {
	f.mu.Lock()
	defer f.mu.Unlock()
	n := 0
	for _, v := range f.users {
		if v == id {
			n++
		}
	}
	return n
}

// fakePeople stands in for authsvc.Service (faithful to the contract used by
// the unit-level tests; one integration test wires the real one).
type fakePeople struct {
	untouched bool // ForceLogout reports a genuine admin row it could not rotate
	mu        sync.Mutex
	ids       []int64
	resets    []int64
	st        *store.Store
	users     service.UserRepository

	// resetBefore fails AdminResetPassword before anything is stored; resetAfter
	// fails it after the hash was stored (as authsvc.PasswordChangedError).
	resetBefore, resetAfter error
	// afterStore runs right after AdminResetPassword stored the hash;
	// onForceLogout runs at the start of ForceLogout.
	afterStore, onForceLogout func()
}

func (f *fakePeople) HoldsPlatformAdminRow(ctx context.Context, id int64) (bool, error) {
	ms, err := f.st.ListMembersByUser(ctx, id, store.AllStatuses)
	if err != nil {
		return false, err
	}
	for _, m := range ms {
		u, err := f.users.GetByID(ctx, m.NativeUserID)
		if err != nil {
			continue
		}
		if ok, err := authsvc.IsPlatformAdminRow(ctx, f.st, u); err != nil || ok {
			return ok, err
		}
	}
	return false, nil
}

func (f *fakePeople) ForceLogout(ctx context.Context, id int64) (authsvc.ForceLogoutResult, error) {
	if err := ctx.Err(); err != nil {
		return authsvc.ForceLogoutResult{}, err
	}
	if f.onForceLogout != nil {
		f.onForceLogout()
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	f.ids = append(f.ids, id)
	return authsvc.ForceLogoutResult{AdminRowUntouched: f.untouched}, nil
}

func (f *fakePeople) AdminResetPassword(ctx context.Context, id int64, pw string, mustChange bool) error {
	if f.resetBefore != nil {
		return f.resetBefore
	}
	h, err := bcrypt.GenerateFromPassword([]byte(pw), bcrypt.MinCost)
	if err != nil {
		return err
	}
	if err := f.st.SetUserPassword(ctx, id, string(h), mustChange); err != nil {
		return err
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	f.resets = append(f.resets, id)
	if f.afterStore != nil {
		f.afterStore()
	}
	if f.resetAfter != nil {
		// The real service's contract: a failure after the hash was stored.
		return &authsvc.PasswordChangedError{Err: f.resetAfter}
	}
	f.ids = append(f.ids, id)
	return nil
}

// flakyUsers wraps the real upstream repository for failure injection.
type flakyUsers struct {
	teamsvc.UserRepository
	adjusts      atomic.Int32
	failAdjustAt int32 // 1-based call number to fail; 0 = never
	// onCreate, when set, runs inside CreateMember's transaction, after the
	// membership locks were taken and before the upstream row is inserted.
	onCreate func(ctx context.Context, u *service.User)
	afterGet func(n int)
	gets     atomic.Int32
}

// afterGet, when set, runs after every GetByID with the 1-based call number.
func (f *flakyUsers) GetByID(ctx context.Context, id int64) (*service.User, error) {
	u, err := f.UserRepository.GetByID(ctx, id)
	if f.afterGet != nil {
		f.afterGet(int(f.gets.Add(1)))
	}
	return u, err
}

func (f *flakyUsers) Create(ctx context.Context, u *service.User) error {
	if f.onCreate != nil {
		f.onCreate(ctx, u)
	}
	return f.UserRepository.Create(ctx, u)
}

func (f *flakyUsers) AdjustBalance(ctx context.Context, id int64, d float64) (service.BalanceChange, error) {
	if n := f.adjusts.Add(1); f.failAdjustAt != 0 && n == f.failAdjustAt {
		return service.BalanceChange{}, errors.New("injected adjust failure")
	}
	return f.UserRepository.AdjustBalance(ctx, id, d)
}

// flakyAdmin fails DeleteUser for chosen upstream ids.
type flakyAdmin struct {
	service.AdminService
	mu         sync.Mutex
	failDelete map[int64]bool
	// beforeUpdate runs before every UpdateUser; a non-nil error aborts the call.
	// afterUpdate runs after a successful one.
	beforeUpdate func(id int64, in *service.UpdateUserInput) error
	afterUpdate  func(id int64, in *service.UpdateUserInput)
}

func (f *flakyAdmin) UpdateUser(ctx context.Context, id int64, in *service.UpdateUserInput) (*service.User, error) {
	f.mu.Lock()
	before, after := f.beforeUpdate, f.afterUpdate
	f.mu.Unlock()
	if before != nil {
		if err := before(id, in); err != nil {
			return nil, err
		}
	}
	u, err := f.AdminService.UpdateUser(ctx, id, in)
	if err == nil && after != nil {
		after(id, in)
	}
	return u, err
}

func (f *flakyAdmin) setHooks(before func(int64, *service.UpdateUserInput) error, after func(int64, *service.UpdateUserInput)) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.beforeUpdate, f.afterUpdate = before, after
}

func (f *flakyAdmin) DeleteUser(ctx context.Context, id int64) error {
	f.mu.Lock()
	bad := f.failDelete[id]
	f.mu.Unlock()
	if bad {
		return errors.New("injected delete failure")
	}
	return f.AdminService.DeleteUser(ctx, id)
}

type env struct {
	t        *testing.T
	db       *testharness.DB
	st       *store.Store
	client   *dbent.Client
	users    service.UserRepository
	apiKeys  service.APIKeyRepository
	flaky    *flakyUsers
	admin    *flakyAdmin
	sessions *fakeSessions
	cache    *fakeCache
	settings *fakeSettings
	people   *fakePeople
	svc      *teamsvc.Service
	redeem   service.RedeemCodeRepository
	root     *domain.Team
	rootAdm  teamsvc.Actor // platform actor (upstream admin row)
	adminNID int64
}

func newEnv(t *testing.T) *env { return newEnvPool(t, 0) }

// newEnvPool builds the environment with the service stack (store, ent client,
// upstream repositories) on a pool limited to `pool` connections (0 = unlimited);
// the test's own queries (e.db) use a separate unlimited pool.
func newEnvPool(t *testing.T, pool int) *env {
	t.Helper()
	db := testharness.New(t)
	svcDB := db.DB
	if pool > 0 {
		lim, err := sql.Open("postgres", db.DSN)
		require.NoError(t, err)
		lim.SetMaxOpenConns(pool)
		t.Cleanup(func() { _ = lim.Close() })
		svcDB = lim
	}
	st := store.New(svcDB)
	client := dbent.NewClient(dbent.Driver(entsql.OpenDB(dialect.Postgres, svcDB)))
	users := repository.NewUserRepository(client, svcDB)
	apiKeys := repository.NewAPIKeyRepository(client, svcDB)
	redeem := repository.NewRedeemCodeRepository(client)
	e := &env{t: t, db: db, st: st, client: client, users: users, apiKeys: apiKeys,
		redeem: redeem, sessions: &fakeSessions{}, cache: &fakeCache{}, people: &fakePeople{st: st, users: users}, settings: &fakeSettings{n: 3}}
	// The real upstream admin service on the real repositories; only the
	// collaborators that need Redis or the full application are nil/faked.
	realAdmin := service.NewAdminService(nil, users, nil, nil, nil, apiKeys, redeem, nil, nil, nil, nil, nil,
		e.cache, client, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil)
	e.admin = &flakyAdmin{AdminService: realAdmin, failDelete: map[int64]bool{}}
	e.flaky = &flakyUsers{UserRepository: users}
	svc, err := teamsvc.New(st, teamsvc.WithTestPasswordCost(teamsvc.Deps{
		Users: e.flaky, Admin: e.admin, Sessions: e.sessions, Settings: e.settings,
		APIKeys: apiKeys, AuthCache: e.cache, BillingCache: e.cache, PersonSessions: e.people, RedeemCodes: redeem,
		// upstream's real quota repository; only the cache is recorded
		Quotas:     repository.NewUserPlatformQuotaServiceAdapter(repository.NewUserPlatformQuotaRepository(client)),
		QuotaCache: e.cache,
	}, bcrypt.MinCost))
	require.NoError(t, err)
	e.svc = svc

	bg := context.Background()
	root, err := st.CreateRootTeam(bg, "Root")
	require.NoError(t, err)
	e.root = root
	// platform admin: real upstream admin row + GateX user + root membership
	admin := &service.User{Email: "admin@aistack.gatex", PasswordHash: "x", Role: service.RoleAdmin, Status: service.StatusActive, Concurrency: 5}
	require.NoError(t, st.WithTx(bg, func(ctx context.Context) error {
		if err := users.Create(ctx, admin); err != nil {
			return err
		}
		u := &domain.User{Email: "admin@aistack.gatex", PasswordHash: "h"}
		if err := st.CreateUser(ctx, u); err != nil {
			return err
		}
		return st.CreateMember(ctx, &domain.Member{GatexUserID: u.ID, TeamID: root.ID, Role: domain.RoleTeamAdmin, NativeUserID: admin.ID})
	}))
	e.adminNID = admin.ID
	e.rootAdm = teamsvc.PlatformActor(root.Path, admin.ID)
	return e
}

func (e *env) team(parent *domain.Team, code string) *domain.Team {
	e.t.Helper()
	tm, err := e.svc.CreateTeam(context.Background(), e.rootAdm, parent.ID, code, code)
	require.NoError(e.t, err)
	return tm
}

var seq atomic.Int64

func uniq(p string) string { return fmt.Sprintf("%s%d", p, seq.Add(1)) }

// member adds a NEW human to a team through the service.
func (e *env) member(team *domain.Team, role string) (*teamsvc.CreateMemberResult, *domain.MemberDetail) {
	e.t.Helper()
	return e.memberEmail(team, uniq("u")+"@example.com", role)
}

func (e *env) memberEmail(team *domain.Team, email, role string) (*teamsvc.CreateMemberResult, *domain.MemberDetail) {
	e.t.Helper()
	res, err := e.svc.CreateMember(context.Background(), e.rootAdm, teamsvc.CreateMemberInput{TeamID: team.ID, Email: email, Role: role})
	require.NoError(e.t, err)
	md, err := e.st.GetMemberDetail(context.Background(), res.Member.ID)
	require.NoError(e.t, err)
	return res, md
}

func (e *env) actor(md *domain.MemberDetail) teamsvc.Actor {
	e.t.Helper()
	a, err := teamsvc.NewMemberActor(md, e.upstream(md.NativeUserID).Role)
	require.NoError(e.t, err)
	return a
}

// deps returns the standard dependencies for building a second Service.
func (e *env) deps() teamsvc.Deps {
	return teamsvc.WithTestPasswordCost(teamsvc.Deps{Users: e.flaky, Admin: e.admin, Sessions: e.sessions, Settings: e.settings, APIKeys: e.apiKeys,
		AuthCache: e.cache, BillingCache: e.cache, PersonSessions: e.people, RedeemCodes: e.redeem}, bcrypt.MinCost)
}

func (e *env) detail(id int64) *domain.MemberDetail {
	e.t.Helper()
	md, err := e.st.GetMemberDetail(context.Background(), id)
	require.NoError(e.t, err)
	return md
}

func (e *env) upstream(id int64) *service.User {
	e.t.Helper()
	u, err := e.users.GetByID(context.Background(), id)
	require.NoError(e.t, err)
	return u
}

func (e *env) balance(id int64) float64 { return e.upstream(id).Balance }

func (e *env) fund(id int64, amount float64) {
	e.t.Helper()
	_, err := e.users.AdjustBalance(context.Background(), id, amount)
	require.NoError(e.t, err)
}

func (e *env) group(name string) int64 {
	e.t.Helper()
	var id int64
	require.NoError(e.t, e.db.QueryRow(`INSERT INTO groups (name) VALUES ($1) RETURNING id`, name+uniq("-")).Scan(&id))
	return id
}

func (e *env) count(q string, args ...any) int {
	e.t.Helper()
	var n int
	require.NoError(e.t, e.db.QueryRow(q, args...).Scan(&n))
	return n
}

func (e *env) grant(team *domain.Team, groups ...int64) {
	e.t.Helper()
	_, err := e.svc.SetTeamGroups(context.Background(), e.rootAdm, team.ID, groups)
	require.NoError(e.t, err)
}

// tamper turns an upstream row into an admin row behind GateX's back.
func (e *env) tamper(nativeID int64) {
	e.t.Helper()
	_, err := e.db.Exec(`UPDATE gatex_gateway_users SET role = 'admin' WHERE id = $1`, nativeID)
	require.NoError(e.t, err)
}

// waitBlocked polls pg_stat_activity until some backend is waiting on a lock
// (deterministic: it returns as soon as the interleaving point is reached).
func (e *env) waitBlocked() {
	e.t.Helper()
	deadline := time.Now().Add(20 * time.Second)
	for time.Now().Before(deadline) {
		var n int
		require.NoError(e.t, e.db.QueryRow(`SELECT COUNT(*) FROM pg_stat_activity WHERE datname = current_database() AND wait_event_type = 'Lock'`).Scan(&n))
		if n > 0 {
			return
		}
		runtime.Gosched()
		time.Sleep(5 * time.Millisecond)
	}
	e.t.Fatal("no backend became blocked on a lock")
}

// activeUnder counts upstream rows that are active although a member's team
// chain below path is not.
func (e *env) activeUnderDisabled() int {
	e.t.Helper()
	return e.count(`
SELECT COUNT(*) FROM gatex_members m JOIN gatex_teams t ON t.id = m.team_id JOIN gatex_gateway_users u ON u.id = m.native_user_id
WHERE m.deleted_at IS NULL AND u.deleted_at IS NULL AND u.status = 'active' AND u.role = 'user'
  AND EXISTS (SELECT 1 FROM gatex_teams a WHERE a.id = ANY(string_to_array(trim(both '/' from t.path), '/')::bigint[]) AND a.status <> 'active')`)
}

// setTeam and setPerson drop the result values so call sites can keep asserting errors.
func setTeam(svc *teamsvc.Service, ctx context.Context, a teamsvc.Actor, id int64, status string) error {
	_, err := svc.SetTeamStatus(ctx, a, id, status)
	return err
}

func setPerson(svc *teamsvc.Service, ctx context.Context, a teamsvc.Actor, id int64, status string) error {
	_, err := svc.SetPersonStatus(ctx, a, id, status)
	return err
}

// bulkMembers inserts n member rows (upstream user, person, membership) into a
// team with one statement, bypassing the service, and returns their upstream ids.
func (e *env) bulkMembers(team *domain.Team, n int) []int64 {
	e.t.Helper()
	rows, err := e.db.Query(`
WITH nu AS (
  INSERT INTO gatex_gateway_users (email, password_hash, role, status, concurrency, restrict_public_groups)
  SELECT $1 || '-' || g || '@bulk.test', 'x', 'user', 'active', 1, true FROM generate_series(1, $2::int) g RETURNING id),
gu AS (
  INSERT INTO gatex_users (email, password_hash) SELECT 'bulk' || id || '@bulk.test', 'h' FROM nu RETURNING id, email)
INSERT INTO gatex_members (gatex_user_id, team_id, role, native_user_id)
SELECT gu.id, $3, 'team_member', nu.id FROM nu JOIN gu ON gu.email = 'bulk' || nu.id || '@bulk.test'
RETURNING native_user_id`, uniq("bk"), n, team.ID)
	require.NoError(e.t, err)
	defer func() { _ = rows.Close() }()
	var ids []int64
	for rows.Next() {
		var id int64
		require.NoError(e.t, rows.Scan(&id))
		ids = append(ids, id)
	}
	require.NoError(e.t, rows.Err())
	require.Len(e.t, ids, n)
	return ids
}

func measure5000() bool { return os.Getenv("GATEX_MEASURE") != "" }

func (e *env) pendingCount() int {
	e.t.Helper()
	return e.count(`SELECT COUNT(*) FROM gatex_projection_pending`)
}

// makeDue ends every queue row's backoff (tests do not wait for the real delay).
func (e *env) makeDue() {
	e.t.Helper()
	_, err := e.db.Exec(`UPDATE gatex_projection_pending SET next_attempt_at = NOW()`)
	require.NoError(e.t, err)
}
