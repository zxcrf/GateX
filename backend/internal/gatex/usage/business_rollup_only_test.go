//go:build integration

// The rollup-only operations report (#197): once the summaries exist, the four
// report interfaces answer from them alone — wiping usage_logs and planting extra
// rows (an unclosed hour included) changes nothing — and the query plans the
// reads execute contain no usage_logs scan at all. It also pins the Event-Time
// Watermark contract (first hole stops the read; a first hour with no summary is
// a legal empty state).
package usage_test

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/lib/pq"
	"github.com/stretchr/testify/require"

	"github.com/Wei-Shaw/sub2api/internal/gatex/store"
	"github.com/Wei-Shaw/sub2api/internal/gatex/usage"
)

// recordOnlyWindow seeds a small covered window: two complete Shanghai days and
// the closed hours of the pinned day, then builds the summaries over it.
func recordOnlyWindow(t *testing.T, e *env, pin time.Time, start, end time.Time) usage.BusinessWindow {
	t.Helper()
	sh := bizLocation(t)
	root := e.team(0, "")
	alpha := e.team(root.ID, "alpha")
	ann := e.person(alpha.ID, "ann@x.co", "Ann")
	bob := e.person(alpha.ID, "bob@x.co", "Bob")
	annKey := e.apiKey(ann.NativeUserID, "ann key", "sk-ann-abcdefghijklmnopqrstuvwxyz")
	bobKey := e.apiKey(bob.NativeUserID, "bob key", "sk-bob-abcdefghijklmnopqrstuvwxyz")
	e.bizApp(annKey, "console")
	at := func(day, hour, min int) time.Time {
		return time.Date(2026, 3, day, hour, min, 0, 0, sh)
	}
	e.bizReportRow(ann.NativeUserID, annKey, "m-a", "r-1", 100, [4]int{100, 20, 0, 0}, 0.0001234567, 1100, true, at(7, 9, 15))
	e.bizTask("r-1", annKey, "software", "software:debugging", at(7, 9, 15))
	e.bizReportRow(bob.NativeUserID, bobKey, "m-b", "r-2", 200, [4]int{50, 12, 3, 7}, 1.0000000001, 1200, true, at(7, 18, 0))
	e.bizTask("r-2", bobKey, "software", "software:debugging", at(7, 18, 0))
	e.bizReportRow(ann.NativeUserID, annKey, "m-a", nil, nil, [4]int{30, 0, 0, 0}, 0, 800, true, at(8, 12, 0))
	e.bizReportRow(bob.NativeUserID, bobKey, "m-b", nil, nil, [4]int{20, 0, 0, 0}, 0, 400, false, at(8, 18, 30))

	// The writer over the whole window's closed slices: every UTC hour of the
	// days, then the days themselves.
	e.bizBuildRollup(pin, start.UTC(), end.UTC(), start, end)

	e.svc.SetNowForTest(func() time.Time { return pin })
	e.svc.SetUsageRollupEnabled(true)
	w := bizWindow(sh, start, end)
	w.RollupOnly = true
	return w
}

