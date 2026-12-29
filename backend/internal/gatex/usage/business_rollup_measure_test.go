//go:build integration

package usage_test

import (
	"context"
	"database/sql"
	"fmt"
	"log/slog"
	"os"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/lib/pq"
	"github.com/stretchr/testify/require"

	"github.com/Wei-Shaw/sub2api/internal/gatex/usage/rollup"
)

// TestMeasureBusinessRollupRead is the #180 performance evidence: a 93-day
// sample read once through usage_logs and once through daily + hourly + raw,
// with EXPLAIN (ANALYZE, BUFFERS) for both shapes of every core read. Set
// GATEX_MEASURE=1 to run; GATEX_MEASURE_ROWS overrides the row count.
func TestMeasureBusinessRollupRead(t *testing.T) {
	if os.Getenv("GATEX_MEASURE") == "" {
		t.Skip("set GATEX_MEASURE=1")
	}
	rows := 300_000
	if raw := strings.TrimSpace(os.Getenv("GATEX_MEASURE_ROWS")); raw != "" {
		n, err := strconv.Atoi(raw)
		require.NoError(t, err)
		require.Positive(t, n)
		rows = n
	}

	e := newEnv(t)
	ctx := context.Background()
	root := e.team(0, "")
	team := e.team(root.ID, "measure")
	const totalMembers = 60
	const totalKeys = 60
	natives := make([]int64, 0, totalMembers)
	for i := 0; i < totalMembers; i++ {
		m := e.first(team.ID, fmt.Sprintf("rollup%d@x.co", i))
		natives = append(natives, m.NativeUserID)
	}
	keyUsers := append([]int64{}, natives...)
	keyUsers = append(keyUsers, natives[:totalKeys-totalMembers]...)
	_, err := e.db.Exec(`INSERT INTO api_keys (user_id, key, name)
SELECT uid, 'sk-rollup-'||ord, 'k-'||ord
FROM unnest($1::bigint[]) WITH ORDINALITY AS u(uid, ord)`, pq.Array(keyUsers))
	require.NoError(t, err)

	// A fixed historical window: the migration pre-creates partitions around the
	// deploy month using date literals the server may read in its own time zone,
	// which (a pre-existing #179 detail) can overlap the writer's UTC bounds on a
	// non-UTC server. A window months earlier keeps the benchmark on partitions
	// the writer creates fresh, with explicit UTC bounds.
	now := time.Date(2026, 6, 15, 12, 0, 0, 0, time.UTC)
	start := now.AddDate(0, 0, -93)
	_, err = e.db.Exec(`
INSERT INTO usage_logs (user_id, api_key_id, account_id, model, input_tokens, output_tokens, cache_creation_tokens, cache_read_tokens,
  actual_cost, total_cost, duration_ms, created_at)
SELECT k.user_id, k.id, $3, (ARRAY['model-a','model-b','model-c','model-d','model-e','model-f'])[1 + (g % 6)],
  1000 + g % 500, 200 + g % 50, 100 + g % 20, 5000 + g % 1000, 0.01, 0.01, 1200 + g % 3000,
  $1::timestamptz + ((g * $2::double precision) * interval '1 second')
FROM generate_series(1, $4::int) g
JOIN (SELECT id, user_id, row_number() OVER (ORDER BY id) AS rn FROM api_keys WHERE key LIKE 'sk-rollup-%') k
  ON k.rn = 1 + (g % $5::int)`, start, now.Sub(start).Seconds()/float64(rows), e.acct, rows, totalKeys)
	require.NoError(t, err)
	_, err = e.db.Exec(`VACUUM (FREEZE, ANALYZE) usage_logs`)
	require.NoError(t, err)
	_, err = e.db.Exec(`VACUUM (FREEZE, ANALYZE) usage_logs`)
	require.NoError(t, err)

	e.svc.SetNowForTest(func() time.Time { return now })
	sh, err := time.LoadLocation("Asia/Shanghai")
	require.NoError(t, err)
	// A Shanghai midnight window so the daily layer is eligible.
	wStart := dayFloor(sh, start)

	// Raw side.
	e.svc.SetUsageRollupEnabled(false)

	// Populate the rollup: every whole hour and every complete Shanghai day.
	dayStart := dayFloor(sh, start)
	todayStart := dayFloor(sh, now)
	settled := now.Add(-10 * time.Minute).UTC().Truncate(time.Hour)
	hourStart := dayStart.UTC()
	writer := rollup.New(e.db.DB, rollup.Options{Logger: slog.New(slog.DiscardHandler), Now: func() time.Time { return now }})
	began := time.Now()
	_, err = writer.RebuildHours(ctx, hourStart, settled)
	require.NoError(t, err)
	_, err = writer.CompactDays(ctx, dayStart, todayStart)
	require.NoError(t, err)
	for _, tbl := range []string{"gatex_usage_hourly", "gatex_usage_daily", "gatex_usage_rollup_coverage"} {
		_, err = e.db.Exec("VACUUM (ANALYZE) " + tbl)
		require.NoError(t, err)
	}
	t.Logf("seeded %d rows / 93d; rollup built in %s", rows, time.Since(began).Round(time.Millisecond))

	e.svc.SetUsageRollupEnabled(true)
	withDaily, srcDaily, ok, err := e.svc.BusinessSrcForTest(ctx, openTx(t, e), wStart, now, sh, true, false)
	require.NoError(t, err)
	require.True(t, ok, "the 93d window has rollup coverage")
	withHour, srcHour, ok, err := e.svc.BusinessSrcForTest(ctx, openTx(t, e), wStart, now, sh, false, false)
	require.NoError(t, err)
	require.True(t, ok)

	// The performance table, one row per core read: raw then three-layer.
	compare(t, e, ctx, "summary",
		`SELECT `+rawMetricSum+` FROM usage_logs ul WHERE ul.created_at >= $1 AND ul.created_at < $2`, []any{wStart, now},
		withDaily+`SELECT `+srcMetricSum+` FROM src`, srcDaily)
	compare(t, e, ctx, "activity-buckets",
		`SELECT date_trunc('hour', ul.created_at AT TIME ZONE 'Asia/Shanghai'), COUNT(*), `+rawTokenSum+`, `+rawCostSum+`
FROM usage_logs ul WHERE ul.created_at >= $1 AND ul.created_at < $2 GROUP BY 1`, []any{wStart, now},
		withHour+`SELECT src.bucket_ts, COALESCE(SUM(src.requests), 0),
  COALESCE(SUM(src.input_tokens + src.cache_creation_tokens + src.cache_read_tokens + src.output_tokens), 0),
  COALESCE(SUM(src.actual_cost), 0)
FROM src GROUP BY 1`, srcHour)

	rawMask0, rawMask1 := bitmasks(`((ul.created_at AT TIME ZONE 'Asia/Shanghai')::date - $3::date)`)
	compare(t, e, ctx, "activity-users",
		`SELECT ul.user_id, `+rawMask0+`, `+rawMask1+`
FROM usage_logs ul WHERE ul.created_at >= $1 AND ul.created_at < $2 GROUP BY ul.user_id`, []any{wStart, now, wStart.Format("2006-01-02")},
		srcUserMaskQuery(withDaily, srcDaily), srcUserMaskArgs(srcDaily, wStart))

	compare(t, e, ctx, "pivot-model",
		`SELECT COALESCE(ul.model, ''), ul.user_id, `+rawMetricSum+`
FROM usage_logs ul WHERE ul.created_at >= $1 AND ul.created_at < $2 GROUP BY 1, 2`, []any{wStart, now},
		withDaily+`SELECT src.model, src.user_id, `+srcMetricSum+` FROM src GROUP BY 1, 2`, srcDaily)
	compare(t, e, ctx, "pivot-day-sums",
		`SELECT ((ul.created_at AT TIME ZONE 'Asia/Shanghai')::date)::text, `+rawMetricSum+`
FROM usage_logs ul WHERE ul.created_at >= $1 AND ul.created_at < $2 GROUP BY 1`, []any{wStart, now},
		withDaily+`SELECT (src.bucket_ts::date)::text, `+srcMetricSum+` FROM src GROUP BY 1`, srcDaily)
	compare(t, e, ctx, "pivot-day-users",
		`SELECT ((ul.created_at AT TIME ZONE 'Asia/Shanghai')::date)::text, ul.user_id
FROM usage_logs ul WHERE ul.created_at >= $1 AND ul.created_at < $2 GROUP BY 1, 2`, []any{wStart, now},
		withDaily+`SELECT (src.bucket_ts::date)::text, src.user_id FROM src GROUP BY 1, 2`, srcDaily)
}

