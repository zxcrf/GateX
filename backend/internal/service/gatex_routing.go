package service

import (
	"context"
	"log/slog"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

const gatexAccountSlotAcquireTimeout = 200 * time.Millisecond

var (
	gatexAccountSlotFailOpenWarnAt   atomic.Int64
	gatexAccountSlotFailOpenWarnSkip atomic.Int64
)

func gatexWarnAccountSlotFailOpen(accountID int64, err error) {
	nowUnix := time.Now().Unix()
	last := gatexAccountSlotFailOpenWarnAt.Load()
	if nowUnix-last < 30 {
		gatexAccountSlotFailOpenWarnSkip.Add(1)
		return
	}
	if gatexAccountSlotFailOpenWarnAt.CompareAndSwap(last, nowUnix) {
		skipped := gatexAccountSlotFailOpenWarnSkip.Swap(0)
		slog.Warn("gatex routing: account slot redis unavailable, failing open",
			"account_id", accountID, "error", err, "skipped", skipped)
	}
}

func gatexAcquireAccountSlot(ctx context.Context, cs *ConcurrencyService, accountID int64, maxConcurrency int) (*AcquireResult, error) {
	if cs == nil || maxConcurrency <= 0 {
		return &AcquireResult{Acquired: true, ReleaseFunc: func() {}}, nil
	}
	if ctx == nil {
		ctx = context.Background()
	}
	slotCtx, cancel := context.WithTimeout(ctx, gatexAccountSlotAcquireTimeout)
	defer cancel()

	res, err := cs.AcquireAccountSlot(slotCtx, accountID, maxConcurrency)
	if err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		gatexWarnAccountSlotFailOpen(accountID, err)
		return &AcquireResult{Acquired: true, ReleaseFunc: func() {}}, nil
	}
	return res, nil
}

func gatexEffectiveModelCode(ctx context.Context, requestedModel string) string {
	if m := strings.TrimSpace(requestedModel); m != "" {
		return m
	}
	return strings.TrimSpace(GatexRequestedModelFromContext(ctx))
}

// ResolveCompositeRoute resolves composite group route metadata for model/endpoint
// when a composite resolver is configured on the gateway service.
func (s *GatewayService) ResolveCompositeRoute(ctx context.Context, groupID int64, model, endpoint string) (CompositeRouteDecision, error) {
	if s == nil || s.compositeResolver == nil {
		return CompositeRouteDecision{}, nil
	}
	return s.compositeResolver.Resolve(ctx, groupID, model, endpoint)
}

func gatexCheckSticky(ctx context.Context, requestedModel string, accountID int64) (allow bool, clearBinding bool) {
	eng := loadGatexRoutingEngine()
	if eng == nil {
		return true, false
	}
	rc := GatexRoutingContextFromContext(ctx)
	return eng.AllowSticky(gatexEffectiveModelCode(ctx, requestedModel), rc.PolicyID, accountID, rc.InFallback, rc.IsVIP, rc.SensitiveHardFilter, rc.RequiredDataLevel)
}

func gatexShouldSoftDriftSticky(ctx context.Context, isStrongSticky bool) bool {
	return gatexRoutingEngineInstalled() && !isStrongSticky && GatexRoutingContextFromContext(ctx).QoSEnforced
}

func gatexShouldSkipPerAccountWait(ctx context.Context) bool {
	return gatexRoutingEngineInstalled() && GatexRoutingContextFromContext(ctx).QoSEnforced
}

func recordGatexRoutingUpstreamError(ev *OpsUpstreamErrorEvent) {
	eng := loadGatexRoutingEngine()
	if eng == nil || ev == nil || ev.AccountID <= 0 || ev.SkipMonitoring {
		return
	}
	status := ev.UpstreamStatusCode
	if status == 0 || status == 408 || status == 429 || status >= 500 ||
		ev.Kind == "request_error" || ev.Kind == "retry_exhausted" || ev.Kind == "failover" {
		eng.RecordOutcome(ev.AccountID, false, nil, 0, 0)
	}
}

