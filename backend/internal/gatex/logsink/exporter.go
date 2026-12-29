package logsink

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"sync/atomic"
	"time"
)

// maxRoundSpan bounds one round of a catch-up, so its files are finalized
// hour by hour instead of at the end.
const maxRoundSpan = time.Hour

// keyCacheTTL bounds how long a key or group name is reused.
const keyCacheTTL = 10 * time.Minute

// state is the saved position: every document completed before Cursor is
// exported, and, of those completed in [Cursor, RoundEnd), every one up to
// After in sort order.
type state struct {
	Cursor time.Time         `json:"cursor"`
	After  []json.RawMessage `json:"after,omitempty"`
}

// Exporter runs the export loop.
type Exporter struct {
	cfg   Config
	src   pager
	keys  *keyCache
	files *hourFiles
	log   *slog.Logger
	now   func() time.Time
	sleep func(ctx context.Context, d time.Duration) bool

	st state

	exported  atomic.Int64
	failures  atomic.Int64
	cursorNs  atomic.Int64
	lastError atomic.Value // string
}

// pager is the request-log reader (source; tests replace it).
type pager interface {
	page(ctx context.Context, from, to time.Time, after []json.RawMessage, size int, skip []int) ([]hit, error)
}

// New builds the exporter over the gateway's database.
func New(cfg Config, db *sql.DB, log *slog.Logger) (*Exporter, error) {
	src, err := newSource(cfg.ES)
	if err != nil {
		return nil, err
	}
	return newExporter(cfg, src, pgKeys{db: db}, log), nil
}

func newExporter(cfg Config, src pager, keys keyLookup, log *slog.Logger) *Exporter {
	if log == nil {
		log = slog.Default()
	}
	return &Exporter{
		cfg:   cfg,
		src:   src,
		keys:  newKeyCache(keys, keyCacheTTL),
		files: newHourFiles(&cfg),
		log:   log,
		now:   time.Now,
		sleep: sleepCtx,
	}
}

func sleepCtx(ctx context.Context, d time.Duration) bool {
	if d <= 0 {
		return ctx.Err() == nil
	}
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-t.C:
		return true
	}
}

// Run exports until ctx ends. An Elasticsearch, database or disk failure is
// logged and retried at the next poll; the position never moves past a
// document that was not written.
func (x *Exporter) Run(ctx context.Context) error {
	if err := os.MkdirAll(x.cfg.OutputDir, 0o755); err != nil {
		return fmt.Errorf("output directory: %w", err)
	}
	if err := checkWritable(x.cfg.OutputDir); err != nil {
		return err
	}
	if err := x.loadState(); err != nil {
		return err
	}
	x.log.Info("gatex logsink: started", "cursor", x.st.Cursor.Format(time.RFC3339), "output_dir", x.cfg.OutputDir)
	defer func() {
		if err := x.files.close(); err != nil {
			x.log.Error("gatex logsink: closing the open files failed", "error", err)
		}
	}()
	for {
		caughtUp, err := x.round(ctx)
		if err != nil && ctx.Err() == nil {
			x.failures.Add(1)
			x.lastError.Store(err.Error())
			x.log.Warn("gatex logsink: export round failed; retrying", "error", err)
		} else if err == nil {
			x.lastError.Store("")
		}
		wait := x.cfg.PollInterval
		if !caughtUp && err == nil {
			wait = 0 // more to catch up
		}
		if !x.sleep(ctx, wait) {
			return nil
		}
	}
}

// round exports the documents completed in [cursor, min(now - safety, cursor +
// maxRoundSpan)) and finalizes the hours that ended. caughtUp reports that the
// round reached now - safety.
func (x *Exporter) round(ctx context.Context) (caughtUp bool, err error) {
	limit := x.now().Add(-x.cfg.SafetyWindow).UTC().Truncate(time.Millisecond)
	if !limit.After(x.st.Cursor) {
		return true, x.finalize()
	}
	end := limit
	if span := x.st.Cursor.Add(maxRoundSpan); span.Before(end) {
		end = span
	}
	for {
		started := x.now()
		hits, err := x.src.page(ctx, x.st.Cursor, end, x.st.After, x.cfg.PageSize, x.cfg.SkipStatus)
		if err != nil {
			return false, err
		}
		if len(hits) > 0 {
			if err := x.writePage(ctx, hits); err != nil {
				return false, err
			}
			x.st.After = hits[len(hits)-1].Sort
			if err := x.saveState(); err != nil {
				return false, err
			}
		}
		if len(hits) < x.cfg.PageSize {
			break
		}
		if !x.throttle(ctx, started, len(hits)) {
			return false, ctx.Err()
		}
	}
	x.st.Cursor, x.st.After = end, nil
	if err := x.saveState(); err != nil {
		return false, err
	}
	x.cursorNs.Store(end.UnixNano())
	return end.Equal(limit), x.finalize()
}

