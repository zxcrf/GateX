//go:build unit

package qos

import (
	"context"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/alicebob/miniredis/v2"
	"github.com/redis/go-redis/v9"
	"github.com/stretchr/testify/require"
)

func TestPhase2M3_BillingMultiplierLockingAndEdges(t *testing.T) {
	ctx := context.Background()
	svc, mr, _ := newTestQoSRedis(t, Options{WakeupPollInterval: 20 * time.Millisecond})

	qPrem := &Queue{ID: 1, Code: "realtime", Name: "realtime", Priority: 1, MaxWaitSeconds: 5, OverflowMode: OverflowFallback, MinPct: 50, MaxPct: 50, BillingMultiplier: 1.5, Enabled: true}
	qEco := &Queue{ID: 2, Code: "batch", Name: "batch", Priority: 4, MaxWaitSeconds: 5, OverflowMode: OverflowRetryPool, MinPct: 50, MaxPct: 100, BillingMultiplier: 0.5, Enabled: true, IsDefault: true}
	qCustom := &Queue{ID: 3, Code: "vip-custom", Name: "vip-custom", Priority: 2, MaxWaitSeconds: 5, OverflowMode: OverflowRetryPool, MinPct: 0, MaxPct: 50, BillingMultiplier: 2.25, Enabled: true}

	snap := makePhase2M2Snapshot(ModeEnforce, []*Queue{qPrem, qEco, qCustom},
		&ModelSnapshot{ID: 1, Code: "m-enforced", Status: "published", PrimarySources: []ModelPrimarySourceState{{AccountID: 1, Status: "active", Schedulable: true, Concurrency: 2}}},
		&ModelSnapshot{ID: 2, Code: "m-pt", Status: "published", PrimarySources: []ModelPrimarySourceState{{AccountID: 2, Status: "active", Schedulable: true, Concurrency: 0}}},
		&ModelSnapshot{ID: 3, Code: "m-off", Status: "published", QoSMode: ModeOff, PrimarySources: []ModelPrimarySourceState{{AccountID: 3, Status: "active", Schedulable: true, Concurrency: 2}}},
		&ModelSnapshot{ID: 4, Code: "m-shadow", Status: "published", QoSMode: ModeShadow, PrimarySources: []ModelPrimarySourceState{{AccountID: 4, Status: "active", Schedulable: true, Concurrency: 2}}},
		&ModelSnapshot{ID: 5, Code: "m-zero", Status: "published", PrimarySources: []ModelPrimarySourceState{{AccountID: 5, Status: "error", Schedulable: false, Concurrency: 2}}},
	)
	premID := int64(1)
	customID := int64(3)
	snap.KeyBindings[101] = APIKeyBindingSnapshot{QueueID: &premID}
	snap.KeyBindings[103] = APIKeyBindingSnapshot{QueueID: &customID}
	require.NoError(t, svc.ReplaceSnapshotForTest(ctx, snap))

	// 1. Enforced premium queue -> locks 1.5x.
	rPrem, err := svc.Admit(ctx, AdmitRequest{NativeUserID: 1, APIKeyID: 101, ModelCode: "m-enforced", NonBlocking: true})
	require.NoError(t, err)
	require.Equal(t, 1.5, rPrem.BillingMultiplier)
	require.Equal(t, 1.5, rPrem.Effective.BillingMultiplier)
	require.Equal(t, 1.5, rPrem.Diag.BillingMultiplier)
	rPrem.Release()

	// 1b. Enforced custom multiplier queue -> locks 2.25x.
	rCustom, err := svc.Admit(ctx, AdmitRequest{NativeUserID: 3, APIKeyID: 103, ModelCode: "m-enforced", NonBlocking: true})
	require.NoError(t, err)
	require.Equal(t, 2.25, rCustom.BillingMultiplier)
	require.Equal(t, 2.25, rCustom.Effective.BillingMultiplier)
	require.Equal(t, 2.25, rCustom.Diag.BillingMultiplier)
	rCustom.Release()

	// 2. Enforced economy queue -> locks 0.5x.
	rEco, err := svc.Admit(ctx, AdmitRequest{NativeUserID: 2, APIKeyID: 102, ModelCode: "m-enforced", NonBlocking: true})
	require.NoError(t, err)
	require.Equal(t, 0.5, rEco.BillingMultiplier)
	rEco.Release()

	// 3. Passthrough, unmanaged, off, shadow -> all 1.0x.
	for _, model := range []string{"m-pt", "m-unmanaged", "m-off", "m-shadow"} {
		r, aerr := svc.Admit(ctx, AdmitRequest{NativeUserID: 1, APIKeyID: 101, ModelCode: model, NonBlocking: true})
		require.NoError(t, aerr, model)
		require.Equal(t, 1.0, r.BillingMultiplier, model)
		if r.Release != nil {
			r.Release()
		}
	}

	// 4. Same-model overflow fallback on zero-capacity model keeps the admitted queue's 1.5x multiplier.
	rOvf, err := svc.Admit(ctx, AdmitRequest{NativeUserID: 1, APIKeyID: 101, ModelCode: "m-zero", NonBlocking: true})
	require.NoError(t, err)
	require.Equal(t, ActionOverflowFallback, rOvf.Action)
	require.Equal(t, 1.5, rOvf.BillingMultiplier)

	// 5. Cross-model SwitchModelSlot to an off or passthrough model drops multiplier to 1.0x.
	rSw, err := svc.SwitchModelSlot(ctx, AdmitRequest{NativeUserID: 1, APIKeyID: 101, ModelCode: "m-off"}, rOvf.Release, nil)
	require.NoError(t, err)
	require.Equal(t, ActionLegacy, rSw.Action)
	require.Equal(t, 1.0, rSw.BillingMultiplier)

	// 6. need_sync queue change (non-blocking) locks the final admitted queue's multiplier (0.5x).
	snapMoved := makePhase2M2Snapshot(ModeEnforce, []*Queue{qPrem, qEco},
		&ModelSnapshot{ID: 1, Code: "m-enforced", Status: "published", PrimarySources: []ModelPrimarySourceState{{AccountID: 1, Status: "active", Schedulable: true, Concurrency: 2}}},
	)
	// Key 101 no longer bound to premium -> falls back to default economy (0.5x).
	svc.snap.Store(snapMoved)
	// Delete Redis meta so Lua returns need_sync and triggers SyncModelMeta + queue reload.
	mr.Del(metaKey("m-enforced"))
	rMoved, err := svc.Admit(ctx, AdmitRequest{NativeUserID: 1, APIKeyID: 101, ModelCode: "m-enforced", NonBlocking: true})
	require.NoError(t, err)
	require.Equal(t, int64(2), rMoved.QueueID)
	require.Equal(t, 0.5, rMoved.BillingMultiplier)
	rMoved.Release()

	// 7. Redis Fail-Open -> Degraded=true and BillingMultiplier=1.0x.
	svc.wakeup.Stop(ctx)
	mr.Close()
	rDeg, err := svc.Admit(ctx, AdmitRequest{NativeUserID: 1, APIKeyID: 101, ModelCode: "m-enforced", NonBlocking: true})
	require.NoError(t, err)
	require.True(t, rDeg.Degraded)
	require.Equal(t, 1.0, rDeg.BillingMultiplier)
	rDeg.Release()
}

