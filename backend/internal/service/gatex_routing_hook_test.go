//go:build unit

package service

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/pkg/ctxkey"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

type testWeightReservation struct {
	commits []int64
	cancels int
}

func (r *testWeightReservation) Commit(accountID int64) { r.commits = append(r.commits, accountID) }
func (r *testWeightReservation) Cancel()                { r.cancels++ }

type recordedOutcome struct {
	accountID    int64
	success      bool
	firstTokenMs *int
	durationMs   int
	outputTokens int
}

type testGatexRoutingEngine struct {
	mu                   sync.Mutex
	rankCalls            []GatexRoutingInput
	stickyCalls          []int64
	releasedProbes       [][]int64
	outcomes             []recordedOutcome
	modelFallbackEnabled bool
	rankFn               func(in GatexRoutingInput) GatexRoutingOutput
	stickyFn             func(modelCode string, policyID, accountID int64, inFallback, isVIP, sensitiveHard bool, requiredDataLevel int) (bool, bool)
}

func (e *testGatexRoutingEngine) RankCandidates(_ context.Context, in GatexRoutingInput) GatexRoutingOutput {
	e.mu.Lock()
	e.rankCalls = append(e.rankCalls, in)
	fn := e.rankFn
	e.mu.Unlock()
	if fn != nil {
		return fn(in)
	}
	ids := make([]int64, 0, len(in.Candidates))
	for _, c := range in.Candidates {
		ids = append(ids, c.AccountID)
	}
	return GatexRoutingOutput{OrderedIDs: ids}
}

func (e *testGatexRoutingEngine) AllowSticky(modelCode string, policyID, accountID int64, inFallback, isVIP, sensitiveHard bool, requiredDataLevel int) (bool, bool) {
	e.mu.Lock()
	e.stickyCalls = append(e.stickyCalls, accountID)
	fn := e.stickyFn
	e.mu.Unlock()
	if fn != nil {
		return fn(modelCode, policyID, accountID, inFallback, isVIP, sensitiveHard, requiredDataLevel)
	}
	return true, false
}

func (e *testGatexRoutingEngine) ReleaseProbes(accountIDs []int64) {
	if len(accountIDs) == 0 {
		return
	}
	cp := append([]int64(nil), accountIDs...)
	e.mu.Lock()
	e.releasedProbes = append(e.releasedProbes, cp)
	e.mu.Unlock()
}

func (e *testGatexRoutingEngine) ModelFallbackEnabled(int64) bool {
	return e.modelFallbackEnabled
}

func (e *testGatexRoutingEngine) ResolveFallbackModels(string, int64) []string {
	return nil
}

func (e *testGatexRoutingEngine) RecordOutcome(accountID int64, success bool, firstTokenMs *int, durationMs int, outputTokens int) {
	e.mu.Lock()
	e.outcomes = append(e.outcomes, recordedOutcome{
		accountID:    accountID,
		success:      success,
		firstTokenMs: firstTokenMs,
		durationMs:   durationMs,
		outputTokens: outputTokens,
	})
	e.mu.Unlock()
}

func installTestRoutingEngine(t *testing.T, eng GatexRoutingEngine) {
	t.Helper()
	SetGatexRoutingEngine(eng)
	t.Cleanup(func() { SetGatexRoutingEngine(nil) })
}

