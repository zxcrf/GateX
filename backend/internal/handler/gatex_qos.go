package handler

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"

	"github.com/gin-gonic/gin"
	"go.uber.org/zap"

	"github.com/Wei-Shaw/sub2api/internal/pkg/ctxkey"
	"github.com/Wei-Shaw/sub2api/internal/pkg/logger"
	middleware2 "github.com/Wei-Shaw/sub2api/internal/server/middleware"
	"github.com/Wei-Shaw/sub2api/internal/service"
)

func gatexLogUserSlotAcquireFailed(reqLog *zap.Logger, msg string, err error) {
	if reqLog == nil {
		return
	}
	if errors.Is(err, context.Canceled) {
		reqLog.Info(msg, zap.Error(err), zap.Bool(logger.OpsSystemLogSkipField, true))
		return
	}
	if status, _, _, _, _, ok := service.GatexQoSErrorDetails(err); ok && status == http.StatusTooManyRequests {
		reqLog.Info(msg, zap.Error(err), zap.Bool(logger.OpsSystemLogSkipField, true))
		return
	}
	reqLog.Warn(msg, zap.Error(err))
}

type gatexQoSSkipInnerKey struct{}

func withGatexQoSSkipInner(ctx context.Context) context.Context {
	if ctx == nil {
		ctx = context.Background()
	}
	return context.WithValue(ctx, gatexQoSSkipInnerKey{}, true)
}

func isGatexQoSSkipInner(ctx context.Context) bool {
	if ctx == nil {
		return false
	}
	v, _ := ctx.Value(gatexQoSSkipInnerKey{}).(bool)
	return v
}

func gatexResolveModelCode(c *gin.Context, ctx context.Context) string {
	if ctx != nil {
		if m, ok := service.RequestedPublicModelFromContext(ctx); ok && strings.TrimSpace(m) != "" {
			return strings.TrimSpace(m)
		}
		if m := strings.TrimSpace(service.GatexRequestedModelFromContext(ctx)); m != "" {
			return m
		}
		if m, _ := ctx.Value(ctxkey.Model).(string); strings.TrimSpace(m) != "" {
			return strings.TrimSpace(m)
		}
	}
	if c != nil {
		if m := strings.TrimSpace(c.GetString(opsModelKey)); m != "" {
			return m
		}
	}
	return ""
}

func gatexResolveAPIKeyID(c *gin.Context, ctx context.Context) int64 {
	if c != nil {
		if apiKey, ok := middleware2.GetAPIKeyFromContext(c); ok && apiKey != nil && apiKey.ID > 0 {
			return apiKey.ID
		}
	}
	return service.GatexAPIKeyIDFromContext(ctx)
}

func applyGatexEffectiveToState(st *service.GatexRequestSlotState, eff service.GatexQoSEffectiveContext) {
	if st == nil {
		return
	}
	if eff.PolicyID > 0 {
		st.SetPolicyID(eff.PolicyID)
	}
	if eff.IsVIP {
		st.SetVIP(true)
	}
}

