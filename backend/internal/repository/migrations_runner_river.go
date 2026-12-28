package repository

// GATEX-HOOK: fork 新增文件（对应 gatex_0047_job_schedules.sql / River OSS 队列底座）。
// 上游 migrations_runner.go 只保留一个钩子调用点，River 迁移细节全部收敛在本文件，
// 便于 rebase 上游时定位侵入点。
//
// River 自建 5 张表：river_job / river_leader（UNLOGGED）/ river_queue /
// river_notification / river_migration。rivermigrate 在 PostgreSQL 上是幂等的：
// 已升级到最新版本时再次调用不会重复执行任何迁移，也不会写 schema_migrations。

import (
	"context"
	"database/sql"
	"errors"
	"fmt"

	// GATEX-HOOK: River OSS（MPL-2.0）迁移与 databasesql 驱动，复用 GateX 现有 lib/pq *sql.DB。
	"github.com/riverqueue/river/riverdriver/riverdatabasesql"
	"github.com/riverqueue/river/rivermigrate"
)

// ensureRiverMigrationConnectionBudget 在开始迁移前拒绝「单连接」连接池。
//
// applyMigrationsFS 会从 db 借出 1 条 lockConn 并在整个迁移期间持有 advisory lock；
// rivermigrate 需要再从 db 借第 2 条连接执行 River DDL。若 MaxOpenConnections == 1，
// 第二次借连接会永久阻塞（而阻塞点在 advisory lock 临界区内，表现为启动期假死）。
// 因此这里显式快速失败。0 表示不限制，生产 db ≥ 4（见 teamsvc 的 pool 约束），正常不触发。
func ensureRiverMigrationConnectionBudget(db *sql.DB) error {
	if db == nil {
		return errors.New("nil sql db")
	}
	if db.Stats().MaxOpenConnections != 1 {
		return nil
	}
	return errors.New(
		"apply river migrations: database pool allows a single connection (db.Stats().MaxOpenConnections == 1), " +
			"but the migrations advisory lock already holds one connection and rivermigrate needs a second; " +
			"raise the pool limit to at least 2",
	)
}

// applyRiverMigrations 在嵌入 SQL 迁移全部完成、advisory lock 仍被持有的临界区内
// 串行执行 River 的 PostgreSQL 迁移，保证多副本启动时 River 表与 GateX 表一起就绪。
func applyRiverMigrations(ctx context.Context, db *sql.DB) error {
	if db == nil {
		return errors.New("nil sql db")
	}
	migrator, err := rivermigrate.New(riverdatabasesql.New(db), nil)
	if err != nil {
		return fmt.Errorf("create river migrator: %w", err)
	}
	if _, err := migrator.Migrate(ctx, rivermigrate.DirectionUp, nil); err != nil {
		return fmt.Errorf("apply river migrations: %w", err)
	}
	return nil
}
