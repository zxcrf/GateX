//go:build integration

package audit

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"os"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/Wei-Shaw/sub2api/internal/gatex/internal/testharness"
	"github.com/Wei-Shaw/sub2api/internal/gatex/reqlog"
)

func TestMain(m *testing.M) { os.Exit(testharness.Run(m)) }

// fakeScan serves farmDoc and workDoc traffic (60 + 30 requests), or fails.
type fakeScan struct {
	mu      sync.Mutex
	docs    []*reqlog.Document
	fail    error
	fetched []string
	gone    map[string]bool
	onPage  func(read int)
}

func newFakeScan() *fakeScan {
	f := &fakeScan{gone: map[string]bool{}}
	for i := 0; i < 60; i++ {
		f.docs = append(f.docs, farmDoc(i))
	}
	for i := 0; i < 30; i++ {
		f.docs = append(f.docs, workDoc(i))
	}
	return f
}

func (f *fakeScan) ScanDocs(_ context.Context, from, to time.Time, max int, fn func(*reqlog.Document) error) (int, bool, error) {
	if f.fail != nil {
		return 0, false, f.fail
	}
	n := 0
	for _, d := range f.docs {
		at, _ := time.Parse(time.RFC3339Nano, d.Timestamp)
		if at.Before(from) || !at.Before(to) {
			continue
		}
		if n == max {
			return n, true, nil
		}
		n++
		if f.onPage != nil {
			f.onPage(n)
		}
		if err := fn(d); err != nil {
			return n, false, err
		}
	}
	return n, false, nil
}

func (f *fakeScan) Fetch(_ context.Context, id string, _ time.Time) (*reqlog.Document, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.fetched = append(f.fetched, id)
	if f.gone[id] {
		return nil, reqlog.ErrNotRecorded
	}
	for _, d := range f.docs {
		if d.ClientRequestID == id {
			return d, nil
		}
	}
	return nil, reqlog.ErrNotRecorded
}

// fakeReview judges a source farming when its samples ask for length.
type fakeReview struct {
	mu    sync.Mutex
	calls int
	fail  error
	llm   []LLM
}

func (r *fakeReview) Review(_ context.Context, l LLM, s *Source, picks []Excerpt) (Verdict, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.calls++
	r.llm = append(r.llm, l)
	if r.fail != nil {
		return Verdict{}, r.fail
	}
	for _, p := range picks {
		if longDemand.MatchString(p.Prompt) {
			return Verdict{Verdict: VerdictFarming, Confidence: 0.9, Reasons: []string{"模板化长文"}}, nil
		}
	}
	return Verdict{Verdict: VerdictLegit, Confidence: 0.7, Reasons: []string{"真实任务"}}, nil
}

func (r *fakeReview) Ping(_ context.Context, l LLM) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.llm = append(r.llm, l)
	return r.fail
}

func newSvc(t *testing.T, scan Scanner) (*Service, *fakeReview) {
	t.Helper()
	db := testharness.New(t)
	s := New(NewStore(db.DB), NewSettingsStore(db.DB), scan, slog.New(slog.NewTextHandler(io.Discard, nil)))
	rv := &fakeReview{}
	s.review = rv
	s.now = func() time.Time { return base.Add(48 * time.Hour) }
	return s, rv
}

func setModel(t *testing.T, s *Service, mutate func(*Settings)) {
	t.Helper()
	set := DefaultSettings()
	set.LLMBaseURL, set.LLMModel = "http://llm.internal/v1", "qwen3"
	if mutate != nil {
		mutate(&set)
	}
	key := "sk-audit"
	_, err := s.SetSettings(context.Background(), Update{Settings: set, APIKey: &key})
	require.NoError(t, err)
}

