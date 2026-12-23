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

func (s *redisShadowStore) profilesKey() string  { return s.opt.KeyPrefix + "profiles" }
func (s *redisShadowStore) startedAtKey() string { return s.opt.KeyPrefix + "started_at" }
func (s *redisShadowStore) profileSamplesKey(profile string) string {
	return s.opt.KeyPrefix + "samples:p:" + profile
}
func (s *redisShadowStore) profileAggKey(profile string) string {
	return s.opt.KeyPrefix + "agg:p:" + profile
}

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
	touched := make(map[string]struct{}, 4)
	enqueued := 0
	for _, sample := range batch {
		raw, err := json.Marshal(sample)
		if err != nil {
			s.dropped.Add(1)
			continue
		}
		enqueued++
		touched[sample.Profile] = struct{}{}
		pipe.SAdd(ctx, s.profilesKey(), sample.Profile)
		// LPUSH in arrival (chronological) order keeps the newest at the head.
		pipe.LPush(ctx, s.profileSamplesKey(sample.Profile), raw)
		s.addProfileAggregate(pipe, ctx, sample)
	}
	if enqueued == 0 {
		return
	}
	for profile := range touched {
		pipe.LTrim(ctx, s.profileSamplesKey(profile), 0, int64(s.opt.Capacity-1))
		pipe.Expire(ctx, s.profileSamplesKey(profile), s.opt.TTL)
		pipe.Expire(ctx, s.profileAggKey(profile), s.opt.TTL)
	}
	pipe.Expire(ctx, s.profilesKey(), s.opt.TTL)
	pipe.SetNX(ctx, s.startedAtKey(), s.opt.Now().UTC().Format(time.RFC3339), 0)

	if _, err := pipe.Exec(ctx); err != nil {
		s.dropped.Add(int64(enqueued))
		s.opt.Logger.Warn("autorouter shadow store flush failed", slog.String("error", err.Error()))
	}
}

// addProfileAggregate queues per-profile aggregate Hash updates for one sample.
// Keeping each profile in its own Hash avoids cross-profile contention and
// lets single-profile Reset delete keys atomically without read-modify-write.
func (s *redisShadowStore) addProfileAggregate(pipe redis.Pipeliner, ctx context.Context, sample ShadowSample) {
	aggKey := s.profileAggKey(sample.Profile)
	degraded := int64(0)
	if sample.DegradedReason != "" {
		degraded = 1
	}
	pipe.HIncrBy(ctx, aggKey, "total", 1)
	pipe.HIncrBy(ctx, aggKey, "degraded", degraded)
	pipe.HIncrByFloat(ctx, aggKey, "latency_sum", sample.LatencyMS)
	pipe.HSet(ctx, aggKey, "last_seen_ms", sample.Timestamp.UnixMilli())
	pipe.HIncrBy(ctx, aggKey, "tier|"+sample.Tier, 1)
	if sample.SuggestedModel != "" {
		pipe.HIncrBy(ctx, aggKey, "suggested|"+sample.SuggestedModel, 1)
	}
	if sample.ActualModel != "" {
		pipe.HIncrBy(ctx, aggKey, "fallback|"+sample.ActualModel, 1)
	}
}

// Stats reads per-profile Redis keys and aggregates them. On a Redis read error
// it returns the last successful snapshot for this profile (or an empty result
// shaped like emptyShadowStats) while still reporting cluster_redis scope.
func (s *redisShadowStore) Stats(profile string, limit int) ShadowStats {
	if limit <= 0 {
		limit = 20
	}
	if limit > 100 {
		limit = 100
	}

	stats, err := s.loadAndBuild(profile, limit)
	if err != nil {
		s.opt.Logger.Warn("autorouter shadow store read failed", slog.String("error", err.Error()))
		return s.fallbackStats(profile, limit)
	}
	s.storeSnapshot(profile, stats)
	return stats
}

type profileLoadCmds struct {
	aggCmd   *redis.MapStringStringCmd
	lenCmd   *redis.IntCmd
	rangeCmd *redis.StringSliceCmd
}

