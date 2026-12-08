package audit

import (
	"context"
	"errors"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/gatex/reqlog"
)

// The worker: every instance ticks (and applies the retention once an hour,
// with the request log off too); a queued run is claimed by one of them
// (FOR UPDATE SKIP LOCKED) and carried out, one at a time per instance. The
// claiming instance beats while it works; a run whose beat stopped (the
// instance died or restarted) is failed by any instance. When the schedule is
// on, the run of the day before (Beijing time) is queued once its hour comes.

// staleMessage is the error of a run whose worker stopped beating.
const staleMessage = "处理中断（实例退出或重启），请重新发起"

// Start runs the worker until Stop. Without the request log it only applies
// the retention. Call it once.
func (s *Service) Start() {
	if s.started {
		return
	}
	s.started = true
	go s.run()
}

// Stop ends the worker and waits for it, at most until ctx is done. A run in
// progress is left to fail stale and be started again by hand.
func (s *Service) Stop(ctx context.Context) {
	if s == nil || !s.started {
		return
	}
	s.stopOnce.Do(func() { close(s.stop) })
	select {
	case <-s.done:
	case <-ctx.Done():
	}
}

func (s *Service) run() {
	defer close(s.done)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go func() {
		<-s.stop
		cancel()
	}()
	t := time.NewTicker(s.every)
	defer t.Stop()
	for {
		s.Tick(ctx)
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

// Tick is one round: apply the retention (once every cleanEvery), and with
// the request log queue the scheduled run, fail stale runs, carry out the
// oldest queued run. Exported for tests.
func (s *Service) Tick(ctx context.Context) {
	clean := s.now().Sub(s.lastClean) >= s.cleanEvery
	if s.scan == nil && !clean {
		return
	}
	set, err := s.settings.Get(ctx)
	if err != nil {
		s.log.Warn("gatex audit: settings unreadable", "error", err)
		return
	}
	if clean {
		s.lastClean = s.now()
		s.Clean(ctx, set)
	}
	if s.scan == nil {
		return
	}
	if set.ScheduleEnabled {
		s.schedule(ctx, set)
	}
	if n, err := s.store.FailStale(ctx, s.stale, staleMessage); err != nil {
		s.log.Warn("gatex audit: stale runs not checked", "error", err)
	} else if n > 0 {
		s.log.Warn("gatex audit: runs failed after their worker stopped", "runs", n)
	}
	run, err := s.store.Claim(ctx)
	if err != nil {
		s.log.Warn("gatex audit: claim failed", "error", err)
		return
	}
	if run != nil {
		s.process(ctx, run)
	}
}

// schedule queues the run of yesterday (Beijing time) once today's hour came.
func (s *Service) schedule(ctx context.Context, set Settings) {
	now := s.now().In(beijing)
	today := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, beijing)
	if now.Before(today.Add(time.Duration(set.ScheduleHour) * time.Hour)) {
		return
	}
	run, err := s.store.CreateRun(ctx, today.AddDate(0, 0, -1).UTC(), today.UTC(), TriggerSchedule, nil, runSettingsOf(set))
	if err != nil {
		s.log.Warn("gatex audit: scheduled run not queued", "error", err)
		return
	}
	if run != nil {
		s.log.Info("gatex audit: scheduled run queued", "run", run.ID, "window_start", run.WindowStart)
	}
}

// process carries out a claimed run: scan, score, store, review. The scoring
// figures are the run's (as it was queued); whether it reviews, and with which
// model, is the settings' when it is carried out, and recorded on the run. A
// run that stopped being this worker's (failed stale meanwhile) is left as it
// is.
func (s *Service) process(ctx context.Context, run *Run) {
	log := s.log.With("run", run.ID)
	log.Info("gatex audit: run started", "window_start", run.WindowStart, "window_end", run.WindowEnd)
	set, err := s.settings.Get(ctx)
	if err != nil {
		s.finish(ctx, run, Outcome{Status: StatusFailed, Error: "审计设置读取失败"})
		return
	}
	rs := run.Settings
	if rs.MaxDocs <= 0 {
		rs = runSettingsOf(set)
	}
	var rows []Features
	var read, parsed int64
	last := s.now()
	beat := func() error {
		cancel, err := s.store.Beat(ctx, run.ID, read, parsed)
		if err != nil {
			return err
		}
		if cancel {
			return errCancelled
		}
		return nil
	}
	_, truncated, err := s.scan.ScanDocs(ctx, run.WindowStart, run.WindowEnd, rs.MaxDocs, func(d *reqlog.Document) error {
		read++
		if f, ok := FeaturesOf(d); ok {
			rows = append(rows, f)
			parsed++
		}
		if s.now().Sub(last) >= s.beat {
			last = s.now()
			return beat()
		}
		return nil
	})
	if errors.Is(err, errLost) {
		log.Warn("gatex audit: run taken away while scanning")
		return
	}
	if errors.Is(err, errCancelled) {
		s.finish(ctx, run, Outcome{Status: StatusCancelled, DocsRead: read, DocsParsed: parsed})
		return
	}
	if err != nil {
		if ctx.Err() != nil {
			return // stopping: the run fails stale and can be started again
		}
		log.Warn("gatex audit: scan failed", "error", err)
		s.finish(ctx, run, Outcome{Status: StatusFailed, DocsRead: read, DocsParsed: parsed, Error: describe(err)})
		return
	}
	allowed, err := s.store.AllowSet(ctx)
	if err != nil {
		s.finish(ctx, run, Outcome{Status: StatusFailed, DocsRead: read, DocsParsed: parsed, Error: describe(err)})
		return
	}
	list := Sources(rows)
	rows = nil
	cands := Candidates(list, rs.Top, rs.MinScore, rs.Biggest, allowed)
	stored := sourceRows(list, cands, allowed, rs.Samples)
	ids, err := s.store.SaveSources(ctx, run.ID, stored)
	if err != nil {
		s.finish(ctx, run, Outcome{Status: StatusFailed, DocsRead: read, DocsParsed: parsed, Error: describe(err)})
		return
	}
	out := Outcome{Status: StatusDone, DocsRead: read, DocsParsed: parsed, Sources: len(list), Candidates: len(cands), Truncated: truncated}
	rs.Review, rs.Model = set.Reviewable(), set.LLMModel
	if !rs.Review {
		rs.Model = ""
	}
	if err := s.store.SetCounts(ctx, run.ID, read, parsed, out.Sources, out.Candidates, truncated, rs); errors.Is(err, errLost) {
		log.Warn("gatex audit: run taken away before review")
		return
	} else if err != nil {
		log.Warn("gatex audit: counts not recorded", "error", err)
	}
	if rs.Review {
		for _, row := range stored {
			if !row.Candidate {
				continue
			}
			err := beat()
			if errors.Is(err, errLost) {
				log.Warn("gatex audit: run taken away while reviewing")
				return
			}
			if errors.Is(err, errCancelled) {
				out.Status = StatusCancelled
				break
			}
			if ctx.Err() != nil {
				return
			}
			src := sourceOf(list, row.Fingerprint)
			v := s.reviewOne(ctx, set, src, row.Samples)
			if err := s.store.SaveVerdict(ctx, ids[row.Fingerprint], v, set.LLMModel); err != nil {
				log.Warn("gatex audit: verdict not recorded", "error", err)
			}
		}
	}
	s.finish(ctx, run, out)
}

func sourceOf(list []*Source, fp string) *Source {
	for _, s := range list {
		if s.Fingerprint == fp {
			return s
		}
	}
	return &Source{Fingerprint: fp}
}

func (s *Service) finish(ctx context.Context, run *Run, o Outcome) {
	if err := s.store.Finish(context.WithoutCancel(ctx), run.ID, o); errors.Is(err, errLost) {
		s.log.Warn("gatex audit: run end not recorded, the run was taken away", "run", run.ID, "status", o.Status)
		return
	} else if err != nil {
		s.log.Warn("gatex audit: run end not recorded", "run", run.ID, "error", err)
		return
	}
	s.log.Info("gatex audit: run finished", "run", run.ID, "status", o.Status, "read", o.DocsRead, "sources", o.Sources, "candidates", o.Candidates)
}

// The retention, per round: at most cleanRuns runs and about cleanRows
// request ids (a large backlog, e.g. after the retention was shortened, is
// worked off over the following rounds). Variables only so tests can shrink
// them.
var (
	cleanRuns       = 100
	cleanRows int64 = 500000
)

// Clean applies the retention: the request ids of the finished runs whose
// window ended more than KeepRequestDays ago, then those runs older than
// KeepDays (with their sources). Every instance may run it; the deletes are
// idempotent. Exported for tests.
func (s *Service) Clean(ctx context.Context, set Settings) {
	now := s.now()
	runs, err := s.store.RunsHoldingRequests(ctx, now.AddDate(0, 0, -set.KeepRequestDays), cleanRuns)
	if err != nil {
		s.log.Warn("gatex audit: retention not applied", "error", err)
		return
	}
	var purged int64
	for _, id := range runs {
		n, done, err := s.store.PurgeRequests(ctx, id, cleanRows-purged)
		purged += n
		if err != nil {
			s.log.Warn("gatex audit: request ids not purged", "run", id, "error", err)
			return
		}
		if !done || purged >= cleanRows {
			break
		}
	}
	deleted, err := s.store.DeleteRuns(ctx, now.AddDate(0, 0, -set.KeepDays), cleanRuns)
	if err != nil {
		s.log.Warn("gatex audit: old runs not deleted", "error", err)
		return
	}
	if purged > 0 || deleted > 0 {
		s.log.Info("gatex audit: retention applied", "request_ids", purged, "runs", deleted)
	}
}
