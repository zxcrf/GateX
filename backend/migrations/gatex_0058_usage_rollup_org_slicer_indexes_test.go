package migrations

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

// The organisation and identity slicer indexes of the operations report (#201):
// a (value, bucket) index per identity column on both fact tables, so a
// `user_id = ANY(...)` / `api_key_id = ANY(...)` over a window range stays inside
// the window's partitions. They are transactional (CONCURRENTLY is refused on a
// partitioned table) and inherited by every later partition.
func TestUsageRollupOrgSlicerIndexesMigration(t *testing.T) {
	content, err := FS.ReadFile("gatex_0058_usage_rollup_org_slicer_indexes.sql")
	require.NoError(t, err)

	// The header states why it is not a *_notx file; no statement may use the
	// non-blocking form, which a partitioned table refuses.
	sql := strings.Join(strings.Fields(string(content)), " ")
	require.NotContains(t, sql, "CONCURRENTLY")
	for _, name := range []string{
		"idx_gatex_usage_daily_user_bucket",
		"idx_gatex_usage_daily_key_bucket",
		"idx_gatex_usage_hourly_user_hour",
		"idx_gatex_usage_hourly_key_hour",
	} {
		require.Contains(t, sql, "CREATE INDEX IF NOT EXISTS "+name)
	}
	require.Contains(t, sql, "ON gatex_usage_daily (user_id, bucket_day)")
	require.Contains(t, sql, "ON gatex_usage_daily (api_key_id, bucket_day)")
	require.Contains(t, sql, "ON gatex_usage_hourly (user_id, bucket_hour)")
	require.Contains(t, sql, "ON gatex_usage_hourly (api_key_id, bucket_hour)")
	require.Contains(t, sql, "SET LOCAL lock_timeout = '5s'")
}
