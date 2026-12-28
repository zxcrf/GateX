//go:build integration

package repository

// GATEX-HOOK: fork 新增文件 —— River OSS 队列 schema 与 gatex_0047_job_schedules 的集成验证。

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/lib/pq"
	"github.com/stretchr/testify/require"

	"github.com/Wei-Shaw/sub2api/migrations"
)

// riverMigrationVersions 是 riverdatabasesql v0.51.3 内置迁移的行数（v1..v8）。
const riverMigrationVersions = 8

// newEmptyMigrationDatabase 建一个空数据库并返回其 DSN，用于冷启动迁移测试。
func newEmptyMigrationDatabase(t *testing.T) string {
	t.Helper()

	name := fmt.Sprintf("gx_river_%d", time.Now().UnixNano())
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	_, err := integrationDB.ExecContext(ctx, `CREATE DATABASE "`+name+`"`)
	require.NoError(t, err, "create database %s", name)

	t.Cleanup(func() {
		dropCtx, dropCancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer dropCancel()
		_, err := integrationDB.ExecContext(dropCtx, `DROP DATABASE IF EXISTS "`+name+`" WITH (FORCE)`)
		require.NoError(t, err, "drop database %s", name)
	})

	u, err := url.Parse(integrationDSN)
	require.NoError(t, err)
	u.Path = "/" + name
	u.RawPath = ""
	return u.String()
}

func TestMigrationsRunner_RiverSchemaReadyAfterConcurrentColdStart(t *testing.T) {
	ctx := context.Background()
	dsn := newEmptyMigrationDatabase(t)

	// 两个独立连接池模拟两个副本同时冷启动。
	const instances = 2
	dbs := make([]*sql.DB, instances)
	for i := range dbs {
		db, err := openSQLWithRetry(ctx, dsn, 30*time.Second)
		require.NoError(t, err)
		t.Cleanup(func() { _ = db.Close() })
		dbs[i] = db
	}

	errorsByInstance := make([]error, instances)
	var wg sync.WaitGroup
	for i, db := range dbs {
		wg.Add(1)
		go func(index int, db *sql.DB) {
			defer wg.Done()
			migrateCtx, cancel := context.WithTimeout(context.Background(), 120*time.Second)
			defer cancel()
			errorsByInstance[index] = ApplyMigrations(migrateCtx, db)
		}(i, db)
	}
	wg.Wait()
	for i, err := range errorsByInstance {
		require.NoErrorf(t, err, "migration instance %d", i)
	}

	requireRiverSchemaReady(t, dbs[0])

	// 冷启动后再次 ApplyMigrations（每次进程启动都会走）必须幂等。
	require.NoError(t, ApplyMigrations(ctx, dbs[0]))
	requireRiverSchemaReady(t, dbs[0])
}

func requireRiverSchemaReady(t *testing.T, db *sql.DB) {
	t.Helper()

	for _, table := range []string{
		"river_job",
		"river_leader",
		"river_queue",
		"river_notification",
		"river_migration",
		"gatex_job_schedules",
	} {
		var reg *string
		require.NoError(t, db.QueryRow(`SELECT to_regclass($1)::text`, table).Scan(&reg))
		require.NotNilf(t, reg, "table %s must exist after ApplyMigrations", table)
	}

	var persistence string
	require.NoError(t, db.QueryRow(`SELECT relpersistence FROM pg_class WHERE oid = to_regclass('river_leader')`).Scan(&persistence))
	require.Equal(t, "u", persistence, "river_leader must be UNLOGGED")

	var versions int
	require.NoError(t, db.QueryRow(`SELECT COUNT(*) FROM river_migration`).Scan(&versions))
	require.Equal(t, riverMigrationVersions, versions)
}

func TestGatexJobSchedules_DefaultsAreApplied(t *testing.T) {
	tx := testTx(t)
	ctx := context.Background()

	_, err := tx.ExecContext(ctx, `INSERT INTO gatex_job_schedules (id, kind, schedule_type, interval_seconds, next_run_at)
		VALUES ('sched_interval', 'usage_hourly', 'interval', 3600, NOW())`)
	require.NoError(t, err)
	_, err = tx.ExecContext(ctx, `INSERT INTO gatex_job_schedules (id, kind, schedule_type, cron_expr, next_run_at)
		VALUES ('sched_cron', 'cleanup', 'cron', '0 * * * *', NOW())`)
	require.NoError(t, err)

	var (
		queue, catchupPolicy, tz, lastStatus string
		grace, maxWindows, maxAge, timeout   int
		enabled, overridden                  bool
	)
	require.NoError(t, tx.QueryRowContext(ctx, `SELECT queue, catchup_policy, timezone, misfire_grace_seconds,
			max_catchup_windows, max_catchup_age_seconds, timeout_seconds, last_status, enabled, config_overridden
		FROM gatex_job_schedules WHERE id = 'sched_interval'`).
		Scan(&queue, &catchupPolicy, &tz, &grace, &maxWindows, &maxAge, &timeout, &lastStatus, &enabled, &overridden))
	require.Equal(t, "default", queue)
	require.Equal(t, "skip", catchupPolicy)
	require.Equal(t, "Asia/Shanghai", tz)
	require.Equal(t, 60, grace)
	require.Equal(t, 30, maxWindows)
	require.Equal(t, 0, maxAge)
	require.Equal(t, 300, timeout)
	require.Equal(t, "idle", lastStatus)
	require.True(t, enabled)
	require.False(t, overridden)
}

