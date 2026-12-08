package audit

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/gatex/reqlog"
)

// Scanner is the request log the audit reads (*reqlog.Service).
type Scanner interface {
	ScanDocs(ctx context.Context, from, to time.Time, max int, fn func(*reqlog.Document) error) (int, bool, error)
	Fetch(ctx context.Context, id string, at time.Time) (*reqlog.Document, error)
}

// Reviewer asks the model (LLM; tests replace it).
type Reviewer interface {
	Review(ctx context.Context, l LLM, s *Source, picks []Excerpt) (Verdict, error)
	Ping(ctx context.Context, l LLM) error
}

type llmReviewer struct{}

func (llmReviewer) Review(ctx context.Context, l LLM, s *Source, picks []Excerpt) (Verdict, error) {
	return l.Review(ctx, s, picks)
}
func (llmReviewer) Ping(ctx context.Context, l LLM) error { return l.Ping(ctx) }

// Errors of the service.
var (
	// ErrUnavailable: the request log is off, so there is nothing to read.
	ErrUnavailable = errors.New("audit: the request log is off")
	// ErrNotReviewable: no model is set.
	ErrNotReviewable = errors.New("audit: no model is set")
	// ErrBusy: the source is being reviewed already.
	ErrBusy = errors.New("audit: a review of this source is in progress")
)

// Limits of a run.
const (
	MaxWindow = 31 * 24 * time.Hour
	// storedSources is how many sources a run keeps beyond its candidates
	// (highest score first).
	storedSources = 300
	// otherSamples is how many requests a source that is not a candidate keeps.
	otherSamples = 3
)

// Service is the audit: its settings, runs and allowlist, and the worker that
// carries the runs out (worker.go).
type Service struct {
	store    *Store
	settings *SettingsStore
	scan     Scanner // nil: the request log is off
	review   Reviewer
	log      *slog.Logger
	now      func() time.Time

	mu        sync.Mutex
	reviewing map[int64]bool

	// worker
	every time.Duration
	stale time.Duration
	beat  time.Duration
	// cleanEvery: how often the retention is applied; lastClean the last time.
	cleanEvery time.Duration
	lastClean  time.Time
	started    bool
	stopOnce   sync.Once
	stop       chan struct{}
	done       chan struct{}
}

// New builds the service. scan nil (request log off) leaves settings, past
// runs and the allowlist usable; new runs are refused (ErrUnavailable).
func New(store *Store, settings *SettingsStore, scan Scanner, log *slog.Logger) *Service {
	if log == nil {
		log = slog.Default()
	}
	return &Service{store: store, settings: settings, scan: scan, review: llmReviewer{}, log: log, now: time.Now,
		reviewing: map[int64]bool{}, every: 15 * time.Second, stale: 10 * time.Minute, beat: 5 * time.Second, cleanEvery: time.Hour,
		stop: make(chan struct{}), done: make(chan struct{})}
}

// SetScanner gives the service the request log once it is started (the
// module builds the API first). Call it before Start and before the API
// serves.
func (s *Service) SetScanner(scan Scanner) { s.scan = scan }

// Available: the request log is on, so runs can read it.
func (s *Service) Available() bool { return s.scan != nil }

// Settings returns the settings as answered.
func (s *Service) Settings(ctx context.Context) (View, error) {
	v, err := s.settings.Get(ctx)
	return v.View(), err
}

// SetSettings writes the settings.
func (s *Service) SetSettings(ctx context.Context, u Update) (View, error) {
	v, err := s.settings.Set(ctx, u)
	return v.View(), err
}

