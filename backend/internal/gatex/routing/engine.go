package routing

import (
	"context"
	"fmt"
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
	CollectTrace        bool
}

const maxTraceCandidates = 20

// TraceFilterStep summarizes one filter stage in RankCandidates for call tracing.
type TraceFilterStep struct {
	Name  string
	Val   string
	Hit   bool
	Final bool
}

// TraceCandidate captures one candidate's ranking metrics or exclusion reason for call tracing.
type TraceCandidate struct {
	AccountID int64
	Priority  int
	Status    string // selected | backup | excluded
	Metric1   string
	Metric2   string
	Reason    string
}

// RankTrace captures the 5-stage filtering pipeline, formula, and per-candidate ranking basis.
type RankTrace struct {
	Mode           string
	Formula        string
	CandidateCount int
	Pipeline       []TraceFilterStep
	Candidates     []TraceCandidate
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
	Trace                   *RankTrace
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
	var tr *rankTraceBuilder
	if in.CollectTrace {
		tr = newRankTraceBuilder(in.Candidates, policy, params)
	}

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
	if tr != nil {
		tr.recordSecurity(in.Candidates, secCandidates, snap, sensitiveHard, in.RequiredDataLevel)
	}
	if len(secCandidates) == 0 {
		if tr != nil {
			out.Trace = tr.build(&out, in.InFallback)
		}
		return out
	}

	// 2. VIP fast-tier strict exclusion (hard_filter) constrains all candidate pools when enabled.
	vipEnabled := in.IsVIP && policy.VIPFastTierEnabled
	vipHard := vipEnabled && params.VIPFastTierAction == VIPActionHardFilter
	if vipHard {
		beforeVIP := secCandidates
		secCandidates = filterByFastTier(secCandidates, snap)
		if tr != nil {
			tr.recordVIP(beforeVIP, secCandidates, vipEnabled, true)
		}
		if len(secCandidates) == 0 {
			if tr != nil {
				out.Trace = tr.build(&out, in.InFallback)
			}
			return out
		}
	} else if tr != nil {
		tr.recordVIP(secCandidates, secCandidates, vipEnabled, false)
	}

	// 3. Fallback mode isolates fallback-only sources and preserves configured fallback_priority ordering.
	if in.InFallback {
		fbPool := filterBySourceRole(secCandidates, mv, true)
		if tr != nil {
			tr.recordSourceRole(secCandidates, fbPool, true)
		}
		if len(fbPool) == 0 {
			if tr != nil {
				tr.recordFallbackTail(0)
				out.Trace = tr.build(&out, true)
			}
			return out
		}
		sortedFB := sortByFallbackOrder(fbPool, mv)
		out.OrderedIDs = extractIDs(sortedFB)
		if tr != nil {
			tr.recordFallbackPool(sortedFB)
			out.Trace = tr.build(&out, true)
		}
		return out
	}

	// 4. Primary pool isolation from published catalog view.
	pool := filterBySourceRole(secCandidates, mv, false)
	if tr != nil {
		tr.recordSourceRole(secCandidates, pool, false)
	}
	if len(pool) == 0 {
		if tr != nil {
			out.Trace = tr.build(&out, false)
		}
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
				sortedOV := sortByFallbackOrder(overflowPool, mv)
				out.OrderedIDs = extractIDs(sortedOV)
				if tr != nil {
					tr.recordP99Overflow(pool, overflowPool)
					tr.recordFallbackPool(sortedOV)
					out.Trace = tr.build(&out, true)
				}
				return out
			}
			if tr != nil {
				tr.recordP99Overflow(pool, nil)
				out.Trace = tr.build(&out, true)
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
			if tr != nil {
				tr.recordP99Filtered(p99.ExcludedIDs, len(filtered))
			}
			pool = filtered
			if len(pool) == 0 {
				if tr != nil {
					out.Trace = tr.build(&out, false)
				}
				return out
			}
		} else if tr != nil {
			tr.recordP99Healthy(len(pool))
		}
	} else if tr != nil {
		tr.recordP99Disabled()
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
	if tr != nil {
		tr.recordStickyFinal(in.StickyAccountID, stickyPreferred, out.CancelCrossRegionSticky, out.SoftDriftSticky, len(pool))
	}

	if vipPrefer && params.VIPCrossPriority {
		// Legacy compatibility branch when older strategy_params have vip_cross_priority=true.
		fastPool, normalPool := splitByFastTier(pool, snap)
		var ws *WeightSelection
		if policy.SelectionMode == ModeWeight && e != nil && e.weights != nil {
			ws = &WeightSelection{tracker: e.weights}
		}
		orderedFast, claimedFast := e.rankTiers(fastPool, in, policy, params, stickyPreferred, false, healthMap, ws, now, tr)
		orderedNormal, claimedNormal := e.rankTiers(normalPool, in, policy, params, stickyPreferred, false, healthMap, ws, now, tr)
		out.OrderedIDs = append(orderedFast, orderedNormal...)
		out.ProbeClaimedIDs = append(out.ProbeClaimedIDs, claimedFast...)
		out.ProbeClaimedIDs = append(out.ProbeClaimedIDs, claimedNormal...)
		out.WeightSelection = ws
		if tr != nil {
			out.Trace = tr.build(&out, false)
		}
		return out
	}

	var ws *WeightSelection
	if policy.SelectionMode == ModeWeight && e != nil && e.weights != nil {
		ws = &WeightSelection{tracker: e.weights}
	}
	ordered, claimed := e.rankTiers(pool, in, policy, params, stickyPreferred, vipPrefer, healthMap, ws, now, tr)
	out.OrderedIDs = ordered
	out.ProbeClaimedIDs = append(out.ProbeClaimedIDs, claimed...)
	out.WeightSelection = ws
	if tr != nil {
		out.Trace = tr.build(&out, false)
	}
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
	tr *rankTraceBuilder,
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
				idsF, clF := e.rankSingleTier(fast, tier, in, policy, params, stickyID, healthMap, ws, now, tr)
				idsN, clN := e.rankSingleTier(normal, tier, in, policy, params, stickyID, healthMap, ws, now, tr)
				out = append(out, idsF...)
				out = append(out, idsN...)
				claimed = append(claimed, clF...)
				claimed = append(claimed, clN...)
				continue
			}
		}
		ids, cl := e.rankSingleTier(members, tier, in, policy, params, stickyID, healthMap, ws, now, tr)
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
	tr *rankTraceBuilder,
) ([]int64, []int64) {
	if len(members) <= 1 {
		if tr != nil && len(members) == 1 {
			c := members[0]
			tr.recordSingleCandidate(c, policy.SelectionMode, healthMap, stickyID)
		}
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
			res := ws.tracker.ReserveTracked(key, wMembers, stickyID, params.WeightAffinityTolerance, now, tr != nil)
			if res != nil {
				ws.reservations = append(ws.reservations, res)
				if tr != nil {
					tr.recordWeightCandidates(members, res, params.WeightAffinityTolerance)
				}
				return res.Order, nil
			}
		}
		sorted := append([]Candidate(nil), members...)
		sort.SliceStable(sorted, func(i, j int) bool {
			return effectiveWeight(sorted[i]) > effectiveWeight(sorted[j])
		})
		if tr != nil {
			for idx, c := range sorted {
				tr.setDetail(c.AccountID,
					fmt.Sprintf("w=%d (无信用追踪)", effectiveWeight(c)),
					fmt.Sprintf("Load %d%%", c.LoadRate),
					fmt.Sprintf("同优先级 #%d 按有效权重排序", idx+1),
				)
			}
		}
		return extractIDs(sorted), nil

	case ModeTTFT:
		var randFn func() float64
		if e != nil {
			randFn = e.randFn
		}
		return rankByLatencyMetric(members, healthMap, params, stickyID, in.IsStrongSticky, e.Probes(), now, true, randFn, tr)

	case ModeTPOT:
		var randFn func() float64
		if e != nil {
			randFn = e.randFn
		}
		return rankByLatencyMetric(members, healthMap, params, stickyID, in.IsStrongSticky, e.Probes(), now, false, randFn, tr)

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
		if tr != nil {
			for idx, c := range sorted {
				isSticky := stickyID > 0 && c.AccountID == stickyID && (in.IsStrongSticky || c.LoadRate < 100)
				reason := fmt.Sprintf("P%d 第 #%d 位 (LoadRate=%d%%)", c.Priority, idx+1, c.LoadRate)
				if isSticky {
					reason = fmt.Sprintf("粘性会话优先 · %s", reason)
				}
				tr.setDetail(c.AccountID,
					fmt.Sprintf("Load %d%%", c.LoadRate),
					fmt.Sprintf("Err %.1f%%", errorRateOf(healthMap, c.AccountID)*100),
					reason,
				)
			}
		}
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
	tr *rankTraceBuilder,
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
	if tr != nil {
		metricName := "TPOT"
		if isTTFT {
			metricName = "TTFT"
		}
		for _, item := range items {
			m2 := fmt.Sprintf("Load %d%% · Err %.1f%%", item.c.LoadRate, item.err*100)
			var m1, reason string
			switch {
			case item.probe:
				m1 = "探针租约 (Cold/Stale)"
				reason = fmt.Sprintf("冷启/陈旧节点优先单飞探针 (%s)", metricName)
			case item.noMetric:
				m1 = fmt.Sprintf("无 %s 指标", metricName)
				reason = "已有近况但无延迟样本，排于有效分档之后"
			default:
				band := bandOf(item.val)
				m1 = fmt.Sprintf("%.0fms · Band %d", item.val, band)
				isSticky := stickyID > 0 && item.c.AccountID == stickyID && (isStrongSticky || item.c.LoadRate < 100)
				if isSticky {
					reason = fmt.Sprintf("%s Band %d + 粘性保留", metricName, band)
				} else {
					reason = fmt.Sprintf("%s Band %d (min=%.0fms, ε=%.0f%%)", metricName, band, minPositive, params.TieEpsilonRatio*100)
				}
			}
			tr.setDetail(item.c.AccountID, m1, m2, reason)
		}
	}
	return out, claimed
}