func gatexAcquireUserSlotWithWait(h *ConcurrencyHelper, c *gin.Context, userID int64, isStream bool, streamStarted *bool) (func(), error, bool) {
	admitter := service.LoadGatexQoSAdmitter()
	if admitter == nil || c == nil || c.Request == nil {
		return nil, nil, false
	}

	origCtx := c.Request.Context()
	ctx, st := service.EnsureGatexSlotState(origCtx)
	if ctx != origCtx {
		c.Request = c.Request.WithContext(ctx)
	}

	apiKeyID := gatexResolveAPIKeyID(c, ctx)
	if apiKeyID > 0 {
		st.SetAPIKeyID(apiKeyID)
	}
	modelCode := gatexResolveModelCode(c, ctx)
	rc := service.GatexRoutingContextFromContext(ctx)

	var onPing func() error
	if isStream && h != nil && h.pingFormat != SSEPingFormatNone && c.Writer != nil {
		onPing = func() error {
			flusher, ok := c.Writer.(http.Flusher)
			if !ok {
				return fmt.Errorf("streaming not supported")
			}
			if streamStarted == nil || !*streamStarted {
				c.Header("Content-Type", "text/event-stream")
				c.Header("Cache-Control", "no-cache")
				c.Header("Connection", "keep-alive")
				c.Header("X-Accel-Buffering", "no")
				if streamStarted != nil {
					*streamStarted = true
				}
			}
			written, err := fmt.Fprint(c.Writer, string(h.pingFormat))
			if err != nil {
				return err
			}
			recordGatewayStreamHeartbeat(c, written)
			flusher.Flush()
			return nil
		}
	}

	res, err := admitter.Admit(ctx, service.GatexQoSAdmitRequest{
		NativeUserID:        userID,
		APIKeyID:            apiKeyID,
		ModelCode:           modelCode,
		IsStream:            isStream,
		NonBlocking:         false,
		SensitiveHardFilter: rc.SensitiveHardFilter,
		OnStreamPing:        onPing,
	})
	if err != nil {
		if _, _, _, _, retryAfter, ok := service.GatexQoSErrorDetails(err); ok && retryAfter > 0 && (streamStarted == nil || !*streamStarted) {
			c.Header("Retry-After", strconv.Itoa(retryAfter))
		}
		return nil, err, true
	}

	applyGatexEffectiveToState(st, res.Effective)

	switch res.Action {
	case service.GatexQoSActionLegacy:
		// Prevent inner h.TryAcquireUserSlot inside acquireUserSlotWithWaitTimeout from
		// re-invoking QoS (e.g. double counting shadow metrics).
		c.Request = c.Request.WithContext(withGatexQoSSkipInner(c.Request.Context()))
		return nil, nil, false
	case service.GatexQoSActionAdmitted:
		st.SetQoSExecution(true)
		st.SetQoSEnforced(!res.Degraded)
		c.Request = c.Request.WithContext(service.WithGatexQoSExecutionRelease(c.Request.Context(), true))
		return res.Release, nil, true
	case service.GatexQoSActionOverflowFallback:
		st.SetQoSExecution(true)
		st.SetQoSEnforced(true)
		st.SetOverflowFallback(true)
		ctx2 := service.WithGatexQoSExecutionRelease(c.Request.Context(), true)
		ctx2 = service.WithGatexQoSOverflowFallback(ctx2)
		c.Request = c.Request.WithContext(ctx2)
		return res.Release, nil, true
	default:
		return nil, nil, false
	}
}

func gatexTryAcquireUserSlot(ctx context.Context, userID, apiKeyID int64) (func(), bool, error, bool) {
	if isGatexQoSSkipInner(ctx) {
		return nil, false, nil, false
	}
	admitter := service.LoadGatexQoSAdmitter()
	if admitter == nil {
		return nil, false, nil, false
	}
	if apiKeyID <= 0 {
		apiKeyID = service.GatexAPIKeyIDFromContext(ctx)
	}
	modelCode := gatexResolveModelCode(nil, ctx)
	rc := service.GatexRoutingContextFromContext(ctx)

	res, err := admitter.Admit(ctx, service.GatexQoSAdmitRequest{
		NativeUserID:        userID,
		APIKeyID:            apiKeyID,
		ModelCode:           modelCode,
		IsStream:            false,
		NonBlocking:         true,
		SensitiveHardFilter: rc.SensitiveHardFilter,
	})
	if err != nil {
		if status, _, _, _, _, ok := service.GatexQoSErrorDetails(err); ok && status == http.StatusTooManyRequests {
			return nil, false, nil, true
		}
		return nil, false, err, true
	}
	st := service.GatexSlotStateFromContext(ctx)
	applyGatexEffectiveToState(st, res.Effective)

	switch res.Action {
	case service.GatexQoSActionLegacy:
		return nil, false, nil, false
	case service.GatexQoSActionAdmitted:
		if st != nil {
			st.SetQoSExecution(true)
			st.SetQoSEnforced(!res.Degraded)
		}
		return res.Release, true, nil, true
	case service.GatexQoSActionOverflowFallback:
		if st != nil {
			st.SetQoSExecution(true)
			st.SetQoSEnforced(true)
			st.SetOverflowFallback(true)
		}
		return res.Release, true, nil, true
	default:
		return nil, false, nil, false
	}
}

