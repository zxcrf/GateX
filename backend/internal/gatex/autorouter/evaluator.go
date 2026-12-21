package autorouter

import "context"

// RejectReason is the stable reason a candidate model was accepted or
// rejected by the shared candidate evaluator. The values are part of the
// dry-run API contract.
type RejectReason string

const (
	ReasonOK                            RejectReason = "ok"
	ReasonNotInAllowlist                RejectReason = "not_in_allowlist"
	ReasonMissingExplicitCompositeRoute RejectReason = "missing_explicit_composite_route"
	ReasonEndpointIncompatible          RejectReason = "endpoint_incompatible"
	ReasonMessagesDispatchDisabled      RejectReason = "messages_dispatch_disabled"
	// ReasonModelTypeMismatch: the catalog says the model is not a chat model.
	ReasonModelTypeMismatch RejectReason = "model_type_mismatch"
	// ReasonContextWindowExceeded: the estimated prompt does not fit the
	// model's context window.
	ReasonContextWindowExceeded RejectReason = "context_window_exceeded"
	// ReasonUpstreamUnhealthy: every account of the model looks unhealthy.
	// It is a soft signal: the candidate is still served when no healthy
	// alternative exists.
	ReasonUpstreamUnhealthy RejectReason = "upstream_unhealthy"
)

// CandidateEvaluator decides whether one candidate model may serve a request
// and, when it may not, why. GatexAutoRouter and the dry-run service share the
// same implementation.
type CandidateEvaluator interface {
	Evaluate(ctx context.Context, code string) (allowed bool, reason RejectReason)
}

// SoftRejector is an optional CandidateEvaluator capability: a candidate it
// reports as soft-rejected is still legal, but the router tries the other
// candidates of the tier first and only then falls back to it.
type SoftRejector interface {
	SoftReject(ctx context.Context, code string) bool
}

// Preferencer reports whether a candidate is only a last resort.
type Preferencer interface {
	Penalized(ctx context.Context, code string) bool
}

// AllowlistFromEvaluator adapts a CandidateEvaluator to the router's Allowlist
// port. A nil evaluator denies every candidate (fail-closed).
func AllowlistFromEvaluator(ev CandidateEvaluator) Allowlist {
	return evaluatorAllowlist{ev: ev}
}

type evaluatorAllowlist struct {
	ev CandidateEvaluator
}

func (a evaluatorAllowlist) Allows(ctx context.Context, code string) bool {
	if a.ev == nil {
		return false
	}
	ok, _ := a.ev.Evaluate(ctx, code)
	return ok
}

// Penalized implements Preferencer when the evaluator can soft-reject.
func (a evaluatorAllowlist) Penalized(ctx context.Context, code string) bool {
	sr, ok := a.ev.(SoftRejector)
	if !ok {
		return false
	}
	return sr.SoftReject(ctx, code)
}
