package migrations

// GATEX-HOOK: fork 新增文件 —— gatex_0047_job_schedules.sql 的静态约束校验。

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestJobSchedulesMigrationShape(t *testing.T) {
	content, err := FS.ReadFile("gatex_0047_job_schedules.sql")
	require.NoError(t, err)

	raw := string(content)
	// 迁移在默认事务中执行，任何 CONCURRENTLY 语句都会失败（注释里也不允许出现）。
	require.NotContains(t, strings.ToUpper(raw), "CONCURRENTLY")

	sql := strings.Join(strings.Fields(raw), " ")
	require.Contains(t, sql, "CREATE TABLE IF NOT EXISTS gatex_job_schedules")
	require.Contains(t, sql, "id TEXT PRIMARY KEY")
	require.Contains(t, sql, "schedule_type IN ('interval', 'cron')")
	require.Contains(t, sql, "catchup_policy IN ('skip', 'latest_only', 'newest_first', 'oldest_first')")
	require.Contains(t, sql, "last_status IN ('idle', 'running', 'succeeded', 'failed', 'blocked')")
	require.Contains(t, sql, "CONSTRAINT gatex_job_schedules_spec_chk CHECK")
	require.Contains(t, sql, "misfire_grace_seconds INTEGER NOT NULL DEFAULT 60 CHECK (misfire_grace_seconds >= 0)")
	require.Contains(t, sql, "max_catchup_windows INTEGER NOT NULL DEFAULT 30 CHECK (max_catchup_windows >= 1)")
	require.Contains(t, sql, "timeout_seconds INTEGER NOT NULL DEFAULT 300 CHECK (timeout_seconds > 0)")
	require.Contains(t, sql, "CREATE INDEX IF NOT EXISTS idx_gatex_job_schedules_due ON gatex_job_schedules (next_run_at) WHERE enabled = TRUE")
}
