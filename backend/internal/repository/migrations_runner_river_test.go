package repository

// GATEX-HOOK: fork 新增文件 —— River 迁移挂钩的连接预算护栏单测（对应 migrations_runner_river.go）。

import (
	"context"
	"testing"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/stretchr/testify/require"
)

// ApplyMigrations 在整个迁移临界区持有 1 条 advisory lock 连接，River 迁移还需要第 2 条。
// 单连接池必须快速失败并给出清晰错误，而不是在启动期永久阻塞。
func TestApplyMigrations_RejectsSingleConnectionPool(t *testing.T) {
	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	defer func() { _ = db.Close() }()
	db.SetMaxOpenConns(1)

	err = ApplyMigrations(context.Background(), db)
	require.Error(t, err)
	require.Contains(t, err.Error(), "MaxOpenConnections == 1")
	require.Contains(t, err.Error(), "rivermigrate needs a second")

	// 快速失败发生在任何数据库往返之前，单连接池上不会挂起，也不会执行 SQL。
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestApplyRiverMigrations_NilDB(t *testing.T) {
	err := applyRiverMigrations(context.Background(), nil)
	require.Error(t, err)
	require.Contains(t, err.Error(), "nil sql db")
}