func dayFloor(loc *time.Location, t time.Time) time.Time {
	y, m, d := t.In(loc).Date()
	return time.Date(y, m, d, 0, 0, 0, 0, loc)
}

func openTx(t *testing.T, e *env) *sql.Tx {
	t.Helper()
	tx, err := e.db.BeginTx(context.Background(), &sql.TxOptions{ReadOnly: true})
	require.NoError(t, err)
	t.Cleanup(func() { _ = tx.Rollback() })
	return tx
}

// srcUserMaskQuery is the bitmask read over src: the day offset is the local
// date of the segment bucket minus the window's first date.
func srcUserMaskQuery(with string, args []any) string {
	diff := fmt.Sprintf("(src.bucket_ts::date - $%d::date)", len(args)+1)
	m0, m1 := bitmasks(diff)
	return with + `SELECT src.user_id, ` + m0 + `, ` + m1 + ` FROM src GROUP BY src.user_id`
}

func srcUserMaskArgs(args []any, wStart time.Time) []any {
	return append(append([]any{}, args...), wStart.Format("2006-01-02"))
}

// bitmasks is the 124-bit active-day encoding over a day-difference expression.
func bitmasks(diff string) (string, string) {
	m0 := `COALESCE(BIT_OR(1::bigint << ` + diff + `) FILTER (WHERE ` + diff + ` >= 0 AND ` + diff + ` < 62), 0)`
	m1 := `COALESCE(BIT_OR(1::bigint << (` + diff + ` - 62)) FILTER (WHERE ` + diff + ` >= 62 AND ` + diff + ` < 124), 0)`
	return m0, m1
}