func TestBusinessRollupOnlyIgnoresUsageLogs(t *testing.T) {
	e := newEnv(t)
	sh := bizLocation(t)
	pin := time.Date(2026, 3, 9, 6, 5, 0, 0, time.UTC)
	start, end := shanghaiMidnight(t, 2026, 3, 7), shanghaiMidnight(t, 2026, 3, 9)
	w := recordOnlyWindow(t, e, pin, start, end)

	before := readAll(t, e, w)
	require.NotZero(t, before.Summary.Totals.Requests)
	require.NotZero(t, before.Activity.Daily[0].Requests)
	require.NotEmpty(t, before.CSV)

	// The truth table goes away; the summaries stay. A row lands in a covered
	// hour and another in the still-open hour (11:00 Shanghai, past the pin).
	require.NoError(t, exec(e, `DELETE FROM usage_logs`))
	var native, key int64
	require.NoError(t, e.db.QueryRow(`SELECT native_user_id FROM gatex_members LIMIT 1`).Scan(&native))
	require.NoError(t, e.db.QueryRow(`SELECT id FROM api_keys LIMIT 1`).Scan(&key))
	e.bizReportRow(native, key, "m-z", nil, 50, [4]int{999, 999, 999, 999}, 999, 999, true, time.Date(2026, 3, 8, 9, 30, 0, 0, sh))
	e.bizReportRow(native, key, "m-z", nil, 50, [4]int{999, 999, 999, 999}, 999, 999, true, time.Date(2026, 3, 9, 11, 30, 0, 0, sh))

	requireSameRead(t, before, readAll(t, e, w))
	require.NotZero(t, count(t, e, `SELECT COUNT(*) FROM usage_logs`), "the interference rows are really there")
}

// recordedQuery is one statement the report service executed, with its arguments
// (driver.Value, ready to be passed back for EXPLAIN).
type recordedQuery struct {
	sql  string
	args []any
}

// recorder collects the statements one connection pool executes.
type recorder struct {
	mu      sync.Mutex
	queries []recordedQuery
}

func (r *recorder) add(q string, args []driver.NamedValue) {
	vals := make([]any, len(args))
	for i, a := range args {
		vals[i] = a.Value
	}
	r.mu.Lock()
	r.queries = append(r.queries, recordedQuery{sql: q, args: vals})
	r.mu.Unlock()
}

func (r *recorder) all() []recordedQuery {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]recordedQuery(nil), r.queries...)
}

type recordingConnector struct {
	inner driver.Connector
	rec   *recorder
}

func (c recordingConnector) Connect(ctx context.Context) (driver.Conn, error) {
	conn, err := c.inner.Connect(ctx)
	if err != nil {
		return nil, err
	}
	return &recordingConn{Conn: conn, rec: c.rec}, nil
}

func (c recordingConnector) Driver() driver.Driver { return c.inner.Driver() }

type recordingConn struct {
	driver.Conn
	rec *recorder
}

func (c *recordingConn) QueryContext(ctx context.Context, q string, args []driver.NamedValue) (driver.Rows, error) {
	c.rec.add(q, args)
	return c.Conn.(driver.QueryerContext).QueryContext(ctx, q, args)
}

func (c *recordingConn) CheckNamedValue(nv *driver.NamedValue) error {
	if ck, ok := c.Conn.(driver.NamedValueChecker); ok {
		return ck.CheckNamedValue(nv)
	}
	return driver.ErrSkip
}

func (c *recordingConn) BeginTx(ctx context.Context, opts driver.TxOptions) (driver.Tx, error) {
	tx, err := c.Conn.(driver.ConnBeginTx).BeginTx(ctx, opts)
	if err != nil {
		return nil, err
	}
	return &recordingTx{Tx: tx, rec: c.rec}, nil
}

type recordingTx struct {
	driver.Tx
	rec *recorder
}

func (t *recordingTx) QueryContext(ctx context.Context, q string, args []driver.NamedValue) (driver.Rows, error) {
	t.rec.add(q, args)
	return t.Tx.(driver.QueryerContext).QueryContext(ctx, q, args)
}

