package gatex

import (
	"context"
	"log/slog"
	"sync/atomic"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/gatex/autorouter"
	"github.com/Wei-Shaw/sub2api/internal/gatex/catalog"
)

// autoRouterCapabilityRefreshTimeout bounds one catalog snapshot refresh.
const autoRouterCapabilityRefreshTimeout = 5 * time.Second

// autoRouterCapabilitySnapshot is the in-memory catalog view the candidate
// evaluator reads on the request path. It is refreshed from the catalog on
// startup and on every catalog change hook; readers load one atomic pointer.
type autoRouterCapabilitySnapshot struct {
	catalog autoRouterCatalog
	log     *slog.Logger
	current atomic.Pointer[map[string]autorouter.Capability]
}

func newAutoRouterCapabilitySnapshot(cat autoRouterCatalog, log *slog.Logger) *autoRouterCapabilitySnapshot {
	if log == nil {
		log = slog.Default()
	}
	return &autoRouterCapabilitySnapshot{catalog: cat, log: log}
}

// Refresh rebuilds the snapshot from the published catalog. A failure keeps
// the previous snapshot (fail-open) and logs a warning.
func (s *autoRouterCapabilitySnapshot) Refresh(ctx context.Context) {
	if s == nil || s.catalog == nil {
		return
	}
	if ctx == nil {
		ctx = context.Background()
	}
	ctx, cancel := context.WithTimeout(ctx, autoRouterCapabilityRefreshTimeout)
	defer cancel()

	const pageSize = 500
	items := make([]catalog.ListItem, 0, pageSize)
	for offset := 0; ; offset += pageSize {
		page, total, err := s.catalog.List(ctx, catalog.ListFilter{Status: catalog.StatusPublished}, catalog.Page{Limit: pageSize, Offset: offset})
		if err != nil {
			s.log.Warn("gatex: auto router capability snapshot refresh failed; keeping the previous snapshot", "error", err)
			return
		}
		items = append(items, page...)
		if len(page) == 0 || len(items) >= total {
			break
		}
	}

	next := make(map[string]autorouter.Capability, len(items))
	for i := range items {
		it := &items[i]
		if it.Alias != nil || it.Version == nil {
			continue
		}
		cap := autorouter.Capability{
			ModelType:     it.Version.ModelType,
			ContextWindow: it.Version.ContextWindow,
		}
		for _, src := range it.Version.Sources {
			if src.Enabled && src.Health == catalog.HealthHealthy {
				cap.AccountIDs = append(cap.AccountIDs, src.AccountID)
			}
		}
		next[it.Code] = cap
	}
	// Aliases resolve to their target model's capability.
	for i := range items {
		it := &items[i]
		if it.Alias == nil {
			continue
		}
		if cap, ok := next[it.Alias.TargetCode]; ok {
			next[it.Alias.Alias] = cap
		}
	}
	s.current.Store(&next)
}

// Capability implements autorouter.CapabilityFunc. Unknown codes fail open.
func (s *autoRouterCapabilitySnapshot) Capability(code string) (autorouter.Capability, bool) {
	if s == nil {
		return autorouter.Capability{}, false
	}
	m := s.current.Load()
	if m == nil {
		return autorouter.Capability{}, false
	}
	cap, ok := (*m)[code]
	return cap, ok
}

// autoRouteHealth is the soft health predicate: true only when every account
// serving the model is known and has a high error rate. Unknown health fails
// open (false).
func (m *Module) autoRouteHealth(ctx context.Context, accountIDs []int64) bool {
	if m == nil || m.RoutingHealth == nil || len(accountIDs) == 0 {
		return false
	}
	health := m.RoutingHealth.BatchGetL1(ctx, accountIDs)
	if len(health) == 0 {
		return false
	}
	for _, id := range accountIDs {
		h, ok := health[id]
		if !ok || !h.Found || !h.HasErrorRate {
			return false
		}
		if h.ErrorRate < 0.85 {
			return false
		}
	}
	return true
}
