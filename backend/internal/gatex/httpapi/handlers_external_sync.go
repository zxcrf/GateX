package httpapi

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/Wei-Shaw/sub2api/internal/gatex/externalsync"
	"github.com/Wei-Shaw/sub2api/internal/pkg/response"
)

const (
	// ExternalSyncPath is the single machine-to-machine endpoint for delta and full sync.
	ExternalSyncPath = "/api/v1/external-sync"

	// HTTP-level error reason codes (aligned with external sync API spec v1.2).
	ReasonSyncInvalidRequest = "SYNC_INVALID_REQUEST"
	ReasonSyncUnauthorized   = "SYNC_UNAUTHORIZED"
	ReasonSyncDisabled       = "SYNC_DISABLED"
	ReasonSyncBodyTooLarge   = "SYNC_BODY_TOO_LARGE"
	ReasonSyncRateLimited    = "SYNC_RATE_LIMITED"
	ReasonServiceUnavailable = "SERVICE_UNAVAILABLE"

	keyExternalSyncSource ctxKey = "external_sync_source"
)

// ExternalSync is implemented by *externalsync.Service.
type ExternalSync interface {
	Authenticate(token string) (string, bool)
	Sync(ctx context.Context, source, requestID string, req externalsync.SyncRequest) (externalsync.SyncResponse, error)
}

// ExternalSyncRateAllower abstracts fixed-window rate limiting per sync source.
type ExternalSyncRateAllower interface {
	Allow(ctx context.Context, key string, limit int, window time.Duration) (allowed bool, retryAfter time.Duration, err error)
}

// NewExternalSyncRateLimit builds a per-source RPM middleware for POST /api/v1/external-sync.
// Redis errors fail open so a transient cache blip never drops account sync traffic.
func NewExternalSyncRateLimit(allower ExternalSyncRateAllower, rpm int) gin.HandlerFunc {
	if allower == nil || rpm <= 0 {
		return nil
	}
	return func(c *gin.Context) {
		source := strings.TrimSpace(c.GetString(string(keyExternalSyncSource)))
		if source == "" {
			source = c.ClientIP()
		}
		allowed, retryAfter, err := allower.Allow(c.Request.Context(), "gatex-external-sync:"+source, rpm, time.Minute)
		if err != nil {
			slog.Warn("externalsync: rate limit check failed, failing open", "source", source, "error", err)
			c.Next()
			return
		}
		if !allowed {
			secs := int64(retryAfter / time.Second)
			if retryAfter%time.Second > 0 {
				secs++
			}
			if secs < 1 {
				secs = 1
			}
			c.Header("Retry-After", strconv.FormatInt(secs, 10))
			failReason(c, http.StatusTooManyRequests, ReasonSyncRateLimited, "too many sync requests, please retry later")
			return
		}
		c.Next()
	}
}

func (a *API) registerExternalSync(r gin.IRouter) {
	if a.d.ExternalSync == nil {
		r.POST(ExternalSyncPath, NoStore(), func(c *gin.Context) {
			failReason(c, http.StatusNotFound, ReasonSyncDisabled, "external sync is disabled")
		})
		return
	}
	handlers := []gin.HandlerFunc{
		NoStore(),
		externalSyncGate(a.d.Ready),
		externalSyncBodyLimit(externalsync.MaxBodyBytes),
		externalSyncAuth(a.d.ExternalSync),
	}
	if a.d.ExternalSyncLimit != nil {
		handlers = append(handlers, a.d.ExternalSyncLimit)
	}
	handlers = append(handlers, a.handleExternalSync)
	r.POST(ExternalSyncPath, handlers...)
}

func externalSyncGate(ready func() error) gin.HandlerFunc {
	return func(c *gin.Context) {
		if ready != nil {
			if err := ready(); err != nil {
				failReason(c, http.StatusServiceUnavailable, ReasonServiceUnavailable, "service is not available")
				return
			}
		}
		c.Next()
	}
}

func externalSyncBodyLimit(max int64) gin.HandlerFunc {
	if max <= 0 {
		max = externalsync.MaxBodyBytes
	}
	return func(c *gin.Context) {
		if c.Request.ContentLength > max {
			failReason(c, http.StatusRequestEntityTooLarge, ReasonSyncBodyTooLarge, "request body too large")
			return
		}
		c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, max)
		c.Next()
	}
}

func externalSyncAuth(svc ExternalSync) gin.HandlerFunc {
	return func(c *gin.Context) {
		token, ok := bearerToken(c.GetHeader("Authorization"))
		if !ok || token == "" || len(token) > 512 {
			failReason(c, http.StatusUnauthorized, ReasonSyncUnauthorized, "invalid or missing sync token")
			return
		}
		source, matched := svc.Authenticate(token)
		if !matched {
			failReason(c, http.StatusUnauthorized, ReasonSyncUnauthorized, "invalid or missing sync token")
			return
		}
		c.Set(string(keyExternalSyncSource), source)
		c.Next()
	}
}

func (a *API) handleExternalSync(c *gin.Context) {
	var req externalsync.SyncRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		var tooBig *http.MaxBytesError
		if errors.As(err, &tooBig) {
			failReason(c, http.StatusRequestEntityTooLarge, ReasonSyncBodyTooLarge, "request body too large")
			return
		}
		failReason(c, http.StatusBadRequest, ReasonSyncInvalidRequest, "invalid request body")
		return
	}
	source := c.GetString(string(keyExternalSyncSource))
	reqID := strings.TrimSpace(c.GetHeader("X-Request-Id"))
	if reqID == "" {
		reqID = requestID(c)
	}
	res, err := a.d.ExternalSync.Sync(c.Request.Context(), source, reqID, req)
	if err != nil {
		var ie *externalsync.InvalidRequestError
		if errors.As(err, &ie) {
			c.AbortWithStatusJSON(http.StatusBadRequest, response.Response{
				Code:    http.StatusBadRequest,
				Message: ie.Message,
				Reason:  ReasonSyncInvalidRequest,
				Data:    gin.H{"field": ie.Field},
			})
			return
		}
		slog.Error("externalsync: sync failed", "source", source, "request_id", reqID, "error", err.Error())
		failReason(c, http.StatusInternalServerError, reasonInternal, "internal error")
		return
	}
	slog.Info("externalsync: batch completed",
		"audit", true,
		"source", res.Source,
		"mode", res.Mode,
		"total", res.Summary.Total,
		"succeeded", res.Summary.Succeeded,
		"failed", res.Summary.Failed,
		"elapsed_ms", res.ElapsedMS,
		"request_id", reqID,
	)
	response.Success(c, res)
}
