package autorouter

import (
	"math"
	"sort"
	"sync"
	"time"
)

// ShadowCapacity is the fixed number of recent shadow samples kept in memory.
const ShadowCapacity = 500

// ShadowScope is the scope reported by the shadow-stats API: this instance's
// memory only (no database, no cross-instance aggregation).
const ShadowScope = "instance_memory"

// ShadowScopeCluster is the scope reported when the samples live in the shared
// Redis instance every replica reads.
const ShadowScopeCluster = "cluster_redis"

// ShadowStore receives real shadow-mode decisions and answers the observation
// endpoints. A nil store records nothing. Implementations must never block the
// request path in Record.
type ShadowStore interface {
	Record(sample ShadowSample)
	Stats(profile string, limit int) ShadowStats
	Reset(profile string) time.Time
	// Close flushes buffered samples and stops the background writer. It is
	// idempotent and safe on a nil receiver.
	Close() error
}

// NewMemoryShadowStore returns the per-instance in-memory shadow store. It is
// the fallback when Redis is not configured.
func NewMemoryShadowStore() *ShadowRecorder { return NewShadowRecorder() }

// ShadowSample is one real shadow-mode decision. It deliberately carries no
// prompt, message, API key or user identity.
type ShadowSample struct {
	Timestamp      time.Time
	RequestID      string
	Profile        string
	RequestedModel string
	Tier           string
	SuggestedModel string
	ActualModel    string
	Reason         string
	DegradedReason string
	LatencyMS      float64
}

// ShadowSampleView is the JSON shape of one recent sample.
type ShadowSampleView struct {
	Timestamp      string  `json:"timestamp"`
	RequestID      string  `json:"request_id"`
	Profile        string  `json:"profile"`
	RequestedModel string  `json:"requested_model"`
	Tier           string  `json:"tier"`
	SuggestedModel string  `json:"suggested_model"`
	ActualModel    string  `json:"actual_model"`
	Reason         string  `json:"reason"`
	DegradedReason string  `json:"degraded_reason"`
	LatencyMS      float64 `json:"latency_ms"`
}

// ShadowModelCount is one model and how many samples picked it.
type ShadowModelCount struct {
	Model string `json:"model"`
	Count int    `json:"count"`
}

// ShadowSummary is the aggregate of the selected scope (all profiles or one).
type ShadowSummary struct {
	Total           int                `json:"total"`
	Buffered        int                `json:"buffered"`
	AvgLatencyMS    float64            `json:"avg_latency_ms"`
	DegradedCount   int                `json:"degraded_count"`
	LastSeenAt      string             `json:"last_seen_at"`
	TierCounts      map[string]int     `json:"tier_counts"`
	SuggestedModels []ShadowModelCount `json:"suggested_models"`
	FallbackModels  []ShadowModelCount `json:"fallback_models"`
}

// ShadowProfileStats is one profile's aggregate.
type ShadowProfileStats struct {
	Profile       string         `json:"profile"`
	Total         int            `json:"total"`
	DegradedCount int            `json:"degraded_count"`
	TierCounts    map[string]int `json:"tier_counts"`
	LastSeenAt    string         `json:"last_seen_at"`
}

// ShadowStats is the answer of GET /admin/auto-router/shadow-stats.
type ShadowStats struct {
	Scope     string               `json:"scope"`
	Capacity  int                  `json:"capacity"`
	StartedAt string               `json:"started_at"`
	Summary   ShadowSummary        `json:"summary"`
	Profiles  []ShadowProfileStats `json:"profiles"`
	Recent    []ShadowSampleView   `json:"recent"`
}

type shadowProfileAgg struct {
	total      int
	degraded   int
	tierCounts map[string]int
	suggested  map[string]int
	fallback   map[string]int
	latencySum float64
	lastSeen   time.Time
}

func newShadowProfileAgg() *shadowProfileAgg {
	return &shadowProfileAgg{
		tierCounts: newTierCounts(),
		suggested:  map[string]int{},
		fallback:   map[string]int{},
	}
}

func newTierCounts() map[string]int {
	return map[string]int{
		string(TierEco):      0,
		string(TierBalanced): 0,
		string(TierQuality):  0,
	}
}

