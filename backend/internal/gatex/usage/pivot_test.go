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
	window                   usage.BusinessWindow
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

	bounds, err := usage.CustomWindow(t1, t2)
	require.NoError(t, err)
	// A window built here carries no in-progress cut: the read falls back to its
	// own start and end, as the calls the board made before the upgrade did.
	f.window = usage.BusinessWindow{
		Period: bounds.Period, Start: bounds.Start, End: bounds.End,
		PrevStart: bounds.PrevStart, PrevEnd: bounds.PrevEnd, Loc: time.UTC,
	}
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
		{Dim: "year"},
		{SortBy: "rank"},
		{SortOrder: "up"},
		{Page: -1},
		{PageSize: usage.MaxRankPageSize + 1},
		{Filter: usage.PivotFilter{TeamID: f.alpha.ID, Unassigned: true}},
	} {
		_, err := f.e.svc.PlatformPivot(ctx, f.window, q)
		require.ErrorIs(t, err, usage.ErrInvalidPivot, "%+v", q)
	}
	_, err := f.e.svc.PlatformPivot(ctx, usage.BusinessWindow{Start: t2, End: t1, PrevStart: t0, PrevEnd: t1}, usage.PivotQuery{})
	require.ErrorIs(t, err, usage.ErrInvalidRange)
}

// pivotCall seeds one usage_logs row with all four token counts, its cost and
// the group it was billed for (nil: no group).
func (e *env) pivotCall(native, key int64, model string, tok [4]int, cost float64, group *int64, at time.Time) {
	e.t.Helper()
	_, err := e.db.Exec(`INSERT INTO usage_logs (user_id, api_key_id, account_id, model, input_tokens, output_tokens,
  cache_creation_tokens, cache_read_tokens, actual_cost, total_cost, group_id, created_at)
VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$9,$10,$11)`,
		native, key, e.acct, model, tok[0], tok[1], tok[2], tok[3], cost, group, at)
	require.NoError(e.t, err)
}

// pivotFleet is the seed of the dimension, presence and ordering tests: teams
// alpha (ann, bob) and beta (cat) under root, five keys of which two carry no
// application, and two groups of which some calls have none. Every dimension
// thus has more than one row, both unnamed buckets ("no application", "no
// group") exist, and one model dropped to zero.
//
//	current window [t1, t2)                       tokens cost group app
//	  R1 ann  ann-web   m-a  100/10/20/30  1.0       160  1.0   g-a   web
//	  R2 ann  ann-batch m-a  200/20/ 0/ 0  2.0       220  2.0   g-b   -
//	  R3 bob  bob-web   m-b   50/ 5/ 5/40  0.5       100  0.5   g-b   web
//	  R4 cat  cat-cli   m-c    0/ 0/ 0/ 0    0         0    0   -     cli
//	  R5 cat  cat-cli   m-a  300/30/10/60  4.0       400  4.0   -     cli
//	  R6 cat  cat-batch m-c    0/ 0/ 0/ 0    0         0    0   -     -
//	previous window [t0, t1)
//	  P1 ann  ann-web   m-a   10/ 1/ 0/ 0  0.1        11  0.1   g-a   web
//	  P2 bob  bob-web   m-b   40/ 4/ 0/ 0  0.4        44  0.4   g-a   web
//	  P3 bob  bob-web   m-gone 500/50/0/0  5.0       550  5.0   g-a   web
//
// The current slice is 6 requests, 880 tokens and 7.50; the previous one 3
// requests, 605 tokens and 5.50.
type pivotFleet struct {
	e                       *env
	root, alpha, beta       *domain.Team
	ann, bob, cat           *domain.Member
	annWeb, annBatch        int64
	bobWeb, catCli, catNoAp int64
	gA, gB                  int64
	window                  usage.BusinessWindow
}