func TestPhase2M3_RecordUsageMetaSQL(t *testing.T) {
	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	defer func() { _ = db.Close() }()

	mr := miniredis.RunT(t)
	rdb := redis.NewClient(&redis.Options{Addr: mr.Addr()})
	defer func() { _ = rdb.Close() }()

	svc := New(db, rdb, Options{StatsFlushInterval: time.Hour})
	mock.ExpectExec(`INSERT INTO gatex_qos_usage_meta`).
		WithArgs("req-123", int64(2), "realtime", 1.5).
		WillReturnResult(sqlmock.NewResult(1, 1))

	svc.RecordUsageMeta(context.Background(), UsageMetaRecord{
		RequestID:         "req-123",
		QueueID:           2,
		QueueCode:         "realtime",
		BillingMultiplier: 1.5,
	})
	require.NoError(t, mock.ExpectationsWereMet())

	// Custom multiplier (2.25) also records cleanly.
	mock.ExpectExec(`INSERT INTO gatex_qos_usage_meta`).
		WithArgs("req-custom", int64(3), "vip-custom", 2.25).
		WillReturnResult(sqlmock.NewResult(1, 1))
	svc.RecordUsageMeta(context.Background(), UsageMetaRecord{
		RequestID:         "req-custom",
		QueueID:           3,
		QueueCode:         "vip-custom",
		BillingMultiplier: 2.25,
	})
	require.NoError(t, mock.ExpectationsWereMet())

	// Empty request_id or non-positive queue_id is ignored without DB call.
	svc.RecordUsageMeta(context.Background(), UsageMetaRecord{RequestID: "", QueueID: 2, BillingMultiplier: 1.5})
	svc.RecordUsageMeta(context.Background(), UsageMetaRecord{RequestID: "req-456", QueueID: 0, BillingMultiplier: 1.5})
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestPhase2M3_PruneUsageMetaBatchesSQL(t *testing.T) {
	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	defer func() { _ = db.Close() }()

	svc := New(db, nil, Options{
		UsageMetaRetentionDays: 31,
		StatsFlushInterval:     time.Hour,
	})
	mock.ExpectExec(`DELETE FROM gatex_qos_usage_meta`).
		WithArgs(sqlmock.AnyArg(), defaultUsageMetaCleanupBatch).
		WillReturnResult(sqlmock.NewResult(0, int64(defaultUsageMetaCleanupBatch)))
	mock.ExpectExec(`DELETE FROM gatex_qos_usage_meta`).
		WithArgs(sqlmock.AnyArg(), defaultUsageMetaCleanupBatch).
		WillReturnResult(sqlmock.NewResult(0, 17))

	deleted, err := svc.PruneUsageMeta(context.Background())
	require.NoError(t, err)
	require.Equal(t, int64(defaultUsageMetaCleanupBatch+17), deleted)
	require.NoError(t, mock.ExpectationsWereMet())
}
