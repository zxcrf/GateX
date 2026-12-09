//go:build unit

package routing

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"
	"github.com/redis/go-redis/v9"
	"github.com/stretchr/testify/require"
)

func TestHealthStore_RecordSyncAndBatchGet(t *testing.T) {
	mr := miniredis.RunT(t)
	rdb := redis.NewClient(&redis.Options{Addr: mr.Addr()})
	defer func() { _ = rdb.Close() }()

	now := time.Now()
	hs := NewHealthStore(rdb, func() time.Time { return now }, nil)
	defer hs.Stop(context.Background())

	ctx := context.Background()
	require.NoError(t, hs.RecordSync(ctx, 101, true, 120, 15))
	require.NoError(t, hs.RecordSync(ctx, 101, true, 200, 25))
	require.NoError(t, hs.RecordSync(ctx, 101, false, 0, 0))

	fresh, err := hs.BatchGetFresh(ctx, []int64{101, 202})
	require.NoError(t, err)
	h101 := fresh[101]
	require.True(t, h101.Found)
	require.True(t, h101.HasTTFTEwma)
	require.InDelta(t, 140.0, h101.TTFTEwmaMs, 1.0)
	require.True(t, h101.HasTPOTEwma)
	require.InDelta(t, 17.5, h101.TPOTEwmaMs, 0.5)
	require.InDelta(t, 0.2, h101.ErrorRate, 0.01)
	require.Equal(t, 2, h101.TTFTWindowSamples)
	require.False(t, fresh[202].Found)

	// Redis down -> BatchGetFresh fails open with error, BatchGetL1 falls back to L1.
	mr.Close()
	_, err = hs.BatchGetFresh(ctx, []int64{101})
	require.Error(t, err)
	l1 := hs.BatchGetL1(ctx, []int64{101})
	require.True(t, l1[101].Found)
}

func TestHealthStore_AsyncWorkerAndConcurrency(t *testing.T) {
	mr := miniredis.RunT(t)
	rdb := redis.NewClient(&redis.Options{Addr: mr.Addr()})
	defer func() { _ = rdb.Close() }()

	hs := NewHealthStore(rdb, time.Now, nil)
	hs.Start()

	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func(id int64) {
			defer wg.Done()
			for j := 0; j < 20; j++ {
				hs.RecordAsync(id, j%5 != 0, 100+float64(j), 10)
			}
		}(int64(i + 1))
	}
	wg.Wait()
	hs.Stop(context.Background())

	l1 := hs.BatchGetL1(context.Background(), []int64{1, 2, 8})
	require.True(t, l1[1].Found)
	require.True(t, l1[8].Found)
}
