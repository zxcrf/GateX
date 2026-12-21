package handler

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"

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

func gatexStage3PathStyle(path string, err error) (tone, pathTone, summaryPrefix string) {
	if err != nil {
		switch path {
		case "rejected_queue_full":
			return "err", "red", "队列已满拒载（429）"
		case "rejected_zero_capacity":
			return "err", "red", "无健康容量拒载（503）"
		case "rejected_l1_busy":
			return "err", "red", "单 Key 并发达上限（429）"
		case "rejected_busy":
			return "err", "red", "并发繁忙拒载（429）"
		case "rejected_timeout":
			return "err", "red", "排队超时拒载（429）"
		default:
			return "err", "red", "并发准入拒绝"
		}
	}
	switch path {
	case "direct_admit", "fast_admitted":
		return "ok", "green", "直接放行"
	case "passthrough", "unmanaged_passthrough":
		return "ok", "green", "模型直通放行"
	case "legacy_off", "empty_model_legacy":
		return "ok", "green", "并发排队未开启"
	case "shadow_pass", "shadow_unmanaged":
		return "ok", "green", "观察模式放行（仅统计不拦截）"
	case "queued_admit", "queued_admitted", "queued_l1_passthrough":
		return "warn", "amber", "排队后放行"
	case "overflow_fallback":
		return "warn", "amber", "主池满载切备源"
	case "fail_open_degraded":
		return "warn", "amber", "Redis 异常降级直通"
	case "shadow_would_wait", "shadow_queue_full", "shadow_zero_capacity", "shadow_key_would_block", "shadow_error":
		return "warn", "amber", "观察模式命中阈值（未拦截）"
	default:
		return "ok", "green", "准入放行"
	}
}

