package routing

import (
	"context"
	"math"
	"math/rand/v2"
	"sort"
	"time"
)

// Candidate represents one schedulable upstream account passed by a gateway
// adapter (OpenAI/CN, Anthropic, or Gemini) into Engine.RankCandidates.
type Candidate struct {
	AccountID      int64
	Priority       int
	Concurrency    int
	LoadFactor     int
	InUse          int
	LoadRate       int // percentage 0..100+
	Platform       string
	LastUsedUnixMs int64
	IsOAuth        bool
}

// RankInput describes one scheduling decision request.
type RankInput struct {
	GroupID             int64
	ModelCode           string
	PolicyID            int64
	StickyAccountID     int64
	IsStrongSticky      bool // e.g. OpenAI previous_response_id chain
	QoSEnforced         bool // true when Stage 2 QoS acquired a model slot
	InFallback          bool // true when selecting fallback sources / QoS overflow
	IsVIP               bool // gatex_users.is_vip || api_key.is_vip
	SensitiveHardFilter bool // reserved hook for Stage-3 data security
	RequiredDataLevel   int  // reserved hook for Stage-3 data classification
	Candidates          []Candidate
	Now                 time.Time
}

// RankOutput returns the ordered account IDs along with scheduling annotations.
type RankOutput struct {
	OrderedIDs              []int64
	RescueIDs               []int64 // slow primary rescue accounts if same-model fallback overflow candidates fail or are blocked
	SoftDriftSticky         bool
	CancelCrossRegionSticky bool
	TTFTP99Overflow         bool
	ProbeClaimedIDs         []int64
	WeightSelection         *WeightSelection
	PolicyUsed              *Policy
}

// Engine executes protocol-agnostic filtering and Strict-Priority 4-template ranking.
type Engine struct {
	svc     *Service
	health  *HealthStore
	probes  *ProbeLeaseManager
	weights *WeightCreditTracker
	randFn  func() float64
}

// NewEngine constructs an Engine wired to Service and HealthStore.
func NewEngine(svc *Service, health *HealthStore) *Engine {
	return &Engine{
		svc:     svc,
		health:  health,
		probes:  NewProbeLeaseManager(),
		weights: NewWeightCreditTracker(),
		randFn:  rand.Float64,
	}
}

// Probes returns the shared TTFT half-open probe lease manager so callers can
// release claimed leases once requests complete.
func (e *Engine) Probes() *ProbeLeaseManager {
	if e == nil {
		return nil
	}
	return e.probes
}

// RecordOutcome records an account's execution outcome (TTFT, TPOT, success)
// into the shared HealthStore.
func (e *Engine) RecordOutcome(accountID int64, success bool, firstTokenMs *int, durationMs int, outputTokens int) {
	if e == nil || e.health == nil || accountID <= 0 {
		return
	}
	ttft := 0.0
	if firstTokenMs != nil && *firstTokenMs > 0 {
		ttft = float64(*firstTokenMs)
	}
	tpot := 0.0
	if firstTokenMs != nil && *firstTokenMs >= 0 && durationMs > *firstTokenMs && outputTokens > 1 {
		tpot = float64(durationMs-*firstTokenMs) / float64(outputTokens-1)
	}
	e.health.RecordAsync(accountID, success, ttft, tpot)
}

// ResolveFallbackModels returns the ordered cross-model fallback target codes
// configured for modelCode when policy.ModelFallbackEnabled is true.
func (e *Engine) ResolveFallbackModels(modelCode string, policyID int64) []string {
	if e == nil || e.svc == nil {
		return nil
	}
	snap := e.svc.Snapshot()
	policy := snap.ResolvePolicy(policyID)
	if !policy.ModelFallbackEnabled {
		return nil
	}
	mv := snap.ModelView(modelCode)
	if mv == nil || len(mv.FallbackModelCodes) == 0 {
		return nil
	}
	out := make([]string, len(mv.FallbackModelCodes))
	copy(out, mv.FallbackModelCodes)
	return out
}