func TestGatexJobSchedules_CheckConstraints(t *testing.T) {
	ctx := context.Background()

	cases := []struct {
		name       string
		sql        string
		constraint string
	}{
		{
			name:       "interval_without_interval_seconds",
			sql:        `INSERT INTO gatex_job_schedules (id, kind, schedule_type, next_run_at) VALUES ('c1', 'k', 'interval', NOW())`,
			constraint: "gatex_job_schedules_spec_chk",
		},
		{
			name:       "interval_with_cron_expr",
			sql:        `INSERT INTO gatex_job_schedules (id, kind, schedule_type, interval_seconds, cron_expr, next_run_at) VALUES ('c2', 'k', 'interval', 60, '* * * * *', NOW())`,
			constraint: "gatex_job_schedules_spec_chk",
		},
		{
			name:       "interval_zero_seconds",
			sql:        `INSERT INTO gatex_job_schedules (id, kind, schedule_type, interval_seconds, next_run_at) VALUES ('c3', 'k', 'interval', 0, NOW())`,
			constraint: "gatex_job_schedules_spec_chk",
		},
		{
			name:       "cron_with_interval_seconds",
			sql:        `INSERT INTO gatex_job_schedules (id, kind, schedule_type, interval_seconds, cron_expr, next_run_at) VALUES ('c4', 'k', 'cron', 60, '* * * * *', NOW())`,
			constraint: "gatex_job_schedules_spec_chk",
		},
		{
			name:       "cron_empty_expr",
			sql:        `INSERT INTO gatex_job_schedules (id, kind, schedule_type, cron_expr, next_run_at) VALUES ('c5', 'k', 'cron', '', NOW())`,
			constraint: "gatex_job_schedules_spec_chk",
		},
		{
			name:       "cron_missing_expr",
			sql:        `INSERT INTO gatex_job_schedules (id, kind, schedule_type, next_run_at) VALUES ('c6', 'k', 'cron', NOW())`,
			constraint: "gatex_job_schedules_spec_chk",
		},
		{
			name:       "unknown_catchup_policy",
			sql:        `INSERT INTO gatex_job_schedules (id, kind, schedule_type, interval_seconds, catchup_policy, next_run_at) VALUES ('c7', 'k', 'interval', 60, 'sometimes', NOW())`,
			constraint: "gatex_job_schedules_catchup_policy_check",
		},
		{
			name:       "unknown_last_status",
			sql:        `INSERT INTO gatex_job_schedules (id, kind, schedule_type, interval_seconds, last_status, next_run_at) VALUES ('c8', 'k', 'interval', 60, 'paused', NOW())`,
			constraint: "gatex_job_schedules_last_status_check",
		},
		{
			name:       "negative_misfire_grace",
			sql:        `INSERT INTO gatex_job_schedules (id, kind, schedule_type, interval_seconds, misfire_grace_seconds, next_run_at) VALUES ('c9', 'k', 'interval', 60, -1, NOW())`,
			constraint: "gatex_job_schedules_misfire_grace_seconds_check",
		},
		{
			name:       "zero_max_catchup_windows",
			sql:        `INSERT INTO gatex_job_schedules (id, kind, schedule_type, interval_seconds, max_catchup_windows, next_run_at) VALUES ('c10', 'k', 'interval', 60, 0, NOW())`,
			constraint: "gatex_job_schedules_max_catchup_windows_check",
		},
		{
			name:       "negative_max_catchup_age",
			sql:        `INSERT INTO gatex_job_schedules (id, kind, schedule_type, interval_seconds, max_catchup_age_seconds, next_run_at) VALUES ('c11', 'k', 'interval', 60, -1, NOW())`,
			constraint: "gatex_job_schedules_max_catchup_age_seconds_check",
		},
		{
			name:       "zero_timeout",
			sql:        `INSERT INTO gatex_job_schedules (id, kind, schedule_type, interval_seconds, timeout_seconds, next_run_at) VALUES ('c12', 'k', 'interval', 60, 0, NOW())`,
			constraint: "gatex_job_schedules_timeout_seconds_check",
		},
		{
			name:       "missing_next_run_at",
			sql:        `INSERT INTO gatex_job_schedules (id, kind, schedule_type, interval_seconds) VALUES ('c13', 'k', 'interval', 60)`,
			constraint: "",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			tx := testTx(t)
			_, err := tx.ExecContext(ctx, tc.sql)
			require.Error(t, err, "insert must violate a constraint")

			var pgErr *pq.Error
			require.True(t, errors.As(err, &pgErr), "expected a *pq.Error, got %v", err)
			if tc.constraint != "" {
				require.Equal(t, tc.constraint, pgErr.Constraint)
			}
		})
	}
}

func TestGatexJobSchedulesMigration_ReexecutionIsNoopAndIndexIsPartial(t *testing.T) {
	raw, err := migrations.FS.ReadFile("gatex_0047_job_schedules.sql")
	require.NoError(t, err)
	require.NotContains(t, strings.ToUpper(string(raw)), "CONCURRENTLY")

	tx := testTx(t)
	ctx := context.Background()
	// 迁移文件本身必须可重复执行（即使 runner 已按 checksum 跳过）。
	_, err = tx.ExecContext(ctx, string(raw))
	require.NoError(t, err)
	_, err = tx.ExecContext(ctx, string(raw))
	require.NoError(t, err)

	var indexDef string
	require.NoError(t, tx.QueryRowContext(ctx, `SELECT indexdef FROM pg_indexes
		WHERE schemaname = 'public' AND tablename = 'gatex_job_schedules' AND indexname = 'idx_gatex_job_schedules_due'`).
		Scan(&indexDef))
	require.Contains(t, indexDef, "next_run_at")
	require.Contains(t, indexDef, "enabled")
}
