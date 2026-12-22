//go:build unit

package handler

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/domain"
	"github.com/Wei-Shaw/sub2api/internal/pkg/logger"
	middleware2 "github.com/Wei-Shaw/sub2api/internal/server/middleware"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"go.uber.org/zap"
	"go.uber.org/zap/zapcore"
	"go.uber.org/zap/zaptest/observer"
)

type qosStubCache struct {
	*concurrencyCacheMock
	trackKeyCalls   atomic.Int32
	releaseKeyCalls atomic.Int32
}

func (c *qosStubCache) TrackAPIKeySlot(_ context.Context, _ int64, _ string) error {
	c.trackKeyCalls.Add(1)
	return nil
}

func (c *qosStubCache) ReleaseAPIKeySlot(_ context.Context, _ int64, _ string) error {
	c.releaseKeyCalls.Add(1)
	return nil
}

func (c *qosStubCache) GetAPIKeyConcurrencyBatch(_ context.Context, apiKeyIDs []int64) (map[int64]int, error) {
	out := make(map[int64]int, len(apiKeyIDs))
	for _, id := range apiKeyIDs {
		out[id] = 0
	}
	return out, nil
}

type fakeQoSAdmitter struct {
	resolveFn func(nativeUserID, apiKeyID int64) service.GatexQoSEffectiveContext
	admitFn   func(ctx context.Context, req service.GatexQoSAdmitRequest) (service.GatexQoSAdmitResult, error)
	switchFn  func(ctx context.Context, req service.GatexQoSAdmitRequest, prevRelease func(), allowCheck func(context.Context, string) error) (service.GatexQoSAdmitResult, error)
}

func (f *fakeQoSAdmitter) ResolveContext(nativeUserID, apiKeyID int64) service.GatexQoSEffectiveContext {
	if f.resolveFn != nil {
		return f.resolveFn(nativeUserID, apiKeyID)
	}
	return service.GatexQoSEffectiveContext{}
}

func (f *fakeQoSAdmitter) Admit(ctx context.Context, req service.GatexQoSAdmitRequest) (service.GatexQoSAdmitResult, error) {
	if f.admitFn != nil {
		return f.admitFn(ctx, req)
	}
	return service.GatexQoSAdmitResult{Action: service.GatexQoSActionLegacy}, nil
}

func (f *fakeQoSAdmitter) SwitchModelSlot(
	ctx context.Context,
	req service.GatexQoSAdmitRequest,
	prevRelease func(),
	allowCheck func(context.Context, string) error,
) (service.GatexQoSAdmitResult, error) {
	if f.switchFn != nil {
		return f.switchFn(ctx, req, prevRelease, allowCheck)
	}
	return service.GatexQoSAdmitResult{Action: service.GatexQoSActionLegacy}, nil
}

type flushRecorder struct {
	*httptest.ResponseRecorder
	flushed atomic.Int32
}

func (f *flushRecorder) Flush() {
	f.ResponseRecorder.Flush()
	f.flushed.Add(1)
}

func TestWrapReleaseOnDone_QoSExecutionProtection(t *testing.T) {
	// 1. Legacy mode still cancels on client disconnect.
	legacyCtx, legacyCancel := context.WithCancel(context.Background())
	var legacyRel atomic.Int32
	legacyFn := wrapReleaseOnDone(legacyCtx, func() { legacyRel.Add(1) })
	legacyCancel()
	require.Eventually(t, func() bool { return legacyRel.Load() == 1 }, time.Second, time.Millisecond)
	legacyFn()
	require.Equal(t, int32(1), legacyRel.Load())

	// 2. Direct WithGatexQoSExecutionRelease prevents early release on client disconnect.
	execCtx, execCancel := context.WithCancel(service.WithGatexQoSExecutionRelease(context.Background(), true))
	var execRel atomic.Int32
	execFn := wrapReleaseOnDone(execCtx, func() { execRel.Add(1) })
	execCancel()
	time.Sleep(30 * time.Millisecond)
	require.Equal(t, int32(0), execRel.Load())
	execFn()
	execFn()
	require.Equal(t, int32(1), execRel.Load())

	// 3. Pre-captured ctx BEFORE slot acquisition still sees QoS execution protection via shared state!
	baseCtx, baseCancel := context.WithCancel(context.Background())
	preCtx, state := service.EnsureGatexSlotState(baseCtx)
	var preRel atomic.Int32
	// Simulate AcquireUserSlotWithWait mutating state before wrapReleaseOnDone(preCtx, ...) is called.
	state.SetQoSExecution(true)
	wrapped := wrapReleaseOnDone(preCtx, func() { preRel.Add(1) })
	baseCancel()
	time.Sleep(30 * time.Millisecond)
	require.Equal(t, int32(0), preRel.Load(), "client disconnect must NOT release QoS execution slot on pre-captured ctx")
	wrapped()
	require.Equal(t, int32(1), preRel.Load())
}

