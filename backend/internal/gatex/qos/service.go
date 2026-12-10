package qos

import (
	"context"
	"database/sql"
	"fmt"
	"log/slog"
	"os"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/redis/go-redis/v9"
	"golang.org/x/sync/singleflight"

	"github.com/Wei-Shaw/sub2api/internal/gatex/routing"
)

const (
	versionKey    = "gatex:qos:version"
	changeTimeout = 5 * time.Second
)

// Options tune the QoS snapshot refresh, Redis admit bounds, and capacity debounce.
type Options struct {
	PollInterval              time.Duration
	RefreshInterval           time.Duration
	CapacityReconcileInterval time.Duration
	CapacityUpDebounce        time.Duration
	AdmitTimeout              time.Duration
	LeaseTTL                  time.Duration
	HeartbeatInterval         time.Duration
	WakeupPollInterval        time.Duration
	WaitLivenessTTL           time.Duration
	MetricsCacheTTL           time.Duration
	Now                       func() time.Time
	Logger                    *slog.Logger
}

func (o *Options) defaults() {
	if o.PollInterval <= 0 {
		o.PollInterval = DefaultPollInterval
	}
	if o.RefreshInterval <= 0 {
		o.RefreshInterval = DefaultRefreshInterval
	}
	if o.CapacityReconcileInterval <= 0 {
		o.CapacityReconcileInterval = DefaultCapacityReconcileInterval
	}
	if o.CapacityUpDebounce <= 0 {
		o.CapacityUpDebounce = DefaultCapacityUpDebounce
	}
	if o.AdmitTimeout <= 0 {
		o.AdmitTimeout = DefaultAdmitTimeout
	}
	if o.LeaseTTL <= 0 {
		o.LeaseTTL = DefaultLeaseTTL
	}
	if o.HeartbeatInterval <= 0 {
		o.HeartbeatInterval = DefaultHeartbeatInterval
	}
	if o.WakeupPollInterval <= 0 {
		o.WakeupPollInterval = DefaultWakeupPoll
	}
	if o.WaitLivenessTTL <= 0 {
		o.WaitLivenessTTL = DefaultWaitLivenessTTL
	}
	if o.MetricsCacheTTL == 0 {
		o.MetricsCacheTTL = DefaultMetricsCacheTTL
	}
	if o.Now == nil {
		o.Now = time.Now
	}
	if o.Logger == nil {
		o.Logger = slog.Default()
	}
}

// Service manages GateX scenario concurrency queues, templates, VIP flags,
// per-model capacity tracking, and runtime slot admission.
type Service struct {
	st     *pgStore
	rdb    *redis.Client
	hot    *redis.Client
	ownHot *redis.Client
	opt    Options
	log    *slog.Logger

	snap       atomic.Pointer[Snapshot]
	capTracker *CapacityTracker
	metrics    *metricsRegistry
	wakeup     *wakeupHub

	reloadMu    sync.Mutex
	seenVersion string

	knownQueuesMu sync.RWMutex
	knownQueues   map[string][]int64
	metaVer       atomic.Int64

	cleanupCh   chan cleanupTask
	cleanupCtx  context.Context
	cleanupStop context.CancelFunc
	cleanupOnce sync.Once
	cleanupWg   sync.WaitGroup

	liveCacheMu   sync.RWMutex
	liveCacheAt   time.Time
	liveCacheVer  int64
	liveCacheKey  string
	liveCacheData map[string]modelLiveCounts
	liveSF        singleflight.Group

	sweepMu     sync.Mutex
	lastSweepMs map[string]int64

	instanceID string
	seq        atomic.Uint64
	warnAt     atomic.Int64
	warnSkip   atomic.Int64

	cancel context.CancelFunc
	done   chan struct{}
}