func newPivotFleet(t *testing.T) *pivotFleet {
	e := newEnv(t)
	f := &pivotFleet{e: e}
	f.root = e.team(0, "")
	f.alpha = e.team(f.root.ID, "alpha")
	f.beta = e.team(f.root.ID, "beta")
	// The name of a team and its code are different strings here, so a keyword
	// can be shown to match the code (a row's detail) and not only the name.
	_, err := e.db.Exec(`UPDATE gatex_teams SET name = 'Second' WHERE id = $1`, f.beta.ID)
	require.NoError(t, err)
	f.ann = e.person(f.alpha.ID, "ann@x.co", "Ann Lee")
	f.bob = e.person(f.alpha.ID, "bob@x.co", "Bob")
	f.cat = e.person(f.beta.ID, "cat@x.co", "")

	f.annWeb = e.apiKey(f.ann.NativeUserID, "ann-web", "sk-ann-web-abcdefghijklmnopqrstuvwxyz")
	f.annBatch = e.apiKey(f.ann.NativeUserID, "ann-batch", "sk-ann-batch-abcdefghijklmnopqrstuvwxyz")
	f.bobWeb = e.apiKey(f.bob.NativeUserID, "bob-web", "sk-bob-web-abcdefghijklmnopqrstuvwxyz")
	f.catCli = e.apiKey(f.cat.NativeUserID, "cat-cli", "sk-cat-cli-abcdefghijklmnopqrstuvwxyz")
	f.catNoAp = e.apiKey(f.cat.NativeUserID, "cat-batch", "sk-cat-batch-abcdefghijklmnopqrstuvwxyz")
	e.bizApp(f.annWeb, "web")
	e.bizApp(f.bobWeb, "web")
	e.bizApp(f.catCli, "cli")

	f.gA, f.gB = e.group("g-a"), e.group("g-b")

	at := t1.Add(time.Hour)
	e.pivotCall(f.ann.NativeUserID, f.annWeb, "m-a", [4]int{100, 10, 20, 30}, 1.0, &f.gA, at)
	e.pivotCall(f.ann.NativeUserID, f.annBatch, "m-a", [4]int{200, 20, 0, 0}, 2.0, &f.gB, at)
	e.pivotCall(f.bob.NativeUserID, f.bobWeb, "m-b", [4]int{50, 5, 5, 40}, 0.5, &f.gB, at)
	e.pivotCall(f.cat.NativeUserID, f.catCli, "m-c", [4]int{}, 0, nil, at)
	e.pivotCall(f.cat.NativeUserID, f.catCli, "m-a", [4]int{300, 30, 10, 60}, 4.0, nil, at)
	e.pivotCall(f.cat.NativeUserID, f.catNoAp, "m-c", [4]int{}, 0, nil, at)

	// The previous window: the same teams and applications, and one model that
	// has no usage at all now.
	e.pivotCall(f.ann.NativeUserID, f.annWeb, "m-a", [4]int{10, 1, 0, 0}, 0.1, &f.gA, t1.Add(-time.Hour))
	e.pivotCall(f.bob.NativeUserID, f.bobWeb, "m-b", [4]int{40, 4, 0, 0}, 0.4, &f.gA, t1.Add(-2*time.Hour))
	e.pivotCall(f.bob.NativeUserID, f.bobWeb, "m-gone", [4]int{500, 50, 0, 0}, 5.0, &f.gA, t1.Add(-3*time.Hour))

	bounds, err := usage.CustomWindow(t1, t2)
	require.NoError(t, err)
	f.window = usage.BusinessWindow{
		Period: bounds.Period, Start: bounds.Start, End: bounds.End,
		PrevStart: bounds.PrevStart, PrevEnd: bounds.PrevEnd, Loc: time.UTC,
	}
	return f
}

// platform reads the fleet the way the platform administrator does.
func (f *pivotFleet) platform(t *testing.T, q usage.PivotQuery) *usage.Pivot {
	t.Helper()
	p, err := f.e.svc.PlatformPivot(context.Background(), f.window, q)
	require.NoError(t, err)
	return p
}

// refuse: the query is outside the accepted values.
func (f *pivotFleet) refuse(t *testing.T, q usage.PivotQuery) {
	t.Helper()
	_, err := f.e.svc.PlatformPivot(context.Background(), f.window, q)
	require.ErrorIs(t, err, usage.ErrInvalidPivot, "%+v", q)
}

// pivotItemOf is the row of a key; the test fails when the pivot omits it.
func pivotItemOf(t *testing.T, p *usage.Pivot, key string) usage.PivotItem {
	t.Helper()
	for _, it := range p.Items {
		if it.Key == key {
			return it
		}
	}
	require.FailNow(t, "the pivot does not list the row", "key %q not in %v (%s)", key, pivotKeys(p), p.Dim)
	return usage.PivotItem{}
}

func pivotRanks(p *usage.Pivot) []int64 {
	out := make([]int64, len(p.Items))
	for i, it := range p.Items {
		out[i] = it.Rank
	}
	return out
}

// The application dimension groups the calls by the application name of their
// key; a key with no gatex_api_key_apps row is a bucket of its own, keyed "0"
// like the team dimension's team 0, and the two filters that pick a bucket
// exclude each other.
func TestPivotByAppBucketsTheUnnamedKeys(t *testing.T) {
	f := newPivotFleet(t)
	p := f.platform(t, usage.PivotQuery{Dim: usage.PivotDimApp})
	require.Equal(t, usage.PivotDimApp, p.Dim)
	require.Equal(t, []string{"cli", "web", "0"}, pivotKeys(p))
	require.Equal(t, []int64{400, 260, 220}, pivotTokens(p))
	require.EqualValues(t, 880, p.Totals.TotalTokens)

	cli, web, unnamed := p.Items[0], p.Items[1], p.Items[2]
	require.Equal(t, "cli", cli.Name)
	require.Equal(t, "", cli.Detail, "an application has no second label")
	require.EqualValues(t, 0, cli.ID)
	require.Equal(t, "web", web.Name)
	require.EqualValues(t, 2, web.Requests)
	// The unnamed bucket: no id, no name, but a key the client can drill into.
	require.Equal(t, "0", unnamed.Key)
	require.EqualValues(t, 0, unnamed.ID)
	require.Equal(t, "", unnamed.Name)
	require.EqualValues(t, 2, unnamed.Requests)

	// app picks one application, app_unnamed the bucket with none.
	one := f.platform(t, usage.PivotQuery{Dim: usage.PivotDimApp, Filter: usage.PivotFilter{App: "web"}})
	require.Equal(t, []string{"web"}, pivotKeys(one))
	require.EqualValues(t, 260, one.Totals.TotalTokens)
	none := f.platform(t, usage.PivotQuery{Dim: usage.PivotDimApp, Filter: usage.PivotFilter{AppUnnamed: true}})
	require.Equal(t, []string{"0"}, pivotKeys(none))
	require.EqualValues(t, 220, none.Totals.TotalTokens)
	f.refuse(t, usage.PivotQuery{Filter: usage.PivotFilter{App: "web", AppUnnamed: true}})

	// The filter narrows the slice of any other dimension too: cat's calls are
	// the cli application's.
	users := f.platform(t, usage.PivotQuery{Dim: usage.PivotDimUser, Filter: usage.PivotFilter{App: "cli"}})
	require.Equal(t, []string{fmt.Sprint(f.cat.NativeUserID)}, pivotKeys(users))
}