// TestModel checks that the model given answers, with the key Set would
// store for it (nothing is saved).
func (s *Service) TestModel(ctx context.Context, u Update) error {
	cur, err := s.settings.Get(ctx)
	if err != nil {
		return err
	}
	set := u.Settings
	set.Samples, set.Top, set.MaxDocs = cur.Samples, cur.Top, cur.MaxDocs // only the model is tested
	set.MinScore, set.Biggest, set.ScheduleHour = cur.MinScore, cur.Biggest, cur.ScheduleHour
	set.KeepDays, set.KeepRequestDays = cur.KeepDays, cur.KeepRequestDays
	if err := set.normalize(); err != nil {
		return err
	}
	if !set.Reviewable() {
		return ErrNotReviewable
	}
	// The key as Set would store it: the typed one ("" none), else the stored
	// one while the address keeps its origin.
	l := set.LLM()
	l.APIKey = ""
	switch {
	case u.APIKey != nil:
		l.APIKey = strings.TrimSpace(*u.APIKey)
	case sameOrigin(cur.LLMBaseURL, set.LLMBaseURL):
		l.APIKey = cur.LLMAPIKey
	}
	return s.review.Ping(ctx, l)
}

// CreateRun queues a run over [start, end).
func (s *Service) CreateRun(ctx context.Context, start, end time.Time, by int64) (*Run, error) {
	if !s.Available() {
		return nil, ErrUnavailable
	}
	if !end.After(start) || end.Sub(start) > MaxWindow || end.After(s.now().Add(5*time.Minute)) {
		return nil, &FieldError{Field: "window"}
	}
	set, err := s.settings.Get(ctx)
	if err != nil {
		return nil, err
	}
	return s.store.CreateRun(ctx, start.UTC(), end.UTC(), TriggerManual, &by, runSettingsOf(set))
}

func (s *Service) ListRuns(ctx context.Context, limit int, beforeID int64) ([]Run, error) {
	return s.store.ListRuns(ctx, limit, beforeID)
}

func (s *Service) GetRun(ctx context.Context, id int64) (*Run, error) { return s.store.GetRun(ctx, id) }

func (s *Service) CancelRun(ctx context.Context, id int64) (*Run, error) {
	return s.store.Cancel(ctx, id)
}

func (s *Service) ListSources(ctx context.Context, runID int64, f SourceFilter) ([]SourceRow, error) {
	if _, err := s.store.GetRun(ctx, runID); err != nil {
		return nil, err
	}
	return s.store.ListSources(ctx, runID, f)
}

func (s *Service) Allowlist(ctx context.Context) ([]AllowEntry, error) { return s.store.Allowlist(ctx) }

// Allow marks a fingerprint as known business.
func (s *Service) Allow(ctx context.Context, fp, note string, by int64) (*AllowEntry, error) {
	note = cutRunes(strings.TrimSpace(note), 200)
	if !validFingerprint(fp) || strings.ContainsAny(note, "\r\n") {
		return nil, &FieldError{Field: "fingerprint"}
	}
	return s.store.Allow(ctx, fp, note, &by)
}

func (s *Service) Disallow(ctx context.Context, fp string) error {
	if !validFingerprint(fp) {
		return &FieldError{Field: "fingerprint"}
	}
	return s.store.Disallow(ctx, fp)
}

// ReviewSource asks the model about one stored source again (or for the
// first time), with its stored samples, and records the verdict.
func (s *Service) ReviewSource(ctx context.Context, runID, sourceID int64) (*SourceRow, error) {
	if !s.Available() {
		return nil, ErrUnavailable
	}
	src, err := s.store.GetSource(ctx, runID, sourceID)
	if err != nil {
		return nil, err
	}
	set, err := s.settings.Get(ctx)
	if err != nil {
		return nil, err
	}
	if !set.Reviewable() {
		return nil, ErrNotReviewable
	}
	s.mu.Lock()
	if s.reviewing[sourceID] {
		s.mu.Unlock()
		return nil, ErrBusy
	}
	s.reviewing[sourceID] = true
	s.mu.Unlock()
	defer func() {
		s.mu.Lock()
		delete(s.reviewing, sourceID)
		s.mu.Unlock()
	}()
	v := s.reviewOne(ctx, set, src.asSource(), src.Samples)
	if err := s.store.SaveVerdict(ctx, sourceID, v, set.LLMModel); err != nil {
		return nil, err
	}
	if err := s.store.Recount(ctx, runID); err != nil {
		return nil, err
	}
	return s.store.GetSource(ctx, runID, sourceID)
}