func TestAcquireUserSlotWithWait_QoSHooks(t *testing.T) {
	gin.SetMode(gin.TestMode)
	t.Cleanup(func() { service.SetGatexQoSAdmitter(nil) })

	// Subtest A: Legacy/shadow invokes Admit ONCE (no double call from inner TryAcquireUserSlot).
	t.Run("legacy_and_shadow_invokes_admit_once", func(t *testing.T) {
		var userAcquired atomic.Int32
		cache := &qosStubCache{
			concurrencyCacheMock: &concurrencyCacheMock{
				acquireUserSlotFn: func(context.Context, int64, int, string) (bool, error) {
					userAcquired.Add(1)
					return true, nil
				},
			},
		}
		helper := NewConcurrencyHelper(service.NewConcurrencyService(cache), SSEPingFormatComment, time.Second)
		var admitCalls atomic.Int32
		service.SetGatexQoSAdmitter(&fakeQoSAdmitter{
			admitFn: func(ctx context.Context, req service.GatexQoSAdmitRequest) (service.GatexQoSAdmitResult, error) {
				admitCalls.Add(1)
				require.Equal(t, "gpt-5.4", req.ModelCode)
				require.Equal(t, int64(88), req.APIKeyID)
				require.False(t, req.NonBlocking)
				return service.GatexQoSAdmitResult{Action: service.GatexQoSActionLegacy}, nil
			},
		})

		w := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(w)
		c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", nil)
		c.Request = c.Request.WithContext(service.WithGatexRequestedModel(c.Request.Context(), "gpt-5.4"))
		c.Set(string(middleware2.ContextKeyAPIKey), &service.APIKey{ID: 88, UserID: 7})

		started := false
		rel, err := helper.AcquireUserSlotWithWait(c, 7, 3, false, &started)
		require.NoError(t, err)
		require.NotNil(t, rel)
		rel()
		require.Equal(t, int32(1), admitCalls.Load())
		require.Equal(t, int32(1), userAcquired.Load())
		require.Equal(t, int32(1), cache.trackKeyCalls.Load())
	})

	// Subtest B: Enforce admitted sets execution release + policy/VIP + no TrackAPIKeySlot double-track.
	t.Run("enforce_admitted_and_precaptured_ctx_no_double_track", func(t *testing.T) {
		cache := &qosStubCache{concurrencyCacheMock: &concurrencyCacheMock{}}
		helper := NewConcurrencyHelper(service.NewConcurrencyService(cache), SSEPingFormatComment, time.Second)
		var qosRel atomic.Int32
		service.SetGatexQoSAdmitter(&fakeQoSAdmitter{
			admitFn: func(context.Context, service.GatexQoSAdmitRequest) (service.GatexQoSAdmitResult, error) {
				return service.GatexQoSAdmitResult{
					Action:  service.GatexQoSActionAdmitted,
					Release: func() { qosRel.Add(1) },
					Effective: service.GatexQoSEffectiveContext{
						QueueID:  2,
						PolicyID: 9,
						IsVIP:    true,
					},
				}, nil
			},
		})

		baseCtx, cancel := context.WithCancel(context.Background())
		reqCtx, _ := service.EnsureGatexSlotState(service.WithGatexRequestedModel(baseCtx, "claude-opus-4-6"))
		w := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(w)
		c.Request = httptest.NewRequest(http.MethodPost, "/v1/messages", nil).WithContext(reqCtx)
		c.Set(string(middleware2.ContextKeyAPIKey), &service.APIKey{ID: 99, UserID: 12})

		// Simulate OpenAI handler capturing ctx before calling AcquireUserSlotWithWait.
		preCaptured := c.Request.Context()
		started := false
		rawRel, err := helper.AcquireUserSlotWithWait(c, 12, 5, true, &started)
		require.NoError(t, err)
		wrapped := wrapReleaseOnDone(preCaptured, rawRel)

		require.True(t, service.IsGatexQoSExecutionRelease(preCaptured))
		rc := service.GatexRoutingContextFromContext(preCaptured)
		require.True(t, rc.QoSEnforced)
		require.False(t, rc.InFallback)
		require.Equal(t, int64(9), rc.PolicyID)
		require.True(t, rc.IsVIP)
		require.Equal(t, int32(0), cache.trackKeyCalls.Load(), "QoS must manage concurrency:api_key directly without double-tracking")

		// Client cancel must NOT release the slot prematurely.
		cancel()
		time.Sleep(30 * time.Millisecond)
		require.Equal(t, int32(0), qosRel.Load())

		wrapped()
		require.Equal(t, int32(1), qosRel.Load())
	})

	// Subtest C: Overflow fallback marks InFallback on pre-captured ctx and returns (release, nil).
	t.Run("overflow_fallback_sets_context_for_routing_engine", func(t *testing.T) {
		cache := &qosStubCache{concurrencyCacheMock: &concurrencyCacheMock{}}
		helper := NewConcurrencyHelper(service.NewConcurrencyService(cache), SSEPingFormatComment, time.Second)
		var fbRel atomic.Int32
		service.SetGatexQoSAdmitter(&fakeQoSAdmitter{
			admitFn: func(context.Context, service.GatexQoSAdmitRequest) (service.GatexQoSAdmitResult, error) {
				return service.GatexQoSAdmitResult{
					Action:  service.GatexQoSActionOverflowFallback,
					Release: func() { fbRel.Add(1) },
				}, nil
			},
		})

		ctx, _ := service.EnsureGatexSlotState(service.WithGatexRequestedModel(context.Background(), "deepseek-r1"))
		w := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(w)
		c.Request = httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil).WithContext(ctx)

		preCaptured := c.Request.Context()
		started := false
		rel, err := helper.AcquireUserSlotWithWait(c, 5, 1, false, &started)
		require.NoError(t, err)
		require.NotNil(t, rel)
		rc := service.GatexRoutingContextFromContext(preCaptured)
		require.True(t, rc.InFallback)
		require.True(t, rc.QoSEnforced)
		require.Equal(t, int32(0), cache.trackKeyCalls.Load())
		rel()
		require.Equal(t, int32(1), fbRel.Load())
	})

	// Subtest D: Stream wait <= 12s timeout returns Retry-After + 429 without starting SSE ping.
	t.Run("stream_timeout_before_ping_sets_retry_after", func(t *testing.T) {
		cache := &qosStubCache{concurrencyCacheMock: &concurrencyCacheMock{}}
		helper := NewConcurrencyHelper(service.NewConcurrencyService(cache), SSEPingFormatComment, time.Second)
		service.SetGatexQoSAdmitter(&fakeQoSAdmitter{
			admitFn: func(context.Context, service.GatexQoSAdmitRequest) (service.GatexQoSAdmitResult, error) {
				return service.GatexQoSAdmitResult{}, &service.GatexQoSError{
					Status:     http.StatusTooManyRequests,
					Code:       service.GatexQoSCodeTimeout,
					Message:    service.GatexQoSMessagePrefix + ": wait timed out",
					RetryAfter: 5,
				}
			},
		})

		w := &flushRecorder{ResponseRecorder: httptest.NewRecorder()}
		c, _ := gin.CreateTestContext(w)
		c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", nil)
		started := false
		rel, err := helper.AcquireUserSlotWithWait(c, 1, 1, true, &started)
		require.Nil(t, rel)
		require.Error(t, err)
		require.False(t, started)
		require.Equal(t, "5", w.Header().Get("Retry-After"))
		require.Zero(t, w.Body.Len())
		require.Zero(t, w.flushed.Load())
	})

	// Subtest E: Stream wait > 12s triggers OnStreamPing, sets SSE headers, records heartbeat, and timeout maps to qos_queue_timeout.
	t.Run("stream_wait_over_12s_emits_ping_before_timeout", func(t *testing.T) {
		cache := &qosStubCache{concurrencyCacheMock: &concurrencyCacheMock{}}
		helper := NewConcurrencyHelper(service.NewConcurrencyService(cache), SSEPingFormatComment, time.Second)
		service.SetGatexQoSAdmitter(&fakeQoSAdmitter{
			admitFn: func(_ context.Context, req service.GatexQoSAdmitRequest) (service.GatexQoSAdmitResult, error) {
				require.NotNil(t, req.OnStreamPing)
				require.NoError(t, req.OnStreamPing())
				return service.GatexQoSAdmitResult{}, &service.GatexQoSError{
					Status:     http.StatusTooManyRequests,
					Code:       service.GatexQoSCodeTimeout,
					Message:    service.GatexQoSMessagePrefix + ": wait timed out",
					RetryAfter: 3,
				}
			},
		})

		w := &flushRecorder{ResponseRecorder: httptest.NewRecorder()}
		c, _ := gin.CreateTestContext(w)
		c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", nil)
		started := false
		_, err := helper.AcquireUserSlotWithWait(c, 1, 1, true, &started)
		require.Error(t, err)
		require.True(t, started)
		require.Equal(t, "text/event-stream", w.Header().Get("Content-Type"))
		require.Equal(t, ":\n\n", w.Body.String())
		require.Empty(t, w.Header().Get("Retry-After"), "headers already started on SSE ping")
		require.True(t, gatewayStreamHasOnlyHeartbeats(c))
		require.Equal(t, int32(1), w.flushed.Load())
	})

	// Subtest F: Non-blocking TryAcquireUserSlotForAPIKey (WS) & TryAcquireUserSlot (Live).
	t.Run("non_blocking_ws_and_live_hooks", func(t *testing.T) {
		cache := &qosStubCache{concurrencyCacheMock: &concurrencyCacheMock{}}
		helper := NewConcurrencyHelper(service.NewConcurrencyService(cache), SSEPingFormatNone, 0)
		var captured []service.GatexQoSAdmitRequest
		service.SetGatexQoSAdmitter(&fakeQoSAdmitter{
			admitFn: func(_ context.Context, req service.GatexQoSAdmitRequest) (service.GatexQoSAdmitResult, error) {
				captured = append(captured, req)
				return service.GatexQoSAdmitResult{
					Action:  service.GatexQoSActionAdmitted,
					Release: func() {},
				}, nil
			},
		})

		ctxWS := service.WithGatexRequestedModel(context.Background(), "gpt-5.4")
		relWS, okWS, err := helper.TryAcquireUserSlotForAPIKey(ctxWS, 10, 2, 55)
		require.NoError(t, err)
		require.True(t, okWS)
		require.NotNil(t, relWS)

		ctxLive := service.WithGatexRequestedModel(service.WithGatexAPIKeyID(context.Background(), 66), "gemini-2.5-pro")
		relLive, okLive, err := helper.TryAcquireUserSlot(ctxLive, 11, 2)
		require.NoError(t, err)
		require.True(t, okLive)
		require.NotNil(t, relLive)

		require.Len(t, captured, 2)
		require.True(t, captured[0].NonBlocking)
		require.Equal(t, int64(55), captured[0].APIKeyID)
		require.True(t, captured[1].NonBlocking)
		require.Equal(t, int64(66), captured[1].APIKeyID)
		require.Equal(t, int32(0), cache.trackKeyCalls.Load())
	})
}

