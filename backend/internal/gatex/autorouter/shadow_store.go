package autorouter

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"math"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/redis/go-redis/v9"
)

// RedisShadowOptions tunes the Redis-backed shadow store.
type RedisShadowOptions struct {
	QueueSize  int           // default 4096: bounded Record channel
	BatchSize  int           // default 50: samples per pipeline
	FlushEvery time.Duration // default 200ms
	TTL        time.Duration // default 168h (7 days rolling)
	Capacity   int           // default ShadowCapacity (500)
	Now        func() time.Time
	Logger     *slog.Logger
	KeyPrefix  string // default "gatex:ar:shadow:"
}

// NewRedisShadowStore returns a cluster-shared store. rdb nil => memory store.
func NewRedisShadowStore(rdb *redis.Client, opt RedisShadowOptions) ShadowStore {
	if rdb == nil {
		return NewMemoryShadowStore()
	}
	return newRedisShadowStore(rdb, opt)
}

var _ ShadowStore = (*redisShadowStore)(nil)

type redisShadowStore struct {
	rdb *redis.Client
	opt RedisShadowOptions

	queue chan ShadowSample
	stop  chan struct{}
	done  chan struct{}

	dropped   atomic.Int64
	closeOnce sync.Once

	snapMu    sync.Mutex
	snapshots map[string]ShadowStats
}

func newRedisShadowStore(rdb *redis.Client, opt RedisShadowOptions) *redisShadowStore {
	if opt.QueueSize <= 0 {
		opt.QueueSize = 4096
	}
	if opt.BatchSize <= 0 {
		opt.BatchSize = 50
	}
	if opt.FlushEvery <= 0 {
		opt.FlushEvery = 200 * time.Millisecond
	}
	if opt.TTL <= 0 {
		opt.TTL = 168 * time.Hour
	}
	if opt.Capacity <= 0 {
		opt.Capacity = ShadowCapacity
	}
	if opt.Now == nil {
		opt.Now = time.Now
	}
	if opt.Logger == nil {
		opt.Logger = slog.New(slog.DiscardHandler)
	}
	if opt.KeyPrefix == "" {
		opt.KeyPrefix = "gatex:ar:shadow:"
	}

	s := &redisShadowStore{
		rdb:       rdb,
		opt:       opt,
		queue:     make(chan ShadowSample, opt.QueueSize),
		stop:      make(chan struct{}),
		done:      make(chan struct{}),
		snapshots: map[string]ShadowStats{},
	}
	go s.run()
	return s
}

func (s *redisShadowStore) samplesKey() string   { return s.opt.KeyPrefix + "samples" }
func (s *redisShadowStore) startedAtKey() string { return s.opt.KeyPrefix + "started_at" }
func (s *redisShadowStore) aggKey() string       { return s.opt.KeyPrefix + "agg" }

// Dropped reports how many samples were discarded because the queue was full
// or a Redis write failed. It exists for tests and diagnostics.
func (s *redisShadowStore) Dropped() int64 { return s.dropped.Load() }

// Record enqueues one sample without ever blocking the caller. A full queue
// drops the sample and bumps the dropped counter.
func (s *redisShadowStore) Record(sample ShadowSample) {
	if sample.Timestamp.IsZero() {
		sample.Timestamp = s.opt.Now().UTC()
	} else {
		sample.Timestamp = sample.Timestamp.UTC()
	}
	select {
	case s.queue <- sample:
	default:
		s.dropped.Add(1)
	}
}

func (s *redisShadowStore) run() {
	defer close(s.done)

	ticker := time.NewTicker(s.opt.FlushEvery)
	defer ticker.Stop()

	batch := make([]ShadowSample, 0, s.opt.BatchSize)
	flush := func() {
		if len(batch) == 0 {
			return
		}
		s.flush(batch)
		batch = batch[:0]
	}

	for {
		select {
		case sample := <-s.queue:
			batch = append(batch, sample)
			if len(batch) >= s.opt.BatchSize {
				flush()
			}
		case <-ticker.C:
			flush()
		case <-s.stop:
			// Drain whatever is queued and flush at most once.
			for {
				select {
				case sample := <-s.queue:
					batch = append(batch, sample)
				default:
					flush()
					return
				}
			}
		}
	}
}

