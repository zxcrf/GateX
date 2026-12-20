//go:build unit

package autorouter

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func TestRouterRecordsShadowDecision(t *testing.T) {
	cfg := testConfig()
	cfg.Mode = ModeShadow
	cfg.ShadowFallbackModel = "bal-2"
	rec := NewShadowRecorder()
	now := time.Date(2026, 12, 20, 7, 11, 42, 0, time.UTC)
	r := New(cfg, Deps{
		Classifier:     &fakeClassifier{scores: scoresFor(TierQuality)},
		ShadowRecorder: rec,
		Now:            func() time.Time { return now },
	})

	dec, err := r.Decide(context.Background(), Input{
		RequestedModel:  "auto",
		ClientRequestID: "req_9f2a1c",
		APIKeyID:        1,
		Signals:         Signals{TotalChars: 100},
	})
	require.NoError(t, err)
	require.True(t, dec.Shadow)

	stats := rec.Stats("", 20)
	require.Equal(t, 1, stats.Summary.Total)
	require.Len(t, stats.Recent, 1)
	sample := stats.Recent[0]
	require.Equal(t, "req_9f2a1c", sample.RequestID)
	require.Equal(t, "auto", sample.Profile)
	require.Equal(t, "auto", sample.RequestedModel)
	require.Equal(t, "quality", sample.Tier)
	require.Equal(t, "qual-1", sample.SuggestedModel)
	require.Equal(t, "bal-2", sample.ActualModel)
	require.Equal(t, "classifier", sample.Reason)
	require.Empty(t, sample.DegradedReason)
	require.Equal(t, "2026-12-20T07:11:42Z", sample.Timestamp)
	require.GreaterOrEqual(t, sample.LatencyMS, 0.0)
}

func TestRouterDoesNotRecordActiveDecision(t *testing.T) {
	cfg := testConfig()
	cfg.Mode = ModeActive
	rec := NewShadowRecorder()
	r := New(cfg, Deps{
		Classifier:     &fakeClassifier{scores: scoresFor(TierQuality)},
		ShadowRecorder: rec,
	})

	dec, err := r.Decide(context.Background(), Input{
		RequestedModel: "auto",
		APIKeyID:       1,
		Signals:        Signals{TotalChars: 100},
	})
	require.NoError(t, err)
	require.False(t, dec.Shadow)
	require.Equal(t, 0, rec.Stats("", 20).Summary.Total)
}

func TestRouterShadowWithoutRecorder(t *testing.T) {
	cfg := testConfig()
	cfg.Mode = ModeShadow
	cfg.ShadowFallbackModel = "bal-2"
	r := New(cfg, Deps{})

	dec, err := r.Decide(context.Background(), Input{RequestedModel: "auto", Signals: Signals{TotalChars: 100}})
	require.NoError(t, err)
	require.True(t, dec.Shadow)
}