// The group dimension groups the calls by usage_logs.group_id; a call with none
// is the "0" bucket. The upstream groups table has a name and no code, so such a
// row has no detail. group_id and no_group exclude each other.
func TestPivotByGroupBucketsTheUngroupedCalls(t *testing.T) {
	f := newPivotFleet(t)
	p := f.platform(t, usage.PivotQuery{Dim: usage.PivotDimGroup})
	require.Equal(t, usage.PivotDimGroup, p.Dim)
	require.Equal(t, []string{"0", fmt.Sprint(f.gB), fmt.Sprint(f.gA)}, pivotKeys(p))
	require.Equal(t, []int64{400, 320, 160}, pivotTokens(p))

	ungrouped, gb, ga := p.Items[0], p.Items[1], p.Items[2]
	require.Equal(t, "0", ungrouped.Key)
	require.EqualValues(t, 0, ungrouped.ID)
	require.Equal(t, "", ungrouped.Name)
	require.EqualValues(t, 3, ungrouped.Requests)
	require.Equal(t, "g-b", gb.Name)
	require.EqualValues(t, f.gB, gb.ID)
	require.EqualValues(t, 2, gb.Requests)
	require.Equal(t, "g-a", ga.Name)
	require.EqualValues(t, 1, ga.Requests)
	for _, it := range p.Items {
		require.Empty(t, it.Detail, "a group has no code to show")
		require.False(t, it.Deleted)
	}

	one := f.platform(t, usage.PivotQuery{Dim: usage.PivotDimGroup, Filter: usage.PivotFilter{GroupID: f.gA}})
	require.Equal(t, []string{fmt.Sprint(f.gA)}, pivotKeys(one))
	require.EqualValues(t, 160, one.Totals.TotalTokens)
	none := f.platform(t, usage.PivotQuery{Dim: usage.PivotDimGroup, Filter: usage.PivotFilter{NoGroup: true}})
	require.Equal(t, []string{"0"}, pivotKeys(none))
	require.EqualValues(t, 400, none.Totals.TotalTokens)
	f.refuse(t, usage.PivotQuery{Filter: usage.PivotFilter{GroupID: f.gA, NoGroup: true}})
}

// A row with usage only in the previous window is dropped, never hidden: it is
// counted and reported whatever the presence lists, and presence=all lists it
// with no rank and no current usage.
func TestPivotPresenceListsTheDroppedRows(t *testing.T) {
	f := newPivotFleet(t)
	droppedPrev := usage.RankingTotals{Metrics: m(1, 500, 50, 0, 0), Cost: 5.0}

	// Default: the rows with usage now. m-gone is not one of them, but the
	// previous window's 550 tokens stay accounted for.
	p := f.platform(t, usage.PivotQuery{})
	require.Equal(t, []string{"m-a", "m-b", "m-c"}, pivotKeys(p))
	require.EqualValues(t, 1, p.DroppedCount)
	require.Equal(t, droppedPrev, p.DroppedPrevTotals)
	require.EqualValues(t, 3, p.Total)

	// all: the dropped row comes last, unranked and zeroed.
	p = f.platform(t, usage.PivotQuery{Presence: usage.PivotPresenceAll})
	require.Equal(t, []string{"m-a", "m-b", "m-c", "m-gone"}, pivotKeys(p))
	require.EqualValues(t, 4, p.Total)
	gone := p.Items[3]
	require.True(t, gone.Dropped)
	require.EqualValues(t, 0, gone.Rank)
	require.Equal(t, usage.Metrics{}, gone.Metrics)
	require.EqualValues(t, 0, gone.TotalInputTokens)
	require.Zero(t, gone.Cost)
	require.EqualValues(t, 1, gone.Prev.Requests)
	require.EqualValues(t, 550, gone.Prev.TotalTokens)
	require.InDelta(t, 5.0, gone.Prev.Cost, 1e-9)
	// m-gone led the previous window, so its place there is the first.
	require.NotNil(t, gone.Prev.Rank)
	require.EqualValues(t, 1, *gone.Prev.Rank)

	// dropped: only the rows that fell to zero.
	p = f.platform(t, usage.PivotQuery{Presence: usage.PivotPresenceDropped})
	require.Equal(t, []string{"m-gone"}, pivotKeys(p))
	require.EqualValues(t, 1, p.Total)
	require.Equal(t, droppedPrev, p.DroppedPrevTotals)
}

