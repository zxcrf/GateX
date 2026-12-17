//go:build unit

package autorouter

import (
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func TestBreakerOpensAfterFailures(t *testing.T) {
	b := newBreaker(BreakerConfig{Failures: 3, OpenFor: 10 * time.Second, HalfOpenMax: 1})
	now := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	require.True(t, b.allow(now))
	b.failure(now)
	b.failure(now)
	require.True(t, b.allow(now), "still closed after 2 failures")
	b.failure(now)
	require.False(t, b.allow(now), "open after 3 failures")
	require.False(t, b.allow(now.Add(9*time.Second)))
	require.True(t, b.allow(now.Add(10*time.Second)), "half-open probe allowed")
	b.success(now.Add(10 * time.Second))
	require.True(t, b.allow(now.Add(10*time.Second)), "closed after probe success")
}

func TestBreakerHalfOpenMax(t *testing.T) {
	b := newBreaker(BreakerConfig{Failures: 1, OpenFor: time.Second, HalfOpenMax: 1})
	now := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	require.True(t, b.allow(now))
	b.failure(now)
	require.False(t, b.allow(now))
	require.True(t, b.allow(now.Add(time.Second)))
	require.False(t, b.allow(now.Add(time.Second)), "only one probe")
	b.success(now.Add(time.Second))
	require.True(t, b.allow(now.Add(time.Second)))
}

func TestBreakerHalfOpenProbeFailureReopens(t *testing.T) {
	b := newBreaker(BreakerConfig{Failures: 1, OpenFor: time.Second, HalfOpenMax: 1})
	now := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	require.True(t, b.allow(now))
	b.failure(now)
	require.True(t, b.allow(now.Add(time.Second)))
	b.failure(now.Add(time.Second))
	require.False(t, b.allow(now.Add(time.Second)))
	require.False(t, b.allow(now.Add(2*time.Second-time.Nanosecond)))
	require.True(t, b.allow(now.Add(2*time.Second)))
}

func TestBreakerSuccessResetsFailures(t *testing.T) {
	b := newBreaker(BreakerConfig{Failures: 3, OpenFor: time.Second, HalfOpenMax: 1})
	now := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	b.failure(now)
	b.failure(now)
	b.success(now)
	b.failure(now)
	b.failure(now)
	require.True(t, b.allow(now), "two failures after a success do not open")
	b.failure(now)
	require.False(t, b.allow(now))
}

func TestBreakerLateSuccessWhileOpenIgnored(t *testing.T) {
	b := newBreaker(BreakerConfig{Failures: 1, OpenFor: 10 * time.Second, HalfOpenMax: 1})
	now := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	b.failure(now)
	require.False(t, b.allow(now))
	b.success(now.Add(time.Second)) // late success while open
	require.False(t, b.allow(now.Add(time.Second)), "still open")
	require.True(t, b.allow(now.Add(10*time.Second)))
}