// AllowSticky reports whether a sticky session binding onto accountID is valid
// for the current routing policy, security/data-level reservation, VIP fast-tier
// strict exclusion, primary/fallback role separation, and TTFT P99 health.
// clearBinding is true when sensitiveHard rejects a cross-region (external)
// sticky account so the caller clears it.
func (e *Engine) AllowSticky(modelCode string, policyID, accountID int64, inFallback, isVIP, sensitiveHard bool, requiredDataLevel int) (allow bool, clearBinding bool) {
	if accountID <= 0 {
		return false, false
	}
	snap := e.snapshot()
	policy := snap.ResolvePolicy(policyID)
	effectiveSensitive := sensitiveHard || policy.SensitiveHardFilter
	attr := snap.ProviderAttrOf(accountID)
	if effectiveSensitive && attr.Region != RegionInternal {
		return false, true
	}
	if requiredDataLevel > 0 && attr.MaxDataLevel > 0 && attr.MaxDataLevel < requiredDataLevel {
		return false, false
	}
	if isVIP && policy.VIPFastTierEnabled && policy.StrategyParams.Normalized().VIPFastTierAction == VIPActionHardFilter && attr.PerformanceTier != TierFast {
		return false, false
	}
	if mv := snap.ModelView(modelCode); mv != nil {
		inFallbackOrder := false
		for _, fid := range mv.FallbackAccountOrder {
			if fid == accountID {
				inFallbackOrder = true
				break
			}
		}
		_, inPrimary := mv.PrimaryAccountIDs[accountID]
		if !inFallback && !inPrimary && inFallbackOrder {
			return false, false
		}
		if inFallback && !inFallbackOrder {
			return false, false
		}
	}
	if !inFallback && policy.TTFTP99FallbackEnabled && e != nil && e.health != nil {
		hm := e.health.BatchGetL1(context.Background(), []int64{accountID})
		if h, ok := hm[accountID]; ok && h.Found {
			now := time.Now()
			if e.health.now != nil {
				now = e.health.now()
			}
			if TTFTP99Exceeded(attr.TTFTP99ThresholdMs, h, now) {
				return false, false
			}
		}
	}
	return true, false
}

// ReleaseProbes releases half-open TTFT P99 probe leases claimed during ranking.
func (e *Engine) ReleaseProbes(accountIDs []int64) {
	if e == nil || e.probes == nil || len(accountIDs) == 0 {
		return
	}
	for _, id := range accountIDs {
		e.probes.Release(id)
	}
}

// ModelFallbackEnabled reports whether same-model / cross-model fallback is
// permitted under the effective policy.
func (e *Engine) ModelFallbackEnabled(policyID int64) bool {
	return e.snapshot().ResolvePolicy(policyID).ModelFallbackEnabled
}

