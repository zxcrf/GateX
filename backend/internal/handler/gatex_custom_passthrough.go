package handler

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"time"

	pkghttputil "github.com/Wei-Shaw/sub2api/internal/pkg/httputil"
	"github.com/Wei-Shaw/sub2api/internal/pkg/ip"
	"github.com/Wei-Shaw/sub2api/internal/pkg/logger"
	middleware2 "github.com/Wei-Shaw/sub2api/internal/server/middleware"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
	"go.uber.org/zap"
)

// GatexFixedPassthroughRoute starts a fixed-path passthrough call (a path from
// gatex.fixed_passthrough.routes): the configured model becomes the route's
// "model" parameter, which the group allowlist (member model grants), the
// composite route and CustomPassthrough read, and the inbound endpoint is the
// path itself. It runs after InboundEndpointMiddleware, whose substring rules
// would take a private path such as /qwen3/v1/embeddings for a standard entry.
func GatexFixedPassthroughRoute(path, model string) gin.HandlerFunc {
	return func(c *gin.Context) {
		c.Params = append(c.Params, gin.Param{Key: "model", Value: model})
		c.Set(ctxKeyInboundEndpoint, path)
		c.Next()
	}
}

// CustomPassthrough serves a private-protocol model at its fixed path
// (GatexFixedPassthroughRoute sets the model; the body goes to the account's
// base URL, the full service address).
//
// The API key and the model grants are checked as for every gateway entry
// (GatexFixedPassthroughCaller chose the key); then the request goes to an account of the group that holds the
// model and has the passthrough capability, unchanged, and the upstream answer
// comes back unchanged. Each forwarded call leaves one usage row at zero cost:
// no price applies, no balance is checked, no content audit runs, and the
// request log keeps metadata only (reqlog body-denied route).
func (h *OpenAIGatewayHandler) CustomPassthrough(c *gin.Context) {
	streamStarted := false
	requestStart := time.Now()

	apiKey, ok := middleware2.GetAPIKeyFromContext(c)
	if !ok {
		h.errorResponse(c, http.StatusUnauthorized, "authentication_error", "Invalid API key")
		return
	}
	subject, ok := middleware2.GetAuthSubjectFromContext(c)
	if !ok {
		h.errorResponse(c, http.StatusInternalServerError, "api_error", "User context not found")
		return
	}
	model := strings.TrimSpace(c.Param("model"))
	if model == "" {
		h.errorResponse(c, http.StatusBadRequest, "invalid_request_error", "model is required")
		return
	}
	subpath := c.Param("path")
	reqLog := requestLogger(
		c,
		"handler.openai_gateway.custom_passthrough",
		zap.Int64("user_id", subject.UserID),
		zap.Int64("api_key_id", apiKey.ID),
		zap.Any("group_id", apiKey.GroupID),
		zap.String("model", model),
	)
	if !h.ensureResponsesDependencies(c, reqLog) {
		return
	}
	if !compositeTargetPlatformAllowed(c, apiKey, model, service.PlatformOpenAI) {
		h.errorResponse(c, http.StatusNotFound, "not_found_error", "Model \""+model+"\" is not available for passthrough")
		return
	}

	var body []byte
	if c.Request.Body != nil && c.Request.Body != http.NoBody {
		read, err := pkghttputil.ReadRequestBodyWithPrealloc(c.Request)
		if err != nil {
			if handleRequestBodyReadError(c, reqLog, err) {
				return
			}
			status, message := requestBodyReadFailure(reqLog, c.Request, err)
			h.errorResponse(c, status, "invalid_request_error", message)
			return
		}
		body = read
	}

	// A composite route may point the public name at another account-side name.
	selectionModel := model
	if upstream, ok := service.ResolvedUpstreamModelFromContext(c.Request.Context()); ok && strings.TrimSpace(upstream) != "" {
		selectionModel = strings.TrimSpace(upstream)
	}
	setOpsRequestContext(c, model, false)
	setOpsEndpointContext(c, selectionModel, int16(service.RequestTypeSync))
	subscription, _ := middleware2.GetSubscriptionFromContext(c)
	service.SetOpsLatencyMs(c, service.OpsAuthLatencyMsKey, time.Since(requestStart).Milliseconds())

	userReleaseFunc, acquired := h.acquireResponsesUserSlot(c, subject.UserID, subject.Concurrency, false, &streamStarted, reqLog)
	if !acquired {
		return
	}
	if userReleaseFunc != nil {
		defer userReleaseFunc()
	}

	failedAccountIDs := make(map[int64]struct{})
	var lastFailoverErr *service.UpstreamFailoverError
	switchCount := 0
	maxAccountSwitches := h.maxAccountSwitches
	if maxAccountSwitches <= 0 {
		maxAccountSwitches = 3
	}
	routingStart := time.Now()
	for {
		selection, _, err := h.gatewayService.SelectAccountWithSchedulerForCapability(
			c.Request.Context(),
			apiKey.GroupID,
			"",
			"",
			selectionModel,
			failedAccountIDs,
			service.OpenAIUpstreamTransportHTTPSSE,
			service.OpenAIEndpointCapabilityPassthrough,
			false,
			false,
			false,
			service.PlatformOpenAI,
		)
		if err != nil || selection == nil || selection.Account == nil {
			if failoverClientGone(c) {
				return
			}
			if lastFailoverErr != nil {
				h.handleFailoverExhausted(c, lastFailoverErr, false)
				return
			}
			reqLog.Warn("custom_passthrough.account_select_failed", zap.Error(err))
			cls := classifyNoAccountErrorFromGin(c, h.gatewayService, apiKey, model, selectionModel, service.PlatformOpenAI)
			if !cls.ModelNotFound {
				markOpsRoutingCapacityLimited(c)
			}
			h.errorResponse(c, cls.Status, cls.ErrType, cls.Message)
			return
		}
		account := selection.Account
		setOpsSelectedAccount(c, account.ID, account.Platform)

		accountReleaseFunc, slotResult := h.acquireResponsesAccountSlot(c, apiKey.GroupID, "", selection, false, &streamStarted, reqLog)
		if slotResult == openAISlotAcquireProfitVetoed {
			failedAccountIDs[account.ID] = struct{}{}
			continue
		}
		if slotResult != openAISlotAcquireOK {
			return
		}
		service.SetOpsLatencyMs(c, service.OpsRoutingLatencyMsKey, time.Since(routingStart).Milliseconds())

		writerSizeBeforeForward := c.Writer.Size()
		result, err := func() (*service.OpenAIForwardResult, error) {
			defer func() {
				if accountReleaseFunc != nil {
					accountReleaseFunc()
				}
			}()
			return h.gatewayService.ForwardCustomPassthrough(c.Request.Context(), c, account, model, subpath, body)
		}()
		if err != nil {
			h.gatewayService.ReportOpenAIAccountScheduleResult(account, selectionModel, false, nil, err)
			var failoverErr *service.UpstreamFailoverError
			if errors.As(err, &failoverErr) && c.Writer.Size() == writerSizeBeforeForward {
				if failoverClientGone(c) {
					return
				}
				failedAccountIDs[account.ID] = struct{}{}
				lastFailoverErr = failoverErr
				if switchCount >= maxAccountSwitches {
					h.handleFailoverExhausted(c, failoverErr, false)
					return
				}
				switchCount++
				reqLog.Warn("custom_passthrough.upstream_failover_switching",
					zap.Int64("account_id", account.ID),
					zap.Int("switch_count", switchCount),
				)
				continue
			}
			if c.Writer.Size() == writerSizeBeforeForward {
				status := http.StatusBadGateway
				if errors.Is(err, service.ErrCustomPassthroughPath) {
					status = http.StatusBadRequest
				}
				h.errorResponse(c, status, "upstream_error", "Upstream request failed")
			}
			reqLog.Warn("custom_passthrough.forward_failed", zap.Int64("account_id", account.ID), zap.Error(err))
			return
		}

		h.gatewayService.ReportOpenAIAccountScheduleResult(account, selectionModel, true, nil)
		h.recordCustomPassthroughUsage(c, apiKey, account, subscription, model, body, result)
		return
	}
}