func (s *redisShadowStore) flush(batch []ShadowSample) {
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()

	pipe := s.rdb.Pipeline()
	for _, sample := range batch {
		raw, err := json.Marshal(sample)
		if err != nil {
			s.dropped.Add(1)
			continue
		}
		// LPUSH in arrival (chronological) order keeps the newest at the head.
		pipe.LPush(ctx, s.samplesKey(), raw)
		s.addAggregate(pipe, ctx, sample)
	}
	pipe.LTrim(ctx, s.samplesKey(), 0, int64(s.opt.Capacity-1))
	pipe.Expire(ctx, s.samplesKey(), s.opt.TTL)
	pipe.Expire(ctx, s.aggKey(), s.opt.TTL)
	pipe.SetNX(ctx, s.startedAtKey(), s.opt.Now().UTC().Format(time.RFC3339), 0)

	if _, err := pipe.Exec(ctx); err != nil {
		s.dropped.Add(int64(len(batch)))
		s.opt.Logger.Warn("autorouter shadow store flush failed", slog.String("error", err.Error()))
	}
}

// addAggregate queues the shared aggregate Hash updates for one sample. The
// Hash keeps the true totals (the sample list is capped at Capacity) and is
// written in the same pipeline as the list so both stay consistent.
func (s *redisShadowStore) addAggregate(pipe redis.Pipeliner, ctx context.Context, sample ShadowSample) {
	degraded := int64(0)
	if sample.DegradedReason != "" {
		degraded = 1
	}
	ms := sample.Timestamp.UnixMilli()
	update := func(prefix string) {
		pipe.HIncrBy(ctx, s.aggKey(), prefix+"total", 1)
		pipe.HIncrBy(ctx, s.aggKey(), prefix+"degraded", degraded)
		pipe.HIncrByFloat(ctx, s.aggKey(), prefix+"latency_sum", sample.LatencyMS)
		pipe.HSet(ctx, s.aggKey(), prefix+"last_seen_ms", ms)
		pipe.HIncrBy(ctx, s.aggKey(), prefix+"tier|"+sample.Tier, 1)
		if sample.SuggestedModel != "" {
			pipe.HIncrBy(ctx, s.aggKey(), prefix+"suggested|"+sample.SuggestedModel, 1)
		}
		if sample.ActualModel != "" {
			pipe.HIncrBy(ctx, s.aggKey(), prefix+"fallback|"+sample.ActualModel, 1)
		}
	}
	update("")
	update("p|" + sample.Profile + "|")
}

// Stats reads the shared sample list and aggregates it. On a Redis read error
// it returns the last successful snapshot for this profile (or an empty result
// shaped like emptyShadowStats) while still reporting cluster_redis scope.
func (s *redisShadowStore) Stats(profile string, limit int) ShadowStats {
	if limit <= 0 {
		limit = 20
	}
	if limit > 100 {
		limit = 100
	}

	samples, startedAt, agg, err := s.load()
	if err != nil {
		s.opt.Logger.Warn("autorouter shadow store read failed", slog.String("error", err.Error()))
		return s.fallbackStats(profile, limit)
	}

	stats := s.buildStats(samples, startedAt, agg, profile, limit)
	s.storeSnapshot(profile, stats)
	return stats
}

func (s *redisShadowStore) load() ([]ShadowSample, time.Time, map[string]string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()

	pipe := s.rdb.Pipeline()
	rangeCmd := pipe.LRange(ctx, s.samplesKey(), 0, int64(s.opt.Capacity-1))
	startedCmd := pipe.Get(ctx, s.startedAtKey())
	aggCmd := pipe.HGetAll(ctx, s.aggKey())
	if _, err := pipe.Exec(ctx); err != nil && !errors.Is(err, redis.Nil) {
		return nil, time.Time{}, nil, err
	}

	raws, err := rangeCmd.Result()
	if err != nil {
		return nil, time.Time{}, nil, err
	}
	samples := make([]ShadowSample, 0, len(raws))
	for _, raw := range raws {
		var sample ShadowSample
		if json.Unmarshal([]byte(raw), &sample) != nil {
			continue
		}
		samples = append(samples, sample)
	}

	var startedAt time.Time
	if raw, err := startedCmd.Result(); err == nil {
		if t, err := time.Parse(time.RFC3339, raw); err == nil {
			startedAt = t
		}
	}
	agg, _ := aggCmd.Result()
	return samples, startedAt, agg, nil
}