// The slice totals are the whole slice: neither the presence nor the keyword
// moves them, so a row's share stays comparable across the views.
func TestPivotTotalsIgnorePresenceAndKeyword(t *testing.T) {
	f := newPivotFleet(t)
	var totals, prevTotals usage.RankingTotals
	dropped := usage.RankingTotals{Metrics: m(1, 500, 50, 0, 0), Cost: 5.0}
	first := true
	for _, presence := range []string{usage.PivotPresenceActive, usage.PivotPresenceAll, usage.PivotPresenceDropped} {
		for _, q := range []string{"", "m-a", "nothing-matches-this"} {
			p := f.platform(t, usage.PivotQuery{Presence: presence, Q: q})
			if first {
				totals, prevTotals, first = p.Totals, p.PrevTotals, false
				require.EqualValues(t, 880, totals.TotalTokens)
				require.EqualValues(t, 605, prevTotals.TotalTokens)
				continue
			}
			require.Equal(t, totals, p.Totals, "presence=%s q=%q", presence, q)
			require.Equal(t, prevTotals, p.PrevTotals, "presence=%s q=%q", presence, q)
			require.EqualValues(t, 1, p.DroppedCount, "presence=%s q=%q", presence, q)
			require.Equal(t, dropped, p.DroppedPrevTotals, "presence=%s q=%q", presence, q)
		}
	}
}

// The keyword matches the row's label and its detail, case insensitively, and
// narrows the listed rows and the total only: the shares stay the slice's.
func TestPivotKeywordNarrowsTheTableNotTheShares(t *testing.T) {
	f := newPivotFleet(t)
	// The e-mail is the detail, the display name is the label.
	p := f.platform(t, usage.PivotQuery{Dim: usage.PivotDimUser, Q: "ANN@X.CO"})
	require.Equal(t, []string{fmt.Sprint(f.ann.NativeUserID)}, pivotKeys(p))
	require.EqualValues(t, 1, p.Total)
	ann := p.Items[0]
	// ann is 380 of the slice's 880 tokens and 2 of its 6 requests, not the
	// whole of the one row the search left.
	require.InDelta(t, 380.0/880, ann.TokenShare, 1e-9)
	require.InDelta(t, 2.0/6, ann.RequestShare, 1e-9)
	require.EqualValues(t, 880, p.Totals.TotalTokens)

	// The label matches too, and the case of the keyword does not matter.
	p = f.platform(t, usage.PivotQuery{Dim: usage.PivotDimUser, Q: "lee"})
	require.Equal(t, []string{fmt.Sprint(f.ann.NativeUserID)}, pivotKeys(p))

	// A team's code is its detail: "beta" is not in the name ("Second") the cell
	// shows.
	p = f.platform(t, usage.PivotQuery{Dim: usage.PivotDimTeam, Q: "beta"})
	require.Equal(t, []string{fmt.Sprint(f.beta.ID)}, pivotKeys(p))
	require.Equal(t, "Second", p.Items[0].Name)
	require.Equal(t, "beta", p.Items[0].Detail)

	// A key is identified by its name, its application and its owner's e-mail:
	// User Story #16 asks for all three.
	p = f.platform(t, usage.PivotQuery{Dim: usage.PivotDimKey, Q: "cli"})
	require.Equal(t, []string{fmt.Sprint(f.catCli)}, pivotKeys(p))
	p = f.platform(t, usage.PivotQuery{Dim: usage.PivotDimKey, Q: "cat@x.co"})
	require.Equal(t, []string{fmt.Sprint(f.catCli), fmt.Sprint(f.catNoAp)}, pivotKeys(p), "the owner's e-mail names the key")
	p = f.platform(t, usage.PivotQuery{Dim: usage.PivotDimKey, Q: "web"})
	require.Equal(t, []string{fmt.Sprint(f.annWeb), fmt.Sprint(f.bobWeb)}, pivotKeys(p), "and so does the application")

	// Nothing matches: an empty table, with the slice's totals still answered.
	p = f.platform(t, usage.PivotQuery{Q: "nothing-matches-this"})
	require.Empty(t, p.Items)
	require.EqualValues(t, 0, p.Total)
	require.EqualValues(t, 880, p.Totals.TotalTokens)
	require.EqualValues(t, 605, p.PrevTotals.TotalTokens)
	require.EqualValues(t, 1, p.DroppedCount)
}