func TestGatexRoutingContextAndTelemetryHooks(t *testing.T) {
	eng := &testGatexRoutingEngine{}
	installTestRoutingEngine(t, eng)
	SetGatexRateLimiter(nil)

	ctx := WithGatexRequestedModel(context.Background(), "deepseek-r1")
	require.Equal(t, "deepseek-r1", GatexRequestedModelFromContext(ctx))

	ctx = WithGatexRoutingContext(ctx, GatexRoutingContext{
		PolicyID:          9,
		IsVIP:             true,
		QoSEnforced:       true,
		RequiredDataLevel: 2,
	})
	rc := GatexRoutingContextFromContext(ctx)
	require.Equal(t, int64(9), rc.PolicyID)
	require.True(t, rc.IsVIP)
	require.True(t, rc.QoSEnforced)
	require.False(t, rc.InFallback)

	fbCtx := WithGatexQoSOverflowFallback(ctx)
	require.True(t, GatexRoutingContextFromContext(fbCtx).InFallback)

	// recordGatexRoutingUsageSuccess records execution telemetry independently of billing/rate limiter.
	ttft := 150
	dur := 350
	recordGatexRoutingUsageSuccess(&Account{ID: 42}, &UsageLog{
		FirstTokenMs: &ttft,
		DurationMs:   &dur,
		OutputTokens: 0,
	})
	// addGatexRateTokens must not double-record routing telemetry.
	addGatexRateTokens(&postUsageBillingParams{
		Account: &Account{ID: 42},
	}, &UsageLog{
		FirstTokenMs: &ttft,
		DurationMs:   &dur,
		OutputTokens: 0,
	})
	require.Len(t, eng.outcomes, 1)
	require.Equal(t, int64(42), eng.outcomes[0].accountID)
	require.True(t, eng.outcomes[0].success)
	require.NotNil(t, eng.outcomes[0].firstTokenMs)
	require.Equal(t, 150, *eng.outcomes[0].firstTokenMs)
	require.Equal(t, 350, eng.outcomes[0].durationMs)

	// appendOpsUpstreamError records upstream/provider failures but skips 400 and SkipMonitoring.
	gin.SetMode(gin.TestMode)
	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", nil)
	appendOpsUpstreamError(c, OpsUpstreamErrorEvent{AccountID: 7, UpstreamStatusCode: 502, Kind: "http_error"})
	appendOpsUpstreamError(c, OpsUpstreamErrorEvent{AccountID: 8, UpstreamStatusCode: 400, Kind: "http_error"})
	appendOpsUpstreamError(c, OpsUpstreamErrorEvent{AccountID: 9, UpstreamStatusCode: 500, Kind: "http_error", SkipMonitoring: true})
	appendOpsUpstreamError(c, OpsUpstreamErrorEvent{AccountID: 10, UpstreamStatusCode: 0, Kind: "request_error"})

	require.Len(t, eng.outcomes, 3)
	require.Equal(t, int64(7), eng.outcomes[1].accountID)
	require.False(t, eng.outcomes[1].success)
	require.Equal(t, int64(10), eng.outcomes[2].accountID)
	require.False(t, eng.outcomes[2].success)
}