func (s *redisShadowStore) buildStats(samples []ShadowSample, startedAt time.Time, agg map[string]string, profile string, limit int) ShadowStats {
	aggs := map[string]*shadowProfileAgg{}
	recent := make([]ShadowSampleView, 0, limit)
	buffered := 0

	for _, sample := range samples {
		pa := aggs[sample.Profile]
		if pa == nil {
			pa = newShadowProfileAgg()
			aggs[sample.Profile] = pa
		}
		pa.add(sample)

		if profile != "" && sample.Profile != profile {
			continue
		}
		buffered++
		if len(recent) < limit {
			recent = append(recent, shadowSampleView(sample))
		}
	}

	total, degraded := 0, 0
	tierCounts := newTierCounts()
	suggested := map[string]int{}
	fallback := map[string]int{}
	latencySum := 0.0
	var lastSeen time.Time

	add := func(pa *shadowProfileAgg) {
		total += pa.total
		degraded += pa.degraded
		latencySum += pa.latencySum
		for tier, count := range pa.tierCounts {
			tierCounts[tier] += count
		}
		for model, count := range pa.suggested {
			suggested[model] += count
		}
		for model, count := range pa.fallback {
			fallback[model] += count
		}
		if pa.lastSeen.After(lastSeen) {
			lastSeen = pa.lastSeen
		}
	}

	// The shared aggregate Hash keeps the true totals (the sample list is
	// capped at Capacity). Fall back to the list when the Hash is absent.
	usedAgg := false
	if len(agg) > 0 {
		prefix := ""
		if profile != "" {
			prefix = "p|" + profile + "|"
		}
		if t, d, tc, s, f, ls, lseen, ok := aggSummary(agg, prefix); ok {
			total, degraded, tierCounts, suggested, fallback, latencySum, lastSeen = t, d, tc, s, f, ls, lseen
			usedAgg = true
		}
	}
	if !usedAgg {
		if profile != "" {
			if pa := aggs[profile]; pa != nil {
				add(pa)
			}
		} else {
			for _, pa := range aggs {
				add(pa)
			}
		}
	}

	avg := 0.0
	if total > 0 {
		avg = math.Round((latencySum/float64(total))*10) / 10
	}

	profiles := profilesFromAgg(agg)
	if len(profiles) == 0 {
		profiles = make([]ShadowProfileStats, 0, len(aggs))
		for name, pa := range aggs {
			profiles = append(profiles, ShadowProfileStats{
				Profile:       name,
				Total:         pa.total,
				DegradedCount: pa.degraded,
				TierCounts:    copyTierCounts(pa.tierCounts),
				LastSeenAt:    formatShadowTime(pa.lastSeen),
			})
		}
		sort.Slice(profiles, func(i, j int) bool { return profiles[i].Profile < profiles[j].Profile })
	}

	return ShadowStats{
		Scope:     ShadowScopeCluster,
		Capacity:  s.opt.Capacity,
		StartedAt: formatShadowTime(startedAt),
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

func parseAggInt(agg map[string]string, key string) int {
	v, ok := agg[key]
	if !ok {
		return 0
	}
	n, _ := strconv.Atoi(v)
	return n
}

func parseAggFloat(agg map[string]string, key string) float64 {
	v, ok := agg[key]
	if !ok {
		return 0
	}
	f, _ := strconv.ParseFloat(v, 64)
	return f
}

func parseAggTime(agg map[string]string, key string) time.Time {
	v, ok := agg[key]
	if !ok {
		return time.Time{}
	}
	ms, err := strconv.ParseInt(v, 10, 64)
	if err != nil {
		return time.Time{}
	}
	return time.UnixMilli(ms).UTC()
}

// aggSummary reads one aggregate scope (global when prefix is "", otherwise
// "p|<profile>|") from the shared Hash. ok=false when the scope has no total.
func aggSummary(agg map[string]string, prefix string) (total, degraded int, tierCounts map[string]int, suggested, fallback map[string]int, latencySum float64, lastSeen time.Time, ok bool) {
	if _, exists := agg[prefix+"total"]; !exists {
		return 0, 0, nil, nil, nil, 0, time.Time{}, false
	}
	total = parseAggInt(agg, prefix+"total")
	degraded = parseAggInt(agg, prefix+"degraded")
	latencySum = parseAggFloat(agg, prefix+"latency_sum")
	lastSeen = parseAggTime(agg, prefix+"last_seen_ms")
	tierCounts = newTierCounts()
	for _, tier := range []string{string(TierEco), string(TierBalanced), string(TierQuality)} {
		tierCounts[tier] = parseAggInt(agg, prefix+"tier|"+tier)
	}
	suggested = map[string]int{}
	fallback = map[string]int{}
	for k, v := range agg {
		if prefix == "" && strings.HasPrefix(k, "p|") {
			continue
		}
		if !strings.HasPrefix(k, prefix) {
			continue
		}
		rest := strings.TrimPrefix(k, prefix)
		switch {
		case strings.HasPrefix(rest, "suggested|"):
			if n, err := strconv.Atoi(v); err == nil && n > 0 {
				suggested[strings.TrimPrefix(rest, "suggested|")] = n
			}
		case strings.HasPrefix(rest, "fallback|"):
			if n, err := strconv.Atoi(v); err == nil && n > 0 {
				fallback[strings.TrimPrefix(rest, "fallback|")] = n
			}
		}
	}
	return total, degraded, tierCounts, suggested, fallback, latencySum, lastSeen, true
}

// profilesFromAgg lists the per-profile aggregates stored in the shared Hash.
func profilesFromAgg(agg map[string]string) []ShadowProfileStats {
	names := map[string]struct{}{}
	for k := range agg {
		if !strings.HasPrefix(k, "p|") || !strings.HasSuffix(k, "|total") {
			continue
		}
		rest := strings.TrimPrefix(k, "p|")
		if i := strings.Index(rest, "|"); i > 0 {
			names[rest[:i]] = struct{}{}
		}
	}
	out := make([]ShadowProfileStats, 0, len(names))
	for name := range names {
		prefix := "p|" + name + "|"
		tierCounts := newTierCounts()
		for _, tier := range []string{string(TierEco), string(TierBalanced), string(TierQuality)} {
			tierCounts[tier] = parseAggInt(agg, prefix+"tier|"+tier)
		}
		out = append(out, ShadowProfileStats{
			Profile:       name,
			Total:         parseAggInt(agg, prefix+"total"),
			DegradedCount: parseAggInt(agg, prefix+"degraded"),
			TierCounts:    tierCounts,
			LastSeenAt:    formatShadowTime(parseAggTime(agg, prefix+"last_seen_ms")),
		})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Profile < out[j].Profile })
	return out
}

func (s *redisShadowStore) fallbackStats(profile string, limit int) ShadowStats {
	s.snapMu.Lock()
	cached, ok := s.snapshots[profile]
	s.snapMu.Unlock()
	if ok {
		return cached
	}
	stats := emptyShadowStats(limit)
	stats.Scope = ShadowScopeCluster
	stats.Capacity = s.opt.Capacity
	return stats
}

func (s *redisShadowStore) storeSnapshot(profile string, stats ShadowStats) {
	s.snapMu.Lock()
	s.snapshots[profile] = stats
	s.snapMu.Unlock()
}

func (s *redisShadowStore) clearSnapshots() {
	s.snapMu.Lock()
	s.snapshots = map[string]ShadowStats{}
	s.snapMu.Unlock()
}

// Reset clears all samples (profile empty) or only one profile's samples. A
// full reset also deletes started_at; a per-profile reset keeps it.
func (s *redisShadowStore) Reset(profile string) time.Time {
	now := s.opt.Now().UTC()
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()

	if profile == "" {
		if err := s.rdb.Del(ctx, s.samplesKey(), s.startedAtKey(), s.aggKey()).Err(); err != nil {
			s.opt.Logger.Warn("autorouter shadow store reset failed", slog.String("error", err.Error()))
		}
		s.clearSnapshots()
		return now
	}

	raws, err := s.rdb.LRange(ctx, s.samplesKey(), 0, int64(s.opt.Capacity-1)).Result()
	if err != nil {
		s.opt.Logger.Warn("autorouter shadow store reset read failed", slog.String("error", err.Error()))
		return now
	}

	// LRANGE returns newest first. RPUSH in that same order rebuilds the list
	// with the newest sample back at the head.
	kept := make([]interface{}, 0, len(raws))
	for _, raw := range raws {
		var sample ShadowSample
		if json.Unmarshal([]byte(raw), &sample) != nil {
			continue
		}
		if sample.Profile == profile {
			continue
		}
		kept = append(kept, raw)
	}

	pipe := s.rdb.Pipeline()
	pipe.Del(ctx, s.samplesKey())
	if len(kept) > 0 {
		pipe.RPush(ctx, s.samplesKey(), kept...)
		pipe.Expire(ctx, s.samplesKey(), s.opt.TTL)
	}
	if agg, err := s.rdb.HGetAll(ctx, s.aggKey()).Result(); err == nil && len(agg) > 0 {
		newAgg := subtractProfileAgg(agg, profile)
		pipe.Del(ctx, s.aggKey())
		if len(newAgg) > 0 {
			vals := make(map[string]interface{}, len(newAgg))
			for k, v := range newAgg {
				vals[k] = v
			}
			pipe.HSet(ctx, s.aggKey(), vals)
			pipe.Expire(ctx, s.aggKey(), s.opt.TTL)
		}
	}
	if _, err := pipe.Exec(ctx); err != nil {
		s.opt.Logger.Warn("autorouter shadow store reset write failed", slog.String("error", err.Error()))
	}
	s.clearSnapshots()
	return now
}

// subtractProfileAgg removes one profile's aggregate fields from the shared
// Hash and subtracts its counters from the global fields. The global
// last_seen_ms is recomputed from the remaining profiles.
func subtractProfileAgg(agg map[string]string, profile string) map[string]string {
	if len(agg) == 0 {
		return nil
	}
	prefix := "p|" + profile + "|"
	out := make(map[string]string, len(agg))
	for k, v := range agg {
		if strings.HasPrefix(k, prefix) {
			continue
		}
		out[k] = v
	}
	for k, v := range agg {
		if !strings.HasPrefix(k, prefix) {
			continue
		}
		suffix := strings.TrimPrefix(k, prefix)
		if suffix == "last_seen_ms" {
			continue
		}
		globalKey := suffix
		if _, ok := out[globalKey]; !ok {
			continue
		}
		switch {
		case suffix == "total" || suffix == "degraded" ||
			strings.HasPrefix(suffix, "tier|") ||
			strings.HasPrefix(suffix, "suggested|") ||
			strings.HasPrefix(suffix, "fallback|"):
			pv, _ := strconv.Atoi(v)
			gv, _ := strconv.Atoi(out[globalKey])
			if nv := gv - pv; nv > 0 {
				out[globalKey] = strconv.Itoa(nv)
			} else {
				delete(out, globalKey)
			}
		case suffix == "latency_sum":
			pv, _ := strconv.ParseFloat(v, 64)
			gv, _ := strconv.ParseFloat(out[globalKey], 64)
			if nv := gv - pv; nv > 0 {
				out[globalKey] = strconv.FormatFloat(nv, 'f', -1, 64)
			} else {
				delete(out, globalKey)
			}
		}
	}
	var maxMs int64
	for k, v := range out {
		if !strings.HasPrefix(k, "p|") || !strings.HasSuffix(k, "|last_seen_ms") {
			continue
		}
		if ms, err := strconv.ParseInt(v, 10, 64); err == nil && ms > maxMs {
			maxMs = ms
		}
	}
	if maxMs > 0 {
		out["last_seen_ms"] = strconv.FormatInt(maxMs, 10)
	} else {
		delete(out, "last_seen_ms")
	}
	return out
}

// Close stops the background writer and flushes the remaining queued samples
// at most once. It is idempotent and never blocks indefinitely.
func (s *redisShadowStore) Close() error {
	s.closeOnce.Do(func() {
		close(s.stop)
		select {
		case <-s.done:
		case <-time.After(2 * time.Second):
		}
	})
	return nil
}
