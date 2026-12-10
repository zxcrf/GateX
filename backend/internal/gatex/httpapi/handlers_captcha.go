package httpapi

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/Wei-Shaw/sub2api/internal/gatex/authsvc"
	"github.com/Wei-Shaw/sub2api/internal/gatex/logincaptcha"
	"github.com/Wei-Shaw/sub2api/internal/pkg/response"
	"github.com/Wei-Shaw/sub2api/internal/server/middleware"
	"github.com/Wei-Shaw/sub2api/internal/util/logredact"
)

// Reasons of the built-in login CAPTCHA (gatex.login_captcha = math).
const (
	ReasonCaptchaRequired    = "GATEX_CAPTCHA_REQUIRED"
	ReasonCaptchaInvalid     = "GATEX_CAPTCHA_INVALID"
	ReasonCaptchaRateLimited = "GATEX_CAPTCHA_RATE_LIMITED"
	ReasonCaptchaDisabled    = "GATEX_CAPTCHA_DISABLED"
	ReasonCaptchaUnavailable = "GATEX_CAPTCHA_UNAVAILABLE"
)

// MathCaptcha is the built-in arithmetic login CAPTCHA (*logincaptcha.Service).
type MathCaptcha interface {
	Create(ctx context.Context, clientIP string) (*logincaptcha.Challenge, error)
	Verify(ctx context.Context, id, answer string) error
	Expire() time.Duration
}

// captchaFail answers with the error body of the CAPTCHA endpoints; metadata.type
// is the AIStack error type (captcha_required, invalid_captcha, ...).
func captchaFail(c *gin.Context, status int, reason, typ, msg string) {
	c.AbortWithStatusJSON(status, response.Response{Code: status, Message: msg, Reason: reason, Metadata: map[string]string{"type": typ}})
}

// clientIP is the throttle key of the trusted client address: the one the
// session binding and the audit log use, never a raw header.
func clientIP(c *gin.Context) (string, bool) {
	ip, err := authsvc.NormalizeClientIP(middleware.SecurityClientIP(c))
	if err != nil {
		fail(c, fmt.Errorf("client ip: %w", err), nil)
		return "", false
	}
	return ip, true
}

type captchaOptionsDTO struct {
	Provider      string            `json:"provider"`
	Required      bool              `json:"required"`
	ExpireSeconds int64             `json:"expire_seconds,omitempty"`
	SiteKey       string            `json:"site_key,omitempty"`
	Extra         map[string]string `json:"extra,omitempty"`
}

// loginOptions tells the login page whether to render a CAPTCHA before the first
// attempt. Public, no side effects.
func (a *API) loginOptions(c *gin.Context) {
	if a.d.MathCaptcha != nil {
		response.Success(c, a.loginOptionsDTO(captchaOptionsDTO{Provider: "math", Required: true, ExpireSeconds: int64(a.d.MathCaptcha.Expire().Seconds())}))
		return
	}
	info := a.d.Captcha.Info(c.Request.Context())
	provider := info.Provider
	if provider == "" {
		provider = "none"
	}
	// With a challenge provider the CAPTCHA is demanded only under failure
	// pressure (403 GATEX_CHALLENGE_REQUIRED), never up front.
	response.Success(c, a.loginOptionsDTO(captchaOptionsDTO{Provider: provider, SiteKey: info.SiteKey, Extra: info.Extra}))
}

// loginOptionsDTO adds shared_session: the sign-in is shared with AIStack, so
// the browser may already have one.
func (a *API) loginOptionsDTO(captcha captchaOptionsDTO) gin.H {
	h := gin.H{"captcha": captcha}
	if a.d.SharedSession != nil {
		h["shared_session"] = true
	}
	return h
}

type captchaDTO struct {
	CaptchaID string `json:"captcha_id"`
	Image     string `json:"image"`
	ExpiresIn int64  `json:"expires_in"`
}

// createCaptcha issues one single-use arithmetic challenge (math mode only).
func (a *API) createCaptcha(c *gin.Context) {
	if a.d.MathCaptcha == nil {
		captchaFail(c, http.StatusNotFound, ReasonCaptchaDisabled, "captcha_disabled", "the built-in CAPTCHA is not enabled")
		return
	}
	ip, ok := clientIP(c)
	if !ok {
		return
	}
	ch, err := a.d.MathCaptcha.Create(c.Request.Context(), ip)
	var limited *logincaptcha.RateLimitedError
	switch {
	case errors.As(err, &limited):
		c.Header("Retry-After", strconv.Itoa(max(1, int(limited.RetryAfter.Round(time.Second).Seconds()))))
		captchaFail(c, http.StatusTooManyRequests, ReasonCaptchaRateLimited, "captcha_rate_limited", "too many CAPTCHA requests, try again later")
		return
	case err != nil:
		logCaptchaUnavailable(c, "create", err)
		captchaFail(c, http.StatusServiceUnavailable, ReasonCaptchaUnavailable, "captcha_unavailable", "the CAPTCHA is temporarily unavailable")
		return
	}
	response.Created(c, captchaDTO{CaptchaID: ch.ID, Image: ch.Image, ExpiresIn: int64(ch.ExpiresIn.Seconds())})
}

// verifyMathCaptcha spends the challenge of a login request. It runs before the
// password check and a failure is NOT counted as a login failure (otherwise a
// wrong CAPTCHA could lock someone else's (email, IP) pair out).
func (a *API) verifyMathCaptcha(c *gin.Context, id, answer string) bool {
	err := a.d.MathCaptcha.Verify(c.Request.Context(), strings.TrimSpace(id), answer)
	switch {
	case err == nil:
		return true
	case errors.Is(err, logincaptcha.ErrRequired):
		captchaFail(c, http.StatusBadRequest, ReasonCaptchaRequired, "captcha_required", "complete the CAPTCHA first")
	case errors.Is(err, logincaptcha.ErrInvalid):
		captchaFail(c, http.StatusBadRequest, ReasonCaptchaInvalid, "invalid_captcha", "the CAPTCHA is wrong or has expired")
	default:
		logCaptchaUnavailable(c, "verify", err)
		captchaFail(c, http.StatusServiceUnavailable, ReasonCaptchaUnavailable, "captcha_unavailable", "the CAPTCHA is temporarily unavailable")
	}
	return false
}

// logCaptchaUnavailable logs a store/render failure of the CAPTCHA. Only the
// error is logged, never the challenge id or the answer.
func logCaptchaUnavailable(c *gin.Context, op string, err error) {
	slog.Warn("gatex: login captcha unavailable", "op", op, "request_id", requestID(c), "route", c.FullPath(),
		"error", logredact.RedactText(err.Error()))
}
