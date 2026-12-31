package logmirror

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net"
	"net/http"
	"slices"
	"strconv"
	"sync"
	"sync/atomic"
	"time"
)

// AIStack's repository/body_log_mirror_reloadable.go.

const (
	// PollInterval is how often every instance reads the runtime setting.
	PollInterval = 15 * time.Second
	// swapDrain bounds how long a replaced writer may take to write its queue.
	swapDrain = 5 * time.Second
	// loadTimeout bounds one read of the setting.
	loadTimeout = 3 * time.Second
	// testTimeout bounds one connectivity check.
	testTimeout   = 5 * time.Second
	testBodyLimit = 64 << 10
)

// Store persists the runtime setting (one JSON value).
type Store interface {
	// Get returns the value; ok is false when there is none.
	Get(ctx context.Context) (value string, ok bool, err error)
	Set(ctx context.Context, value string) error
	Delete(ctx context.Context) error
}

// ErrStoreUnavailable: the runtime setting cannot be saved on this server.
var ErrStoreUnavailable = errors.New("logmirror: the settings store is unavailable")

// Mirror is resident in the gateway. The deployment configuration and the
// runtime setting decide its current output; every instance polls the
// setting, switches to a new writer when the effective configuration changes
// and drains the old one in the background, bounded, without ever blocking the
// request path.
type Mirror struct {
	base  Config
	store Store
	log   *slog.Logger
	poll  time.Duration

	current atomic.Pointer[esWriter]
	// inflight is the budget held by captured bodies and metadata until the
	// writer has encoded them (Config.InflightBudgetBytes).
	inflight atomic.Int64
	// stats are this process's drops (budget, queue, stop) and failed writes,
	// shared by every writer it has run.
	stats counters

	// storeMu serialises a read or write of the setting with its apply, so a
	// poll that read the row before a PUT/DELETE cannot apply the old value
	// after it. Lock order: storeMu, then applyMu.
	storeMu    sync.Mutex
	applyMu    sync.Mutex
	appliedKey string
	source     atomic.Value // string
	lastRaw    string
	started    bool

	stopOnce sync.Once
	stopCh   chan struct{}
	pollDone chan struct{}
	retired  sync.WaitGroup

	lastLoadWarn atomic.Int64
}

// New builds the mirror. An unusable deployment configuration is logged
// (without credentials) and leaves the deployment side off; the console can
// still enable it with its own URLs unless the deployment carries credentials.
// store may be nil: the console can then only read the state.
func New(cfg Config, store Store, log *slog.Logger) *Mirror {
	if log == nil {
		log = slog.Default()
	}
	if err := cfg.validate(); err != nil {
		log.Error("gatex: the log mirror deployment configuration is unusable; its deployment side stays off", "error", err)
		cfg.Enabled = false
		cfg.URLs = []string{}
		d := DefaultConfig()
		// Keep the sizes usable for a runtime setting.
		cfg.IndexPrefix, cfg.Timezone, cfg.RouteNameTemplate = d.IndexPrefix, d.Timezone, d.RouteNameTemplate
		_ = cfg.validate()
	}
	if cfg.InsecureSkipVerify {
		log.Warn("gatex: log mirror TLS verification is off (gatex.log_mirror.insecure_skip_verify)")
	}
	if cfg.RawCredentials {
		log.Warn("gatex: the log mirror writes API keys and auth headers in clear (gatex.log_mirror.raw_credentials)")
	}
	m := &Mirror{base: cfg, store: store, log: log, poll: PollInterval, stopCh: make(chan struct{}), pollDone: make(chan struct{})}
	m.source.Store(SourceDeployment)
	return m
}

// SetPollInterval changes the poll period (tests). It must be called before Start.
func (m *Mirror) SetPollInterval(d time.Duration) { m.poll = d }

// Start applies the current setting and starts the poll. A setting that
// cannot be read at startup leaves the output off until a poll reads it: the
// deployment configuration must not override an administrator's "off".
func (m *Mirror) Start(ctx context.Context) {
	m.applyMu.Lock()
	m.started = true
	m.applyMu.Unlock()
	lctx, cancel := context.WithTimeout(ctx, loadTimeout)
	if err := m.reload(lctx); err != nil {
		m.log.Warn("gatex: log mirror runtime setting unavailable at startup; output off until it can be read", "error", err)
	}
	cancel()
	if m.store != nil && m.poll > 0 {
		go m.pollLoop()
	} else {
		close(m.pollDone)
	}
}