func TestConcurrencyErrorResponseAndOpsClassifier_QoS(t *testing.T) {
	cases := []struct {
		code   string
		status int
		typ    string
	}{
		{service.GatexQoSCodeTimeout, http.StatusTooManyRequests, "rate_limit_error"},
		{service.GatexQoSCodeQueueFull, http.StatusTooManyRequests, "rate_limit_error"},
		{service.GatexQoSCodeFailFast, http.StatusTooManyRequests, "rate_limit_error"},
		{service.GatexQoSCodeKeyLimit, http.StatusTooManyRequests, "rate_limit_error"},
		{service.GatexQoSCodeUserLimit, http.StatusTooManyRequests, "rate_limit_error"},
		{service.GatexQoSCodeNoCapacity, http.StatusServiceUnavailable, "api_error"},
	}
	for _, tc := range cases {
		err := &service.GatexQoSError{
			Status:  tc.status,
			Code:    tc.code,
			Message: service.GatexQoSMessagePrefix + ": " + tc.code,
		}
		st, errType, code, msg := concurrencyErrorResponse(err, "user")
		require.Equal(t, tc.status, st)
		require.Equal(t, tc.typ, errType)
		require.Equal(t, tc.code, code)
		require.Contains(t, msg, service.GatexQoSMessagePrefix)

		require.True(t, classifyOpsIsBusinessLimited(errType, "request", code, st, strings.ToLower(msg)))
	}
}

type fakeRoutingEngineForFallback struct {
	fallbackModels []string
}

func (f *fakeRoutingEngineForFallback) RankCandidates(context.Context, service.GatexRoutingInput) service.GatexRoutingOutput {
	return service.GatexRoutingOutput{}
}
func (f *fakeRoutingEngineForFallback) AllowSticky(string, int64, int64, bool, bool, bool, int) (bool, bool) {
	return true, false
}
func (f *fakeRoutingEngineForFallback) ReleaseProbes([]int64) {}
func (f *fakeRoutingEngineForFallback) ModelFallbackEnabled(int64) bool {
	return len(f.fallbackModels) > 0
}
func (f *fakeRoutingEngineForFallback) ResolveFallbackModels(string, int64) []string {
	return append([]string(nil), f.fallbackModels...)
}
func (f *fakeRoutingEngineForFallback) RecordOutcome(int64, bool, *int, int, int) {}

