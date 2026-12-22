//go:build unit

package service

import (
	"context"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/stretchr/testify/require"
)

type phase1WaitPlanGroupRepo struct {
	GroupRepository
	group *Group
}

func (r phase1WaitPlanGroupRepo) GetByID(_ context.Context, id int64) (*Group, error) {
	if r.group != nil && r.group.ID == id {
		return r.group, nil
	}
	return nil, ErrGroupNotFound
}

func (r phase1WaitPlanGroupRepo) GetByIDLite(ctx context.Context, id int64) (*Group, error) {
	return r.GetByID(ctx, id)
}

type phase1WaitPlanGatewayRepo struct {
	AccountRepository
	accounts []Account
}

func (r phase1WaitPlanGatewayRepo) GetByID(_ context.Context, id int64) (*Account, error) {
	for i := range r.accounts {
		if r.accounts[i].ID == id {
			acc := r.accounts[i]
			return &acc, nil
		}
	}
	return nil, ErrAccountNotFound
}

func (r phase1WaitPlanGatewayRepo) ListSchedulableByGroupID(_ context.Context, _ int64) ([]Account, error) {
	return append([]Account(nil), r.accounts...), nil
}

func (r phase1WaitPlanGatewayRepo) ListSchedulableByPlatform(_ context.Context, platform string) ([]Account, error) {
	var out []Account
	for _, a := range r.accounts {
		if a.Platform == platform {
			out = append(out, a)
		}
	}
	return out, nil
}

func (r phase1WaitPlanGatewayRepo) ListSchedulableByGroupIDAndPlatform(_ context.Context, _ int64, platform string) ([]Account, error) {
	return r.ListSchedulableByPlatform(context.Background(), platform)
}

func (r phase1WaitPlanGatewayRepo) ListSchedulable(_ context.Context) ([]Account, error) {
	return append([]Account(nil), r.accounts...), nil
}

func (r phase1WaitPlanGatewayRepo) ListSchedulableByPlatforms(_ context.Context, platforms []string) ([]Account, error) {
	allowed := make(map[string]struct{}, len(platforms))
	for _, p := range platforms {
		allowed[p] = struct{}{}
	}
	var out []Account
	for _, a := range r.accounts {
		if _, ok := allowed[a.Platform]; ok {
			out = append(out, a)
		}
	}
	return out, nil
}

func (r phase1WaitPlanGatewayRepo) ListSchedulableByGroupIDAndPlatforms(ctx context.Context, _ int64, platforms []string) ([]Account, error) {
	return r.ListSchedulableByPlatforms(ctx, platforms)
}

func TestGatexStrongStickyWaitTimeout(t *testing.T) {
	t.Cleanup(func() { SetGatexStrongStickyWaitTimeout(0) })
	SetGatexRoutingEngine(&testGatexRoutingEngine{})
	t.Cleanup(func() { SetGatexRoutingEngine(nil) })

	// Without QoSEnforced: returns original configured timeout unchanged.
	SetGatexStrongStickyWaitTimeout(0)
	require.Equal(t, 120*time.Second, gatexStrongStickyWaitTimeout(context.Background(), 120*time.Second))
	require.Equal(t, 45*time.Second, gatexStrongStickyWaitTimeout(context.Background(), 45*time.Second))

	qosCtx := WithGatexRoutingContext(context.Background(), GatexRoutingContext{QoSEnforced: true})

	// Default under QoSEnforced tightens long timeouts to 3s.
	require.Equal(t, 3*time.Second, gatexStrongStickyWaitTimeout(qosCtx, 120*time.Second))
	require.Equal(t, 3*time.Second, gatexStrongStickyWaitTimeout(qosCtx, 45*time.Second))

	// Configured 5s takes effect.
	SetGatexStrongStickyWaitTimeout(5 * time.Second)
	require.Equal(t, 5*time.Second, gatexStrongStickyWaitTimeout(qosCtx, 120*time.Second))

	// Clamps out-of-range values into [3s, 5s].
	SetGatexStrongStickyWaitTimeout(500 * time.Millisecond)
	require.Equal(t, 3*time.Second, gatexStrongStickyWaitTimeout(qosCtx, 120*time.Second))
	SetGatexStrongStickyWaitTimeout(30 * time.Second)
	require.Equal(t, 5*time.Second, gatexStrongStickyWaitTimeout(qosCtx, 120*time.Second))

	// Shorter original timeout (< cap) is never inflated.
	SetGatexStrongStickyWaitTimeout(0)
	require.Equal(t, 500*time.Millisecond, gatexStrongStickyWaitTimeout(qosCtx, 500*time.Millisecond))
}

