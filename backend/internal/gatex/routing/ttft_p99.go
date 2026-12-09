package routing

import (
	"math"
	"sort"
	"sync"
	"time"
)

// NormalizeTTFTWindow aligns sample freshness against Redis server time (when
// available), keeps the last raw measurement for half-open detection, trims
// samples outside the 15-minute window (max 500), and computes current &
// baseline (pre-burst) P99 percentiles.
func NormalizeTTFTWindow(h AccountHealth, now time.Time) AccountHealth {
	if len(h.TTFTWindow) > 0 {
		last := h.TTFTWindow[len(h.TTFTWindow)-1]
		h.TTFTLatestRecordedAtMs = last.RecordedAtMs
		h.TTFTLatestMs = last.TTFTMs
	}
	refNow := alignedNow(h, now)
	nowMs := refNow.UnixMilli()
	samples := make([]TTFTWindowSample, 0, len(h.TTFTWindow))
	for _, s := range h.TTFTWindow {
		if s.RecordedAtMs > 0 && s.RecordedAtMs <= nowMs && nowMs-s.RecordedAtMs <= DefaultTTFTP99WindowMs && s.TTFTMs > 0 {
			samples = append(samples, s)
		}
	}
	if len(samples) > MaxTTFTWindowSamples {
		samples = samples[len(samples)-MaxTTFTWindowSamples:]
	}
	h.TTFTWindow = samples
	h.TTFTWindowSamples = len(samples)
	h.TTFTP99Ms, h.TTFTPrevP99Ms = 0, 0
	if len(samples) > 0 {
		latest := samples[len(samples)-1]
		h.TTFTLatestMs = latest.TTFTMs
		h.TTFTLatestRecordedAtMs = latest.RecordedAtMs
		h.TTFTP99Ms = ttftPercentile(samples, 0.99)
		if len(samples) > DefaultTTFTP99ConsecutiveBreaches {
			h.TTFTPrevP99Ms = ttftPercentile(samples[:len(samples)-DefaultTTFTP99ConsecutiveBreaches], 0.99)
		} else if len(samples) > 1 {
			h.TTFTPrevP99Ms = ttftPercentile(samples[:len(samples)-1], 0.99)
		}
	}
	return h
}

func alignedNow(h AccountHealth, now time.Time) time.Time {
	if !h.ObservedAt.IsZero() && !h.ReadAt.IsZero() {
		elapsed := now.Sub(h.ReadAt)
		if elapsed < 0 {
			elapsed = 0
		}
		return h.ObservedAt.Add(elapsed)
	}
	return now
}

func ttftPercentile(samples []TTFTWindowSample, q float64) float64 {
	if len(samples) == 0 {
		return 0
	}
	vals := make([]float64, len(samples))
	for i, s := range samples {
		vals[i] = s.TTFTMs
	}
	sort.Float64s(vals)
	pos := float64(len(vals)-1) * q
	lo := int(pos)
	if lo+1 >= len(vals) {
		return vals[lo]
	}
	return vals[lo] + (vals[lo+1]-vals[lo])*(pos-float64(lo))
}

func effectiveLatestTTFT(h AccountHealth, now time.Time) (float64, int64) {
	refNow := alignedNow(h, now)
	age := refNow.UnixMilli() - h.TTFTLatestRecordedAtMs
	if h.TTFTLatestRecordedAtMs <= 0 || age < 0 || age > DefaultTTFTFreshnessMs {
		return 0, age
	}
	return h.TTFTLatestMs, age
}

func dynamicTTFTP99Threshold(prevP99 float64) float64 {
	if prevP99 <= 0 {
		return 0
	}
	return math.Max(prevP99*DefaultTTFTP99DynamicRatio, prevP99+DefaultTTFTP99DynamicBufferMs)
}

func trailingTTFTBreaches(samples []TTFTWindowSample, threshold float64, need int) bool {
	if need <= 0 || threshold <= 0 || len(samples) < need {
		return false
	}
	for _, s := range samples[len(samples)-need:] {
		if s.TTFTMs <= threshold {
			return false
		}
	}
	return true
}

// TTFTP99Threshold returns the active TTFT threshold and whether the window has
// enough fresh samples to enforce it.
func TTFTP99Threshold(configuredMs int, h AccountHealth, now time.Time) (float64, bool) {
	h = NormalizeTTFTWindow(h, now)
	latest, _ := effectiveLatestTTFT(h, now)
	valid := h.TTFTWindowSamples >= DefaultTTFTP99ConsecutiveBreaches && latest > 0
	if configuredMs > 0 {
		return float64(configuredMs), valid
	}
	minTotal := DefaultTTFTP99MinSamples + DefaultTTFTP99ConsecutiveBreaches
	return dynamicTTFTP99Threshold(h.TTFTPrevP99Ms), valid && h.TTFTWindowSamples >= minTotal && h.TTFTPrevP99Ms > 0
}

// TTFTP99Exceeded reports whether the account currently has consecutive trailing
// TTFT samples exceeding its threshold.
func TTFTP99Exceeded(configuredMs int, h AccountHealth, now time.Time) bool {
	h = NormalizeTTFTWindow(h, now)
	threshold, valid := TTFTP99Threshold(configuredMs, h, now)
	return valid && trailingTTFTBreaches(h.TTFTWindow, threshold, DefaultTTFTP99ConsecutiveBreaches)
}