func TestGatexCrossModelFallback(t *testing.T) {
	gin.SetMode(gin.TestMode)
	t.Cleanup(func() {
		service.SetGatexQoSAdmitter(nil)
		service.SetGatexRoutingEngine(nil)
	})

	t.Run("releases_prev_slot_before_allowcheck_updates_composite_and_clears_overflow", func(t *testing.T) {
		service.SetGatexRoutingEngine(&fakeRoutingEngineForFallback{
			fallbackModels: []string{"claude-sonnet-4-6", "deepseek-v4-pro", "minimax-m3.1-flash"},
		})
		var events []string
		var modelBReleased atomic.Int32
		service.SetGatexQoSAdmitter(&fakeQoSAdmitter{
			switchFn: func(ctx context.Context, req service.GatexQoSAdmitRequest, prevRelease func(), allowCheck func(context.Context, string) error) (service.GatexQoSAdmitResult, error) {
				if prevRelease != nil {
					prevRelease()
					events = append(events, "releaseA")
				}
				if err := allowCheck(ctx, req.ModelCode); err != nil {
					events = append(events, "deny:"+req.ModelCode)
					return service.GatexQoSAdmitResult{}, err
				}
				events = append(events, "admit:"+req.ModelCode)
				return service.GatexQoSAdmitResult{
					Action:  service.GatexQoSActionAdmitted,
					Release: func() { modelBReleased.Add(1) },
					Effective: service.GatexQoSEffectiveContext{
						PolicyID: 12,
						IsVIP:    true,
					},
				}, nil
			},
		})

		ctx := service.WithGatexRequestedModel(context.Background(), "deepseek-v4.1-flash")
		ctx, st := service.EnsureGatexSlotState(ctx)
		st.SetQoSExecution(true)
		st.SetQoSEnforced(true)
		st.SetOverflowFallback(true)
		ctx = service.WithGatexQoSOverflowFallback(service.WithGatexQoSExecutionRelease(ctx, true))
		ctx = service.WithCompositeRouteDecision(ctx, service.CompositeRouteDecision{
			Matched:        true,
			PublicModel:    "deepseek-v4.1-flash",
			TargetPlatform: service.PlatformDeepseek,
			UpstreamModel:  "deepseek-upstream-alias",
			Source:         "exact",
		})

		w := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(w)
		c.Request = httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil).WithContext(ctx)

		var modelAReleased atomic.Int32
		userReleaseFunc := func() { modelAReleased.Add(1) }
		apiKey := &service.APIKey{
			ID:     77,
			UserID: 9,
			Group: &service.Group{
				ID:       1,
				Platform: service.PlatformComposite,
				ModelAllowlist: service.GroupModelAllowlist{
					Enabled: true,
					Models:  []string{"deepseek-v4.1-flash", "claude-sonnet-4-6", "minimax-m3.1-flash"},
				},
			},
		}
		var state gatexCrossModelFallbackState
		sw, ok := gatexTrySwitchCrossModelFallback(
			c, &state, apiKey, 9, "deepseek-v4.1-flash", false,
			service.CompositeRouteEndpointChatCompletions,
			domain.UsesOpenAIGateway,
			func(_ context.Context, _ int64, model, _ string) (service.CompositeRouteDecision, error) {
				if model == "minimax-m3.1-flash" {
					return service.CompositeRouteDecision{
						Matched:        true,
						PublicModel:    model,
						TargetPlatform: service.PlatformMiniMax,
						UpstreamModel:  "minimax-target",
						Source:         "exact",
					}, nil
				}
				return service.CompositeRouteDecision{}, nil
			},
			&userReleaseFunc,
		)
		require.True(t, ok)
		require.Equal(t, "minimax-m3.1-flash", sw.Model)
		require.Equal(t, "minimax-target", sw.BodyModel)
		require.Equal(t, service.PlatformMiniMax, sw.TargetPlatform)
		require.Equal(t, int32(1), modelAReleased.Load())
		require.Equal(t, []string{"releaseA", "deny:deepseek-v4-pro", "admit:minimax-m3.1-flash"}, events)

		// Context updated cleanly and OverflowFallback cleared for newly admitted Model B.
		gotPlatform, _ := service.ResolvedTargetPlatformFromContext(c.Request.Context())
		gotPublic, _ := service.RequestedPublicModelFromContext(c.Request.Context())
		gotUpstream, _ := service.ResolvedUpstreamModelFromContext(c.Request.Context())
		require.Equal(t, service.PlatformMiniMax, gotPlatform)
		require.Equal(t, "minimax-m3.1-flash", gotPublic)
		require.Equal(t, "minimax-target", gotUpstream)
		require.Equal(t, "minimax-m3.1-flash", service.GatexRequestedModelFromContext(c.Request.Context()))
		require.Equal(t, "minimax-m3.1-flash", c.GetString(opsModelKey))

		rc := service.GatexRoutingContextFromContext(c.Request.Context())
		require.False(t, rc.InFallback)
		require.Equal(t, int64(12), rc.PolicyID)
		require.True(t, rc.IsVIP)

		require.NotNil(t, userReleaseFunc)
		userReleaseFunc()
		require.Equal(t, int32(1), modelBReleased.Load())

		// Further SwitchModelSlot check when resolve returns error -> ignored cleanly.
		var stateErr gatexCrossModelFallbackState
		_, okErr := gatexTrySwitchCrossModelFallback(
			c, &stateErr, apiKey, 9, "deepseek-v4.1-flash", false,
			service.CompositeRouteEndpointChatCompletions,
			domain.UsesOpenAIGateway,
			func(context.Context, int64, string, string) (service.CompositeRouteDecision, error) {
				return service.CompositeRouteDecision{}, errors.New("boom")
			},
			&userReleaseFunc,
		)
		require.False(t, okErr)
	})

	t.Run("refuses_switch_after_semantic_bytes_written", func(t *testing.T) {
		service.SetGatexRoutingEngine(&fakeRoutingEngineForFallback{fallbackModels: []string{"minimax-m3.1-flash"}})
		w := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(w)
		c.Request = httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil)
		_, _ = c.Writer.WriteString(`{"id":"1"}`)
		var state gatexCrossModelFallbackState
		apiKey := &service.APIKey{ID: 1, UserID: 1, Group: &service.Group{Platform: service.PlatformDeepseek}}
		_, ok := gatexTrySwitchCrossModelFallback(c, &state, apiKey, 1, "deepseek-v4.1-flash", false, service.CompositeRouteEndpointChatCompletions, nil, nil, nil)
		require.False(t, ok)
	})

	t.Run("multi_hop_releases_previous_fallback_slot_before_next_admit", func(t *testing.T) {
		service.SetGatexRoutingEngine(&fakeRoutingEngineForFallback{
			fallbackModels: []string{"model-b", "model-c"},
		})
		var events []string
		var modelAReleased, modelBReleased, modelCReleased atomic.Int32
		service.SetGatexQoSAdmitter(&fakeQoSAdmitter{
			switchFn: func(ctx context.Context, req service.GatexQoSAdmitRequest, prevRelease func(), allowCheck func(context.Context, string) error) (service.GatexQoSAdmitResult, error) {
				if prevRelease != nil {
					prevRelease()
				}
				if err := allowCheck(ctx, req.ModelCode); err != nil {
					return service.GatexQoSAdmitResult{}, err
				}
				events = append(events, "admit:"+req.ModelCode)
				rel := func() {}
				switch req.ModelCode {
				case "model-b":
					rel = func() {
						modelBReleased.Add(1)
						events = append(events, "releaseB")
					}
				case "model-c":
					rel = func() {
						modelCReleased.Add(1)
						events = append(events, "releaseC")
					}
				}
				return service.GatexQoSAdmitResult{
					Action:  service.GatexQoSActionAdmitted,
					Release: rel,
				}, nil
			},
		})

		ctx := service.WithGatexRequestedModel(context.Background(), "model-a")
		ctx, st := service.EnsureGatexSlotState(ctx)
		st.SetQoSExecution(true)
		st.SetQoSEnforced(true)
		ctx = service.WithGatexQoSExecutionRelease(ctx, true)

		w := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(w)
		c.Request = httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil).WithContext(ctx)

		userReleaseFunc := func() {
			modelAReleased.Add(1)
			events = append(events, "releaseA")
		}
		apiKey := &service.APIKey{
			ID:     88,
			UserID: 9,
			Group:  &service.Group{ID: 1, Platform: service.PlatformOpenAI},
		}
		var state gatexCrossModelFallbackState

		sw1, ok1 := gatexTrySwitchCrossModelFallback(
			c, &state, apiKey, 9, "model-a", false,
			service.CompositeRouteEndpointChatCompletions,
			nil, nil, &userReleaseFunc,
		)
		require.True(t, ok1)
		require.Equal(t, "model-b", sw1.Model)
		require.Equal(t, int32(1), modelAReleased.Load())
		require.Equal(t, int32(0), modelBReleased.Load())
		require.NotNil(t, userReleaseFunc)

		// Second hop (B -> C) must release B's slot BEFORE admitting C.
		sw2, ok2 := gatexTrySwitchCrossModelFallback(
			c, &state, apiKey, 9, "model-a", false,
			service.CompositeRouteEndpointChatCompletions,
			nil, nil, &userReleaseFunc,
		)
		require.True(t, ok2)
		require.Equal(t, "model-c", sw2.Model)
		require.Equal(t, []string{"releaseA", "admit:model-b", "releaseB", "admit:model-c"}, events)
		require.Equal(t, int32(1), modelAReleased.Load())
		require.Equal(t, int32(1), modelBReleased.Load())
		require.Equal(t, int32(0), modelCReleased.Load())

		require.NotNil(t, userReleaseFunc)
		userReleaseFunc()
		userReleaseFunc()
		require.Equal(t, int32(1), modelCReleased.Load())
	})
}

