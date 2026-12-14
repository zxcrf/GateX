package gatex

import (
	"context"

	"github.com/Wei-Shaw/sub2api/internal/gatex/routing"
	"github.com/Wei-Shaw/sub2api/internal/service"
)

type routingEngineAdapter struct {
	eng *routing.Engine
}

func newRoutingEngineAdapter(eng *routing.Engine) service.GatexRoutingEngine {
	if eng == nil {
		return nil
	}
	return &routingEngineAdapter{eng: eng}
}

func (a *routingEngineAdapter) RankCandidates(ctx context.Context, in service.GatexRoutingInput) service.GatexRoutingOutput {
	cands := make([]routing.Candidate, 0, len(in.Candidates))
	for _, c := range in.Candidates {
		cands = append(cands, routing.Candidate{
			AccountID:      c.AccountID,
			Priority:       c.Priority,
			Concurrency:    c.Concurrency,
			LoadFactor:     c.LoadFactor,
			InUse:          c.InUse,
			LoadRate:       c.LoadRate,
			Platform:       c.Platform,
			LastUsedUnixMs: c.LastUsedUnixMs,
			IsOAuth:        c.IsOAuth,
		})
	}
	out := a.eng.RankCandidates(ctx, routing.RankInput{
		GroupID:             in.GroupID,
		ModelCode:           in.ModelCode,
		PolicyID:            in.PolicyID,
		StickyAccountID:     in.StickyAccountID,
		IsStrongSticky:      in.IsStrongSticky,
		QoSEnforced:         in.QoSEnforced,
		InFallback:          in.InFallback,
		IsVIP:               in.IsVIP,
		SensitiveHardFilter: in.SensitiveHardFilter,
		RequiredDataLevel:   in.RequiredDataLevel,
		Candidates:          cands,
		CollectTrace:        in.CollectTrace,
	})
	var ws service.GatexWeightSelection
	if out.WeightSelection != nil {
		ws = out.WeightSelection
	}
	return service.GatexRoutingOutput{
		OrderedIDs:              out.OrderedIDs,
		RescueIDs:               out.RescueIDs,
		ProbeClaimedIDs:         out.ProbeClaimedIDs,
		SoftDriftSticky:         out.SoftDriftSticky,
		CancelCrossRegionSticky: out.CancelCrossRegionSticky,
		TTFTP99Overflow:         out.TTFTP99Overflow,
		WeightSelection:         ws,
		Trace:                   convertRoutingTrace(out.Trace),
	}
}

func convertRoutingTrace(t *routing.RankTrace) *service.GatexRoutingTrace {
	if t == nil {
		return nil
	}
	res := &service.GatexRoutingTrace{
		Mode:           t.Mode,
		Formula:        t.Formula,
		CandidateCount: t.CandidateCount,
	}
	if len(t.Pipeline) > 0 {
		res.Pipeline = make([]service.GatexRoutingFilterStep, len(t.Pipeline))
		for i, p := range t.Pipeline {
			res.Pipeline[i] = service.GatexRoutingFilterStep{
				Name:  p.Name,
				Val:   p.Val,
				Hit:   p.Hit,
				Final: p.Final,
			}
		}
	}
	if len(t.Candidates) > 0 {
		res.Candidates = make([]service.GatexRoutingCandidateTrace, len(t.Candidates))
		for i, c := range t.Candidates {
			res.Candidates[i] = service.GatexRoutingCandidateTrace{
				AccountID: c.AccountID,
				Priority:  c.Priority,
				Status:    c.Status,
				Metric1:   c.Metric1,
				Metric2:   c.Metric2,
				Reason:    c.Reason,
			}
		}
	}
	return res
}

func (a *routingEngineAdapter) AllowSticky(modelCode string, policyID, accountID int64, inFallback, isVIP, sensitiveHard bool, requiredDataLevel int) (bool, bool) {
	return a.eng.AllowSticky(modelCode, policyID, accountID, inFallback, isVIP, sensitiveHard, requiredDataLevel)
}

func (a *routingEngineAdapter) ReleaseProbes(accountIDs []int64) {
	a.eng.ReleaseProbes(accountIDs)
}

func (a *routingEngineAdapter) ModelFallbackEnabled(policyID int64) bool {
	return a.eng.ModelFallbackEnabled(policyID)
}

func (a *routingEngineAdapter) ResolveFallbackModels(modelCode string, policyID int64) []string {
	return a.eng.ResolveFallbackModels(modelCode, policyID)
}

func (a *routingEngineAdapter) RecordOutcome(accountID int64, success bool, firstTokenMs *int, durationMs int, outputTokens int) {
	a.eng.RecordOutcome(accountID, success, firstTokenMs, durationMs, outputTokens)
}