func TestPhase1_StrongStickyPreviousResponseIDTightensWaitTimeoutUnderQoSEnforce(t *testing.T) {
	t.Cleanup(func() { SetGatexStrongStickyWaitTimeout(0) })
	SetGatexRoutingEngine(&testGatexRoutingEngine{})
	t.Cleanup(func() { SetGatexRoutingEngine(nil) })

	groupID := int64(25)
	accounts := []Account{
		{ID: 21, Platform: PlatformOpenAI, Type: AccountTypeAPIKey, Status: StatusActive, Schedulable: true, Concurrency: 1},
	}
	cache := &stubGatewayCache{}
	store := NewOpenAIWSStateStore(cache)
	cfg := newOpenAIWSV2TestConfig()
	cfg.Gateway.Scheduling.StickySessionMaxWaiting = 2
	cfg.Gateway.Scheduling.StickySessionWaitTimeout = 120 * time.Second

	svc := &OpenAIGatewayService{
		accountRepo:        stubOpenAIAccountRepo{accounts: accounts},
		cache:              cache,
		cfg:                cfg,
		concurrencyService: NewConcurrencyService(stubConcurrencyCache{acquireResults: map[int64]bool{21: false}}),
		openaiWSStateStore: store,
	}
	require.NoError(t, store.BindResponseAccount(context.Background(), groupID, "resp_busy", 21, time.Hour))

	// Without QoSEnforced: keeps 120s.
	selPlain, err := svc.SelectAccountByPreviousResponseID(context.Background(), &groupID, "resp_busy", "gpt-5.1", nil, false)
	require.NoError(t, err)
	require.NotNil(t, selPlain.WaitPlan)
	require.Equal(t, 120*time.Second, selPlain.WaitPlan.Timeout)

	// With QoSEnforced: tightens to 3s.
	qosCtx := WithGatexRoutingContext(context.Background(), GatexRoutingContext{QoSEnforced: true})
	selQoS, err := svc.SelectAccountByPreviousResponseID(qosCtx, &groupID, "resp_busy", "gpt-5.1", nil, false)
	require.NoError(t, err)
	require.NotNil(t, selQoS.WaitPlan)
	require.Equal(t, int64(21), selQoS.WaitPlan.AccountID)
	require.Equal(t, 3*time.Second, selQoS.WaitPlan.Timeout)
}