// New constructs a QoS Service. DB and Redis are optional in isolated unit tests.
func New(db *sql.DB, rdb *redis.Client, opt Options) *Service {
	opt.defaults()
	hot, own := cloneContextRedisClient(rdb)
	cleanupCtx, cleanupStop := context.WithCancel(context.Background())
	s := &Service{
		st:          newPGStore(db),
		rdb:         rdb,
		hot:         hot,
		ownHot:      own,
		opt:         opt,
		log:         opt.Logger,
		capTracker:  NewCapacityTracker(opt.CapacityUpDebounce, opt.Now),
		metrics:     newMetricsRegistry(),
		knownQueues: make(map[string][]int64),
		cleanupCh:   make(chan cleanupTask, 4096),
		cleanupCtx:  cleanupCtx,
		cleanupStop: cleanupStop,
		lastSweepMs: make(map[string]int64),
		instanceID:  fmt.Sprintf("qos-%d-%d", os.Getpid(), opt.Now().UnixNano()),
	}
	s.snap.Store(newEmptySnapshot())
	s.wakeup = newWakeupHub(rdb, s.instanceID, opt.Logger, func(rctx context.Context) {
		if err := s.Reload(rctx); err != nil && s.st.db != nil {
			s.log.Warn("gatex qos: config reload from pubsub failed", "error", err)
		}
	})
	return s
}

// Start loads initial config, starts Pub/Sub wakeups and background refresh loops.
func (s *Service) Start(ctx context.Context) {
	if s == nil {
		return
	}
	s.startCleanupWorkers()
	if s.st.db != nil {
		if err := s.Reload(ctx); err != nil {
			s.log.Error("gatex qos: initial snapshot load failed; defaulting to off until reload", "error", err)
		}
	}
	s.wakeup.Start()
	if s.st.db == nil {
		return
	}
	bg, cancel := context.WithCancel(context.Background())
	s.cancel = cancel
	s.done = make(chan struct{})
	go s.loop(bg)
}

// Stop halts background loops, closes Pub/Sub, drains bounded cleanup retries, and closes owned Redis client.
func (s *Service) Stop(ctx context.Context) {
	if s == nil {
		return
	}
	if s.cancel != nil {
		s.cancel()
		select {
		case <-s.done:
		case <-ctx.Done():
		}
	}
	s.wakeup.Stop(ctx)
	if s.cleanupStop != nil {
		s.cleanupStop()
		cleanupDone := make(chan struct{})
		go func() {
			s.cleanupWg.Wait()
			close(cleanupDone)
		}()
		select {
		case <-cleanupDone:
		case <-ctx.Done():
		}
	}
	if s.ownHot != nil {
		_ = s.ownHot.Close()
	}
}

func (s *Service) loop(ctx context.Context) {
	defer close(s.done)
	poll := time.NewTicker(s.opt.PollInterval)
	defer poll.Stop()
	lastReload := s.opt.Now()
	lastCap := s.opt.Now()
	for {
		select {
		case <-ctx.Done():
			return
		case <-poll.C:
		}
		now := s.opt.Now()
		dueReload := now.Sub(lastReload) >= s.opt.RefreshInterval
		if !dueReload && s.hot != nil {
			rctx, cancel := context.WithTimeout(ctx, time.Second)
			v, err := s.hot.Get(rctx, versionKey).Result()
			cancel()
			if err == nil || err == redis.Nil {
				s.reloadMu.Lock()
				dueReload = v != s.seenVersion
				s.reloadMu.Unlock()
			}
		}
		if dueReload {
			if err := s.Reload(ctx); err != nil {
				if ctx.Err() == nil {
					s.log.Warn("gatex qos: snapshot reload failed", "error", err)
				}
				continue
			}
			lastReload = now
			lastCap = now
			continue
		}
		if now.Sub(lastCap) >= s.opt.CapacityReconcileInterval {
			s.reconcileCapacities(ctx)
			lastCap = now
		}
	}
}

// Reload loads a repeatable-read snapshot from PostgreSQL, updates capacity tracking,
// and synchronizes Redis model meta hashes.
func (s *Service) Reload(ctx context.Context) error {
	if s == nil || s.st.db == nil {
		return nil
	}
	s.reloadMu.Lock()
	defer s.reloadMu.Unlock()

	v := s.seenVersion
	if s.hot != nil {
		rctx, cancel := context.WithTimeout(ctx, time.Second)
		got, err := s.hot.Get(rctx, versionKey).Result()
		cancel()
		switch err {
		case nil:
			v = got
		case redis.Nil:
			v = ""
		}
	}

	snap, err := s.st.loadSnapshot(ctx)
	if err != nil {
		return err
	}
	snap.LoadedAt = s.opt.Now()
	s.snap.Store(snap)
	s.seenVersion = v
	s.syncSnapshotModelsLocked(ctx, snap)
	return nil
}