func TestOpenAIScheduler_GatexRoutingHooks(t *testing.T) {
	resetOpenAIAdvancedSchedulerSettingCacheForTest()

	makeScheduler := func(accounts []Account, conc schedulerTestConcurrencyCache, cache *schedulerTestGatewayCache) OpenAIAccountScheduler {
		cfg := &config.Config{}
		cfg.Gateway.Scheduling.LoadBatchEnabled = true
		svc := &OpenAIGatewayService{
			accountRepo:        schedulerTestOpenAIAccountRepo{accounts: accounts},
			cache:              cache,
			cfg:                cfg,
			concurrencyService: NewConcurrencyService(conc),
		}
		return newDefaultOpenAIAccountScheduler(svc, nil)
	}

	accounts := []Account{
		{ID: 101, Platform: PlatformOpenAI, Type: AccountTypeAPIKey, Status: StatusActive, Schedulable: true, Concurrency: 5, Priority: 1},
		{ID: 102, Platform: PlatformOpenAI, Type: AccountTypeAPIKey, Status: StatusActive, Schedulable: true, Concurrency: 5, Priority: 1},
	}

	t.Run("ranking commits weight and releases probes on unchosen and release", func(t *testing.T) {
		wr := &testWeightReservation{}
		eng := &testGatexRoutingEngine{
			rankFn: func(in GatexRoutingInput) GatexRoutingOutput {
				return GatexRoutingOutput{
					OrderedIDs:      []int64{102, 101},
					ProbeClaimedIDs: []int64{101, 102},
					WeightSelection: wr,
				}
			},
		}
		installTestRoutingEngine(t, eng)

		released := []int64{}
		conc := schedulerTestConcurrencyCache{releasedIDs: &released}
		sched := makeScheduler(accounts, conc, &schedulerTestGatewayCache{})
		ctx := WithGatexRoutingContext(context.Background(), GatexRoutingContext{PolicyID: 4, QoSEnforced: true})

		sel, decision, err := sched.Select(ctx, OpenAIAccountScheduleRequest{
			Platform:          PlatformOpenAI,
			RequestedModel:    "gpt-5",
			RequiredTransport: OpenAIUpstreamTransportHTTPSSE,
		})
		require.NoError(t, err)
		require.NotNil(t, sel)
		require.Equal(t, int64(102), sel.Account.ID)
		require.Equal(t, int64(102), decision.SelectedAccountID)
		require.Equal(t, []int64{102}, wr.commits)
		require.Zero(t, wr.cancels)
		// Unchosen probe 101 was released immediately on selection.
		require.Equal(t, [][]int64{{101}}, eng.releasedProbes)

		sel.ReleaseFunc()
		require.Equal(t, [][]int64{{101}, {102}}, eng.releasedProbes)
	})

	t.Run("all primary candidates excluded triggers fallback pass", func(t *testing.T) {
		wrFail := &testWeightReservation{}
		wrFB := &testWeightReservation{}
		eng := &testGatexRoutingEngine{
			modelFallbackEnabled: true,
			rankFn: func(in GatexRoutingInput) GatexRoutingOutput {
				if !in.InFallback {
					return GatexRoutingOutput{
						OrderedIDs:      nil,
						ProbeClaimedIDs: []int64{101},
						WeightSelection: wrFail,
					}
				}
				return GatexRoutingOutput{
					OrderedIDs:      []int64{102},
					WeightSelection: wrFB,
				}
			},
		}
		installTestRoutingEngine(t, eng)

		sched := makeScheduler(accounts, schedulerTestConcurrencyCache{}, &schedulerTestGatewayCache{})
		sel, _, err := sched.Select(context.Background(), OpenAIAccountScheduleRequest{
			Platform:          PlatformOpenAI,
			RequestedModel:    "gpt-5",
			RequiredTransport: OpenAIUpstreamTransportHTTPSSE,
		})
		require.NoError(t, err)
		require.Equal(t, int64(102), sel.Account.ID)
		require.Equal(t, 1, wrFail.cancels)
		require.Equal(t, [][]int64{{101}}, eng.releasedProbes)
		require.Equal(t, []int64{102}, wrFB.commits)
	})

	t.Run("same-model primary busy triggers fallback pass", func(t *testing.T) {
		wrPri := &testWeightReservation{}
		wrFB := &testWeightReservation{}
		priCalls := 0
		eng := &testGatexRoutingEngine{
			modelFallbackEnabled: true,
			rankFn: func(in GatexRoutingInput) GatexRoutingOutput {
				if !in.InFallback {
					priCalls++
					return GatexRoutingOutput{
						OrderedIDs:      []int64{101},
						ProbeClaimedIDs: []int64{101},
						WeightSelection: wrPri,
					}
				}
				return GatexRoutingOutput{
					OrderedIDs:      []int64{102},
					WeightSelection: wrFB,
				}
			},
		}
		installTestRoutingEngine(t, eng)

		conc := schedulerTestConcurrencyCache{acquireResults: map[int64]bool{101: false, 102: true}}
		sched := makeScheduler(accounts, conc, &schedulerTestGatewayCache{})
		sel, _, err := sched.Select(context.Background(), OpenAIAccountScheduleRequest{
			Platform:          PlatformOpenAI,
			RequestedModel:    "gpt-5",
			RequiredTransport: OpenAIUpstreamTransportHTTPSSE,
		})
		require.NoError(t, err)
		require.Equal(t, int64(102), sel.Account.ID)
		require.Equal(t, 2, priCalls)
		require.Equal(t, priCalls, wrPri.cancels)
		require.Empty(t, wrPri.commits)
		require.Equal(t, [][]int64{{101}, {101}}, eng.releasedProbes)
		require.Equal(t, []int64{102}, wrFB.commits)
	})

	t.Run("soft sticky routes through engine, cross-region cancel, soft drift under QoS, and skip wait plan", func(t *testing.T) {
		// Case 1: Soft sticky goes to RankCandidates; CancelCrossRegionSticky=true deletes old binding and selects 102.
		cache := &schedulerTestGatewayCache{sessionBindings: map[string]int64{"openai:s1": 101}}
		eng := &testGatexRoutingEngine{
			rankFn: func(in GatexRoutingInput) GatexRoutingOutput {
				return GatexRoutingOutput{
					OrderedIDs:              []int64{102, 101},
					CancelCrossRegionSticky: true,
				}
			},
		}
		installTestRoutingEngine(t, eng)

		sched := makeScheduler(accounts, schedulerTestConcurrencyCache{}, cache)
		ctx := WithGatexRoutingContext(context.Background(), GatexRoutingContext{QoSEnforced: true, SensitiveHardFilter: true})
		sel, decision, err := sched.Select(ctx, OpenAIAccountScheduleRequest{
			Platform:          PlatformOpenAI,
			SessionHash:       "s1",
			StickyAccountID:   101,
			RequestedModel:    "gpt-5",
			RequiredTransport: OpenAIUpstreamTransportHTTPSSE,
		})
		require.NoError(t, err)
		require.Equal(t, int64(102), sel.Account.ID)
		require.Equal(t, openAIAccountScheduleLayerLoadBalance, decision.Layer)
		require.Empty(t, eng.stickyCalls, "soft sticky must not short-circuit before RankCandidates")
		require.Len(t, eng.rankCalls, 1)
		require.Equal(t, int64(101), eng.rankCalls[0].StickyAccountID)
		require.Equal(t, 1, cache.deletedSessions["openai:s1"])

		// Case 2: Soft sticky slot full + QoSEnforced -> engine routes to 102 without WaitPlan on 101.
		cache2 := &schedulerTestGatewayCache{sessionBindings: map[string]int64{"openai:s2": 101}}
		eng2 := &testGatexRoutingEngine{
			rankFn: func(in GatexRoutingInput) GatexRoutingOutput {
				return GatexRoutingOutput{OrderedIDs: []int64{102, 101}}
			},
		}
		installTestRoutingEngine(t, eng2)
		conc2 := schedulerTestConcurrencyCache{acquireResults: map[int64]bool{101: false, 102: true}}
		sched2 := makeScheduler(accounts, conc2, cache2)
		sel2, _, err := sched2.Select(WithGatexRoutingContext(context.Background(), GatexRoutingContext{QoSEnforced: true}), OpenAIAccountScheduleRequest{
			Platform:          PlatformOpenAI,
			SessionHash:       "s2",
			StickyAccountID:   101,
			RequestedModel:    "gpt-5",
			RequiredTransport: OpenAIUpstreamTransportHTTPSSE,
		})
		require.NoError(t, err)
		require.True(t, sel2.Acquired)
		require.Equal(t, int64(102), sel2.Account.ID)
		require.Empty(t, eng2.stickyCalls)

		// Case 3: Both accounts busy + QoSEnforced -> skips WaitPlan and returns no available accounts.
		conc3 := schedulerTestConcurrencyCache{acquireResults: map[int64]bool{101: false, 102: false}}
		sched3 := makeScheduler(accounts, conc3, &schedulerTestGatewayCache{})
		sel3, _, err := sched3.Select(WithGatexRoutingContext(context.Background(), GatexRoutingContext{QoSEnforced: true}), OpenAIAccountScheduleRequest{
			Platform:          PlatformOpenAI,
			SessionHash:       "s2",
			RequestedModel:    "gpt-5",
			RequiredTransport: OpenAIUpstreamTransportHTTPSSE,
		})
		require.Error(t, err)
		require.Nil(t, sel3)

		// Case 4: Strong sticky (DisableStickyEscape=true) does NOT soft-drift and yields WaitPlan.
		cache4 := &schedulerTestGatewayCache{sessionBindings: map[string]int64{"openai:s4": 101}}
		conc4 := schedulerTestConcurrencyCache{acquireResults: map[int64]bool{101: false, 102: true}}
		sched4 := makeScheduler(accounts, conc4, cache4)
		sel4, decision4, err4 := sched4.Select(WithGatexRoutingContext(context.Background(), GatexRoutingContext{QoSEnforced: true}), OpenAIAccountScheduleRequest{
			Platform:            PlatformOpenAI,
			SessionHash:         "s4",
			DisableStickyEscape: true,
			RequestedModel:      "gpt-5",
			RequiredTransport:   OpenAIUpstreamTransportHTTPSSE,
		})
		require.NoError(t, err4)
		require.NotNil(t, sel4)
		require.NotNil(t, sel4.WaitPlan)
		require.Equal(t, int64(101), sel4.Account.ID)
		require.True(t, decision4.StickySessionHit)

		// Case 5: previous_response_id strong sticky keeps binding on busy 101 even when eng prefers 102 and 102 is idle.
		cache5 := &schedulerTestGatewayCache{}
		eng5 := &testGatexRoutingEngine{
			rankFn: func(in GatexRoutingInput) GatexRoutingOutput {
				return GatexRoutingOutput{OrderedIDs: []int64{102, 101}}
			},
		}
		installTestRoutingEngine(t, eng5)
		cfg5 := &config.Config{}
		cfg5.Gateway.Scheduling.LoadBatchEnabled = true
		svc5 := &OpenAIGatewayService{
			accountRepo:        schedulerTestOpenAIAccountRepo{accounts: accounts},
			cache:              cache5,
			cfg:                cfg5,
			concurrencyService: NewConcurrencyService(conc4),
		}
		gid5 := int64(1)
		require.NoError(t, svc5.getOpenAIWSStateStore().BindResponseAccount(context.Background(), gid5, "resp_prev_case5", 101, time.Hour))
		sched5 := newDefaultOpenAIAccountScheduler(svc5, nil)
		sel5, decision5, err5 := sched5.Select(WithGatexRoutingContext(context.Background(), GatexRoutingContext{QoSEnforced: true}), OpenAIAccountScheduleRequest{
			Platform:                PlatformOpenAI,
			GroupID:                 &gid5,
			PreviousResponseID:      "resp_prev_case5",
			PreviousResponseCanMove: false,
			RequestedModel:          "gpt-5",
			RequiredTransport:       OpenAIUpstreamTransportHTTPSSE,
		})
		require.NoError(t, err5)
		require.NotNil(t, sel5)
		require.NotNil(t, sel5.WaitPlan)
		require.Equal(t, int64(101), sel5.Account.ID)
		require.True(t, decision5.StickyPreviousHit)
		require.Empty(t, eng5.rankCalls, "strong previous_response_id affinity must not be rerouted to 102")
	})
}

