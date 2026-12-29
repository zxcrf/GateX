package migrations

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

// The operations report's covering indexes (#167, #166 plan II): created_at is
// the only key column of the usage_logs index (every read is a window over it),
// and every aggregated column — the experience ones included — rides along so
// the reads are Index Only Scans. The business category is resolved through one
// more cover on gatex_response_ids.
func TestOpsReportCoverIndexMigration(t *testing.T) {
	content, err := FS.ReadFile("gatex_0050_ops_report_cover_indexes_notx.sql")
	require.NoError(t, err)

	sql := strings.Join(strings.Fields(string(content)), " ")
	require.NotContains(t, sql, "BEGIN", "a _notx migration must not open a transaction")
	require.Contains(t, sql, "DROP INDEX CONCURRENTLY IF EXISTS idx_usage_logs_biz_board_cover")
	require.Contains(t, sql, "CREATE INDEX CONCURRENTLY IF NOT EXISTS idx_usage_logs_biz_board_cover")
	require.Contains(t, sql, "ON usage_logs (created_at)")
	require.Contains(t, sql, "INCLUDE (user_id, api_key_id, model, input_tokens, output_tokens, "+
		"cache_creation_tokens, cache_read_tokens, actual_cost, duration_ms, first_token_ms, stream, request_id)")
	require.Contains(t, sql, "DROP INDEX CONCURRENTLY IF EXISTS idx_gatex_response_ids_task_macro")
	require.Contains(t, sql, "CREATE INDEX CONCURRENTLY IF NOT EXISTS idx_gatex_response_ids_task_macro")
	require.Contains(t, sql, "ON gatex_response_ids (request_id) INCLUDE (task_macro)")
}
