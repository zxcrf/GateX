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
)

// CandidateEvaluator decides whether one candidate model may serve a request
// and, when it may not, why. GatexAutoRouter and the dry-run service share the
// same implementation.
type CandidateEvaluator interface {
	Evaluate(ctx context.Context, code string) (allowed bool, reason RejectReason)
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
