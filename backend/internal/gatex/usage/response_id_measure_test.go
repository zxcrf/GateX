//go:build integration

package usage_test

import (
	"context"
	"fmt"
	"os"
	"testing"
	"time"

	"github.com/lib/pq"
	"github.com/stretchr/testify/require"

	"github.com/Wei-Shaw/sub2api/internal/gatex/reqlog"
	"github.com/Wei-Shaw/sub2api/internal/gatex/usage"
)

// TestMeasureResponseIDFilter times the response id filter of the platform
// list and of a team list (20 of the 220 users are its members: the per-user
// path) over 30 days of 13.5K calls a day (405K usage rows, each with its
// gatex_response_ids row), the own list's extras, the request id filter and
// the cleanup, and prints the plans. GATEX_MEASURE=1 runs it.
func TestMeasureResponseIDFilter(t *testing.T) {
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
	_, err = e.db.Exec(`
INSERT INTO gatex_response_ids (request_id, api_key_id, response_id, status_code, created_at)
SELECT request_id, api_key_id, 'chatcmpl-'||md5('r'||request_id), 200, created_at FROM usage_logs`)
	require.NoError(t, err)
	for _, tbl := range []string{"usage_logs", "gatex_response_ids"} {
		_, err = e.db.Exec(`ANALYZE ` + tbl)
		require.NoError(t, err)
	}
	var full string
	require.NoError(t, e.db.QueryRow(`SELECT response_id FROM gatex_response_ids ORDER BY created_at LIMIT 1 OFFSET 200000`).Scan(&full))

	end := time.Now()
	start := end.Add(-30 * 24 * time.Hour)
	for _, c := range []struct{ name, id string }{
		{"no filter", ""},
		{"a whole id", full},
		{"8 characters of an id", full[12:20]},
		{"3 characters", full[14:17]},
		{"every row matches (chatcmpl)", "chatcmpl"},
	} {
		for i := 0; i < 3; i++ {
			began := time.Now()
			p, err := e.svc.PlatformRecords(ctx, root.Path, usage.PlatformRecordQuery{Start: start, End: end, PageSize: 100, WithTotal: i == 0,
				Filter: usage.PlatformRecordFilter{ResponseID: c.id}})
			require.NoError(t, err)
			t.Logf("%s run %d: %s (%d rows, total=%v timed_out=%v)", c.name, i+1, time.Since(began).Round(time.Millisecond), len(p.Items), p.Total, p.TotalTimedOut)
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
	for _, id := range []string{full[12:20], "chatcmpl"} {
		query, args := usage.PlatformPageQueryForTest(usage.PlatformRecordFilter{ResponseID: id}, start, end, 101)
		explain(id, query, args...)
	}

	// The team list: the ids of its 20 members, read per user.
	var memberFull string
	require.NoError(t, e.db.QueryRow(`SELECT x.response_id FROM gatex_response_ids x JOIN usage_logs ul ON ul.request_id = x.request_id
WHERE ul.user_id = $1 ORDER BY x.created_at LIMIT 1 OFFSET 1000`, members[3]).Scan(&memberFull))
	for _, c := range []struct{ name, id string }{
		{"team: no filter", ""},
		{"team: a whole id", memberFull},
		{"team: 8 characters of an id", memberFull[12:20]},
		{"team: every row matches (chatcmpl)", "chatcmpl"},
	} {
		for i := 0; i < 3; i++ {
			began := time.Now()
			p, err := e.svc.Records(ctx, root.Path, true, team.ID, usage.RecordQuery{Start: start, End: end, PageSize: 100, WithTotal: i == 0,
				Filter: usage.RecordFilter{ResponseID: c.id}})
			require.NoError(t, err)
			t.Logf("%s run %d: %s (%d rows, total=%v timed_out=%v)", c.name, i+1, time.Since(began).Round(time.Millisecond), len(p.Items), p.Total, p.TotalTimedOut)
		}
	}
	for _, lateral := range []bool{true, false} {
		query, args := usage.PageQueryForTest(usage.RecordFilter{ResponseID: memberFull[12:20]}, start, end, 101, lateral)
		args[0] = pq.Array(members)
		explain(fmt.Sprintf("team 8 chars (lateral=%v)", lateral), query, args...)
	}

	// The own list's extras: a page of 100 of one user's request ids, bare (the
	// lookup probes both forms).
	var user int64
	var ids []string
	qrows, err := e.db.Query(`SELECT user_id, substr(request_id, 8) FROM usage_logs
WHERE user_id = (SELECT user_id FROM usage_logs ORDER BY id LIMIT 1) ORDER BY created_at DESC LIMIT 100 OFFSET 500`)
	require.NoError(t, err)
	for qrows.Next() {
		var id string
		require.NoError(t, qrows.Scan(&user, &id))
		ids = append(ids, id)
	}
	require.NoError(t, qrows.Close())
	// The request id filter, bare (it matches the stored "client:" form).
	for i := 0; i < 3; i++ {
		began := time.Now()
		p, err := e.svc.PlatformRecords(ctx, root.Path, usage.PlatformRecordQuery{Start: start, End: end, PageSize: 100, WithTotal: i == 0,
			Filter: usage.PlatformRecordFilter{RequestID: ids[0]}})
		require.NoError(t, err)
		require.Len(t, p.Items, 1)
		t.Logf("bare request id run %d: %s", i+1, time.Since(began).Round(time.Microsecond))
	}
	query, args := usage.PlatformPageQueryForTest(usage.PlatformRecordFilter{RequestID: ids[0]}, start, end, 101)
	explain("request id", query, args...)
	for i := 0; i < 3; i++ {
		began := time.Now()
		got, err := e.svc.OwnUsageExtras(ctx, user, ids)
		require.NoError(t, err)
		require.Len(t, got, 100)
		t.Logf("own extras run %d: %s", i+1, time.Since(began).Round(time.Microsecond))
	}
	explain("own extras", usage.OwnExtrasQueryForTest, user, pq.Array(ids), "client:")

	// The cleanup: usage rows older than 15 days are gone, so are their
	// responses (about half of them), in rounds of 5000-row batches.
	_, err = e.db.Exec(`DELETE FROM usage_logs WHERE created_at < NOW() - INTERVAL '15 days'`)
	require.NoError(t, err)
	_, err = e.db.Exec(`ANALYZE usage_logs`)
	require.NoError(t, err)
	st := reqlog.NewResponseStore(e.db.DB, nil)
	pruneBegan := time.Now()
	deleted, err := st.Prune(ctx)
	require.NoError(t, err)
	took := time.Since(pruneBegan)
	require.Positive(t, deleted)
	t.Logf("prune: %d rows in %s (%s per 5000-row batch, %.0f rows/s)", deleted, took.Round(time.Millisecond),
		(took / time.Duration((deleted+4999)/5000)).Round(time.Millisecond), float64(deleted)/took.Seconds())
}