func TestRunEndToEnd(t *testing.T) {
	ctx := context.Background()
	s, rv := newSvc(t, newFakeScan())
	setModel(t, s, func(set *Settings) { set.Biggest = 1 })

	run, err := s.CreateRun(ctx, base, base.Add(24*time.Hour), 7)
	require.NoError(t, err)
	require.Equal(t, StatusQueued, run.Status)
	require.Equal(t, RunSettings{Model: "qwen3", Samples: 5, Top: 20, MinScore: 30, Biggest: 1, MaxDocs: 200000, Review: true}, run.Settings)

	s.Tick(ctx)
	got, err := s.GetRun(ctx, run.ID)
	require.NoError(t, err)
	require.Equal(t, StatusDone, got.Status, got.Error)
	require.EqualValues(t, 90, got.DocsRead)
	require.EqualValues(t, 90, got.DocsParsed)
	require.Equal(t, 2, got.Sources)
	require.Equal(t, 1, got.Candidates)
	require.Equal(t, 1, got.Reviewed)
	require.Equal(t, 1, got.Farming)
	require.NotNil(t, got.FinishedAt)
	require.Equal(t, 1, rv.calls)
	require.Equal(t, "sk-audit", rv.llm[0].APIKey, "the stored key reaches the model")

	cands, err := s.ListSources(ctx, run.ID, SourceFilter{Limit: 50})
	require.NoError(t, err)
	require.Len(t, cands, 1)
	c := cands[0]
	require.True(t, c.Candidate)
	require.EqualValues(t, 60, c.Requests)
	require.Equal(t, VerdictFarming, *c.Verdict)
	require.Equal(t, []string{"模板化长文"}, c.Reasons)
	require.Equal(t, "qwen3", c.ReviewModel)
	require.Len(t, c.Samples, 5)
	require.Equal(t, "farm-0", c.Samples[0].ID)
	require.Contains(t, c.Flags, FlagTimed)
	require.NotNil(t, c.Stats.GapCV)
	// The candidate keeps its requests (usage_logs form) for the call list's verdict filter; the others do not.
	var kept []string
	rows, err := s.store.db.QueryContext(ctx, `SELECT q.request_id FROM gatex_audit_requests q JOIN gatex_audit_sources s ON s.id = q.source_id
WHERE s.run_id = $1 ORDER BY q.request_id`, run.ID)
	require.NoError(t, err)
	for rows.Next() {
		var id string
		require.NoError(t, rows.Scan(&id))
		kept = append(kept, id)
	}
	require.NoError(t, rows.Close())
	require.Len(t, kept, 60)
	require.Equal(t, "client:farm-0", kept[0])
	all, err := s.ListSources(ctx, run.ID, SourceFilter{View: "all", Limit: 50})
	require.NoError(t, err)
	require.Len(t, all, 2)
	require.Len(t, all[1].Samples, otherSamples)
	require.Nil(t, all[1].Verdict)
	farming, err := s.ListSources(ctx, run.ID, SourceFilter{View: VerdictFarming, Limit: 50})
	require.NoError(t, err)
	require.Len(t, farming, 1)

	// Nothing left to claim.
	s.Tick(ctx)
	require.Equal(t, 1, rv.calls)

	// Re-review one source: a new verdict, the counts follow.
	rv.fail = errors.New("audit: the model call failed: timeout")
	again, err := s.ReviewSource(ctx, run.ID, c.ID)
	require.NoError(t, err)
	require.Equal(t, VerdictError, *again.Verdict)
	require.Equal(t, []string{"模型调用失败：timeout"}, again.Reasons)
	got, _ = s.GetRun(ctx, run.ID)
	require.Equal(t, 0, got.Farming)
	require.Equal(t, 0, got.Reviewed, "a failed review is no judgement")
	require.Equal(t, 1, got.ReviewErrors)

	_, err = s.ListSources(ctx, 9999, SourceFilter{Limit: 5})
	require.ErrorIs(t, err, ErrNotFound)
	_, err = s.ListSources(ctx, run.ID, SourceFilter{View: "x", Limit: 5})
	require.ErrorIs(t, err, ErrInvalid)
}

