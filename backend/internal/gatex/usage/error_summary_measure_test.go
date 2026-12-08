//go:build integration

package usage_test

import (
	"context"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/Wei-Shaw/sub2api/internal/gatex/usage"
)

// TestMeasureErrorSummary times the error summary over 1M ops_error_logs rows
// in 7 days (the mix of a busy gateway: 40% recovered failovers, messages of a
// few hundred characters) by the hour and by the day, and prints the plan of
// the hourly read. Each read must end within DashboardQueryTimeout.
// GATEX_MEASURE=1 runs it.
func TestMeasureErrorSummary(t *testing.T) {
	if os.Getenv("GATEX_MEASURE") == "" {
		t.Skip("set GATEX_MEASURE=1")
	}
	e := newEnv(t)
	ctx := context.Background()
	const rows = 1_000_000
	end := time.Now().UTC().Truncate(time.Hour)
	start := end.Add(-usage.MaxHourlyRange)
	t0 := time.Now()
	_, err := e.db.Exec(`
INSERT INTO ops_error_logs (created_at, status_code, upstream_status_code, error_phase, error_type, error_owner, is_business_limited, is_count_tokens,
  platform, model, requested_model, error_message, upstream_error_message)
SELECT $1::timestamptz + (g * $2::double precision) * interval '1 second',
  CASE WHEN k < 8 OR k IN (15, 19) THEN 200 WHEN k < 12 THEN 502 WHEN k < 15 THEN 429 WHEN k = 16 THEN 400 WHEN k = 17 THEN 503 ELSE 401 END,
  CASE WHEN k < 8 THEN (ARRAY[502, 429, 529, 500])[1 + g % 4] WHEN k < 12 THEN (ARRAY[500, 503, NULL])[1 + g % 3] WHEN k = 15 THEN 500 END,
  CASE WHEN k < 12 OR k = 15 THEN 'upstream' WHEN k = 17 THEN 'routing' WHEN k = 18 THEN 'auth' ELSE 'request' END,
  CASE WHEN k < 12 OR k = 15 THEN 'upstream_error' WHEN k < 15 THEN 'rate_limit_error' WHEN k = 16 THEN 'invalid_request_error' WHEN k = 19 THEN 'cyber_policy' ELSE 'api_error' END,
  CASE WHEN k < 12 OR k IN (15, 19) THEN 'provider' WHEN k = 17 THEN 'platform' ELSE 'client' END,
  k IN (12, 13, 14, 17, 18, 19), g % 50 = 0,
  (ARRAY['anthropic', 'openai'])[1 + g % 2], 'm-' || (g % 7), 'm-' || (g % 7),
  CASE WHEN k < 8 THEN 'Recovered upstream error 502: ' || repeat(md5(g::text), 8)
       WHEN k < 12 OR k = 15 THEN 'Upstream service temporarily unavailable'
       WHEN k < 15 THEN 'Concurrency limit exceeded for user, please retry later'
       WHEN k = 16 THEN 'Failed to parse request body: ' || repeat(md5(g::text), 4)
       WHEN k = 17 THEN 'No available accounts'
       WHEN k = 18 THEN 'Invalid API key'
       ELSE 'cyber_policy: flagged' END,
  CASE WHEN k < 12 OR k = 15 THEN '{"type":"error","error":{"type":"api_error","message":"' || repeat(md5(g::text), 6) || '"}}' END
FROM (SELECT g, g % 20 AS k FROM generate_series(1, $3) g) s`, start, usage.MaxHourlyRange.Seconds()/rows, rows)
	require.NoError(t, err)
	_, err = e.db.Exec(`ANALYZE ops_error_logs`)
	require.NoError(t, err)
	t.Logf("seeded %d rows in %s", rows, time.Since(t0).Round(time.Millisecond))

	// the plan first (no deadline), then the reads as the page makes them
	query, args := usage.ErrorSummaryQueryForTest(usage.GranularityHour, start, end, usage.ErrorSummaryFilter{})
	plan, err := e.db.QueryContext(ctx, `EXPLAIN (ANALYZE, BUFFERS) `+query, args...)
	require.NoError(t, err)
	var lines []string
	for plan.Next() {
		var line string
		require.NoError(t, plan.Scan(&line))
		lines = append(lines, line)
	}
	require.NoError(t, plan.Err())
	require.NoError(t, plan.Close())
	t.Logf("plan by hour:\n%s", strings.Join(lines, "\n"))

	for _, g := range []string{usage.GranularityHour, usage.GranularityDay} {
		t0 = time.Now()
		res, err := e.svc.ErrorSummary(ctx, start, end, g, usage.ErrorSummaryFilter{})
		took := time.Since(t0)
		require.NoError(t, err, g)
		require.True(t, res.Errors.Available)
		require.Less(t, took, usage.DashboardQueryTimeout, g)
		t.Logf("ErrorSummary by %s: %s; total %d, recovered %d, %d reasons", g, took.Round(time.Millisecond), *res.Total, res.Recovered.Total, len(res.Reasons))
	}
}