// recordCustomPassthroughUsage writes the zero-cost usage row of one forwarded
// passthrough call (RecordOnly: no price is looked up).
func (h *OpenAIGatewayHandler) recordCustomPassthroughUsage(
	c *gin.Context,
	apiKey *service.APIKey,
	account *service.Account,
	subscription *service.UserSubscription,
	model string,
	body []byte,
	result *service.OpenAIForwardResult,
) {
	userAgent := c.GetHeader("User-Agent")
	clientIP := ip.GetClientIP(c)
	inboundEndpoint := GetInboundEndpoint(c)
	upstreamEndpoint := GetUpstreamEndpoint(c, account.Platform)
	quotaPlatform := service.QuotaPlatform(c.Request.Context(), apiKey)
	sessionID := service.ExtractClientSessionID(c)
	requestPayloadHash := service.HashUsageRequestPayload(body)
	channelUsageFields := clientRequestedUsageFields(c, service.ChannelMappingResult{}, model, result.UpstreamModel)
	h.submitMandatoryUsageRecordTask(c.Request.Context(), func(ctx context.Context) {
		if err := h.gatewayService.RecordUsage(ctx, &service.OpenAIRecordUsageInput{
			Result:             result,
			APIKey:             apiKey,
			User:               apiKey.User,
			Account:            account,
			Subscription:       subscription,
			InboundEndpoint:    inboundEndpoint,
			UpstreamEndpoint:   upstreamEndpoint,
			UserAgent:          userAgent,
			IPAddress:          clientIP,
			RequestPayloadHash: requestPayloadHash,
			APIKeyService:      h.apiKeyService,
			QuotaPlatform:      quotaPlatform,
			SessionID:          sessionID,
			RecordOnly:         true,
			ChannelUsageFields: channelUsageFields,
		}); err != nil {
			logger.L().With(
				zap.String("component", "handler.openai_gateway.custom_passthrough"),
				zap.Int64("api_key_id", apiKey.ID),
				zap.String("model", model),
				zap.Int64("account_id", account.ID),
			).Error("custom_passthrough.record_usage_failed", zap.Error(err))
		}
	})
}