func TestRunWithoutModelOnlyScores(t *testing.T) {
	ctx := context.Background()
	s, rv := newSvc(t, newFakeScan())
	run, err := s.CreateRun(ctx, base, base.Add(24*time.Hour), 7)
	require.NoError(t, err)
	require.False(t, run.Settings.Review)
	s.Tick(ctx)
	got, _ := s.GetRun(ctx, run.ID)
	require.Equal(t, StatusDone, got.Status)
	require.Equal(t, 2, got.Candidates, "the script scores, the agent is the biggest other")
	require.Equal(t, 0, got.Reviewed)
	require.False(t, got.Settings.Review)
	require.Zero(t, rv.calls)
	_, err = s.ReviewSource(ctx, run.ID, 1)
	require.Error(t, err)

	// Whether a run reviews is the settings' when it is carried out, and the
	// run records it: queued without a model, carried out with one…
	run2, _ := s.CreateRun(ctx, base, base.Add(24*time.Hour), 7)
	require.False(t, run2.Settings.Review)
	setModel(t, s, nil)
	s.Tick(ctx)
	got, _ = s.GetRun(ctx, run2.ID)
	require.True(t, got.Settings.Review)
	require.Equal(t, "qwen3", got.Settings.Model)
	require.Equal(t, 2, got.Reviewed)
	// …and the other way round.
	run3, _ := s.CreateRun(ctx, base, base.Add(24*time.Hour), 7)
	require.True(t, run3.Settings.Review)
	set := mustSettings(t, s)
	set.LLMModel = ""
	_, err = s.SetSettings(ctx, Update{Settings: set})
	require.NoError(t, err)
	calls := rv.calls
	s.Tick(ctx)
	got, _ = s.GetRun(ctx, run3.ID)
	require.Equal(t, StatusDone, got.Status)
	require.False(t, got.Settings.Review)
	require.Empty(t, got.Settings.Model)
	require.Equal(t, calls, rv.calls)
}

func TestAllowlistKeepsAKnownSourceFromReview(t *testing.T) {
	ctx := context.Background()
	scan := newFakeScan()
	s, rv := newSvc(t, scan)
	setModel(t, s, func(set *Settings) { set.Biggest = 0 })
	farm, _ := FeaturesOf(farmDoc(0))
	_, err := s.Allow(ctx, farm.Fingerprint, " 夜间批量生成稿件（业务） ", 7)
	require.NoError(t, err)
	list, err := s.Allowlist(ctx)
	require.NoError(t, err)
	require.Equal(t, "夜间批量生成稿件（业务）", list[0].Note)

	run, _ := s.CreateRun(ctx, base, base.Add(24*time.Hour), 7)
	s.Tick(ctx)
	got, _ := s.GetRun(ctx, run.ID)
	require.Equal(t, 0, got.Candidates)
	require.Zero(t, rv.calls)
	all, _ := s.ListSources(ctx, run.ID, SourceFilter{View: "all", Limit: 10})
	require.True(t, all[0].Allowlisted)
	require.False(t, all[0].Candidate)

	require.NoError(t, s.Disallow(ctx, farm.Fingerprint))
	all, _ = s.ListSources(ctx, run.ID, SourceFilter{View: "all", Limit: 10})
	require.False(t, all[0].Allowlisted, "the stored sources follow the list")
	require.ErrorIs(t, s.Disallow(ctx, farm.Fingerprint), ErrNotFound)
	_, err = s.Allow(ctx, "not-a-fp", "", 7)
	require.ErrorIs(t, err, ErrInvalid)
}