func TestGatewayService_SelectAccountWithLoadAwareness_GatexHooks(t *testing.T) {
	newFixture := func(sessionBindings map[string]int64, acquireResults map[int64]bool, loadMap map[int64]*AccountLoadInfo) (*GatewayService, context.Context, int64, *mockGatewayCacheForPlatform) {
		groupID := int64(20)
		accountRepo := &mockAccountRepoForPlatform{
			accounts: []Account{
				{ID: 1, Platform: PlatformAnthropic, Priority: 1, Status: StatusActive, Schedulable: true, Concurrency: 5},
				{ID: 2, Platform: PlatformAnthropic, Priority: 1, Status: StatusActive, Schedulable: true, Concurrency: 5},
			},
			accountsByID: map[int64]*Account{},
		}
		for i := range accountRepo.accounts {
			accountRepo.accountsByID[accountRepo.accounts[i].ID] = &accountRepo.accounts[i]
		}
		group := &Group{ID: groupID, Platform: PlatformAnthropic, Status: StatusActive, Hydrated: true}
		cfg := testConfig()
		cfg.Gateway.Scheduling.LoadBatchEnabled = true
		cache := &mockGatewayCacheForPlatform{sessionBindings: sessionBindings}
		conc := &mockConcurrencyCache{acquireResults: acquireResults, loadMap: loadMap}
		svc := &GatewayService{
			accountRepo:        accountRepo,
			groupRepo:          &mockGroupRepoForGateway{groups: map[int64]*Group{groupID: group}},
			cache:              cache,
			cfg:                cfg,
			concurrencyService: NewConcurrencyService(conc),
		}
		ctx := context.WithValue(context.Background(), ctxkey.Group, group)
		return svc, ctx, groupID, cache
	}

	t.Run("Layer 2 delegates to engine, commits weight, releases probes", func(t *testing.T) {
		wr := &testWeightReservation{}
		eng := &testGatexRoutingEngine{
			rankFn: func(in GatexRoutingInput) GatexRoutingOutput {
				return GatexRoutingOutput{
					OrderedIDs:      []int64{2, 1},
					ProbeClaimedIDs: []int64{1, 2},
					WeightSelection: wr,
				}
			},
		}
		installTestRoutingEngine(t, eng)

		svc, ctx, gid, _ := newFixture(nil, nil, nil)
		ctx = WithGatexRoutingContext(ctx, GatexRoutingContext{QoSEnforced: true, PolicyID: 3})
		res, err := svc.SelectAccountWithLoadAwareness(ctx, &gid, "", "claude-sonnet-4-6", nil, "", 0)
		require.NoError(t, err)
		require.True(t, res.Acquired)
		require.Equal(t, int64(2), res.Account.ID)
		require.Equal(t, []int64{2}, wr.commits)
		require.Equal(t, [][]int64{{1}}, eng.releasedProbes)

		res.ReleaseFunc()
		require.Equal(t, [][]int64{{1}, {2}}, eng.releasedProbes)
	})

	t.Run("Layer 2 primary empty triggers fallback pass", func(t *testing.T) {
		wrFB := &testWeightReservation{}
		eng := &testGatexRoutingEngine{
			modelFallbackEnabled: true,
			rankFn: func(in GatexRoutingInput) GatexRoutingOutput {
				if !in.InFallback {
					return GatexRoutingOutput{OrderedIDs: nil}
				}
				return GatexRoutingOutput{OrderedIDs: []int64{2}, WeightSelection: wrFB}
			},
		}
		installTestRoutingEngine(t, eng)

		svc, ctx, gid, _ := newFixture(nil, nil, nil)
		res, err := svc.SelectAccountWithLoadAwareness(ctx, &gid, "", "claude-sonnet-4-6", nil, "", 0)
		require.NoError(t, err)
		require.Equal(t, int64(2), res.Account.ID)
		require.Equal(t, []int64{2}, wrFB.commits)
	})

	t.Run("Layer 1.5 bypassed to engine + cross-region cancel + Layer 3 QoS skip wait", func(t *testing.T) {
		// Soft sticky passes into Layer 2 RankCandidates; CancelCrossRegionSticky deletes old binding.
		eng := &testGatexRoutingEngine{
			rankFn: func(in GatexRoutingInput) GatexRoutingOutput {
				return GatexRoutingOutput{
					OrderedIDs:              []int64{2, 1},
					CancelCrossRegionSticky: true,
				}
			},
		}
		installTestRoutingEngine(t, eng)

		svc, ctx, gid, cache := newFixture(map[string]int64{"sess-x": 1}, nil, nil)
		ctx = WithGatexRoutingContext(ctx, GatexRoutingContext{QoSEnforced: true, SensitiveHardFilter: true})
		res, err := svc.SelectAccountWithLoadAwareness(ctx, &gid, "sess-x", "claude-sonnet-4-6", nil, "", 0)
		require.NoError(t, err)
		require.Equal(t, int64(2), res.Account.ID)
		require.Empty(t, eng.stickyCalls)
		require.Len(t, eng.rankCalls, 1)
		require.Equal(t, int64(1), eng.rankCalls[0].StickyAccountID)
		require.Equal(t, 1, cache.deletedSessions["sess-x"])

		// All slots busy + QoSEnforced -> skips Layer 3 WaitPlan and returns ErrNoAvailableAccounts.
		svc2, ctx2, gid2, _ := newFixture(map[string]int64{"sess-y": 1}, map[int64]bool{1: false, 2: false}, nil)
		ctx2 = WithGatexRoutingContext(ctx2, GatexRoutingContext{QoSEnforced: true})
		res2, err2 := svc2.SelectAccountWithLoadAwareness(ctx2, &gid2, "sess-y", "claude-sonnet-4-6", nil, "", 0)
		require.ErrorIs(t, err2, ErrNoAvailableAccounts)
		require.Nil(t, res2)
	})

	t.Run("Layer 2 same-model primary busy triggers fallback pass", func(t *testing.T) {
		wrPri := &testWeightReservation{}
		wrFB := &testWeightReservation{}
		eng := &testGatexRoutingEngine{
			modelFallbackEnabled: true,
			rankFn: func(in GatexRoutingInput) GatexRoutingOutput {
				if !in.InFallback {
					return GatexRoutingOutput{OrderedIDs: []int64{1}, WeightSelection: wrPri}
				}
				return GatexRoutingOutput{OrderedIDs: []int64{2}, WeightSelection: wrFB}
			},
		}
		installTestRoutingEngine(t, eng)

		svc, ctx, gid, _ := newFixture(nil, map[int64]bool{1: false, 2: true}, nil)
		res, err := svc.SelectAccountWithLoadAwareness(ctx, &gid, "", "claude-sonnet-4-6", nil, "", 0)
		require.NoError(t, err)
		require.Equal(t, int64(2), res.Account.ID)
		require.Equal(t, 1, wrPri.cancels)
		require.Equal(t, []int64{2}, wrFB.commits)
	})
}

