//go:build integration

// Real vs faked: the data path is real end to end except that the dashboard
// service is constructed with only its usage repository (the real
// repository.usageLogRepository over the harness DB, behind the real
// service.DashboardService.GetBatchUserUsageStats); its cache and aggregation
// collaborators are nil because that method does not touch them. usage_logs
// rows are seeded with SQL. Only the call-counting wrapper is a fake.
package usage_test

import (
	"context"
	"fmt"
	"os"
	"sync/atomic"
	"testing"
	"time"

	"entgo.io/ent/dialect"
	entsql "entgo.io/ent/dialect/sql"
	"github.com/lib/pq"
	"github.com/stretchr/testify/require"

	dbent "github.com/Wei-Shaw/sub2api/ent"
	"github.com/Wei-Shaw/sub2api/internal/gatex/domain"
	"github.com/Wei-Shaw/sub2api/internal/gatex/internal/testharness"
	"github.com/Wei-Shaw/sub2api/internal/gatex/store"
	"github.com/Wei-Shaw/sub2api/internal/gatex/usage"
	"github.com/Wei-Shaw/sub2api/internal/pkg/usagestats"
	"github.com/Wei-Shaw/sub2api/internal/repository"
	"github.com/Wei-Shaw/sub2api/internal/service"
)

type countingSrc struct {
	inner usage.BatchStatsSource
	calls atomic.Int64
	sizes []int
}

func (c *countingSrc) GetBatchUserUsageStats(ctx context.Context, ids []int64, s, e time.Time) (map[int64]*usagestats.BatchUserUsageStats, error) {
	c.calls.Add(1)
	c.sizes = append(c.sizes, len(ids))
	return c.inner.GetBatchUserUsageStats(ctx, ids, s, e)
}

type env struct {
	t    *testing.T
	db   *testharness.DB
	st   *store.Store
	src  *countingSrc
	svc  *usage.Service
	acct int64
	seq  int
}

func newEnv(t *testing.T) *env {
	db := testharness.New(t)
	drv := entsql.OpenDB(dialect.Postgres, db.DB)
	client := dbent.NewClient(dbent.Driver(drv))
	dash := service.NewDashboardService(repository.NewUsageLogRepository(client, db.DB), nil, nil, nil)
	src := &countingSrc{inner: dash}
	st := store.New(db.DB)
	e := &env{t: t, db: db, st: st, src: src, svc: usage.New(st, src)}
	require.NoError(t, db.QueryRow(`INSERT INTO accounts (name, platform, type) VALUES ('acc','anthropic','oauth') RETURNING id`).Scan(&e.acct))
	return e
}

func (e *env) native(ctx context.Context, email string) int64 {
	var id int64
	require.NoError(e.t, e.db.QueryRowContext(ctx, `INSERT INTO gatex_gateway_users (email, password_hash) VALUES ($1,'x') RETURNING id`, email).Scan(&id))
	return id
}

func (e *env) team(parent int64, code string) *domain.Team {
	var tm *domain.Team
	var err error
	if parent == 0 {
		tm, err = e.st.CreateRootTeam(context.Background(), "Root")
	} else {
		tm, err = e.st.CreateChildTeam(context.Background(), parent, code, code)
	}
	require.NoError(e.t, err)
	return tm
}

// first creates a human with an upstream row and their first membership in one
// transaction (a live user needs a membership at commit).
func (e *env) first(team int64, email string) *domain.Member {
	u := &domain.User{Email: email, PasswordHash: "h"}
	m := &domain.Member{TeamID: team, Role: domain.RoleTeamMember}
	require.NoError(e.t, e.st.WithTx(context.Background(), func(ctx context.Context) error {
		if err := e.st.CreateUser(ctx, u); err != nil {
			return err
		}
		m.GatexUserID = u.ID
		e.seq++
		m.NativeUserID = e.native(ctx, fmt.Sprintf("n%d@native.test", e.seq))
		return e.st.CreateMember(ctx, m)
	}))
	return m
}

// join creates a user's membership in a team with a fresh upstream row.
func (e *env) join(team int64, u *domain.User) *domain.Member {
	m := &domain.Member{TeamID: team, GatexUserID: u.ID, Role: domain.RoleTeamMember}
	require.NoError(e.t, e.st.WithTx(context.Background(), func(ctx context.Context) error {
		e.seq++
		m.NativeUserID = e.native(ctx, fmt.Sprintf("n%d@native.test", e.seq))
		return e.st.CreateMember(ctx, m)
	}))
	return m
}