func TestGatexImageDualLockOrderAndRelease(t *testing.T) {
	gin.SetMode(gin.TestMode)
	t.Cleanup(func() { service.SetGatexQoSAdmitter(nil) })

	t.Run("acquire_and_lifo_release_order", func(t *testing.T) {
		var events []string
		cache := &qosStubCache{concurrencyCacheMock: &concurrencyCacheMock{}}
		service.SetGatexQoSAdmitter(&fakeQoSAdmitter{
			admitFn: func(context.Context, service.GatexQoSAdmitRequest) (service.GatexQoSAdmitResult, error) {
				events = append(events, "qos_acquire")
				return service.GatexQoSAdmitResult{
					Action:  service.GatexQoSActionAdmitted,
					Release: func() { events = append(events, "qos_release") },
				}, nil
			},
		})

		limiter := &imageConcurrencyLimiter{}
		h := &OpenAIGatewayHandler{
			concurrencyHelper: NewConcurrencyHelper(service.NewConcurrencyService(cache), SSEPingFormatNone, 0),
			cfg: &config.Config{
				Gateway: config.GatewayConfig{
					ImageConcurrency: config.ImageConcurrencyConfig{
						Enabled:               true,
						MaxConcurrentRequests: 1,
						OverflowMode:          config.ImageConcurrencyOverflowModeReject,
					},
				},
			},
			imageLimiter: limiter,
		}

		w := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(w)
		c.Request = httptest.NewRequest(http.MethodPost, "/v1/images/generations", nil)
		c.Request = c.Request.WithContext(service.WithGatexRequestedModel(c.Request.Context(), "gpt-image-1"))
		c.Set(string(middleware2.ContextKeyAPIKey), &service.APIKey{ID: 77, UserID: 20})

		func() {
			streamStarted := false
			userReleaseFunc, acquired := h.acquireResponsesUserSlot(c, 20, 1, false, &streamStarted, zap.NewNop())
			require.True(t, acquired)
			require.NotNil(t, userReleaseFunc)
			defer userReleaseFunc()

			imageReleaseFunc, imageAcquired := h.acquireImageGenerationSlot(c, streamStarted)
			require.True(t, imageAcquired)
			require.NotNil(t, imageReleaseFunc)
			events = append(events, "image_acquire")
			defer func() {
				events = append(events, "image_release")
				imageReleaseFunc()
			}()
		}()

		require.Equal(t, []string{"qos_acquire", "image_acquire", "image_release", "qos_release"}, events)

		relCheck, okCheck := limiter.TryAcquire(true, 1)
		require.True(t, okCheck, "image slot should be released after handler scope exits")
		require.NotNil(t, relCheck)
		relCheck()
	})

	t.Run("image_slot_full_releases_qos_slot_without_leak", func(t *testing.T) {
		var qosAdmit atomic.Int32
		var qosRel atomic.Int32
		cache := &qosStubCache{concurrencyCacheMock: &concurrencyCacheMock{}}
		service.SetGatexQoSAdmitter(&fakeQoSAdmitter{
			admitFn: func(context.Context, service.GatexQoSAdmitRequest) (service.GatexQoSAdmitResult, error) {
				qosAdmit.Add(1)
				return service.GatexQoSAdmitResult{
					Action:  service.GatexQoSActionAdmitted,
					Release: func() { qosRel.Add(1) },
				}, nil
			},
		})

		limiter := &imageConcurrencyLimiter{}
		satRelease, satAcquired := limiter.TryAcquire(true, 1)
		require.True(t, satAcquired)
		require.NotNil(t, satRelease)
		defer satRelease()

		h := &OpenAIGatewayHandler{
			gatewayService:      &service.OpenAIGatewayService{},
			billingCacheService: &service.BillingCacheService{},
			apiKeyService:       &service.APIKeyService{},
			concurrencyHelper:   NewConcurrencyHelper(service.NewConcurrencyService(cache), SSEPingFormatNone, 0),
			cfg: &config.Config{
				Gateway: config.GatewayConfig{
					ImageConcurrency: config.ImageConcurrencyConfig{
						Enabled:               true,
						MaxConcurrentRequests: 1,
						OverflowMode:          config.ImageConcurrencyOverflowModeReject,
					},
				},
			},
			imageLimiter: limiter,
		}

		body := `{"model":"gpt-5.4","input":"draw","tools":[{"type":"image_generation"}]}`
		rec := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(rec)
		c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", strings.NewReader(body))
		c.Request = c.Request.WithContext(service.WithGatexRequestedModel(c.Request.Context(), "gpt-5.4"))
		groupID := int64(1)
		c.Set(string(middleware2.ContextKeyAPIKey), &service.APIKey{
			ID:      10,
			UserID:  20,
			GroupID: &groupID,
			Group:   &service.Group{ID: groupID, AllowImageGeneration: true},
			User:    &service.User{ID: 20},
		})
		c.Set(string(middleware2.ContextKeyUser), middleware2.AuthSubject{UserID: 20, Concurrency: 1})

		h.Responses(c)

		require.Equal(t, http.StatusTooManyRequests, rec.Code)
		require.Contains(t, rec.Body.String(), "Image generation concurrency limit exceeded")
		require.Equal(t, int32(1), qosAdmit.Load())
		require.Equal(t, int32(1), qosRel.Load(), "QoS slot must be released when image limiter rejects")
	})
}

