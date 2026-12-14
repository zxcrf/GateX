package calltrace

import (
	"context"
	"database/sql"
	"errors"
	"log/slog"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// ErrForbidden is returned when a team admin queries a trace outside their team scope.
var ErrForbidden = errors.New("calltrace: forbidden")

// ErrInvalidSamplingMode is returned when an unsupported sampling_mode is supplied.
var ErrInvalidSamplingMode = errors.New("calltrace: invalid sampling mode")

const (
	defaultQueueSize            = 4096
	defaultBatchSize            = 64
	defaultFlushInterval        = 500 * time.Millisecond
	defaultRetentionDays        = 7
	defaultCleanupPeriod        = 15 * time.Minute
	defaultCleanupLimit         = 2000
	defaultCleanupBudget        = 20 * time.Second
	defaultWriteTimeout         = 5 * time.Second
	defaultSlowThresholdMs      = int64(5000)
	defaultSettingsPollInterval = 15 * time.Second
)

// ParseSamplingMode parses and validates a sampling mode string.
func ParseSamplingMode(raw string) (SamplingMode, error) {
	switch SamplingMode(strings.ToLower(strings.TrimSpace(raw))) {
	case SamplingAll:
		return SamplingAll, nil
	case SamplingAbnormal:
		return SamplingAbnormal, nil
	case SamplingOff:
		return SamplingOff, nil
	default:
		return "", ErrInvalidSamplingMode
	}
}

// Options configures the calltrace Service. Zero values select safe defaults.
type Options struct {
	QueueSize            int
	BatchSize            int
	FlushInterval        time.Duration
	RetentionDays        int
	CleanupPeriod        time.Duration
	DefaultSamplingMode  SamplingMode
	SlowThresholdMs      int64
	SettingsPollInterval time.Duration
	Logger               *slog.Logger
}

func (o *Options) defaults() {
	if o.QueueSize <= 0 {
		o.QueueSize = defaultQueueSize
	}
	if o.BatchSize <= 0 {
		o.BatchSize = defaultBatchSize
	}
	if o.FlushInterval <= 0 {
		o.FlushInterval = defaultFlushInterval
	}
	if o.RetentionDays <= 0 {
		o.RetentionDays = defaultRetentionDays
	}
	if o.CleanupPeriod <= 0 {
		o.CleanupPeriod = defaultCleanupPeriod
	}
	if parsed, err := ParseSamplingMode(string(o.DefaultSamplingMode)); err == nil {
		o.DefaultSamplingMode = parsed
	} else {
		o.DefaultSamplingMode = SamplingAbnormal
	}
	if o.SlowThresholdMs <= 0 {
		o.SlowThresholdMs = defaultSlowThresholdMs
	}
	if o.SettingsPollInterval <= 0 {
		o.SettingsPollInterval = defaultSettingsPollInterval
	}
	if o.Logger == nil {
		o.Logger = slog.Default()
	}
}

// Repository abstracts storage for unit testing.
type Repository interface {
	BatchInsert(ctx context.Context, records []*TraceRecord) error
	GetByRequestID(ctx context.Context, requestID string) (*TraceRecord, error)
	IsNativeUserInScope(ctx context.Context, nativeUserID int64, scopePath string) (bool, error)
	DeleteExpiredBefore(ctx context.Context, cutoff time.Time, limit int) (int64, error)
	GetSamplingMode(ctx context.Context) (SamplingMode, bool, error)
	SetSamplingMode(ctx context.Context, mode SamplingMode) error
}

// Stats reports runtime counters of the async writer.
type Stats struct {
	Enqueued int64 `json:"enqueued"`
	Written  int64 `json:"written"`
	Dropped  int64 `json:"dropped"`
	Errors   int64 `json:"errors"`
}

// Service manages async trace persistence, retention cleanup, runtime sampling mode, and RBAC-scoped reads.
type Service struct {
	repo Repository
	opt  Options
	log  *slog.Logger

	ch        chan *TraceRecord
	startOnce sync.Once
	stopOnce  sync.Once
	cancel    context.CancelFunc
	wg        sync.WaitGroup
	stopped   atomic.Bool

	modeMu       sync.Mutex
	mode         atomic.Value
	onModeChange atomic.Pointer[func(SamplingMode)]

	enqueued atomic.Int64
	written  atomic.Int64
	dropped  atomic.Int64
	errCount atomic.Int64
}

// New creates a Service backed by PostgreSQL.
func New(db *sql.DB, opt Options) *Service {
	var repo Repository
	if db != nil {
		repo = NewStore(db)
	}
	return NewWithRepo(repo, opt)
}

// NewWithRepo creates a Service with an injectable Repository (for tests).
func NewWithRepo(repo Repository, opt Options) *Service {
	opt.defaults()
	svc := &Service{
		repo: repo,
		opt:  opt,
		log:  opt.Logger,
		ch:   make(chan *TraceRecord, opt.QueueSize),
	}
	svc.mode.Store(opt.DefaultSamplingMode)
	return svc
}

// RetentionDays returns the configured trace retention window in days.
func (s *Service) RetentionDays() int {
	if s == nil {
		return defaultRetentionDays
	}
	return s.opt.RetentionDays
}

// SlowThresholdMs returns the configured slow-request sampling threshold in ms.
func (s *Service) SlowThresholdMs() int64 {
	if s == nil {
		return defaultSlowThresholdMs
	}
	return s.opt.SlowThresholdMs
}

// SamplingMode returns the currently active in-process sampling mode.
func (s *Service) SamplingMode() SamplingMode {
	if s == nil {
		return SamplingAbnormal
	}
	if v, ok := s.mode.Load().(SamplingMode); ok && v != "" {
		return v
	}
	return s.opt.DefaultSamplingMode
}

// SetModeChangeHook registers a callback invoked immediately whenever the sampling mode updates.
func (s *Service) SetModeChangeHook(fn func(SamplingMode)) {
	if s == nil {
		return
	}
	if fn == nil {
		s.onModeChange.Store(nil)
		return
	}
	s.onModeChange.Store(&fn)
	fn(s.SamplingMode())
}

func (s *Service) applyMode(mode SamplingMode) {
	prev, _ := s.mode.Load().(SamplingMode)
	s.mode.Store(mode)
	if prev == mode {
		return
	}
	if fnPtr := s.onModeChange.Load(); fnPtr != nil && *fnPtr != nil {
		(*fnPtr)(mode)
	}
}

func (s *Service) syncSamplingFromRepo(ctx context.Context) error {
	if s == nil || s.repo == nil {
		return nil
	}
	s.modeMu.Lock()
	defer s.modeMu.Unlock()
	raw, ok, err := s.repo.GetSamplingMode(ctx)
	if err != nil {
		return err
	}
	if !ok {
		s.applyMode(s.opt.DefaultSamplingMode)
		return nil
	}
	parsed, err := ParseSamplingMode(string(raw))
	if err != nil {
		return nil
	}
	s.applyMode(parsed)
	return nil
}

// GetSettings returns the current sampling mode, slow threshold, retention days, and writer stats.
func (s *Service) GetSettings(ctx context.Context) (SettingsView, error) {
	if s == nil {
		return SettingsView{
			SamplingMode:    SamplingAbnormal,
			SlowThresholdMs: defaultSlowThresholdMs,
			RetentionDays:   defaultRetentionDays,
		}, nil
	}
	if s.repo != nil {
		if err := s.syncSamplingFromRepo(ctx); err != nil {
			return SettingsView{}, err
		}
	}
	return SettingsView{
		SamplingMode:    s.SamplingMode(),
		SlowThresholdMs: s.SlowThresholdMs(),
		RetentionDays:   s.RetentionDays(),
		Stats:           s.Stats(),
	}, nil
}

// SetSamplingMode validates, persists, and immediately applies a new Call Trace sampling mode.
func (s *Service) SetSamplingMode(ctx context.Context, raw string) (SettingsView, error) {
	if s == nil {
		return SettingsView{}, nil
	}
	parsed, err := ParseSamplingMode(raw)
	if err != nil {
		return SettingsView{}, err
	}
	s.modeMu.Lock()
	if s.repo != nil {
		if err := s.repo.SetSamplingMode(ctx, parsed); err != nil {
			s.modeMu.Unlock()
			return SettingsView{}, err
		}
	}
	s.applyMode(parsed)
	s.modeMu.Unlock()
	return SettingsView{
		SamplingMode:    parsed,
		SlowThresholdMs: s.SlowThresholdMs(),
		RetentionDays:   s.RetentionDays(),
		Stats:           s.Stats(),
	}, nil
}

// Start launches the background batch writer, retention cleaner, and sampling settings poller.
func (s *Service) Start() {
	if s == nil {
		return
	}
	s.startOnce.Do(func() {
		if s.repo != nil {
			sctx, scancel := context.WithTimeout(context.Background(), 3*time.Second)
			if err := s.syncSamplingFromRepo(sctx); err != nil {
				s.log.Warn("gatex calltrace: initial sampling mode sync failed", "error", err)
			}
			scancel()
		}
		ctx, cancel := context.WithCancel(context.Background())
		s.cancel = cancel
		s.wg.Add(3)
		go s.runWriter(ctx)
		go s.runRetention(ctx)
		go s.runSettingsPoll(ctx)
	})
}

// Stop flushes buffered traces and shuts down background workers, bounded by ctx.
func (s *Service) Stop(ctx context.Context) {
	if s == nil {
		return
	}
	s.stopOnce.Do(func() {
		s.stopped.Store(true)
		if s.cancel != nil {
			s.cancel()
		}
		done := make(chan struct{})
		go func() {
			s.wg.Wait()
			close(done)
		}()
		select {
		case <-done:
		case <-ctx.Done():
			s.log.Warn("gatex calltrace: stop timed out before drain completed")
		}
	})
}

// Enqueue non-blockingly submits a trace record for async batch persistence.
// When the bounded queue is full (or service is stopped), the record is dropped
// immediately so the gateway hot path is never delayed.
func (s *Service) Enqueue(rec *TraceRecord) bool {
	if s == nil || rec == nil || s.stopped.Load() {
		return false
	}
	select {
	case s.ch <- rec:
		s.enqueued.Add(1)
		return true
	default:
		s.dropped.Add(1)
		return false
	}
}

// Stats returns a snapshot of writer counters.
func (s *Service) Stats() Stats {
	if s == nil {
		return Stats{}
	}
	return Stats{
		Enqueued: s.enqueued.Load(),
		Written:  s.written.Load(),
		Dropped:  s.dropped.Load(),
		Errors:   s.errCount.Load(),
	}
}

func (s *Service) runWriter(ctx context.Context) {
	defer s.wg.Done()
	buf := make([]*TraceRecord, 0, s.opt.BatchSize)
	ticker := time.NewTicker(s.opt.FlushInterval)
	defer ticker.Stop()

	flush := func() {
		if len(buf) == 0 {
			return
		}
		batch := buf
		buf = make([]*TraceRecord, 0, s.opt.BatchSize)
		if s.repo == nil {
			return
		}
		wctx, cancel := context.WithTimeout(context.Background(), defaultWriteTimeout)
		err := s.repo.BatchInsert(wctx, batch)
		cancel()
		if err != nil {
			s.errCount.Add(1)
			s.log.Warn("gatex calltrace: batch insert failed", "count", len(batch), "error", err)
			return
		}
		s.written.Add(int64(len(batch)))
	}

	for {
		select {
		case rec := <-s.ch:
			if rec != nil {
				buf = append(buf, rec)
				if len(buf) >= s.opt.BatchSize {
					flush()
				}
			}
		case <-ticker.C:
			flush()
		case <-ctx.Done():
			// Drain remaining queued records before exiting.
			for {
				select {
				case rec := <-s.ch:
					if rec != nil {
						buf = append(buf, rec)
						if len(buf) >= s.opt.BatchSize {
							flush()
						}
					}
				default:
					flush()
					return
				}
			}
		}
	}
}

func (s *Service) runRetention(ctx context.Context) {
	defer s.wg.Done()
	if s.repo == nil {
		return
	}
	ticker := time.NewTicker(s.opt.CleanupPeriod)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			cutoff := time.Now().UTC().AddDate(0, 0, -s.opt.RetentionDays)
			deadline := time.Now().Add(defaultCleanupBudget)
			for ctx.Err() == nil && time.Now().Before(deadline) {
				cctx, cancel := context.WithTimeout(ctx, 5*time.Second)
				n, err := s.repo.DeleteExpiredBefore(cctx, cutoff, defaultCleanupLimit)
				cancel()
				if err != nil {
					s.log.Warn("gatex calltrace: retention cleanup failed", "error", err)
					break
				}
				if n < defaultCleanupLimit {
					break
				}
			}
		}
	}
}