func TestRunCancelFailAndStale(t *testing.T) {
	ctx := context.Background()
	scan := newFakeScan()
	s, _ := newSvc(t, scan)
	setModel(t, s, nil)

	// Cancelled while queued: never claimed.
	run, _ := s.CreateRun(ctx, base, base.Add(time.Hour), 7)
	c, err := s.CancelRun(ctx, run.ID)
	require.NoError(t, err)
	require.Equal(t, StatusCancelled, c.Status)
	s.Tick(ctx)
	c, _ = s.GetRun(ctx, run.ID)
	require.Equal(t, StatusCancelled, c.Status)
	require.Zero(t, c.DocsRead)

	// Cancelled while it scans: it stops at the next beat.
	run2, _ := s.CreateRun(ctx, base, base.Add(24*time.Hour), 7)
	s.beat = 0
	scan.onPage = func(read int) {
		if read == 10 {
			_, _ = s.CancelRun(ctx, run2.ID)
		}
	}
	s.Tick(ctx)
	c, _ = s.GetRun(ctx, run2.ID)
	require.Equal(t, StatusCancelled, c.Status)
	require.Less(t, c.DocsRead, int64(90))
	scan.onPage = nil

	// The log fails: the run says so in words, without the cause's detail.
	scan.fail = reqlog.ErrScanIncomplete
	run3, _ := s.CreateRun(ctx, base, base.Add(time.Hour), 7)
	s.Tick(ctx)
	c, _ = s.GetRun(ctx, run3.ID)
	require.Equal(t, StatusFailed, c.Status)
	require.Equal(t, "调用日志读取不完整（部分分片失败），请稍后重试", c.Error)
	scan.fail = nil

	// A run whose worker stopped beating fails stale.
	run4, _ := s.CreateRun(ctx, base, base.Add(time.Hour), 7)
	_, err = s.store.Claim(ctx)
	require.NoError(t, err)
	_, err = s.store.db.ExecContext(ctx, `UPDATE gatex_audit_runs SET heartbeat_at = NOW() - INTERVAL '1 hour' WHERE id = $1`, run4.ID)
	require.NoError(t, err)
	s.now = time.Now
	s.Tick(ctx)
	c, _ = s.GetRun(ctx, run4.ID)
	require.Equal(t, StatusFailed, c.Status)
	require.Equal(t, staleMessage, c.Error)

	// A run failed stale while its worker still works keeps the failure: the
	// worker's beats, counts and end are refused, and it stops.
	run5, _ := s.CreateRun(ctx, base, base.Add(24*time.Hour), 7)
	scan.onPage = func(read int) {
		if read == 10 {
			_, _ = s.store.db.ExecContext(ctx, `UPDATE gatex_audit_runs SET status = 'failed', error = 'stale' WHERE id = $1`, run5.ID)
		}
	}
	s.Tick(ctx)
	scan.onPage = nil
	c, _ = s.GetRun(ctx, run5.ID)
	require.Equal(t, StatusFailed, c.Status)
	require.Equal(t, "stale", c.Error)
	require.Zero(t, c.Sources, "nothing of the scan is written over it")
	_, err = s.store.Beat(ctx, run5.ID, 1, 1)
	require.ErrorIs(t, err, errLost)
	require.ErrorIs(t, s.store.SetCounts(ctx, run5.ID, 1, 1, 1, 1, false, RunSettings{}), errLost)
	require.ErrorIs(t, s.store.Finish(ctx, run5.ID, Outcome{Status: StatusDone}), errLost)
	c, _ = s.GetRun(ctx, run5.ID)
	require.Equal(t, StatusFailed, c.Status)

	// Bad windows, and the request log off.
	for _, w := range [][2]time.Time{{base, base}, {base, base.Add(32 * 24 * time.Hour)}, {time.Now(), time.Now().Add(time.Hour)}} {
		_, err := s.CreateRun(ctx, w[0], w[1], 7)
		require.ErrorIs(t, err, ErrInvalid)
	}
	off := New(s.store, s.settings, nil, s.log)
	_, err = off.CreateRun(ctx, base, base.Add(time.Hour), 7)
	require.ErrorIs(t, err, ErrUnavailable)
	list, err := off.ListRuns(ctx, 10, 0)
	require.NoError(t, err)
	require.Len(t, list, 5, "past runs stay readable")
	older, err := off.ListRuns(ctx, 10, list[1].ID)
	require.NoError(t, err)
	require.Len(t, older, 3)
}

