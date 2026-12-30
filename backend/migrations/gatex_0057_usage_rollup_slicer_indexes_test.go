package migrations

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

// The slicer indexes of the operations report (#200): a (value, bucket) index
// per slicer column on both fact tables, so a `model = ANY(...)` /
// `task_macro = ANY(...)` over a window range stays inside the window's
// partitions. They are transactional (CONCURRENTLY is refused on a partitioned
// table) and inherited by every later partition.
func TestUsageRollupSlicerIndexesMigration(t *testing.T) {
	content, err := FS.ReadFile("gatex_0057_usage_rollup_slicer_indexes.sql")
	require.NoError(t, err)

	// The header states why it is not a *_notx file; no statement may use the
	// non-blocking form, which a partitioned table refuses.
	sql := strings.Join(strings.Fields(string(content)), " ")
	require.NotContains(t, sql, "CONCURRENTLY")
	for _, name := range []string{
		"idx_gatex_usage_daily_model_bucket",
		"idx_gatex_usage_daily_task_bucket",
		"idx_gatex_usage_hourly_model_hour",
		"idx_gatex_usage_hourly_task_hour",
	} {
		require.Contains(t, sql, "CREATE INDEX IF NOT EXISTS "+name)
	}
	require.Contains(t, sql, "ON gatex_usage_daily (model, bucket_day)")
	require.Contains(t, sql, "ON gatex_usage_daily (task_macro, bucket_day)")
	require.Contains(t, sql, "ON gatex_usage_hourly (model, bucket_hour)")
	require.Contains(t, sql, "ON gatex_usage_hourly (task_macro, bucket_hour)")
	require.Contains(t, sql, "SET LOCAL lock_timeout = '5s'")
}