// TestBusinessRollupOnlyQueryPlans runs the four report interfaces through a
// recording pool and EXPLAINs every statement they executed: no statement and no
// plan mentions usage_logs, and the summaries are the tables that are read.
func TestBusinessRollupOnlyQueryPlans(t *testing.T) {
	e := newEnv(t)
	pin := time.Date(2026, 3, 9, 6, 5, 0, 0, time.UTC)
	start, end := shanghaiMidnight(t, 2026, 3, 7), shanghaiMidnight(t, 2026, 3, 9)
	w := recordOnlyWindow(t, e, pin, start, end)

	rec := &recorder{}
	inner, err := pq.NewConnector(e.db.DSN)
	require.NoError(t, err)
	recDB := sql.OpenDB(recordingConnector{inner: inner, rec: rec})
	t.Cleanup(func() { _ = recDB.Close() })
	svc := usage.New(store.New(recDB), e.src)
	svc.SetNowForTest(func() time.Time { return pin })
	svc.SetUsageRollupEnabled(true)

	ctx := context.Background()
	_, err = svc.BusinessSummary(ctx, bizPlatform(), w)
	require.NoError(t, err)
	_, err = svc.BusinessActivity(ctx, bizPlatform(), w)
	require.NoError(t, err)
	_, err = svc.BusinessPivotSnapshot(ctx, bizPlatform(), w, usage.BusinessPivotQuery{Dims: []string{"dept", "user"}})
	require.NoError(t, err)
	var buf strings.Builder
	_, err = svc.WriteBusinessPivotExport(ctx, bizPlatform(), w, usage.BusinessPivotExportQuery{}, &buf)
	require.NoError(t, err)

	queries := rec.all()
	require.NotEmpty(t, queries)
	readsSummary := false
	for _, q := range queries {
		lower := strings.ToLower(q.sql)
		require.NotContains(t, lower, "usage_logs", "a report read still scans the raw table:\n%s", q.sql)
		if strings.Contains(lower, "gatex_usage_daily") || strings.Contains(lower, "gatex_usage_hourly") {
			readsSummary = true
		}
		plan := explain(t, recDB, q)
		require.NotContains(t, strings.ToLower(plan), "usage_logs",
			"the plan of a report read scans usage_logs:\n%s\n%s", q.sql, plan)
	}
	require.True(t, readsSummary, "the reads went through the summary tables")
}

// explain runs EXPLAIN (ANALYZE, BUFFERS) of one recorded statement.
func explain(t *testing.T, db *sql.DB, q recordedQuery) string {
	t.Helper()
	rows, err := db.Query("EXPLAIN (ANALYZE, BUFFERS) "+q.sql, q.args...)
	require.NoError(t, err, "explain:\n%s", q.sql)
	defer func() { _ = rows.Close() }()
	var plan strings.Builder
	for rows.Next() {
		var line string
		require.NoError(t, rows.Scan(&line))
		plan.WriteString(line)
		plan.WriteByte('\n')
	}
	require.NoError(t, rows.Err())
	return plan.String()
}

func TestRollupWatermark(t *testing.T) {
	e := newEnv(t)
	start := shanghaiMidnight(t, 2026, 3, 9) // 16:00 UTC on Mar 8
	now := start.Add(2*time.Hour + 30*time.Minute)
	// Settled = 18:00 UTC: the hours 16:00 and 17:00 must be complete.

	// Nothing has been rolled up: the watermark is the window's own start.
	wm, err := e.svc.RollupWatermark(context.Background(), start, now)
	require.NoError(t, err)
	require.True(t, wm.Equal(start), "no complete hour yet means an empty window")

	// Both hours complete: the watermark is the settled cut.
	_, err = e.db.Exec(`INSERT INTO gatex_usage_rollup_coverage (granularity, bucket_start, status) VALUES
	  ('hour', $1, 'complete'), ('hour', $2, 'complete')`, start.UTC(), start.UTC().Add(time.Hour))
	require.NoError(t, err)
	wm, err = e.svc.RollupWatermark(context.Background(), start, now)
	require.NoError(t, err)
	require.True(t, wm.Equal(start.Add(2*time.Hour)))

	// A hole in the middle stops the watermark there (the read is never silently
	// short of a slice); a 'partial' row is a hole too.
	_, err = e.db.Exec(`UPDATE gatex_usage_rollup_coverage SET status = 'partial' WHERE bucket_start = $1`, start.UTC())
	require.NoError(t, err)
	wm, err = e.svc.RollupWatermark(context.Background(), start, now)
	require.NoError(t, err)
	require.True(t, wm.Equal(start), "the first hole is where the watermark stops")
}