func TestScheduleQueuesYesterdayOnce(t *testing.T) {
	ctx := context.Background()
	s, _ := newSvc(t, newFakeScan())
	setModel(t, s, func(set *Settings) { set.ScheduleEnabled, set.ScheduleHour = true, 3 })
	// 02:30 Beijing: not yet.
	day := time.Date(2026, 12, 2, 0, 0, 0, 0, beijing)
	s.now = func() time.Time { return day.Add(150 * time.Minute) }
	s.schedule(ctx, mustSettings(t, s))
	runs, _ := s.ListRuns(ctx, 10, 0)
	require.Empty(t, runs)
	// 03:10: yesterday's run, once however often it ticks.
	s.now = func() time.Time { return day.Add(190 * time.Minute) }
	s.schedule(ctx, mustSettings(t, s))
	s.schedule(ctx, mustSettings(t, s))
	runs, _ = s.ListRuns(ctx, 10, 0)
	require.Len(t, runs, 1)
	require.Equal(t, TriggerSchedule, runs[0].Trigger)
	require.Equal(t, day.AddDate(0, 0, -1).UTC(), runs[0].WindowStart.UTC())
	require.Equal(t, day.UTC(), runs[0].WindowEnd.UTC())
	require.Nil(t, runs[0].CreatedBy)
}

func mustSettings(t *testing.T, s *Service) Settings {
	t.Helper()
	set, err := s.settings.Get(context.Background())
	require.NoError(t, err)
	return set
}