type failingConcurrencyCache struct {
	schedulerTestConcurrencyCache
	acquireErr error
}

func (c failingConcurrencyCache) AcquireAccountSlot(_ context.Context, _ int64, _ int, _ string) (bool, error) {
	return false, c.acquireErr
}

func TestGatexAccountSlotFailOpenAndAutoScheduler(t *testing.T) {
	resetOpenAIAdvancedSchedulerSettingCacheForTest()

	// 1. Redis error on account slot acquisition fails open when caller ctx is alive.
	cs := NewConcurrencyService(failingConcurrencyCache{acquireErr: errors.New("dial tcp: lookup gatex-redis: connection refused")})
	res, err := gatexAcquireAccountSlot(context.Background(), cs, 101, 5)
	require.NoError(t, err)
	require.NotNil(t, res)
	require.True(t, res.Acquired)
	require.NotNil(t, res.ReleaseFunc)
	res.ReleaseFunc()

	// 2. Caller context cancellation is NOT masked by Fail-Open.
	canceledCtx, cancel := context.WithCancel(context.Background())
	cancel()
	res2, err2 := gatexAcquireAccountSlot(canceledCtx, cs, 101, 5)
	require.ErrorIs(t, err2, context.Canceled)
	require.Nil(t, res2)

	// 3. OpenAI advanced scheduler is enabled automatically when GateX routing engine is installed,
	// even when openai_advanced_scheduler_enabled defaults to false.
	svc := &OpenAIGatewayService{}
	SetGatexRoutingEngine(nil)
	require.Nil(t, svc.getOpenAIAccountScheduler(context.Background()))

	installTestRoutingEngine(t, &testGatexRoutingEngine{})
	require.NotNil(t, svc.getOpenAIAccountScheduler(context.Background()))
}

