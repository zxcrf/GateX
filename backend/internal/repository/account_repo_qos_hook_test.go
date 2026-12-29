//go:build unit

package repository

import (
	"context"
	"sync/atomic"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/Wei-Shaw/sub2api/internal/service"
)

func TestAccountRepoSnapshotSyncNotifiesGatexAccountChangeHook(t *testing.T) {
	t.Cleanup(func() { service.SetGatexAccountChangeHook(nil) })

	var notified atomic.Int64
	service.SetGatexAccountChangeHook(func(context.Context) {
		notified.Add(1)
	})

	repo := &accountRepository{}
	ctx := context.Background()

	// Invalid IDs / empty slices must not fire.
	repo.syncSchedulerAccountSnapshot(ctx, 0)
	repo.syncSchedulerAccountSnapshot(ctx, -1)
	repo.deleteSchedulerAccountSnapshot(ctx, 0)
	repo.syncSchedulerAccountSnapshots(ctx, nil)
	repo.syncSchedulerAccountSnapshots(ctx, []int64{0, -3})
	require.Equal(t, int64(0), notified.Load())

	// Observation-only cache sync must not trigger QoS refresh.
	repo.syncSchedulerAccountSnapshotCacheOnly(ctx, 42)
	require.Equal(t, int64(0), notified.Load())

	// State-changing snapshot syncs fire even when schedulerCache is nil.
	repo.syncSchedulerAccountSnapshot(ctx, 42)
	require.Equal(t, int64(1), notified.Load())

	repo.deleteSchedulerAccountSnapshot(ctx, 42)
	require.Equal(t, int64(2), notified.Load())

	repo.syncSchedulerAccountSnapshots(ctx, []int64{42, 43})
	require.Equal(t, int64(3), notified.Load())
}
