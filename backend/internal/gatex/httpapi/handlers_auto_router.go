package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/Wei-Shaw/sub2api/internal/gatex/autorouter"
	"github.com/Wei-Shaw/sub2api/internal/pkg/response"
	"github.com/Wei-Shaw/sub2api/internal/server/middleware"
)

// AutoRouter is the runtime manager of the auto model router
// (*autorouter.Settings): the business-policy layer over the YAML base.
type AutoRouter interface {
	View(ctx context.Context) autorouter.View
	Update(ctx context.Context, db autorouter.DBConfig, expectedVersion int) (autorouter.UpdateResult, error)
}

// Audit actions of the auto-router endpoints.
const (
	AuditActionAutoRouterUpdate         = "gatex.auto_router.update"
	AuditActionAutoRouterTestClassifier = "gatex.auto_router.test_classifier"
)

const (
	classifierHealthTTL     = 30 * time.Second
	classifierHealthTimeout = time.Second
)

// classifierHealthDTO is the cached /healthz probe of the saved classifier URL.
type classifierHealthDTO struct {
	Status    string  `json:"status"`
	LatencyMS float64 `json:"latency_ms,omitempty"`
	CheckedAt string  `json:"checked_at,omitempty"`
	Error     string  `json:"error,omitempty"`
}

// classifierHealthCache caches the classifier /healthz probe. A cold or
// expired entry answers "unknown" and refreshes in the background so the
// console page never blocks on the decision service.
type classifierHealthCache struct {
	mu            sync.Mutex
	url           string
	status        classifierHealthDTO
	expires       time.Time
	refreshingURL string
	ttl           time.Duration
	timeout       time.Duration
}

func (c *classifierHealthCache) get(url string) classifierHealthDTO {
	return c.getWithAllowedHosts(url, nil)
}

