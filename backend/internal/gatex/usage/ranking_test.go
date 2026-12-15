//go:build integration

package usage_test

import (
	"context"
	"fmt"
	"os"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/Wei-Shaw/sub2api/internal/gatex/domain"
	"github.com/Wei-Shaw/sub2api/internal/gatex/teamsvc"
	"github.com/Wei-Shaw/sub2api/internal/gatex/usage"
)

// person creates a human with a display name and their first membership.
func (e *env) person(team int64, email, name string) *domain.Member {
	u := &domain.User{Email: email, DisplayName: name, PasswordHash: "h"}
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

// apiKey creates an upstream key of native with the given name and value.
func (e *env) apiKey(native int64, name, value string) int64 {
	e.t.Helper()
	var id int64
	require.NoError(e.t, e.db.QueryRow(`INSERT INTO api_keys (user_id, key, name) VALUES ($1,$2,$3) RETURNING id`, native, value, name).Scan(&id))
	return id
}

// use is one usage_logs row of a key: tokens (input, output, cache creation,
// cache read), cost and, when ttft > 0, a streamed request with that first
// token time and a 2000 ms duration.
func (e *env) use(native, key int64, tok [4]int, cost float64, ttft int, at time.Time) {
	e.t.Helper()
	_, err := e.db.Exec(`INSERT INTO usage_logs (user_id, api_key_id, account_id, model, input_tokens, output_tokens,
  cache_creation_tokens, cache_read_tokens, actual_cost, total_cost, stream, first_token_ms, duration_ms, created_at)
VALUES ($1,$2,$3,'m',$4,$5,$6,$7,$8,$8,$9,$10,2000,$11)`,
		native, key, e.acct, tok[0], tok[1], tok[2], tok[3], cost, ttft > 0, nullable(ttft), at)
	require.NoError(e.t, err)
}

// deleteKey deletes a key the way upstream does (apiKeyRepository.Delete): the
// value is replaced by a tombstone and deleted_at is set.
func (e *env) deleteKey(id int64) {
	e.t.Helper()
	_, err := e.db.Exec(`UPDATE api_keys SET key = '__deleted__' || id || '__1765090000123456789', deleted_at = NOW() WHERE id = $1`, id)
	require.NoError(e.t, err)
}

func nullable(v int) any {
	if v == 0 {
		return nil
	}
	return v
}

func emails(r *usage.Ranking) []string {
	out := make([]string, len(r.Items))
	for i, it := range r.Items {
		out[i] = it.Email
	}
	return out
}

func keyNames(r *usage.Ranking) []string {
	out := make([]string, len(r.Items))
	for i, it := range r.Items {
		out[i] = it.KeyName
	}
	return out
}

// rankFixture: team alpha (child of root) with
//
//	heavy  1000 tokens over 2 rows, streamed (TTFT 100, 300), cost 3
//	light   100 tokens, not streamed (no TTFT sample), cost 1
//	idle    no usage
//	gone    removed (still a listed member row), 50 tokens, cost 0.5
//	purged  removed and soft-deleted: unlisted, 7 tokens, cost 0.25
//
// and team beta (another child of root) whose member is outside alpha.
type rankFixture struct {
	e                         *env
	root, alpha, beta         *domain.Team
	heavy, light, idle, gone  *domain.Member
	purged, other             *domain.Member
	heavyK1, heavyK2, lightK1 int64
	idleK, deletedK           int64
}

func newRankFixture(t *testing.T) *rankFixture {
	e := newEnv(t)
	ctx := context.Background()
	f := &rankFixture{e: e}
	f.root = e.team(0, "")
	f.alpha = e.team(f.root.ID, "alpha")
	f.beta = e.team(f.root.ID, "beta")
	f.heavy = e.person(f.alpha.ID, "heavy@x.co", "Hea Vy")
	f.light = e.person(f.alpha.ID, "light@x.co", "Li_ght")
	f.idle = e.person(f.alpha.ID, "idle@x.co", "Idle")
	f.gone = e.person(f.alpha.ID, "gone@x.co", "Gone")
	f.purged = e.person(f.alpha.ID, "purged@x.co", "Purged")
	f.other = e.person(f.beta.ID, "other@x.co", "Other")

	f.heavyK1 = e.apiKey(f.heavy.NativeUserID, "prod", "sk-heavy-one-abcdefghijklmnopqrstuvwxyz")
	f.heavyK2 = e.apiKey(f.heavy.NativeUserID, "batch", "sk-heavy-two-abcdefghijklmnopqrstuvwxyz")
	f.lightK1 = e.apiKey(f.light.NativeUserID, "laptop", "sk-light-abcdefghijklmnopqrstuvwxyz")
	f.idleK = e.apiKey(f.idle.NativeUserID, "unused", "sk-idle-abcdefghijklmnopqrstuvwxyz")
	f.deletedK = e.apiKey(f.idle.NativeUserID, "deleted-unused", "sk-idle-deleted-abcdefghijklmnopqrstuvwxyz")
	goneK := e.apiKey(f.gone.NativeUserID, "old", "sk-gone-abcdefghijklmnopqrstuvwxyz")
	purgedK := e.apiKey(f.purged.NativeUserID, "older", "sk-purged-abcdefghijklmnopqrstuvwxyz")
	otherK := e.apiKey(f.other.NativeUserID, "elsewhere", "sk-other-abcdefghijklmnopqrstuvwxyz")

	e.use(f.heavy.NativeUserID, f.heavyK1, [4]int{300, 100, 50, 50}, 2, 100, t1)
	e.use(f.heavy.NativeUserID, f.heavyK2, [4]int{200, 100, 100, 100}, 1, 300, t1.Add(time.Hour))
	e.use(f.light.NativeUserID, f.lightK1, [4]int{60, 40, 0, 0}, 1, 0, t1)
	e.use(f.gone.NativeUserID, goneK, [4]int{30, 20, 0, 0}, 0.5, 0, t1)
	e.use(f.purged.NativeUserID, purgedK, [4]int{4, 3, 0, 0}, 0.25, 0, t1)
	e.use(f.other.NativeUserID, otherK, [4]int{9000, 9000, 0, 0}, 9, 50, t1)
	// Outside the window [t0, t2): never counted.
	e.use(f.idle.NativeUserID, f.idleK, [4]int{5000, 0, 0, 0}, 5, 0, t0.Add(-time.Minute))
	// A failed request (cost 0 and a refund-like negative row) counts as a
	// request but adds nothing to the cost (upstream's success filter).
	e.use(f.light.NativeUserID, f.lightK1, [4]int{0, 0, 0, 0}, -0.5, 0, t1)

	_, err := e.st.RemoveMember(ctx, f.gone.ID)
	require.NoError(t, err)
	_, err = e.st.RemoveMember(ctx, f.purged.ID)
	require.NoError(t, err)
	require.NoError(t, e.st.MarkMemberDeleted(ctx, f.purged.ID))
	e.deleteKey(f.deletedK)
	// Upstream's last use (not limited to the window); gone's and idle's keys
	// were never used.
	_, err = e.db.Exec(`UPDATE api_keys SET last_used_at = $2 WHERE id = $1`, f.heavyK1, t1)
	require.NoError(t, err)
	_, err = e.db.Exec(`UPDATE api_keys SET last_used_at = $2 WHERE id = $1`, f.lightK1, t0)
	require.NoError(t, err)
	return f
}

func (f *rankFixture) rank(t *testing.T, q usage.RankingQuery) *usage.Ranking {
	t.Helper()
	r, err := f.e.svc.TeamRanking(context.Background(), f.root.Path, false, f.alpha.ID, false, t0, t2, q)
	require.NoError(t, err)
	return r
}

func TestRankingListsZeroUsageAndMatchesTeamUsage(t *testing.T) {
	f := newRankFixture(t)
	r := f.rank(t, usage.RankingQuery{})
	require.Equal(t, usage.RankDimUser, r.Dim)
	require.Equal(t, "total_tokens", r.SortBy)
	require.Equal(t, "desc", r.SortOrder)
	require.Equal(t, 1, r.Page)
	require.Equal(t, 10, r.PageSize)
	require.Equal(t, []string{"heavy@x.co", "light@x.co", "gone@x.co", "idle@x.co"}, emails(r))
	require.EqualValues(t, 4, r.Total)
	require.EqualValues(t, 3, r.Active)
	for i, it := range r.Items {
		require.EqualValues(t, i+1, it.Rank)
		require.Empty(t, it.KeyName, "dim user carries no key")
	}

	heavy := r.Items[0]
	require.Equal(t, f.heavy.ID, heavy.MemberID)
	require.Equal(t, f.heavy.NativeUserID, heavy.NativeUserID)
	require.Equal(t, "Hea Vy", heavy.DisplayName)
	require.Equal(t, "alpha", heavy.TeamCode)
	require.EqualValues(t, 2, heavy.Requests)
	require.EqualValues(t, 500, heavy.InputTokens)
	require.EqualValues(t, 1000, heavy.TotalTokens)
	require.InDelta(t, 3, heavy.Cost, 1e-9)
	require.NotNil(t, heavy.CacheHitRate)
	require.InDelta(t, 150.0/800, *heavy.CacheHitRate, 1e-9)
	require.EqualValues(t, 2, heavy.Latency.TTFTSamples)
	require.InDelta(t, 200, *heavy.Latency.TTFTP50, 1e-9)

	light := r.Items[1]
	require.EqualValues(t, 2, light.Requests, "the failed row is a request")
	require.InDelta(t, 1, light.Cost, 1e-9, "but adds nothing to the cost")
	require.Equal(t, "removed", r.Items[2].MemberStatus)

	idle := r.Items[3]
	require.Equal(t, f.idle.ID, idle.MemberID)
	require.Zero(t, idle.Requests)
	require.Zero(t, idle.TotalTokens)
	require.Zero(t, idle.Cost)
	require.Nil(t, idle.CacheHitRate)
	require.Nil(t, idle.Latency.TTFTP90)

	// The totals cover the listed rows; with the unlisted part they are TeamUsage's.
	tu, err := f.e.svc.TeamUsage(context.Background(), f.root.Path, false, f.alpha.ID, false, t0, t2)
	require.NoError(t, err)
	require.Equal(t, tu.Metrics.Requests, r.Totals.Requests+r.Unlisted.Requests)
	require.Equal(t, tu.Metrics.TotalTokens, r.Totals.TotalTokens+r.Unlisted.TotalTokens)
	require.Equal(t, tu.Metrics.InputTokens, r.Totals.InputTokens+r.Unlisted.InputTokens)
	require.Equal(t, tu.Metrics.CacheReadTokens, r.Totals.CacheReadTokens+r.Unlisted.CacheReadTokens)
	require.InDelta(t, tu.TotalCost, r.Totals.Cost+r.Unlisted.Cost, 1e-9)
	require.Equal(t, tu.UnlistedUsage, r.Unlisted.Metrics)
	require.InDelta(t, tu.UnlistedCost, r.Unlisted.Cost, 1e-9)
	require.EqualValues(t, 7, r.Unlisted.TotalTokens)
	for _, mu := range tu.ByMember {
		var found bool
		for _, it := range r.Items {
			if it.MemberID == mu.MemberID {
				found = true
				require.Equal(t, mu.Metrics, it.Metrics, mu.Email)
				require.InDelta(t, mu.Cost, it.Cost, 1e-9, mu.Email)
			}
		}
		require.True(t, found, "member %s of TeamUsage is ranked", mu.Email)
	}
	require.Len(t, r.Items, len(tu.ByMember))
}

func TestRankingSortsBothWaysWithNullsLast(t *testing.T) {
	f := newRankFixture(t)
	asc := f.rank(t, usage.RankingQuery{SortOrder: "asc"})
	require.Equal(t, []string{"idle@x.co", "gone@x.co", "light@x.co", "heavy@x.co"}, emails(asc))

	byCost := f.rank(t, usage.RankingQuery{SortBy: "cost", SortOrder: "asc"})
	require.Equal(t, []string{"idle@x.co", "gone@x.co", "light@x.co", "heavy@x.co"}, emails(byCost))

	// Only heavy has a TTFT sample: first in both directions, the rest by the
	// tie-break (total tokens, requests, id).
	for _, dir := range []string{"asc", "desc"} {
		r := f.rank(t, usage.RankingQuery{SortBy: "ttft_p90", SortOrder: dir})
		require.Equal(t, []string{"heavy@x.co", "light@x.co", "gone@x.co", "idle@x.co"}, emails(r), dir)
		hit := f.rank(t, usage.RankingQuery{SortBy: "cache_hit_rate", SortOrder: dir})
		require.Equal(t, "idle@x.co", hit.Items[3].Email, "no input: last %s", dir)
	}

	// TPOT: only heavy has a sample (streamed, output >= 10 tokens).
	tpot := f.rank(t, usage.RankingQuery{SortBy: "tpot_p50", SortOrder: "asc"})
	require.Equal(t, "heavy@x.co", tpot.Items[0].Email)
	require.NotNil(t, tpot.Items[0].Latency.TPOTP50)
	require.Nil(t, tpot.Items[1].Latency.TPOTP50)

	// Last use: the latest of the member's keys, outside the window too; the
	// members whose keys were never used come last both ways.
	lastDesc := f.rank(t, usage.RankingQuery{SortBy: "last_used_at", SortOrder: "desc"})
	require.Equal(t, []string{"heavy@x.co", "light@x.co", "gone@x.co", "idle@x.co"}, emails(lastDesc))
	require.True(t, lastDesc.Items[0].LastUsedAt.Equal(t1))
	require.Nil(t, lastDesc.Items[3].LastUsedAt)
	lastAsc := f.rank(t, usage.RankingQuery{SortBy: "last_used_at", SortOrder: "asc"})
	require.Equal(t, []string{"light@x.co", "heavy@x.co", "gone@x.co", "idle@x.co"}, emails(lastAsc))

	// member sorts on what the cell shows: the name, else the address.
	_, err := f.e.db.Exec(`UPDATE gatex_users SET display_name = 'Aaron' WHERE id = $1`, f.light.GatexUserID)
	require.NoError(t, err)
	_, err = f.e.db.Exec(`UPDATE gatex_users SET display_name = '' WHERE id = $1`, f.idle.GatexUserID)
	require.NoError(t, err)
	byName := f.rank(t, usage.RankingQuery{SortBy: "member", SortOrder: "asc"})
	require.Equal(t, []string{"light@x.co", "gone@x.co", "heavy@x.co", "idle@x.co"}, emails(byName))

	// 输入 Token is the whole input, cache included: gone's cache reads put
	// it first, though its uncached input is the smallest.
	var goneK int64
	require.NoError(t, f.e.db.QueryRow(`SELECT id FROM api_keys WHERE user_id = $1`, f.gone.NativeUserID).Scan(&goneK))
	f.e.use(f.gone.NativeUserID, goneK, [4]int{0, 0, 0, 5000}, 0.1, 0, t1)
	in := f.rank(t, usage.RankingQuery{SortBy: "total_input_tokens"})
	require.Equal(t, []string{"gone@x.co", "heavy@x.co", "light@x.co", "idle@x.co"}, emails(in))
	raw := f.rank(t, usage.RankingQuery{SortBy: "input_tokens"})
	require.Equal(t, []string{"heavy@x.co", "light@x.co", "gone@x.co", "idle@x.co"}, emails(raw))

	// Old dashboard names still work.
	old := f.rank(t, usage.RankingQuery{SortBy: "tokens"})
	require.Equal(t, "total_tokens", old.SortBy)
	require.Equal(t, "ttft_p90", f.rank(t, usage.RankingQuery{SortBy: "ttft"}).SortBy)
}

func TestRankingFiltersAndPages(t *testing.T) {
	f := newRankFixture(t)
	active := f.rank(t, usage.RankingQuery{Usage: usage.RankUsageActive})
	require.Equal(t, []string{"heavy@x.co", "light@x.co", "gone@x.co"}, emails(active))
	require.EqualValues(t, 3, active.Total)

	idle := f.rank(t, usage.RankingQuery{Usage: usage.RankUsageIdle})
	require.Equal(t, []string{"idle@x.co"}, emails(idle))
	require.EqualValues(t, 1, idle.Total)
	require.Zero(t, idle.Totals.Requests)
	// All and Active describe the searched rows whatever the usage filter.
	for _, r := range []*usage.Ranking{active, idle} {
		require.EqualValues(t, 4, r.All)
		require.EqualValues(t, 3, r.Active)
	}
	searched := f.rank(t, usage.RankingQuery{Q: "idle", Usage: usage.RankUsageActive})
	require.Empty(t, searched.Items)
	require.EqualValues(t, 1, searched.All)
	require.Zero(t, searched.Active)

	// Email or display name, case-insensitive; LIKE wildcards are literal.
	require.Equal(t, []string{"heavy@x.co"}, emails(f.rank(t, usage.RankingQuery{Q: " hea VY "})))
	require.Equal(t, []string{"light@x.co"}, emails(f.rank(t, usage.RankingQuery{Q: "i_g"})))
	require.Empty(t, f.rank(t, usage.RankingQuery{Q: "%"}).Items)
	q := f.rank(t, usage.RankingQuery{Q: "x.co", Usage: usage.RankUsageActive})
	require.EqualValues(t, 3, q.Total)
	require.EqualValues(t, 1150, q.Totals.TotalTokens)
	require.Equal(t, f.rank(t, usage.RankingQuery{}).Totals, q.Totals, "idle adds nothing to the totals")

	p1 := f.rank(t, usage.RankingQuery{PageSize: 3})
	p2 := f.rank(t, usage.RankingQuery{PageSize: 3, Page: 2})
	require.Equal(t, []string{"heavy@x.co", "light@x.co", "gone@x.co"}, emails(p1))
	require.Equal(t, []string{"idle@x.co"}, emails(p2))
	require.EqualValues(t, 4, p2.Items[0].Rank)
	require.Equal(t, p1.Totals, p2.Totals)
	require.EqualValues(t, 4, p2.Total)

	// A page past the end still answers the counts and totals.
	far := f.rank(t, usage.RankingQuery{Page: 9})
	require.Empty(t, far.Items)
	require.EqualValues(t, 4, far.Total)
	require.EqualValues(t, 3, far.Active)
	require.Equal(t, p1.Totals, far.Totals)
}

func TestRankingByKey(t *testing.T) {
	f := newRankFixture(t)
	r := f.rank(t, usage.RankingQuery{Dim: usage.RankDimKey})
	// The deleted key without usage is not listed; gone's key is (gone is a
	// listed member row); purged's key and beta's are not. prod and batch tie
	// on tokens and requests: the lower key id first.
	require.Equal(t, []string{"prod", "batch", "laptop", "old", "unused"}, keyNames(r))
	require.EqualValues(t, 5, r.Total)
	require.EqualValues(t, 4, r.Active)
	users := f.rank(t, usage.RankingQuery{})
	require.Equal(t, users.Totals, r.Totals, "the keys of the listed members carry all their usage")
	require.Equal(t, users.Unlisted, r.Unlisted)

	batch := r.Items[1]
	require.Equal(t, f.heavyK2, batch.KeyID)
	require.Equal(t, f.heavy.ID, batch.MemberID)
	require.Equal(t, "heavy@x.co", batch.Email)
	require.Equal(t, "sk-h****wxyz", batch.MaskedKey)
	require.Equal(t, teamsvc.MaskKey("sk-heavy-two-abcdefghijklmnopqrstuvwxyz"), batch.MaskedKey)
	require.Equal(t, "active", batch.KeyStatus)
	require.False(t, batch.KeyDeleted)
	require.NotNil(t, batch.KeyCreatedAt)
	require.EqualValues(t, 500, batch.TotalTokens)
	require.EqualValues(t, 2, r.Items[1].Rank)
	for _, it := range r.Items {
		require.NotContains(t, it.MaskedKey, "abcdefgh", "the key value never leaves the database")
	}

	// A deleted key with usage in the window is listed and marked; its value is
	// upstream's tombstone, so it shows no mask at all.
	f.e.deleteKey(f.heavyK1)
	r = f.rank(t, usage.RankingQuery{Dim: usage.RankDimKey, Usage: usage.RankUsageActive})
	require.Equal(t, []string{"prod", "batch", "laptop", "old"}, keyNames(r))
	require.True(t, r.Items[0].KeyDeleted)
	require.Empty(t, r.Items[0].MaskedKey)
	require.Equal(t, "sk-h****wxyz", r.Items[1].MaskedKey)

	// Group: keys without one last in both directions.
	var grp int64
	require.NoError(t, f.e.db.QueryRow(`INSERT INTO groups (name) VALUES ('g-main') RETURNING id`).Scan(&grp))
	_, err := f.e.db.Exec(`UPDATE api_keys SET group_id = $2 WHERE id = $1`, f.lightK1, grp)
	require.NoError(t, err)
	for _, dir := range []string{"asc", "desc"} {
		g := f.rank(t, usage.RankingQuery{Dim: usage.RankDimKey, SortBy: "group", SortOrder: dir})
		require.Equal(t, []string{"laptop", "prod", "batch", "old", "unused"}, keyNames(g), dir)
		require.Equal(t, "g-main", g.Items[0].GroupName)
		require.Equal(t, grp, *g.Items[0].GroupID)
	}
	// Last use: the key's own, nulls last both ways.
	lu := f.rank(t, usage.RankingQuery{Dim: usage.RankDimKey, SortBy: "last_used_at", SortOrder: "asc"})
	require.Equal(t, []string{"laptop", "prod", "batch", "old", "unused"}, keyNames(lu))

	// Search: key name, member email or display name.
	require.Equal(t, []string{"laptop"}, keyNames(f.rank(t, usage.RankingQuery{Dim: usage.RankDimKey, Q: "LAPTOP"})))
	require.Equal(t, []string{"prod", "batch"}, keyNames(f.rank(t, usage.RankingQuery{Dim: usage.RankDimKey, Q: "hea vy"})))
	require.Empty(t, f.rank(t, usage.RankingQuery{Dim: usage.RankDimKey, Q: "sk-heavy"}).Items, "never the key value")

	byName := f.rank(t, usage.RankingQuery{Dim: usage.RankDimKey, SortBy: "key", SortOrder: "asc"})
	require.Equal(t, []string{"batch", "laptop", "old", "prod", "unused"}, keyNames(byName))
	idle := f.rank(t, usage.RankingQuery{Dim: usage.RankDimKey, Usage: usage.RankUsageIdle})
	require.Equal(t, []string{"unused"}, keyNames(idle))
}

func TestRankingScope(t *testing.T) {
	f := newRankFixture(t)
	ctx := context.Background()
	svc := f.e.svc
	q := usage.RankingQuery{}

	// Outside the actor's scope: not found, like a missing team.
	_, err := svc.TeamRanking(ctx, f.beta.Path, false, f.alpha.ID, false, t0, t2, q)
	require.ErrorIs(t, err, domain.ErrNotFound)
	_, err = svc.TeamRanking(ctx, f.root.Path, false, 999999, false, t0, t2, q)
	require.ErrorIs(t, err, domain.ErrNotFound)

	// The subtree adds beta's member; the root alone has none.
	sub, err := svc.TeamRanking(ctx, f.root.Path, false, f.root.ID, true, t0, t2, q)
	require.NoError(t, err)
	require.Equal(t, []string{"other@x.co", "heavy@x.co", "light@x.co", "gone@x.co", "idle@x.co"}, emails(sub))
	require.Equal(t, "beta", sub.Items[0].TeamCode)
	own, err := svc.TeamRanking(ctx, f.root.Path, false, f.root.ID, false, t0, t2, q)
	require.NoError(t, err)
	require.Empty(t, own.Items)
	require.Zero(t, own.Total)

	// An upstream admin row is hidden from everyone but the platform.
	_, err = f.e.db.Exec(`UPDATE gatex_gateway_users SET role = 'admin' WHERE id = $1`, f.heavy.NativeUserID)
	require.NoError(t, err)
	hidden := f.rank(t, q)
	require.NotContains(t, emails(hidden), "heavy@x.co")
	keys := f.rank(t, usage.RankingQuery{Dim: usage.RankDimKey})
	require.NotContains(t, keyNames(keys), "prod")
	plat, err := svc.TeamRanking(ctx, f.root.Path, true, f.alpha.ID, false, t0, t2, q)
	require.NoError(t, err)
	require.Contains(t, emails(plat), "heavy@x.co")
	tu, err := svc.TeamUsage(ctx, f.root.Path, false, f.alpha.ID, false, t0, t2)
	require.NoError(t, err)
	require.Equal(t, tu.Metrics.TotalTokens, hidden.Totals.TotalTokens+hidden.Unlisted.TotalTokens)

	// A soft-deleted team's members are unlisted.
	_, err = f.e.st.RemoveMember(ctx, f.other.ID)
	require.NoError(t, err)
	require.NoError(t, f.e.st.SoftDeleteTeam(ctx, f.beta.ID))
	sub, err = svc.TeamRanking(ctx, f.root.Path, true, f.root.ID, true, t0, t2, q)
	require.NoError(t, err)
	require.NotContains(t, emails(sub), "other@x.co")
	require.EqualValues(t, 18000+7, sub.Unlisted.TotalTokens)
}

// TestRankingTotalsMatchTeamUsage: for every way of asking (single team or
// subtree, platform or not, a live or a soft-deleted target team) the ranking
// totals plus the unlisted part are TeamUsage's totals, cost included, and both
// dimensions agree.
func TestRankingTotalsMatchTeamUsage(t *testing.T) {
	f := newRankFixture(t)
	ctx := context.Background()
	// heavy is an upstream admin: counted for the platform only.
	_, err := f.e.db.Exec(`UPDATE gatex_gateway_users SET role = 'admin' WHERE id = $1`, f.heavy.NativeUserID)
	require.NoError(t, err)
	check := func(name string, team int64, subtree, platform bool) {
		t.Helper()
		tu, err := f.e.svc.TeamUsage(ctx, f.root.Path, platform, team, subtree, t0, t2)
		require.NoError(t, err)
		for _, dim := range []string{usage.RankDimUser, usage.RankDimKey} {
			r, err := f.e.svc.TeamRanking(ctx, f.root.Path, platform, team, subtree, t0, t2, usage.RankingQuery{Dim: dim})
			require.NoError(t, err)
			var sum usage.Metrics
			sum.Requests = r.Totals.Requests + r.Unlisted.Requests
			sum.InputTokens = r.Totals.InputTokens + r.Unlisted.InputTokens
			sum.OutputTokens = r.Totals.OutputTokens + r.Unlisted.OutputTokens
			sum.CacheCreationTokens = r.Totals.CacheCreationTokens + r.Unlisted.CacheCreationTokens
			sum.CacheReadTokens = r.Totals.CacheReadTokens + r.Unlisted.CacheReadTokens
			sum.TotalTokens = r.Totals.TotalTokens + r.Unlisted.TotalTokens
			require.Equal(t, tu.Metrics, sum, "%s %s", name, dim)
			require.InDelta(t, tu.TotalCost, r.Totals.Cost+r.Unlisted.Cost, 1e-9, "%s %s", name, dim)
			require.Equal(t, tu.UnlistedUsage, r.Unlisted.Metrics, "%s %s", name, dim)
			require.InDelta(t, tu.UnlistedCost, r.Unlisted.Cost, 1e-9, "%s %s", name, dim)
			if dim == usage.RankDimUser {
				require.Len(t, r.Items, len(tu.ByMember), name)
			}
		}
	}
	for _, platform := range []bool{false, true} {
		check(fmt.Sprintf("alpha platform=%v", platform), f.alpha.ID, false, platform)
		check(fmt.Sprintf("root subtree platform=%v", platform), f.root.ID, true, platform)
	}
	_, err = f.e.st.RemoveMember(ctx, f.other.ID)
	require.NoError(t, err)
	require.NoError(t, f.e.st.SoftDeleteTeam(ctx, f.beta.ID))
	for _, platform := range []bool{false, true} {
		check(fmt.Sprintf("deleted beta platform=%v", platform), f.beta.ID, false, platform)
		check(fmt.Sprintf("root subtree after beta platform=%v", platform), f.root.ID, true, platform)
	}
	gone, err := f.e.svc.TeamRanking(ctx, f.root.Path, false, f.beta.ID, false, t0, t2, usage.RankingQuery{})
	require.NoError(t, err)
	require.Empty(t, gone.Items)
	require.EqualValues(t, 18000, gone.Unlisted.TotalTokens)
}

// TestPlatformRanking: every live member row of the platform (upstream admins
// included) plus the upstream users with usage that no live member row owns
// (known=false), narrowed by model and group; the totals are every usage row of
// the window.
func TestPlatformRanking(t *testing.T) {
	f := newRankFixture(t)
	ctx := context.Background()
	svc := f.e.svc
	_, err := f.e.db.Exec(`UPDATE gatex_gateway_users SET role = 'admin' WHERE id = $1`, f.heavy.NativeUserID)
	require.NoError(t, err)
	const purgedEmail = "purged@x.co"
	// An upstream account that was never a member row: its own address.
	stray := f.e.native(ctx, "stray@native.test")
	strayK := f.e.apiKey(stray, "stray-key", "sk-stray-abcdefghijklmnopqrstuvwxyz")
	f.e.use(stray, strayK, [4]int{1, 1, 0, 0}, 0.01, 0, t1)

	r, err := svc.PlatformRanking(ctx, t0, t2, usage.DashboardFilter{}, usage.RankingQuery{})
	require.NoError(t, err)
	require.Equal(t, []string{"other@x.co", "heavy@x.co", "light@x.co", "gone@x.co", purgedEmail, "stray@native.test", "idle@x.co"}, emails(r))
	require.EqualValues(t, 7, r.Total)
	require.EqualValues(t, 7, r.All)
	require.EqualValues(t, 6, r.Active)
	// The soft-deleted member row keeps its person and team, flagged.
	purged := r.Items[4]
	require.False(t, purged.Known)
	require.Equal(t, f.purged.NativeUserID, purged.NativeUserID)
	require.Equal(t, f.purged.ID, purged.MemberID)
	require.Equal(t, "Purged", purged.DisplayName)
	require.Equal(t, "alpha", purged.TeamCode)
	require.True(t, purged.MemberPurged)
	require.False(t, purged.TeamDeleted)
	require.EqualValues(t, 7, purged.TotalTokens)
	strayRow := r.Items[5]
	require.False(t, strayRow.Known)
	require.Zero(t, strayRow.MemberID)
	require.Empty(t, strayRow.TeamCode)
	require.False(t, strayRow.MemberPurged)
	for _, it := range r.Items {
		if it.Email != purgedEmail && it.Email != "stray@native.test" {
			require.True(t, it.Known, it.Email)
			require.NotZero(t, it.MemberID, it.Email)
			require.False(t, it.MemberPurged || it.TeamDeleted, it.Email)
		}
	}
	require.Equal(t, "beta", r.Items[0].TeamCode)
	require.Equal(t, usage.RankingTotals{}, r.Unlisted)

	// The totals are every usage row of the window.
	var want usage.RankingTotals
	require.NoError(t, f.e.db.QueryRow(`SELECT COUNT(*), SUM(input_tokens + output_tokens + cache_creation_tokens + cache_read_tokens),
  COALESCE(SUM(actual_cost) FILTER (WHERE actual_cost > 0), 0) FROM usage_logs WHERE created_at >= $1 AND created_at < $2`, t0, t2).
		Scan(&want.Requests, &want.TotalTokens, &want.Cost))
	require.Equal(t, want.Requests, r.Totals.Requests)
	require.Equal(t, want.TotalTokens, r.Totals.TotalTokens)
	require.InDelta(t, want.Cost, r.Totals.Cost, 1e-9)

	keys, err := svc.PlatformRanking(ctx, t0, t2, usage.DashboardFilter{}, usage.RankingQuery{Dim: usage.RankDimKey})
	require.NoError(t, err)
	require.Equal(t, []string{"elsewhere", "prod", "batch", "laptop", "old", "older", "stray-key", "unused"}, keyNames(keys))
	require.False(t, keys.Items[5].Known)
	require.Equal(t, purgedEmail, keys.Items[5].Email)
	require.Equal(t, "alpha", keys.Items[5].TeamCode)
	require.True(t, keys.Items[5].MemberPurged)
	require.Equal(t, "sk-p****wxyz", keys.Items[5].MaskedKey)
	require.Equal(t, "stray@native.test", keys.Items[6].Email)
	require.Equal(t, r.Totals, keys.Totals)

	// Search reaches the unknown rows by the upstream address and the removed
	// member by their real name.
	s, err := svc.PlatformRanking(ctx, t0, t2, usage.DashboardFilter{}, usage.RankingQuery{Q: "native.test"})
	require.NoError(t, err)
	require.Equal(t, []string{purgedEmail, "stray@native.test"}, emails(s))
	s, err = svc.PlatformRanking(ctx, t0, t2, usage.DashboardFilter{}, usage.RankingQuery{Q: "purg"})
	require.NoError(t, err)
	require.Equal(t, []string{purgedEmail}, emails(s))
	// Team: the row without a team last both ways.
	for _, dir := range []string{"asc", "desc"} {
		byTeam, err := svc.PlatformRanking(ctx, t0, t2, usage.DashboardFilter{}, usage.RankingQuery{SortBy: "team", SortOrder: dir})
		require.NoError(t, err)
		require.Equal(t, "stray@native.test", byTeam.Items[6].Email, dir)
	}

	// The model filter narrows the usage: every member row stays (with zero),
	// an unknown user only while it has matching usage.
	f.e.use(f.idle.NativeUserID, f.idleK, [4]int{10, 5, 0, 0}, 0.1, 0, t1)
	_, err = f.e.db.Exec(`UPDATE usage_logs SET model = 'x' WHERE api_key_id = $1 AND created_at = $2`, f.idleK, t1)
	require.NoError(t, err)
	m, err := svc.PlatformRanking(ctx, t0, t2, usage.DashboardFilter{Model: "x"}, usage.RankingQuery{})
	require.NoError(t, err)
	require.Equal(t, "idle@x.co", m.Items[0].Email)
	require.EqualValues(t, 15, m.Items[0].TotalTokens)
	require.EqualValues(t, 5, m.Total)
	require.EqualValues(t, 1, m.Active)
	require.NotContains(t, emails(m), purgedEmail)
	require.EqualValues(t, 15, m.Totals.TotalTokens)
	// Search and the model filter together (their parameters are numbered
	// apart).
	mq, err := svc.PlatformRanking(ctx, t0, t2, usage.DashboardFilter{Model: "x"}, usage.RankingQuery{Q: "IDLE", Dim: usage.RankDimKey})
	require.NoError(t, err)
	require.Equal(t, []string{"unused"}, keyNames(mq))
	require.EqualValues(t, 15, mq.Items[0].TotalTokens)

	// Group filter.
	var grp int64
	require.NoError(t, f.e.db.QueryRow(`INSERT INTO groups (name) VALUES ('g-main') RETURNING id`).Scan(&grp))
	_, err = f.e.db.Exec(`UPDATE usage_logs SET group_id = $1 WHERE api_key_id = $2`, grp, f.lightK1)
	require.NoError(t, err)
	g, err := svc.PlatformRanking(ctx, t0, t2, usage.DashboardFilter{GroupID: grp}, usage.RankingQuery{Usage: usage.RankUsageActive})
	require.NoError(t, err)
	require.Equal(t, []string{"light@x.co"}, emails(g))

	// A member of a soft-deleted team: its person and team, flagged.
	_, err = f.e.st.RemoveMember(ctx, f.other.ID)
	require.NoError(t, err)
	require.NoError(t, f.e.st.SoftDeleteTeam(ctx, f.beta.ID))
	d, err := svc.PlatformRanking(ctx, t0, t2, usage.DashboardFilter{}, usage.RankingQuery{PageSize: 1})
	require.NoError(t, err)
	o := d.Items[0]
	require.Equal(t, "other@x.co", o.Email)
	require.False(t, o.Known)
	require.Equal(t, f.other.ID, o.MemberID)
	require.Equal(t, "beta", o.TeamCode)
	require.True(t, o.TeamDeleted)
	require.False(t, o.MemberPurged)

	_, err = svc.PlatformRanking(ctx, t0, t2, usage.DashboardFilter{}, usage.RankingQuery{SortBy: "bogus"})
	require.ErrorIs(t, err, usage.ErrInvalidRanking)
}

// TestMeasureRanking is a measurement, not a regression test: it runs only with
// GATEX_MEASURE=1. TestMeasureLargeSubtree's shape (5,000 member rows, 400 usage
// rows each over 100 days, 1M rows of 5,000 other users), but every member row
// has its own key and every usage row is streamed with a first token, so the
// latency percentiles have samples.
func TestMeasureRanking(t *testing.T) {
	if os.Getenv("GATEX_MEASURE") == "" {
		t.Skip("set GATEX_MEASURE=1")
	}
	e := newEnv(t)
	ctx := context.Background()
	root := e.team(0, "")
	exec := func(q string, args ...any) {
		t.Helper()
		_, err := e.db.Exec(q, args...)
		require.NoError(t, err)
	}
	seed := time.Now()
	exec(`INSERT INTO gatex_gateway_users (email, password_hash) SELECT 'm'||g||'@n.test','x' FROM generate_series(1,10000) g`)
	exec(`
WITH gu AS (INSERT INTO gatex_users (email, password_hash) SELECT 'g'||g||'@x.test','h' FROM generate_series(1,5000) g RETURNING id, email)
INSERT INTO gatex_members (gatex_user_id, team_id, role, native_user_id)
SELECT gu.id, $1, 'team_member', u.id
FROM gu JOIN gatex_gateway_users u ON u.email = 'm' || substr(gu.email, 2, length(gu.email) - 8) || '@n.test'`, root.ID)
	exec(`INSERT INTO api_keys (user_id, key, name) SELECT id, 'sk-measure-' || id || '-abcdefghijklmnop', 'k' || id FROM gatex_gateway_users`)
	exec(`
INSERT INTO usage_logs (user_id, api_key_id, account_id, model, input_tokens, output_tokens, cache_creation_tokens, cache_read_tokens,
  actual_cost, total_cost, stream, first_token_ms, duration_ms, created_at)
SELECT u.id, k.id, $1, 'm', 100 + (g % 900), 10 + (g % 90), g % 7, g % 300, 0.01 + (g % 50) / 1000.0, 0.01 + (g % 50) / 1000.0,
       true, 200 + (g * 37) % 3000, 4000 + (g * 53) % 9000, NOW() - (g * 6 || ' minutes')::interval
FROM (SELECT id FROM gatex_gateway_users ORDER BY id LIMIT 5000) u JOIN api_keys k ON k.user_id = u.id, generate_series(1, 400) g`, e.acct)
	exec(`
INSERT INTO usage_logs (user_id, api_key_id, account_id, model, input_tokens, output_tokens, cache_creation_tokens, cache_read_tokens, actual_cost, total_cost, created_at)
SELECT u.id, k.id, $1, 'm', 100, 10, 0, 0, 0.02, 0.02, NOW() - (g * 11 || ' minutes')::interval
FROM (SELECT id FROM gatex_gateway_users ORDER BY id OFFSET 5000 LIMIT 5000) u JOIN api_keys k ON k.user_id = u.id, generate_series(1, 200) g`, e.acct)
	exec(`ANALYZE`)
	t.Logf("seeded in %s", time.Since(seed).Round(time.Second))

	for _, days := range []int{7, 30, 93} {
		end := time.Now()
		start := end.Add(-time.Duration(days) * 24 * time.Hour)
		for _, q := range []usage.RankingQuery{
			{}, {SortBy: "ttft_p90", SortOrder: "asc"}, {Q: "g42"}, {Page: 300},
			{Dim: usage.RankDimKey}, {Dim: usage.RankDimKey, SortBy: "last_used_at"},
			// the CSV export's one page
			{PageSize: usage.MaxRankPageSize}, {Dim: usage.RankDimKey, PageSize: usage.MaxRankPageSize},
		} {
			t1 := time.Now()
			r, err := e.svc.TeamRanking(ctx, root.Path, true, root.ID, true, start, end, q)
			require.NoError(t, err)
			t.Logf("%2d days %-5s sort=%-12s q=%-4q page=%-3d: %s (total=%d requests=%d)", days, q.Dim, r.SortBy, q.Q, r.Page,
				time.Since(t1).Round(time.Millisecond), r.Total, r.Totals.Requests)
			// The platform (wide) mode reads every usage row of the window.
			t1 = time.Now()
			p, err := e.svc.PlatformRanking(ctx, start, end, usage.DashboardFilter{}, q)
			require.NoError(t, err)
			t.Logf("%2d days %-5s sort=%-12s q=%-4q page=%-3d: %s platform (total=%d requests=%d)", days, q.Dim, p.SortBy, q.Q, p.Page,
				time.Since(t1).Round(time.Millisecond), p.Total, p.Totals.Requests)
		}
		t1 := time.Now()
		_, err := e.svc.TeamUsage(ctx, root.Path, true, root.ID, true, start, end)
		require.NoError(t, err)
		t.Logf("%2d days TeamUsage for comparison: %s", days, time.Since(t1).Round(time.Millisecond))
	}
}

func TestRankingRejectsBadQueries(t *testing.T) {
	f := newRankFixture(t)
	for _, q := range []usage.RankingQuery{
		{Dim: "team"}, {Usage: "some"}, {SortBy: "bogus"}, {SortBy: "key"}, {SortBy: "group"},
		{SortOrder: "up"}, {Page: -1}, {PageSize: -1}, {PageSize: usage.MaxRankPageSize + 1},
		{SortBy: "total_tokens; DROP TABLE gatex_gateway_users"},
	} {
		_, err := f.e.svc.TeamRanking(context.Background(), f.root.Path, false, f.alpha.ID, false, t0, t2, q)
		require.ErrorIs(t, err, usage.ErrInvalidRanking, "%+v", q)
	}
	_, err := f.e.svc.TeamRanking(context.Background(), f.root.Path, false, f.alpha.ID, false, t0, t0.Add(94*24*time.Hour), usage.RankingQuery{})
	require.ErrorIs(t, err, usage.ErrRangeTooLarge)
}
