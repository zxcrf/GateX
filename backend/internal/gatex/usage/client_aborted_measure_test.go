//go:build integration

package usage_test

import (
	"context"
	"fmt"
	"os"
	"strconv"
	"testing"
	"time"

	"github.com/lib/pq"
	"github.com/stretchr/testify/require"

	"github.com/Wei-Shaw/sub2api/internal/gatex/usage"
)

// TestMeasureClientAbortedFilter times the 客户端中断 filter of the platform
// list and of a team list (20 of the 220 users are its members: the per-user
// path) over 30 days of 13.5K calls a day (405K usage rows, each with its
// gatex_response_ids row: 1 in 10 recorded before the flag existed, 1 in 200 of
// the others aborted, the rest not), and prints the plans of the platform page
// and of the team page in both forms. GATEX_MEASURE=1 runs it;
// GATEX_MEASURE_ABORTED_EVERY=n makes 1 in n calls aborted instead (the planner
// reads a sparse set through the partial index of gatex_0034, a dense one by
// walking the time index).
func TestMeasureClientAbortedFilter(t *testing.T) {
	if os.Getenv("GATEX_MEASURE") == "" {
		t.Skip("set GATEX_MEASURE=1")
	}
	e := newEnv(t)
	ctx := context.Background()
	root := e.team(0, "")
	team := e.team(root.ID, "measure")
	var members []int64
	for i := 0; i < 20; i++ {
		members = append(members, e.first(team.ID, fmt.Sprintf("member%d@x.co", i)).NativeUserID)
	}
	_, err := e.db.Exec(`INSERT INTO gatex_gateway_users (email, password_hash) SELECT 'm'||g||'@n.test','x' FROM generate_series(1,200) g`)
	require.NoError(t, err)
	var key int64
	require.NoError(t, e.db.QueryRow(`INSERT INTO api_keys (user_id, key, name) SELECT id,'sk-measure','k' FROM gatex_gateway_users LIMIT 1 RETURNING id`).Scan(&key))
	const rows = 405000
	_, err = e.db.Exec(`
INSERT INTO usage_logs (user_id, api_key_id, account_id, request_id, model, input_tokens, output_tokens, actual_cost, total_cost, created_at)
SELECT u.id, $1, $2, 'client:'||md5(g::text), 'm', 100, 10, 0.01, 0.01, NOW() - (g * 6.4 || ' seconds')::interval
FROM generate_series(1, $3) g
JOIN (SELECT id, row_number() OVER (ORDER BY id) - 1 AS n FROM gatex_gateway_users WHERE email LIKE 'm%@n.test' OR email LIKE 'n%@native.test') u
  ON u.n = g % 220`, key, e.acct, rows)
	require.NoError(t, err)
	every := 200 // 1 in every aborted; GATEX_MEASURE_ABORTED_EVERY changes it
	if v := os.Getenv("GATEX_MEASURE_ABORTED_EVERY"); v != "" {
		every, err = strconv.Atoi(v)
		require.NoError(t, err)
	}
	t.Logf("1 in %d calls aborted", every)
	_, err = e.db.Exec(`
INSERT INTO gatex_response_ids (request_id, api_key_id, response_id, status_code, client_aborted, created_at)
SELECT request_id, api_key_id, 'chatcmpl-'||md5('r'||request_id), 200,
  CASE WHEN id % 10 = 3 THEN NULL ELSE id % $1 = 7 END, created_at FROM usage_logs`, every)
	require.NoError(t, err)
	for _, tbl := range []string{"usage_logs", "gatex_response_ids"} {
		_, err = e.db.Exec(`ANALYZE ` + tbl)
		require.NoError(t, err)
	}

	end := time.Now()
	start := end.Add(-30 * 24 * time.Hour)
	yes, no := true, false
	for _, c := range []struct {
		name string
		v    *bool
	}{{"no filter", nil}, {"aborted", &yes}, {"not aborted", &no}} {
		for i := 0; i < 3; i++ {
			began := time.Now()
			p, err := e.svc.PlatformRecords(ctx, root.Path, usage.PlatformRecordQuery{Start: start, End: end, PageSize: 100, WithTotal: i == 0,
				Filter: usage.PlatformRecordFilter{ClientAborted: c.v}})
			require.NoError(t, err)
			t.Logf("platform %s run %d: %s (%d rows, total=%v timed_out=%v)", c.name, i+1, time.Since(began).Round(time.Millisecond), len(p.Items), p.Total, p.TotalTimedOut)
		}
		for i := 0; i < 3; i++ {
			began := time.Now()
			p, err := e.svc.Records(ctx, root.Path, true, team.ID, usage.RecordQuery{Start: start, End: end, PageSize: 100, WithTotal: i == 0,
				Filter: usage.RecordFilter{ClientAborted: c.v}})
			require.NoError(t, err)
			t.Logf("team %s run %d: %s (%d rows, total=%v timed_out=%v)", c.name, i+1, time.Since(began).Round(time.Millisecond), len(p.Items), p.Total, p.TotalTimedOut)
		}
	}
	explain := func(name, query string, args ...any) {
		qrows, err := e.db.Query(`EXPLAIN (ANALYZE, COSTS OFF) `+query, args...)
		require.NoError(t, err)
		for qrows.Next() {
			var l string
			require.NoError(t, qrows.Scan(&l))
			t.Log("EXPLAIN " + name + ": " + l)
		}
		require.NoError(t, qrows.Close())
	}
	for _, v := range []*bool{&yes, &no} {
		query, args := usage.PlatformPageQueryForTest(usage.PlatformRecordFilter{ClientAborted: v}, start, end, 101)
		explain(fmt.Sprintf("platform aborted=%v", *v), query, args...)
	}
	// The team page in both forms: perIDForm keeps the aborted calls out of the
	// per-user one.
	for _, v := range []*bool{&yes, &no} {
		for _, lateral := range []bool{true, false} {
			query, args := usage.PageQueryForTest(usage.RecordFilter{ClientAborted: v}, start, end, 101, lateral)
			args[0] = pq.Array(members)
			began := time.Now()
			explain(fmt.Sprintf("team aborted=%v (lateral=%v)", *v, lateral), query, args...)
			t.Logf("team aborted=%v lateral=%v explain analyze: %s", *v, lateral, time.Since(began).Round(time.Millisecond))
		}
	}
}