// RankCandidates filters and orders candidates according to the active policy,
// security/data-level reserves, VIP fast-tier rules, primary/fallback source
// separation, TTFT P99 overflow to same-model fallback sources, and
// Strict-Priority 4-template ranking.
func (e *Engine) RankCandidates(ctx context.Context, in RankInput) RankOutput {
	now := in.Now
	if now.IsZero() {
		now = time.Now()
	}
	snap := newEmptySnapshot()
	if e != nil && e.svc != nil {
		snap = e.svc.Snapshot()
	}
	policy := snap.ResolvePolicy(in.PolicyID)
	params := policy.StrategyParams.Normalized()
	mv := snap.ModelView(in.ModelCode)
	out := RankOutput{PolicyUsed: policy}

	// Check cross-region sticky cancellation for sensitive hard filter.
	sensitiveHard := in.SensitiveHardFilter || policy.SensitiveHardFilter
	if sensitiveHard && in.StickyAccountID > 0 {
		attr := snap.ProviderAttrOf(in.StickyAccountID)
		if attr.Region != RegionInternal {
			out.CancelCrossRegionSticky = true
		}
	}

	// 1. Security & data-level pre-filters apply uniformly to primary, overflow, and fallback paths.
	secCandidates := filterBySecurity(in.Candidates, snap, sensitiveHard, in.RequiredDataLevel)
	if len(secCandidates) == 0 {
		return out
	}

	// 2. VIP fast-tier strict exclusion (hard_filter) constrains all candidate pools when enabled.
	vipEnabled := in.IsVIP && policy.VIPFastTierEnabled
	vipHard := vipEnabled && params.VIPFastTierAction == VIPActionHardFilter
	if vipHard {
		secCandidates = filterByFastTier(secCandidates, snap)
		if len(secCandidates) == 0 {
			return out
		}
	}

	// 3. Fallback mode isolates fallback-only sources and preserves configured fallback_priority ordering.
	if in.InFallback {
		fbPool := filterBySourceRole(secCandidates, mv, true)
		if len(fbPool) == 0 {
			return out
		}
		out.OrderedIDs = extractIDs(sortByFallbackOrder(fbPool, mv))
		return out
	}

	// 4. Primary pool isolation from published catalog view.
	pool := filterBySourceRole(secCandidates, mv, false)
	if len(pool) == 0 {
		return out
	}

	// 5. Independent TTFT P99 slow-response overflow from primary pool to same-model fallback pool.
	var healthMap map[int64]AccountHealth
	if policy.TTFTP99FallbackEnabled && e != nil && e.health != nil {
		ids := extractIDs(pool)
		fresh, err := e.health.BatchGetFresh(ctx, ids)
		p99 := EvaluateTTFTP99(pool, snap.Providers, fresh, err == nil, e.probes, now)
		out.TTFTP99Overflow = p99.OverflowToFallback
		out.ProbeClaimedIDs = p99.ProbeClaimedIDs
		out.RescueIDs = p99.RescuePrimaryIDs
		if err == nil {
			healthMap = fresh
		}
		if p99.OverflowToFallback {
			overflowPool := filterBySourceRole(secCandidates, mv, true)
			if len(overflowPool) > 0 {
				out.OrderedIDs = extractIDs(sortByFallbackOrder(overflowPool, mv))
			}
			return out
		}
		if len(p99.ExcludedIDs) > 0 {
			filtered := make([]Candidate, 0, len(pool))
			for _, c := range pool {
				if _, excl := p99.ExcludedIDs[c.AccountID]; !excl {
					filtered = append(filtered, c)
				}
			}
			pool = filtered
			if len(pool) == 0 {
				return out
			}
		}
	}

	// Read L1/Redis health if not already populated by fresh P99 read.
	if healthMap == nil && e != nil && e.health != nil {
		healthMap = e.health.BatchGetL1(ctx, extractIDs(pool))
	}

	// 6. Sticky soft-drift decision under Stage 2 QoS.
	if in.StickyAccountID > 0 && !in.IsStrongSticky && in.QoSEnforced && !out.CancelCrossRegionSticky {
		for _, c := range pool {
			if c.AccountID == in.StickyAccountID {
				atCapacity := c.LoadRate >= 100 || (c.Concurrency > 0 && c.InUse >= c.Concurrency)
				if atCapacity {
					out.SoftDriftSticky = true
				}
				break
			}
		}
	}

	// 7. Strict-Priority tiering + VIP fast-tier prefer_only boost + 4 selection templates.
	stickyPreferred := int64(0)
	if !out.CancelCrossRegionSticky && !out.SoftDriftSticky {
		stickyPreferred = in.StickyAccountID
	}
	vipPrefer := vipEnabled && !vipHard

	if vipPrefer && params.VIPCrossPriority {
		// Legacy compatibility branch when older strategy_params have vip_cross_priority=true.
		fastPool, normalPool := splitByFastTier(pool, snap)
		var ws *WeightSelection
		if policy.SelectionMode == ModeWeight && e != nil && e.weights != nil {
			ws = &WeightSelection{tracker: e.weights}
		}
		orderedFast, claimedFast := e.rankTiers(fastPool, in, policy, params, stickyPreferred, false, healthMap, ws, now)
		orderedNormal, claimedNormal := e.rankTiers(normalPool, in, policy, params, stickyPreferred, false, healthMap, ws, now)
		out.OrderedIDs = append(orderedFast, orderedNormal...)
		out.ProbeClaimedIDs = append(out.ProbeClaimedIDs, claimedFast...)
		out.ProbeClaimedIDs = append(out.ProbeClaimedIDs, claimedNormal...)
		out.WeightSelection = ws
		return out
	}

	var ws *WeightSelection
	if policy.SelectionMode == ModeWeight && e != nil && e.weights != nil {
		ws = &WeightSelection{tracker: e.weights}
	}
	ordered, claimed := e.rankTiers(pool, in, policy, params, stickyPreferred, vipPrefer, healthMap, ws, now)
	out.OrderedIDs = ordered
	out.ProbeClaimedIDs = append(out.ProbeClaimedIDs, claimed...)
	out.WeightSelection = ws
	return out
}