func (e *env) log(native int64, cost float64, at time.Time) {
	e.t.Helper()
	var key int64
	e.seq++
	require.NoError(e.t, e.db.QueryRow(`INSERT INTO api_keys (user_id, key, name) VALUES ($1,$2,'k') RETURNING id`, native, fmt.Sprintf("sk-%d", e.seq)).Scan(&key))
	_, err := e.db.Exec(`INSERT INTO usage_logs (user_id, api_key_id, account_id, model, actual_cost, total_cost, created_at) VALUES ($1,$2,$3,'m',$4,$4,$5)`,
		native, key, e.acct, cost, at)
	require.NoError(e.t, err)
}

var (
	t0 = time.Now().UTC().Truncate(time.Hour).Add(-48 * time.Hour)
	t1 = t0.Add(24 * time.Hour)
	t2 = t0.Add(72 * time.Hour)
)

func TestTeamTotalIncludesRemovedMembers(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	root := e.team(0, "")
	a := e.team(root.ID, "alpha")
	ma, mb := e.first(a.ID, "alice@x.co"), e.first(a.ID, "bob@x.co")
	e.log(ma.NativeUserID, 1.5, t1)
	e.log(mb.NativeUserID, 2.25, t1)
	_, err := e.st.RemoveMember(ctx, mb.ID)
	require.NoError(t, err)

	res, err := e.svc.TeamUsage(ctx, root.Path, true, a.ID, false, t0, t2)
	require.NoError(t, err)
	require.InDelta(t, 3.75, res.TotalCost, 1e-9)
	require.Len(t, res.ByMember, 2)
	byNative := map[int64]usage.MemberUsage{}
	for _, m := range res.ByMember {
		byNative[m.NativeUserID] = m
	}
	require.InDelta(t, 2.25, byNative[mb.NativeUserID].Cost, 1e-9)
	require.Equal(t, domain.StatusRemoved, byNative[mb.NativeUserID].MemberStatus)
	require.Equal(t, "bob@x.co", byNative[mb.NativeUserID].Email)
	require.Equal(t, "alpha", byNative[mb.NativeUserID].TeamCode)
	require.Equal(t, 0.0, res.UnlistedCost)
}

func TestSameHumanInTwoTeamsIsDisjoint(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	root := e.team(0, "")
	a, b := e.team(root.ID, "alpha"), e.team(root.ID, "beta")
	ma := e.first(a.ID, "h@x.co")
	mb := e.join(b.ID, &domain.User{ID: ma.GatexUserID})
	e.log(ma.NativeUserID, 1, t1)
	e.log(mb.NativeUserID, 10, t1)

	ra, err := e.svc.TeamUsage(ctx, a.Path, true, a.ID, false, t0, t2)
	require.NoError(t, err)
	rb, err := e.svc.TeamUsage(ctx, b.Path, true, b.ID, false, t0, t2)
	require.NoError(t, err)
	require.InDelta(t, 1, ra.TotalCost, 1e-9)
	require.InDelta(t, 10, rb.TotalCost, 1e-9)
}

func TestSubtreeVersusSingleTeam(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	root := e.team(0, "")
	a := e.team(root.ID, "alpha")
	c := e.team(a.ID, "child")
	d := e.team(c.ID, "grand")
	e.log(e.first(a.ID, "a@x.co").NativeUserID, 1, t1)
	e.log(e.first(c.ID, "c@x.co").NativeUserID, 2, t1)
	e.log(e.first(d.ID, "d@x.co").NativeUserID, 4, t1)
	e.log(e.first(root.ID, "r@x.co").NativeUserID, 100, t1)

	one, err := e.svc.TeamUsage(ctx, root.Path, true, a.ID, false, t0, t2)
	require.NoError(t, err)
	require.InDelta(t, 1, one.TotalCost, 1e-9)
	require.Empty(t, one.ByTeam)

	sub, err := e.svc.TeamUsage(ctx, root.Path, true, a.ID, true, t0, t2)
	require.NoError(t, err)
	require.InDelta(t, 7, sub.TotalCost, 1e-9)
	require.Len(t, sub.ByTeam, 3)
	costs := map[string][2]float64{}
	for _, tc := range sub.ByTeam {
		costs[tc.Code] = [2]float64{tc.Cost, tc.SubtreeCost}
	}
	require.Equal(t, [2]float64{1, 7}, costs["alpha"])
	require.Equal(t, [2]float64{2, 6}, costs["child"])
	require.Equal(t, [2]float64{4, 4}, costs["grand"])

	all, err := e.svc.TeamUsage(ctx, root.Path, true, root.ID, true, t0, t2)
	require.NoError(t, err)
	require.InDelta(t, 107, all.TotalCost, 1e-9)
}