func TestPhase1_OpenAIAccountScheduler_StrongStickyTightensAndWeightedFallbackSkipsWait(t *testing.T) {
	t.Cleanup(func() { SetGatexStrongStickyWaitTimeout(0) })
	SetGatexRoutingEngine(&testGatexRoutingEngine{})
	t.Cleanup(func() { SetGatexRoutingEngine(nil) })

	groupID := int64(31)
	acc := Account{ID: 101, Platform: PlatformOpenAI, Type: AccountTypeAPIKey, Status: StatusActive, Schedulable: true, Concurrency: 1, GroupIDs: []int64{groupID}}
	cfg := &config.Config{}
	cfg.Gateway.Scheduling.StickySessionMaxWaiting = 3
	cfg.Gateway.Scheduling.StickySessionWaitTimeout = 45 * time.Second
	cache := &stubGatewayCache{}
	svc := &OpenAIGatewayService{
		accountRepo:        schedulerTestOpenAIAccountRepo{accounts: []Account{acc}},
		cache:              cache,
		cfg:                cfg,
		concurrencyService: NewConcurrencyService(schedulerTestConcurrencyCache{acquireResults: map[int64]bool{101: false}}),
	}
	sched := &defaultOpenAIAccountScheduler{service: svc}
	qosCtx := WithGatexRoutingContext(context.Background(), GatexRoutingContext{QoSEnforced: true})

	// Strong sticky (DisableStickyEscape=true) under QoSEnforced tightens WaitPlan.Timeout to 3s.
	selStrong, escaped, err := sched.selectBySessionHash(qosCtx, OpenAIAccountScheduleRequest{
		GroupID:             &groupID,
		Platform:            PlatformOpenAI,
		SessionHash:         "sess-strong",
		StickyAccountID:     101,
		DisableStickyEscape: true,
	})
	require.NoError(t, err)
	require.False(t, escaped)
	require.NotNil(t, selStrong)
	require.NotNil(t, selStrong.WaitPlan)
	require.Equal(t, 3*time.Second, selStrong.WaitPlan.Timeout)

	// Soft sticky (DisableStickyEscape=false) under QoSEnforced soft-drifts without WaitPlan.
	selSoft, escaped, err := sched.selectBySessionHash(qosCtx, OpenAIAccountScheduleRequest{
		GroupID:         &groupID,
		Platform:        PlatformOpenAI,
		SessionHash:     "sess-soft",
		StickyAccountID: 101,
	})
	require.NoError(t, err)
	require.True(t, escaped)
	require.Nil(t, selSoft)

	// Weighted sticky fallback skips WaitPlan under QoSEnforced.
	selWeightedQoS, err := sched.tryFallbackToWeightedSticky(qosCtx, OpenAIAccountScheduleRequest{
		GroupID:         &groupID,
		Platform:        PlatformOpenAI,
		StickyWeighted:  true,
		StickyAccountID: 101,
	})
	require.NoError(t, err)
	require.Nil(t, selWeightedQoS)

	// Without QoSEnforced, weighted sticky fallback keeps original WaitPlan.
	selWeightedPlain, err := sched.tryFallbackToWeightedSticky(context.Background(), OpenAIAccountScheduleRequest{
		GroupID:         &groupID,
		Platform:        PlatformOpenAI,
		StickyWeighted:  true,
		StickyAccountID: 101,
	})
	require.NoError(t, err)
	require.NotNil(t, selWeightedPlain)
	require.NotNil(t, selWeightedPlain.WaitPlan)
	require.Equal(t, 45*time.Second, selWeightedPlain.WaitPlan.Timeout)
}