func (a *shadowProfileAgg) add(sample ShadowSample) {
	a.total++
	a.latencySum += sample.LatencyMS
	if sample.DegradedReason != "" {
		a.degraded++
	}
	a.tierCounts[sample.Tier]++
	if sample.SuggestedModel != "" {
		a.suggested[sample.SuggestedModel]++
	}
	if sample.ActualModel != "" {
		a.fallback[sample.ActualModel]++
	}
	if sample.Timestamp.After(a.lastSeen) {
		a.lastSeen = sample.Timestamp
	}
}

// ShadowRecorder keeps the most recent real shadow decisions in a fixed-size
// ring buffer plus aggregate counters. It is safe for concurrent use.
type ShadowRecorder struct {
	mu        sync.Mutex
	capacity  int
	startedAt time.Time
	now       func() time.Time
	buf       []ShadowSample
	head      int
	size      int
	profiles  map[string]*shadowProfileAgg
}

// NewShadowRecorder returns a recorder with the fixed 500-sample capacity.
func NewShadowRecorder() *ShadowRecorder {
	return newShadowRecorder(ShadowCapacity, time.Now)
}

func newShadowRecorder(capacity int, now func() time.Time) *ShadowRecorder {
	if capacity <= 0 {
		capacity = ShadowCapacity
	}
	if now == nil {
		now = time.Now
	}
	return &ShadowRecorder{
		capacity:  capacity,
		startedAt: now().UTC(),
		now:       now,
		buf:       make([]ShadowSample, capacity),
		profiles:  map[string]*shadowProfileAgg{},
	}
}

// Record appends one real shadow decision. A nil recorder is a no-op.
func (r *ShadowRecorder) Record(sample ShadowSample) {
	if r == nil {
		return
	}
	if sample.Timestamp.IsZero() {
		sample.Timestamp = r.now().UTC()
	} else {
		sample.Timestamp = sample.Timestamp.UTC()
	}

	r.mu.Lock()
	defer r.mu.Unlock()

	if r.size < r.capacity {
		r.buf[(r.head+r.size)%r.capacity] = sample
		r.size++
	} else {
		r.buf[r.head] = sample
		r.head = (r.head + 1) % r.capacity
	}

	agg := r.profiles[sample.Profile]
	if agg == nil {
		agg = newShadowProfileAgg()
		r.profiles[sample.Profile] = agg
	}
	agg.add(sample)
}

// Stats returns the aggregate and recent samples for one profile (empty: all).
// limit is clamped to [1, 100]; a non-positive limit means 20.
func (r *ShadowRecorder) Stats(profile string, limit int) ShadowStats {
	if limit <= 0 {
		limit = 20
	}
	if limit > 100 {
		limit = 100
	}
	if r == nil {
		return emptyShadowStats(limit)
	}

	r.mu.Lock()
	defer r.mu.Unlock()

	total, degraded, tierCounts, suggested, fallback, latencySum, lastSeen := r.summaryLocked(profile)
	avg := 0.0
	if total > 0 {
		avg = math.Round((latencySum/float64(total))*10) / 10
	}

	buffered := 0
	recent := make([]ShadowSampleView, 0, limit)
	for i := r.size - 1; i >= 0; i-- {
		sample := r.buf[(r.head+i)%r.capacity]
		if profile != "" && sample.Profile != profile {
			continue
		}
		buffered++
		if len(recent) < limit {
			recent = append(recent, shadowSampleView(sample))
		}
	}

	profiles := make([]ShadowProfileStats, 0, len(r.profiles))
	for name, agg := range r.profiles {
		profiles = append(profiles, ShadowProfileStats{
			Profile:       name,
			Total:         agg.total,
			DegradedCount: agg.degraded,
			TierCounts:    copyTierCounts(agg.tierCounts),
			LastSeenAt:    formatShadowTime(agg.lastSeen),
		})
	}
	sort.Slice(profiles, func(i, j int) bool { return profiles[i].Profile < profiles[j].Profile })

	return ShadowStats{
		Scope:     ShadowScope,
		Capacity:  r.capacity,
		StartedAt: formatShadowTime(r.startedAt),
		Summary: ShadowSummary{
			Total:           total,
			Buffered:        buffered,
			AvgLatencyMS:    avg,
			DegradedCount:   degraded,
			LastSeenAt:      formatShadowTime(lastSeen),
			TierCounts:      tierCounts,
			SuggestedModels: sortedModelCounts(suggested),
			FallbackModels:  sortedModelCounts(fallback),
		},
		Profiles: profiles,
		Recent:   recent,
	}
}