// The measures and the ratios on a slice whose numbers are known by hand: ann
// has two calls of 100/10/20/30 and 200/20/0/0 tokens, bob one of 50/5/5/40,
// cat three summing 300/30/10/60.
func TestPivotMeasuresAndRatios(t *testing.T) {
	f := newPivotFleet(t)
	p := f.platform(t, usage.PivotQuery{Dim: usage.PivotDimUser})

	ann := pivotItemOf(t, p, fmt.Sprint(f.ann.NativeUserID))
	require.EqualValues(t, 2, ann.Requests)
	require.EqualValues(t, 300, ann.InputTokens)
	require.EqualValues(t, 30, ann.OutputTokens)
	require.EqualValues(t, 20, ann.CacheCreationTokens)
	require.EqualValues(t, 30, ann.CacheReadTokens)
	require.EqualValues(t, 380, ann.TotalTokens)
	// total_input_tokens is the uncached input plus the cache writes and reads.
	require.EqualValues(t, 350, ann.TotalInputTokens)
	require.InDelta(t, 3.0, ann.Cost, 1e-9)
	require.InDelta(t, 30.0/350, *ann.ContextReuseRate, 1e-9)
	require.InDelta(t, 190, *ann.AvgTokensPerRequest, 1e-9)
	require.InDelta(t, 3000000.0/380, *ann.CostPerMillionTokens, 1e-9)
	require.InDelta(t, 380.0/880, ann.TokenShare, 1e-9)
	require.InDelta(t, 2.0/6, ann.RequestShare, 1e-9)
	require.InDelta(t, 3.0/7.5, ann.CostShare, 1e-9)
	// One more request than in the previous window, 369 more tokens.
	require.EqualValues(t, 1, ann.DeltaRequests)
	require.EqualValues(t, 369, ann.DeltaTokens)
	require.InDelta(t, 2.9, ann.DeltaCost, 1e-9)
	// The slice grew by 880-605 = 275 tokens and 7.5-5.5 = 2.00.
	require.InDelta(t, 369.0/275, *ann.TokenContribution, 1e-9)
	require.InDelta(t, 2.9/2.0, *ann.CostContribution, 1e-9)

	// cat is new in the window: the whole of its usage is its contribution.
	cat := pivotItemOf(t, p, fmt.Sprint(f.cat.NativeUserID))
	require.EqualValues(t, 3, cat.Requests)
	require.EqualValues(t, 400, cat.TotalTokens)
	require.InDelta(t, 400.0/3, *cat.AvgTokensPerRequest, 1e-9)
	require.InDelta(t, 10000, *cat.CostPerMillionTokens, 1e-9)
	require.EqualValues(t, 400, cat.DeltaTokens)
	require.InDelta(t, 400.0/275, *cat.TokenContribution, 1e-9)
	require.Nil(t, cat.Prev.Rank, "cat had no usage in the previous window")

	// bob's single call of 100 tokens replaces 594 from three calls: the negative
	// contribution, the row that pushes the slice's growth down.
	bob := pivotItemOf(t, p, fmt.Sprint(f.bob.NativeUserID))
	require.EqualValues(t, 1, bob.Requests)
	require.EqualValues(t, -1, bob.DeltaRequests)
	require.EqualValues(t, -494, bob.DeltaTokens)
	require.InDelta(t, -4.9, bob.DeltaCost, 1e-9)
	require.InDelta(t, -494.0/275, *bob.TokenContribution, 1e-9)
	require.InDelta(t, -4.9/2.0, *bob.CostContribution, 1e-9)
}

// A ratio without a denominator is null, never 0: nothing is "0%" when nothing
// could be measured.
func TestPivotRatiosAreNullWithoutADenominator(t *testing.T) {
	f := newPivotFleet(t)
	p := f.platform(t, usage.PivotQuery{})
	// m-c has two calls and no tokens at all: its reuse rate and its cost per
	// million tokens have no denominator, its average does (two requests).
	c := pivotItemOf(t, p, "m-c")
	require.EqualValues(t, 2, c.Requests)
	require.EqualValues(t, 0, c.TotalTokens)
	require.Nil(t, c.ContextReuseRate)
	require.Nil(t, c.CostPerMillionTokens)
	require.NotNil(t, c.AvgTokensPerRequest)
	require.InDelta(t, 0, *c.AvgTokensPerRequest, 1e-9)

	// The dropped row has no request now either.
	p = f.platform(t, usage.PivotQuery{Presence: usage.PivotPresenceAll})
	gone := pivotItemOf(t, p, "m-gone")
	require.Nil(t, gone.AvgTokensPerRequest)
	require.Nil(t, gone.ContextReuseRate)
	require.Nil(t, gone.CostPerMillionTokens)
	// Its token contribution is the whole of the slice's loss.
	require.InDelta(t, -550.0/275, *gone.TokenContribution, 1e-9)
}

// A nullable ratio sorts last in both directions: the rows without a rate are
// never mixed into the order as if they had one.
func TestPivotSortByANullableRatioPutsNullsLast(t *testing.T) {
	f := newPivotFleet(t)
	asc := f.platform(t, usage.PivotQuery{SortBy: "context_reuse_rate", SortOrder: "asc"})
	require.Equal(t, []string{"m-a", "m-b", "m-c"}, pivotKeys(asc), "0.125, then 0.421, then no rate")
	desc := f.platform(t, usage.PivotQuery{SortBy: "context_reuse_rate", SortOrder: "desc"})
	require.Equal(t, []string{"m-b", "m-a", "m-c"}, pivotKeys(desc))
	for _, p := range []*usage.Pivot{asc, desc} {
		last := p.Items[len(p.Items)-1]
		require.Equal(t, "m-c", last.Key)
		require.Nil(t, last.ContextReuseRate, "the row is last because it has no rate")
	}
	// The dropped rows have no rate either, and stay at the end with presence=all.
	all := f.platform(t, usage.PivotQuery{SortBy: "context_reuse_rate", SortOrder: "desc", Presence: usage.PivotPresenceAll})
	require.Equal(t, []string{"m-b", "m-a", "m-c", "m-gone"}, pivotKeys(all))
}