func TestScopeEnforced(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	root := e.team(0, "")
	a, b := e.team(root.ID, "alpha"), e.team(root.ID, "beta")
	child := e.team(a.ID, "child")
	_, err := e.svc.TeamUsage(ctx, a.Path, true, b.ID, false, t0, t2)
	require.ErrorIs(t, err, domain.ErrNotFound)
	_, err = e.svc.TeamUsage(ctx, child.Path, true, a.ID, true, t0, t2)
	require.ErrorIs(t, err, domain.ErrNotFound)
	_, err = e.svc.TeamUsage(ctx, a.Path, true, 999999, false, t0, t2)
	require.ErrorIs(t, err, domain.ErrNotFound)
	_, err = e.svc.TeamUsage(ctx, a.Path, true, a.ID, true, t0, t2)
	require.NoError(t, err)
}

func TestRangeValidation(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	root := e.team(0, "")
	_, err := e.svc.TeamUsage(ctx, root.Path, true, root.ID, false, t2, t0)
	require.ErrorIs(t, err, usage.ErrInvalidRange)
	_, err = e.svc.TeamUsage(ctx, root.Path, true, root.ID, false, t0, t0)
	require.ErrorIs(t, err, usage.ErrInvalidRange)
	_, err = e.svc.TeamUsage(ctx, root.Path, true, root.ID, false, time.Time{}, t0)
	require.ErrorIs(t, err, usage.ErrInvalidRange)
	_, err = e.svc.TeamUsage(ctx, root.Path, true, root.ID, false, t0, t0.Add(93*24*time.Hour+time.Second))
	require.ErrorIs(t, err, usage.ErrRangeTooLarge)
	_, err = e.svc.TeamUsage(ctx, root.Path, true, root.ID, false, t0, t0.Add(93*24*time.Hour))
	require.NoError(t, err)
	require.EqualValues(t, 0, e.src.calls.Load(), "invalid requests must not reach upstream")
}

func TestEmptyTeamIsZeros(t *testing.T) {
	e := newEnv(t)
	root := e.team(0, "")
	res, err := e.svc.TeamUsage(context.Background(), root.Path, true, root.ID, true, t0, t2)
	require.NoError(t, err)
	require.Zero(t, res.TotalCost)
	require.Empty(t, res.ByMember)
	require.Len(t, res.ByTeam, 1)
	require.EqualValues(t, 0, e.src.calls.Load())
}

func TestRangeBoundariesAndSuccessFilter(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	root := e.team(0, "")
	m := e.first(root.ID, "b@x.co")
	e.log(m.NativeUserID, 1, t0)                            // == start: included
	e.log(m.NativeUserID, 2, t1)                            // inside
	e.log(m.NativeUserID, 4, t2)                            // == end: excluded
	e.log(m.NativeUserID, 8, t0.Add(-time.Nanosecond*1000)) // before start: excluded
	e.log(m.NativeUserID, 0, t1)                            // actual_cost = 0: failed request, excluded by upstream filter
	res, err := e.svc.TeamUsage(ctx, root.Path, true, root.ID, false, t0, t2)
	require.NoError(t, err)
	require.InDelta(t, 3, res.TotalCost, 1e-9, "start inclusive, end exclusive")
	require.Len(t, res.ByPlatform, 1)
	require.Equal(t, "anthropic", res.ByPlatform[0].Platform)
	require.InDelta(t, 3, res.ByPlatform[0].Cost, 1e-9)

	// Time-zone independence: the same instants expressed in another zone.
	loc := time.FixedZone("x", 9*3600+1800)
	res2, err := e.svc.TeamUsage(ctx, root.Path, true, root.ID, false, t0.In(loc), t2.In(loc))
	require.NoError(t, err)
	require.InDelta(t, 3, res2.TotalCost, 1e-9)
}

