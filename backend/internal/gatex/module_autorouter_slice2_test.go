//go:build unit

package gatex

import (
	"context"
	"log/slog"
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"
	"github.com/redis/go-redis/v9"
	"github.com/stretchr/testify/require"

	"github.com/Wei-Shaw/sub2api/internal/gatex/autorouter"
	"github.com/Wei-Shaw/sub2api/internal/gatex/catalog"
	"github.com/Wei-Shaw/sub2api/internal/gatex/routing"
	servermiddleware "github.com/Wei-Shaw/sub2api/internal/server/middleware"
)

type slice2FakeClassifier struct{}

func (*slice2FakeClassifier) Classify(context.Context, string) (autorouter.Scores, error) {
	return autorouter.Scores{}, nil
}

// TestInstallAutoRouterReusesStoresBreakerAndClassifier: a hot reload that only
// changes business policy keeps the session store, shadow store, circuit
// breaker and classifier client; only a decision-service address/path/timeout
// change rebuilds the classifier.
func TestInstallAutoRouterReusesStoresBreakerAndClassifier(t *testing.T) {
	defer servermiddleware.SetGatexAutoRouter(nil)
	m := &Module{log: slog.New(slog.DiscardHandler)}

	cfg := autorouter.DefaultConfig()
	cfg.Mode = autorouter.ModeActive
	cfg.DecisionServiceURL = "http://decision:8000"
	cfg.DecisionPath = "/v1/classify"
	cfg.DecisionTimeout = 250 * time.Millisecond

	store := autorouter.NewRedisStore(nil, cfg.Session)
	rec := autorouter.NewShadowRecorder()
	br := autorouter.NewBreaker(cfg.Breaker)
	clf := &slice2FakeClassifier{}
	m.autoRouterSessionStore = store
	m.shadowRecorder = rec
	m.autoRouterBreaker = br
	m.autoRouterClassifier = clf
	m.autoRouterClassifierSet = true
	m.autoRouterClassifierKey = autoRouterClassifierKey{URL: cfg.DecisionServiceURL, Path: cfg.DecisionPath, Timeout: cfg.DecisionTimeout}

	m.installAutoRouter(cfg, nil)
	require.True(t, m.autoRouterSessionStore == store, "session store is reused")
	require.True(t, m.shadowRecorder == rec, "shadow store is reused")
	require.Same(t, br, m.autoRouterBreaker, "breaker is reused")
	require.True(t, m.autoRouterClassifier == clf, "classifier is reused while the address is unchanged")

	// A business-policy change (bias + tier pools) keeps every collaborator.
	cfg.Bias = autorouter.BiasCost
	cfg.TierPools = map[autorouter.Tier][]string{autorouter.TierEco: {"eco-1"}}
	m.installAutoRouter(cfg, nil)
	require.True(t, m.autoRouterSessionStore == store)
	require.True(t, m.shadowRecorder == rec)
	require.Same(t, br, m.autoRouterBreaker)
	require.True(t, m.autoRouterClassifier == clf)

	// A decision-service address change rebuilds only the classifier.
	cfg.DecisionServiceURL = "http://other:8000"
	m.installAutoRouter(cfg, nil)
	require.True(t, m.autoRouterSessionStore == store)
	require.True(t, m.shadowRecorder == rec)
	require.Same(t, br, m.autoRouterBreaker)
	require.False(t, m.autoRouterClassifier == clf, "classifier is rebuilt for a new address")
	require.Equal(t, "http://other:8000", m.autoRouterClassifierKey.URL)
}

