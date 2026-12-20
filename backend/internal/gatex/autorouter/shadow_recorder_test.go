//go:build unit

package autorouter

import (
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func shadowTestClock(t *testing.T) (*time.Time, func() time.Time) {
	t.Helper()
	now := time.Date(2026, 12, 20, 2, 15, 0, 0, time.UTC)
	return &now, func() time.Time { return now }
}

func TestShadowRecorderRingBufferOverwrite(t *testing.T) {
	now, clock := shadowTestClock(t)
	r := newShadowRecorder(ShadowCapacity, clock)

	for i := 1; i <= ShadowCapacity+1; i++ {
		r.Record(ShadowSample{
			Timestamp:      now.Add(time.Duration(i) * time.Second),
			RequestID:      fmt.Sprintf("req-%d", i),
			Profile:        "auto:coding",
			RequestedModel: "auto:coding",
			Tier:           string(TierEco),
			SuggestedModel: "suggested",
			ActualModel:    "fallback",
			Reason:         "heuristic:simple",
			DegradedReason: "classifier_timeout",
			LatencyMS:      1.5,
		})
	}

	stats := r.Stats("", 100)
	require.Equal(t, ShadowCapacity+1, stats.Summary.Total)
	require.Equal(t, ShadowCapacity, stats.Summary.Buffered)
	require.Len(t, stats.Recent, 100)
	require.Equal(t, "req-501", stats.Recent[0].RequestID)
	require.Equal(t, "req-402", stats.Recent[99].RequestID)
	require.Equal(t, ShadowCapacity+1, stats.Summary.TierCounts[string(TierEco)])
	require.Equal(t, ShadowCapacity+1, stats.Summary.DegradedCount)
	require.Equal(t, 1.5, stats.Summary.AvgLatencyMS)
	require.Equal(t, "2026-12-20T02:15:00Z", stats.StartedAt)
	require.Equal(t, "2026-12-20T02:23:21Z", stats.Summary.LastSeenAt)
	require.Len(t, stats.Profiles, 1)
	require.Equal(t, ShadowCapacity+1, stats.Profiles[0].Total)
	require.Equal(t, ShadowCapacity+1, stats.Summary.SuggestedModels[0].Count)
	require.Equal(t, ShadowCapacity+1, stats.Summary.FallbackModels[0].Count)

	// limit boundaries: <=0 -> 20, >100 -> 100, explicit -> that many.
	require.Len(t, r.Stats("", 0).Recent, 20)
	require.Len(t, r.Stats("", -1).Recent, 20)
	require.Len(t, r.Stats("", 101).Recent, 100)
	require.Len(t, r.Stats("", 5).Recent, 5)
}

func TestShadowRecorderStatsFilterAndSorting(t *testing.T) {
	now, clock := shadowTestClock(t)
	r := newShadowRecorder(ShadowCapacity, clock)

	samples := []ShadowSample{
		{Timestamp: now.Add(1 * time.Second), RequestID: "r1", Profile: "auto:coding", Tier: string(TierEco), SuggestedModel: "b", ActualModel: "fb", LatencyMS: 1},
		{Timestamp: now.Add(2 * time.Second), RequestID: "r2", Profile: "auto:coding", Tier: string(TierBalanced), SuggestedModel: "a", ActualModel: "fb", DegradedReason: "classifier_timeout", LatencyMS: 2},
		{Timestamp: now.Add(3 * time.Second), RequestID: "r3", Profile: "auto:eco", Tier: string(TierEco), SuggestedModel: "a", ActualModel: "fb2", LatencyMS: 3},
		{Timestamp: now.Add(4 * time.Second), RequestID: "r4", Profile: "auto:coding", Tier: string(TierQuality), SuggestedModel: "b", ActualModel: "fb", LatencyMS: 4},
	}
	for _, sample := range samples {
		r.Record(sample)
	}

	stats := r.Stats("", 20)
	require.Equal(t, 4, stats.Summary.Total)
	require.Equal(t, 4, stats.Summary.Buffered)
	require.Equal(t, 1, stats.Summary.DegradedCount)
	require.Equal(t, 2.5, stats.Summary.AvgLatencyMS)
	require.Equal(t, "2026-12-20T02:15:04Z", stats.Summary.LastSeenAt)
	require.Equal(t, map[string]int{"eco": 2, "balanced": 1, "quality": 1}, stats.Summary.TierCounts)
	require.Equal(t, []ShadowModelCount{{Model: "a", Count: 2}, {Model: "b", Count: 2}}, stats.Summary.SuggestedModels)
	require.Equal(t, []ShadowModelCount{{Model: "fb", Count: 3}, {Model: "fb2", Count: 1}}, stats.Summary.FallbackModels)
	require.Len(t, stats.Profiles, 2)
	require.Equal(t, "auto:coding", stats.Profiles[0].Profile)
	require.Equal(t, 3, stats.Profiles[0].Total)
	require.Equal(t, "auto:eco", stats.Profiles[1].Profile)
	require.Equal(t, 1, stats.Profiles[1].Total)
	require.Equal(t, []string{"r4", "r3", "r2", "r1"}, []string{stats.Recent[0].RequestID, stats.Recent[1].RequestID, stats.Recent[2].RequestID, stats.Recent[3].RequestID})

	filtered := r.Stats("auto:eco", 20)
	require.Equal(t, 1, filtered.Summary.Total)
	require.Equal(t, 1, filtered.Summary.Buffered)
	require.Equal(t, 0, filtered.Summary.DegradedCount)
	require.Equal(t, 3.0, filtered.Summary.AvgLatencyMS)
	require.Equal(t, "2026-12-20T02:15:03Z", filtered.Summary.LastSeenAt)
	require.Len(t, filtered.Recent, 1)
	require.Equal(t, "auto:eco", filtered.Recent[0].Profile)
	require.Len(t, filtered.Profiles, 2, "the profile list stays complete for the filter dropdown")

	unknown := r.Stats("auto:unknown", 20)
	require.Equal(t, 0, unknown.Summary.Total)
	require.Equal(t, 0, unknown.Summary.Buffered)
	require.Empty(t, unknown.Recent)
	require.Empty(t, unknown.Summary.LastSeenAt)
	require.Len(t, unknown.Profiles, 2)
}

func TestShadowRecorderReset(t *testing.T) {
	now, clock := shadowTestClock(t)
	r := newShadowRecorder(ShadowCapacity, clock)

	r.Record(ShadowSample{Timestamp: *now, RequestID: "r1", Profile: "auto:coding", Tier: string(TierEco), SuggestedModel: "a", ActualModel: "fb", LatencyMS: 1})
	r.Record(ShadowSample{Timestamp: *now, RequestID: "r2", Profile: "auto:eco", Tier: string(TierEco), SuggestedModel: "a", ActualModel: "fb", LatencyMS: 1})
	started := r.Stats("", 20).StartedAt

	*now = now.Add(time.Minute)
	resetAt := r.Reset("auto:eco")
	require.Equal(t, *now, resetAt)
	stats := r.Stats("", 20)
	require.Equal(t, 1, stats.Summary.Total)
	require.Equal(t, started, stats.StartedAt, "a per-profile reset keeps started_at")
	require.Len(t, stats.Profiles, 1)
	require.Equal(t, "auto:coding", stats.Profiles[0].Profile)
	require.Equal(t, 0, r.Stats("auto:eco", 20).Summary.Total)

	*now = now.Add(time.Minute)
	r.Reset("")
	stats = r.Stats("", 20)
	require.Equal(t, 0, stats.Summary.Total)
	require.Equal(t, 0, stats.Summary.Buffered)
	require.Empty(t, stats.Recent)
	require.Empty(t, stats.Profiles)
	require.Equal(t, "2026-12-20T02:17:00Z", stats.StartedAt, "a full reset refreshes started_at")
}

func TestShadowRecorderConcurrent(t *testing.T) {
	r := NewShadowRecorder()
	var wg sync.WaitGroup

	for w := 0; w < 8; w++ {
		wg.Add(1)
		go func(worker int) {
			defer wg.Done()
			for i := 0; i < 200; i++ {
				r.Record(ShadowSample{
					RequestID:      fmt.Sprintf("w%d-%d", worker, i),
					Profile:        "auto:coding",
					Tier:           string(TierEco),
					SuggestedModel: "a",
					ActualModel:    "fb",
					LatencyMS:      1,
				})
			}
		}(w)
	}
	for w := 0; w < 4; w++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := 0; i < 200; i++ {
				_ = r.Stats("", 20)
				_ = r.Stats("auto:coding", 100)
			}
		}()
	}
	for w := 0; w < 2; w++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := 0; i < 20; i++ {
				r.Reset("")
				r.Reset("auto:coding")
			}
		}()
	}
	wg.Wait()

	stats := r.Stats("", 20)
	require.LessOrEqual(t, stats.Summary.Buffered, ShadowCapacity)
	require.LessOrEqual(t, stats.Summary.Total, 8*200)
}

func TestShadowRecorderNilAndDefaultTimestamp(t *testing.T) {
	var nilRecorder *ShadowRecorder
	nilRecorder.Record(ShadowSample{})
	stats := nilRecorder.Stats("", 20)
	require.Equal(t, ShadowCapacity, stats.Capacity)
	require.Equal(t, 0, stats.Summary.Total)
	require.Empty(t, stats.Recent)
	require.False(t, nilRecorder.Reset("").IsZero())

	_, clock := shadowTestClock(t)
	r := newShadowRecorder(ShadowCapacity, clock)
	r.Record(ShadowSample{RequestID: "r1", Profile: "auto:coding", Tier: string(TierEco)})
	got := r.Stats("", 20)
	require.Len(t, got.Recent, 1)
	require.Equal(t, "2026-12-20T02:15:00Z", got.Recent[0].Timestamp)
}
