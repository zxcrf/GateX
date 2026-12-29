//go:build integration

package usage_test

import (
	"context"
	"database/sql"
	"fmt"
	"os"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/lib/pq"
	"github.com/stretchr/testify/require"

	"github.com/Wei-Shaw/sub2api/internal/gatex/domain"
	"github.com/Wei-Shaw/sub2api/internal/gatex/usage"
)

// TestMeasureBusinessBoard times the board's reads over a realistic intranet
// workload (default 300k usage_logs rows, 100 days, 400 members with a
// 120-member department, 450 keys, 6 models, ANALYZE + work_mem=4MB) for both
// platform and large-team views at 30 and 93 days, plus 5-way concurrency.
// Set GATEX_MEASURE=1 to run; GATEX_MEASURE_ROWS overrides the row count.
func TestMeasureBusinessBoard(t *testing.T) {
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
	// Four departments modeled after the intranet profile: one 120-member
	// department (plus child teams) and three smaller ones totaling 400 users.
	alpha := e.team(root.ID, "alpha")
	alphaChild := e.team(alpha.ID, "alpha-child")
	beta := e.team(root.ID, "beta")
	gamma := e.team(root.ID, "gamma")
	delta := e.team(root.ID, "delta")

	const totalMembers = 400
	const totalKeys = 450
	type seededKey struct {
		uid int64
		kid int64
	}
	natives := make([]int64, 0, totalMembers)
	alphaNatives := make([]int64, 0, 120)
	teamPlan := func(i int) *domain.Team {
		switch {
		case i < 80:
			return alpha
		case i < 120:
			return alphaChild
		case i < 220:
			return beta
		case i < 320:
			return gamma
		default:
			return delta
		}
	}
	for i := 0; i < totalMembers; i++ {
		tm := teamPlan(i)
		m := e.first(tm.ID, fmt.Sprintf("measure%d@x.co", i))
		natives = append(natives, m.NativeUserID)
		if i < 120 {
			alphaNatives = append(alphaNatives, m.NativeUserID)
		}
	}
	// Seed 450 keys (400 one-per-user + 50 extra keys on the first 50 users).
	keyUsers := make([]int64, 0, totalKeys)
	keyUsers = append(keyUsers, natives...)
	keyUsers = append(keyUsers, natives[:totalKeys-totalMembers]...)
	_, err := e.db.Exec(`INSERT INTO api_keys (user_id, key, name)
SELECT uid, 'sk-measure-'||ord, 'k-'||ord
FROM unnest($1::bigint[]) WITH ORDINALITY AS u(uid, ord)`, pq.Array(keyUsers))
	require.NoError(t, err)

	keyRows, err := e.db.Query(`SELECT user_id, id FROM api_keys WHERE key LIKE 'sk-measure-%' ORDER BY id`)
	require.NoError(t, err)
	keys := make([]seededKey, 0, totalKeys)
	for keyRows.Next() {
		var sk seededKey
		require.NoError(t, keyRows.Scan(&sk.uid, &sk.kid))
		keys = append(keys, sk)
	}
	require.NoError(t, keyRows.Close())
	require.Len(t, keys, totalKeys)

	now := time.Now().UTC().Truncate(time.Minute)
	start := now.AddDate(0, 0, -100)
	t0 := time.Now()
	_, err = e.db.Exec(`
INSERT INTO usage_logs (user_id, api_key_id, account_id, model, input_tokens, output_tokens, cache_creation_tokens, cache_read_tokens,
  actual_cost, total_cost, duration_ms, created_at)
SELECT k.user_id, k.id, $3, (ARRAY['model-a','model-b','model-c','model-d','model-e','model-f'])[1 + (g % 6)],
  1000 + g % 500, 200 + g % 50, 100 + g % 20, 5000 + g % 1000, 0.01, 0.01, 1200 + g % 3000,
  $1::timestamptz + ((g * $2::double precision) * interval '1 second')
FROM generate_series(1, $4::int) g
JOIN (SELECT id, user_id, row_number() OVER (ORDER BY id) AS rn FROM api_keys WHERE key LIKE 'sk-measure-%') k
  ON k.rn = 1 + (g % $5::int)`, start, now.Sub(start).Seconds()/float64(rows), e.acct, rows, totalKeys)
	require.NoError(t, err)

	// Match typical conservative production defaults and populate planner stats.
	var dbName string
	require.NoError(t, e.db.QueryRow(`SELECT current_database()`).Scan(&dbName))
	_, err = e.db.Exec(fmt.Sprintf(`ALTER DATABASE %s SET work_mem = '4MB'`, pq.QuoteIdentifier(dbName)))
	require.NoError(t, err)
	// VACUUM (FREEZE), not only ANALYZE: it fills the visibility map the covering
	// index reads through, without which no page is all-visible and an Index Only
	// Scan would fetch the heap on every row. A second pass clears the pages the
	// first one scanned after writing them.
	_, err = e.db.Exec(`VACUUM (FREEZE, ANALYZE) usage_logs`)
	require.NoError(t, err)
	_, err = e.db.Exec(`VACUUM (FREEZE, ANALYZE) usage_logs`)
	require.NoError(t, err)
	var heapBytes, indexBytes int64
	require.NoError(t, e.db.QueryRow(`SELECT pg_relation_size('usage_logs'),
  pg_relation_size('idx_usage_logs_biz_board_cover')`).Scan(&heapBytes, &indexBytes))
	t.Logf("seeded %d usage rows (%d members, %d in alpha subtree, %d keys, 6 models, work_mem=4MB) in %s",
		rows, totalMembers, len(alphaNatives), totalKeys, time.Since(t0).Round(time.Millisecond))
	t.Logf("usage_logs heap %.1fMB, cover index %.1fMB", float64(heapBytes)/1e6, float64(indexBytes)/1e6)

	loc := time.UTC
	scopes := []struct {
		name string
		sc   usage.BusinessScope
	}{
		{"platform", usage.BusinessScope{Platform: true}},
		{"team120", usage.BusinessScope{ActorScopePath: alpha.Path, TeamID: alpha.ID, Subtree: true}},
	}
	for _, s := range scopes {
		for _, days := range []int{30, 93} {
			wStart := now.AddDate(0, 0, -days)
			w := usage.BusinessWindow{
				Period: usage.PivotPeriodCustom, Start: wStart, End: now, EffectiveEnd: now,
				PrevStart: wStart.AddDate(0, 0, -days), PrevEnd: wStart, PrevEffectiveEnd: wStart,
				ElapsedDays: days, Loc: loc,
			}
			for name, call := range map[string]func() error{
				"summary":  func() error { _, err := e.svc.BusinessSummary(ctx, s.sc, w); return err },
				"activity": func() error { _, err := e.svc.BusinessActivity(ctx, s.sc, w); return err },
				"pivot-dept": func() error {
					_, err := e.svc.BusinessPivotSnapshot(ctx, s.sc, w, usage.BusinessPivotQuery{Dims: []string{"dept", "user"}})
					return err
				},
				"pivot-model": func() error {
					_, err := e.svc.BusinessPivotSnapshot(ctx, s.sc, w, usage.BusinessPivotQuery{Dims: []string{"model", "user"}})
					return err
				},
				"pivot-day": func() error {
					_, err := e.svc.BusinessPivotSnapshot(ctx, s.sc, w, usage.BusinessPivotQuery{Dims: []string{"day", "model"}})
					return err
				},
				"pivot-task-category": func() error {
					_, err := e.svc.BusinessPivotSnapshot(ctx, s.sc, w, usage.BusinessPivotQuery{Dims: []string{"task_category", "user"}})
					return err
				},
			} {
				began := time.Now()
				require.NoError(t, call(), "%s %dd %s", s.name, days, name)
				spent := time.Since(began)
				t.Logf("%-8s %2dd %-8s %s", s.name, days, name, spent.Round(time.Millisecond))
				require.Less(t, spent, usage.DashboardQueryTimeout, "%s %dd %s", s.name, days, name)
			}
		}
	}

	// 5-way concurrent check for 93d platform and 120-member team views.
	for _, s := range scopes {
		wStart := now.AddDate(0, 0, -93)
		w := usage.BusinessWindow{
			Period: usage.PivotPeriodCustom, Start: wStart, End: now, EffectiveEnd: now,
			PrevStart: wStart.AddDate(0, 0, -93), PrevEnd: wStart, PrevEffectiveEnd: wStart,
			ElapsedDays: 93, Loc: loc,
		}
		for name, call := range map[string]func() error{
			"summary":  func() error { _, err := e.svc.BusinessSummary(ctx, s.sc, w); return err },
			"activity": func() error { _, err := e.svc.BusinessActivity(ctx, s.sc, w); return err },
		} {
			const workers = 5
			errs := make([]error, workers)
			began := time.Now()
			var wg sync.WaitGroup
			for i := 0; i < workers; i++ {
				wg.Add(1)
				go func(idx int) {
					defer wg.Done()
					errs[idx] = call()
				}(i)
			}
			wg.Wait()
			spent := time.Since(began)
			for _, e := range errs {
				require.NoError(t, e, "concurrent %s 93d %s", s.name, name)
			}
			t.Logf("conc5 %-8s 93d %-8s %s", s.name, name, spent.Round(time.Millisecond))
		}
	}

	// Log EXPLAIN (ANALYZE, BUFFERS) summaries under work_mem=4MB (93d), the
	// query shape each read uses and the per-row natural-day subtraction of the
	// 124-bit masks.
	if os.Getenv("GATEX_MEASURE_EXPLAIN") != "0" {
		wStart := now.AddDate(0, 0, -93)
		const (
			tokenSum = `COALESCE(SUM(ul.input_tokens + ul.output_tokens + ul.cache_creation_tokens + ul.cache_read_tokens), 0)`
			// The report's shared latency expressions (dashboard.go, #166).
			censoredTTFTSQL  = `CASE WHEN ul.first_token_ms > 0 THEN ul.first_token_ms::float8 WHEN ul.stream AND ul.duration_ms > 0 THEN ul.duration_ms::float8 END`
			censoredRowSQL   = `(ul.stream AND COALESCE(ul.first_token_ms, 0) <= 0 AND COALESCE(ul.duration_ms, 0) > 0)`
			latencySampleSQL = `ul.stream AND ul.first_token_ms > 0 AND ul.output_tokens >= 10 AND ul.duration_ms > ul.first_token_ms`
			tokenOf          = `(ul.input_tokens + ul.output_tokens + ul.cache_creation_tokens + ul.cache_read_tokens)`
			costSum          = `COALESCE(SUM(ul.actual_cost) FILTER (WHERE ul.actual_cost > 0), 0)`
			dayDiff          = `((ul.created_at AT TIME ZONE $3)::date - $4::date)`
			mask0            = `COALESCE(BIT_OR(1::bigint << ` + dayDiff + `) FILTER (WHERE ` + dayDiff + ` >= 0 AND ` + dayDiff + ` < 62), 0)`
			mask1            = `COALESCE(BIT_OR(1::bigint << (` + dayDiff + ` - 62)) FILTER (WHERE ` + dayDiff + ` >= 62 AND ` + dayDiff + ` < 124), 0)`
		)
		startDate := wStart.UTC().Format("2006-01-02")
		run := func(label, settings, q string, args ...any) {
			tx, err := e.db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
			require.NoError(t, err)
			defer func() { _ = tx.Rollback() }()
			_, err = tx.ExecContext(ctx, `SET LOCAL work_mem = '4MB'`)
			require.NoError(t, err)
			if settings != "" {
				for _, s := range strings.Split(settings, ",") {
					if _, err = tx.ExecContext(ctx, "SET LOCAL "+strings.TrimSpace(s)); err != nil {
						require.NoError(t, err)
					}
				}
			}
			erows, err := tx.QueryContext(ctx, "EXPLAIN (ANALYZE, BUFFERS) "+q, args...)
			require.NoError(t, err, label)
			defer func() { _ = erows.Close() }()
			var b strings.Builder
			for erows.Next() {
				var line string
				require.NoError(t, erows.Scan(&line))
				b.WriteString("  ")
				b.WriteString(line)
				b.WriteByte('\n')
			}
			require.NoError(t, erows.Err())
			t.Logf("EXPLAIN %s:\n%s", label, b.String())
		}
		explain := func(label, q string, args ...any) { run(label, "", q, args...) }
		platformActivityUsers := `SELECT ul.user_id, ` + mask0 + `, ` + mask1 + `
FROM usage_logs ul WHERE ul.created_at >= $1 AND ul.created_at < $2
GROUP BY ul.user_id`
		explain("platform-summary-93d", `SELECT GROUPING(ul.model, ul.user_id, ul.api_key_id), ul.model, ul.user_id, ul.api_key_id, COUNT(*),
  COALESCE(SUM(ul.input_tokens), 0), COALESCE(SUM(ul.cache_creation_tokens), 0), COALESCE(SUM(ul.cache_read_tokens), 0), COALESCE(SUM(ul.output_tokens), 0),
  `+costSum+`, COALESCE(SUM(ul.duration_ms::bigint) FILTER (WHERE ul.duration_ms > 0), 0), COUNT(*) FILTER (WHERE ul.duration_ms > 0),
  COUNT(*) FILTER (WHERE `+tokenOf+` BETWEEN 1 AND 2000), COUNT(*) FILTER (WHERE `+tokenOf+` BETWEEN 2001 AND 10000),
  COUNT(*) FILTER (WHERE `+tokenOf+` BETWEEN 10001 AND 50000), COUNT(*) FILTER (WHERE `+tokenOf+` > 50000), COUNT(*) FILTER (WHERE `+tokenOf+` = 0)
FROM usage_logs ul WHERE ul.created_at >= $1 AND ul.created_at < $2
GROUP BY GROUPING SETS ((ul.model), (ul.user_id), (ul.api_key_id))`, wStart, now)
		explain("platform-activity-buckets-93d", `SELECT date_trunc('hour', ul.created_at AT TIME ZONE $3), COUNT(*), `+tokenSum+`, `+costSum+`
FROM usage_logs ul WHERE ul.created_at >= $1 AND ul.created_at < $2
GROUP BY 1`, wStart, now, "UTC")
		explain("platform-activity-users-93d", platformActivityUsers, wStart, now, "UTC", startDate)
		explain("team120-activity-buckets-93d", `SELECT date_trunc('hour', ul.created_at AT TIME ZONE $3), COUNT(*), `+tokenSum+`, `+costSum+`
FROM usage_logs ul WHERE ul.created_at >= $1 AND ul.created_at < $2 AND ul.user_id = ANY($4::bigint[])
GROUP BY 1`, wStart, now, "UTC", pq.Array(alphaNatives))
		explain("team120-activity-users-93d", `SELECT ul.user_id, `+mask0+`, `+mask1+`
FROM usage_logs ul WHERE ul.created_at >= $1 AND ul.created_at < $2 AND ul.user_id = ANY($5::bigint[])
GROUP BY ul.user_id`, wStart, now, "UTC", startDate, pq.Array(alphaNatives))
		// The tree pivot (#152): one level's GROUP BY (target dimension, user),
		// the shape the handler reads. The dept level groups by user alone.
		pivotSums := `COUNT(*),
  COALESCE(SUM(ul.input_tokens), 0), COALESCE(SUM(ul.cache_creation_tokens), 0),
  COALESCE(SUM(ul.cache_read_tokens), 0), COALESCE(SUM(ul.output_tokens), 0), ` + costSum + `,
  COUNT(*) FILTER (WHERE ` + tokenOf + ` > 0),
  COALESCE(SUM(ul.output_tokens) FILTER (WHERE ` + latencySampleSQL + `), 0),
  COALESCE(SUM((ul.duration_ms - ul.first_token_ms)::bigint) FILTER (WHERE ` + latencySampleSQL + `), 0),
  COALESCE(SUM(` + censoredTTFTSQL + `), 0), COUNT(` + censoredTTFTSQL + `),
  COUNT(*) FILTER (WHERE ` + censoredRowSQL + `)`
		taskJoin := ` LEFT JOIN gatex_response_ids x ON x.request_id = ul.request_id`
		explain("platform-pivot-dept-93d", `SELECT '0', ul.user_id, `+pivotSums+`
FROM usage_logs ul WHERE ul.created_at >= $1 AND ul.created_at < $2
GROUP BY 1, 2`, wStart, now)
		explain("platform-pivot-model-93d", `SELECT COALESCE(ul.model, ''), ul.user_id, `+pivotSums+`
FROM usage_logs ul WHERE ul.created_at >= $1 AND ul.created_at < $2
GROUP BY 1, 2`, wStart, now)
		explain("platform-pivot-day-sums-93d", `SELECT ((ul.created_at AT TIME ZONE $3)::date)::text, `+pivotSums+`
FROM usage_logs ul WHERE ul.created_at >= $1 AND ul.created_at < $2
GROUP BY 1`, wStart, now, "UTC")
		explain("platform-pivot-day-users-93d", `SELECT ((ul.created_at AT TIME ZONE $3)::date)::text, ul.user_id
FROM usage_logs ul WHERE ul.created_at >= $1 AND ul.created_at < $2
GROUP BY 1, 2`, wStart, now, "UTC")
		explain("team120-pivot-model-93d", `SELECT COALESCE(ul.model, ''), ul.user_id, `+pivotSums+`
FROM usage_logs ul WHERE ul.created_at >= $1 AND ul.created_at < $2 AND ul.user_id = ANY($3::bigint[])
GROUP BY 1, 2`, wStart, now, pq.Array(alphaNatives))

		// The operations report (#167): the summary's plain aggregate with the
		// censored TTFT P50/P90, its GROUPING SETS pass over accounts and keys, the
		// activity's day-level percentile, and the task category's left join. The
		// pivot keeps AVG(censoredTTFT) and the token-weighted rate (#166), so it
		// stays one HashAggregate.
		explain("platform-summary-93d", `SELECT `+pivotSums+`,
  percentile_cont(0.50) WITHIN GROUP (ORDER BY `+censoredTTFTSQL+`) FILTER (WHERE (`+censoredTTFTSQL+`) IS NOT NULL),
  percentile_cont(0.90) WITHIN GROUP (ORDER BY `+censoredTTFTSQL+`) FILTER (WHERE (`+censoredTTFTSQL+`) IS NOT NULL),
  AVG(`+censoredTTFTSQL+`) FILTER (WHERE (`+censoredTTFTSQL+`) IS NOT NULL)
FROM usage_logs ul WHERE ul.created_at >= $1 AND ul.created_at < $2`, wStart, now)
		explain("platform-summary-groups-93d", `SELECT GROUPING(ul.user_id), ul.user_id, COALESCE(ul.api_key_id, 0)
FROM usage_logs ul WHERE ul.created_at >= $1 AND ul.created_at < $2
GROUP BY GROUPING SETS ((ul.user_id), (ul.api_key_id))`, wStart, now)
		explain("platform-activity-experience-93d", `SELECT ((ul.created_at AT TIME ZONE $3)::date)::text,
  percentile_cont(0.50) WITHIN GROUP (ORDER BY `+censoredTTFTSQL+`) FILTER (WHERE (`+censoredTTFTSQL+`) IS NOT NULL),
  COUNT(`+censoredTTFTSQL+`),
  COALESCE(SUM(ul.output_tokens) FILTER (WHERE `+latencySampleSQL+`), 0),
  COALESCE(SUM((ul.duration_ms - ul.first_token_ms)::bigint) FILTER (WHERE `+latencySampleSQL+`), 0)
FROM usage_logs ul WHERE ul.created_at >= $1 AND ul.created_at < $2
GROUP BY 1`, wStart, now, "UTC")
		explain("platform-pivot-task-category-93d", `SELECT COALESCE(x.task_macro, 'unlabelled'), ul.user_id, `+pivotSums+`
FROM usage_logs ul`+taskJoin+`
WHERE ul.created_at >= $1 AND ul.created_at < $2
GROUP BY 1, 2`, wStart, now)
		explain("platform-pivot-day-sums-experience-93d", `SELECT ((ul.created_at AT TIME ZONE $3)::date)::text, `+pivotSums+`
FROM usage_logs ul WHERE ul.created_at >= $1 AND ul.created_at < $2
GROUP BY 1`, wStart, now, "UTC")
	}
}
