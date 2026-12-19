//go:build unit

package service

import (
	"context"
	"math"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/Wei-Shaw/sub2api/internal/pkg/ctxkey"
)

func TestGatexQoSBilling_MultipliersAndFreeGroupProtection(t *testing.T) {
	approx := func(a, b float64) bool { return math.Abs(a-b) < 1e-9 }
	apiKey := &APIKey{Group: newPeakGroup(true, "14:00", "18:00", 2.0)}
	peakNow := at(15, 30)

	// Premium 1.5x during peak: token = base(0.8) * peak(2.0) * qos(1.5) = 2.4; image stays 0.8.
	ctxPrem := WithGatexQoSBillingSnapshot(context.Background(), GatexQoSBillingSnapshot{
		QueueID: 2, QueueCode: "realtime", BillingMultiplier: 1.5, Active: true,
	})
	text, img := computePeakAwareMultipliers(ctxPrem, apiKey, 0.8, peakNow)
	require.True(t, approx(text, 2.4), "got %v want 2.4", text)
	require.True(t, approx(img, 0.8), "image must stay unaffected, got %v", img)

	// Economy 0.5x during peak: token = 0.8 * 2.0 * 0.5 = 0.8.
	ctxEco := WithGatexQoSBillingSnapshot(context.Background(), GatexQoSBillingSnapshot{
		QueueID: 3, QueueCode: "batch", BillingMultiplier: 0.5, Active: true,
	})
	textEco, imgEco := computePeakAwareMultipliers(ctxEco, apiKey, 0.8, peakNow)
	require.True(t, approx(textEco, 0.8), "got %v want 0.8", textEco)
	require.True(t, approx(imgEco, 0.8), "got %v want 0.8", imgEco)

	// Free group base=0 stays 0 even with 1.5x queue multiplier.
	textFree, imgFree := computePeakAwareMultipliers(ctxPrem, apiKey, 0.0, peakNow)
	require.Equal(t, 0.0, textFree)
	require.Equal(t, 0.0, imgFree)

	// Inactive snapshot falls back to 1.0x.
	ctxOff := WithGatexQoSBillingSnapshot(context.Background(), GatexQoSBillingSnapshot{
		QueueID: 2, BillingMultiplier: 1.5, Active: false,
	})
	require.Equal(t, 1.0, GatexQoSBillingMultiplierFromContext(ctxOff))

	// Inflight reservation rates include queue multiplier.
	deps := inflightEstimateDeps{}
	rText, rImg := deps.rates(ctxPrem, &APIKey{GroupID: ptrInt64ForQoSTest(1), Group: &Group{ID: 1, RateMultiplier: 1.0}})
	require.True(t, approx(rText, 1.5), "inflight text rate got %v", rText)
	require.True(t, approx(rImg, 1.0), "inflight image rate got %v", rImg)
}