// Sorting by the token change ascending puts the biggest drop first; the row
// that dropped to zero only shows up when the listing carries dropped rows.
func TestPivotSortByDeltaTokensPutsTheBiggestDropFirst(t *testing.T) {
	f := newPivotFleet(t)
	p := f.platform(t, usage.PivotQuery{SortBy: "delta_tokens", SortOrder: "asc", Presence: usage.PivotPresenceAll})
	require.Equal(t, []string{"m-gone", "m-c", "m-b", "m-a"}, pivotKeys(p))
	gone := p.Items[0]
	require.True(t, gone.Dropped)
	require.EqualValues(t, -550, gone.DeltaTokens)
	require.EqualValues(t, 0, gone.Rank, "a dropped row has no place in the current window")
	require.EqualValues(t, 4, p.Total)
	// Without them the table leads with the row that did not grow at all.
	p = f.platform(t, usage.PivotQuery{SortBy: "delta_tokens", SortOrder: "asc"})
	require.Equal(t, []string{"m-c", "m-b", "m-a"}, pivotKeys(p))
	require.EqualValues(t, 0, p.Items[0].DeltaTokens)
}

// member_id is the row user's gatex_members.id — the key owner's in the key
// dimension — and app_name is the key's application there.
func TestPivotMemberAndAppName(t *testing.T) {
	f := newPivotFleet(t)
	p := f.platform(t, usage.PivotQuery{Dim: usage.PivotDimUser})
	ann := pivotItemOf(t, p, fmt.Sprint(f.ann.NativeUserID))
	require.EqualValues(t, f.ann.ID, ann.MemberID)
	require.Equal(t, f.alpha.ID, ann.TeamID)
	require.Equal(t, "alpha", ann.TeamName)
	require.Empty(t, ann.AppName, "the application is the key dimension's own extra")

	p = f.platform(t, usage.PivotQuery{Dim: usage.PivotDimKey, Filter: usage.PivotFilter{UserID: f.ann.NativeUserID}})
	web := pivotItemOf(t, p, fmt.Sprint(f.annWeb))
	require.Equal(t, "web", web.AppName)
	require.EqualValues(t, f.ann.ID, web.MemberID, "the owner's member row")
	require.Equal(t, f.ann.NativeUserID, web.OwnerUserID)
	require.Equal(t, "ann@x.co", web.OwnerEmail)
	batch := pivotItemOf(t, p, fmt.Sprint(f.annBatch))
	require.Empty(t, batch.AppName, "a key with no row has no application name")
	require.EqualValues(t, f.ann.ID, batch.MemberID)
	// The masked value is the key's detail, never the value.
	require.NotContains(t, web.Detail, "abcdefghij")
}

// filter_labels resolve the numeric filters in force to their current display
// name, echo the text filters, and never name another team to a team
// administrator.
func TestPivotFilterLabels(t *testing.T) {
	f := newPivotFleet(t)
	// The text filters are echoed; there is nothing to look up.
	p := f.platform(t, usage.PivotQuery{Filter: usage.PivotFilter{Model: "m-a", App: "web", NoGroup: true}})
	require.Equal(t, map[string]string{"model": "m-a", "app": "web"}, p.FilterLabels)

	ids := usage.PivotFilter{TeamID: f.alpha.ID, UserID: f.ann.NativeUserID, APIKeyID: f.annWeb, GroupID: f.gA}
	p = f.platform(t, usage.PivotQuery{Filter: ids})
	require.Equal(t, map[string]string{
		"team_id": "alpha", "user_id": "Ann Lee", "api_key_id": "ann-web", "group_id": "g-a",
	}, p.FilterLabels)

	// The label is the name the server has now, not one the caller sent.
	_, err := f.e.db.Exec(`UPDATE gatex_teams SET name = 'alpha-renamed' WHERE id = $1`, f.alpha.ID)
	require.NoError(t, err)
	p = f.platform(t, usage.PivotQuery{Filter: usage.PivotFilter{TeamID: f.alpha.ID}})
	require.Equal(t, map[string]string{"team_id": "alpha-renamed"}, p.FilterLabels)

	// A team administrator filtering another team gets no label at all: the read
	// is scoped anyway, and the label must not leak the name.
	adm, err := f.e.svc.TeamPivot(context.Background(), f.alpha.Path, false, f.alpha.ID, true, f.window,
		usage.PivotQuery{Filter: usage.PivotFilter{TeamID: f.beta.ID}})
	require.NoError(t, err)
	require.NotContains(t, adm.FilterLabels, "team_id")
	require.Empty(t, adm.Items)
	// Nor the name of a person or a key outside their teams. A group is not
	// another team's secret — a team administrator drills into one and shares the
	// link — so its name is resolved for them too.
	adm, err = f.e.svc.TeamPivot(context.Background(), f.alpha.Path, false, f.alpha.ID, true, f.window,
		usage.PivotQuery{Filter: usage.PivotFilter{UserID: f.cat.NativeUserID, APIKeyID: f.catCli, GroupID: f.gA}})
	require.NoError(t, err)
	require.Equal(t, map[string]string{"group_id": "g-a"}, adm.FilterLabels)
}