type rankTraceBuilder struct {
	all         []Candidate
	byID        map[int64]Candidate
	policy      *Policy
	params      StrategyParams
	pipeline    []TraceFilterStep
	excluded    map[int64]string
	details     map[int64]TraceCandidate
}

func newRankTraceBuilder(all []Candidate, policy *Policy, params StrategyParams) *rankTraceBuilder {
	byID := make(map[int64]Candidate, len(all))
	for _, c := range all {
		byID[c.AccountID] = c
	}
	return &rankTraceBuilder{
		all:      all,
		byID:     byID,
		policy:   policy,
		params:   params,
		pipeline: make([]TraceFilterStep, 0, 5),
		excluded: make(map[int64]string),
		details:  make(map[int64]TraceCandidate, len(all)),
	}
}

func (b *rankTraceBuilder) setDetail(id int64, m1, m2, reason string) {
	c := b.byID[id]
	b.details[id] = TraceCandidate{
		AccountID: id,
		Priority:  c.Priority,
		Metric1:   m1,
		Metric2:   m2,
		Reason:    reason,
	}
}

func (b *rankTraceBuilder) markDropped(before, after []Candidate, reasonFn func(Candidate) string) {
	kept := make(map[int64]struct{}, len(after))
	for _, c := range after {
		kept[c.AccountID] = struct{}{}
	}
	for _, c := range before {
		if _, ok := kept[c.AccountID]; !ok {
			if _, already := b.excluded[c.AccountID]; !already {
				b.excluded[c.AccountID] = reasonFn(c)
			}
		}
	}
}