func TestChunking1200Members(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	root := e.team(0, "")
	n := 1200
	// Bulk-create users, humans and members with SQL for speed, via the store-independent path.
	tx, err := e.db.BeginTx(ctx, nil)
	require.NoError(t, err)
	var key int64
	for i := 0; i < n; i++ {
		var nid, gid int64
		require.NoError(t, tx.QueryRow(`INSERT INTO gatex_gateway_users (email, password_hash) VALUES ($1,'x') RETURNING id`, fmt.Sprintf("bulk%d@native.test", i)).Scan(&nid))
		require.NoError(t, tx.QueryRow(`INSERT INTO gatex_users (email, password_hash) VALUES ($1,'h') RETURNING id`, fmt.Sprintf("bulk%d@x.co", i)).Scan(&gid))
		_, err = tx.Exec(`INSERT INTO gatex_members (gatex_user_id, team_id, role, native_user_id) VALUES ($1,$2,'team_member',$3)`, gid, root.ID, nid)
		require.NoError(t, err)
		if i == 0 {
			require.NoError(t, tx.QueryRow(`INSERT INTO api_keys (user_id, key, name) VALUES ($1,'sk-bulk','k') RETURNING id`, nid).Scan(&key))
		}
		_, err = tx.Exec(`INSERT INTO usage_logs (user_id, api_key_id, account_id, model, actual_cost, total_cost, created_at) VALUES ($1,$2,$3,'m',0.5,0.5,$4)`, nid, key, e.acct, t1)
		require.NoError(t, err, "api key owner is irrelevant to the user_id grouping")
	}
	require.NoError(t, tx.Commit())

	res, err := e.svc.TeamUsage(ctx, root.Path, true, root.ID, true, t0, t2)
	require.NoError(t, err)
	require.EqualValues(t, 3, e.src.calls.Load())
	require.Equal(t, []int{500, 500, 200}, e.src.sizes)
	require.Len(t, res.ByMember, n)
	require.InDelta(t, 600, res.TotalCost, 1e-6)
	require.Equal(t, n, res.MemberCount)
}

func TestUnlistedPurgedMember(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	root := e.team(0, "")
	a := e.team(root.ID, "alpha")
	e.first(root.ID, "keep@x.co")
	mg := e.first(a.ID, "gone@x.co")
	e.log(mg.NativeUserID, 5, t1)
	// gone leaves; the team is purged: member row soft-deleted, team soft-deleted.
	_, err := e.st.RemoveMember(ctx, mg.ID)
	require.NoError(t, err)
	require.NoError(t, e.st.MarkMemberDeleted(ctx, mg.ID))
	require.NoError(t, e.st.SoftDeleteTeam(ctx, a.ID))

	res, err := e.svc.TeamUsage(ctx, root.Path, true, root.ID, true, t0, t2)
	require.NoError(t, err)
	require.InDelta(t, 5, res.TotalCost, 1e-9)
	require.InDelta(t, 5, res.UnlistedCost, 1e-9)
}

// A tampered (upstream role=admin) member row is invisible to non-platform
// callers in rows and totals, in both modes, and visible to the platform.
func TestUpstreamAdminRowHiddenFromTeamAdmin(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	root := e.team(0, "")
	a := e.team(root.ID, "alpha")
	child := e.team(a.ID, "child")
	ok := e.first(a.ID, "ok@x.co")
	bad := e.first(child.ID, "bad@x.co")
	e.log(ok.NativeUserID, 1, t1)
	e.log(bad.NativeUserID, 10, t1)
	_, err := e.db.Exec(`UPDATE gatex_gateway_users SET role='admin' WHERE id=$1`, bad.NativeUserID)
	require.NoError(t, err)

	for _, sub := range []bool{true, false} {
		tid := child.ID
		if sub {
			tid = a.ID
		}
		team, err := e.svc.TeamUsage(ctx, a.Path, false, tid, sub, t0, t2)
		require.NoError(t, err)
		for _, m := range team.ByMember {
			require.NotEqual(t, bad.NativeUserID, m.NativeUserID)
		}
		plat, err := e.svc.TeamUsage(ctx, root.Path, true, tid, sub, t0, t2)
		require.NoError(t, err)
		if sub {
			require.InDelta(t, 1, team.TotalCost, 1e-9)
			require.InDelta(t, 11, plat.TotalCost, 1e-9)
			require.Equal(t, 1, team.MemberCount)
			require.Equal(t, 2, plat.MemberCount)
		} else {
			require.InDelta(t, 0, team.TotalCost, 1e-9)
			require.InDelta(t, 10, plat.TotalCost, 1e-9)
		}
	}
}