type gatexCrossModelFallbackState struct {
	originModel string
	candidates  []string
	nextIdx     int
	loaded      bool
}

type gatexCrossModelSwitchResult struct {
	Model          string
	BodyModel      string
	TargetPlatform string
}

func gatexTrySwitchCrossModelFallback(
	c *gin.Context,
	state *gatexCrossModelFallbackState,
	apiKey *service.APIKey,
	userID int64,
	originModel string,
	isStream bool,
	endpoint string,
	allowPlatform func(string) bool,
	resolveComposite func(context.Context, int64, string, string) (service.CompositeRouteDecision, error),
	userReleaseFunc *func(),
) (gatexCrossModelSwitchResult, bool) {
	if c == nil || c.Request == nil || apiKey == nil || state == nil {
		return gatexCrossModelSwitchResult{}, false
	}
	if c.Writer != nil && c.Writer.Size() > 0 && !gatewayStreamHasOnlyHeartbeats(c) {
		return gatexCrossModelSwitchResult{}, false
	}
	rc := service.GatexRoutingContextFromContext(c.Request.Context())
	if !state.loaded {
		state.loaded = true
		state.originModel = strings.TrimSpace(originModel)
		if eng := service.LoadGatexRoutingEngine(); eng != nil {
			state.candidates = eng.ResolveFallbackModels(state.originModel, rc.PolicyID)
		}
	}
	isComposite := apiKey.Group != nil && apiKey.Group.Platform == service.PlatformComposite
	admitter := service.LoadGatexQoSAdmitter()

	for state.nextIdx < len(state.candidates) {
		cand := strings.TrimSpace(state.candidates[state.nextIdx])
		state.nextIdx++
		if cand == "" || strings.EqualFold(cand, state.originModel) {
			continue
		}

		var decision service.CompositeRouteDecision
		targetPlatform := ""
		if isComposite {
			if resolveComposite != nil && apiKey.Group != nil {
				var err error
				decision, err = resolveComposite(c.Request.Context(), apiKey.Group.ID, cand, endpoint)
				if err != nil || decision.OAuthAmbiguous() {
					continue
				}
			}
			if decision.Matched {
				targetPlatform = strings.TrimSpace(decision.TargetPlatform)
			} else if detected, ok := service.DetectModelPlatform(cand); ok {
				targetPlatform = detected
			} else {
				continue
			}
		} else if apiKey.Group != nil {
			targetPlatform = apiKey.Group.Platform
		}
		if allowPlatform != nil && targetPlatform != "" && !allowPlatform(targetPlatform) {
			continue
		}

		allowCheck := func(_ context.Context, target string) error {
			if apiKey.Group != nil && apiKey.Group.ModelAllowlistEnabled() && !apiKey.Group.ModelAllowlist.Allows(target) {
				return fmt.Errorf("model %q is not in caller allowlist", target)
			}
			return nil
		}

		ctx := c.Request.Context()
		var st *service.GatexRequestSlotState
		if admitter != nil {
			ctx, st = service.EnsureGatexSlotState(ctx)
			c.Request = c.Request.WithContext(ctx)
			var prevRel func()
			if st.QoSExecution() && userReleaseFunc != nil && *userReleaseFunc != nil {
				prevRel = *userReleaseFunc
				*userReleaseFunc = nil
			}
			res, err := admitter.SwitchModelSlot(ctx, service.GatexQoSAdmitRequest{
				NativeUserID:        userID,
				APIKeyID:            apiKey.ID,
				ModelCode:           cand,
				IsStream:            isStream,
				NonBlocking:         true,
				SensitiveHardFilter: rc.SensitiveHardFilter,
			}, prevRel, allowCheck)
			if err != nil {
				var qe *service.GatexQoSError
				if errors.As(err, &qe) && qe != nil {
					st.SetLastFallbackQoSErr(qe)
				}
				continue
			}
			st.SetLastFallbackQoSErr(nil)
			applyGatexEffectiveToState(st, res.Effective)
			switch res.Action {
			case service.GatexQoSActionAdmitted:
				if userReleaseFunc != nil && *userReleaseFunc != nil {
					(*userReleaseFunc)()
					*userReleaseFunc = nil
				}
				st.SetQoSExecution(true)
				st.SetQoSEnforced(!res.Degraded)
				st.SetOverflowFallback(false)
				ctx = service.WithGatexQoSExecutionRelease(ctx, true)
				ctx = service.ClearGatexQoSOverflowFallback(ctx)
				if res.Release != nil && userReleaseFunc != nil {
					*userReleaseFunc = wrapReleaseOnDone(ctx, res.Release)
				}
			case service.GatexQoSActionOverflowFallback:
				if userReleaseFunc != nil && *userReleaseFunc != nil {
					(*userReleaseFunc)()
					*userReleaseFunc = nil
				}
				st.SetQoSExecution(true)
				st.SetQoSEnforced(true)
				st.SetOverflowFallback(true)
				ctx = service.WithGatexQoSExecutionRelease(ctx, true)
				ctx = service.WithGatexQoSOverflowFallback(ctx)
				if res.Release != nil && userReleaseFunc != nil {
					*userReleaseFunc = wrapReleaseOnDone(ctx, res.Release)
				}
			default: // GatexQoSActionLegacy
				st.SetQoSExecution(false)
				st.SetQoSEnforced(false)
				st.SetOverflowFallback(false)
				ctx = service.WithGatexQoSExecutionRelease(ctx, false)
				ctx = service.ClearGatexQoSOverflowFallback(ctx)
			}
		} else {
			if err := allowCheck(ctx, cand); err != nil {
				continue
			}
		}

		if isComposite {
			ctx = service.WithGatexFallbackCompositeContext(ctx, cand, targetPlatform, decision)
		}
		ctx = service.WithGatexRequestedModel(ctx, cand)
		c.Request = c.Request.WithContext(ctx)
		setOpsRequestContext(c, cand, isStream)

		bodyModel := cand
		if decision.Matched && strings.TrimSpace(decision.UpstreamModel) != "" {
			bodyModel = strings.TrimSpace(decision.UpstreamModel)
		}
		return gatexCrossModelSwitchResult{
			Model:          cand,
			BodyModel:      bodyModel,
			TargetPlatform: targetPlatform,
		}, true
	}
	return gatexCrossModelSwitchResult{}, false
}