func TestStartAutoRouterCreatesClusterShadowStore(t *testing.T) {
	defer servermiddleware.SetGatexAutoRouter(nil)
	defer servermiddleware.SetGatexAutoRouteHealth(nil)

	mr := miniredis.RunT(t)
	rdb := redis.NewClient(&redis.Options{Addr: mr.Addr()})
	t.Cleanup(func() { _ = rdb.Close() })

	m := &Module{log: slog.New(slog.DiscardHandler)}
	m.opt.AutoRouter = autorouter.DefaultConfig()
	m.startAutoRouter(context.Background(), rdb)
	require.NotNil(t, m.shadowRecorder)
	require.Equal(t, autorouter.ShadowScopeCluster, m.shadowRecorder.Stats("", 20).Scope)
	m.autoRouterSettings.Stop()
	require.NoError(t, m.shadowRecorder.Close())

	// Without Redis the store degrades to instance memory.
	m2 := &Module{log: slog.New(slog.DiscardHandler)}
	m2.opt.AutoRouter = autorouter.DefaultConfig()
	m2.startAutoRouter(context.Background(), nil)
	require.NotNil(t, m2.shadowRecorder)
	require.Equal(t, autorouter.ShadowScope, m2.shadowRecorder.Stats("", 20).Scope)
	m2.autoRouterSettings.Stop()
	require.NoError(t, m2.shadowRecorder.Close())
}

type slice2FakeCatalog struct {
	items []catalog.ListItem
}

func (f *slice2FakeCatalog) List(context.Context, catalog.ListFilter, catalog.Page) ([]catalog.ListItem, int, error) {
	return f.items, len(f.items), nil
}

func TestAutoRouterCapabilitySnapshot(t *testing.T) {
	items := []catalog.ListItem{
		{
			Model: catalog.Model{Code: "m1"},
			Version: &catalog.Version{
				ModelType:     "embedding",
				ContextWindow: 1000,
				Sources: []catalog.Source{
					{AccountID: 1, Enabled: true, Health: catalog.HealthHealthy},
					{AccountID: 2, Enabled: false, Health: catalog.HealthHealthy},
					{AccountID: 3, Enabled: true, Health: catalog.HealthError},
				},
			},
		},
		{Alias: &catalog.Alias{Alias: "alias-m1", TargetCode: "m1"}},
	}
	snap := newAutoRouterCapabilitySnapshot(&slice2FakeCatalog{items: items}, slog.New(slog.DiscardHandler))
	_, ok := snap.Capability("m1")
	require.False(t, ok, "an unrefreshed snapshot fails open")

	snap.Refresh(context.Background())
	cap, ok := snap.Capability("m1")
	require.True(t, ok)
	require.Equal(t, "embedding", cap.ModelType)
	require.Equal(t, 1000, cap.ContextWindow)
	require.Equal(t, []int64{1}, cap.AccountIDs, "only enabled healthy sources are active")

	alias, ok := snap.Capability("alias-m1")
	require.True(t, ok)
	require.Equal(t, cap, alias)

	_, ok = snap.Capability("unknown")
	require.False(t, ok)
}

func TestAutoRouteHealthPredicate(t *testing.T) {
	hs := routing.NewHealthStore(nil, time.Now, nil)
	m := &Module{RoutingHealth: hs}
	ctx := context.Background()

	require.False(t, m.autoRouteHealth(ctx, nil))
	require.False(t, m.autoRouteHealth(ctx, []int64{1}), "unknown health fails open")

	require.NoError(t, hs.RecordSync(ctx, 1, false, 0, 0))
	require.True(t, m.autoRouteHealth(ctx, []int64{1}), "a single failing account is unhealthy")

	require.NoError(t, hs.RecordSync(ctx, 1, true, 0, 0))
	require.False(t, m.autoRouteHealth(ctx, []int64{1}), "a success lowers the error rate below the threshold")

	// Two accounts: both must be unhealthy.
	hs2 := routing.NewHealthStore(nil, time.Now, nil)
	m2 := &Module{RoutingHealth: hs2}
	require.NoError(t, hs2.RecordSync(ctx, 1, false, 0, 0))
	require.NoError(t, hs2.RecordSync(ctx, 2, false, 0, 0))
	require.True(t, m2.autoRouteHealth(ctx, []int64{1, 2}))
	require.NoError(t, hs2.RecordSync(ctx, 2, true, 0, 0))
	require.False(t, m2.autoRouteHealth(ctx, []int64{1, 2}))
}