func (e *Engine) rankTiers(
	pool []Candidate,
	in RankInput,
	policy *Policy,
	params StrategyParams,
	stickyID int64,
	vipBoostWithinTier bool,
	healthMap map[int64]AccountHealth,
	ws *WeightSelection,
	now time.Time,
) ([]int64, []int64) {
	if len(pool) == 0 {
		return nil, nil
	}
	byTier := make(map[int][]Candidate)
	var tierKeys []int
	for _, c := range pool {
		if _, exists := byTier[c.Priority]; !exists {
			tierKeys = append(tierKeys, c.Priority)
		}
		byTier[c.Priority] = append(byTier[c.Priority], c)
	}
	sort.Ints(tierKeys)

	out := make([]int64, 0, len(pool))
	var claimed []int64
	for _, tier := range tierKeys {
		members := byTier[tier]
		if vipBoostWithinTier {
			snap := e.snapshot()
			fast, normal := splitByFastTier(members, snap)
			if len(fast) > 0 && len(normal) > 0 {
				idsF, clF := e.rankSingleTier(fast, tier, in, policy, params, stickyID, healthMap, ws, now)
				idsN, clN := e.rankSingleTier(normal, tier, in, policy, params, stickyID, healthMap, ws, now)
				out = append(out, idsF...)
				out = append(out, idsN...)
				claimed = append(claimed, clF...)
				claimed = append(claimed, clN...)
				continue
			}
		}
		ids, cl := e.rankSingleTier(members, tier, in, policy, params, stickyID, healthMap, ws, now)
		out = append(out, ids...)
		claimed = append(claimed, cl...)
	}
	return out, claimed
}

func (e *Engine) rankSingleTier(
	members []Candidate,
	tier int,
	in RankInput,
	policy *Policy,
	params StrategyParams,
	stickyID int64,
	healthMap map[int64]AccountHealth,
	ws *WeightSelection,
	now time.Time,
) ([]int64, []int64) {
	if len(members) <= 1 {
		return extractIDs(members), nil
	}
	switch policy.SelectionMode {
	case ModeWeight:
		if ws != nil && ws.tracker != nil {
			wMembers := make([]WeightMember, 0, len(members))
			for _, m := range members {
				weight := m.LoadFactor
				if weight <= 0 {
					weight = m.Concurrency
				}
				if weight <= 0 {
					weight = 1
				}
				errRate := 0.0
				if h, ok := healthMap[m.AccountID]; ok && h.HasErrorRate {
					errRate = h.ErrorRate
				}
				wMembers = append(wMembers, WeightMember{
					AccountID: m.AccountID,
					Weight:    weight,
					ErrorRate: errRate,
					InUse:     m.InUse,
				})
			}
			key := WeightCreditKey{GroupID: in.GroupID, ModelCode: in.ModelCode, Tier: tier}
			res := ws.tracker.Reserve(key, wMembers, stickyID, params.WeightAffinityTolerance, now)
			if res != nil {
				ws.reservations = append(ws.reservations, res)
				return res.Order, nil
			}
		}
		sorted := append([]Candidate(nil), members...)
		sort.SliceStable(sorted, func(i, j int) bool {
			return effectiveWeight(sorted[i]) > effectiveWeight(sorted[j])
		})
		return extractIDs(sorted), nil

	case ModeTTFT:
		var randFn func() float64
		if e != nil {
			randFn = e.randFn
		}
		return rankByLatencyMetric(members, healthMap, params, stickyID, in.IsStrongSticky, e.Probes(), now, true, randFn)

	case ModeTPOT:
		var randFn func() float64
		if e != nil {
			randFn = e.randFn
		}
		return rankByLatencyMetric(members, healthMap, params, stickyID, in.IsStrongSticky, e.Probes(), now, false, randFn)

	default: // ModeDefault: sticky affinity (if not overloaded, or strong sticky) -> load_rate ASC -> error_rate ASC -> random tie-break
		sorted := append([]Candidate(nil), members...)
		randFn := rand.Float64
		if e != nil && e.randFn != nil {
			randFn = e.randFn
		}
		tieBreaker := make(map[int64]float64, len(sorted))
		for _, c := range sorted {
			tieBreaker[c.AccountID] = randFn()
		}
		sort.SliceStable(sorted, func(i, j int) bool {
			a, b := sorted[i], sorted[j]
			aSticky := stickyID > 0 && a.AccountID == stickyID && (in.IsStrongSticky || a.LoadRate < 100)
			bSticky := stickyID > 0 && b.AccountID == stickyID && (in.IsStrongSticky || b.LoadRate < 100)
			if aSticky != bSticky {
				return aSticky
			}
			if a.LoadRate != b.LoadRate {
				return a.LoadRate < b.LoadRate
			}
			ea := errorRateOf(healthMap, a.AccountID)
			eb := errorRateOf(healthMap, b.AccountID)
			if math.Abs(ea-eb) > 1e-6 {
				return ea < eb
			}
			return tieBreaker[a.AccountID] < tieBreaker[b.AccountID]
		})
		return extractIDs(sorted), nil
	}
}