func (s *Service) reconcileCapacities(ctx context.Context) {
	if s == nil {
		return
	}
	snap := s.Snapshot()
	now := s.opt.Now()
	codes := make([]string, 0, len(snap.Models))
	anyChanged := false
	for _, ms := range snap.Models {
		if !ms.isPublished() {
			continue
		}
		codes = append(codes, ms.Code)
		rawCM, rawPT, _ := ms.ComputeRawCapacity(now)
		res := s.capTracker.Evaluate(ms.Code, rawCM, rawPT)
		if res.Changed {
			anyChanged = true
			s.metrics.recordCMChange(ms.Code)
			_, _ = s.SyncModelMeta(ctx, ms.Code)
		}
	}
	if anyChanged {
		s.invalidateLiveCache()
	}
	if s.hot != nil && len(codes) > 0 && len(snap.EnabledQueues) > 0 {
		qids := make([]int64, 0, len(snap.EnabledQueues))
		for _, q := range snap.EnabledQueues {
			if q != nil {
				qids = append(qids, q.ID)
			}
		}
		if len(qids) > 0 {
			live := s.RedisLiveCountsBatch(ctx, codes, qids)
			for _, code := range codes {
				ml := live[canonicalModelKeyPart(code)]
				var waiting int64
				for _, pair := range ml.byQ {
					waiting += pair[1]
				}
				if waiting > 0 {
					s.SweepExpiredWaiters(ctx, code, qids)
				}
			}
		}
	}
}

func (s *Service) syncSnapshotModelsLocked(ctx context.Context, snap *Snapshot) {
	if snap == nil {
		return
	}
	activeCodes := make(map[string]struct{}, len(snap.Models))
	now := s.opt.Now()
	for code, ms := range snap.Models {
		if !ms.isPublished() {
			continue
		}
		activeCodes[code] = struct{}{}
		rawCM, rawPT, _ := ms.ComputeRawCapacity(now)
		res := s.capTracker.Evaluate(ms.Code, rawCM, rawPT)
		if res.Changed {
			s.metrics.recordCMChange(ms.Code)
		}
		_, _ = s.syncModelMetaWithSnap(ctx, snap, ms.Code, res.EffectiveCM, res.Passthrough)
	}
	s.capTracker.Prune(activeCodes)
	s.invalidateLiveCache()
}

// Changed notifies cluster instances of config/model/provider updates and reloads locally.
func (s *Service) Changed(ctx context.Context) {
	if s == nil {
		return
	}
	cctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), changeTimeout)
	defer cancel()
	if s.hot != nil {
		if err := s.hot.Incr(cctx, versionKey).Err(); err != nil {
			s.log.Warn("gatex qos: bump version failed", "error", err)
		}
		_ = s.hot.Publish(cctx, configReloadChannel, "1").Err()
	}
	if err := s.Reload(cctx); err != nil && s.st.db != nil {
		s.log.Error("gatex qos: reload after change failed", "error", err)
	}
}

// SyncModelMeta evaluates C_m and pushes qos:{m}:meta for modelCode into Redis.
func (s *Service) SyncModelMeta(ctx context.Context, modelCode string) ([]int64, error) {
	snap := s.Snapshot()
	ms := snap.Model(modelCode)
	if !ms.isPublished() {
		return nil, nil
	}
	rawCM, rawPT, _ := ms.ComputeRawCapacity(s.opt.Now())
	res := s.capTracker.Evaluate(ms.Code, rawCM, rawPT)
	if res.Changed {
		s.metrics.recordCMChange(ms.Code)
	}
	return s.syncModelMetaWithSnap(ctx, snap, ms.Code, res.EffectiveCM, res.Passthrough)
}