const (
	rawTokenSum  = `COALESCE(SUM(ul.input_tokens + ul.output_tokens + ul.cache_creation_tokens + ul.cache_read_tokens), 0)`
	rawCostSum   = `COALESCE(SUM(ul.actual_cost) FILTER (WHERE ul.actual_cost > 0), 0)`
	rawCensored  = `CASE WHEN ul.first_token_ms > 0 THEN ul.first_token_ms::float8 WHEN ul.stream AND ul.duration_ms > 0 THEN ul.duration_ms::float8 END`
	rawCensorRow = `(ul.stream AND COALESCE(ul.first_token_ms, 0) <= 0 AND COALESCE(ul.duration_ms, 0) > 0)`
	rawLatency   = `ul.stream AND ul.first_token_ms > 0 AND ul.output_tokens >= 10 AND ul.duration_ms > ul.first_token_ms`
	rawMetricSum = `COUNT(*),
  COALESCE(SUM(ul.input_tokens), 0), COALESCE(SUM(ul.cache_creation_tokens), 0),
  COALESCE(SUM(ul.cache_read_tokens), 0), COALESCE(SUM(ul.output_tokens), 0), ` + rawCostSum + `,
  COUNT(*) FILTER (WHERE (ul.input_tokens + ul.output_tokens + ul.cache_creation_tokens + ul.cache_read_tokens > 0)),
  COALESCE(SUM(ul.output_tokens) FILTER (WHERE ` + rawLatency + `), 0),
  COALESCE(SUM((ul.duration_ms - ul.first_token_ms)::bigint) FILTER (WHERE ` + rawLatency + `), 0),
  COALESCE(SUM(` + rawCensored + `), 0), COUNT(` + rawCensored + `), COUNT(*) FILTER (WHERE ` + rawCensorRow + `),
  COALESCE(SUM(ul.duration_ms::bigint) FILTER (WHERE ul.duration_ms > 0), 0), COUNT(*) FILTER (WHERE ul.duration_ms > 0)`
	srcMetricSum = `COALESCE(SUM(src.requests), 0), COALESCE(SUM(src.input_tokens), 0),
  COALESCE(SUM(src.cache_creation_tokens), 0), COALESCE(SUM(src.cache_read_tokens), 0),
  COALESCE(SUM(src.output_tokens), 0), COALESCE(SUM(src.actual_cost), 0),
  COALESCE(SUM(src.usage_requests), 0), COALESCE(SUM(src.decode_tokens), 0),
  COALESCE(SUM(src.decode_ms), 0), COALESCE(SUM(src.ttft_sum_ms), 0),
  COALESCE(SUM(src.ttft_samples), 0), COALESCE(SUM(src.ttft_censored), 0),
  COALESCE(SUM(src.duration_sum_ms), 0), COALESCE(SUM(src.duration_samples), 0)`
)