func TestGatexWSBeforeTurnMultiTurnAndBusyMapping(t *testing.T) {
	t.Cleanup(func() { service.SetGatexQoSAdmitter(nil) })

	t.Run("multi_turn_nonblocking_acquire_and_release", func(t *testing.T) {
		cache := &qosStubCache{concurrencyCacheMock: &concurrencyCacheMock{}}
		helper := NewConcurrencyHelper(service.NewConcurrencyService(cache), SSEPingFormatNone, 0)
		var captured []service.GatexQoSAdmitRequest
		var releaseCalls atomic.Int32
		service.SetGatexQoSAdmitter(&fakeQoSAdmitter{
			admitFn: func(_ context.Context, req service.GatexQoSAdmitRequest) (service.GatexQoSAdmitResult, error) {
				captured = append(captured, req)
				return service.GatexQoSAdmitResult{
					Action:  service.GatexQoSActionAdmitted,
					Release: func() { releaseCalls.Add(1) },
				}, nil
			},
		})

		for turn := 1; turn <= 3; turn++ {
			ctx := service.WithGatexRequestedModel(context.Background(), "mock-flash")
			rel, acquired, err := helper.TryAcquireUserSlotForAPIKey(ctx, 10, 2, 55)
			require.NoError(t, err)
			require.True(t, acquired)
			require.NotNil(t, rel)
			rel()
		}

		require.Len(t, captured, 3)
		require.Equal(t, int32(3), releaseCalls.Load())
		for _, req := range captured {
			require.True(t, req.NonBlocking)
			require.Equal(t, int64(55), req.APIKeyID)
			require.Equal(t, "mock-flash", req.ModelCode)
		}
	})

	t.Run("qos_429_busy_maps_to_not_acquired_without_error", func(t *testing.T) {
		cache := &qosStubCache{concurrencyCacheMock: &concurrencyCacheMock{}}
		helper := NewConcurrencyHelper(service.NewConcurrencyService(cache), SSEPingFormatNone, 0)
		service.SetGatexQoSAdmitter(&fakeQoSAdmitter{
			admitFn: func(context.Context, service.GatexQoSAdmitRequest) (service.GatexQoSAdmitResult, error) {
				return service.GatexQoSAdmitResult{}, &service.GatexQoSError{
					Status:     http.StatusTooManyRequests,
					Code:       service.GatexQoSCodeTimeout,
					Message:    service.GatexQoSMessagePrefix + ": busy",
					RetryAfter: 1,
				}
			},
		})

		ctxWS := service.WithGatexRequestedModel(context.Background(), "mock-flash")
		relWS, acquiredWS, errWS := helper.TryAcquireUserSlotForAPIKey(ctxWS, 10, 2, 55)
		require.NoError(t, errWS)
		require.False(t, acquiredWS)
		require.Nil(t, relWS)

		ctxLive := service.WithGatexRequestedModel(service.WithGatexAPIKeyID(context.Background(), 66), "gemini-2.5-pro")
		relLive, acquiredLive, errLive := helper.TryAcquireUserSlot(ctxLive, 11, 2)
		require.NoError(t, errLive)
		require.False(t, acquiredLive)
		require.Nil(t, relLive)
	})

	t.Run("non_429_error_still_propagates", func(t *testing.T) {
		cache := &qosStubCache{concurrencyCacheMock: &concurrencyCacheMock{}}
		helper := NewConcurrencyHelper(service.NewConcurrencyService(cache), SSEPingFormatNone, 0)

		for _, tcErr := range []error{
			&service.GatexQoSError{
				Status:  http.StatusServiceUnavailable,
				Code:    service.GatexQoSCodeNoCapacity,
				Message: service.GatexQoSMessagePrefix + ": no capacity",
			},
			errors.New("redis broken"),
		} {
			service.SetGatexQoSAdmitter(&fakeQoSAdmitter{
				admitFn: func(context.Context, service.GatexQoSAdmitRequest) (service.GatexQoSAdmitResult, error) {
					return service.GatexQoSAdmitResult{}, tcErr
				},
			})

			ctx := service.WithGatexRequestedModel(context.Background(), "mock-flash")
			rel, acquired, err := helper.TryAcquireUserSlotForAPIKey(ctx, 10, 2, 55)
			require.Error(t, err)
			require.False(t, acquired)
			require.Nil(t, rel)
		}
	})
}

func TestGatexCrossModelFallback_NoAccountErrorClassification(t *testing.T) {
	gin.SetMode(gin.TestMode)
	t.Cleanup(func() {
		service.SetGatexRoutingEngine(nil)
		service.SetGatexQoSAdmitter(nil)
	})

	fd := &fakeDiagnoser{
		resp: service.ModelAvailabilityDiagnosis{
			HasAccountsInPool: true,
			HasModelSupport:   false,
		},
	}

	t.Run("candidate_qos_429_replaces_404_with_retry_after", func(t *testing.T) {
		service.SetGatexRoutingEngine(&fakeRoutingEngineForFallback{fallbackModels: []string{"mock-flash"}})
		service.SetGatexQoSAdmitter(&fakeQoSAdmitter{
			switchFn: func(context.Context, service.GatexQoSAdmitRequest, func(), func(context.Context, string) error) (service.GatexQoSAdmitResult, error) {
				return service.GatexQoSAdmitResult{}, &service.GatexQoSError{
					Status:     http.StatusTooManyRequests,
					Code:       service.GatexQoSCodeTimeout,
					Message:    service.GatexQoSMessagePrefix + ": model concurrency busy",
					RetryAfter: 1,
				}
			},
		})

		ctx, st := service.EnsureGatexSlotState(service.WithGatexRequestedModel(context.Background(), "mock-pro"))
		st.SetOverflowFallback(true)

		w := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(w)
		c.Request = httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil).WithContext(ctx)

		apiKey := &service.APIKey{
			ID:      6,
			UserID:  1,
			GroupID: ptrInt64(2),
			Group:   &service.Group{ID: 2, Platform: service.PlatformOpenAI},
		}
		var state gatexCrossModelFallbackState
		_, ok := gatexTrySwitchCrossModelFallback(
			c, &state, apiKey, 1, "mock-pro", true,
			service.CompositeRouteEndpointChatCompletions, nil, nil, nil,
		)
		require.False(t, ok)

		cls := classifyNoAccountErrorFromGin(c, fd, apiKey, "mock-pro", "mock-pro", service.PlatformOpenAI)
		require.Equal(t, http.StatusTooManyRequests, cls.Status)
		require.Equal(t, service.GatexQoSCodeTimeout, cls.ErrType)
		require.False(t, cls.ModelNotFound)
		require.Contains(t, cls.Message, "model concurrency busy")
		require.Equal(t, "1", w.Header().Get("Retry-After"))
	})

	t.Run("overflow_fallback_without_qos_err_maps_404_to_503_no_capacity", func(t *testing.T) {
		service.SetGatexRoutingEngine(&fakeRoutingEngineForFallback{fallbackModels: []string{"mock-flash"}})
		service.SetGatexQoSAdmitter(nil)

		ctx, st := service.EnsureGatexSlotState(service.WithGatexRequestedModel(context.Background(), "mock-pro"))
		st.SetOverflowFallback(true)

		w := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(w)
		c.Request = httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil).WithContext(ctx)

		apiKey := &service.APIKey{
			ID:      6,
			UserID:  1,
			GroupID: ptrInt64(2),
			Group:   &service.Group{ID: 2, Platform: service.PlatformOpenAI},
		}
		cls := classifyNoAccountErrorFromGin(c, fd, apiKey, "mock-pro", "mock-pro", service.PlatformOpenAI)
		require.Equal(t, http.StatusServiceUnavailable, cls.Status)
		require.Equal(t, service.GatexQoSCodeNoCapacity, cls.ErrType)
		require.False(t, cls.ModelNotFound)
		require.Equal(t, "1", w.Header().Get("Retry-After"))
	})

	t.Run("unknown_or_case_mismatch_model_preserves_404", func(t *testing.T) {
		w := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(w)
		c.Request = httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil)

		apiKey := &service.APIKey{
			ID:      6,
			UserID:  1,
			GroupID: ptrInt64(2),
			Group:   &service.Group{ID: 2, Platform: service.PlatformOpenAI},
		}
		cls := classifyNoAccountErrorFromGin(c, fd, apiKey, "Mock-Flash", "Mock-Flash", service.PlatformOpenAI)
		require.Equal(t, http.StatusNotFound, cls.Status)
		require.Equal(t, "model_not_found", cls.ErrType)
		require.True(t, cls.ModelNotFound)
		require.Empty(t, w.Header().Get("Retry-After"))
	})
}

