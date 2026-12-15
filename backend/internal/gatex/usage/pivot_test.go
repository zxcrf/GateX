//go:build integration

package usage_test

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/Wei-Shaw/sub2api/internal/gatex/domain"
	"github.com/Wei-Shaw/sub2api/internal/gatex/usage"
)

// pivotFixture: teams alpha and beta under root, sub under alpha.
//
//	ann    alpha  model-a 1000 tok cost 2, model-b 100 tok cost 1
//	bob    alpha  model-a  500 tok cost 1
//	boss   alpha  an upstream admin: model-a 70 tok cost 0.7
//	cat    sub    model-b  300 tok cost 3
//	dan    beta   model-a 9000 tok cost 9
//	stray  no member row: model-c 50 tok cost 0.5
//
// in the window [t1, t2), and in the 48 hours before it dan model-b 5000 and
// ann model-a 10.
type pivotFixture struct {
	e                        *env
	root, alpha, beta, sub   *domain.Team
	ann, bob, boss, cat, dan *domain.Member
	stray                    int64
	annK, bobK, catK, danK   int64
	bossK, strayK            int64
	window                   usage.PivotWindow
}

func (e *env) pivotUse(native, key int64, model string, tokens int, cost float64, at time.Time) {
	e.t.Helper()
	_, err := e.db.Exec(`INSERT INTO usage_logs (user_id, api_key_id, account_id, model, input_tokens, output_tokens,
  cache_creation_tokens, cache_read_tokens, actual_cost, total_cost, created_at)
VALUES ($1,$2,$3,$4,$5,0,0,0,$6,$6,$7)`, native, key, e.acct, model, tokens, cost, at)
	require.NoError(e.t, err)
}

func newPivotFixture(t *testing.T) *pivotFixture {
	e := newEnv(t)
	f := &pivotFixture{e: e}
	f.root = e.team(0, "")
	f.alpha = e.team(f.root.ID, "alpha")
	f.beta = e.team(f.root.ID, "beta")
	f.sub = e.team(f.alpha.ID, "sub")
	f.ann = e.person(f.alpha.ID, "ann@x.co", "Ann")
	f.bob = e.person(f.alpha.ID, "bob@x.co", "")
	f.boss = e.person(f.alpha.ID, "boss@x.co", "Boss")
	f.cat = e.person(f.sub.ID, "cat@x.co", "Cat")
	f.dan = e.person(f.beta.ID, "dan@x.co", "Dan")
	f.stray = e.native(context.Background(), "stray@native.test")
	_, err := e.db.Exec(`UPDATE gatex_gateway_users SET role = 'admin' WHERE id = $1`, f.boss.NativeUserID)
	require.NoError(t, err)

	f.annK = e.apiKey(f.ann.NativeUserID, "ann-prod", "sk-ann-abcdefghijklmnopqrstuvwxyz")
	f.bobK = e.apiKey(f.bob.NativeUserID, "bob-cli", "sk-bob-abcdefghijklmnopqrstuvwxyz")
	f.bossK = e.apiKey(f.boss.NativeUserID, "boss-key", "sk-boss-abcdefghijklmnopqrstuvwxyz")
	f.catK = e.apiKey(f.cat.NativeUserID, "cat-key", "sk-cat-abcdefghijklmnopqrstuvwxyz")
	f.danK = e.apiKey(f.dan.NativeUserID, "dan-key", "sk-dan-abcdefghijklmnopqrstuvwxyz")
	f.strayK = e.apiKey(f.stray, "stray-key", "sk-stray-abcdefghijklmnopqrstuvwxyz")

	at := t1.Add(time.Hour)
	e.pivotUse(f.ann.NativeUserID, f.annK, "model-a", 1000, 2, at)
	e.pivotUse(f.ann.NativeUserID, f.annK, "model-b", 100, 1, at)
	e.pivotUse(f.bob.NativeUserID, f.bobK, "model-a", 500, 1, at)
	e.pivotUse(f.boss.NativeUserID, f.bossK, "model-a", 70, 0.7, at)
	e.pivotUse(f.cat.NativeUserID, f.catK, "model-b", 300, 3, at)
	e.pivotUse(f.dan.NativeUserID, f.danK, "model-a", 9000, 9, at)
	e.pivotUse(f.stray, f.strayK, "model-c", 50, 0.5, at)
	// The previous window [t1-48h, t1).
	e.pivotUse(f.dan.NativeUserID, f.danK, "model-b", 5000, 5, t1.Add(-time.Hour))
	e.pivotUse(f.ann.NativeUserID, f.annK, "model-a", 10, 0.01, t1.Add(-2*time.Hour))
	// Outside both windows.
	e.pivotUse(f.ann.NativeUserID, f.annK, "model-z", 777, 7, t2)

	f.window, err = usage.CustomWindow(t1, t2)
	require.NoError(t, err)
	return f
}