type explainStats struct {
	label              string
	planning, exec     float64
	hit, read, written int64
}

var (
	rePlan = regexp.MustCompile(`Planning Time: ([0-9.]+) ms`)
	reExec = regexp.MustCompile(`Execution Time: ([0-9.]+) ms`)
	reHit  = regexp.MustCompile(`Buffers: shared hit=([0-9]+)`)
	reRead = regexp.MustCompile(`Buffers: shared read=([0-9]+)`)
)

// explainPair runs one query under EXPLAIN (ANALYZE, BUFFERS) and returns its stats.
func explainPair(t *testing.T, e *env, ctx context.Context, label, q string, args []any) (explainStats, error) {
	t.Helper()
	tx, err := e.db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return explainStats{}, err
	}
	defer func() { _ = tx.Rollback() }()
	if _, err := tx.ExecContext(ctx, `SET LOCAL work_mem = '4MB'`); err != nil {
		return explainStats{}, err
	}
	erows, err := tx.QueryContext(ctx, "EXPLAIN (ANALYZE, BUFFERS) "+q, args...)
	if err != nil {
		return explainStats{}, err
	}
	defer func() { _ = erows.Close() }()
	s := explainStats{label: label}
	var b strings.Builder
	for erows.Next() {
		var line string
		if err := erows.Scan(&line); err != nil {
			return explainStats{}, err
		}
		b.WriteString(line)
		if m := rePlan.FindStringSubmatch(line); m != nil {
			s.planning, _ = strconv.ParseFloat(m[1], 64)
		}
		if m := reExec.FindStringSubmatch(line); m != nil {
			s.exec, _ = strconv.ParseFloat(m[1], 64)
		}
		if m := reHit.FindStringSubmatch(line); m != nil {
			n, _ := strconv.ParseInt(m[1], 10, 64)
			s.hit += n
		}
		if m := reRead.FindStringSubmatch(line); m != nil {
			n, _ := strconv.ParseInt(m[1], 10, 64)
			s.read += n
		}
	}
	return s, erows.Err()
}

// compare explains a raw and a src form of one read and logs both.
func compare(t *testing.T, e *env, ctx context.Context, label, rawQ string, rawArgs []any, srcQ string, srcArgs []any) {
	t.Helper()
	raw, err := explainPair(t, e, ctx, "raw", rawQ, rawArgs)
	require.NoError(t, err)
	src, err := explainPair(t, e, ctx, "rollup", srcQ, srcArgs)
	require.NoError(t, err)
	t.Logf("%-18s raw plan=%6.2fms exec=%8.2fms hit=%8d read=%7d | 3-layer plan=%6.2fms exec=%8.2fms hit=%8d read=%7d",
		label, raw.planning, raw.exec, raw.hit, raw.read, src.planning, src.exec, src.hit, src.read)
}