// The same leaf team reports the same total with and without the subtree,
// purged members included.
func TestLeafTotalSameWithAndWithoutSubtree(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	root := e.team(0, "")
	leaf := e.team(root.ID, "leaf")
	keep := e.first(leaf.ID, "keep@x.co")
	gone := e.first(leaf.ID, "gone@x.co")
	e.log(keep.NativeUserID, 2, t1)
	e.log(gone.NativeUserID, 5, t1)
	_, err := e.st.RemoveMember(ctx, gone.ID)
	require.NoError(t, err)
	require.NoError(t, e.st.MarkMemberDeleted(ctx, gone.ID))

	one, err := e.svc.TeamUsage(ctx, root.Path, true, leaf.ID, false, t0, t2)
	require.NoError(t, err)
	sub, err := e.svc.TeamUsage(ctx, root.Path, true, leaf.ID, true, t0, t2)
	require.NoError(t, err)
	require.InDelta(t, 7, one.TotalCost, 1e-9)
	require.InDelta(t, one.TotalCost, sub.TotalCost, 1e-9)
	require.InDelta(t, 5, one.UnlistedCost, 1e-9)
	require.InDelta(t, one.UnlistedCost, sub.UnlistedCost, 1e-9)
	require.Equal(t, one.MemberCount, sub.MemberCount)
}

// logTok seeds one usage_logs row with token counts.
func (e *env) logTok(native int64, cost float64, in, out, cc, cr int, at time.Time) {
	e.t.Helper()
	var key int64
	e.seq++
	require.NoError(e.t, e.db.QueryRow(`INSERT INTO api_keys (user_id, key, name) VALUES ($1,$2,'k') RETURNING id`, native, fmt.Sprintf("sk-t%d", e.seq)).Scan(&key))
	_, err := e.db.Exec(`INSERT INTO usage_logs (user_id, api_key_id, account_id, model, input_tokens, output_tokens, cache_creation_tokens, cache_read_tokens, actual_cost, total_cost, created_at)
VALUES ($1,$2,$3,'m',$4,$5,$6,$7,$8,$8,$9)`, native, key, e.acct, in, out, cc, cr, cost, at)
	require.NoError(e.t, err)
}

func m(req, in, out, cc, cr int64) usage.Metrics {
	return usage.Metrics{Requests: req, InputTokens: in, OutputTokens: out, CacheCreationTokens: cc, CacheReadTokens: cr, TotalTokens: in + out + cc + cr}
}