type blockingConcurrencyCache struct {
	schedulerTestConcurrencyCache
}

func (c blockingConcurrencyCache) AcquireAccountSlot(ctx context.Context, _ int64, _ int, _ string) (bool, error) {
	<-ctx.Done()
	return false, ctx.Err()
}

func TestGatexAccountSlotFailOpen_StallTimeoutAndCallerDeadline(t *testing.T) {
	cs := NewConcurrencyService(blockingConcurrencyCache{})

	t.Run("stalled_redis_fails_open_within_200ms_budget", func(t *testing.T) {
		gatexAccountSlotFailOpenWarnAt.Store(0)
		gatexAccountSlotFailOpenWarnSkip.Store(0)

		t0 := time.Now()
		res, err := gatexAcquireAccountSlot(context.Background(), cs, 201, 5)
		elapsed := time.Since(t0)

		require.NoError(t, err)
		require.NotNil(t, res)
		require.True(t, res.Acquired)
		require.NotNil(t, res.ReleaseFunc)
		res.ReleaseFunc()
		require.GreaterOrEqual(t, elapsed, 150*time.Millisecond)
		require.Less(t, elapsed, 600*time.Millisecond)
	})

	t.Run("caller_50ms_deadline_not_masked_by_fail_open", func(t *testing.T) {
		ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
		defer cancel()

		t0 := time.Now()
		res, err := gatexAcquireAccountSlot(ctx, cs, 202, 5)
		elapsed := time.Since(t0)

		require.ErrorIs(t, err, context.DeadlineExceeded)
		require.Nil(t, res)
		require.Less(t, elapsed, 150*time.Millisecond)
	})

	t.Run("fail_open_warning_rate_limited_within_30s", func(t *testing.T) {
		t.Cleanup(func() {
			gatexAccountSlotFailOpenWarnAt.Store(0)
			gatexAccountSlotFailOpenWarnSkip.Store(0)
		})
		gatexAccountSlotFailOpenWarnAt.Store(0)
		gatexAccountSlotFailOpenWarnSkip.Store(0)

		sampleErr := errors.New("simulated redis timeout")
		for i := 0; i < 10; i++ {
			gatexWarnAccountSlotFailOpen(203, sampleErr)
		}
		require.Greater(t, gatexAccountSlotFailOpenWarnAt.Load(), int64(0))
		require.Equal(t, int64(9), gatexAccountSlotFailOpenWarnSkip.Load())
	})
}