func (f *pivotFixture) platform(t *testing.T, q usage.PivotQuery) *usage.Pivot {
	t.Helper()
	p, err := f.e.svc.PlatformPivot(context.Background(), f.window, q)
	require.NoError(t, err)
	return p
}

func pivotKeys(p *usage.Pivot) []string {
	out := make([]string, len(p.Items))
	for i, it := range p.Items {
		out[i] = it.Key
	}
	return out
}

func pivotTokens(p *usage.Pivot) []int64 {
	out := make([]int64, len(p.Items))
	for i, it := range p.Items {
		out[i] = it.TotalTokens
	}
	return out
}

func TestPivotByModelComparesWithThePreviousWindow(t *testing.T) {
	f := newPivotFixture(t)
	p := f.platform(t, usage.PivotQuery{})
	require.Equal(t, usage.PivotDimModel, p.Dim)
	require.Equal(t, []string{"model-a", "model-b", "model-c"}, pivotKeys(p))
	require.Equal(t, []int64{10570, 400, 50}, pivotTokens(p))
	require.EqualValues(t, 3, p.Total)
	require.EqualValues(t, 11020, p.Totals.TotalTokens)
	require.EqualValues(t, 7, p.Totals.Requests)
	require.InDelta(t, 17.2, p.Totals.Cost, 1e-9)
	require.EqualValues(t, 5010, p.PrevTotals.TotalTokens)

	a, b, c := p.Items[0], p.Items[1], p.Items[2]
	require.EqualValues(t, 1, a.Rank)
	require.Equal(t, "model-a", a.Name)
	require.InDelta(t, 10570.0/11020, a.TokenShare, 1e-9)
	require.InDelta(t, 12.7/17.2, a.CostShare, 1e-9)
	// model-b led the previous window, model-a was second, model-c had none.
	require.NotNil(t, a.Prev.Rank)
	require.EqualValues(t, 2, *a.Prev.Rank)
	require.EqualValues(t, 10, a.Prev.TotalTokens)
	require.NotNil(t, b.Prev.Rank)
	require.EqualValues(t, 1, *b.Prev.Rank)
	require.EqualValues(t, 5000, b.Prev.TotalTokens)
	require.Nil(t, c.Prev.Rank)

	// Sorted by cost ascending; the previous rank follows the same sort.
	p = f.platform(t, usage.PivotQuery{SortBy: "cost", SortOrder: "asc"})
	require.Equal(t, []string{"model-c", "model-b", "model-a"}, pivotKeys(p))
	require.EqualValues(t, 1, *p.Items[2].Prev.Rank)
	require.EqualValues(t, 2, *p.Items[1].Prev.Rank)

	// Paging: the ranks are of the whole result, the totals too.
	p = f.platform(t, usage.PivotQuery{Page: 2, PageSize: 1})
	require.Equal(t, []string{"model-b"}, pivotKeys(p))
	require.EqualValues(t, 2, p.Items[0].Rank)
	require.EqualValues(t, 3, p.Total)
	require.EqualValues(t, 11020, p.Totals.TotalTokens)

	// A page past the end still answers the totals.
	p = f.platform(t, usage.PivotQuery{Page: 9, PageSize: 10})
	require.Empty(t, p.Items)
	require.EqualValues(t, 3, p.Total)
	require.EqualValues(t, 11020, p.Totals.TotalTokens)
}

func TestPivotByTeamListsTheUnassigned(t *testing.T) {
	f := newPivotFixture(t)
	p := f.platform(t, usage.PivotQuery{Dim: usage.PivotDimTeam})
	require.Equal(t, []string{
		fmt.Sprint(f.beta.ID), fmt.Sprint(f.alpha.ID), fmt.Sprint(f.sub.ID), "0",
	}, pivotKeys(p))
	require.Equal(t, []int64{9000, 1670, 300, 50}, pivotTokens(p))
	require.Equal(t, "beta", p.Items[0].Name)
	require.Equal(t, "beta", p.Items[0].Detail)
	require.Equal(t, "", p.Items[3].Name)
	require.EqualValues(t, 0, p.Items[3].ID)

	// The unassigned row drills into its users.
	p = f.platform(t, usage.PivotQuery{Dim: usage.PivotDimUser, Filter: usage.PivotFilter{Unassigned: true}})
	require.Equal(t, []string{fmt.Sprint(f.stray)}, pivotKeys(p))
	require.Equal(t, "stray@native.test", p.Items[0].Detail)
}