func (s *Service) syncModelMetaWithSnap(ctx context.Context, snap *Snapshot, modelCode string, cm int, passthrough bool) ([]int64, error) {
	ms := snap.Model(modelCode)
	if !ms.isPublished() {
		return nil, nil
	}
	specs := snap.SlotSpecsForModel(ms)
	alloc := AllocateSlots(cm, specs)
	canon := canonicalModelKeyPart(ms.Code)
	ver := s.metaVer.Add(1)

	res, err := runSyncMeta(ctx, s.hot, canon, cm, passthrough, ver, alloc)
	if err != nil {
		return nil, err
	}
	if s.hot != nil {
		_ = s.hot.ZAdd(ctx, activeModelsIndexKey, redis.Z{Score: float64(s.opt.Now().Unix()), Member: canon}).Err()
	}
	s.knownQueuesMu.Lock()
	s.knownQueues[canon] = res.knownQueueIDs
	s.knownQueuesMu.Unlock()
	return res.knownQueueIDs, nil
}

// Snapshot returns the current immutable snapshot.
func (s *Service) Snapshot() *Snapshot {
	if s == nil {
		return newEmptySnapshot()
	}
	if snap := s.snap.Load(); snap != nil {
		return snap
	}
	return newEmptySnapshot()
}

// ReplaceSnapshotForTest installs an in-memory snapshot and syncs Redis metadata (tests only).
func (s *Service) ReplaceSnapshotForTest(ctx context.Context, snap *Snapshot) error {
	if s == nil {
		return nil
	}
	if snap == nil {
		snap = newEmptySnapshot()
	}
	s.snap.Store(snap)
	s.syncSnapshotModelsLocked(ctx, snap)
	return nil
}

// ResolveEffectiveContext resolves queue assignment, VIP, per_key_max, and routing policy ID.
func (s *Service) ResolveEffectiveContext(nativeUserID, apiKeyID, defaultRoutingPolicyID int64) EffectiveContext {
	return s.Snapshot().ResolveEffectiveContext(nativeUserID, apiKeyID, defaultRoutingPolicyID)
}

/* ---------------- Admin & Team API Operations ---------------- */

func (s *Service) GetSettings(ctx context.Context) (Settings, error) {
	return s.st.getSettings(ctx)
}

func (s *Service) SetGlobalMode(ctx context.Context, actorMemberID int64, mode string) (Settings, error) {
	st, err := s.st.setGlobalMode(ctx, actorMemberID, mode)
	if err != nil {
		return Settings{}, err
	}
	s.Changed(ctx)
	return st, nil
}

func (s *Service) ListQueues(ctx context.Context) ([]Queue, error) {
	return s.st.listQueues(ctx)
}

func (s *Service) GetQueue(ctx context.Context, id int64) (*Queue, error) {
	return s.st.getQueue(ctx, id)
}

func (s *Service) CreateQueue(ctx context.Context, actorMemberID int64, in CreateQueueInput) (*Queue, error) {
	if err := ValidateCreateQueue(&in); err != nil {
		return nil, err
	}
	q, err := s.st.createQueue(ctx, actorMemberID, in)
	if err != nil {
		return nil, err
	}
	s.Changed(ctx)
	return q, nil
}

func (s *Service) UpdateQueue(ctx context.Context, actorMemberID, id int64, in UpdateQueueInput) (*Queue, error) {
	q, err := s.st.updateQueue(ctx, actorMemberID, id, in)
	if err != nil {
		return nil, err
	}
	s.Changed(ctx)
	return q, nil
}

func (s *Service) SetQueueEnabled(ctx context.Context, actorMemberID, id int64, enabled bool) (*Queue, error) {
	q, err := s.st.setQueueEnabled(ctx, actorMemberID, id, enabled)
	if err != nil {
		return nil, err
	}
	s.Changed(ctx)
	return q, nil
}

func (s *Service) DeleteQueue(ctx context.Context, id int64) error {
	if err := s.st.deleteQueue(ctx, id); err != nil {
		return err
	}
	s.Changed(ctx)
	return nil
}