func (b *rankTraceBuilder) recordSecurity(before, after []Candidate, snap *Snapshot, sensitiveHard bool, requiredDataLevel int) {
	if !sensitiveHard && requiredDataLevel <= 0 {
		b.pipeline = append(b.pipeline, TraceFilterStep{
			Name: "1. 安全与密级",
			Val:  fmt.Sprintf("直通 (%d)", len(after)),
		})
		return
	}
	b.markDropped(before, after, func(c Candidate) string {
		attr := snap.ProviderAttrOf(c.AccountID)
		if sensitiveHard && attr.Region != RegionInternal {
			return fmt.Sprintf("跨境区域硬过滤剔除 (region=%s)", attr.Region)
		}
		return fmt.Sprintf("数据密级不足剔除 (level=%d < %d)", attr.MaxDataLevel, requiredDataLevel)
	})
	b.pipeline = append(b.pipeline, TraceFilterStep{
		Name: "1. 安全与密级",
		Val:  fmt.Sprintf("%d → %d", len(before), len(after)),
		Hit:  len(after) < len(before),
	})
}

func (b *rankTraceBuilder) recordVIP(before, after []Candidate, vipEnabled, vipHard bool) {
	if vipHard {
		b.markDropped(before, after, func(Candidate) string {
			return "非 VIP 快通道节点剔除 (hard_filter)"
		})
		b.pipeline = append(b.pipeline, TraceFilterStep{
			Name: "2. VIP 快通道",
			Val:  fmt.Sprintf("hard_filter %d → %d", len(before), len(after)),
			Hit:  len(after) < len(before),
		})
		return
	}
	if vipEnabled {
		b.pipeline = append(b.pipeline, TraceFilterStep{
			Name: "2. VIP 快通道",
			Val:  fmt.Sprintf("prefer_only (%d)", len(after)),
			Hit:  true,
		})
		return
	}
	b.pipeline = append(b.pipeline, TraceFilterStep{
		Name: "2. VIP 快通道",
		Val:  "未触发",
	})
}