func recordGatexQoSTrace(ctx context.Context, res service.GatexQoSAdmitResult, err error, elapsedMs int64) {
	col := service.GatexCallTraceFromContext(ctx)
	if col == nil {
		return
	}
	var st3 *service.GatexTraceStage3
	var qe *service.GatexQoSError
	if err != nil && errors.As(err, &qe) && qe != nil {
		tone, pathTone, prefix := gatexStage3PathStyle(qe.Path, err)
		summary := prefix
		if qe.WaitMs > 0 {
			if qe.Rank > 0 {
				summary = fmt.Sprintf("%s（等待 %dms，第 %d 位）", prefix, qe.WaitMs, qe.Rank)
			} else {
				summary = fmt.Sprintf("%s（等待 %dms）", prefix, qe.WaitMs)
			}
		}
		path := qe.Path
		if path == "" {
			path = "rejected_qos"
		}
		st3 = &service.GatexTraceStage3{
			DurationMs:      elapsedMs,
			Tone:            tone,
			Summary:         summary,
			QueueID:         qe.Effective.QueueID,
			QueueCode:       qe.Effective.QueueCode,
			IsVIP:           qe.Effective.IsVIP,
			Mode:            qe.Mode,
			Level:           qe.Level,
			Path:            path,
			PathTone:        pathTone,
			WaitMs:          qe.WaitMs,
			MaxWaitMs:       int64(qe.MaxWaitSeconds) * 1000,
			Rank:            qe.Rank,
			QueueUsed:       qe.QueueUsed,
			QueueMinSlots:   qe.QueueMinSlots,
			QueueMaxSlots:   qe.QueueMaxSlots,
			PoolUsed:        qe.PoolUsed,
			PoolCapacity:    qe.PoolCapacity,
			HardReserveNote: qe.HardReserveNote,
			OverflowPolicy:  qe.OverflowPolicy,
			RejectKind:      qe.RejectKind,
		}
		col.SetStage3(st3)
		col.SetShortCircuit(fmt.Sprintf("第 3 步并发准入拒载（HTTP %d）：%s", qe.Status, qe.Message))
		return
	}
	if err != nil {
		st3 = &service.GatexTraceStage3{
			DurationMs: elapsedMs,
			Tone:       "err",
			Summary:    "排队期间客户端取消或上下文中止",
			Mode:       "enforce",
			Level:      "l2_model",
			Path:       "rejected_cancelled",
			PathTone:   "red",
			WaitMs:     elapsedMs,
			RejectKind: "cancelled",
		}
		col.SetStage3(st3)
		col.SetShortCircuit("第 3 步并发准入中止：" + err.Error())
		return
	}

	path := res.Path
	if path == "" {
		if res.Degraded {
			path = "fail_open_degraded"
		} else if res.Action == service.GatexQoSActionOverflowFallback {
			path = "overflow_fallback"
		} else if res.Action == service.GatexQoSActionLegacy {
			path = "legacy_off"
		} else {
			path = "direct_admit"
		}
	}
	mode := res.Mode
	if mode == "" {
		if res.Action == service.GatexQoSActionLegacy {
			mode = "off"
		} else {
			mode = "enforce"
		}
	}
	tone, pathTone, prefix := gatexStage3PathStyle(path, nil)
	summary := prefix
	if mode == "off" || path == "legacy_off" || path == "empty_model_legacy" {
		summary = "并发排队未开启"
	} else if res.WaitMs > 0 {
		if res.Rank > 0 {
			summary = fmt.Sprintf("排队 %dms 后放行（第 %d 位）", res.WaitMs, res.Rank)
		} else {
			summary = fmt.Sprintf("排队 %dms 后放行", res.WaitMs)
		}
		if res.Effective.QueueCode != "" {
			summary += " · 队列 " + res.Effective.QueueCode
		}
	} else if res.Effective.QueueCode != "" {
		summary = fmt.Sprintf("%s · 队列 %s", prefix, res.Effective.QueueCode)
	}
	st3 = &service.GatexTraceStage3{
		DurationMs:      elapsedMs,
		Tone:            tone,
		Summary:         summary,
		QueueID:         res.Effective.QueueID,
		QueueCode:       res.Effective.QueueCode,
		IsVIP:           res.Effective.IsVIP,
		Mode:            mode,
		Level:           res.Level,
		Path:            path,
		PathTone:        pathTone,
		WaitMs:          res.WaitMs,
		MaxWaitMs:       int64(res.MaxWaitSeconds) * 1000,
		Rank:            res.Rank,
		QueueUsed:       res.QueueUsed,
		QueueMinSlots:   res.QueueMinSlots,
		QueueMaxSlots:   res.QueueMaxSlots,
		PoolUsed:        res.PoolUsed,
		PoolCapacity:    res.PoolCapacity,
		HardReserveNote: res.HardReserveNote,
		OverflowPolicy:  res.OverflowPolicy,
		RejectKind:      res.RejectKind,
	}
	col.SetStage3(st3)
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

	admitStart := time.Now()
	res, err := admitter.Admit(ctx, service.GatexQoSAdmitRequest{
		NativeUserID:        userID,
		APIKeyID:            apiKeyID,
		ModelCode:           modelCode,
		IsStream:            isStream,
		NonBlocking:         false,
		SensitiveHardFilter: rc.SensitiveHardFilter,
		OnStreamPing:        onPing,
	})
	recordGatexQoSTrace(ctx, res, err, time.Since(admitStart).Milliseconds())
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
	lastBanner  string
	skippedNote []string
	// GATEX-HOOK: auto router fallback candidates occupy candidates[:autoCandidates].
	autoCandidates int
	autoSwitches   int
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
		// GATEX-HOOK: auto router fallback models come first, then the routing
		// engine's catalog fallbacks, de-duplicated case-insensitively.
		autoModels := service.GatexAutoFallbackModelsFromContext(c.Request.Context())
		var catalogModels []string
		if eng := service.LoadGatexRoutingEngine(); eng != nil {
			catalogModels = eng.ResolveFallbackModels(state.originModel, rc.PolicyID)
		}
		seen := make(map[string]struct{}, len(autoModels)+len(catalogModels))
		addCandidate := func(code string) bool {
			code = strings.TrimSpace(code)
			if code == "" || strings.EqualFold(code, state.originModel) {
				return false
			}
			key := strings.ToLower(code)
			if _, ok := seen[key]; ok {
				return false
			}
			seen[key] = struct{}{}
			state.candidates = append(state.candidates, code)
			return true
		}
		for _, code := range autoModels {
			if addCandidate(code) {
				state.autoCandidates++
			}
		}
		for _, code := range catalogModels {
			addCandidate(code)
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
		// GATEX-HOOK: cap auto-router cross-model switches at 2 per request
		// before the first response byte.
		isAutoCandidate := state.nextIdx-1 < state.autoCandidates
		if isAutoCandidate && state.autoSwitches >= 2 {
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
					state.skippedNote = append(state.skippedNote, fmt.Sprintf("%s (QoS拒载: %s)", cand, qe.Code))
				} else {
					state.skippedNote = append(state.skippedNote, fmt.Sprintf("%s (校验未通过)", cand))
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
		banner := fmt.Sprintf("原模型 %s 不可用/耗尽 → 跨模型回退至 %s", state.originModel, cand)
		if targetPlatform != "" {
			banner += " (" + targetPlatform + ")"
		}
		if len(state.skippedNote) > 0 {
			banner += " [已跳过: " + strings.Join(state.skippedNote, "; ") + "]"
			state.skippedNote = nil
		}
		state.lastBanner = banner
		if isAutoCandidate {
			state.autoSwitches++
		}
		return gatexCrossModelSwitchResult{
			Model:          cand,
			BodyModel:      bodyModel,
			TargetPlatform: targetPlatform,
		}, true
	}
	if len(state.skippedNote) > 0 {
		if col := service.GatexCallTraceFromContext(c.Request.Context()); col != nil {
			col.SetShortCircuit(fmt.Sprintf("跨模型回退候选均不可用 (%s)", strings.Join(state.skippedNote, "; ")))
		}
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