// TTFTP99HalfOpen reports whether a previously exceeded account's latest sample
// has aged past the 2-minute freshness window and should admit a single half-open probe.
func TTFTP99HalfOpen(configuredMs int, h AccountHealth, now time.Time) bool {
	h = NormalizeTTFTWindow(h, now)
	if h.TTFTLatestRecordedAtMs <= 0 || h.TTFTLatestMs <= 0 {
		return false
	}
	latest, age := effectiveLatestTTFT(h, now)
	if latest > 0 || age <= DefaultTTFTFreshnessMs {
		return false
	}
	if configuredMs > 0 {
		return trailingTTFTBreaches(h.TTFTWindow, float64(configuredMs), DefaultTTFTP99ConsecutiveBreaches)
	}
	minTotal := DefaultTTFTP99MinSamples + DefaultTTFTP99ConsecutiveBreaches
	if h.TTFTWindowSamples < minTotal || h.TTFTPrevP99Ms <= 0 {
		return false
	}
	return trailingTTFTBreaches(h.TTFTWindow, dynamicTTFTP99Threshold(h.TTFTPrevP99Ms), DefaultTTFTP99ConsecutiveBreaches)
}

// ProbeLeaseManager enforces single-flight half-open probing per account (with
// a 2-minute lease ceiling to avoid wedged leases).
type ProbeLeaseManager struct {
	mu     sync.Mutex
	leases map[int64]time.Time
	ttl    time.Duration
}

// NewProbeLeaseManager returns a probe lease manager with the standard 2m TTL.
func NewProbeLeaseManager() *ProbeLeaseManager {
	return &ProbeLeaseManager{
		leases: make(map[int64]time.Time),
		ttl:    time.Duration(DefaultHalfOpenLeaseSec) * time.Second,
	}
}

// TryClaim attempts to acquire the single half-open probe lease for accountID.
func (m *ProbeLeaseManager) TryClaim(accountID int64, now time.Time) bool {
	if m == nil || accountID <= 0 {
		return false
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if exp, ok := m.leases[accountID]; ok && now.Before(exp) {
		return false
	}
	m.leases[accountID] = now.Add(m.ttl)
	return true
}

// Release releases a previously claimed probe lease.
func (m *ProbeLeaseManager) Release(accountID int64) {
	if m == nil || accountID <= 0 {
		return
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	delete(m.leases, accountID)
}

// TTFTP99Decision captures the outcome of evaluating primary candidates against
// their TTFT P99 health.
type TTFTP99Decision struct {
	ExcludedIDs        map[int64]struct{}
	OverflowToFallback bool
	ProbeClaimedIDs    []int64
	RescuePrimaryIDs   []int64
}

// EvaluateTTFTP99 inspects all primary candidates for TTFT P99 health:
//   - While any primary account is healthy (or unobserved, or claims a half-open
//     probe), OverflowToFallback=false keeps traffic inside primary accounts and
//     excludes exceeded primary accounts.
//   - Only when EVERY eligible primary account has exceeded (and none claimed a
//     half-open probe) does OverflowToFallback=true open same-model fallback
//     sources, keeping the exceeded primary IDs in RescuePrimaryIDs for rescue.
func EvaluateTTFTP99(
	primaryCandidates []Candidate,
	providers map[int64]ProviderAttr,
	health map[int64]AccountHealth,
	healthReadable bool,
	probes *ProbeLeaseManager,
	now time.Time,
) TTFTP99Decision {
	if len(primaryCandidates) == 0 {
		return TTFTP99Decision{}
	}
	// If Redis health read failed, fail-open inside the primary pool: never
	// blindly spill onto fallback sources on transient Redis errors.
	if !healthReadable {
		return TTFTP99Decision{}
	}

	excluded := make(map[int64]struct{})
	var probeClaimed []int64
	var blockedIDs []int64
	allExceeded := true

	for _, c := range primaryCandidates {
		h, observed := health[c.AccountID]
		if !observed || !h.Found {
			allExceeded = false
			continue
		}
		threshold := 0
		if attr, ok := providers[c.AccountID]; ok {
			threshold = attr.TTFTP99ThresholdMs
		}
		if TTFTP99HalfOpen(threshold, h, now) {
			if probes != nil && probes.TryClaim(c.AccountID, now) {
				probeClaimed = append(probeClaimed, c.AccountID)
				allExceeded = false
				continue
			}
			excluded[c.AccountID] = struct{}{}
			blockedIDs = append(blockedIDs, c.AccountID)
			continue
		}
		if TTFTP99Exceeded(threshold, h, now) {
			excluded[c.AccountID] = struct{}{}
			blockedIDs = append(blockedIDs, c.AccountID)
			continue
		}
		allExceeded = false
	}

	if allExceeded && len(blockedIDs) > 0 && len(probeClaimed) == 0 {
		return TTFTP99Decision{
			ExcludedIDs:        excluded,
			OverflowToFallback: true,
			RescuePrimaryIDs:   blockedIDs,
		}
	}

	return TTFTP99Decision{
		ExcludedIDs:        excluded,
		OverflowToFallback: false,
		ProbeClaimedIDs:    probeClaimed,
	}
}
