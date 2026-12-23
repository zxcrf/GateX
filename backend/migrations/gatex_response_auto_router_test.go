//go:build unit

package migrations

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

// TestResponseAutoRouterMigrationIsIdempotentAndNullable: the auto router
// attribution adds six nullable columns only. It must stay catalog-only: a
// CREATE INDEX inside a transactional migration would hold ShareLock on
// gatex_response_ids while it scans the table and stall every writer.
func TestResponseAutoRouterMigrationIsIdempotentAndNullable(t *testing.T) {
	raw, err := FS.ReadFile("gatex_0042_response_auto_router.sql")
	require.NoError(t, err)
	sql := string(raw)
	ddl := stripSQLComments(sql)

	for _, fragment := range []string{
		"ADD COLUMN IF NOT EXISTS auto_profile TEXT",
		"ADD COLUMN IF NOT EXISTS auto_tier TEXT",
		"ADD COLUMN IF NOT EXISTS auto_reason TEXT",
		"ADD COLUMN IF NOT EXISTS auto_shadow BOOLEAN",
		"ADD COLUMN IF NOT EXISTS auto_suggested_model TEXT",
		"ADD COLUMN IF NOT EXISTS auto_degraded_reason TEXT",
	} {
		require.Contains(t, sql, fragment)
	}
	// Every added column is nullable: no NOT NULL, no DEFAULT, no backfill.
	require.NotContains(t, strings.ToUpper(ddl), "NOT NULL")
	require.NotContains(t, strings.ToUpper(ddl), "DEFAULT")
	require.NotContains(t, strings.ToUpper(ddl), "UPDATE ")
	// Index builds belong in a _notx file (see the test below).
	require.NotContains(t, strings.ToUpper(ddl), "CREATE INDEX")
	require.Contains(t, sql, "SET LOCAL lock_timeout")
}

// TestResponseAutoRouterIndexIsBuiltConcurrently: the partial index on
// auto_profile is created outside a transaction, with CONCURRENTLY, so the
// response writer is never blocked while it is built.
func TestResponseAutoRouterIndexIsBuiltConcurrently(t *testing.T) {
	const name = "gatex_0043_response_ids_auto_profile_index_notx.sql"
	require.True(t, strings.HasSuffix(name, "_notx.sql"), "the runner applies a _notx file outside a transaction")

	raw, err := FS.ReadFile(name)
	require.NoError(t, err)
	sql := string(raw)
	ddl := stripSQLComments(sql)

	require.Contains(t, sql, "DROP INDEX CONCURRENTLY IF EXISTS idx_gatex_response_ids_auto_profile")
	require.Contains(t, sql, "CREATE INDEX CONCURRENTLY IF NOT EXISTS idx_gatex_response_ids_auto_profile")
	require.Contains(t, sql, "ON gatex_response_ids (auto_profile, created_at) WHERE auto_profile IS NOT NULL")
	require.NotContains(t, strings.ToUpper(ddl), "ALTER TABLE")
	require.NotContains(t, strings.ToUpper(ddl), "BEGIN")
}

// stripSQLComments drops whole-line "--" comments so the assertions above only
// look at executable SQL.
func stripSQLComments(sql string) string {
	lines := strings.Split(sql, "\n")
	out := make([]string, 0, len(lines))
	for _, line := range lines {
		if strings.HasPrefix(strings.TrimSpace(line), "--") {
			continue
		}
		out = append(out, line)
	}
	return strings.Join(out, "\n")
}
