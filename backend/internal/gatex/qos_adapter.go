package gatex

import (
	"context"
	"errors"
	"net/http"
	"strings"

	"github.com/Wei-Shaw/sub2api/internal/gatex/qos"
	"github.com/Wei-Shaw/sub2api/internal/gatex/routing"
	"github.com/Wei-Shaw/sub2api/internal/service"
)

type qosAdmitterAdapter struct {
	qosSvc     *qos.Service
	routingSvc *routing.Service
}

func newQoSAdmitterAdapter(qosSvc *qos.Service, routingSvc *routing.Service) service.GatexQoSAdmitter {
	if qosSvc == nil {
		return nil
	}
	return &qosAdmitterAdapter{qosSvc: qosSvc, routingSvc: routingSvc}
}

func (a *qosAdmitterAdapter) defaultPolicyID() int64 {
	if a == nil || a.routingSvc == nil {
		return 0
	}
	return a.routingSvc.Snapshot().DefaultPolicyID
}

func toServiceQoSEffective(eff qos.EffectiveContext) service.GatexQoSEffectiveContext {
	return service.GatexQoSEffectiveContext{
		QueueID:           eff.QueueID,
		QueueCode:         eff.QueueCode,
		PolicyID:          eff.RoutingPolicyID,
		IsVIP:             eff.IsVIP,
		PerKeyMax:         eff.PerKeyMax,
		PerUserMax:        eff.PerUserMax,
		BillingMultiplier: eff.BillingMultiplier,
	}
}

func toQoSAdmitRequest(req service.GatexQoSAdmitRequest, defaultPolicyID int64) qos.AdmitRequest {
	return qos.AdmitRequest{
		NativeUserID:        req.NativeUserID,
		APIKeyID:            req.APIKeyID,
		ModelCode:           req.ModelCode,
		DefaultPolicyID:     defaultPolicyID,
		IsStream:            req.IsStream,
		NonBlocking:         req.NonBlocking,
		SensitiveHardFilter: req.SensitiveHardFilter,
		OnStreamPing:        req.OnStreamPing,
	}
}

func toServiceQoSResult(res qos.AdmitResult) service.GatexQoSAdmitResult {
	var action service.GatexQoSAdmitAction
	switch res.Action {
	case qos.ActionAdmitted:
		action = service.GatexQoSActionAdmitted
	case qos.ActionOverflowFallback:
		action = service.GatexQoSActionOverflowFallback
	default:
		action = service.GatexQoSActionLegacy
	}
	return service.GatexQoSAdmitResult{
		Action:            action,
		Degraded:          res.Degraded,
		Release:           res.Release,
		Effective:         toServiceQoSEffective(res.Effective),
		MaxWaitSeconds:    res.MaxWaitS,
		BillingMultiplier: res.BillingMultiplier,
		Mode:              res.Diag.Mode,
		Level:             res.Diag.Level,
		Path:              res.Diag.Path,
		WaitMs:            res.Diag.WaitMs,
		Rank:              res.Diag.Rank,
		QueueUsed:         res.Diag.QueueUsed,
		QueueMinSlots:     res.Diag.QueueMinSlots,
		QueueMaxSlots:     res.Diag.QueueMaxSlots,
		PoolUsed:          res.Diag.PoolUsed,
		PoolCapacity:      res.Diag.PoolCapacity,
		HardReserveNote:   res.Diag.HardReserveNote,
		OverflowPolicy:    res.Diag.OverflowPolicy,
		RejectKind:        res.Diag.RejectKind,
	}
}