func (s *Service) BindQueueKeys(ctx context.Context, actorMemberID, queueID int64, in BindKeysInput) error {
	if err := s.st.bindQueueKeys(ctx, actorMemberID, queueID, in); err != nil {
		return err
	}
	s.Changed(ctx)
	return nil
}

func (s *Service) UnbindQueueKey(ctx context.Context, actorMemberID, queueID, keyID int64) error {
	if err := s.st.unbindQueueKey(ctx, actorMemberID, queueID, keyID); err != nil {
		return err
	}
	s.Changed(ctx)
	return nil
}

func (s *Service) ListBindableKeys(ctx context.Context, f KeyQuery) ([]BindableKey, int, error) {
	return s.st.listBindableKeys(ctx, f)
}

func (s *Service) ListTemplates(ctx context.Context) ([]Template, error) {
	return s.st.listTemplates(ctx)
}

func (s *Service) CreateTemplate(ctx context.Context, actorMemberID int64, in CreateTemplateInput) (*Template, error) {
	if err := ValidateCreateTemplate(&in); err != nil {
		return nil, err
	}
	tpl, err := s.st.createTemplate(ctx, actorMemberID, in)
	if err != nil {
		return nil, err
	}
	s.Changed(ctx)
	return tpl, nil
}

func (s *Service) UpdateTemplate(ctx context.Context, actorMemberID, id int64, in UpdateTemplateInput) (*Template, error) {
	tpl, err := s.st.updateTemplate(ctx, actorMemberID, id, in)
	if err != nil {
		return nil, err
	}
	s.Changed(ctx)
	return tpl, nil
}

func (s *Service) DeleteTemplate(ctx context.Context, id int64) error {
	if err := s.st.deleteTemplate(ctx, id); err != nil {
		return err
	}
	s.Changed(ctx)
	return nil
}

func (s *Service) ListVIPs(ctx context.Context) (VIPList, error) {
	return s.st.listVIPs(ctx)
}

func (s *Service) SetUserVIP(ctx context.Context, userID int64, isVIP bool) (UserVIPState, error) {
	st, err := s.st.setUserVIP(ctx, userID, isVIP)
	if err != nil {
		return UserVIPState{}, err
	}
	s.Changed(ctx)
	return st, nil
}

func (s *Service) UserVIPMap(ctx context.Context, userIDs []int64) (map[int64]UserVIPState, error) {
	if s == nil || s.st.db == nil {
		return map[int64]UserVIPState{}, nil
	}
	return s.st.userVIPMap(ctx, userIDs)
}

func (s *Service) SetAPIKeyQoS(ctx context.Context, actorMemberID, keyID int64, in APIKeyQoSInput) (*BindableKey, error) {
	item, err := s.st.setAPIKeyQoS(ctx, actorMemberID, keyID, in)
	if err != nil {
		return nil, err
	}
	s.Changed(ctx)
	return item, nil
}

func (s *Service) GetModelCapacityDetail(ctx context.Context, modelID int64) (*ModelCapacityDetail, error) {
	if err := s.Reload(ctx); err != nil && s.st.db != nil {
		return nil, err
	}
	snap := s.Snapshot()
	ms := snap.ModelsByID[modelID]
	if ms == nil {
		return nil, ErrModelNotFound
	}
	now := s.opt.Now()
	rawCM, rawPT, sources := ms.ComputeRawCapacity(now)
	effCM, effPT, _, ok := s.capTracker.Peek(ms.Code)
	if !ok {
		effCM, effPT = rawCM, rawPT
	}
	specs := snap.SlotSpecsForModel(ms)
	alloc := AllocateSlots(effCM, specs)

	allocs := make([]ModelOverrideEntry, 0, len(snap.EnabledQueues))
	for _, q := range snap.EnabledQueues {
		if q == nil {
			continue
		}
		minPct, maxPct := q.MinPct, q.MaxPct
		if ms.QoSOverrideEnabled {
			if ov, ok := ms.Overrides[q.ID]; ok {
				minPct = ov.MinPct
				maxPct = ov.MaxPct
			} else if !q.IsDefault {
				minPct = 0
				maxPct = q.MaxPct
			}
		}
		a := alloc[q.ID]
		allocs = append(allocs, ModelOverrideEntry{
			QueueID:        q.ID,
			QueueCode:      q.Code,
			QueueName:      q.Name,
			Priority:       q.Priority,
			IsDefault:      q.IsDefault,
			MinPct:         minPct,
			MaxPct:         maxPct,
			EffectiveMin:   a.MinSlots,
			EffectiveMax:   a.MaxSlots,
			GlobalMinPct:   q.MinPct,
			GlobalMaxPct:   q.MaxPct,
			HardReserve:    q.HardReserve,
			PerKeyMax:      q.PerKeyMax,
			MaxWaitSeconds: q.MaxWaitSeconds,
			OverflowMode:   q.OverflowMode,
		})
	}
	return &ModelCapacityDetail{
		ModelID:            ms.ID,
		ModelCode:          ms.Code,
		CappedCM:           ms.CappedCM,
		RawCM:              rawCM,
		EffectiveCM:        effCM,
		Passthrough:        effPT,
		QoSMode:            ms.QoSMode,
		GlobalMode:         snap.GlobalMode,
		EffectiveMode:      snap.EffectiveMode(ms.Code),
		QoSOverrideEnabled: ms.QoSOverrideEnabled,
		RowVersion:         ms.RowVersion,
		PrimarySources:     sources,
		Allocations:        allocs,
	}, nil
}

