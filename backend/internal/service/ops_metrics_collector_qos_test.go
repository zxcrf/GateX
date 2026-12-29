package service

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestCollectConcurrencyQueueDepthIncludesGatexQoSWaiting(t *testing.T) {
	t.Cleanup(func() { SetGatexQoSWaitingTotalHook(nil) })

	repo := &opsMetricsProjectionRepo{
		accountLoads: []AccountWithConcurrency{
			{ID: 1, MaxConcurrency: 5},
			{ID: 2, MaxConcurrency: 5},
		},
	}
	cache := &opsMetricsLoadCache{
		loads: map[int64]*AccountLoadInfo{
			1: {AccountID: 1, WaitingCount: 2},
			2: {AccountID: 2, WaitingCount: 0},
		},
	}
	conc := NewConcurrencyService(cache)
	conc.SetAccountLoadBatchCacheTTL(0)
	collector := &OpsMetricsCollector{
		accountRepo:        repo,
		concurrencyService: conc,
	}

	// 1. Account waiting (2) + QoS waiting (7) = 9.
	SetGatexQoSWaitingTotalHook(func(context.Context) int64 { return 7 })
	depth := collector.collectConcurrencyQueueDepth(context.Background())
	require.NotNil(t, depth)
	require.Equal(t, 9, *depth)

	// 2. QoS enforce: account waiting (0) + QoS waiting (5) = 5.
	cache.loads[1].WaitingCount = 0
	SetGatexQoSWaitingTotalHook(func(context.Context) int64 { return 5 })
	depth = collector.collectConcurrencyQueueDepth(context.Background())
	require.NotNil(t, depth)
	require.Equal(t, 5, *depth)

	// 3. No schedulable account loads, still reports QoS waiting (4).
	emptyRepo := &opsMetricsProjectionRepo{accountLoads: nil}
	emptyCollector := &OpsMetricsCollector{
		accountRepo:        emptyRepo,
		concurrencyService: conc,
	}
	SetGatexQoSWaitingTotalHook(func(context.Context) int64 { return 4 })
	depth = emptyCollector.collectConcurrencyQueueDepth(context.Background())
	require.NotNil(t, depth)
	require.Equal(t, 4, *depth)

	// 4. Hook uninstalled -> falls back strictly to account waiting.
	SetGatexQoSWaitingTotalHook(nil)
	cache.loads[1].WaitingCount = 3
	depth = collector.collectConcurrencyQueueDepth(context.Background())
	require.NotNil(t, depth)
	require.Equal(t, 3, *depth)
}