// gatexClassifyNoAccountError overrides a misleading 404 model_not_found when
// the request entered via QoS zero-capacity fallback or had all cross-model
// fallback candidates rejected by QoS admission.
func gatexClassifyNoAccountError(c *gin.Context, fallback noAccountErrorClassification) noAccountErrorClassification {
	if c == nil || c.Request == nil {
		return fallback
	}
	st := service.GatexSlotStateFromContext(c.Request.Context())
	if st == nil {
		return fallback
	}
	if qe := st.LastFallbackQoSErr(); qe != nil {
		status := qe.Status
		if status <= 0 {
			status = http.StatusTooManyRequests
		}
		errType := strings.TrimSpace(qe.Code)
		if errType == "" {
			errType = "rate_limit_error"
		}
		if qe.RetryAfter > 0 && c.Writer != nil && !c.Writer.Written() {
			c.Header("Retry-After", strconv.Itoa(qe.RetryAfter))
		}
		return noAccountErrorClassification{
			Status:        status,
			ErrType:       errType,
			Message:       qe.Message,
			ModelNotFound: false,
		}
	}
	if st.OverflowFallback() && fallback.ModelNotFound {
		if c.Writer != nil && !c.Writer.Written() {
			c.Header("Retry-After", "1")
		}
		return noAccountErrorClassification{
			Status:        http.StatusServiceUnavailable,
			ErrType:       service.GatexQoSCodeNoCapacity,
			Message:       service.GatexQoSMessagePrefix + ": no healthy capacity or available fallback for requested model",
			ModelNotFound: false,
		}
	}
	return fallback
}