func (s *Service) SetModelOverrides(ctx context.Context, modelID int64, in SetModelOverridesInput) (*ModelCapacityDetail, error) {
	if err := s.st.setModelOverrides(ctx, modelID, in); err != nil {
		return nil, err
	}
	s.Changed(ctx)
	return s.GetModelCapacityDetail(ctx, modelID)
}

// RoutingPolicyRefs returns references from queues, templates, and key bindings to policyID.
func (s *Service) RoutingPolicyRefs(ctx context.Context, policyID int64) ([]routing.PolicyRef, error) {
	if s == nil || s.st.db == nil {
		return nil, nil
	}
	return s.st.routingPolicyRefs(ctx, policyID)
}

// HasOverflowFallbackQueue reports whether any enabled queue uses overflow_mode = 'fallback'.
func (s *Service) HasOverflowFallbackQueue(ctx context.Context) (bool, error) {
	if s == nil || s.st.db == nil {
		return false, nil
	}
	return s.st.hasOverflowFallbackQueue(ctx)
}

func (s *Service) invalidateLiveCache() {
	if s == nil {
		return
	}
	s.liveCacheMu.Lock()
	s.liveCacheVer++
	key := s.liveCacheKey
	s.liveCacheData = nil
	s.liveCacheAt = time.Time{}
	s.liveCacheMu.Unlock()
	if key != "" {
		s.liveSF.Forget(key)
	}
}

func formatQIDCacheKey(snapLoaded time.Time, codes []string, qids []int64) string {
	var b strings.Builder
	b.Grow(32 + len(qids)*4)
	_, _ = b.WriteString(strconv.FormatInt(snapLoaded.UnixNano(), 10))
	_ = b.WriteByte('|')
	_, _ = b.WriteString(strconv.Itoa(len(codes)))
	for _, id := range qids {
		_ = b.WriteByte(',')
		_, _ = b.WriteString(strconv.FormatInt(id, 10))
	}
	return b.String()
}