func (m *Mirror) pollLoop() {
	defer close(m.pollDone)
	ticker := time.NewTicker(m.poll)
	defer ticker.Stop()
	for {
		select {
		case <-m.stopCh:
			return
		case <-ticker.C:
			ctx, cancel := context.WithTimeout(context.Background(), loadTimeout)
			if err := m.reload(ctx); err != nil {
				now := time.Now().UnixNano()
				if prev := m.lastLoadWarn.Load(); now-prev >= int64(warnEvery) && m.lastLoadWarn.CompareAndSwap(prev, now) {
					m.log.Warn("gatex: log mirror runtime setting reload failed; keeping the current output", "error", err)
				}
			}
			cancel()
		}
	}
}

// reload reads the setting. A read failure or an invalid value keeps the
// current output (it does not fall back to the deployment configuration).
func (m *Mirror) reload(ctx context.Context) error {
	if m.store == nil {
		m.apply(nil, "")
		return nil
	}
	m.storeMu.Lock()
	defer m.storeMu.Unlock()
	raw, ok, err := m.store.Get(ctx)
	if err != nil {
		return err
	}
	if !ok {
		m.apply(nil, "")
		return nil
	}
	m.applyMu.Lock()
	unchanged := raw == m.lastRaw && m.appliedKey != ""
	m.applyMu.Unlock()
	if unchanged {
		return nil
	}
	rt, err := parseRuntime(raw)
	if err != nil {
		return err
	}
	if err := m.checkURLsAllowed(rt); err != nil {
		return err
	}
	m.apply(&rt, raw)
	return nil
}

func parseRuntime(raw string) (Runtime, error) {
	var rt Runtime
	if err := json.Unmarshal([]byte(raw), &rt); err != nil {
		return rt, errors.New("logmirror: the stored runtime setting is not valid JSON")
	}
	rt = NormalizeRuntime(rt)
	return rt, ValidateRuntime(rt)
}

func (m *Mirror) urlsLocked() bool { return m.base.hasCredentials() }

// checkURLsAllowed: while the deployment carries credentials the console
// cannot point the output at another host.
func (m *Mirror) checkURLsAllowed(rt Runtime) error {
	if !m.urlsLocked() || len(rt.URLs) == 0 || slices.Equal(rt.URLs, m.base.URLs) {
		return nil
	}
	return invalid("URLS_LOCKED", "urls are locked because credentials are configured in the deployment configuration")
}

// effective merges the runtime setting into the deployment configuration.
func (m *Mirror) effective(rt *Runtime) Config {
	cfg := m.base
	if rt == nil {
		return cfg
	}
	cfg.Enabled = rt.Enabled
	if len(rt.URLs) > 0 || !m.urlsLocked() {
		cfg.URLs = rt.URLs
	}
	cfg.IndexPrefix = rt.IndexPrefix
	cfg.Timezone = rt.Timezone
	cfg.RouteNameTemplate = rt.RouteNameTemplate
	return cfg
}

func configKey(cfg Config) string {
	payload, _ := json.Marshal(struct {
		Enabled  bool
		URLs     []string
		Prefix   string
		Timezone string
		Route    string
	}{cfg.Enabled, cfg.URLs, cfg.IndexPrefix, cfg.Timezone, cfg.RouteNameTemplate})
	return string(payload)
}

// apply switches to the effective configuration of rt (nil: the deployment
// configuration). A replaced writer is drained in the background.
func (m *Mirror) apply(rt *Runtime, raw string) {
	m.applyMu.Lock()
	defer m.applyMu.Unlock()
	m.lastRaw = raw
	source := SourceDeployment
	if rt != nil {
		source = SourceRuntime
	}
	m.source.Store(source)
	if !m.started {
		return
	}

	cfg := m.effective(rt)
	key := configKey(cfg)
	if key == m.appliedKey {
		return
	}
	var next *esWriter
	if cfg.Enabled {
		built, err := newESWriter(m.writerSettings(cfg), m.release, &m.stats, m.log)
		if err != nil {
			m.log.Error("gatex: the log mirror could not start; output off", "error", err)
		} else {
			next = built
		}
	}
	m.appliedKey = key
	if old := m.current.Swap(next); old != nil {
		m.retired.Add(1)
		go func() {
			defer m.retired.Done()
			old.stopWithin(swapDrain)
		}()
	}
	m.log.Info("gatex: log mirror applied", "source", source, "enabled", next != nil, "urls", len(cfg.URLs), "index_prefix", cfg.IndexPrefix)
}