func TestMetricsExactPerMemberTeamAndPurged(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	root := e.team(0, "")
	a := e.team(root.ID, "alpha")
	b := e.team(root.ID, "beta")
	alice, bob := e.first(a.ID, "alice@x.co"), e.first(a.ID, "bob@x.co")
	carol := e.first(b.ID, "carol@x.co")
	gone := e.first(a.ID, "gone@x.co")

	e.logTok(alice.NativeUserID, 1, 100, 10, 5, 1, t1)
	e.logTok(alice.NativeUserID, 2, 200, 20, 0, 2, t1)
	e.logTok(alice.NativeUserID, 3, 999, 99, 9, 9, t0.Add(-time.Hour)) // before the range
	e.logTok(alice.NativeUserID, 4, 999, 99, 9, 9, t2)                 // end is exclusive
	e.logTok(bob.NativeUserID, 0, 7, 3, 0, 0, t1)                      // zero-cost row still a request
	e.logTok(carol.NativeUserID, 5, 1000, 100, 10, 1, t1)
	e.logTok(gone.NativeUserID, 6, 50, 5, 1, 1, t1)
	_, err := e.st.RemoveMember(ctx, gone.ID)
	require.NoError(t, err)
	require.NoError(t, e.st.MarkMemberDeleted(ctx, gone.ID))

	res, err := e.svc.TeamUsage(ctx, root.Path, true, a.ID, false, t0, t2)
	require.NoError(t, err)
	by := map[int64]usage.MemberUsage{}
	for _, mu := range res.ByMember {
		by[mu.NativeUserID] = mu
	}
	require.Equal(t, m(2, 300, 30, 5, 3), by[alice.NativeUserID].Metrics)
	require.Equal(t, m(1, 7, 3, 0, 0), by[bob.NativeUserID].Metrics)
	require.NotContains(t, by, carol.NativeUserID, "team B is not part of A")
	require.Equal(t, m(1, 50, 5, 1, 1), res.UnlistedUsage, "purged member's usage sits in the unlisted bucket")
	require.Equal(t, m(4, 357, 38, 6, 4), res.Metrics, "totals include the purged member")
	require.Equal(t, int64(357+38+6+4), res.TotalTokens)
	require.InDelta(t, 9, res.TotalCost, 1e-9, "cost semantics unchanged")

	// subtree over the root: by_team metrics are the team's own members
	all, err := e.svc.TeamUsage(ctx, root.Path, true, root.ID, true, t0, t2)
	require.NoError(t, err)
	require.Equal(t, m(5, 1357, 138, 16, 5), all.Metrics)
	own := map[string]usage.Metrics{}
	for _, tc := range all.ByTeam {
		own[tc.Code] = tc.Metrics
	}
	require.Equal(t, m(3, 307, 33, 5, 3), own["alpha"], "alice+bob; the purged member has no listed row")
	require.Equal(t, m(1, 1000, 100, 10, 1), own["beta"])
}

func TestMetricsSameHumanTwoTeamsDisjoint(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	root := e.team(0, "")
	a, b := e.team(root.ID, "alpha"), e.team(root.ID, "beta")
	inA := e.first(a.ID, "same@x.co")
	person, err := e.st.GetUserByEmail(ctx, "same@x.co")
	require.NoError(t, err)
	inB := e.join(b.ID, person)
	require.NotEqual(t, inA.NativeUserID, inB.NativeUserID)
	e.logTok(inA.NativeUserID, 1, 10, 1, 0, 0, t1)
	e.logTok(inB.NativeUserID, 2, 500, 50, 5, 5, t1)

	ra, err := e.svc.TeamUsage(ctx, a.Path, false, a.ID, true, t0, t2)
	require.NoError(t, err)
	rb, err := e.svc.TeamUsage(ctx, b.Path, false, b.ID, true, t0, t2)
	require.NoError(t, err)
	require.Equal(t, m(1, 10, 1, 0, 0), ra.Metrics)
	require.Equal(t, m(1, 500, 50, 5, 5), rb.Metrics)
}

func TestMetricsLeafSameWithAndWithoutSubtree(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	root := e.team(0, "")
	leaf := e.team(root.ID, "leaf")
	keep, gone := e.first(leaf.ID, "keep@x.co"), e.first(leaf.ID, "gone@x.co")
	e.logTok(keep.NativeUserID, 2, 20, 2, 1, 1, t1)
	e.logTok(gone.NativeUserID, 5, 50, 5, 2, 2, t1)
	_, err := e.st.RemoveMember(ctx, gone.ID)
	require.NoError(t, err)
	require.NoError(t, e.st.MarkMemberDeleted(ctx, gone.ID))

	one, err := e.svc.TeamUsage(ctx, root.Path, true, leaf.ID, false, t0, t2)
	require.NoError(t, err)
	sub, err := e.svc.TeamUsage(ctx, root.Path, true, leaf.ID, true, t0, t2)
	require.NoError(t, err)
	require.Equal(t, m(2, 70, 7, 3, 3), one.Metrics)
	require.Equal(t, one.Metrics, sub.Metrics)
	require.Equal(t, one.UnlistedUsage, sub.UnlistedUsage)
}