func (s *Service) liveCountsForModels(ctx context.Context, snapLoaded time.Time, codes []string, qids []int64) map[string]modelLiveCounts {
	if len(codes) == 0 {
		return map[string]modelLiveCounts{}
	}
	ttl := s.opt.MetricsCacheTTL
	now := s.opt.Now()
	keySig := formatQIDCacheKey(snapLoaded, codes, qids)

	if ttl > 0 {
		s.liveCacheMu.RLock()
		if s.liveCacheData != nil && s.liveCacheKey == keySig && now.Sub(s.liveCacheAt) < ttl {
			cached := s.liveCacheData
			s.liveCacheMu.RUnlock()
			return cached
		}
		s.liveCacheMu.RUnlock()
	}

	sfKey := keySig
	if ttl <= 0 {
		// Bypass shared result caching across requests while still coalescing exact concurrent bursts.
		sfKey = keySig + "|nocache"
	}

	val, _, _ := s.liveSF.Do(sfKey, func() (any, error) {
		var verBefore int64
		if ttl > 0 {
			s.liveCacheMu.RLock()
			if s.liveCacheData != nil && s.liveCacheKey == keySig && s.opt.Now().Sub(s.liveCacheAt) < ttl {
				cached := s.liveCacheData
				s.liveCacheMu.RUnlock()
				return cached, nil
			}
			verBefore = s.liveCacheVer
			s.liveCacheMu.RUnlock()
		}

		loadCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 2*time.Second)
		defer cancel()

		res := s.RedisLiveCountsBatch(loadCtx, codes, qids)
		if s.hot != nil && len(qids) > 0 {
			wallNowMs := time.Now().UnixMilli()
			var sweptModels []string
			for _, code := range codes {
				canon := canonicalModelKeyPart(code)
				ml, ok := res[canon]
				if !ok {
					continue
				}
				var waiting int64
				for _, pair := range ml.byQ {
					waiting += pair[1]
				}
				if waiting <= 0 {
					continue
				}
				shouldSweep := false
				s.sweepMu.Lock()
				if wallNowMs-s.lastSweepMs[canon] >= 3000 {
					s.lastSweepMs[canon] = wallNowMs
					shouldSweep = true
				}
				s.sweepMu.Unlock()
				if shouldSweep && s.SweepExpiredWaiters(loadCtx, canon, qids) > 0 {
					sweptModels = append(sweptModels, canon)
				}
			}
			if len(sweptModels) > 0 {
				refreshed := s.RedisLiveCountsBatch(loadCtx, sweptModels, qids)
				for _, canon := range sweptModels {
					if ml, ok := refreshed[canon]; ok {
						res[canon] = ml
					}
				}
			}
		}

		if ttl > 0 {
			s.liveCacheMu.Lock()
			if s.liveCacheVer == verBefore {
				s.liveCacheKey = keySig
				s.liveCacheData = res
				s.liveCacheAt = s.opt.Now()
			}
			s.liveCacheMu.Unlock()
		}
		return res, nil
	})
	if m, ok := val.(map[string]modelLiveCounts); ok && m != nil {
		return m
	}
	return map[string]modelLiveCounts{}
}