func rankByLatencyMetric(
	members []Candidate,
	healthMap map[int64]AccountHealth,
	params StrategyParams,
	stickyID int64,
	isStrongSticky bool,
	probes *ProbeLeaseManager,
	now time.Time,
	isTTFT bool,
	randFn func() float64,
) ([]int64, []int64) {
	if randFn == nil {
		randFn = rand.Float64
	}
	staleCutoffMs := int64(params.StaleProbeSec) * 1000
	nowMs := now.UnixMilli()

	type scored struct {
		c        Candidate
		probe    bool
		noMetric bool
		val      float64
		err      float64
		tie      float64
	}
	items := make([]scored, len(members))
	var claimed []int64
	minPositive := 0.0
	for i, c := range members {
		h, ok := healthMap[c.AccountID]
		var val float64
		var hasVal bool
		if ok && h.Found {
			if isTTFT {
				val, hasVal = h.TTFTEwmaMs, h.HasTTFTEwma && h.TTFTEwmaMs > 0
			} else {
				val, hasVal = h.TPOTEwmaMs, h.HasTPOTEwma && h.TPOTEwmaMs > 0
			}
		}
		freshSample := ok && h.Found && h.UpdatedAtMs > 0 && (staleCutoffMs <= 0 || nowMs-h.UpdatedAtMs <= staleCutoffMs)
		hasRecentOutcome := freshSample && h.HasErrorRate
		probe := false
		noMetric := false
		if hasVal && freshSample {
			if minPositive == 0 || val < minPositive {
				minPositive = val
			}
		} else if !hasVal && hasRecentOutcome {
			// Recently served requests without producing a latency metric (e.g. non-streaming
			// or single-token output): do not treat as a cold-start probe that monopolizes traffic.
			noMetric = true
		} else {
			// Cold or stale node: allow at most one single-flight probe lease at a time.
			if probes == nil || probes.TryClaim(c.AccountID, now) {
				probe = true
				if probes != nil {
					claimed = append(claimed, c.AccountID)
				}
			} else {
				noMetric = true
			}
		}
		items[i] = scored{c: c, probe: probe, noMetric: noMetric, val: val, err: errorRateOf(healthMap, c.AccountID), tie: randFn()}
	}
	bandWidth := minPositive * params.TieEpsilonRatio
	bandOf := func(val float64) int {
		if bandWidth <= 0 || val <= 0 {
			return 0
		}
		return int(math.Floor((val - minPositive) / bandWidth))
	}
	sort.SliceStable(items, func(i, j int) bool {
		a, b := items[i], items[j]
		if a.probe != b.probe {
			return a.probe
		}
		if a.noMetric != b.noMetric {
			return !a.noMetric
		}
		if !a.probe && !a.noMetric {
			ba, bb := bandOf(a.val), bandOf(b.val)
			if ba != bb {
				return ba < bb
			}
		}
		aSticky := stickyID > 0 && a.c.AccountID == stickyID && (isStrongSticky || a.c.LoadRate < 100)
		bSticky := stickyID > 0 && b.c.AccountID == stickyID && (isStrongSticky || b.c.LoadRate < 100)
		if aSticky != bSticky {
			return aSticky
		}
		if a.c.LoadRate != b.c.LoadRate {
			return a.c.LoadRate < b.c.LoadRate
		}
		if math.Abs(a.err-b.err) > 1e-6 {
			return a.err < b.err
		}
		if a.tie != b.tie {
			return a.tie < b.tie
		}
		return a.c.AccountID < b.c.AccountID
	})
	out := make([]int64, len(items))
	for i := range items {
		out[i] = items[i].c.AccountID
	}
	return out, claimed
}

