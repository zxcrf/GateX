//go:build unit

package gatex

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"
	"github.com/gin-gonic/gin"
	"github.com/redis/go-redis/v9"
	"github.com/stretchr/testify/require"

	"github.com/Wei-Shaw/sub2api/internal/gatex/qos"
	"github.com/Wei-Shaw/sub2api/internal/gatex/routing"
	"github.com/Wei-Shaw/sub2api/internal/handler"
	"github.com/Wei-Shaw/sub2api/internal/service"
)

func TestQoSAdapterEndToEndWithHandlerHelper(t *testing.T) {
	gin.SetMode(gin.TestMode)
	t.Cleanup(func() { service.SetGatexQoSAdmitter(nil) })

	mr := miniredis.RunT(t)
	rdb := redis.NewClient(&redis.Options{Addr: mr.Addr()})
	t.Cleanup(func() { _ = rdb.Close() })

	qosSvc := qos.New(nil, rdb, qos.Options{
		WakeupPollInterval: 10 * time.Millisecond,
		AdmitTimeout:       200 * time.Millisecond,
		LeaseTTL:           30 * time.Second,
		HeartbeatInterval:  5 * time.Second,
	})
	qosSvc.Start(context.Background())
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		qosSvc.Stop(ctx)
	})

	snap := &qos.Snapshot{
		GlobalMode: qos.ModeEnforce,
		Queues: map[int64]*qos.Queue{
			1: {
				ID:             1,
				Code:           "default",
				Name:           "default 默认队列",
				Priority:       3,
				MaxWaitSeconds: 1,
				OverflowMode:   qos.OverflowRetryPool,
				MinPct:         100,
				MaxPct:         100,
				Enabled:        true,
				IsDefault:      true,
			},
			2: {
				ID:             2,
				Code:           "overflow-fb",
				Name:           "溢出兜底队列",
				Priority:       1,
				MaxWaitSeconds: 1,
				OverflowMode:   qos.OverflowFallback,
				MinPct:         0,
				MaxPct:         100,
				Enabled:        true,
			},
			3: {
				ID:             3,
				Code:           "ff",
				Name:           "快速拒载队列",
				Priority:       2,
				MaxWaitSeconds: 1,
				OverflowMode:   qos.OverflowFailFast,
				MinPct:         0,
				MaxPct:         100,
				PerKeyMax:      1,
				PerUserMax:     1,
				Enabled:        true,
			},
		},
		EnabledQueues:  nil,
		DefaultQueueID: 1,
		UserVIPs:       map[int64]bool{900: true},
		NativeToGatexUser: map[int64]int64{
			10: 900,
		},
		NativeToTeam: make(map[int64]int64),
		KeyBindings: map[int64]qos.APIKeyBindingSnapshot{
			200: {QueueID: ptrInt64(2)},
			300: {QueueID: ptrInt64(3)},
			301: {QueueID: ptrInt64(3)},
		},
		Models: map[string]*qos.ModelSnapshot{
			"gpt-5.4": {
				ID:      1,
				Code:    "gpt-5.4",
				QoSMode: qos.ModeInherit,
				PrimarySources: []qos.ModelPrimarySourceState{
					{AccountID: 1, AccountName: "p1", Status: "active", Schedulable: true, Concurrency: 1},
				},
				Overrides: make(map[int64]qos.OverrideQuota),
			},
			"zero-cap": {
				ID:             2,
				Code:           "zero-cap",
				QoSMode:        qos.ModeInherit,
				PrimarySources: nil,
				Overrides:      make(map[int64]qos.OverrideQuota),
			},
		},
		ModelsByID: make(map[int64]*qos.ModelSnapshot),
	}
	snap.EnabledQueues = []*qos.Queue{snap.Queues[1], snap.Queues[2], snap.Queues[3]}
	snap.ModelsByID[1] = snap.Models["gpt-5.4"]
	snap.ModelsByID[2] = snap.Models["zero-cap"]
	require.NoError(t, qosSvc.ReplaceSnapshotForTest(context.Background(), snap))

	adapter := newQoSAdmitterAdapter(qosSvc, nil)
	service.SetGatexQoSAdmitter(adapter)

	// 1. ResolveContext reflects VIP membership.
	eff := adapter.ResolveContext(10, 200)
	require.True(t, eff.IsVIP)
	require.Equal(t, int64(2), eff.QueueID)

	// 2. Handler AcquireUserSlotWithWait enters execution mode and blocks client cancel release.
	helper := handler.NewConcurrencyHelper(nil, handler.SSEPingFormatComment, time.Second)
	baseCtx, cancel := context.WithCancel(context.Background())
	ctx1, _ := service.EnsureGatexSlotState(service.WithGatexRequestedModel(service.WithGatexAPIKeyID(baseCtx, 100), "gpt-5.4"))
	w1 := httptest.NewRecorder()
	c1, _ := gin.CreateTestContext(w1)
	c1.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", nil).WithContext(ctx1)
	started := false
	rel1, err := helper.AcquireUserSlotWithWait(c1, 10, 5, true, &started)
	require.NoError(t, err)
	require.NotNil(t, rel1)
	cancel()
	require.True(t, service.IsGatexQoSExecutionRelease(ctx1))

	// 3. While slot 1 is held, second request on same key times out -> *service.GatexQoSError (429 qos_queue_timeout).
	ctx2, _ := service.EnsureGatexSlotState(service.WithGatexRequestedModel(service.WithGatexAPIKeyID(context.Background(), 101), "gpt-5.4"))
	w2 := httptest.NewRecorder()
	c2, _ := gin.CreateTestContext(w2)
	c2.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", nil).WithContext(ctx2)
	_, err2 := helper.AcquireUserSlotWithWait(c2, 11, 5, false, &started)
	require.Error(t, err2)
	status, errType, code, msg, _, ok := service.GatexQoSErrorDetails(err2)
	require.True(t, ok)
	require.Equal(t, http.StatusTooManyRequests, status)
	require.Equal(t, "rate_limit_error", errType)
	require.Equal(t, service.GatexQoSCodeTimeout, code)
	require.True(t, strings.HasPrefix(msg, service.GatexQoSMessagePrefix))

	// 4. Zero-capacity model with fail_fast returns 503 qos_no_capacity; overflow_fallback returns ActionOverflowFallback.
	ctx3, _ := service.EnsureGatexSlotState(service.WithGatexRequestedModel(service.WithGatexAPIKeyID(context.Background(), 102), "zero-cap"))
	w3 := httptest.NewRecorder()
	c3, _ := gin.CreateTestContext(w3)
	c3.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", nil).WithContext(ctx3)
	_, err3 := helper.AcquireUserSlotWithWait(c3, 12, 5, false, &started)
	require.Error(t, err3)
	st3, _, code3, _, _, ok3 := service.GatexQoSErrorDetails(err3)
	require.True(t, ok3)
	require.Equal(t, http.StatusServiceUnavailable, st3)
	require.Equal(t, service.GatexQoSCodeNoCapacity, code3)

	ctx4, _ := service.EnsureGatexSlotState(service.WithGatexRequestedModel(service.WithGatexAPIKeyID(context.Background(), 200), "zero-cap"))
	w4 := httptest.NewRecorder()
	c4, _ := gin.CreateTestContext(w4)
	c4.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", nil).WithContext(ctx4)
	rel4, err4 := helper.AcquireUserSlotWithWait(c4, 13, 5, false, &started)
	require.NoError(t, err4)
	require.NotNil(t, rel4)
	require.True(t, service.GatexRoutingContextFromContext(ctx4).InFallback)
	rel4()

	// 5. SwitchModelSlot releases previous model slot before non-blockingly checking target.
	resSwitched, err := adapter.SwitchModelSlot(context.Background(), service.GatexQoSAdmitRequest{
		NativeUserID: 10,
		APIKeyID:     100,
		ModelCode:    "gpt-5.4",
	}, rel1, nil)
	require.NoError(t, err)
	require.Equal(t, service.GatexQoSActionAdmitted, resSwitched.Action)
	resSwitched.Release()

	// 6. 7A: When zero-cap has configured cross-model fallback targets and ModelFallbackEnabled=true,
	// even a fail_fast / retry_pool queue enters ActionOverflowFallback instead of 503 qos_no_capacity.
	routingSvc := routing.New(nil, rdb, routing.Options{})
	rSnap := &routing.Snapshot{
		DefaultPolicyID: 1,
		Policies: map[int64]*routing.Policy{
			1: {ID: 1, Code: "def", SelectionMode: routing.ModeDefault, ModelFallbackEnabled: true, Enabled: true, IsDefault: true},
		},
		Providers: map[int64]routing.ProviderAttr{},
		Models: map[string]*routing.ModelRoutingView{
			"zero-cap": {ModelID: 2, Code: "zero-cap", FallbackModelCodes: []string{"gpt-5.4"}},
		},
	}
	routingSvc.ReplaceSnapshotForTest(rSnap)
	adapterWithRouting := newQoSAdmitterAdapter(qosSvc, routingSvc)
	resZeroFB, errZeroFB := adapterWithRouting.Admit(context.Background(), service.GatexQoSAdmitRequest{
		NativeUserID: 12,
		APIKeyID:     102,
		ModelCode:    "zero-cap",
	})
	require.NoError(t, errZeroFB)
	require.Equal(t, service.GatexQoSActionOverflowFallback, resZeroFB.Action)
	require.NotNil(t, resZeroFB.Release)
	resZeroFB.Release()

	// 7. Phase 2 Milestone 1 error code translations: fail_fast, key limit, user limit (all 429).
	holdFF, err := adapter.Admit(context.Background(), service.GatexQoSAdmitRequest{
		NativeUserID: 50,
		APIKeyID:     300,
		ModelCode:    "gpt-5.4",
	})
	require.NoError(t, err)
	defer holdFF.Release()

	_, errKeyLim := adapter.Admit(context.Background(), service.GatexQoSAdmitRequest{
		NativeUserID: 50,
		APIKeyID:     300,
		ModelCode:    "gpt-5.4",
	})
	stK, _, codeK, _, _, okK := service.GatexQoSErrorDetails(errKeyLim)
	require.True(t, okK)
	require.Equal(t, http.StatusTooManyRequests, stK)
	require.Equal(t, service.GatexQoSCodeKeyLimit, codeK)

	_, errUserLim := adapter.Admit(context.Background(), service.GatexQoSAdmitRequest{
		NativeUserID: 50,
		APIKeyID:     301,
		ModelCode:    "gpt-5.4",
	})
	stU, _, codeU, _, _, okU := service.GatexQoSErrorDetails(errUserLim)
	require.True(t, okU)
	require.Equal(t, http.StatusTooManyRequests, stU)
	require.Equal(t, service.GatexQoSCodeUserLimit, codeU)

	_, errFF := adapter.Admit(context.Background(), service.GatexQoSAdmitRequest{
		NativeUserID: 51,
		APIKeyID:     301,
		ModelCode:    "gpt-5.4",
	})
	stFF, _, codeFF, _, _, okFF := service.GatexQoSErrorDetails(errFF)
	require.True(t, okFF)
	require.Equal(t, http.StatusTooManyRequests, stFF)
	require.Equal(t, service.GatexQoSCodeFailFast, codeFF)
}

func ptrInt64(v int64) *int64 { return &v }