func TestSettingsStoreKeepsTheKey(t *testing.T) {
	ctx := context.Background()
	s, rv := newSvc(t, newFakeScan())
	v, err := s.Settings(ctx)
	require.NoError(t, err)
	require.Equal(t, DefaultSettings().View(), v, "defaults before any write")
	setModel(t, s, nil)
	set := DefaultSettings()
	set.LLMBaseURL, set.LLMModel, set.Top = "http://llm.internal/v1", "qwen3-32b", 10
	v, err = s.SetSettings(ctx, Update{Settings: set})
	require.NoError(t, err)
	require.True(t, v.LLMAPIKeySet, "the key is kept when none is given")
	require.Equal(t, 10, v.Top)
	require.Equal(t, "sk-audit", mustSettings(t, s).LLMAPIKey)
	empty := ""
	v, _ = s.SetSettings(ctx, Update{Settings: set, APIKey: &empty})
	require.False(t, v.LLMAPIKeySet)

	// TestModel: the form's model with the key Set would store: the stored one
	// while the address keeps its host, the typed one, none when cleared.
	setModel(t, s, nil)
	require.NoError(t, s.TestModel(ctx, Update{Settings: Settings{LLMBaseURL: "HTTP://LLM.internal/v2", LLMModel: "m2"}}))
	require.Equal(t, LLM{BaseURL: "HTTP://LLM.internal/v2", Model: "m2", APIKey: "sk-audit"}, rv.llm[len(rv.llm)-1])
	require.NoError(t, s.TestModel(ctx, Update{Settings: Settings{LLMBaseURL: "http://other/v1", LLMModel: "m2"}}))
	require.Empty(t, rv.llm[len(rv.llm)-1].APIKey, "the stored key never goes to another host")
	require.NoError(t, s.TestModel(ctx, Update{Settings: Settings{LLMBaseURL: "https://llm.internal/v1", LLMModel: "m2"}}))
	require.Empty(t, rv.llm[len(rv.llm)-1].APIKey, "nor to another scheme")
	require.NoError(t, s.TestModel(ctx, Update{Settings: Settings{LLMBaseURL: "http://llm.internal/v1", LLMModel: "m2"}, APIKey: &empty}))
	require.Empty(t, rv.llm[len(rv.llm)-1].APIKey, "a cleared key is not sent")
	typed := "sk-typed"
	require.NoError(t, s.TestModel(ctx, Update{Settings: Settings{LLMBaseURL: "http://other/v1", LLMModel: "m2"}, APIKey: &typed}))
	require.Equal(t, "sk-typed", rv.llm[len(rv.llm)-1].APIKey)
	require.Equal(t, "sk-audit", mustSettings(t, s).LLMAPIKey, "a test writes nothing")

	// Saving another host drops the stored key unless one is typed with it.
	moved := mustSettings(t, s)
	moved.LLMBaseURL = "http://other/v1"
	v, err = s.SetSettings(ctx, Update{Settings: moved})
	require.NoError(t, err)
	require.False(t, v.LLMAPIKeySet)
	v, err = s.SetSettings(ctx, Update{Settings: moved, APIKey: &typed})
	require.NoError(t, err)
	require.True(t, v.LLMAPIKeySet)
	moved.LLMBaseURL = "http://other/v1/"
	_, err = s.SetSettings(ctx, Update{Settings: moved})
	require.NoError(t, err)
	require.Equal(t, "sk-typed", mustSettings(t, s).LLMAPIKey, "the same host keeps it")

	// The retention: the request ids at most as long as the runs; a writer that sends none keeps the stored one.
	ret := mustSettings(t, s)
	ret.KeepDays, ret.KeepRequestDays = 30, 31
	_, err = s.SetSettings(ctx, Update{Settings: ret})
	require.ErrorIs(t, err, ErrInvalid)
	var fe *FieldError
	require.ErrorAs(t, err, &fe)
	require.Equal(t, "keep_request_days", fe.Field)
	ret.KeepDays, ret.KeepRequestDays = 3651, 1
	_, err = s.SetSettings(ctx, Update{Settings: ret})
	require.ErrorAs(t, err, &fe)
	require.Equal(t, "keep_days", fe.Field)
	ret.KeepDays, ret.KeepRequestDays = 200, 60
	_, err = s.SetSettings(ctx, Update{Settings: ret})
	require.NoError(t, err)
	ret.KeepDays, ret.KeepRequestDays = 0, 0
	v, err = s.SetSettings(ctx, Update{Settings: ret})
	require.NoError(t, err)
	require.Equal(t, [2]int{200, 60}, [2]int{v.KeepDays, v.KeepRequestDays})
	ret.KeepDays = 30
	v, err = s.SetSettings(ctx, Update{Settings: ret})
	require.NoError(t, err)
	require.Equal(t, [2]int{30, 30}, [2]int{v.KeepDays, v.KeepRequestDays}, "a stored request retention longer than the new one is cut to it")
	rv.fail = errors.New("down")
	require.Error(t, s.TestModel(ctx, Update{Settings: Settings{LLMBaseURL: "http://other/v1", LLMModel: "m2"}}))
	require.ErrorIs(t, s.TestModel(ctx, Update{Settings: Settings{}}), ErrNotReviewable)
}

// oldRun records a run of status whose window ended `ago` before now, with
// one candidate source holding n request ids.
func oldRun(t *testing.T, s *Service, status string, ago time.Duration, n int) int64 {
	t.Helper()
	ctx := context.Background()
	end := s.now().Add(-ago)
	var run, src int64
	require.NoError(t, s.store.db.QueryRowContext(ctx, `INSERT INTO gatex_audit_runs (status, window_start, window_end) VALUES ($1, $2, $3) RETURNING id`,
		status, end.Add(-24*time.Hour), end).Scan(&run))
	require.NoError(t, s.store.db.QueryRowContext(ctx, `INSERT INTO gatex_audit_sources (run_id, fingerprint, requests, first_at, last_at, candidate, verdict)
VALUES ($1, 'abcdefabcdef', $2, $3, $3, TRUE, 'farming') RETURNING id`, run, n, end).Scan(&src))
	_, err := s.store.db.ExecContext(ctx, `INSERT INTO gatex_audit_requests (request_id, source_id) SELECT 'client:r-' || $1::bigint || '-' || g, $1 FROM generate_series(1, $2::int) g`, src, n)
	require.NoError(t, err)
	return run
}