func TestPivotDrillsDownAcrossDimensions(t *testing.T) {
	f := newPivotFixture(t)
	// model-a -> its teams -> alpha's users -> ann's keys.
	p := f.platform(t, usage.PivotQuery{Dim: usage.PivotDimTeam, Filter: usage.PivotFilter{Model: "model-a"}})
	require.Equal(t, []int64{9000, 1570}, pivotTokens(p))

	p = f.platform(t, usage.PivotQuery{Dim: usage.PivotDimUser, Filter: usage.PivotFilter{Model: "model-a", TeamID: f.alpha.ID}})
	require.Equal(t, []string{fmt.Sprint(f.ann.NativeUserID), fmt.Sprint(f.bob.NativeUserID), fmt.Sprint(f.boss.NativeUserID)}, pivotKeys(p))
	require.Equal(t, []int64{1000, 500, 70}, pivotTokens(p))
	ann, bob := p.Items[0], p.Items[1]
	require.Equal(t, "Ann", ann.Name)
	require.Equal(t, "ann@x.co", ann.Detail)
	require.Equal(t, f.alpha.ID, ann.TeamID)
	require.Equal(t, "alpha", ann.TeamName)
	// Without a display name the email is the name.
	require.Equal(t, "bob@x.co", bob.Name)
	// ann's previous window had model-a 10 tokens.
	require.EqualValues(t, 1, *ann.Prev.Rank)

	p = f.platform(t, usage.PivotQuery{Dim: usage.PivotDimKey, Filter: usage.PivotFilter{UserID: f.ann.NativeUserID}})
	require.Equal(t, []string{fmt.Sprint(f.annK)}, pivotKeys(p))
	k := p.Items[0]
	require.Equal(t, "ann-prod", k.Name)
	require.Equal(t, "sk-a****wxyz", k.Detail)
	require.Equal(t, f.ann.NativeUserID, k.OwnerUserID)
	require.Equal(t, "ann@x.co", k.OwnerEmail)
	require.Equal(t, "alpha", k.TeamName)
	require.EqualValues(t, 1100, k.TotalTokens)

	// A key back to its models.
	p = f.platform(t, usage.PivotQuery{Dim: usage.PivotDimModel, Filter: usage.PivotFilter{APIKeyID: f.annK}})
	require.Equal(t, []string{"model-a", "model-b"}, pivotKeys(p))
}

func TestTeamPivotStaysInItsScope(t *testing.T) {
	f := newPivotFixture(t)
	ctx := context.Background()
	run := func(platform, subtree bool, q usage.PivotQuery) *usage.Pivot {
		t.Helper()
		p, err := f.e.svc.TeamPivot(ctx, f.alpha.Path, platform, f.alpha.ID, subtree, f.window, q)
		require.NoError(t, err)
		return p
	}
	// A team admin: no upstream admin, no sub-team without subtree.
	p := run(false, false, usage.PivotQuery{Dim: usage.PivotDimUser})
	require.Equal(t, []string{fmt.Sprint(f.ann.NativeUserID), fmt.Sprint(f.bob.NativeUserID)}, pivotKeys(p))
	require.EqualValues(t, 1600, p.Totals.TotalTokens)

	p = run(false, true, usage.PivotQuery{Dim: usage.PivotDimTeam})
	require.Equal(t, []string{fmt.Sprint(f.alpha.ID), fmt.Sprint(f.sub.ID)}, pivotKeys(p))
	require.Equal(t, []int64{1600, 300}, pivotTokens(p))

	// The platform admin sees the upstream admin too.
	p = run(true, false, usage.PivotQuery{})
	require.EqualValues(t, 1670, p.Totals.TotalTokens)

	// A filter outside the scope finds nothing (never another team's usage).
	p = run(false, true, usage.PivotQuery{Filter: usage.PivotFilter{UserID: f.dan.NativeUserID}})
	require.Empty(t, p.Items)
	require.EqualValues(t, 0, p.Totals.TotalTokens)

	// A team outside the actor's scope is not found.
	_, err := f.e.svc.TeamPivot(ctx, f.alpha.Path, false, f.beta.ID, false, f.window, usage.PivotQuery{})
	require.ErrorIs(t, err, domain.ErrNotFound)
}

func TestPivotRefusesBadQueries(t *testing.T) {
	f := newPivotFixture(t)
	ctx := context.Background()
	for _, q := range []usage.PivotQuery{
		{Dim: "group"},
		{SortBy: "rank"},
		{SortOrder: "up"},
		{Page: -1},
		{PageSize: usage.MaxRankPageSize + 1},
		{Filter: usage.PivotFilter{TeamID: f.alpha.ID, Unassigned: true}},
	} {
		_, err := f.e.svc.PlatformPivot(ctx, f.window, q)
		require.ErrorIs(t, err, usage.ErrInvalidPivot, "%+v", q)
	}
	_, err := f.e.svc.PlatformPivot(ctx, usage.PivotWindow{Start: t2, End: t1, PrevStart: t0, PrevEnd: t1}, usage.PivotQuery{})
	require.ErrorIs(t, err, usage.ErrInvalidRange)
}
