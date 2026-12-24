package handler

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"

	infraerrors "github.com/Wei-Shaw/sub2api/internal/pkg/errors"
	"github.com/Wei-Shaw/sub2api/internal/service"
)

const gatexRefusalMsg = "rate limit policy exceeded: API key tokens, 1000 per 3600s"

// GateX rate-limit refusals answer like upstream's RPM refusals (429,
// rate_limit_exceeded) with the exceeded window's own Retry-After.
func TestBillingErrorDetails_GatexRateLimited(t *testing.T) {
	refusal := infraerrors.New(http.StatusTooManyRequests, service.ErrGatexRateLimited.Reason, gatexRefusalMsg).
		WithMetadata(map[string]string{"retry_after": "1234"})
	for _, err := range []error{refusal, fmt.Errorf("wrapped: %w", refusal)} {
		status, code, msg, retryAfter := billingErrorDetails(err)
		require.Equal(t, http.StatusTooManyRequests, status)
		require.Equal(t, "rate_limit_exceeded", code)
		require.Equal(t, gatexRefusalMsg, msg)
		require.Equal(t, 1234, retryAfter)
	}
	_, _, _, retryAfter := billingErrorDetails(service.ErrGatexRateLimited)
	require.Equal(t, 1, retryAfter, "without metadata the client still backs off")
}

// The ops error log counts the refusals as local business limits (like
// upstream's RPM), not as provider failures.
func TestOpsClassifiesGatexRateLimitAsBusinessLimit(t *testing.T) {
	for _, msg := range []string{gatexRefusalMsg, "rate limit policy exceeded: member requests, 60 per 60s", service.GatexRateLimitMessagePrefix} {
		require.Equal(t, "request", classifyOpsPhase("rate_limit_error", msg, "rate_limit_exceeded"), msg)
		require.True(t, classifyOpsIsBusinessLimited("rate_limit_error", "request", "rate_limit_exceeded", http.StatusTooManyRequests, strings.ToLower(msg)), msg)
	}
	// An upstream 429 is still the provider's.
	require.Equal(t, "upstream", classifyOpsPhase("rate_limit_error", "upstream rate limit exceeded", "rate_limit_exceeded"))
}

func TestNormalizeOpsErrorType_RateLimitExceeded(t *testing.T) {
	require.Equal(t, "rate_limit_error", normalizeOpsErrorType("rate_limit_exceeded", ""))
	require.Equal(t, "rate_limit_error", normalizeOpsErrorType(" rate_limit_exceeded ", ""))
	require.Equal(t, "rate_limit_error", normalizeOpsErrorType("", "rate_limit_exceeded"))
	require.Equal(t, "rate_limit_error", normalizeOpsErrorType("unknown_type", "rate_limit_exceeded"))
	// Explicit known type keeps precedence (preserves existing api_error assertions).
	require.Equal(t, "api_error", normalizeOpsErrorType("api_error", "rate_limit_exceeded"))
}

func TestOpsErrorLoggerMiddleware_GatexRateLimitExceededClassifiedAsRateLimit(t *testing.T) {
	const msg = "rate limit policy exceeded: member tokens, 100000000 per 60s"
	refusal := infraerrors.New(http.StatusTooManyRequests, service.ErrGatexRateLimited.Reason, msg).
		WithMetadata(map[string]string{"retry_after": "30"})

	t.Run("openai/claude json shape", func(t *testing.T) {
		setupOpsErrorLogTestQueue(t, 1)
		gin.SetMode(gin.TestMode)
		ops := service.NewOpsService(nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil)
		router := gin.New()
		router.Use(OpsErrorLoggerMiddleware(ops))
		router.POST("/v1/chat/completions", func(c *gin.Context) {
			c.JSON(http.StatusTooManyRequests, gin.H{
				"error": gin.H{
					"type":    "rate_limit_exceeded",
					"message": msg,
				},
			})
		})

		router.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil))

		require.Equal(t, int64(1), OpsErrorLogQueueLength())
		entry := (<-opsErrorLogQueue).entry
		require.Equal(t, http.StatusTooManyRequests, entry.StatusCode)
		require.Equal(t, "rate_limit_error", entry.ErrorType)
		require.Equal(t, "request", entry.ErrorPhase)
		require.Equal(t, "client", entry.ErrorOwner)
		require.True(t, entry.IsBusinessLimited)
		require.Equal(t, "rate_limit", service.MapUserErrorCategory(entry.ErrorPhase, entry.ErrorType))
	})

	t.Run("google format via billingErrorDetails", func(t *testing.T) {
		entry := recordGoogleFormatOpsError(t, func(c *gin.Context) {
			status, code, message, _ := billingErrorDetails(refusal)
			googleErrorWithType(c, status, code, "", message)
		})
		require.Equal(t, http.StatusTooManyRequests, entry.StatusCode)
		require.Equal(t, "rate_limit_error", entry.ErrorType)
		require.Equal(t, "request", entry.ErrorPhase)
		require.Equal(t, "client", entry.ErrorOwner)
		require.True(t, entry.IsBusinessLimited)
		require.Equal(t, "rate_limit", service.MapUserErrorCategory(entry.ErrorPhase, entry.ErrorType))
	})

	t.Run("upstream 429 stays provider error", func(t *testing.T) {
		setupOpsErrorLogTestQueue(t, 1)
		gin.SetMode(gin.TestMode)
		ops := service.NewOpsService(nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil)
		router := gin.New()
		router.Use(OpsErrorLoggerMiddleware(ops))
		router.POST("/v1/chat/completions", func(c *gin.Context) {
			service.SetOpsUpstreamError(c, http.StatusTooManyRequests, "upstream rate limit", "")
			c.JSON(http.StatusTooManyRequests, gin.H{
				"error": gin.H{
					"type":    "rate_limit_exceeded",
					"message": "upstream rate limit",
				},
			})
		})

		router.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil))

		require.Equal(t, int64(1), OpsErrorLogQueueLength())
		entry := (<-opsErrorLogQueue).entry
		require.Equal(t, "rate_limit_error", entry.ErrorType)
		require.Equal(t, "upstream", entry.ErrorPhase)
		require.Equal(t, "provider", entry.ErrorOwner)
		require.False(t, entry.IsBusinessLimited)
	})
}