func TestGatexQoS_DegradedDoesNotEnforceSkipAccountWait(t *testing.T) {
	gin.SetMode(gin.TestMode)
	t.Cleanup(func() {
		service.SetGatexQoSAdmitter(nil)
		service.SetGatexRoutingEngine(nil)
	})

	service.SetGatexQoSAdmitter(&fakeQoSAdmitter{
		admitFn: func(context.Context, service.GatexQoSAdmitRequest) (service.GatexQoSAdmitResult, error) {
			return service.GatexQoSAdmitResult{
				Action:   service.GatexQoSActionAdmitted,
				Degraded: true,
				Release:  func() {},
			}, nil
		},
		switchFn: func(context.Context, service.GatexQoSAdmitRequest, func(), func(context.Context, string) error) (service.GatexQoSAdmitResult, error) {
			return service.GatexQoSAdmitResult{
				Action:   service.GatexQoSActionAdmitted,
				Degraded: true,
				Release:  func() {},
			}, nil
		},
	})

	helper := NewConcurrencyHelper(nil, SSEPingFormatComment, time.Second)

	// 1. Streaming / blocking admit on Degraded Fail-Open keeps execution release but leaves QoSEnforced=false.
	w1 := httptest.NewRecorder()
	c1, _ := gin.CreateTestContext(w1)
	c1.Request = httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil).WithContext(service.WithGatexRequestedModel(context.Background(), "m1"))
	started := false
	rel1, err := helper.AcquireUserSlotWithWait(c1, 10, 5, false, &started)
	require.NoError(t, err)
	require.NotNil(t, rel1)
	defer rel1()

	st1 := service.GatexSlotStateFromContext(c1.Request.Context())
	require.NotNil(t, st1)
	require.True(t, st1.QoSExecution())
	require.False(t, st1.QoSEnforced())
	require.False(t, service.GatexRoutingContextFromContext(c1.Request.Context()).QoSEnforced)

	// 2. Non-blocking TryAcquireUserSlotForAPIKey with Degraded=true also leaves QoSEnforced=false.
	ctx2 := service.WithGatexRequestedModel(context.Background(), "m1")
	rel2, acq2, err2 := helper.TryAcquireUserSlotForAPIKey(ctx2, 10, 5, 42)
	require.NoError(t, err2)
	require.True(t, acq2)
	require.NotNil(t, rel2)
	defer rel2()
	// Verify GatexRoutingContextFromContext when GatexSlotState was pre-attached on ctx.
	ctx2b, _ := service.EnsureGatexSlotState(service.WithGatexRequestedModel(context.Background(), "m1"))
	rel2b, acq2b, err2b := helper.TryAcquireUserSlotForAPIKey(ctx2b, 10, 5, 42)
	require.NoError(t, err2b)
	require.True(t, acq2b)
	defer rel2b()
	require.False(t, service.GatexRoutingContextFromContext(ctx2b).QoSEnforced)

	// 3. Cross-model switch from overflow-fallback (previously QoSEnforced=true) to Degraded=true clears QoSEnforced.
	service.SetGatexRoutingEngine(&fakeRoutingEngineForFallback{fallbackModels: []string{"m-fb"}})
	ctx3, st3 := service.EnsureGatexSlotState(service.WithGatexRequestedModel(context.Background(), "m1"))
	ctx3 = service.WithGatexQoSOverflowFallback(service.WithGatexQoSExecutionRelease(ctx3, true))
	require.True(t, st3.QoSEnforced())
	w3 := httptest.NewRecorder()
	c3, _ := gin.CreateTestContext(w3)
	c3.Request = httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil).WithContext(ctx3)
	apiKey := &service.APIKey{ID: 7, UserID: 10, Group: &service.Group{ID: 1, Platform: service.PlatformOpenAI}}
	var state gatexCrossModelFallbackState
	_, ok := gatexTrySwitchCrossModelFallback(c3, &state, apiKey, 10, "m1", false, service.CompositeRouteEndpointChatCompletions, nil, nil, nil)
	require.True(t, ok)
	require.False(t, service.GatexRoutingContextFromContext(c3.Request.Context()).QoSEnforced)
}

func TestGatexQoSErrorFolder_ZeroBlindSpotAndNonQoSUntouched(t *testing.T) {
	now := time.Unix(1_750_000_000, 0)
	folder := newQoSErrorFolder(5*time.Second, 3, 4096, func() time.Time { return now })

	// First 3 identical QoS 429s in 5s window are emitted verbatim (0 folded).
	for i := 0; i < 3; i++ {
		allow, folded := folder.allow(http.StatusTooManyRequests, 101, "deepseek-v4", service.GatexQoSCodeTimeout, service.GatexQoSMessagePrefix+": queue wait timeout")
		require.True(t, allow)
		require.Equal(t, int64(0), folded)
	}
	// Next 10 identical QoS 429s in the same 5s window are folded.
	for i := 0; i < 10; i++ {
		allow, folded := folder.allow(http.StatusTooManyRequests, 101, "deepseek-v4", service.GatexQoSCodeTimeout, service.GatexQoSMessagePrefix+": queue wait timeout")
		require.False(t, allow)
		require.Equal(t, int64(0), folded)
	}

	// Distinct API key keeps its own independent first-3 burst visibility.
	allowOther, foldedOther := folder.allow(http.StatusTooManyRequests, 102, "deepseek-v4", service.GatexQoSCodeTimeout, service.GatexQoSMessagePrefix+": queue wait timeout")
	require.True(t, allowOther)
	require.Equal(t, int64(0), foldedOther)

	// Crossing into the next 5s window emits the leading event annotated with folded count = 10.
	now = now.Add(5 * time.Second)
	allowNext, foldedNext := folder.allow(http.StatusTooManyRequests, 101, "deepseek-v4", service.GatexQoSCodeTimeout, service.GatexQoSMessagePrefix+": queue wait timeout")
	require.True(t, allowNext)
	require.Equal(t, int64(10), foldedNext)

	// Non-QoS errors (500, 503, 400, upstream 429) must NEVER be folded.
	for i := 0; i < 20; i++ {
		for _, tc := range []struct {
			status int
			code   string
			msg    string
		}{
			{http.StatusInternalServerError, "internal_error", "db boom"},
			{http.StatusServiceUnavailable, "no_available_accounts", "upstream unavailable"},
			{http.StatusTooManyRequests, "rate_limit_error", "upstream rate limited by openai"},
		} {
			allow, folded := folder.allow(tc.status, 101, "deepseek-v4", tc.code, tc.msg)
			require.True(t, allow)
			require.Equal(t, int64(0), folded)
		}
	}

	// New Phase 2 Milestone 1 QoS 429 codes must also be recognized as foldable.
	for _, c := range []string{service.GatexQoSCodeFailFast, service.GatexQoSCodeKeyLimit, service.GatexQoSCodeUserLimit} {
		require.True(t, isFoldableQoS429(http.StatusTooManyRequests, c, ""), c)
	}
	for _, path := range []string{"shadow_fail_fast", "shadow_user_would_block"} {
		tone, _, summary := gatexStage3PathStyle(path, nil)
		require.Equal(t, "warn", tone, path)
		require.NotEqual(t, "准入放行", summary, path)
	}
	toneFF, _, summaryFF := gatexStage3PathStyle("rejected_fail_fast", errors.New("boom"))
	require.Equal(t, "err", toneFF)
	require.Contains(t, summaryFF, "429")
	toneK, _, summaryK := gatexStage3PathStyle("rejected_l1_key_limit", errors.New("boom"))
	require.Equal(t, "err", toneK)
	require.Contains(t, summaryK, "Key")
	toneU, _, summaryU := gatexStage3PathStyle("rejected_l1_user_limit", errors.New("boom"))
	require.Equal(t, "err", toneU)
	require.Contains(t, summaryU, "用户")
}