func TestPhase1_OpenAIGatewayScheduling_SkipsAllPerAccountWaitUnderQoSEnforce(t *testing.T) {
	SetGatexRoutingEngine(&testGatexRoutingEngine{})
	t.Cleanup(func() { SetGatexRoutingEngine(nil) })

	groupID := int64(40)
	acc1 := Account{ID: 1, Platform: PlatformOpenAI, Type: AccountTypeAPIKey, Status: StatusActive, Schedulable: true, Concurrency: 1, Priority: 1}
	acc2 := Account{ID: 2, Platform: PlatformOpenAI, Type: AccountTypeAPIKey, Status: StatusActive, Schedulable: true, Concurrency: 1, Priority: 2}
	cache := &stubGatewayCache{}
	require.NoError(t, cache.SetSessionAccountID(context.Background(), groupID, "sess-1", 1, time.Hour))
	qosCtx := WithGatexRoutingContext(context.Background(), GatexRoutingContext{QoSEnforced: true})

	// 1. Non-batch (!LoadBatchEnabled) branch skips WaitPlan and returns ErrNoAvailableAccounts.
	cfgNoBatch := &config.Config{}
	cfgNoBatch.Gateway.Scheduling.LoadBatchEnabled = false
	cfgNoBatch.Gateway.Scheduling.StickySessionMaxWaiting = 3
	cfgNoBatch.Gateway.Scheduling.StickySessionWaitTimeout = 45 * time.Second
	cfgNoBatch.Gateway.Scheduling.FallbackWaitTimeout = 30 * time.Second
	svcNoBatch := &OpenAIGatewayService{
		accountRepo:        phase1WaitPlanGatewayRepo{accounts: []Account{acc1}},
		cache:              cache,
		cfg:                cfgNoBatch,
		concurrencyService: NewConcurrencyService(schedulerTestConcurrencyCache{acquireResults: map[int64]bool{1: false}}),
	}
	sel, err := svcNoBatch.SelectAccountWithLoadAwareness(qosCtx, &groupID, "sess-1", "gpt-4o", nil)
	require.ErrorIs(t, err, ErrNoAvailableAccounts)
	require.Nil(t, sel)

	// 2. LoadBatchEnabled: Layer 1 sticky full spills over to Layer 2 free account (no WaitPlan).
	cfgBatch := &config.Config{}
	cfgBatch.Gateway.Scheduling.LoadBatchEnabled = true
	cfgBatch.Gateway.Scheduling.StickySessionMaxWaiting = 3
	cfgBatch.Gateway.Scheduling.StickySessionWaitTimeout = 45 * time.Second
	cfgBatch.Gateway.Scheduling.FallbackWaitTimeout = 30 * time.Second
	svcBatch := &OpenAIGatewayService{
		accountRepo: phase1WaitPlanGatewayRepo{accounts: []Account{acc1, acc2}},
		cache:       cache,
		cfg:         cfgBatch,
		concurrencyService: NewConcurrencyService(schedulerTestConcurrencyCache{
			acquireResults: map[int64]bool{1: false, 2: true},
			loadMap: map[int64]*AccountLoadInfo{
				1: {AccountID: 1, CurrentConcurrency: 1, LoadRate: 100},
				2: {AccountID: 2, CurrentConcurrency: 0, LoadRate: 0},
			},
		}),
	}
	sel, err = svcBatch.SelectAccountWithLoadAwareness(qosCtx, &groupID, "sess-1", "gpt-4o", nil)
	require.NoError(t, err)
	require.NotNil(t, sel)
	require.True(t, sel.Acquired)
	require.Nil(t, sel.WaitPlan)
	require.Equal(t, int64(2), sel.Account.ID)

	// 3. Layer 3 all busy skips WaitPlan and returns ErrNoAvailableAccounts.
	svcBatch.concurrencyService = NewConcurrencyService(schedulerTestConcurrencyCache{
		acquireResults: map[int64]bool{1: false, 2: false},
		loadMap: map[int64]*AccountLoadInfo{
			1: {AccountID: 1, CurrentConcurrency: 1, LoadRate: 100},
			2: {AccountID: 2, CurrentConcurrency: 1, LoadRate: 100},
		},
	})
	sel, err = svcBatch.SelectAccountWithLoadAwareness(qosCtx, &groupID, "sess-1", "gpt-4o", nil)
	require.ErrorIs(t, err, ErrNoAvailableAccounts)
	require.Nil(t, sel)
}