func (b *rankTraceBuilder) recordSourceRole(before, after []Candidate, inFallback bool) {
	if inFallback {
		b.markDropped(before, after, func(Candidate) string {
			return "非备源池节点 (主备隔离)"
		})
		b.pipeline = append(b.pipeline, TraceFilterStep{
			Name: "3. 主备隔离",
			Val:  fmt.Sprintf("备源池 %d", len(after)),
			Hit:  len(after) < len(before),
		})
		return
	}
	b.markDropped(before, after, func(Candidate) string {
		return "仅备源节点隔离 (非主源池)"
	})
	b.pipeline = append(b.pipeline, TraceFilterStep{
		Name: "3. 主备隔离",
		Val:  fmt.Sprintf("主源池 %d", len(after)),
		Hit:  len(after) < len(before),
	})
}

func (b *rankTraceBuilder) recordFallbackTail(count int) {
	b.pipeline = append(b.pipeline,
		TraceFilterStep{Name: "4. TTFT P99", Val: "备源模式跳过"},
		TraceFilterStep{Name: "5. 粘性与最终", Val: fmt.Sprintf("备源候选 %d", count), Final: true},
	)
}

func (b *rankTraceBuilder) recordFallbackPool(sortedFB []Candidate) {
	if len(b.pipeline) == 3 {
		b.recordFallbackTail(len(sortedFB))
	}
	for idx, c := range sortedFB {
		b.setDetail(c.AccountID,
			fmt.Sprintf("Load %d%%", c.LoadRate),
			"备源池",
			fmt.Sprintf("按 fallback_priority 第 #%d 位", idx+1),
		)
	}
}

func (b *rankTraceBuilder) recordP99Overflow(primaryPool, overflowPool []Candidate) {
	b.markDropped(primaryPool, nil, func(Candidate) string {
		return "主源 TTFT P99 全部超限，溢出至备源池"
	})
	b.pipeline = append(b.pipeline,
		TraceFilterStep{Name: "4. TTFT P99", Val: "全部超限 → 溢出备源", Hit: true},
		TraceFilterStep{Name: "5. 粘性与最终", Val: fmt.Sprintf("备源溢出 %d", len(overflowPool)), Hit: true, Final: true},
	)
}

