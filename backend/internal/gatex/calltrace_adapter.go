package gatex

import (
	"github.com/Wei-Shaw/sub2api/internal/gatex/calltrace"
	"github.com/Wei-Shaw/sub2api/internal/service"
)

type callTraceAdapter struct {
	svc *calltrace.Service
}

func newCallTraceAdapter(svc *calltrace.Service) service.GatexCallTraceSink {
	if svc == nil {
		return nil
	}
	return &callTraceAdapter{svc: svc}
}

func (a *callTraceAdapter) EnqueueTrace(payload *service.GatexCallTraceSnapshot) {
	if a == nil || a.svc == nil || payload == nil {
		return
	}
	a.svc.Enqueue(convertSnapshotToRecord(payload))
}

func convertSnapshotToRecord(s *service.GatexCallTraceSnapshot) *calltrace.TraceRecord {
	if s == nil {
		return nil
	}
	rec := &calltrace.TraceRecord{
		RequestID:      s.RequestID,
		NativeUserID:   s.NativeUserID,
		APIKeyID:       s.APIKeyID,
		GroupID:        s.GroupID,
		RequestedModel: s.RequestedModel,
		RoutingMode:    s.RoutingMode,
		StatusCode:     s.StatusCode,
		TotalMs:        s.TotalMs,
		CreatedAt:      s.CreatedAt,
		ShortCircuit:   s.ShortCircuit,
	}
	if len(s.OutcomePills) > 0 {
		rec.OutcomePills = make([]calltrace.OutcomePill, len(s.OutcomePills))
		for i, p := range s.OutcomePills {
			rec.OutcomePills[i] = calltrace.OutcomePill{Text: p.Text, Tone: p.Tone}
		}
	}
	if len(s.Timeline) > 0 {
		rec.Timeline = make([]calltrace.TimelineSeg, len(s.Timeline))
		for i, seg := range s.Timeline {
			rec.Timeline[i] = calltrace.TimelineSeg{Label: seg.Label, Ms: seg.Ms, Color: seg.Color}
		}
	}
	if s.Stage1 != nil {
		rec.Stage1 = &calltrace.Stage1Ingress{
			DurationMs:       s.Stage1.DurationMs,
			Tone:             s.Stage1.Tone,
			Summary:          s.Stage1.Summary,
			RequestedModel:   s.Stage1.RequestedModel,
			ChannelMapped:    s.Stage1.ChannelMapped,
			ChannelID:        s.Stage1.ChannelID,
			MappedModel:      s.Stage1.MappedModel,
			BillingSource:    s.Stage1.BillingSource,
			CompositeMatched: s.Stage1.CompositeMatched,
			CompositeSource:  s.Stage1.CompositeSource,
			TargetPlatform:   s.Stage1.TargetPlatform,
			UpstreamModel:    s.Stage1.UpstreamModel,
			Endpoint:         s.Stage1.Endpoint,
			CompositeDetail:  s.Stage1.CompositeDetail,
			AllowlistStatus:  s.Stage1.AllowlistStatus,
		}
	}
	if s.Stage2 != nil {
		rec.Stage2 = &calltrace.Stage2Security{
			DurationMs:          s.Stage2.DurationMs,
			Tone:                s.Stage2.Tone,
			Summary:             s.Stage2.Summary,
			Enabled:             s.Stage2.Enabled,
			CyberSessionBlocked: s.Stage2.CyberSessionBlocked,
			ModerationMode:      s.Stage2.ModerationMode,
			ModerationAction:    s.Stage2.ModerationAction,
			ModerationDetail:    s.Stage2.ModerationDetail,
			PromptGuardMode:     s.Stage2.PromptGuardMode,
			PromptGuardDecision: s.Stage2.PromptGuardDecision,
			PromptGuardDetail:   s.Stage2.PromptGuardDetail,
		}
	}
	if s.Stage3 != nil {
		rec.Stage3 = &calltrace.Stage3Admission{
			DurationMs:        s.Stage3.DurationMs,
			Tone:              s.Stage3.Tone,
			Summary:           s.Stage3.Summary,
			QueueID:           s.Stage3.QueueID,
			QueueCode:         s.Stage3.QueueCode,
			IsVIP:             s.Stage3.IsVIP,
			Mode:              s.Stage3.Mode,
			Level:             s.Stage3.Level,
			Path:              s.Stage3.Path,
			PathTone:          s.Stage3.PathTone,
			WaitMs:            s.Stage3.WaitMs,
			MaxWaitMs:         s.Stage3.MaxWaitMs,
			Rank:              s.Stage3.Rank,
			QueueUsed:         s.Stage3.QueueUsed,
			QueueMinSlots:     s.Stage3.QueueMinSlots,
			QueueMaxSlots:     s.Stage3.QueueMaxSlots,
			PoolUsed:          s.Stage3.PoolUsed,
			PoolCapacity:      s.Stage3.PoolCapacity,
			HardReserveNote:   s.Stage3.HardReserveNote,
			OverflowPolicy:    s.Stage3.OverflowPolicy,
			RejectKind:        s.Stage3.RejectKind,
			BillingMultiplier: s.Stage3.BillingMultiplier,
			BillingChecked:    s.Stage3.BillingChecked,
			BillingOK:         s.Stage3.BillingOK,
			BillingDetail:     s.Stage3.BillingDetail,
		}
	}
	if s.Stage4 != nil {
		st4 := &calltrace.Stage4Routing{
			DurationMs: s.Stage4.DurationMs,
			Tone:       s.Stage4.Tone,
			Summary:    s.Stage4.Summary,
		}
		if len(s.Stage4.Rounds) > 0 {
			st4.Rounds = make([]calltrace.RoutingRound, len(s.Stage4.Rounds))
			for i, r := range s.Stage4.Rounds {
				rr := calltrace.RoutingRound{
					Label:           r.Label,
					PoolTag:         r.PoolTag,
					ModelCode:       r.ModelCode,
					Mode:            r.Mode,
					Formula:         r.Formula,
					CandidateCount:  r.CandidateCount,
					SoftDriftSticky: r.SoftDriftSticky,
					TTFTP99Overflow: r.TTFTP99Overflow,
				}
				if len(r.Pipeline) > 0 {
					rr.Pipeline = make([]calltrace.FilterStep, len(r.Pipeline))
					for j, step := range r.Pipeline {
						rr.Pipeline[j] = calltrace.FilterStep{
							Name:  step.Name,
							Val:   step.Val,
							Hit:   step.Hit,
							Final: step.Final,
						}
					}
				}
				if len(r.Candidates) > 0 {
					rr.Candidates = make([]calltrace.CandidateSnapshot, len(r.Candidates))
					for j, cand := range r.Candidates {
						rr.Candidates[j] = calltrace.CandidateSnapshot{
							AccountID:   cand.AccountID,
							AccountName: cand.AccountName,
							Status:      cand.Status,
							Priority:    cand.Priority,
							Metric1:     cand.Metric1,
							Metric2:     cand.Metric2,
							Reason:      cand.Reason,
						}
					}
				}
				st4.Rounds[i] = rr
			}
		}
		rec.Stage4 = st4
	}
	if s.Stage5 != nil {
		st5 := &calltrace.Stage5Southbound{
			DurationMs: s.Stage5.DurationMs,
			Tone:       s.Stage5.Tone,
			Summary:    s.Stage5.Summary,
		}
		if len(s.Stage5.Attempts) > 0 {
			st5.Attempts = make([]calltrace.AttemptRecord, len(s.Stage5.Attempts))
			for i, a := range s.Stage5.Attempts {
				st5.Attempts[i] = calltrace.AttemptRecord{
					Index:          a.Index,
					Pool:           a.Pool,
					AccountID:      a.AccountID,
					AccountName:    a.AccountName,
					Kind:           a.Kind,
					HTTPStatus:     a.HTTPStatus,
					Banner:         a.Banner,
					UpstreamModel:  a.UpstreamModel,
					Endpoint:       a.Endpoint,
					TTFTMs:         a.TTFTMs,
					StreamMs:       a.StreamMs,
					TotalMs:        a.TotalMs,
					CyberPolicy:    a.CyberPolicy,
					DecisionTone:   a.DecisionTone,
					DecisionTitle:  a.DecisionTitle,
					DecisionDetail: a.DecisionDetail,
				}
			}
		}
		rec.Stage5 = st5
	}
	return rec
}