func (c *classifierHealthCache) getWithAllowedHosts(url string, allowedHosts []string) classifierHealthDTO {
	url = strings.TrimSpace(url)
	if url == "" {
		return classifierHealthDTO{Status: "unconfigured"}
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.url != url {
		c.url = url
		c.status = classifierHealthDTO{Status: "unknown"}
		c.expires = time.Time{}
	}
	if time.Now().Before(c.expires) {
		return c.status
	}
	if c.refreshingURL != url {
		c.refreshingURL = url
		go c.refresh(url, allowedHosts)
	}
	return classifierHealthDTO{Status: "unknown"}
}

func (c *classifierHealthCache) refresh(url string, allowedHosts []string) {
	timeout := c.timeout
	if timeout <= 0 {
		timeout = classifierHealthTimeout
	}
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	start := time.Now()
	_, err := autorouter.ProbeHealthWithAllowedHosts(ctx, url, timeout, allowedHosts)
	latency := float64(time.Since(start).Microseconds()) / 1000.0
	dto := classifierHealthDTO{Status: "unhealthy", LatencyMS: latency, CheckedAt: time.Now().UTC().Format(time.RFC3339)}
	if err == nil {
		dto.Status = "healthy"
	} else {
		dto.Error = err.Error()
	}
	ttl := c.ttl
	if ttl <= 0 {
		ttl = classifierHealthTTL
	}
	c.mu.Lock()
	if c.url == url {
		c.status = dto
		c.expires = time.Now().Add(ttl)
	}
	if c.refreshingURL == url {
		c.refreshingURL = ""
	}
	c.mu.Unlock()
}

// autoRouterConfigDTO is the answer of GET /admin/auto-router/config.
type autoRouterConfigDTO struct {
	Config           autorouter.DBConfig `json:"config"`
	Source           string              `json:"source"`
	Version          int                 `json:"version"`
	Warnings         []string            `json:"warnings,omitempty"`
	ClassifierHealth classifierHealthDTO `json:"classifier_health"`
}

// autoRouterConfigInput is the body of PUT /admin/auto-router/config.
type autoRouterConfigInput struct {
	Config          autorouter.DBConfig `json:"config"`
	ExpectedVersion int                 `json:"expected_version"`
}

// autoRouterTestClassifierInput is the body of POST
// /admin/auto-router/test-classifier.
type autoRouterTestClassifierInput struct {
	URL       string `json:"url"`
	TimeoutMS int    `json:"timeout_ms"`
}

// autoRouterTestClassifierDTO is the answer of POST
// /admin/auto-router/test-classifier.
type autoRouterTestClassifierDTO struct {
	OK        bool    `json:"ok"`
	Status    string  `json:"status,omitempty"`
	Backend   string  `json:"backend,omitempty"`
	Model     string  `json:"model,omitempty"`
	LatencyMS float64 `json:"latency_ms"`
	Error     string  `json:"error,omitempty"`
}

// failAutoRouter renders a refused configuration as 400, a version conflict as
// 409 and a missing store as 503; anything else through the common mapper.
func failAutoRouter(c *gin.Context, err error) {
	var ie *autorouter.InvalidError
	if errors.As(err, &ie) {
		failReason(c, http.StatusBadRequest, ReasonInvalidRequest, ie.Field+": "+ie.Message)
		return
	}
	if errors.Is(err, autorouter.ErrVersionConflict) {
		failReason(c, http.StatusConflict, "GATEX_CONFIG_VERSION_CONFLICT", "the configuration was changed in the meantime; reload and try again")
		return
	}
	if errors.Is(err, autorouter.ErrNoStore) {
		failReason(c, http.StatusServiceUnavailable, ReasonUnavailable, "the auto router settings cannot be saved on this server")
		return
	}
	fail(c, err, nil)
}

// getAutoRouterConfig serves GET /admin/auto-router/config: the effective
// business-policy configuration, where it comes from, its version, the
// classifier health (cached, never blocking) and the sandbox agent switch.
func (a *API) getAutoRouterConfig(c *gin.Context) {
	v := a.d.AutoRouter.View(c.Request.Context())
	url := ""
	if v.Config.DecisionServiceURL != nil {
		url = *v.Config.DecisionServiceURL
	}
	response.Success(c, autoRouterConfigDTO{
		Config:           v.Config,
		Source:           v.Source,
		Version:          v.Version,
		Warnings:         v.Warnings,
		ClassifierHealth: a.autoRouterHealth.getWithAllowedHosts(url, v.AllowedHosts),
	})
}

// putAutoRouterConfig serves PUT /admin/auto-router/config: validate, persist
// with a compare-and-swap on expected_version and apply on this instance at
// once (the others follow within autorouter.PollInterval).
func (a *API) putAutoRouterConfig(c *gin.Context) {
	var in autoRouterConfigInput
	dec := json.NewDecoder(c.Request.Body)
	// An unknown field (a misspelt setting) is refused, not dropped: a PUT
	// replaces the whole business-policy layer.
	dec.DisallowUnknownFields()
	if err := dec.Decode(&in); err != nil {
		bindFailed(c, err)
		return
	}
	middleware.SetAuditAction(c, AuditActionAutoRouterUpdate)
	res, err := a.d.AutoRouter.Update(c.Request.Context(), in.Config, in.ExpectedVersion)
	if err != nil {
		failAutoRouter(c, err)
		return
	}
	subject, _ := middleware.GetAuthSubjectFromContext(c)
	slog.Info("gatex: auto router settings updated", "audit", true, "action", AuditActionAutoRouterUpdate,
		"actor_user_id", subject.UserID, "version", res.Version, "applied", res.Applied, "request_id", requestID(c))
	response.Success(c, res)
}

// testAutoRouterClassifier serves POST /admin/auto-router/test-classifier: it
// asks the given decision service URL for /healthz with the SSRF-safe client.
// An invalid URL or timeout is 400; an unreachable or refused target is a 200
// with ok false and the reason.
func (a *API) testAutoRouterClassifier(c *gin.Context) {
	var in autoRouterTestClassifierInput
	if !bindJSON(c, &in) {
		return
	}
	raw := strings.TrimSpace(in.URL)
	u, err := url.Parse(raw)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		failReason(c, http.StatusBadRequest, ReasonInvalidRequest, "url must be an http or https address")
		return
	}
	timeoutMS := in.TimeoutMS
	if timeoutMS < 50 || timeoutMS > 2000 {
		failReason(c, http.StatusBadRequest, ReasonInvalidRequest, "timeout_ms must be within [50, 2000]")
		return
	}
	middleware.SetAuditAction(c, AuditActionAutoRouterTestClassifier)
	start := time.Now()
	allowedHosts := a.d.AutoRouter.View(c.Request.Context()).AllowedHosts
	h, err := autorouter.ProbeHealthWithAllowedHosts(c.Request.Context(), raw, time.Duration(timeoutMS)*time.Millisecond, allowedHosts)
	latency := float64(time.Since(start).Microseconds()) / 1000.0
	if err != nil {
		response.Success(c, autoRouterTestClassifierDTO{OK: false, LatencyMS: latency, Error: err.Error()})
		return
	}
	response.Success(c, autoRouterTestClassifierDTO{OK: true, Status: h.Status, Backend: h.Backend, Model: h.Model, LatencyMS: latency})
}