func TestBusinessRollupOnlyFirstHourEmpty(t *testing.T) {
	e := newEnv(t)
	sh := bizLocation(t)
	start := shanghaiMidnight(t, 2026, 3, 9) // 16:00 UTC
	now := start.Add(30 * time.Minute)
	e.svc.SetNowForTest(func() time.Time { return now })
	e.svc.SetUsageRollupEnabled(true)
	root := e.team(0, "")
	alpha := e.team(root.ID, "alpha")
	ann := e.person(alpha.ID, "ann@x.co", "Ann")
	key := e.apiKey(ann.NativeUserID, "ann key", "sk-ann-abcdefghijklmnopqrstuvwxyz")
	// Usage exists, but its hour has not been rolled up yet.
	e.bizReportRow(ann.NativeUserID, key, "m-a", nil, 100, [4]int{10, 1, 0, 0}, 0.5, 600, true, start)

	wm, err := e.svc.RollupWatermark(context.Background(), start, now)
	require.NoError(t, err)
	raw, err := usage.CustomWindow(start, start.Add(2*time.Hour))
	require.NoError(t, err)
	open, err := usage.BusinessWindowOf(raw.Period, raw.Start, raw.End, raw.PrevStart, raw.PrevEnd, now, sh)
	require.NoError(t, err)
	w := usage.CutBusinessRollupWindow(open, wm)
	require.True(t, w.EffectiveEnd.Equal(start), "the first hour has no summary yet")
	require.True(t, w.PrevEffectiveEnd.Equal(w.PrevStart))

	// An empty first hour is a legal answer, not a 400: the read validates it.
	sum, err := e.svc.BusinessSummary(context.Background(), bizPlatform(), w)
	require.NoError(t, err)
	require.Zero(t, sum.Totals.Requests)
	require.True(t, sum.Window.EffectiveEnd.Equal(start))
	require.EqualValues(t, 1, sum.Adoption.TotalMembers, "the member table is still read (it is not usage_logs)")

	act, err := e.svc.BusinessActivity(context.Background(), bizPlatform(), w)
	require.NoError(t, err)
	require.Empty(t, act.Daily)

	piv, err := e.svc.BusinessPivotSnapshot(context.Background(), bizPlatform(), w, usage.BusinessPivotQuery{Dims: []string{"dept", "user"}})
	require.NoError(t, err)
	require.Zero(t, piv.Totals.Requests)

	var zipOut strings.Builder
	stats, err := e.svc.WriteBusinessPivotExport(context.Background(), bizPlatform(), w, usage.BusinessPivotExportQuery{}, &zipOut)
	require.NoError(t, err)
	require.Zero(t, stats.Rows)
	require.NotEmpty(t, zipOut.Len())
}

// TestRollupOnlyEmptySrcShape keeps the empty src branch valid SQL: a window with
// no covered slice still answers zeros instead of failing to build.
func TestRollupOnlyEmptySrcShape(t *testing.T) {
	e := newEnv(t)
	sh := bizLocation(t)
	start := shanghaiMidnight(t, 2026, 3, 9)
	now := start.Add(2 * time.Hour)
	raw, err := usage.CustomWindow(start, start.Add(3*time.Hour))
	require.NoError(t, err)
	open, err := usage.BusinessWindowOf(raw.Period, raw.Start, raw.End, raw.PrevStart, raw.PrevEnd, now, sh)
	require.NoError(t, err)
	w := usage.CutBusinessRollupWindow(open, start)
	e.svc.SetNowForTest(func() time.Time { return now })
	e.svc.SetUsageRollupEnabled(true)
	act, err := e.svc.BusinessActivity(context.Background(), bizPlatform(), w)
	require.NoError(t, err)
	require.Empty(t, act.Daily)
	require.True(t, w.RollupOnly)
}