func requestsOf(t *testing.T, s *Service, run int64) int {
	t.Helper()
	var n int
	require.NoError(t, s.store.db.QueryRow(`SELECT COUNT(*) FROM gatex_audit_requests q JOIN gatex_audit_sources s ON s.id = q.source_id WHERE s.run_id = $1`, run).Scan(&n))
	return n
}

func TestRetention(t *testing.T) {
	ctx := context.Background()
	s, _ := newSvc(t, newFakeScan())
	day := 24 * time.Hour
	set := mustSettings(t, s)
	require.Equal(t, 365, set.KeepDays)
	require.Equal(t, 90, set.KeepRequestDays)

	ancient := oldRun(t, s, StatusDone, 400*day, 7)
	middle := oldRun(t, s, StatusFailed, 100*day, 5)
	recent := oldRun(t, s, StatusDone, 10*day, 3)
	stuck := oldRun(t, s, StatusQueued, 400*day, 2)
	running := oldRun(t, s, StatusRunning, 400*day, 2)

	// Small batches and a small round: the backlog is worked off over rounds.
	purgeBatch, cleanRows = 2, 4
	t.Cleanup(func() { purgeBatch, cleanRows = 20000, 500000 })
	s.Clean(ctx, set)
	require.Equal(t, 3, requestsOf(t, s, ancient), "one round deletes about cleanRows")
	r, err := s.GetRun(ctx, ancient)
	require.NoError(t, err)
	require.Nil(t, r.RequestsPurgedAt, "not yet marked: ids remain")
	for i := 0; i < 5; i++ {
		s.Clean(ctx, set)
	}

	// Past the record retention: gone with its sources.
	_, err = s.GetRun(ctx, ancient)
	require.ErrorIs(t, err, ErrNotFound)
	var sources int
	require.NoError(t, s.store.db.QueryRow(`SELECT COUNT(*) FROM gatex_audit_sources WHERE run_id = $1`, ancient).Scan(&sources))
	require.Zero(t, sources)
	// Past the request retention only: the run and its verdicts stay, the ids go.
	r, err = s.GetRun(ctx, middle)
	require.NoError(t, err)
	require.NotNil(t, r.RequestsPurgedAt)
	require.Zero(t, requestsOf(t, s, middle))
	src, err := s.ListSources(ctx, middle, SourceFilter{Limit: 5})
	require.NoError(t, err)
	require.Equal(t, VerdictFarming, *src[0].Verdict)
	// Recent, queued and running runs are not touched.
	for _, id := range []int64{recent, stuck, running} {
		r, err := s.GetRun(ctx, id)
		require.NoError(t, err)
		require.Nil(t, r.RequestsPurgedAt)
		require.NotZero(t, requestsOf(t, s, id))
	}

	// A shorter retention takes effect at the next round: through Tick, once an hour, with the request log off too.
	set.KeepDays, set.KeepRequestDays = 30, 5
	_, err = s.SetSettings(ctx, Update{Settings: set})
	require.NoError(t, err)
	off := New(s.store, s.settings, nil, s.log)
	now := s.now()
	off.now = func() time.Time { return now }
	off.Tick(ctx)
	require.Zero(t, requestsOf(t, s, recent), "the ids of a run older than 5 days")
	_, err = off.GetRun(ctx, middle)
	require.ErrorIs(t, err, ErrNotFound, "a run older than 30 days")
	again := oldRun(t, s, StatusDone, 10*day, 1)
	off.Tick(ctx)
	require.Equal(t, 1, requestsOf(t, s, again), "not again within the hour")
	off.now = func() time.Time { return now.Add(time.Hour) }
	off.Tick(ctx)
	require.Zero(t, requestsOf(t, s, again))
}