func wrapGatexProbeRelease(eng GatexRoutingEngine, claimed []int64, selectedID int64, orig func()) func() {
	if eng == nil || len(claimed) == 0 {
		return orig
	}
	selectedClaimed := false
	var releaseOthers []int64
	for _, id := range claimed {
		if id == selectedID {
			selectedClaimed = true
			continue
		}
		releaseOthers = append(releaseOthers, id)
	}
	if len(releaseOthers) > 0 {
		eng.ReleaseProbes(releaseOthers)
	}
	if !selectedClaimed {
		return orig
	}
	var once sync.Once
	return func() {
		once.Do(func() {
			if orig != nil {
				orig()
			}
			eng.ReleaseProbes([]int64{selectedID})
		})
	}
}

func buildGatexCandidatesFromAccounts(accounts []*Account, loadMap map[int64]*AccountLoadInfo) []GatexRoutingCandidate {
	out := make([]GatexRoutingCandidate, 0, len(accounts))
	for _, acc := range accounts {
		if acc == nil {
			continue
		}
		inUse, loadRate := 0, 0
		if loadMap != nil {
			if li := loadMap[acc.ID]; li != nil {
				inUse = li.CurrentConcurrency
				loadRate = li.LoadRate
			}
		}
		var lastUsedMs int64
		if acc.LastUsedAt != nil {
			lastUsedMs = acc.LastUsedAt.UnixMilli()
		}
		out = append(out, GatexRoutingCandidate{
			AccountID:      acc.ID,
			Priority:       acc.Priority,
			Concurrency:    acc.Concurrency,
			LoadFactor:     acc.EffectiveLoadFactor(),
			InUse:          inUse,
			LoadRate:       loadRate,
			Platform:       acc.Platform,
			LastUsedUnixMs: lastUsedMs,
			IsOAuth:        acc.Type == AccountTypeOAuth,
		})
	}
	return out
}

func gatexRankWithFallback(ctx context.Context, eng GatexRoutingEngine, base GatexRoutingInput) (GatexRoutingOutput, bool) {
	out := eng.RankCandidates(ctx, base)
	if !base.InFallback && len(out.OrderedIDs) == 0 && len(out.RescueIDs) == 0 && eng.ModelFallbackEnabled(base.PolicyID) {
		if out.WeightSelection != nil {
			out.WeightSelection.Cancel()
		}
		eng.ReleaseProbes(out.ProbeClaimedIDs)
		fb := base
		fb.InFallback = true
		return eng.RankCandidates(ctx, fb), true
	}
	return out, false
}

func appendUniqueOrderedAccountIDs(out *GatexRoutingOutput) []int64 {
	ids := make([]int64, 0, len(out.OrderedIDs)+len(out.RescueIDs))
	seen := make(map[int64]struct{}, len(out.OrderedIDs)+len(out.RescueIDs))
	for _, id := range out.OrderedIDs {
		if _, ok := seen[id]; ok {
			continue
		}
		seen[id] = struct{}{}
		ids = append(ids, id)
	}
	for _, id := range out.RescueIDs {
		if _, ok := seen[id]; ok {
			continue
		}
		seen[id] = struct{}{}
		ids = append(ids, id)
	}
	return ids
}