type recheckDBErrStubRepo struct {
	AccountRepository
	acc *Account
	err error
}

func (r recheckDBErrStubRepo) GetByID(_ context.Context, _ int64) (*Account, error) {
	return r.acc, r.err
}

func TestOpenAIGatewayService_RecheckDBTransientErrorKeepsSnapshot(t *testing.T) {
	acc := &Account{
		ID:          501,
		Platform:    PlatformOpenAI,
		Type:        AccountTypeAPIKey,
		Status:      StatusActive,
		Schedulable: true,
		Concurrency: 10,
	}
	cfg := &config.Config{RunMode: config.RunModeStandard}
	snapSvc := &SchedulerSnapshotService{cache: &openAISnapshotCacheStub{}}

	// 1. Deleted / missing account (ErrAccountNotFound) must drop the candidate.
	svcNotFound := &OpenAIGatewayService{
		accountRepo:       recheckDBErrStubRepo{err: ErrAccountNotFound},
		cfg:               cfg,
		schedulerSnapshot: snapSvc,
	}
	require.Nil(t, svcNotFound.recheckSelectedOpenAIAccountFromDBBeforeProfit(context.Background(), acc, nil, PlatformOpenAI, "gpt-5.1", false, ""))

	// 2. Transient DB error (pool exhaustion / timeout) preserves validated L1 snapshot.
	svcTransient := &OpenAIGatewayService{
		accountRepo:       recheckDBErrStubRepo{err: errors.New("pq: sorry, too many clients already")},
		cfg:               cfg,
		schedulerSnapshot: snapSvc,
	}
	got := svcTransient.recheckSelectedOpenAIAccountFromDBBeforeProfit(context.Background(), acc, nil, PlatformOpenAI, "gpt-5.1", false, "")
	require.NotNil(t, got)
	require.Equal(t, acc.ID, got.ID)
}