func (s *redisShadowStore) loadAndBuild(profile string, limit int) (ShadowStats, error) {
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()

	metaPipe := s.rdb.Pipeline()
	membersCmd := metaPipe.SMembers(ctx, s.profilesKey())
	startedCmd := metaPipe.Get(ctx, s.startedAtKey())
	if _, err := metaPipe.Exec(ctx); err != nil && !errors.Is(err, redis.Nil) {
		return ShadowStats{}, err
	}
	members, err := membersCmd.Result()
	if err != nil && !errors.Is(err, redis.Nil) {
		return ShadowStats{}, err
	}
	var startedAt time.Time
	if raw, err := startedCmd.Result(); err == nil {
		if t, err := time.Parse(time.RFC3339, raw); err == nil {
			startedAt = t
		}
	}
	if len(members) == 0 {
		stats := emptyShadowStats(limit)
		stats.Scope = ShadowScopeCluster
		stats.Capacity = s.opt.Capacity
		stats.StartedAt = formatShadowTime(startedAt)
		return stats, nil
	}
	sort.Strings(members)

	dataPipe := s.rdb.Pipeline()
	cmds := make(map[string]profileLoadCmds, len(members))
	for _, p := range members {
		pc := profileLoadCmds{
			aggCmd: dataPipe.HGetAll(ctx, s.profileAggKey(p)),
		}
		if profile == "" || p == profile {
			pc.lenCmd = dataPipe.LLen(ctx, s.profileSamplesKey(p))
			pc.rangeCmd = dataPipe.LRange(ctx, s.profileSamplesKey(p), 0, int64(limit-1))
		}
		cmds[p] = pc
	}
	if _, err := dataPipe.Exec(ctx); err != nil && !errors.Is(err, redis.Nil) {
		return ShadowStats{}, err
	}

	profiles := make([]ShadowProfileStats, 0, len(members))
	recentSamples := make([]ShadowSample, 0, limit)
	total, degraded, buffered := 0, 0, 0
	tierCounts := newTierCounts()
	suggested := map[string]int{}
	fallback := map[string]int{}
	latencySum := 0.0
	var lastSeen time.Time

	for _, p := range members {
		pc := cmds[p]
		agg, _ := pc.aggCmd.Result()
		var listLen int
		var samples []ShadowSample
		if pc.lenCmd != nil {
			n, _ := pc.lenCmd.Result()
			listLen = int(n)
		}
		if pc.rangeCmd != nil {
			raws, _ := pc.rangeCmd.Result()
			samples = make([]ShadowSample, 0, len(raws))
			for _, raw := range raws {
				var sample ShadowSample
				if json.Unmarshal([]byte(raw), &sample) != nil {
					continue
				}
				samples = append(samples, sample)
			}
		}

		pt, pd, ptc, ps, pf, pls, plseen, hasAgg := aggSummary(agg, "")
		if !hasAgg && listLen == 0 && len(samples) == 0 {
			continue
		}
		if !hasAgg {
			pa := newShadowProfileAgg()
			for _, sample := range samples {
				pa.add(sample)
			}
			pt, pd, ptc, ps, pf, pls, plseen = pa.total, pa.degraded, pa.tierCounts, pa.suggested, pa.fallback, pa.latencySum, pa.lastSeen
		}
		if pt == 0 && listLen == 0 {
			continue
		}

		profiles = append(profiles, ShadowProfileStats{
			Profile:       p,
			Total:         pt,
			DegradedCount: pd,
			TierCounts:    copyTierCounts(ptc),
			LastSeenAt:    formatShadowTime(plseen),
		})

		if profile != "" && p != profile {
			continue
		}
		total += pt
		degraded += pd
		buffered += listLen
		latencySum += pls
		for tier, count := range ptc {
			tierCounts[tier] += count
		}
		for model, count := range ps {
			suggested[model] += count
		}
		for model, count := range pf {
			fallback[model] += count
		}
		if plseen.After(lastSeen) {
			lastSeen = plseen
		}
		recentSamples = append(recentSamples, samples...)
	}

	sort.SliceStable(recentSamples, func(i, j int) bool {
		return recentSamples[i].Timestamp.After(recentSamples[j].Timestamp)
	})
	if len(recentSamples) > limit {
		recentSamples = recentSamples[:limit]
	}
	recent := make([]ShadowSampleView, 0, len(recentSamples))
	for _, sample := range recentSamples {
		recent = append(recent, shadowSampleView(sample))
	}

	avg := 0.0
	if total > 0 {
		avg = math.Round((latencySum/float64(total))*10) / 10
	}
	capacity := s.opt.Capacity
	if profile == "" && len(profiles) > 1 {
		capacity = s.opt.Capacity * len(profiles)
	}

	return ShadowStats{
		Scope:     ShadowScopeCluster,
		Capacity:  capacity,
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
	}, nil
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

// aggSummary reads one profile's aggregate Hash. ok=false when the Hash has no
// total field.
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

// Reset clears all samples (profile empty) or only one profile's samples.
// Each Redis key is deleted individually in a pipeline so Reset stays atomic
// per profile without read-modify-write races and stays compatible with Redis
// Cluster. A full reset also deletes started_at; a per-profile reset keeps it.
func (s *redisShadowStore) Reset(profile string) time.Time {
	now := s.opt.Now().UTC()
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()

	if profile == "" {
		members, err := s.rdb.SMembers(ctx, s.profilesKey()).Result()
		if err != nil && !errors.Is(err, redis.Nil) {
			s.opt.Logger.Warn("autorouter shadow store reset read failed", slog.String("error", err.Error()))
		}
		pipe := s.rdb.Pipeline()
		pipe.Del(ctx, s.startedAtKey())
		pipe.Del(ctx, s.profilesKey())
		for _, p := range members {
			pipe.Del(ctx, s.profileSamplesKey(p))
			pipe.Del(ctx, s.profileAggKey(p))
		}
		if _, err := pipe.Exec(ctx); err != nil {
			s.opt.Logger.Warn("autorouter shadow store reset failed", slog.String("error", err.Error()))
		}
		s.clearSnapshots()
		return now
	}

	pipe := s.rdb.Pipeline()
	pipe.Del(ctx, s.profileSamplesKey(profile))
	pipe.Del(ctx, s.profileAggKey(profile))
	pipe.SRem(ctx, s.profilesKey(), profile)
	if _, err := pipe.Exec(ctx); err != nil {
		s.opt.Logger.Warn("autorouter shadow store reset write failed", slog.String("error", err.Error()))
	}
	s.clearSnapshots()
	return now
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