func (b *rankTraceBuilder) recordP99Filtered(excludedIDs map[int64]struct{}, remaining int) {
	for id := range excludedIDs {
		if _, already := b.excluded[id]; !already {
			b.excluded[id] = "TTFT P99 连续超限剔除"
		}
	}
	b.pipeline = append(b.pipeline, TraceFilterStep{
		Name: "4. TTFT P99",
		Val:  fmt.Sprintf("剔除 %d 慢源 → %d", len(excludedIDs), remaining),
		Hit:  true,
	})
}

func (b *rankTraceBuilder) recordP99Healthy(remaining int) {
	b.pipeline = append(b.pipeline, TraceFilterStep{
		Name: "4. TTFT P99",
		Val:  fmt.Sprintf("健康正常 (%d)", remaining),
	})
}

func (b *rankTraceBuilder) recordP99Disabled() {
	b.pipeline = append(b.pipeline, TraceFilterStep{
		Name: "4. TTFT P99",
		Val:  "未启用",
	})
}

func (b *rankTraceBuilder) recordStickyFinal(reqSticky, effectiveSticky int64, cancelCross, softDrift bool, count int) {
	stickyNote := "无粘性"
	switch {
	case cancelCross:
		stickyNote = "跨区粘性解绑"
	case softDrift:
		stickyNote = "高负载软漂移"
	case effectiveSticky > 0:
		stickyNote = fmt.Sprintf("粘性 #%d", effectiveSticky)
	case reqSticky > 0:
		stickyNote = "粘性跳过"
	}
	b.pipeline = append(b.pipeline, TraceFilterStep{
		Name:  "5. 粘性与最终",
		Val:   fmt.Sprintf("%s · 候选 %d", stickyNote, count),
		Hit:   cancelCross || softDrift,
		Final: true,
	})
}

func (b *rankTraceBuilder) recordSingleCandidate(c Candidate, mode string, healthMap map[int64]AccountHealth, stickyID int64) {
	reason := "同优先级唯一候选"
	if stickyID > 0 && c.AccountID == stickyID {
		reason = "粘性命中且同优先级唯一候选"
	}
	switch mode {
	case ModeWeight:
		b.setDetail(c.AccountID, fmt.Sprintf("w=%d", effectiveWeight(c)), fmt.Sprintf("Load %d%%", c.LoadRate), reason)
	case ModeTTFT:
		val := "-"
		if h, ok := healthMap[c.AccountID]; ok && h.HasTTFTEwma && h.TTFTEwmaMs > 0 {
			val = fmt.Sprintf("%.0fms", h.TTFTEwmaMs)
		}
		b.setDetail(c.AccountID, val, fmt.Sprintf("Load %d%% · Err %.1f%%", c.LoadRate, errorRateOf(healthMap, c.AccountID)*100), reason)
	case ModeTPOT:
		val := "-"
		if h, ok := healthMap[c.AccountID]; ok && h.HasTPOTEwma && h.TPOTEwmaMs > 0 {
			val = fmt.Sprintf("%.0fms", h.TPOTEwmaMs)
		}
		b.setDetail(c.AccountID, val, fmt.Sprintf("Load %d%% · Err %.1f%%", c.LoadRate, errorRateOf(healthMap, c.AccountID)*100), reason)
	default:
		b.setDetail(c.AccountID, fmt.Sprintf("Load %d%%", c.LoadRate), fmt.Sprintf("Err %.1f%%", errorRateOf(healthMap, c.AccountID)*100), reason)
	}
}

