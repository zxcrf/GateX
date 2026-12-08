//go:build integration

package usage_test

import (
	"context"
	"testing"
	"time"

	"entgo.io/ent/dialect"
	entsql "entgo.io/ent/dialect/sql"
	"github.com/stretchr/testify/require"

	dbent "github.com/Wei-Shaw/sub2api/ent"
	_ "github.com/Wei-Shaw/sub2api/ent/runtime" // the list loads its rows' users and keys through ent
	"github.com/Wei-Shaw/sub2api/internal/gatex/usage"
	"github.com/Wei-Shaw/sub2api/internal/pkg/pagination"
	"github.com/Wei-Shaw/sub2api/internal/pkg/usagestats"
	"github.com/Wei-Shaw/sub2api/internal/repository"
)

// The model filter of the three record scopes (我的, 团队, 全平台) and catalog
// aliases (映射): a call through an alias is stored with the alias as
// requested_model and the standard code as model on the public group. A
// standard code finds the calls through its aliases; an alias finds only the
// calls made with that name. On other groups the stored model is the
// channel-mapped one and never matches.
func TestRecordModelFilterFindsAliasCalls(t *testing.T) {
	bothForms(t, recordModelFilterFindsAliasCalls)
}

func recordModelFilterFindsAliasCalls(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	root := e.team(0, "")
	a := e.team(root.ID, "alpha")
	alice := e.first(a.ID, "alice@x.co")
	pub, other := e.group("gatex-public"), e.group("g-other")
	_, err := e.db.Exec(`UPDATE gatex_public_gateway SET group_id = $1 WHERE id = 1`, pub)
	require.NoError(t, err)

	at := func(i int) time.Time { return t1.Add(time.Duration(i) * time.Minute) }
	r1 := e.put(rec{native: alice.NativeUserID, at: at(1), group: pub, model: "glm-5.3", requested: "GLM-5.3"})
	r2 := e.put(rec{native: alice.NativeUserID, at: at(2), group: pub, model: "glm-5.3", requested: "glm5-legacy"})
	r3 := e.put(rec{native: alice.NativeUserID, at: at(3), group: pub, model: "glm-5.3", requested: "glm-5.3"})
	r4 := e.put(rec{native: alice.NativeUserID, at: at(4), group: pub, model: "glm-5.3"}) // no requested_model (older rows)
	r5 := e.put(rec{native: alice.NativeUserID, at: at(5), group: other, model: "glm-5.3", requested: "other-name"})
	r6 := e.put(rec{native: alice.NativeUserID, at: at(6), model: "glm-5.3", requested: "other-name"}) // no group
	r7 := e.put(rec{native: alice.NativeUserID, at: at(7), group: pub, model: "secret-qwen", requested: "Glm5.3-Chat"})

	team := func(model string) []int64 {
		return ids(e.page(a.Path, false, a.ID, usage.RecordQuery{Filter: usage.RecordFilter{Model: model}}))
	}
	platform := func(model string) []int64 {
		return pids(e.ppage(usage.PlatformRecordQuery{Filter: usage.PlatformRecordFilter{Model: model}}))
	}
	client := dbent.NewClient(dbent.Driver(entsql.OpenDB(dialect.Postgres, e.db.DB)))
	repo := repository.NewUsageLogRepository(client, e.db.DB)
	start, end := t0, t2
	own := func(model string) []int64 {
		f := usagestats.UsageLogFilters{UserID: alice.NativeUserID, Model: model, ModelFilterSource: usagestats.ModelSourceGatexAnyName,
			StartTime: &start, EndTime: &end}
		logs, _, err := repo.ListWithFilters(ctx, pagination.PaginationParams{Page: 1, PageSize: 100}, f)
		require.NoError(t, err)
		out := []int64{}
		for _, l := range logs {
			out = append(out, l.ID)
		}
		stats, err := repo.GetStatsWithFilters(ctx, f)
		require.NoError(t, err)
		require.EqualValues(t, len(out), stats.TotalRequests, "the stats of %q count the same rows", model)
		return out
	}

	for _, c := range []struct {
		model string
		want  []int64
		why   string
	}{
		{"glm-5.3", []int64{r4, r3, r2, r1}, "the standard code: its own calls and the calls through its aliases on the public group"},
		{"GLM-5.3", []int64{r1}, "an alias: only the calls made with that name"},
		{"glm5-legacy", []int64{r2}, "an alias"},
		{"secret-qwen", []int64{r7}, "the standard code of a call through an alias"},
		{"Glm5.3-Chat", []int64{r7}, "an alias of another model"},
		{"other-name", []int64{r6, r5}, "the requested name off the public group"},
		{"glm", []int64{}, "exact"},
	} {
		require.Equal(t, c.want, team(c.model), "团队 %s: %s", c.model, c.why)
		require.Equal(t, c.want, platform(c.model), "全平台 %s: %s", c.model, c.why)
		require.Equal(t, c.want, own(c.model), "我的 %s: %s", c.model, c.why)
	}

	// Without a public group only the requested name matches.
	_, err = e.db.Exec(`UPDATE gatex_public_gateway SET group_id = NULL WHERE id = 1`)
	require.NoError(t, err)
	require.Equal(t, []int64{r4, r3}, team("glm-5.3"))
	require.Equal(t, []int64{r4, r3}, platform("glm-5.3"))
	require.Equal(t, []int64{r4, r3}, own("glm-5.3"))
}
