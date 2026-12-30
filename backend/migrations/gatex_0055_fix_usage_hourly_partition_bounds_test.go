package migrations

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

// gatex_0055 self-heals the hourly partitions gatex_0054 laid out in the
// session time zone (#190). The checks below pin the two properties that make
// it safe inside the default transaction of the migration runner: the
// detection never depends on the session zone, and the no-offset path takes no
// lock while the repair stashes rows before dropping and recreating partitions.
func TestFixUsageHourlyPartitionBoundsMigration(t *testing.T) {
	content, err := FS.ReadFile("gatex_0055_fix_usage_hourly_partition_bounds.sql")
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

	// Scans the hourly partitions by name and by their stored bounds.
	require.Contains(t, sql, "FROM pg_inherits i")
	require.Contains(t, sql, "'gatex_usage_hourly'::regclass")
	require.Contains(t, sql, "'^gatex_usage_hourly_p([0-9]{6})$'")
	require.Contains(t, sql, "pg_get_expr(c.relpartbound, c.oid)")
	// The bound subtraction is an absolute instant: the literal carries its own
	// offset and the expected edge is built in UTC, so no session zone leaks in.
	require.Contains(t, sql, "bounds[1]::timestamptz = expected_lo")
	require.Contains(t, sql, "make_timestamptz(")
	require.Contains(t, sql, "'UTC')")
	// The upper edge adds one calendar month on a plain timestamp and only then
	// returns to UTC: timestamptz + interval would resolve the month in the
	// session zone and be days off in a DST zone (#190 rework).
	require.Contains(t, sql, "(expected_lo AT TIME ZONE 'UTC' + interval '1 month') AT TIME ZONE 'UTC'")
	require.NotContains(t, executable, "expected_lo + interval '1 month'")

	// The no-op path returns before anything locks or writes.
	noOp := strings.Index(executable, "IF offset_count = 0 THEN RETURN;")
	lock := strings.Index(executable, "LOCK TABLE gatex_usage_hourly IN ACCESS EXCLUSIVE MODE;")
	require.NotEqual(t, -1, noOp, "an offset-free database must RETURN")
	require.NotEqual(t, -1, lock)
	require.Less(t, noOp, lock, "the lock happens only when a shifted partition was found")
	require.Contains(t, executable, "SET LOCAL lock_timeout = '5s';")

	// Rows are stashed, then every shifted partition is dropped before any is
	// recreated (one-at-a-time recreation would overlap a shifted neighbour).
	require.Contains(t, sql, "CREATE TEMP TABLE _gatex_0055_hourly_stash (LIKE gatex_usage_hourly) ON COMMIT DROP;")
	require.Contains(t, sql, "CREATE TEMP TABLE _gatex_0055_offset_partitions")
	require.Contains(t, sql, "INSERT INTO _gatex_0055_hourly_stash SELECT * FROM %I")
	drop := strings.Index(executable, "DROP TABLE %I")
	recreate := strings.Index(executable, "CREATE TABLE IF NOT EXISTS %I PARTITION OF gatex_usage_hourly")
	require.NotEqual(t, -1, drop)
	require.NotEqual(t, -1, recreate)
	require.Less(t, drop, recreate, "all shifted partitions are dropped before the rebuild")

	// The rebuild covers the shifted months and the UTC months their rows
	// actually fall into (a +08 / negative-offset boundary crosses a month).
	require.Contains(t, sql, "CREATE TEMP TABLE _gatex_0055_target_months")
	require.Contains(t, sql, "INSERT INTO _gatex_0055_target_months SELECT part_month FROM _gatex_0055_offset_partitions")
	require.Contains(t, sql, "(date_trunc('month', bucket_hour AT TIME ZONE 'UTC'))::date")
	require.Contains(t, sql, "ON CONFLICT DO NOTHING")

	// Every rebuilt month gets explicit UTC bounds and the anti-bloat setting.
	require.Contains(t, sql, "' 00:00:00+00'")
	require.Contains(t, sql, "to_char(target_month, 'YYYY-MM-DD')")
	require.Contains(t, sql, "CREATE TABLE IF NOT EXISTS %I PARTITION OF gatex_usage_hourly FOR VALUES FROM (%L) TO (%L)")
	require.Contains(t, sql, "autovacuum_vacuum_scale_factor = 0.02")

	// Restore through the parent and fail the whole migration when a row went
	// missing instead of committing a partial repair.
	require.Contains(t, sql, "INSERT INTO gatex_usage_hourly SELECT * FROM _gatex_0055_hourly_stash")
	require.Contains(t, sql, "GET DIAGNOSTICS restored_count = ROW_COUNT")
	require.Contains(t, sql, "IF restored_count <> stash_count THEN")
	require.Contains(t, sql, "RAISE EXCEPTION")

	// The session zone is never set, and the migration stays transactional: no
	// CONCURRENTLY, no VACUUM (autovacuum is a storage parameter, not a command).
	require.NotContains(t, strings.ToUpper(executable), "SET LOCAL TIMEZONE")
	require.NotContains(t, strings.ToUpper(executable), "SET TIMEZONE")
	require.NotContains(t, executable, "timezone =")
	require.NotContains(t, executable, "CONCURRENTLY")
	require.NotContains(t, strings.ReplaceAll(strings.ToUpper(executable), "AUTOVACUUM_VACUUM", ""), "VACUUM")
}