func (e *Engine) snapshot() *Snapshot {
	if e != nil && e.svc != nil {
		return e.svc.Snapshot()
	}
	return newEmptySnapshot()
}

func filterBySourceRole(candidates []Candidate, mv *ModelRoutingView, inFallback bool) []Candidate {
	if mv == nil {
		if inFallback {
			return nil
		}
		return candidates
	}
	if inFallback {
		if len(mv.FallbackAccountOrder) == 0 {
			return nil
		}
		allowed := make(map[int64]struct{}, len(mv.FallbackAccountOrder))
		for _, id := range mv.FallbackAccountOrder {
			allowed[id] = struct{}{}
		}
		out := make([]Candidate, 0, len(candidates))
		for _, c := range candidates {
			if _, ok := allowed[c.AccountID]; ok {
				out = append(out, c)
			}
		}
		return out
	}
	// Normal path: exclude fallback-only accounts when the model has primary
	// sources (or explicit fallback entries).
	if len(mv.FallbackAccountOrder) == 0 {
		return candidates
	}
	fallbackOnly := make(map[int64]struct{}, len(mv.FallbackAccountOrder))
	for _, id := range mv.FallbackAccountOrder {
		if _, isPrimary := mv.PrimaryAccountIDs[id]; !isPrimary {
			fallbackOnly[id] = struct{}{}
		}
	}
	if len(fallbackOnly) == 0 {
		return candidates
	}
	out := make([]Candidate, 0, len(candidates))
	for _, c := range candidates {
		if _, skip := fallbackOnly[c.AccountID]; !skip {
			out = append(out, c)
		}
	}
	return out
}

func filterBySecurity(candidates []Candidate, snap *Snapshot, sensitiveHard bool, requiredDataLevel int) []Candidate {
	if !sensitiveHard && requiredDataLevel <= 0 {
		return candidates
	}
	out := make([]Candidate, 0, len(candidates))
	for _, c := range candidates {
		attr := snap.ProviderAttrOf(c.AccountID)
		if sensitiveHard && attr.Region != RegionInternal {
			continue
		}
		if requiredDataLevel > 0 && attr.MaxDataLevel > 0 && attr.MaxDataLevel < requiredDataLevel {
			continue
		}
		out = append(out, c)
	}
	return out
}

func sortByFallbackOrder(pool []Candidate, mv *ModelRoutingView) []Candidate {
	if mv == nil || len(mv.FallbackAccountOrder) == 0 || len(pool) <= 1 {
		return pool
	}
	orderIndex := make(map[int64]int, len(mv.FallbackAccountOrder))
	for idx, id := range mv.FallbackAccountOrder {
		orderIndex[id] = idx
	}
	sorted := append([]Candidate(nil), pool...)
	sort.SliceStable(sorted, func(i, j int) bool {
		return orderIndex[sorted[i].AccountID] < orderIndex[sorted[j].AccountID]
	})
	return sorted
}

func filterByFastTier(candidates []Candidate, snap *Snapshot) []Candidate {
	out := make([]Candidate, 0, len(candidates))
	for _, c := range candidates {
		if snap.ProviderAttrOf(c.AccountID).PerformanceTier == TierFast {
			out = append(out, c)
		}
	}
	return out
}

func splitByFastTier(candidates []Candidate, snap *Snapshot) (fast, normal []Candidate) {
	for _, c := range candidates {
		if snap.ProviderAttrOf(c.AccountID).PerformanceTier == TierFast {
			fast = append(fast, c)
		} else {
			normal = append(normal, c)
		}
	}
	return fast, normal
}

func extractIDs(candidates []Candidate) []int64 {
	ids := make([]int64, len(candidates))
	for i, c := range candidates {
		ids[i] = c.AccountID
	}
	return ids
}

func errorRateOf(m map[int64]AccountHealth, id int64) float64 {
	if m == nil {
		return 0
	}
	if h, ok := m[id]; ok && h.HasErrorRate {
		return h.ErrorRate
	}
	return 0
}

func effectiveWeight(c Candidate) int {
	if c.LoadFactor > 0 {
		return c.LoadFactor
	}
	if c.Concurrency > 0 {
		return c.Concurrency
	}
	return 1
}