func TestGatexLogUserSlotAcquireFailed_SkipsOpsSystemLogOnCanceled(t *testing.T) {
	core, logs := observer.New(zapcore.InfoLevel)
	reqLog := zap.New(core)

	gatexLogUserSlotAcquireFailed(reqLog, "openai.user_slot_acquire_failed", context.Canceled)
	gatexLogUserSlotAcquireFailed(reqLog, "openai.user_slot_acquire_failed", errors.New("unexpected redis boom"))

	entries := logs.All()
	require.Len(t, entries, 2)
	require.Equal(t, zapcore.InfoLevel, entries[0].Level)
	require.Equal(t, true, entries[0].ContextMap()[logger.OpsSystemLogSkipField])
	require.Equal(t, zapcore.WarnLevel, entries[1].Level)
	_, hasSkip := entries[1].ContextMap()[logger.OpsSystemLogSkipField]
	require.False(t, hasSkip)
}

func TestUsageRecordContext_CopiesImmutableQoSBillingSnapshot(t *testing.T) {
	parent, st := service.EnsureGatexSlotState(context.Background())
	st.SetQoSBilling(2, "realtime", 1.5, true)

	copied := usageRecordContext(parent, context.Background())
	// Mutate original mutable slot state AFTER snapshot copy (simulates cross-model switch or reuse).
	st.SetQoSBilling(3, "batch", 0.5, true)

	snap := service.GatexQoSBillingFromContext(copied)
	require.True(t, snap.Active)
	require.Equal(t, int64(2), snap.QueueID)
	require.Equal(t, "realtime", snap.QueueCode)
	require.Equal(t, 1.5, snap.BillingMultiplier)
	require.Equal(t, 1.5, service.GatexQoSBillingMultiplierFromContext(copied))

	// Inactive slot state is not copied.
	parentInactive, st2 := service.EnsureGatexSlotState(context.Background())
	st2.SetQoSBilling(0, "", 1.0, false)
	copiedInactive := usageRecordContext(parentInactive, context.Background())
	require.False(t, service.GatexQoSBillingFromContext(copiedInactive).Active)
	require.Equal(t, 1.0, service.GatexQoSBillingMultiplierFromContext(copiedInactive))
}

func TestApplyGatexQoSBillingToState_Edges(t *testing.T) {
	_, st := service.EnsureGatexSlotState(context.Background())

	applyGatexQoSBillingToState(st, service.GatexQoSAdmitResult{
		Action:            service.GatexQoSActionAdmitted,
		Path:              "direct_admit",
		BillingMultiplier: 1.5,
		Effective:         service.GatexQoSEffectiveContext{QueueID: 2, QueueCode: "realtime"},
	})
	require.True(t, st.QoSBilling().Active)
	require.Equal(t, 1.5, st.QoSBilling().BillingMultiplier)

	// Overflow fallback keeps the admitted queue's multiplier.
	applyGatexQoSBillingToState(st, service.GatexQoSAdmitResult{
		Action:            service.GatexQoSActionOverflowFallback,
		Path:              "overflow_fallback",
		BillingMultiplier: 0.5,
		Effective:         service.GatexQoSEffectiveContext{QueueID: 3, QueueCode: "batch"},
	})
	require.True(t, st.QoSBilling().Active)
	require.Equal(t, 0.5, st.QoSBilling().BillingMultiplier)

	// Passthrough / degraded / legacy reset active=false and 1.0x.
	for _, res := range []service.GatexQoSAdmitResult{
		{Action: service.GatexQoSActionAdmitted, Path: "passthrough", BillingMultiplier: 1.5, Effective: service.GatexQoSEffectiveContext{QueueID: 2}},
		{Action: service.GatexQoSActionAdmitted, Path: "unmanaged_passthrough", BillingMultiplier: 1.5, Effective: service.GatexQoSEffectiveContext{QueueID: 2}},
		{Action: service.GatexQoSActionAdmitted, Degraded: true, Path: "fail_open_degraded", BillingMultiplier: 1.5, Effective: service.GatexQoSEffectiveContext{QueueID: 2}},
		{Action: service.GatexQoSActionLegacy, Path: "legacy_off", BillingMultiplier: 1.5, Effective: service.GatexQoSEffectiveContext{QueueID: 2}},
	} {
		applyGatexQoSBillingToState(st, res)
		require.False(t, st.QoSBilling().Active, res.Path)
		require.Equal(t, 1.0, st.QoSBilling().BillingMultiplier, res.Path)
	}
}

func TestTryAcquireUserSlotForAPIKey_UsesGatexRequestedModelForNonCompositeWS(t *testing.T) {
	t.Cleanup(func() { service.SetGatexQoSAdmitter(nil) })

	cache := &qosStubCache{concurrencyCacheMock: &concurrencyCacheMock{}}
	helper := NewConcurrencyHelper(service.NewConcurrencyService(cache), SSEPingFormatNone, 0)

	var gotReq service.GatexQoSAdmitRequest
	service.SetGatexQoSAdmitter(&fakeQoSAdmitter{
		admitFn: func(_ context.Context, req service.GatexQoSAdmitRequest) (service.GatexQoSAdmitResult, error) {
			gotReq = req
			return service.GatexQoSAdmitResult{
				Action:            service.GatexQoSActionAdmitted,
				Path:              "direct_admit",
				BillingMultiplier: 1.5,
				Effective: service.GatexQoSEffectiveContext{
					QueueID:   2,
					QueueCode: "realtime",
				},
				Release: func() {},
			}, nil
		},
	})

	ctx, st := service.EnsureGatexSlotState(context.Background())
	ctx = service.WithGatexRequestedModel(ctx, "gpt-5")

	rel, acquired, err := helper.TryAcquireUserSlotForAPIKey(ctx, 10, 2, 55)
	require.NoError(t, err)
	require.True(t, acquired)
	require.NotNil(t, rel)
	t.Cleanup(rel)

	require.Equal(t, "gpt-5", gotReq.ModelCode)
	require.True(t, gotReq.NonBlocking)
	require.Equal(t, int64(55), gotReq.APIKeyID)

	billing := st.QoSBilling()
	require.True(t, billing.Active)
	require.Equal(t, int64(2), billing.QueueID)
	require.Equal(t, "realtime", billing.QueueCode)
	require.Equal(t, 1.5, billing.BillingMultiplier)

	copied := usageRecordContext(ctx, context.Background())
	require.Equal(t, 1.5, service.GatexQoSBillingMultiplierFromContext(copied))
}