// writePage writes a page and hands it to the operating system.
func (x *Exporter) writePage(ctx context.Context, hits []hit) error {
	keys, err := x.keys.resolve(ctx, hits)
	if err != nil {
		return fmt.Errorf("looking up the API keys: %w", err)
	}
	for i := range hits {
		h := &hits[i]
		completed, err := time.Parse(time.RFC3339Nano, h.Source.Timestamp)
		if err != nil {
			x.log.Warn("gatex logsink: skipping a document without a valid @timestamp", "id", h.ID)
			continue
		}
		if h.Source.ClientRequestID == "" {
			h.Source.ClientRequestID = h.ID
		}
		line, err := lineOf(&h.Source, keys[h.ID], &x.cfg)
		if err != nil {
			x.log.Warn("gatex logsink: skipping a document that cannot be encoded", "id", h.ID, "error", err)
			continue
		}
		if err := x.files.write(completed, line); err != nil {
			return fmt.Errorf("writing: %w", err)
		}
	}
	if err := x.files.flush(); err != nil {
		return fmt.Errorf("writing: %w", err)
	}
	x.exported.Add(int64(len(hits)))
	return nil
}

// throttle keeps a catch-up under MaxDocsPerSecond.
func (x *Exporter) throttle(ctx context.Context, started time.Time, n int) bool {
	if x.cfg.MaxDocsPerSecond <= 0 {
		return ctx.Err() == nil
	}
	want := time.Duration(float64(n) / float64(x.cfg.MaxDocsPerSecond) * float64(time.Second))
	return x.sleep(ctx, want-x.now().Sub(started))
}

func (x *Exporter) finalize() error {
	names, err := x.files.finalize(x.st.Cursor)
	for _, n := range names {
		x.log.Info("gatex logsink: file complete", "file", n)
	}
	if err != nil {
		return fmt.Errorf("finalizing files: %w", err)
	}
	return nil
}

func (x *Exporter) loadState() error {
	raw, err := os.ReadFile(x.cfg.StateFile)
	switch {
	case errors.Is(err, os.ErrNotExist):
		x.st = state{Cursor: x.startCursor()}
		x.log.Info("gatex logsink: no saved position; starting", "from", x.cfg.StartFrom)
		if err := x.saveState(); err != nil {
			return err
		}
	case err != nil:
		return fmt.Errorf("state file: %w", err)
	default:
		if err := json.Unmarshal(raw, &x.st); err != nil || x.st.Cursor.IsZero() {
			return fmt.Errorf("state file %s is not valid; fix or remove it to start from %s", x.cfg.StateFile, KeyStartFrom)
		}
	}
	x.st.Cursor = x.st.Cursor.UTC()
	x.cursorNs.Store(x.st.Cursor.UnixNano())
	return nil
}

// checkWritable fails early, with the fix, when the process cannot create
// files in dir (a host directory owned by another user).
func checkWritable(dir string) error {
	f, err := os.CreateTemp(dir, ".gatex-logsink-probe-*")
	if err != nil {
		return fmt.Errorf("output directory %s is not writable by uid %d / gid %d: give the directory to that user, or run as its owner (runAsUser / runAsGroup): %w",
			dir, os.Getuid(), os.Getgid(), err)
	}
	name := f.Name()
	_ = f.Close()
	return os.Remove(name)
}

func (x *Exporter) startCursor() time.Time {
	now := x.now()
	switch x.cfg.StartFrom {
	case StartFromNow:
		return now.UTC().Truncate(time.Millisecond)
	case StartFromHour:
		return x.files.hourOf(now).UTC()
	default:
		t, _ := time.Parse(time.RFC3339, x.cfg.StartFrom)
		return t.UTC()
	}
}

// saveState writes the position atomically (temporary file, then rename).
func (x *Exporter) saveState() error {
	raw, err := json.Marshal(x.st)
	if err != nil {
		return err
	}
	tmp := x.cfg.StateFile + tempSuffix
	if err := os.MkdirAll(filepath.Dir(tmp), 0o755); err != nil {
		return fmt.Errorf("state file: %w", err)
	}
	if err := os.WriteFile(tmp, raw, 0o644); err != nil {
		return fmt.Errorf("state file: %w", err)
	}
	if err := os.Rename(tmp, x.cfg.StateFile); err != nil {
		return fmt.Errorf("state file: %w", err)
	}
	return nil
}

// Health is the state /healthz reports.
type Health struct {
	Cursor      time.Time `json:"cursor"`
	LagSeconds  int64     `json:"lag_seconds"`
	Exported    int64     `json:"exported"`
	Failures    int64     `json:"failures"`
	LastError   string    `json:"last_error,omitempty"`
	SafetyDelay string    `json:"safety_window"`
}

// Health reports the progress (safe for concurrent use).
func (x *Exporter) Health() Health {
	cursor := time.Unix(0, x.cursorNs.Load()).UTC()
	last, _ := x.lastError.Load().(string)
	return Health{
		Cursor:      cursor,
		LagSeconds:  int64(x.now().Sub(cursor).Seconds()),
		Exported:    x.exported.Load(),
		Failures:    x.failures.Load(),
		LastError:   last,
		SafetyDelay: x.cfg.SafetyWindow.String(),
	}
}

// HealthHandler serves /healthz: 200 with the progress.
func (x *Exporter) HealthHandler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("/healthz", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(x.Health())
	})
	return mux
}
