package migrations

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

// stripLineComments removes the "--" comments, so a negative assertion is about
// the SQL and not about the prose that explains it.
func stripLineComments(s string) string {
	var b strings.Builder
	for _, line := range strings.Split(s, "\n") {
		if i := strings.Index(line, "--"); i >= 0 {
			line = line[:i]
		}
		b.WriteString(line)
		b.WriteString("\n")
	}
	return b.String()
}

// TestGuardAuditDedupIndexMigration pins the shape of gatex_0021: the old unique
// index is dropped, the two read-side indexes are created, and nothing the
// *_notx.sql runner refuses appears in the file.
//
// The drop is not cosmetic. The old index is UNIQUE on (dedup_key,
// dedup_bucket), and the write path is a plain INSERT now, so a surviving unique
// index turns the second row with the same dedup_key into a rejected insert — a
// total write outage on the compliance path, not a slow query.
func TestGuardAuditDedupIndexMigration(t *testing.T) {
	content, err := FS.ReadFile("gatex_0021_guard_audit_dedup_idx_notx.sql")
	require.NoError(t, err)

	raw := string(content)
	sql := strings.Join(strings.Fields(raw), " ")

	require.Contains(t, sql, "DROP INDEX CONCURRENTLY IF EXISTS uq_gatex_guard_events_dedup")

	// The two replacements are read-side only, so neither is unique.
	require.Contains(t, sql, "CREATE INDEX CONCURRENTLY IF NOT EXISTS idx_gatex_guard_events_dedup_created")
	require.Contains(t, sql, "ON gatex_guard_events (created_at DESC, dedup_key) WHERE dedup_key <> ''")
	require.Contains(t, sql, "CREATE INDEX CONCURRENTLY IF NOT EXISTS idx_gatex_guard_events_dedup_key")
	require.Contains(t, sql, "ON gatex_guard_events (dedup_key, created_at DESC) WHERE dedup_key <> ''")
	require.Equal(t, 2, strings.Count(sql, "CREATE INDEX"), "two indexes, and nothing else that creates one")
	require.NotContains(t, strings.ToUpper(stripLineComments(raw)), "UNIQUE",
		"the replacements are read-side only, so neither is unique")

	// The runner splits a *_notx.sql file on the statement terminator before it
	// strips comments, so a comment carrying one would be executed as a
	// statement of its own.
	require.Equal(t, 3, strings.Count(raw, ";"), "exactly three statements")
	for _, line := range strings.Split(raw, "\n") {
		if i := strings.Index(line, "--"); i >= 0 {
			require.NotContains(t, line[i:], ";", "a comment must not carry the statement terminator")
		}
	}

	// The runner refuses transaction control and any non-CONCURRENTLY statement
	// in this file, and it checks the upper-cased text, so the prose counts too.
	upper := strings.ToUpper(raw)
	for _, banned := range []string{"BEGIN", "COMMIT", "ROLLBACK", "SET LOCAL", "DO $$"} {
		require.NotContains(t, upper, banned)
	}
}