// Metrics collects cumulative counters and live Redis concurrency across published models.
func (s *Service) Metrics(ctx context.Context) MetricsSnapshot {
	snap := s.Snapshot()
	now := s.opt.Now()
	qids := make([]int64, 0, len(snap.EnabledQueues))
	for _, q := range snap.EnabledQueues {
		if q != nil {
			qids = append(qids, q.ID)
		}
	}

	codes := make([]string, 0, len(snap.Models))
	for c, ms := range snap.Models {
		if ms.isPublished() {
			codes = append(codes, c)
		}
	}
	sort.Strings(codes)

	liveAll := s.liveCountsForModels(ctx, snap.LoadedAt, codes, qids)

	models := make([]ModelMetrics, 0, len(codes))
	for _, code := range codes {
		ms := snap.Models[code]
		rawCM, rawPT, _ := ms.ComputeRawCapacity(now)
		effCM, effPT, pending, ok := s.capTracker.Peek(code)
		if !ok {
			effCM, effPT = rawCM, rawPT
		}
		alloc := AllocateSlots(effCM, snap.SlotSpecsForModel(ms))
		ml := liveAll[canonicalModelKeyPart(code)]
		totalInf, liveByQ := ml.totalInflight, ml.byQ

		qMetrics := make([]QueueMetrics, 0, len(snap.EnabledQueues))
		var totalWait int64
		for _, q := range snap.EnabledQueues {
			if q == nil {
				continue
			}
			minPct, maxPct := q.MinPct, q.MaxPct
			if ms.QoSOverrideEnabled {
				if ov, ok := ms.Overrides[q.ID]; ok {
					minPct, maxPct = ov.MinPct, ov.MaxPct
				} else if !q.IsDefault {
					minPct, maxPct = 0, q.MaxPct
				}
			}
			a := alloc[q.ID]
			live := liveByQ[q.ID]
			totalWait += live[1]
			st := s.metrics.readQueue(code, q.ID)
			qMetrics = append(qMetrics, QueueMetrics{
				QueueID:                 q.ID,
				QueueCode:               q.Code,
				QueueName:               q.Name,
				Priority:                q.Priority,
				IsDefault:               q.IsDefault,
				MinPct:                  minPct,
				MaxPct:                  maxPct,
				MinSlots:                a.MinSlots,
				MaxSlots:                a.MaxSlots,
				HardReserve:             q.HardReserve,
				Inflight:                live[0],
				Waiting:                 live[1],
				AdmittedTotal:           st.admitted,
				EnqueuedTotal:           st.enqueued,
				TimeoutTotal:            st.timeout,
				OverflowTotal:           st.overflow,
				QueueFullTotal:          st.queueFull,
				RejectedTotal:           st.rejected,
				TimeoutRejectedTotal:    st.timeoutRejected,
				BusyRejectedTotal:       st.busyRejected,
				NoCapacityRejectedTotal: st.noCapacityRejected,
				ShadowTotal:             st.shadowTotal,
				ShadowWouldBlock:        st.shadowWouldBlock,
				ShadowWouldBlockRate:    st.shadowRate,
				WaitP50Ms:               st.p50Ms,
				WaitP95Ms:               st.p95Ms,
			})
		}
		models = append(models, ModelMetrics{
			ModelID:            ms.ID,
			ModelCode:          ms.Code,
			EffectiveCM:        effCM,
			RawCM:              rawCM,
			Passthrough:        effPT,
			DebouncePending:    pending,
			EffectiveMode:      snap.EffectiveMode(code),
			QoSOverrideEnabled: ms.QoSOverrideEnabled,
			InflightTotal:      totalInf,
			WaitingTotal:       totalWait,
			CMChangesTotal:     s.metrics.cmChanges(code),
			Queues:             qMetrics,
		})
	}
	return MetricsSnapshot{
		GlobalMode:  snap.GlobalMode,
		CollectedAt: now,
		Models:      models,
	}
}

// TeamSummary returns the team's own API keys' QoS assignments and model saturation (read-only).
func (s *Service) TeamSummary(ctx context.Context, teamID int64) (TeamQoSSummary, error) {
	keys, err := s.st.listTeamKeysQoS(ctx, teamID)
	if err != nil {
		return TeamQoSSummary{}, err
	}
	snap := s.Snapshot()
	now := s.opt.Now()
	qids := make([]int64, 0, len(snap.EnabledQueues))
	for _, q := range snap.EnabledQueues {
		if q != nil {
			qids = append(qids, q.ID)
		}
	}
	codes := make([]string, 0, len(snap.Models))
	for c, ms := range snap.Models {
		if ms.isPublished() {
			codes = append(codes, c)
		}
	}
	sort.Strings(codes)

	liveAll := s.liveCountsForModels(ctx, snap.LoadedAt, codes, qids)

	models := make([]TeamModelWaterline, 0, len(codes))
	for _, code := range codes {
		ms := snap.Models[code]
		rawCM, rawPT, _ := ms.ComputeRawCapacity(now)
		effCM, effPT, _, ok := s.capTracker.Peek(code)
		if !ok {
			effCM, effPT = rawCM, rawPT
		}
		ml := liveAll[canonicalModelKeyPart(code)]
		totalInf, byQ := ml.totalInflight, ml.byQ
		var totalWait int64
		for _, pair := range byQ {
			totalWait += pair[1]
		}
		models = append(models, TeamModelWaterline{
			ModelCode:     ms.Code,
			EffectiveCM:   effCM,
			Passthrough:   effPT,
			EffectiveMode: snap.EffectiveMode(code),
			InflightTotal: totalInf,
			WaitingTotal:  totalWait,
		})
	}
	return TeamQoSSummary{
		TeamID:     teamID,
		GlobalMode: snap.GlobalMode,
		Keys:       keys,
		Models:     models,
	}, nil
}

// Ensure compile-time awareness of unused strings import avoidance.
var _ = strings.TrimSpace
