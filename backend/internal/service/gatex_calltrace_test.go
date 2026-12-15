//go:build unit

package service

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func TestGatexCallTraceSetStage3PreservesBilling(t *testing.T) {
	col := &GatexCallTraceCollector{}
	col.SetBillingCheck(true, "资格与在途余额预检 通过")

	col.SetStage3(&GatexTraceStage3{
		DurationMs: 12,
		Tone:       "ok",
		Summary:    "直通准入放行",
		Mode:       "enforce",
		Path:       "direct_admit",
		PathTone:   "green",
	})

	require.NotNil(t, col.snap.Stage3)
	require.True(t, col.snap.Stage3.BillingChecked)
	require.True(t, col.snap.Stage3.BillingOK)
	require.Equal(t, "资格与在途余额预检 通过", col.snap.Stage3.BillingDetail)
	require.Equal(t, "direct_admit", col.snap.Stage3.Path)
	require.Equal(t, "ok", col.snap.Stage3.Tone)

	// Failing billing status stays red/err even if SetStage3 runs afterwards with ok.
	col2 := &GatexCallTraceCollector{}
	col2.SetBillingCheck(false, "余额不足")
	col2.SetStage3(&GatexTraceStage3{
		DurationMs: 5,
		Tone:       "ok",
		Path:       "direct_admit",
		PathTone:   "green",
	})
	require.True(t, col2.snap.Stage3.BillingChecked)
	require.False(t, col2.snap.Stage3.BillingOK)
	require.Equal(t, "err", col2.snap.Stage3.Tone)
	require.Equal(t, "red", col2.snap.Stage3.PathTone)
}

func TestGatexCallTraceLastRoutingPoolTagAndAbnormal(t *testing.T) {
	col := &GatexCallTraceCollector{}
	require.Equal(t, "", col.LastRoutingPoolTag())

	col.AddRoutingRound(GatexTraceRoutingRound{Label: "第 1 轮 · 主源池", PoolTag: "主源池"}, 3)
	require.Equal(t, "主源池", col.LastRoutingPoolTag())

	col.AddRoutingRound(GatexTraceRoutingRound{Label: "第 2 轮 · 同模型备源池", PoolTag: "同模型备源池"}, 4)
	require.Equal(t, "同模型备源池", col.LastRoutingPoolTag())

	normal := &GatexCallTraceSnapshot{
		StatusCode: 200,
		TotalMs:    120,
		Stage3:     &GatexTraceStage3{Tone: "ok", BillingChecked: true, BillingOK: true},
		Stage4:     &GatexTraceStage4{Tone: "ok", Rounds: []GatexTraceRoutingRound{{PoolTag: "主源池"}}},
		Stage5:     &GatexTraceStage5{Tone: "ok", Attempts: []GatexTraceAttempt{{Kind: "ok"}}},
	}
	require.False(t, isGatexCallTraceAbnormal(normal, 5000))
	require.True(t, isGatexCallTraceAbnormal(&GatexCallTraceSnapshot{StatusCode: 200, TotalMs: 5000}, 5000))
	require.True(t, isGatexCallTraceAbnormal(&GatexCallTraceSnapshot{
		StatusCode: 200,
		TotalMs:    100,
		Stage3:     &GatexTraceStage3{WaitMs: 25},
	}, 5000))
}
