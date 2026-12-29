package migrations

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

// The business board's covering index: created_at is the only key column (every
// read is a window over it), and the aggregated columns ride along so the reads
// are Index Only Scans.
func TestBusinessBoardCoverIndexMigration(t *testing.T) {
	content, err := FS.ReadFile("gatex_0049_usage_logs_business_board_cover_index_notx.sql")
	require.NoError(t, err)

	sql := strings.Join(strings.Fields(string(content)), " ")
	require.Contains(t, sql, "DROP INDEX CONCURRENTLY IF EXISTS idx_usage_logs_biz_board_cover")
	require.Contains(t, sql, "CREATE INDEX CONCURRENTLY IF NOT EXISTS idx_usage_logs_biz_board_cover")
	require.Contains(t, sql, "ON usage_logs (created_at)")
	require.Contains(t, sql, "INCLUDE (user_id, api_key_id, model, input_tokens, output_tokens, "+
		"cache_creation_tokens, cache_read_tokens, actual_cost, duration_ms)")
}