func (b *rankTraceBuilder) recordWeightCandidates(members []Candidate, res *WeightReservation, tolerance int) {
	orderPos := make(map[int64]int, len(res.Order))
	for idx, id := range res.Order {
		orderPos[id] = idx + 1
	}
	for _, c := range members {
		w := res.Weights[c.AccountID]
		cb := res.CreditsBefore[c.AccountID]
		ca := res.CreditsAfter[c.AccountID]
		m1 := fmt.Sprintf("w=%d · credit %.1f→%.1f", w, cb, ca)
		m2 := fmt.Sprintf("在途 %d / Load %d%%", c.InUse, c.LoadRate)
		if res.RetainedID == c.AccountID {
			m2 = fmt.Sprintf("粘性保留 (容差 %d)", tolerance)
		} else if res.EscapedID == c.AccountID {
			m2 = fmt.Sprintf("超出容差 %d 漂移", tolerance)
		}
		pos := orderPos[c.AccountID]
		reason := fmt.Sprintf("SWRR 第 #%d 位 (信用分 %.1f)", pos, cb)
		if res.RetainedID == c.AccountID {
			reason = fmt.Sprintf("粘性未超容差保留 (#%d)", pos)
		}
		b.setDetail(c.AccountID, m1, m2, reason)
	}
}

func (b *rankTraceBuilder) displayModeFormula(isFallback bool) (string, string) {
	if isFallback {
		return "FallbackOrder", "按目录配置的 fallback_priority 顺序择优"
	}
	mode := ModeDefault
	if b.policy != nil && b.policy.SelectionMode != "" {
		mode = b.policy.SelectionMode
	}
	switch mode {
	case ModeWeight:
		return "ModeWeight", fmt.Sprintf("Priority ASC → SWRR Credit DESC (容差 %d) → ErrorRate ASC → InUse ASC", b.params.WeightAffinityTolerance)
	case ModeTTFT:
		return "ModeTTFT", fmt.Sprintf("Priority ASC → Probe → TTFT EWMA Band (ε=%.0f%%) → Sticky → LoadRate ASC", b.params.TieEpsilonRatio*100)
	case ModeTPOT:
		return "ModeTPOT", fmt.Sprintf("Priority ASC → Probe → TPOT EWMA Band (ε=%.0f%%) → Sticky → LoadRate ASC", b.params.TieEpsilonRatio*100)
	default:
		return "ModeDefault", "Priority ASC → Sticky → LoadRate ASC → ErrorRate ASC → Random"
	}
}

func (b *rankTraceBuilder) build(out *RankOutput, isFallback bool) *RankTrace {
	mode, formula := b.displayModeFormula(isFallback)
	cands := make([]TraceCandidate, 0, min(maxTraceCandidates, len(b.all)))
	seen := make(map[int64]struct{}, maxTraceCandidates)

	appendEntry := func(id int64, status, fallbackReason string) {
		if len(cands) >= maxTraceCandidates {
			return
		}
		if _, ok := seen[id]; ok {
			return
		}
		seen[id] = struct{}{}
		entry, has := b.details[id]
		if !has {
			c := b.byID[id]
			entry = TraceCandidate{
				AccountID: id,
				Priority:  c.Priority,
				Metric1:   fmt.Sprintf("Load %d%%", c.LoadRate),
				Metric2:   "-",
				Reason:    fallbackReason,
			}
		} else if entry.Reason == "" {
			entry.Reason = fallbackReason
		}
		entry.Status = status
		cands = append(cands, entry)
	}

	for i, id := range out.OrderedIDs {
		st := "backup"
		if i == 0 {
			st = "selected"
		}
		appendEntry(id, st, "候选队列排序")
	}
	for _, id := range out.RescueIDs {
		appendEntry(id, "backup", "TTFT P99 兜底救援主源")
	}
	for _, c := range b.all {
		if len(cands) >= maxTraceCandidates {
			break
		}
		if _, ok := seen[c.AccountID]; ok {
			continue
		}
		reason := b.excluded[c.AccountID]
		if reason == "" {
			reason = "未进入最终候选"
		}
		seen[c.AccountID] = struct{}{}
		cands = append(cands, TraceCandidate{
			AccountID: c.AccountID,
			Priority:  c.Priority,
			Status:    "excluded",
			Metric1:   fmt.Sprintf("Load %d%%", c.LoadRate),
			Metric2:   "-",
			Reason:    reason,
		})
	}

	return &RankTrace{
		Mode:           mode,
		Formula:        formula,
		CandidateCount: len(b.all),
		Pipeline:       b.pipeline,
		Candidates:     cands,
	}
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