func translateQoSAdmitError(err error) error {
	if err == nil {
		return nil
	}
	var ae *qos.AdmitError
	if !errors.As(err, &ae) || ae == nil {
		return err
	}
	status := http.StatusTooManyRequests
	code := service.GatexQoSCodeTimeout
	switch ae.Kind {
	case qos.ErrKindQueueFull:
		status = http.StatusTooManyRequests
		code = service.GatexQoSCodeQueueFull
	case qos.ErrKindFailFast:
		status = http.StatusTooManyRequests
		code = service.GatexQoSCodeFailFast
	case qos.ErrKindKeyLimitExceeded:
		status = http.StatusTooManyRequests
		code = service.GatexQoSCodeKeyLimit
	case qos.ErrKindUserLimitExceeded:
		status = http.StatusTooManyRequests
		code = service.GatexQoSCodeUserLimit
	case qos.ErrKindNoCapacity:
		status = http.StatusServiceUnavailable
		code = service.GatexQoSCodeNoCapacity
	}
	msg := strings.TrimSpace(ae.Message)
	if !strings.HasPrefix(strings.ToLower(msg), service.GatexQoSMessagePrefix) {
		if msg == "" {
			msg = service.GatexQoSMessagePrefix
		} else {
			msg = service.GatexQoSMessagePrefix + ": " + msg
		}
	}
	return &service.GatexQoSError{
		Status:          status,
		Code:            code,
		Message:         msg,
		RetryAfter:      ae.RetryAfter,
		Effective:       toServiceQoSEffective(ae.Effective),
		MaxWaitSeconds:  ae.MaxWaitS,
		Mode:            ae.Diag.Mode,
		Level:           ae.Diag.Level,
		Path:            ae.Diag.Path,
		WaitMs:          ae.Diag.WaitMs,
		Rank:            ae.Diag.Rank,
		QueueUsed:       ae.Diag.QueueUsed,
		QueueMinSlots:   ae.Diag.QueueMinSlots,
		QueueMaxSlots:   ae.Diag.QueueMaxSlots,
		PoolUsed:        ae.Diag.PoolUsed,
		PoolCapacity:    ae.Diag.PoolCapacity,
		HardReserveNote: ae.Diag.HardReserveNote,
		OverflowPolicy:  ae.Diag.OverflowPolicy,
		RejectKind:      ae.Diag.RejectKind,
	}
}

func (a *qosAdmitterAdapter) ResolveContext(nativeUserID, apiKeyID int64) service.GatexQoSEffectiveContext {
	return toServiceQoSEffective(a.qosSvc.ResolveEffectiveContext(nativeUserID, apiKeyID, a.defaultPolicyID()))
}

func (a *qosAdmitterAdapter) allowZeroCapacityFallback(req service.GatexQoSAdmitRequest) bool {
	if a == nil || a.routingSvc == nil || a.qosSvc == nil || req.NonBlocking {
		return false
	}
	eff := a.qosSvc.ResolveEffectiveContext(req.NativeUserID, req.APIKeyID, a.defaultPolicyID())
	snap := a.routingSvc.Snapshot()
	if !snap.ResolvePolicy(eff.RoutingPolicyID).ModelFallbackEnabled {
		return false
	}
	mv := snap.ModelView(req.ModelCode)
	return mv != nil && len(mv.FallbackModelCodes) > 0
}

func (a *qosAdmitterAdapter) Admit(ctx context.Context, req service.GatexQoSAdmitRequest) (service.GatexQoSAdmitResult, error) {
	qReq := toQoSAdmitRequest(req, a.defaultPolicyID())
	qReq.AllowZeroCapacityFallback = a.allowZeroCapacityFallback(req)
	res, err := a.qosSvc.Admit(ctx, qReq)
	if err != nil {
		return service.GatexQoSAdmitResult{}, translateQoSAdmitError(err)
	}
	return toServiceQoSResult(res), nil
}

func (a *qosAdmitterAdapter) SwitchModelSlot(
	ctx context.Context,
	req service.GatexQoSAdmitRequest,
	prevRelease func(),
	allowCheck func(context.Context, string) error,
) (service.GatexQoSAdmitResult, error) {
	res, err := a.qosSvc.SwitchModelSlot(ctx, toQoSAdmitRequest(req, a.defaultPolicyID()), prevRelease, allowCheck)
	if err != nil {
		return service.GatexQoSAdmitResult{}, translateQoSAdmitError(err)
	}
	return toServiceQoSResult(res), nil
}