// The slice the cache holds and the page the store orders answer the same: the
// table page (up to MaxRankViewPageSize rows) is shaped in memory, one row more
// is ordered and paged by PostgreSQL, and both must return the same keys, ranks
// and totals.
func TestPivotSnapshotAndStorePageAgree(t *testing.T) {
	f := newPivotFleet(t)
	views := map[string]usage.PivotQuery{
		"tokens":  {Presence: usage.PivotPresenceAll},
		"ratio":   {Presence: usage.PivotPresenceAll, SortBy: "context_reuse_rate", SortOrder: "desc"},
		"delta":   {Presence: usage.PivotPresenceAll, SortBy: "delta_tokens", SortOrder: "asc"},
		"page 2":  {Presence: usage.PivotPresenceAll, Page: 2, PageSize: 2},
		"keyword": {Presence: usage.PivotPresenceAll, Q: "m-"},
	}
	for name, q := range views {
		page := q
		page.PageSize = usage.MaxRankViewPageSize
		store := q
		store.PageSize = usage.MaxRankViewPageSize + 1
		snapshot := f.platform(t, page)
		// A page above the table's is ordered by the store (pivotPageSQL). That
		// statement currently ranks with `row_number() OVER (...) FILTER (...)`,
		// which is not PostgreSQL, so it fails before any of the figures below
		// can be compared.
		stored, err := f.e.svc.PlatformPivot(context.Background(), f.window, store)
		require.NoError(t, err, "%s: the store-ordered page", name)
		require.Equal(t, pivotKeys(snapshot), pivotKeys(stored), name)
		require.Equal(t, pivotRanks(snapshot), pivotRanks(stored), name)
		require.Equal(t, snapshot.Total, stored.Total, name)
		require.Equal(t, snapshot.Totals, stored.Totals, name)
		require.Equal(t, snapshot.PrevTotals, stored.PrevTotals, name)
		require.Equal(t, snapshot.DroppedCount, stored.DroppedCount, name)
		for i := range snapshot.Items {
			require.Equal(t, snapshot.Items[i].Prev.Rank, stored.Items[i].Prev.Rank, "%s row %d", name, i)
		}
	}

	// A page past the end answers the totals and no rows, on both paths.
	past := f.platform(t, usage.PivotQuery{Page: 9, PageSize: usage.MaxRankViewPageSize})
	require.Empty(t, past.Items)
	require.EqualValues(t, 3, past.Total)
	require.EqualValues(t, 880, past.Totals.TotalTokens)
	wide, err := f.e.svc.PlatformPivot(context.Background(), f.window,
		usage.PivotQuery{Page: 9, PageSize: usage.MaxRankViewPageSize + 1})
	require.NoError(t, err, "a page past the end of the store-ordered slice")
	require.Empty(t, wide.Items)
	require.EqualValues(t, 3, wide.Total)
	require.EqualValues(t, 880, wide.Totals.TotalTokens)
}

// A window built by an internal caller carries no in-progress cut: a zero
// EffectiveEnd (and PrevEffectiveEnd) falls back to End (and PrevEnd), which is
// the promise the board's callers were given before the cut existed.
func TestPivotWindowWithoutACutFallsBackToItsEnd(t *testing.T) {
	f := newPivotFleet(t)
	require.True(t, f.window.EffectiveEnd.IsZero() && f.window.PrevEffectiveEnd.IsZero())
	q := usage.PivotQuery{}
	require.NoError(t, q.Normalize())
	// The read would refuse a window whose end is the zero instant, so reaching
	// an answer at all is the fallback working.
	uncut, err := f.e.svc.PlatformPivot(context.Background(), f.window, q)
	require.NoError(t, err)

	cut := f.window
	cut.EffectiveEnd, cut.PrevEffectiveEnd = cut.End, cut.PrevEnd
	whole, err := f.e.svc.PlatformPivot(context.Background(), cut, q)
	require.NoError(t, err)
	require.Equal(t, pivotKeys(whole), pivotKeys(uncut))
	require.Equal(t, whole.Totals, uncut.Totals)
	require.Equal(t, whole.PrevTotals, uncut.PrevTotals)
	require.Equal(t, whole.DroppedCount, uncut.DroppedCount)
}

// The contributions are the row's part of the slice's change. When the slice did
// not change there is no part to take: null, not 0 — 0 would read as "this row
// did not move" when in fact nothing moved.
func TestPivotContributionsAreNullWhenTheSliceDidNotChange(t *testing.T) {
	e := newEnv(t)
	root := e.team(0, "")
	m := e.person(root.ID, "solo@x.co", "Solo")
	k := e.apiKey(m.NativeUserID, "solo", "sk-solo-abcdefghijklmnopqrstuvwxyz")
	at := t1.Add(time.Hour)
	// Two rows whose changes cancel out: +50 tokens and -50 tokens.
	e.pivotCall(m.NativeUserID, k, "m-a", [4]int{100, 0, 0, 0}, 1.0, nil, at)
	e.pivotCall(m.NativeUserID, k, "m-b", [4]int{50, 0, 0, 0}, 0.5, nil, at)
	e.pivotCall(m.NativeUserID, k, "m-a", [4]int{50, 0, 0, 0}, 0.5, nil, t1.Add(-time.Hour))
	e.pivotCall(m.NativeUserID, k, "m-b", [4]int{100, 0, 0, 0}, 1.0, nil, t1.Add(-time.Hour))

	bounds, err := usage.CustomWindow(t1, t2)
	require.NoError(t, err)
	w := usage.BusinessWindow{Period: bounds.Period, Start: bounds.Start, End: bounds.End,
		PrevStart: bounds.PrevStart, PrevEnd: bounds.PrevEnd, Loc: time.UTC}
	p, err := e.svc.PlatformPivot(context.Background(), w, usage.PivotQuery{})
	require.NoError(t, err)
	require.EqualValues(t, 150, p.Totals.TotalTokens)
	require.EqualValues(t, 150, p.PrevTotals.TotalTokens)
	require.Len(t, p.Items, 2)
	for _, it := range p.Items {
		require.Nil(t, it.TokenContribution, it.Key)
		require.Nil(t, it.CostContribution, it.Key)
	}
	// Each row did move, and the deltas say by how much.
	require.EqualValues(t, 50, pivotItemOf(t, p, "m-a").DeltaTokens)
	require.EqualValues(t, -50, pivotItemOf(t, p, "m-b").DeltaTokens)
}