// Reset clears all samples (profile empty) or only one profile's samples and
// counters. It returns the time of the reset. A full reset also refreshes
// started_at; a per-profile reset keeps it.
func (r *ShadowRecorder) Reset(profile string) time.Time {
	if r == nil {
		return time.Now().UTC()
	}
	now := r.now().UTC()

	r.mu.Lock()
	defer r.mu.Unlock()

	if profile == "" {
		for i := range r.buf {
			r.buf[i] = ShadowSample{}
		}
		r.head = 0
		r.size = 0
		r.profiles = map[string]*shadowProfileAgg{}
		r.startedAt = now
		return now
	}

	delete(r.profiles, profile)
	kept := make([]ShadowSample, 0, r.size)
	for i := 0; i < r.size; i++ {
		sample := r.buf[(r.head+i)%r.capacity]
		if sample.Profile != profile {
			kept = append(kept, sample)
		}
	}
	for i := range r.buf {
		r.buf[i] = ShadowSample{}
	}
	copy(r.buf, kept)
	r.head = 0
	r.size = len(kept)
	return now
}

// Close implements ShadowStore. The in-memory recorder owns no background
// writer, so closing it only drops the samples.
func (r *ShadowRecorder) Close() error { return nil }

func (r *ShadowRecorder) summaryLocked(profile string) (total, degraded int, tierCounts map[string]int, suggested, fallback map[string]int, latencySum float64, lastSeen time.Time) {
	tierCounts = newTierCounts()
	suggested = map[string]int{}
	fallback = map[string]int{}

	add := func(agg *shadowProfileAgg) {
		total += agg.total
		degraded += agg.degraded
		latencySum += agg.latencySum
		for tier, count := range agg.tierCounts {
			tierCounts[tier] += count
		}
		for model, count := range agg.suggested {
			suggested[model] += count
		}
		for model, count := range agg.fallback {
			fallback[model] += count
		}
		if agg.lastSeen.After(lastSeen) {
			lastSeen = agg.lastSeen
		}
	}

	if profile != "" {
		if agg := r.profiles[profile]; agg != nil {
			add(agg)
		}
		return
	}
	for _, agg := range r.profiles {
		add(agg)
	}
	return
}

func emptyShadowStats(limit int) ShadowStats {
	_ = limit
	return ShadowStats{
		Scope:     ShadowScope,
		Capacity:  ShadowCapacity,
		StartedAt: "",
		Summary: ShadowSummary{
			TierCounts:      newTierCounts(),
			SuggestedModels: []ShadowModelCount{},
			FallbackModels:  []ShadowModelCount{},
		},
		Profiles: []ShadowProfileStats{},
		Recent:   []ShadowSampleView{},
	}
}

func shadowSampleView(sample ShadowSample) ShadowSampleView {
	return ShadowSampleView{
		Timestamp:      formatShadowTime(sample.Timestamp),
		RequestID:      sample.RequestID,
		Profile:        sample.Profile,
		RequestedModel: sample.RequestedModel,
		Tier:           sample.Tier,
		SuggestedModel: sample.SuggestedModel,
		ActualModel:    sample.ActualModel,
		Reason:         sample.Reason,
		DegradedReason: sample.DegradedReason,
		LatencyMS:      sample.LatencyMS,
	}
}

func formatShadowTime(t time.Time) string {
	if t.IsZero() {
		return ""
	}
	return t.UTC().Format(time.RFC3339)
}

func copyTierCounts(in map[string]int) map[string]int {
	out := newTierCounts()
	for tier, count := range in {
		out[tier] = count
	}
	return out
}

func sortedModelCounts(in map[string]int) []ShadowModelCount {
	out := make([]ShadowModelCount, 0, len(in))
	for model, count := range in {
		out = append(out, ShadowModelCount{Model: model, Count: count})
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Count != out[j].Count {
			return out[i].Count > out[j].Count
		}
		return out[i].Model < out[j].Model
	})
	return out
}