func TestMetricsTamperedRowHiddenFromTeamAdmin(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	root := e.team(0, "")
	a := e.team(root.ID, "alpha")
	ok, bad := e.first(a.ID, "ok@x.co"), e.first(a.ID, "bad@x.co")
	e.logTok(ok.NativeUserID, 1, 10, 1, 0, 0, t1)
	e.logTok(bad.NativeUserID, 9, 900, 90, 9, 9, t1)
	_, err := e.db.Exec(`UPDATE gatex_gateway_users SET role='admin' WHERE id=$1`, bad.NativeUserID)
	require.NoError(t, err)

	adm, err := e.svc.TeamUsage(ctx, a.Path, false, a.ID, false, t0, t2)
	require.NoError(t, err)
	plat, err := e.svc.TeamUsage(ctx, root.Path, true, a.ID, false, t0, t2)
	require.NoError(t, err)
	require.Equal(t, m(1, 10, 1, 0, 0), adm.Metrics)
	require.Equal(t, m(2, 910, 91, 9, 9), plat.Metrics)
	require.Zero(t, adm.UnlistedUsage.Requests)
}

func TestMetricsChunkedAndEmpty(t *testing.T) {
	e := newEnv(t)
	root := e.team(0, "")
	empty, err := e.svc.TeamUsage(context.Background(), root.Path, true, root.ID, true, t0, t2)
	require.NoError(t, err)
	require.Equal(t, usage.Metrics{}, empty.Metrics)
	require.Equal(t, usage.Metrics{}, empty.UnlistedUsage)
}

// TestMeasureLargeSubtree is a measurement, not a regression test: it runs only
// with GATEX_MEASURE=1. 5,000 member rows, ~4 usage rows per member per day over
// 100 days (400 rows per member, 2M rows) plus 1M rows of 5,000 other users.
func TestMeasureLargeSubtree(t *testing.T) {
	if os.Getenv("GATEX_MEASURE") == "" {
		t.Skip("set GATEX_MEASURE=1")
	}
	e := newEnv(t)
	ctx := context.Background()
	root := e.team(0, "")
	var key int64
	_, err := e.db.Exec(`
WITH nu AS (INSERT INTO gatex_gateway_users (email, password_hash) SELECT 'm'||g||'@n.test','x' FROM generate_series(1,10000) g RETURNING id, email)
SELECT 1`)
	require.NoError(t, err)
	_, err = e.db.Exec(`
WITH gu AS (INSERT INTO gatex_users (email, password_hash) SELECT 'g'||g||'@x.test','h' FROM generate_series(1,5000) g RETURNING id, email)
INSERT INTO gatex_members (gatex_user_id, team_id, role, native_user_id)
SELECT gu.id, $1, 'team_member', u.id
FROM gu JOIN gatex_gateway_users u ON u.email = 'm' || substr(gu.email, 2, length(gu.email) - 8) || '@n.test'`, root.ID)
	require.NoError(t, err)
	require.NoError(t, e.db.QueryRow(`INSERT INTO api_keys (user_id, key, name) SELECT id,'sk-measure','k' FROM gatex_gateway_users LIMIT 1 RETURNING id`).Scan(&key))
	seed := time.Now()
	_, err = e.db.Exec(`
INSERT INTO usage_logs (user_id, api_key_id, account_id, model, input_tokens, output_tokens, cache_creation_tokens, cache_read_tokens, actual_cost, total_cost, created_at)
SELECT u.id, $1, $2, 'm', 100 + (g % 900), 10 + (g % 90), g % 7, g % 300, 0.01 + (g % 50) / 1000.0, 0.01 + (g % 50) / 1000.0,
       NOW() - (g * 6 || ' minutes')::interval
FROM (SELECT id FROM gatex_gateway_users ORDER BY id LIMIT 5000) u, generate_series(1, 400) g`, key, e.acct)
	require.NoError(t, err)
	_, err = e.db.Exec(`
INSERT INTO usage_logs (user_id, api_key_id, account_id, model, input_tokens, output_tokens, cache_creation_tokens, cache_read_tokens, actual_cost, total_cost, created_at)
SELECT u.id, $1, $2, 'm', 100, 10, 0, 0, 0.02, 0.02, NOW() - (g * 11 || ' minutes')::interval
FROM (SELECT id FROM gatex_gateway_users ORDER BY id OFFSET 5000 LIMIT 5000) u, generate_series(1, 200) g`, key, e.acct)
	require.NoError(t, err)
	_, err = e.db.Exec(`ANALYZE usage_logs`)
	require.NoError(t, err)
	var n int
	require.NoError(t, e.db.QueryRow(`SELECT COUNT(*) FROM usage_logs`).Scan(&n))
	t.Logf("seeded %d usage_logs rows in %s", n, time.Since(seed).Round(time.Second))

	for _, days := range []int{30, 93} {
		end := time.Now()
		start := end.Add(-time.Duration(days) * 24 * time.Hour)
		for i := 0; i < 3; i++ {
			e.src.sizes, e.src.calls = nil, atomic.Int64{}
			t0 := time.Now()
			res, err := e.svc.TeamUsage(ctx, root.Path, true, root.ID, true, start, end)
			require.NoError(t, err)
			t.Logf("%3d days run %d: %s total (members=%d requests=%d cost=%.2f chunks=%d)", days, i+1, time.Since(t0).Round(time.Millisecond), res.MemberCount, res.Requests, res.TotalCost, e.src.calls.Load())
		}
		ids, err := e.st.ListNativeUserIDsByScope(ctx, root.Path)
		require.NoError(t, err)
		t1 := time.Now()
		_, err = e.svc.UserMetricsForTest(ctx, ids, start, end)
		require.NoError(t, err)
		t.Logf("%3d days metrics query alone (5000 ids, chunked): %s", days, time.Since(t1).Round(time.Millisecond))
	}
	end := time.Now()
	ids, _ := e.st.ListNativeUserIDsByScope(ctx, root.Path)
	chunk := ids[:500]
	rows, err := e.db.Query(`EXPLAIN (ANALYZE, BUFFERS, COSTS OFF) SELECT user_id, COUNT(*), COALESCE(SUM(input_tokens),0), COALESCE(SUM(output_tokens),0), COALESCE(SUM(cache_creation_tokens),0), COALESCE(SUM(cache_read_tokens),0)
FROM usage_logs WHERE user_id = ANY($1) AND created_at >= $2 AND created_at < $3 GROUP BY user_id`, pq.Array(chunk), end.Add(-93*24*time.Hour), end)
	require.NoError(t, err)
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var l string
		require.NoError(t, rows.Scan(&l))
		t.Log("EXPLAIN 93d/500 ids: " + l)
	}
}