// pivotSortValue is the metric a sort key reads, and whether the row has one:
// the fourteen keys are the contract of the table's column headers.
func pivotSortValue(it *usage.PivotItem, sortBy string) (float64, bool) {
	ratio := func(v *float64) (float64, bool) {
		if v == nil {
			return 0, false
		}
		return *v, true
	}
	switch sortBy {
	case "requests":
		return float64(it.Requests), true
	case "input_tokens":
		return float64(it.InputTokens), true
	case "output_tokens":
		return float64(it.OutputTokens), true
	case "cache_creation_tokens":
		return float64(it.CacheCreationTokens), true
	case "cache_read_tokens":
		return float64(it.CacheReadTokens), true
	case "total_tokens":
		return float64(it.TotalTokens), true
	case "total_input_tokens":
		return float64(it.TotalInputTokens), true
	case "cost":
		return it.Cost, true
	case "delta_requests":
		return float64(it.DeltaRequests), true
	case "delta_tokens":
		return float64(it.DeltaTokens), true
	case "delta_cost":
		return it.DeltaCost, true
	case "context_reuse_rate":
		return ratio(it.ContextReuseRate)
	case "avg_tokens_per_request":
		return ratio(it.AvgTokensPerRequest)
	case "cost_per_million_tokens":
		return ratio(it.CostPerMillionTokens)
	}
	return 0, false
}

// All fourteen sort keys are accepted in both directions, and the answer follows
// the one it was given: the rows run by that metric, and a row without it is
// last in either direction.
func TestPivotSortKeysAreAcceptedInBothDirections(t *testing.T) {
	f := newPivotFleet(t)
	for _, sortBy := range []string{
		"requests", "input_tokens", "output_tokens", "cache_creation_tokens", "cache_read_tokens",
		"total_tokens", "total_input_tokens", "cost", "delta_requests", "delta_tokens", "delta_cost",
		"context_reuse_rate", "avg_tokens_per_request", "cost_per_million_tokens",
	} {
		for _, order := range []string{"asc", "desc"} {
			p := f.platform(t, usage.PivotQuery{SortBy: sortBy, SortOrder: order})
			require.Len(t, p.Items, 3, "%s %s", sortBy, order)
			nullSeen := false
			for i := range p.Items {
				cur, ok := pivotSortValue(&p.Items[i], sortBy)
				if !ok {
					nullSeen = true
					continue
				}
				require.False(t, nullSeen, "%s %s: %q ranked before a row with the metric", sortBy, order, p.Items[i].Key)
				if i == 0 {
					continue
				}
				prev, _ := pivotSortValue(&p.Items[i-1], sortBy)
				if order == "asc" {
					require.LessOrEqual(t, prev, cur, "%s asc: %v", sortBy, pivotKeys(p))
				} else {
					require.GreaterOrEqual(t, prev, cur, "%s desc: %v", sortBy, pivotKeys(p))
				}
			}
		}
	}
}

// A window still running is compared with the same elapsed stretch of the period
// before it. The days between that cut and the current window's start belong to
// neither half: the two narrow ranges of the statement leave them out, so a
// spike that happened in the gap cannot appear in either figure.
func TestPivotRunningWindowLeavesTheGapOut(t *testing.T) {
	f := newPivotFleet(t)
	ctx := context.Background()
	start := t0.AddDate(0, 0, -14)
	prevStart := start.AddDate(0, 0, -1)
	prevCut := prevStart.Add(30 * time.Minute)
	cut := start.Add(30 * time.Minute)
	call := func(model string, tokens int, cost float64, at time.Time) {
		f.e.pivotCall(f.ann.NativeUserID, f.annWeb, model, [4]int{tokens, 0, 0, 0}, cost, nil, at)
	}
	call("gap-cur", 7, 0.7, start.Add(10*time.Minute))
	call("gap-prev", 3, 0.3, prevStart.Add(10*time.Minute))
	call("gap-mid", 999, 9.9, prevCut.Add(time.Minute))

	w := usage.BusinessWindow{
		Period: usage.PivotPeriodCustom, Start: start, End: start.Add(time.Hour),
		EffectiveEnd: cut, PrevStart: prevStart, PrevEnd: start, PrevEffectiveEnd: prevCut,
		IsPartial: true, Loc: time.UTC,
	}
	p, err := f.e.svc.PlatformPivot(ctx, w, usage.PivotQuery{Presence: usage.PivotPresenceAll})
	require.NoError(t, err)
	require.Equal(t, []string{"gap-cur", "gap-prev"}, pivotKeys(p), "the gap belongs to neither window")
	require.EqualValues(t, 7, p.Totals.TotalTokens)
	require.EqualValues(t, 3, p.PrevTotals.TotalTokens)
	require.EqualValues(t, 1, p.DroppedCount, "the previous window's row dropped to zero")
}
