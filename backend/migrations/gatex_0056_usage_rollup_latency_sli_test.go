package migrations

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

// gatex_0056 adds the two additive latency-bucket counters the operations
// report's fast/slow rates divide by ttft_samples (#199). The checks below pin
// what makes the migration safe on a live partitioned table: one ALTER per
// parent (PostgreSQL recurses to every existing leaf and every later partition
// inherits the columns), IF NOT EXISTS for a rerun, a NOT NULL default so no
// existing row group has to be rewritten, and the counters documented.
func TestUsageRollupLatencySLIMigration(t *testing.T) {
	content, err := FS.ReadFile("gatex_0056_usage_rollup_latency_sli.sql")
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

	for _, table := range []string{"gatex_usage_hourly", "gatex_usage_daily"} {
		require.Contains(t, executable, "ALTER TABLE "+table)
	}
	for _, col := range []string{"ttft_le_1000_count", "ttft_gt_3000_count"} {
		require.Equalf(t, 2, strings.Count(executable, "ADD COLUMN IF NOT EXISTS "+col+" BIGINT NOT NULL DEFAULT 0"),
			"both fact tables carry %q", col)
		require.Contains(t, sql, "COMMENT ON COLUMN gatex_usage_hourly."+col)
		require.Contains(t, sql, "COMMENT ON COLUMN gatex_usage_daily."+col)
	}
	// A partitioned parent carries no storage: the columns are added once per
	// parent and the leaves inherit them, so no leaf is named here.
	require.NotContains(t, executable, "_p20", "no leaf partition is altered by hand")
	// No data rewrite of a released table: a plain additive DDL only.
	for _, forbidden := range []string{"UPDATE ", "DELETE ", "TRUNCATE", "DROP "} {
		require.NotContains(t, executable, forbidden)
	}
	require.Contains(t, executable, "SET LOCAL lock_timeout = '5s';")
}