func (m *Mirror) writerSettings(cfg Config) writerSettings {
	return writerSettings{
		urls: cfg.URLs, indexPrefix: cfg.IndexPrefix, loc: loadLocation(cfg.Timezone), routeNameTemplate: cfg.RouteNameTemplate,
		rawCredentials: cfg.RawCredentials, authorization: cfg.authorization(),
		insecure: cfg.InsecureSkipVerify, queueSize: cfg.QueueSize, batchSize: cfg.BatchSize,
		flushInterval: cfg.FlushInterval, timeout: cfg.Timeout,
	}
}

// Active reports whether documents are being written on this instance.
func (m *Mirror) Active() bool { return m != nil && m.current.Load() != nil }

// Stop ends the poll and writes what is queued, bounded by ctx.
func (m *Mirror) Stop(ctx context.Context) {
	if m == nil {
		return
	}
	m.stopOnce.Do(func() {
		m.applyMu.Lock()
		started := m.started
		m.started = false
		m.applyMu.Unlock()
		if !started {
			return
		}
		close(m.stopCh)
		<-m.pollDone
		limit := swapDrain
		if dl, ok := ctx.Deadline(); ok {
			limit = max(time.Until(dl), time.Millisecond)
		}
		if old := m.current.Swap(nil); old != nil {
			old.stopWithin(limit)
		}
		done := make(chan struct{})
		go func() {
			m.retired.Wait()
			close(done)
		}()
		select {
		case <-done:
		case <-ctx.Done():
		}
	})
}

// EffectiveConfig returns the configuration currently in effect on this
// instance (the runtime setting merged over the deployment configuration),
// credentials included. In-process callers only: never log or return it.
func (m *Mirror) EffectiveConfig() Config {
	m.applyMu.Lock()
	raw := m.lastRaw
	m.applyMu.Unlock()
	source, _ := m.source.Load().(string)
	var rt *Runtime
	if source == SourceRuntime && raw != "" {
		if parsed, err := parseRuntime(raw); err == nil {
			rt = &parsed
		}
	}
	return m.effective(rt)
}

// View returns the effective settings, the deployment-only ones and the state
// of this instance.
func (m *Mirror) View(context.Context) (View, error) {
	m.applyMu.Lock()
	raw := m.lastRaw
	m.applyMu.Unlock()
	source, _ := m.source.Load().(string)
	var rt *Runtime
	if source == SourceRuntime && raw != "" {
		if parsed, err := parseRuntime(raw); err == nil {
			rt = &parsed
		}
	}
	cfg := m.effective(rt)
	view := View{
		Source: source,
		Runtime: Runtime{
			Enabled:           cfg.Enabled,
			URLs:              append([]string{}, cfg.URLs...),
			IndexPrefix:       cfg.IndexPrefix,
			Timezone:          cfg.Timezone,
			RouteNameTemplate: cfg.RouteNameTemplate,
		},
		Deployment: DeploymentInfo{
			RawCredentials:     m.base.RawCredentials,
			AuthMode:           m.base.authMode(),
			InsecureSkipVerify: m.base.InsecureSkipVerify,
			URLsLocked:         m.urlsLocked(),
		},
		// Status is this instance's: the one answering the request. The
		// counters are the process's, retired writers included.
		Status: Status{URLs: []string{}, Dropped: m.stats.dropped.Load(), Failures: m.stats.failures.Load()},
	}
	if w := m.current.Load(); w != nil {
		view.Status.Active = true
		view.Status.URLs = append([]string{}, w.cfg.urls...)
	}
	return view, nil
}

