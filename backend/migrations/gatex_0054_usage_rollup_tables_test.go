package migrations

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

// The two-layer usage rollup (#179): additive atomic columns, monthly
// declarative partitions, a narrow bucket index instead of the wide covering
// one, zero-traffic coverage watermarks and the single-row bootstrap claim.
func TestUsageRollupTablesMigration(t *testing.T) {
	content, err := FS.ReadFile("gatex_0054_usage_rollup_tables.sql")
	require.NoError(t, err)

	sql := strings.Join(strings.Fields(string(content)), " ")
	// The executable statements only: the NotContains checks below must not be
	// satisfied (or tripped) by a comment.
	var ddl []string
	for _, line := range strings.Split(string(content), "\n") {
		if strings.HasPrefix(strings.TrimSpace(line), "--") {
			continue
		}
		ddl = append(ddl, line)
	}
	executable := strings.Join(strings.Fields(strings.Join(ddl, "\n")), " ")

	// Both fact tables are the same grain plus the 16 additive columns.
	for _, table := range []string{"gatex_usage_hourly", "gatex_usage_daily"} {
		require.Contains(t, sql, "CREATE TABLE IF NOT EXISTS "+table)
	}
	require.Contains(t, sql, "PARTITION BY RANGE (bucket_hour)")
	require.Contains(t, sql, "PARTITION BY RANGE (bucket_day)")
	require.Contains(t, sql, "PRIMARY KEY (bucket_hour, user_id, api_key_id, model, task_macro)")
	require.Contains(t, sql, "PRIMARY KEY (bucket_day, user_id, api_key_id, model, task_macro)")
	require.Contains(t, sql, "api_key_id BIGINT NOT NULL DEFAULT 0")
	require.Contains(t, sql, "model TEXT NOT NULL DEFAULT ''")
	require.Contains(t, sql, "task_macro TEXT NOT NULL DEFAULT 'unlabelled'")
	for _, col := range []string{
		"requests BIGINT NOT NULL DEFAULT 0",
		"input_tokens BIGINT NOT NULL DEFAULT 0",
		"cache_creation_tokens BIGINT NOT NULL DEFAULT 0",
		"cache_read_tokens BIGINT NOT NULL DEFAULT 0",
		"output_tokens BIGINT NOT NULL DEFAULT 0",
		"actual_cost NUMERIC(20, 10) NOT NULL DEFAULT 0",
		"total_cost NUMERIC(20, 10) NOT NULL DEFAULT 0",
		"account_cost NUMERIC(20, 10) NOT NULL DEFAULT 0",
		"usage_requests BIGINT NOT NULL DEFAULT 0",
		"decode_tokens BIGINT NOT NULL DEFAULT 0",
		"decode_ms BIGINT NOT NULL DEFAULT 0",
		"ttft_sum_ms DOUBLE PRECISION NOT NULL DEFAULT 0",
		"ttft_samples BIGINT NOT NULL DEFAULT 0",
		"ttft_censored BIGINT NOT NULL DEFAULT 0",
		"duration_sum_ms BIGINT NOT NULL DEFAULT 0",
		"duration_samples BIGINT NOT NULL DEFAULT 0",
	} {
		require.Equalf(t, 2, strings.Count(sql, " "+col), "both fact tables carry %q", col)
	}

	// A narrow bucket index only: no wide INCLUDE covering index.
	require.Contains(t, sql, "CREATE INDEX IF NOT EXISTS idx_gatex_usage_hourly_bucket_hour ON gatex_usage_hourly (bucket_hour)")
	require.Contains(t, sql, "CREATE INDEX IF NOT EXISTS idx_gatex_usage_daily_bucket_day ON gatex_usage_daily (bucket_day)")
	require.NotContains(t, executable, "INCLUDE (")
	require.NotContains(t, executable, "TRUNCATE")

	// Coverage watermarks and the one-shot bootstrap claim.
	require.Contains(t, sql, "CREATE TABLE IF NOT EXISTS gatex_usage_rollup_coverage")
	require.Contains(t, sql, "PRIMARY KEY (granularity, bucket_start)")
	require.Contains(t, sql, "granularity IN ('hour', 'day')")
	require.Contains(t, sql, "CREATE TABLE IF NOT EXISTS gatex_usage_rollup_bootstrap")
	require.Contains(t, sql, "CHECK (id = 1)")

	// Anti-bloat storage parameter, pre-created months, and no CONCURRENTLY
	// (a transaction-wrapped migration cannot run it).
	require.Contains(t, sql, "autovacuum_vacuum_scale_factor = 0.02")
	require.Contains(t, sql, "PARTITION OF gatex_usage_hourly")
	require.Contains(t, sql, "PARTITION OF gatex_usage_daily")
	require.NotContains(t, executable, "CONCURRENTLY")
	// Deliberately no dept/team_id: SCD Type 1 is read from the membership.
	require.NotContains(t, executable, "dept")
	require.NotContains(t, executable, "team_id")
}