// A member's TTFT and TPOT over the range, with the dashboard's sample rules;
// a member without a request in the range has none.
func TestTeamUsageMemberLatency(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	root := e.team(0, "")
	a := e.team(root.ID, "alpha")
	ma, mb := e.first(a.ID, "alice@x.co"), e.first(a.ID, "bob@x.co")
	var key int64
	require.NoError(t, e.db.QueryRow(`INSERT INTO api_keys (user_id, key, name) VALUES ($1,'sk-lat','k') RETURNING id`, ma.NativeUserID).Scan(&key))
	row := func(stream bool, ttft, dur, out any, at time.Time) {
		_, err := e.db.Exec(`INSERT INTO usage_logs (user_id, api_key_id, account_id, model, actual_cost, total_cost, stream, first_token_ms, duration_ms, output_tokens, created_at)
VALUES ($1,$2,$3,'m',0,0,$4,$5,$6,$7,$8)`, ma.NativeUserID, key, e.acct, stream, ttft, dur, out, at)
		require.NoError(t, err)
	}
	row(true, 100, 1100, 20, t1) // tpot 50
	row(true, 300, 2300, 50, t1) // tpot 40
	row(true, 200, 200, 20, t1)  // finished at the first token: no tpot
	row(false, nil, 900, 30, t1) // not streamed: no first token
	row(true, 9000, 9900, 30, t0.Add(-time.Hour))

	res, err := e.svc.TeamUsage(ctx, root.Path, true, a.ID, false, t0, t2)
	require.NoError(t, err)
	byMember := map[int64]usage.MemberUsage{}
	for _, m := range res.ByMember {
		byMember[m.MemberID] = m
	}
	l := byMember[ma.ID].Latency
	require.NotNil(t, l)
	require.EqualValues(t, 3, l.TTFTSamples)
	require.InDelta(t, 200, *l.TTFTP50, 1e-9)
	require.InDelta(t, 280, *l.TTFTP90, 1e-9)
	require.EqualValues(t, 2, l.TPOTSamples)
	require.InDelta(t, 45, *l.TPOTP50, 1e-9)
	require.InDelta(t, 49, *l.TPOTP90, 1e-9)
	require.Nil(t, byMember[mb.ID].Latency, "no request in the range")
}