// Update saves the setting and applies it on this instance at once; the
// others follow within PollInterval.
func (m *Mirror) Update(ctx context.Context, rt Runtime) (View, error) {
	rt = NormalizeRuntime(rt)
	if err := ValidateRuntime(rt); err != nil {
		return View{}, err
	}
	if err := m.checkURLsAllowed(rt); err != nil {
		return View{}, err
	}
	if m.store == nil {
		return View{}, ErrStoreUnavailable
	}
	payload, err := json.Marshal(rt)
	if err != nil {
		return View{}, err
	}
	m.storeMu.Lock()
	if err := m.store.Set(ctx, string(payload)); err != nil {
		m.storeMu.Unlock()
		return View{}, err
	}
	m.apply(&rt, string(payload))
	m.storeMu.Unlock()
	return m.View(ctx)
}

// Reset deletes the setting: the deployment configuration applies again.
func (m *Mirror) Reset(ctx context.Context) (View, error) {
	if m.store == nil {
		return View{}, ErrStoreUnavailable
	}
	m.storeMu.Lock()
	if err := m.store.Delete(ctx); err != nil {
		m.storeMu.Unlock()
		return View{}, err
	}
	m.apply(nil, "")
	m.storeMu.Unlock()
	return m.View(ctx)
}

// Test asks every URL for its version (GET /). The deployment credentials go
// only to deployment URLs; redirects are not followed; the answer's body is
// never handed back. No URL given (an empty list): the deployment URLs, the
// only ones the deployment credentials go to (the console sends that while
// the URLs are locked).
func (m *Mirror) Test(ctx context.Context, urls []string) ([]TestResult, error) {
	urls = NormalizeURLs(urls)
	if len(urls) == 0 {
		urls = append(urls, m.base.URLs...)
	}
	if len(urls) == 0 {
		return nil, invalid("URLS_REQUIRED", "no urls to test: none given and none in the deployment configuration")
	}
	if len(urls) > MaxURLs {
		return nil, invalid("TOO_MANY_URLS", "too many urls")
	}
	for _, raw := range urls {
		if err := ValidateURL(raw); err != nil {
			return nil, err
		}
	}
	client := newHTTPClient(m.base.InsecureSkipVerify, testTimeout)
	defer client.CloseIdleConnections()

	results := make([]TestResult, len(urls))
	var wg sync.WaitGroup
	for i, target := range urls {
		wg.Add(1)
		go func(i int, target string) {
			defer wg.Done()
			results[i] = m.testOne(ctx, client, target)
		}(i, target)
	}
	wg.Wait()
	return results, nil
}

func (m *Mirror) testOne(ctx context.Context, client *http.Client, target string) TestResult {
	result := TestResult{URL: target}
	ctx, cancel := context.WithTimeout(ctx, testTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, target+"/", nil)
	if err != nil {
		result.Error = "invalid_url"
		return result
	}
	if auth := m.base.authorization(); auth != "" && slices.Contains(m.base.URLs, target) {
		req.Header.Set("Authorization", auth)
	}
	resp, err := client.Do(req)
	if err != nil {
		var netErr net.Error
		if errors.Is(err, context.DeadlineExceeded) || (errors.As(err, &netErr) && netErr.Timeout()) {
			result.Error = "timeout"
		} else {
			result.Error = "unreachable"
		}
		return result
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		result.Error = "http_" + strconv.Itoa(resp.StatusCode)
		return result
	}
	var info struct {
		Version struct {
			Number string `json:"number"`
		} `json:"version"`
	}
	body, _ := io.ReadAll(io.LimitReader(resp.Body, testBodyLimit))
	if err := json.Unmarshal(body, &info); err != nil || info.Version.Number == "" || len(info.Version.Number) > 64 {
		result.Error = "invalid_response"
		return result
	}
	result.OK = true
	result.Version = info.Version.Number
	return result
}

// reserve takes n bytes of the in-flight budget; false means it is exhausted.
func (m *Mirror) reserve(n int64) bool {
	if n <= 0 {
		return true
	}
	if m.inflight.Add(n) > m.base.InflightBudgetBytes {
		m.inflight.Add(-n)
		return false
	}
	return true
}

func (m *Mirror) release(n int64) {
	if n > 0 {
		m.inflight.Add(-n)
	}
}
