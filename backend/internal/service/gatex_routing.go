package service

import (
	"context"
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

const (
	gatexAccountSlotAcquireTimeout      = 200 * time.Millisecond
	gatexStrongStickyWaitTimeoutDefault = 3 * time.Second
	gatexStrongStickyWaitTimeoutMin     = 3 * time.Second
	gatexStrongStickyWaitTimeoutMax     = 5 * time.Second
)

var (
	gatexAccountSlotFailOpenWarnAt   atomic.Int64
	gatexAccountSlotFailOpenWarnSkip atomic.Int64
	gatexStrongStickyWaitTimeoutNs   atomic.Int64
)

// SetGatexStrongStickyWaitTimeout sets the bounded single-account wait cap
// used for non-escapable strong-sticky requests while QoS is enforced.
// Values <= 0 restore the default (3s); positive values are clamped to [3s, 5s].
func SetGatexStrongStickyWaitTimeout(d time.Duration) {
	if d <= 0 {
		gatexStrongStickyWaitTimeoutNs.Store(int64(gatexStrongStickyWaitTimeoutDefault))
		return
	}
	if d < gatexStrongStickyWaitTimeoutMin {
		d = gatexStrongStickyWaitTimeoutMin
	} else if d > gatexStrongStickyWaitTimeoutMax {
		d = gatexStrongStickyWaitTimeoutMax
	}
	gatexStrongStickyWaitTimeoutNs.Store(int64(d))
}

func gatexStrongStickyWaitTimeout(ctx context.Context, configured time.Duration) time.Duration {
	if !gatexShouldSkipPerAccountWait(ctx) {
		return configured
	}
	limit := time.Duration(gatexStrongStickyWaitTimeoutNs.Load())
	if limit <= 0 {
		limit = gatexStrongStickyWaitTimeoutDefault
	}
	if configured > 0 && configured < limit {
		return configured
	}
	return limit
}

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
	start := time.Now()
	out := eng.RankCandidates(ctx, base)
	elapsedMs := time.Since(start).Milliseconds()
	if !base.InFallback && len(out.OrderedIDs) == 0 && len(out.RescueIDs) == 0 && eng.ModelFallbackEnabled(base.PolicyID) {
		if base.CollectTrace && out.Trace != nil {
			recordGatexRoutingTraceRound(ctx, base.ModelCode, "主源池 (无可用)", out, nil, 0, elapsedMs)
		}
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

func recordGatexRoutingTraceRound(
	ctx context.Context,
	modelCode string,
	poolTag string,
	out GatexRoutingOutput,
	accByID map[int64]*Account,
	selectedID int64,
	elapsedMs int64,
) {
	col := GatexCallTraceFromContext(ctx)
	if col == nil || out.Trace == nil {
		return
	}
	t := out.Trace
	roundNum := col.RoutingRoundCount() + 1
	label := fmt.Sprintf("第 %d 轮 · %s", roundNum, poolTag)
	if modelCode != "" {
		label = fmt.Sprintf("%s (%s)", label, modelCode)
	}
	r := GatexTraceRoutingRound{
		Label:           label,
		PoolTag:         poolTag,
		ModelCode:       modelCode,
		Mode:            t.Mode,
		Formula:         t.Formula,
		CandidateCount:  t.CandidateCount,
		SoftDriftSticky: out.SoftDriftSticky,
		TTFTP99Overflow: out.TTFTP99Overflow,
	}
	if len(t.Pipeline) > 0 {
		r.Pipeline = make([]GatexTraceFilterStep, len(t.Pipeline))
		for i, p := range t.Pipeline {
			r.Pipeline[i] = GatexTraceFilterStep(p)
		}
	}
	if len(t.Candidates) > 0 {
		r.Candidates = make([]GatexTraceCandidate, len(t.Candidates))
		for i, c := range t.Candidates {
			name := "#" + itoaSmall(int(c.AccountID))
			prio := "P" + itoaSmall(c.Priority)
			if acc := accByID[c.AccountID]; acc != nil {
				if strings.TrimSpace(acc.Name) != "" {
					name = acc.Name
				}
				if strings.TrimSpace(acc.Platform) != "" {
					prio = fmt.Sprintf("P%d · %s", acc.Priority, acc.Platform)
				}
			}
			status := c.Status
			reason := c.Reason
			if selectedID > 0 {
				if c.AccountID == selectedID {
					status = "selected"
				} else if status == "selected" {
					status = "backup"
					if reason != "" {
						reason += " (槽位繁忙跳过)"
					} else {
						reason = "槽位繁忙跳过"
					}
				}
			} else if status == "selected" {
				status = "backup"
				if reason != "" {
					reason += " (未获槽位)"
				}
			}
			r.Candidates[i] = GatexTraceCandidate{
				AccountID:   c.AccountID,
				AccountName: name,
				Status:      status,
				Priority:    prio,
				Metric1:     c.Metric1,
				Metric2:     c.Metric2,
				Reason:      reason,
			}
		}
	}
	col.AddRoutingRound(r, elapsedMs)
}

func recordGatexStickyHitTraceRound(ctx context.Context, modelCode string, acc *Account, reason string) {
	col := GatexCallTraceFromContext(ctx)
	if col == nil || acc == nil {
		return
	}
	roundNum := col.RoutingRoundCount() + 1
	label := fmt.Sprintf("第 %d 轮 · 粘性会话命中", roundNum)
	if modelCode != "" {
		label = fmt.Sprintf("%s (%s)", label, modelCode)
	}
	name := "#" + itoaSmall(int(acc.ID))
	if strings.TrimSpace(acc.Name) != "" {
		name = acc.Name
	}
	prio := "粘性"
	if strings.TrimSpace(acc.Platform) != "" {
		prio = fmt.Sprintf("P%d · %s", acc.Priority, acc.Platform)
	}
	col.AddRoutingRound(GatexTraceRoutingRound{
		Label:          label,
		PoolTag:        "粘性直达",
		ModelCode:      modelCode,
		Mode:           "StickyHit",
		Formula:        "强粘性会话直接命中（跳过候选池重排）",
		CandidateCount: 1,
		Pipeline: []GatexTraceFilterStep{
			{Name: "强粘性直达", Val: "命中绑定账号", Final: true},
		},
		Candidates: []GatexTraceCandidate{
			{
				AccountID:   acc.ID,
				AccountName: name,
				Status:      "selected",
				Priority:    prio,
				Metric1:     "-",
				Metric2:     "sticky",
				Reason:      reason,
			},
		},
	}, 0)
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
	collectTrace := GatexCallTraceFromContext(ctx) != nil
	var accByID map[int64]*Account
	if collectTrace {
		accByID = make(map[int64]*Account, len(filtered))
		for _, acc := range filtered {
			if acc != nil {
				accByID[acc.ID] = acc
			}
		}
	}
	var groupID int64
	if req.GroupID != nil {
		groupID = *req.GroupID
	}

	buildAttempt := func(curLoadMap map[int64]*AccountLoadInfo, forceFallback bool) (attempt openAIAccountLoadSelectionAttempt, out GatexRoutingOutput, escalated bool, rankMs int64) {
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
			return attempt, out, escalated, 0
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
			CollectTrace:        collectTrace,
		}
		rankStart := time.Now()
		out, escalated = gatexRankWithFallback(ctx, eng, in)
		rankMs = time.Since(rankStart).Milliseconds()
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
			return attempt, out, escalated, rankMs
		}
		return attempt, out, escalated, rankMs
	}

	cleanup := func(out GatexRoutingOutput) {
		if out.WeightSelection != nil {
			out.WeightSelection.Cancel()
		}
		eng.ReleaseProbes(out.ProbeClaimedIDs)
	}

	recordPoolTag := func(isFB, esc, overflow bool) string {
		if overflow {
			return "TTFT P99 溢出备源"
		}
		if isFB || esc {
			return "同模型备源池"
		}
		return "主源池"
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

	attempt, out, escalated, rankMs := buildAttempt(loadMap, false)
	if attempt.err != nil {
		if collectTrace && out.Trace != nil {
			recordGatexRoutingTraceRound(ctx, modelCode, recordPoolTag(rc.InFallback, escalated, out.TTFTP99Overflow), out, accByID, 0, rankMs)
		}
		cleanup(out)
		return attempt
	}
	if len(attempt.selectionOrder) == 0 {
		if collectTrace && out.Trace != nil {
			recordGatexRoutingTraceRound(ctx, modelCode, recordPoolTag(rc.InFallback, escalated, out.TTFTP99Overflow), out, accByID, 0, rankMs)
		}
		cleanup(out)
		return attempt
	}

	if tryAcquireAttempt(&attempt, out) {
		if collectTrace && out.Trace != nil {
			var selID int64
			if attempt.result != nil && attempt.result.Account != nil {
				selID = attempt.result.Account.ID
			}
			recordGatexRoutingTraceRound(ctx, modelCode, recordPoolTag(rc.InFallback, escalated, out.TTFTP99Overflow), out, accByID, selID, rankMs)
		}
		return attempt
	}
	if collectTrace && out.Trace != nil {
		recordGatexRoutingTraceRound(ctx, modelCode, recordPoolTag(rc.InFallback, escalated, out.TTFTP99Overflow)+" (未获槽)", out, accByID, 0, rankMs)
	}
	cleanup(out)

	fbLoadMap := loadMap
	if s.service != nil && s.service.concurrencyService != nil && !budget.acquireExhausted() {
		loadReq := buildOpenAIAccountLoadRequest(filtered)
		if freshLoadMap, loadErr := s.service.concurrencyService.GetAccountsLoadBatchFresh(ctx, loadReq); loadErr == nil {
			fbLoadMap = freshLoadMap
			freshAttempt, freshOut, freshEscalated, freshMs := buildAttempt(freshLoadMap, false)
			escalated = escalated || freshEscalated
			if freshAttempt.err != nil {
				if collectTrace && freshOut.Trace != nil {
					recordGatexRoutingTraceRound(ctx, modelCode, recordPoolTag(rc.InFallback, freshEscalated, freshOut.TTFTP99Overflow)+" (刷新)", freshOut, accByID, 0, freshMs)
				}
				cleanup(freshOut)
				return freshAttempt
			}
			if len(freshAttempt.selectionOrder) > 0 {
				if tryAcquireAttempt(&freshAttempt, freshOut) {
					if collectTrace && freshOut.Trace != nil {
						var selID int64
						if freshAttempt.result != nil && freshAttempt.result.Account != nil {
							selID = freshAttempt.result.Account.ID
						}
						recordGatexRoutingTraceRound(ctx, modelCode, recordPoolTag(rc.InFallback, freshEscalated, freshOut.TTFTP99Overflow)+" (刷新)", freshOut, accByID, selID, freshMs)
					}
					return freshAttempt
				}
				if collectTrace && freshOut.Trace != nil {
					recordGatexRoutingTraceRound(ctx, modelCode, recordPoolTag(rc.InFallback, freshEscalated, freshOut.TTFTP99Overflow)+" (刷新未获槽)", freshOut, accByID, 0, freshMs)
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
		fbAttempt, fbOut, _, fbMs := buildAttempt(fbLoadMap, true)
		if fbAttempt.err != nil {
			if collectTrace && fbOut.Trace != nil {
				recordGatexRoutingTraceRound(ctx, modelCode, "同模型备源池 (补位)", fbOut, accByID, 0, fbMs)
			}
			cleanup(fbOut)
			return fbAttempt
		}
		if len(fbAttempt.selectionOrder) > 0 {
			if tryAcquireAttempt(&fbAttempt, fbOut) {
				if collectTrace && fbOut.Trace != nil {
					var selID int64
					if fbAttempt.result != nil && fbAttempt.result.Account != nil {
						selID = fbAttempt.result.Account.ID
					}
					recordGatexRoutingTraceRound(ctx, modelCode, "同模型备源池 (补位)", fbOut, accByID, selID, fbMs)
				}
				return fbAttempt
			}
			if collectTrace && fbOut.Trace != nil {
				recordGatexRoutingTraceRound(ctx, modelCode, "同模型备源池 (未获槽)", fbOut, accByID, 0, fbMs)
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

	collectTrace := GatexCallTraceFromContext(ctx) != nil
	modelCode := gatexEffectiveModelCode(ctx, requestedModel)
	in := GatexRoutingInput{
		GroupID:             gid,
		ModelCode:           modelCode,
		PolicyID:            rc.PolicyID,
		StickyAccountID:     stickyAccountID,
		QoSEnforced:         rc.QoSEnforced,
		InFallback:          rc.InFallback,
		IsVIP:               rc.IsVIP,
		SensitiveHardFilter: rc.SensitiveHardFilter,
		RequiredDataLevel:   rc.RequiredDataLevel,
		Candidates:          buildGatexCandidatesFromAccounts(candidates, loadMap),
		CollectTrace:        collectTrace,
	}
	tryPass := func(passIn GatexRoutingInput) (*AccountSelectionResult, []*Account, bool, error) {
		rankStart := time.Now()
		out, escalated := gatexRankWithFallback(ctx, eng, passIn)
		rankMs := time.Since(rankStart).Milliseconds()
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

		poolTag := "主源池"
		if out.TTFTP99Overflow {
			poolTag = "TTFT P99 溢出备源"
		} else if passIn.InFallback || escalated {
			poolTag = "同模型备源池"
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
				if collectTrace && out.Trace != nil {
					recordGatexRoutingTraceRound(ctx, modelCode, poolTag, out, byID, 0, rankMs)
				}
				return nil, eligible, escalated, err
			}
			if collectTrace && out.Trace != nil {
				recordGatexRoutingTraceRound(ctx, modelCode, poolTag, out, byID, acc.ID, rankMs)
			}
			return sel, eligible, escalated, nil
		}

		if collectTrace && out.Trace != nil {
			recordGatexRoutingTraceRound(ctx, modelCode, poolTag+" (未获槽)", out, byID, 0, rankMs)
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