// reviewOne fetches the samples and asks the model. Failures are a verdict of
// their own (VerdictError) with the reason in words.
func (s *Service) reviewOne(ctx context.Context, set Settings, src *Source, samples []SampleRef) Verdict {
	picks := s.excerpts(ctx, samples)
	if len(picks) == 0 {
		return Verdict{Verdict: VerdictError, Reasons: []string{"样本请求的正文已不在调用日志中（可能已过保留期）"}}
	}
	v, err := s.review.Review(ctx, set.LLM(), src, picks)
	if err != nil {
		return Verdict{Verdict: VerdictError, Reasons: []string{"模型调用失败：" + strings.TrimPrefix(err.Error(), ErrLLM.Error()+": ")}}
	}
	return v
}

// excerpts reads the sampled requests (a busy read budget is waited out a
// little; a request no longer stored is skipped).
func (s *Service) excerpts(ctx context.Context, samples []SampleRef) []Excerpt {
	var out []Excerpt
	for _, ref := range samples {
		for attempt := 0; attempt < 3; attempt++ {
			d, err := s.scan.Fetch(ctx, ref.ID, ref.At)
			if errors.Is(err, reqlog.ErrBusy) {
				select {
				case <-ctx.Done():
					return out
				case <-time.After(time.Second):
				}
				continue
			}
			if err == nil {
				out = append(out, ExcerptOf(d))
				d.Release()
			}
			break
		}
	}
	return out
}

// sourceRows are the rows a run stores: its candidates and the highest
// scoring others, each with its samples.
func sourceRows(list []*Source, cands []*Source, allowed map[string]bool, samples int) []SourceRow {
	isCand := map[string]bool{}
	for _, c := range cands {
		isCand[c.Fingerprint] = true
	}
	var out []SourceRow
	kept := 0
	for _, src := range list {
		cand := isCand[src.Fingerprint]
		if !cand && kept >= storedSources {
			continue
		}
		if !cand {
			kept++
		}
		k := otherSamples
		if cand {
			k = samples
		}
		var refs []SampleRef
		for _, r := range Sample(src.Rows, k) {
			refs = append(refs, SampleRef{ID: r.ID, At: r.At})
		}
		row := SourceRow{Fingerprint: src.Fingerprint, Requests: int64(src.Requests), OutShare: src.OutShare, AvgOut: int64(src.AvgOut),
			Score: src.Score, Flags: src.Flags, Stats: src.Stats, Model: src.Model, Client: src.Client, FirstAt: src.First, LastAt: src.Last,
			Samples: refs, Candidate: cand, Allowlisted: allowed[src.Fingerprint]}
		if cand {
			row.RequestIDs = usageRequestIDs(src.Rows)
		}
		out = append(out, row)
	}
	// Candidates first (the order the model sees them), then by score.
	sort.SliceStable(out, func(i, j int) bool { return out[i].Candidate && !out[j].Candidate })
	return out
}

// usagePrefix is what usage_logs.request_id holds in front of a request log
// document's id (reqlog.DocumentID).
const usagePrefix = "client:"

// usageRequestIDs are the requests of rows in usage_logs form.
func usageRequestIDs(rows []Features) []string {
	out := make([]string, 0, len(rows))
	for _, r := range rows {
		if r.ID != "" {
			out = append(out, usagePrefix+r.ID)
		}
	}
	return out
}

// errCancelled stops a scan the administrator cancelled.
var errCancelled = errors.New("audit: run cancelled")

func describe(err error) string {
	switch {
	case errors.Is(err, reqlog.ErrScanIncomplete):
		return "调用日志读取不完整（部分分片失败），请稍后重试"
	case errors.Is(err, reqlog.ErrUnavailable):
		return "调用日志（Elasticsearch）读取失败，请稍后重试"
	default:
		return fmt.Sprintf("审计失败：%v", err)
	}
}