func (s *Service) runSettingsPoll(ctx context.Context) {
	defer s.wg.Done()
	if s.repo == nil {
		return
	}
	ticker := time.NewTicker(s.opt.SettingsPollInterval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			pctx, cancel := context.WithTimeout(ctx, 3*time.Second)
			if err := s.syncSamplingFromRepo(pctx); err != nil && ctx.Err() == nil {
				s.log.Warn("gatex calltrace: sampling mode poll failed", "error", err)
			}
			cancel()
		}
	}
}

// GetForPlatform returns the full unredacted trace for a platform administrator.
func (s *Service) GetForPlatform(ctx context.Context, requestID string) (ViewResponse, error) {
	if s == nil || s.repo == nil {
		return ViewResponse{
			Found:           false,
			RetentionDays:   s.RetentionDays(),
			SamplingMode:    s.SamplingMode(),
			SlowThresholdMs: s.SlowThresholdMs(),
		}, nil
	}
	rec, err := s.repo.GetByRequestID(ctx, requestID)
	if err != nil {
		if errors.Is(err, ErrNotFound) {
			return ViewResponse{
				Found:           false,
				Expired:         true,
				RetentionDays:   s.RetentionDays(),
				SamplingMode:    s.SamplingMode(),
				SlowThresholdMs: s.SlowThresholdMs(),
			}, nil
		}
		return ViewResponse{}, err
	}
	return ViewResponse{
		Found:           true,
		Expired:         false,
		Redacted:        false,
		RetentionDays:   s.RetentionDays(),
		SamplingMode:    s.SamplingMode(),
		SlowThresholdMs: s.SlowThresholdMs(),
		Trace:           rec,
	}, nil
}