func (s *defaultOpenAIAccountScheduler) trySelectByLoadBalancePoolGatex(
	ctx context.Context,
	req OpenAIAccountScheduleRequest,
	filtered []*Account,
	loadMap map[int64]*AccountLoadInfo,
	budget *openAISelectionProbeBudget,
) openAIAccountLoadSelectionAttempt {
	eng := loadGatexRoutingEngine()
	if eng == nil {
		return openAIAccountLoadSelectionAttempt{}
	}

	rc := GatexRoutingContextFromContext(ctx)
	modelCode := gatexEffectiveModelCode(ctx, req.RequestedModel)
	var groupID int64
	if req.GroupID != nil {
		groupID = *req.GroupID
	}

	buildAttempt := func(curLoadMap map[int64]*AccountLoadInfo, forceFallback bool) (attempt openAIAccountLoadSelectionAttempt, out GatexRoutingOutput, escalated bool) {
		byID := make(map[int64]openAIAccountCandidateScore, len(filtered))
		activeAccounts := make([]*Account, 0, len(filtered))
		var staleCompact []openAIAccountCandidateScore
		for _, acc := range filtered {
			if acc == nil {
				continue
			}
			li, loadKnown := curLoadMap[acc.ID]
			if !loadKnown || li == nil {
				li = &AccountLoadInfo{AccountID: acc.ID}
				loadKnown = false
			}
			cs := openAIAccountCandidateScore{
				account:   acc,
				loadInfo:  li,
				loadKnown: loadKnown,
				priority:  openAIAccountSchedulingPriority(acc),
			}
			if req.RequireCompact && openAICompactSupportTier(acc) == 0 {
				staleCompact = append(staleCompact, cs)
				continue
			}
			byID[acc.ID] = cs
			activeAccounts = append(activeAccounts, acc)
		}

		attempt.candidateCount = len(activeAccounts)
		attempt.topK = 1
		if attempt.candidateCount > 0 {
			attempt.topK = attempt.candidateCount
		}
		if req.RequireCompact && len(activeAccounts) == 0 && len(staleCompact) == 0 {
			attempt.noCompactCandidates = true
			attempt.err = ErrNoAvailableCompactAccounts
			return attempt, out, escalated
		}

		var stickyID int64
		var isStrongSticky bool
		if req.StickyPreviousAccountID > 0 && !req.PreviousResponseCanMove {
			stickyID = req.StickyPreviousAccountID
			isStrongSticky = true
		} else if req.StickyAccountID > 0 {
			stickyID = req.StickyAccountID
			isStrongSticky = req.DisableStickyEscape
		}

		in := GatexRoutingInput{
			GroupID:             groupID,
			ModelCode:           modelCode,
			PolicyID:            rc.PolicyID,
			StickyAccountID:     stickyID,
			IsStrongSticky:      isStrongSticky,
			QoSEnforced:         rc.QoSEnforced,
			InFallback:          rc.InFallback || forceFallback,
			IsVIP:               rc.IsVIP,
			SensitiveHardFilter: rc.SensitiveHardFilter,
			RequiredDataLevel:   rc.RequiredDataLevel,
			Candidates:          buildGatexCandidatesFromAccounts(activeAccounts, curLoadMap),
		}
		out, escalated = gatexRankWithFallback(ctx, eng, in)
		if out.CancelCrossRegionSticky && req.SessionHash != "" && !req.PreserveStickyBinding && s.service != nil {
			_ = s.service.deleteStickySessionAccountID(ctx, req.GroupID, req.SessionHash)
		}

		orderedIDs := appendUniqueOrderedAccountIDs(&out)
		order := make([]openAIAccountCandidateScore, 0, len(orderedIDs)+len(staleCompact))
		if req.RequireCompact {
			var tier1 []openAIAccountCandidateScore
			for _, id := range orderedIDs {
				cs, ok := byID[id]
				if !ok {
					continue
				}
				switch openAICompactSupportTier(cs.account) {
				case 2:
					order = append(order, cs)
				case 1:
					tier1 = append(tier1, cs)
				}
			}
			order = append(order, tier1...)
		} else {
			for _, id := range orderedIDs {
				if cs, ok := byID[id]; ok {
					order = append(order, cs)
				}
			}
		}
		if len(staleCompact) > 0 && s.service != nil && s.service.schedulerSnapshot != nil {
			order = append(order, sortOpenAICompactRetryCandidates(staleCompact)...)
		}

		if len(order) > 0 {
			sum, sumSq := 0.0, 0.0
			for _, cs := range order {
				lr := float64(cs.loadInfo.LoadRate)
				sum += lr
				sumSq += lr * lr
			}
			attempt.loadSkew = calcLoadSkewByMoments(sum, sumSq, len(order))
		}
		attempt.selectionOrder = order
		if len(order) == 0 {
			attempt.compactBlocked = req.RequireCompact && len(filtered) > 0
			return attempt, out, escalated
		}
		return attempt, out, escalated
	}

	cleanup := func(out GatexRoutingOutput) {
		if out.WeightSelection != nil {
			out.WeightSelection.Cancel()
		}
		eng.ReleaseProbes(out.ProbeClaimedIDs)
	}

	tryAcquireAttempt := func(att *openAIAccountLoadSelectionAttempt, out GatexRoutingOutput) (acquired bool) {
		res, compactBlocked, acquireErr := s.tryAcquireOpenAISelectionOrderWithBudget(ctx, req, att.selectionOrder, budget)
		att.compactBlocked = att.compactBlocked || compactBlocked
		if acquireErr != nil {
			cleanup(out)
			att.err = acquireErr
			return true
		}
		if res != nil && res.Account != nil {
			if out.WeightSelection != nil {
				out.WeightSelection.Commit(res.Account.ID)
			}
			res.ReleaseFunc = wrapGatexProbeRelease(eng, out.ProbeClaimedIDs, res.Account.ID, res.ReleaseFunc)
			att.result = res
			return true
		}
		return false
	}

	attempt, out, escalated := buildAttempt(loadMap, false)
	if attempt.err != nil {
		cleanup(out)
		return attempt
	}
	if len(attempt.selectionOrder) == 0 {
		cleanup(out)
		return attempt
	}

	if tryAcquireAttempt(&attempt, out) {
		return attempt
	}
	cleanup(out)

	fbLoadMap := loadMap
	if s.service != nil && s.service.concurrencyService != nil && !budget.acquireExhausted() {
		loadReq := buildOpenAIAccountLoadRequest(filtered)
		if freshLoadMap, loadErr := s.service.concurrencyService.GetAccountsLoadBatchFresh(ctx, loadReq); loadErr == nil {
			fbLoadMap = freshLoadMap
			freshAttempt, freshOut, freshEscalated := buildAttempt(freshLoadMap, false)
			escalated = escalated || freshEscalated
			if freshAttempt.err != nil {
				cleanup(freshOut)
				return freshAttempt
			}
			if len(freshAttempt.selectionOrder) > 0 {
				if tryAcquireAttempt(&freshAttempt, freshOut) {
					return freshAttempt
				}
				attempt.compactBlocked = attempt.compactBlocked || freshAttempt.compactBlocked
				attempt.selectionOrder = freshAttempt.selectionOrder
				attempt.candidateCount = freshAttempt.candidateCount
				attempt.topK = freshAttempt.topK
				attempt.loadSkew = freshAttempt.loadSkew
			}
			cleanup(freshOut)
		}
	}

	// Primary accounts existed in OrderedIDs but all failed slot acquisition (busy/full):
	// retry once with InFallback=true when policy allows same-model fallback sources.
	if !rc.InFallback && !escalated && !attempt.compactBlocked && eng.ModelFallbackEnabled(rc.PolicyID) && !budget.acquireExhausted() {
		fbAttempt, fbOut, _ := buildAttempt(fbLoadMap, true)
		if fbAttempt.err != nil {
			cleanup(fbOut)
			return fbAttempt
		}
		if len(fbAttempt.selectionOrder) > 0 {
			if tryAcquireAttempt(&fbAttempt, fbOut) {
				return fbAttempt
			}
			attempt.compactBlocked = attempt.compactBlocked || fbAttempt.compactBlocked
			attempt.selectionOrder = fbAttempt.selectionOrder
			attempt.candidateCount = fbAttempt.candidateCount
			attempt.topK = fbAttempt.topK
			attempt.loadSkew = fbAttempt.loadSkew
		}
		cleanup(fbOut)
	}

	return attempt
}

