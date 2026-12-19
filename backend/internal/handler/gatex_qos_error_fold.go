package handler

import (
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/service"
)

const (
	gatexQoSErrorFoldWindow  = 5 * time.Second
	gatexQoSErrorFoldBurst   = 3
	gatexQoSErrorFoldMaxKeys = 4096
)

type qosErrorFoldKey struct {
	apiKeyID int64
	model    string
	code     string
}

type qosErrorFoldBucket struct {
	windowStart time.Time
	emitted     int
	suppressed  int64
}

type qosErrorFolder struct {
	mu      sync.Mutex
	window  time.Duration
	burst   int
	maxKeys int
	now     func() time.Time
	buckets map[qosErrorFoldKey]*qosErrorFoldBucket
}

func newQoSErrorFolder(window time.Duration, burst, maxKeys int, now func() time.Time) *qosErrorFolder {
	if window <= 0 {
		window = gatexQoSErrorFoldWindow
	}
	if burst <= 0 {
		burst = gatexQoSErrorFoldBurst
	}
	if maxKeys <= 0 {
		maxKeys = gatexQoSErrorFoldMaxKeys
	}
	if now == nil {
		now = time.Now
	}
	return &qosErrorFolder{
		window:  window,
		burst:   burst,
		maxKeys: maxKeys,
		now:     now,
		buckets: make(map[qosErrorFoldKey]*qosErrorFoldBucket),
	}
}

var globalQoSErrorFolder = newQoSErrorFolder(gatexQoSErrorFoldWindow, gatexQoSErrorFoldBurst, gatexQoSErrorFoldMaxKeys, time.Now)

func isFoldableQoS429(status int, code, message string) bool {
	if status != http.StatusTooManyRequests {
		return false
	}
	c := strings.TrimSpace(code)
	if c == service.GatexQoSCodeTimeout ||
		c == service.GatexQoSCodeQueueFull ||
		c == service.GatexQoSCodeFailFast ||
		c == service.GatexQoSCodeKeyLimit ||
		c == service.GatexQoSCodeUserLimit {
		return true
	}
	return strings.HasPrefix(strings.ToLower(strings.TrimSpace(message)), service.GatexQoSMessagePrefix)
}

func (f *qosErrorFolder) allow(status int, apiKeyID int64, model, code, message string) (allow bool, foldedPrior int64) {
	if f == nil || !isFoldableQoS429(status, code, message) {
		return true, 0
	}
	normCode := strings.ToLower(strings.TrimSpace(code))
	if normCode == "" {
		normCode = "qos_429"
	}
	key := qosErrorFoldKey{
		apiKeyID: apiKeyID,
		model:    strings.ToLower(strings.TrimSpace(model)),
		code:     normCode,
	}
	now := f.now()

	f.mu.Lock()
	defer f.mu.Unlock()

	b := f.buckets[key]
	if b == nil {
		if len(f.buckets) >= f.maxKeys {
			f.evictStaleLocked(now)
		}
		if len(f.buckets) >= f.maxKeys {
			return true, 0
		}
		f.buckets[key] = &qosErrorFoldBucket{
			windowStart: now,
			emitted:     1,
		}
		return true, 0
	}

	if now.Sub(b.windowStart) >= f.window {
		prior := b.suppressed
		b.windowStart = now
		b.emitted = 1
		b.suppressed = 0
		return true, prior
	}

	if b.emitted < f.burst {
		b.emitted++
		return true, 0
	}
	b.suppressed++
	return false, 0
}

func (f *qosErrorFolder) evictStaleLocked(now time.Time) {
	idleTTL := 4 * f.window
	hardTTL := 12 * f.window
	for k, b := range f.buckets {
		age := now.Sub(b.windowStart)
		if (age >= idleTTL && b.suppressed == 0) || age >= hardTTL {
			delete(f.buckets, k)
		}
	}
}

// gatexFoldQoSOpsErrorLog keeps ops_error_logs zero-blind-spot for normal QoS 429s
// (first 3 per 5s window per (apiKeyID, model, code)) while folding sustained flood
// bursts and reporting the folded count on the next window's leading entry.
func gatexFoldQoSOpsErrorLog(status int, apiKeyID int64, model, code, message string) (allow bool, foldedPrior int64) {
	return globalQoSErrorFolder.allow(status, apiKeyID, model, code, message)
}