// GetForTeam verifies team scope and returns a backend-redacted trace for a team admin.
func (s *Service) GetForTeam(ctx context.Context, requestID string, scopePath string) (ViewResponse, error) {
	if s == nil || s.repo == nil {
		return ViewResponse{
			Found:           false,
			RetentionDays:   s.RetentionDays(),
			SamplingMode:    s.SamplingMode(),
			SlowThresholdMs: s.SlowThresholdMs(),
		}, nil
	}
	rec, err := s.repo.GetByRequestID(ctx, requestID)
	if err != nil {
		if errors.Is(err, ErrNotFound) {
			return ViewResponse{
				Found:           false,
				Expired:         true,
				RetentionDays:   s.RetentionDays(),
				SamplingMode:    s.SamplingMode(),
				SlowThresholdMs: s.SlowThresholdMs(),
			}, nil
		}
		return ViewResponse{}, err
	}
	inScope, err := s.repo.IsNativeUserInScope(ctx, rec.NativeUserID, scopePath)
	if err != nil {
		return ViewResponse{}, err
	}
	if !inScope {
		return ViewResponse{}, ErrForbidden
	}
	return ViewResponse{
		Found:           true,
		Expired:         false,
		Redacted:        true,
		RetentionDays:   s.RetentionDays(),
		SamplingMode:    s.SamplingMode(),
		SlowThresholdMs: s.SlowThresholdMs(),
		Trace:           RedactForTeamAdmin(rec),
	}, nil
}