func (s *GatewayService) selectGatewayAccountWithGatexRouting(
	ctx context.Context,
	candidates []*Account,
	loadMap map[int64]*AccountLoadInfo,
	groupID *int64,
	sessionHash, requestedModel string,
	stickyAccountID int64,
) (*AccountSelectionResult, []*Account, error) {
	eng := loadGatexRoutingEngine()
	if eng == nil {
		return nil, candidates, nil
	}

	rc := GatexRoutingContextFromContext(ctx)
	var gid int64
	if groupID != nil {
		gid = *groupID
	}
	byID := make(map[int64]*Account, len(candidates))
	for _, acc := range candidates {
		if acc != nil {
			byID[acc.ID] = acc
		}
	}

	in := GatexRoutingInput{
		GroupID:             gid,
		ModelCode:           gatexEffectiveModelCode(ctx, requestedModel),
		PolicyID:            rc.PolicyID,
		StickyAccountID:     stickyAccountID,
		QoSEnforced:         rc.QoSEnforced,
		InFallback:          rc.InFallback,
		IsVIP:               rc.IsVIP,
		SensitiveHardFilter: rc.SensitiveHardFilter,
		RequiredDataLevel:   rc.RequiredDataLevel,
		Candidates:          buildGatexCandidatesFromAccounts(candidates, loadMap),
	}
	tryPass := func(passIn GatexRoutingInput) (*AccountSelectionResult, []*Account, bool, error) {
		out, escalated := gatexRankWithFallback(ctx, eng, passIn)
		if out.CancelCrossRegionSticky && sessionHash != "" && s.cache != nil {
			_ = s.cache.DeleteSessionAccountID(ctx, derefGroupID(groupID), sessionHash)
		}
		orderedIDs := appendUniqueOrderedAccountIDs(&out)

		eligible := make([]*Account, 0, len(orderedIDs))
		for _, id := range orderedIDs {
			if acc := byID[id]; acc != nil {
				eligible = append(eligible, acc)
			}
		}

		for _, acc := range eligible {
			if loadMap != nil {
				if li := loadMap[acc.ID]; li != nil && li.LoadRate >= 100 {
					continue
				}
			}
			result, err := s.tryAcquireAccountSlot(ctx, acc.ID, acc.Concurrency)
			if err != nil {
				if ctx.Err() != nil {
					break
				}
				continue
			}
			if !result.Acquired {
				continue
			}
			if !s.checkAndRegisterSession(ctx, acc, sessionHash) {
				result.ReleaseFunc()
				continue
			}
			if sessionHash != "" && s.cache != nil {
				_ = s.bindGatewayStickySessionDuringSelection(ctx, groupID, sessionHash, acc.ID)
			}
			if out.WeightSelection != nil {
				out.WeightSelection.Commit(acc.ID)
			}
			rel := wrapGatexProbeRelease(eng, out.ProbeClaimedIDs, acc.ID, result.ReleaseFunc)
			sel, err := s.newSelectionResult(ctx, acc, true, rel, nil)
			if err != nil {
				if rel != nil {
					rel()
				}
				return nil, eligible, escalated, err
			}
			return sel, eligible, escalated, nil
		}

		if out.WeightSelection != nil {
			out.WeightSelection.Cancel()
		}
		eng.ReleaseProbes(out.ProbeClaimedIDs)
		return nil, eligible, escalated, nil
	}

	sel, eligible, escalated, err := tryPass(in)
	if err != nil || sel != nil {
		return sel, eligible, err
	}
	if !in.InFallback && !escalated && eng.ModelFallbackEnabled(in.PolicyID) {
		fbIn := in
		fbIn.InFallback = true
		fbSel, fbEligible, _, fbErr := tryPass(fbIn)
		if fbErr != nil || fbSel != nil {
			return fbSel, fbEligible, fbErr
		}
		if len(fbEligible) > 0 {
			eligible = fbEligible
		}
	}
	return nil, eligible, nil
}