func TestPhase1_GatewayScheduling_SkipsAllPerAccountWaitUnderQoSEnforce(t *testing.T) {
	SetGatexRoutingEngine(&testGatexRoutingEngine{})
	t.Cleanup(func() { SetGatexRoutingEngine(nil) })

	groupID := int64(50)
	acc1 := Account{ID: 1, Platform: PlatformAnthropic, Type: AccountTypeAPIKey, Status: StatusActive, Schedulable: true, Concurrency: 1, Priority: 1}
	acc2 := Account{ID: 2, Platform: PlatformAnthropic, Type: AccountTypeAPIKey, Status: StatusActive, Schedulable: true, Concurrency: 1, Priority: 2}
	group := &Group{
		ID:                  groupID,
		Platform:            PlatformAnthropic,
		Status:              StatusActive,
		ModelRoutingEnabled: true,
		ModelRouting:        map[string][]int64{"claude-sonnet-4": {1}},
	}
	cache := &stubGatewayCache{}
	require.NoError(t, cache.SetSessionAccountID(context.Background(), groupID, "sess-a", 1, time.Hour))
	qosCtx := WithGatexRoutingContext(context.Background(), GatexRoutingContext{QoSEnforced: true})

	// 1. Non-batch loop skips busy acc1 and acquires free acc2; all busy returns ErrNoAvailableAccounts.
	cfgNoBatch := &config.Config{}
	cfgNoBatch.Gateway.Scheduling.LoadBatchEnabled = false
	cfgNoBatch.Gateway.Scheduling.StickySessionMaxWaiting = 3
	cfgNoBatch.Gateway.Scheduling.StickySessionWaitTimeout = 45 * time.Second
	cfgNoBatch.Gateway.Scheduling.FallbackWaitTimeout = 30 * time.Second
	svcNoBatch := &GatewayService{
		accountRepo:        phase1WaitPlanGatewayRepo{accounts: []Account{acc1, acc2}},
		groupRepo:          phase1WaitPlanGroupRepo{group: group},
		cache:              cache,
		cfg:                cfgNoBatch,
		concurrencyService: NewConcurrencyService(schedulerTestConcurrencyCache{acquireResults: map[int64]bool{1: false, 2: true}}),
	}
	sel, err := svcNoBatch.SelectAccountWithLoadAwareness(qosCtx, &groupID, "sess-a", "claude-sonnet-4", nil, "", 0)
	require.NoError(t, err)
	require.NotNil(t, sel)
	require.True(t, sel.Acquired)
	require.Nil(t, sel.WaitPlan)
	require.Equal(t, int64(2), sel.Account.ID)

	svcNoBatch.concurrencyService = NewConcurrencyService(schedulerTestConcurrencyCache{acquireResults: map[int64]bool{1: false, 2: false}})
	sel, err = svcNoBatch.SelectAccountWithLoadAwareness(qosCtx, &groupID, "sess-a", "claude-sonnet-4", nil, "", 0)
	require.ErrorIs(t, err, ErrNoAvailableAccounts)
	require.Nil(t, sel)

	// 2. LoadBatchEnabled: Layer 1 model-routing sticky full + Step 5 full fall through to Layer 2 (no WaitPlan).
	cfgBatch := &config.Config{}
	cfgBatch.Gateway.Scheduling.LoadBatchEnabled = true
	cfgBatch.Gateway.Scheduling.StickySessionMaxWaiting = 3
	cfgBatch.Gateway.Scheduling.StickySessionWaitTimeout = 45 * time.Second
	cfgBatch.Gateway.Scheduling.FallbackWaitTimeout = 30 * time.Second
	svcBatch := &GatewayService{
		accountRepo: phase1WaitPlanGatewayRepo{accounts: []Account{acc1, acc2}},
		groupRepo:   phase1WaitPlanGroupRepo{group: group},
		cache:       cache,
		cfg:         cfgBatch,
		concurrencyService: NewConcurrencyService(schedulerTestConcurrencyCache{
			acquireResults: map[int64]bool{1: false, 2: true},
			loadMap: map[int64]*AccountLoadInfo{
				1: {AccountID: 1, CurrentConcurrency: 0, LoadRate: 0}, // appears available in loadMap, fails TryAcquire
				2: {AccountID: 2, CurrentConcurrency: 0, LoadRate: 0},
			},
		}),
	}
	sel, err = svcBatch.SelectAccountWithLoadAwareness(qosCtx, &groupID, "sess-a", "claude-sonnet-4", nil, "", 0)
	require.NoError(t, err)
	require.NotNil(t, sel)
	require.True(t, sel.Acquired)
	require.Nil(t, sel.WaitPlan)
	require.Equal(t, int64(2), sel.Account.ID)
}
