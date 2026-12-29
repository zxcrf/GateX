package migrations

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

// The closed-window and attempt-budget columns are additive and defaulted, so
// every existing row keeps behaving exactly as before (docs/gatex/design/
// job-queue.md §3.2, §5.1).
func TestJobSchedulesWindowModeMigration(t *testing.T) {
	content, err := FS.ReadFile("gatex_0053_job_schedules_window_mode.sql")
	require.NoError(t, err)

	sql := strings.Join(strings.Fields(string(content)), " ")
	require.Contains(t, sql, "ADD COLUMN IF NOT EXISTS window_mode TEXT NOT NULL DEFAULT 'forward'")
	require.Contains(t, sql, "CONSTRAINT gatex_job_schedules_window_mode_chk CHECK (window_mode IN ('forward', 'closed'))")
	require.Contains(t, sql, "ADD COLUMN IF NOT EXISTS window_delay_seconds INTEGER NOT NULL DEFAULT 0")
	require.Contains(t, sql, "CONSTRAINT gatex_job_schedules_window_delay_chk CHECK (window_delay_seconds >= 0)")
	require.Contains(t, sql, "ADD COLUMN IF NOT EXISTS next_window_start TIMESTAMPTZ")
	require.Contains(t, sql, "ADD COLUMN IF NOT EXISTS max_attempts INTEGER NOT NULL DEFAULT 0")
	require.Contains(t, sql, "CONSTRAINT gatex_job_schedules_max_attempts_chk CHECK (max_attempts >= 0)")
	// Immutable, idempotent, and it must never touch River's own tables.
	require.Equal(t, 1, strings.Count(sql, "ALTER TABLE"), "one statement group keeps the migration idempotent")
	require.NotContains(t, sql, "river_")
}
