package autorouter

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"strings"
	"sync"
	"time"
)

// Scores is one classifier response.
type Scores struct {
	Values    map[string]float64
	Truncated bool
	LatencyMS float64
	Backend   string
}

// Classifier scores a prompt.
type Classifier interface {
	Classify(ctx context.Context, text string) (Scores, error)
}

// ErrClassifierUnavailable is returned when the circuit breaker is open.
var ErrClassifierUnavailable = errors.New("autorouter: classifier unavailable")

const (
	classifyMaxHeadTokens      = 126
	classifyMaxTailTokens      = 382
	maxClassifierResponseBytes = 1 << 20
)

type classifyRequest struct {
	Text          string `json:"text"`
	MaxHeadTokens int    `json:"max_head_tokens"`
	MaxTailTokens int    `json:"max_tail_tokens"`
}

type classifyResponse struct {
	Scores    map[string]float64 `json:"scores"`
	Truncated bool               `json:"truncated"`
	LatencyMS float64            `json:"latency_ms"`
	Backend   string             `json:"backend"`
}

// HTTPClassifier calls the decision service over HTTP.
type HTTPClassifier struct {
	url    string
	client *http.Client
}

// NewHTTPClassifier builds a classifier for cfg. A nil client gets the
// keep-alive SSRF-safe classifier client with cfg.DecisionTimeout.
func NewHTTPClassifier(cfg Config, client *http.Client) *HTTPClassifier {
	if client == nil {
		client = NewClassifierHTTPClient(cfg.DecisionTimeout, cfg.DecisionServiceAllowedHosts)
	}
	path := cfg.DecisionPath
	if path == "" {
		path = "/v1/classify"
	}
	if !strings.HasPrefix(path, "/") {
		path = "/" + path
	}
	base := strings.TrimRight(cfg.DecisionServiceURL, "/")
	return &HTTPClassifier{url: base + path, client: client}
}

// Classify posts text to the decision service and parses the 17 scores.
func (c *HTTPClassifier) Classify(ctx context.Context, text string) (Scores, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	payload, err := json.Marshal(classifyRequest{
		Text:          text,
		MaxHeadTokens: classifyMaxHeadTokens,
		MaxTailTokens: classifyMaxTailTokens,
	})
	if err != nil {
		return Scores{}, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.url, bytes.NewReader(payload))
	if err != nil {
		return Scores{}, err
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := c.client.Do(req)
	if err != nil {
		return Scores{}, err
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
		return Scores{}, fmt.Errorf("autorouter: classifier status %d", resp.StatusCode)
	}
	var out classifyResponse
	if err := json.NewDecoder(io.LimitReader(resp.Body, maxClassifierResponseBytes)).Decode(&out); err != nil {
		return Scores{}, fmt.Errorf("autorouter: classifier response: %w", err)
	}
	if len(out.Scores) == 0 {
		return Scores{}, errors.New("autorouter: classifier response has no scores")
	}
	return Scores{
		Values:    out.Scores,
		Truncated: out.Truncated,
		LatencyMS: out.LatencyMS,
		Backend:   out.Backend,
	}, nil
}

// Breaker is the classifier circuit breaker. The module keeps one instance
// alive across configuration hot reloads so a settings change does not reset
// the classifier's failure history.
type Breaker struct {
	mu               sync.Mutex
	cfg              BreakerConfig
	failures         int
	openUntil        time.Time
	halfOpenInFlight int
}

func newBreaker(cfg BreakerConfig) *Breaker {
	if cfg.Failures < 1 {
		cfg.Failures = 5
	}
	if cfg.OpenFor <= 0 {
		cfg.OpenFor = 10 * time.Second
	}
	if cfg.HalfOpenMax < 1 {
		cfg.HalfOpenMax = 1
	}
	return &Breaker{cfg: cfg}
}

// NewBreaker returns a classifier circuit breaker with the given config. The
// module keeps one instance alive across configuration hot reloads.
func NewBreaker(cfg BreakerConfig) *Breaker { return newBreaker(cfg) }

// allow reports whether a classifier call may proceed at now. In the
// half-open state it admits at most HalfOpenMax concurrent probes.
func (b *Breaker) allow(now time.Time) bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.openUntil.IsZero() {
		return true
	}
	if now.Before(b.openUntil) {
		return false
	}
	if b.halfOpenInFlight >= b.cfg.HalfOpenMax {
		return false
	}
	b.halfOpenInFlight++
	return true
}

// success closes the breaker. A late success while the breaker is still open
// is ignored.
func (b *Breaker) success(now time.Time) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if !b.openUntil.IsZero() && now.Before(b.openUntil) {
		return
	}
	b.failures = 0
	b.openUntil = time.Time{}
	b.halfOpenInFlight = 0
}

// failure records a failed call. A failed half-open probe reopens the breaker.
func (b *Breaker) failure(now time.Time) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if !b.openUntil.IsZero() {
		if now.Before(b.openUntil) {
			// Already open; ignore late failures.
			return
		}
		// A half-open probe failed: reopen.
		b.openUntil = now.Add(b.cfg.OpenFor)
		b.halfOpenInFlight = 0
		return
	}
	b.failures++
	if b.failures >= b.cfg.Failures {
		b.openUntil = now.Add(b.cfg.OpenFor)
		b.failures = 0
		b.halfOpenInFlight = 0
	}
}

func isTimeout(err error) bool {
	if errors.Is(err, context.DeadlineExceeded) {
		return true
	}
	var ne net.Error
	return errors.As(err, &ne) && ne.Timeout()
}