func TestGatexQoSBilling_ProfitControlThresholdAndRecompute(t *testing.T) {
	gid := int64(7)
	grp := &Group{
		ID:                   gid,
		Platform:             PlatformOpenAI,
		Status:               StatusActive,
		Hydrated:             true,
		RateMultiplier:       1.0,
		ProfitControlEnabled: true,
		ProfitMinMargin:      0.1,
		ProfitSafetyBuffer:   0.1,
	}
	baseCtx := context.WithValue(context.Background(), ctxkey.Group, grp)

	// OpenAI profit gate with 1.5x queue multiplier: threshold = 1.0 * 1.5 * 0.8 = 1.2.
	oaiSvc := &OpenAIGatewayService{}
	ctx15 := WithGatexQoSBillingSnapshot(baseCtx, GatexQoSBillingSnapshot{
		QueueID: 2, BillingMultiplier: 1.5, Active: true,
	})
	ctx15, _ = oaiSvc.WithOpenAIRequestPricingContext(ctx15, &gid)
	gate15, _ := ctx15.Value(openAIProfitControlGateCtxKey{}).(*openAIProfitControlGate)
	require.NotNil(t, gate15)
	require.InDelta(t, 1.2, gate15.threshold, 1e-9)

	// Switching multiplier to 0.5x on same ctx (cross-model fallback) recomputes threshold = 1.0 * 0.5 * 0.8 = 0.4.
	ctx05 := WithGatexQoSBillingSnapshot(ctx15, GatexQoSBillingSnapshot{
		QueueID: 3, BillingMultiplier: 0.5, Active: true,
	})
	ctx05 = oaiSvc.withOpenAIProfitControlGate(ctx05, &gid)
	gate05, _ := ctx05.Value(openAIProfitControlGateCtxKey{}).(*openAIProfitControlGate)
	require.NotNil(t, gate05)
	require.InDelta(t, 0.4, gate05.threshold, 1e-9)

	// Gateway profit gate follows the same formula and recomputes on multiplier change.
	gwGrp := &Group{
		ID:                   8,
		Platform:             PlatformAnthropic,
		Status:               StatusActive,
		Hydrated:             true,
		RateMultiplier:       1.0,
		ProfitControlEnabled: true,
		ProfitMinMargin:      0.1,
		ProfitSafetyBuffer:   0.1,
	}
	gwID := gwGrp.ID
	gwSvc := &GatewayService{}
	gwCtx := context.WithValue(context.Background(), ctxkey.Group, gwGrp)
	gwCtx, _ = WithGatewayTokenRequestPricing(gwCtx)
	gwCtx = WithGatexQoSBillingSnapshot(gwCtx, GatexQoSBillingSnapshot{QueueID: 2, BillingMultiplier: 1.5, Active: true})
	gwCtx = gwSvc.withGatewayProfitControlGate(gwCtx, &gwID)
	gwGate15, _ := gwCtx.Value(openAIProfitControlGateCtxKey{}).(*openAIProfitControlGate)
	require.NotNil(t, gwGate15)
	require.InDelta(t, 1.2, gwGate15.threshold, 1e-9)

	gwCtx05 := WithGatexQoSBillingSnapshot(gwCtx, GatexQoSBillingSnapshot{QueueID: 3, BillingMultiplier: 0.5, Active: true})
	gwCtx05 = gwSvc.withGatewayProfitControlGate(gwCtx05, &gwID)
	gwGate05, _ := gwCtx05.Value(openAIProfitControlGateCtxKey{}).(*openAIProfitControlGate)
	require.NotNil(t, gwGate05)
	require.InDelta(t, 0.4, gwGate05.threshold, 1e-9)
}

type noopUsageRepoForQoSMeta struct{ UsageLogRepository }

func (noopUsageRepoForQoSMeta) Create(_ context.Context, _ *UsageLog) (bool, error) {
	return true, nil
}

func TestGatexQoSBilling_WriteUsageLogTriggersMetaHook(t *testing.T) {
	var got []GatexQoSUsageMetaRecord
	SetGatexQoSUsageMetaHook(func(_ context.Context, rec GatexQoSUsageMetaRecord) {
		got = append(got, rec)
	})
	t.Cleanup(func() { SetGatexQoSUsageMetaHook(nil) })

	ctx := WithGatexQoSBillingSnapshot(context.Background(), GatexQoSBillingSnapshot{
		QueueID: 5, QueueCode: "realtime", BillingMultiplier: 1.5, Active: true,
	})
	writeUsageLogBestEffort(ctx, noopUsageRepoForQoSMeta{}, &UsageLog{RequestID: "req-meta-1"}, "test")
	require.Len(t, got, 1)
	require.Equal(t, GatexQoSUsageMetaRecord{
		RequestID:         "req-meta-1",
		QueueID:           5,
		QueueCode:         "realtime",
		BillingMultiplier: 1.5,
	}, got[0])

	// Inactive ctx does not emit meta row.
	writeUsageLogBestEffort(context.Background(), noopUsageRepoForQoSMeta{}, &UsageLog{RequestID: "req-meta-2"}, "test")
	require.Len(t, got, 1)
}

func ptrInt64ForQoSTest(v int64) *int64 { return &v }
