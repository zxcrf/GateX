package autorouter

import "context"

// Capability is the routing-relevant catalog view of one model code: what the
// model can serve and which upstream accounts would serve it. It is read from
// an in-memory snapshot, never from the database on the request path.
type Capability struct {
	// ModelType is the catalog model type ("chat", "embedding", ...). Empty
	// means unknown and is never refused.
	ModelType string
	// ContextWindow is the model's context window in tokens; 0 means unknown.
	ContextWindow int
	// AccountIDs are the accounts currently serving the model (primary and
	// fallback sources). Empty means unknown.
	AccountIDs []int64
}

// CapabilityFunc resolves one model code (or alias) to its capability. ok is
// false when the snapshot has no record: callers must fail open.
type CapabilityFunc func(code string) (Capability, bool)

// HealthPredicate reports whether every account of a model currently looks
// unhealthy (high error rate). It is a soft signal: the router only prefers
// other candidates and still serves an unhealthy one when nothing else is
// available. A nil predicate says nothing.
type HealthPredicate func(ctx context.Context, accountIDs []int64) bool
