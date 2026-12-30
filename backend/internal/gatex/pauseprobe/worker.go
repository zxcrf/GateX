package pauseprobe

import (
	"context"
	"errors"
	"log/slog"
	"sort"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/Wei-Shaw/sub2api/internal/service"
)

// The probe's timing and limits.
const (
	// FirstProbeAfter: a pause is first probed this long after it began.
	FirstProbeAfter = 30 * time.Second
	// RetryAfter: after a probe (of any outcome) the account waits this long
	// before the next one.
	RetryAfter = 30 * time.Second
	// ScanInterval: how often each replica looks for paused accounts. A
	// replica also scans at the moment a probe it knows of falls due, so a
	// probe runs on time rather than on the next scan after it.
	ScanInterval = 5 * time.Second
	// ProbeTimeout bounds one probe (the account test).
	ProbeTimeout = 20 * time.Second
	// MaxConcurrent: probes running at once, per replica.
	MaxConcurrent = 4
	// ScanLimit: paused accounts looked at per scan.
	ScanLimit = 1000
	// lockTTL: the per-account lock outlives a probe and its clears.
	lockTTL = ProbeTimeout + 10*time.Second
	// reasonMaxRunes shortens a failure reason for the status.
	reasonMaxRunes = 160
)

// Tester runs an account's connection test (service.AccountTestService).
type Tester interface {
	RunTestBackground(ctx context.Context, accountID int64, modelID string) (*service.ScheduledTestResult, error)
}

// Clearer ends one kind of pause when the row still holds the observed one
// (service.RateLimitService, gatex_pause_probe.go).
type Clearer interface {
	GatexClearOverload(ctx context.Context, id int64, observedUntil time.Time) (bool, error)
	GatexClearTempUnschedulable(ctx context.Context, id int64, observedUntil time.Time, observedReason string) (bool, error)
	GatexClearFallbackRateLimit(ctx context.Context, id int64, observedResetAt time.Time) (bool, error)
	GatexClearModelRateLimit(ctx context.Context, id int64, scope string, observedResetAt time.Time) (bool, error)
}

// Accounts loads accounts (service.AccountRepository).
type Accounts interface {
	GetByIDs(ctx context.Context, ids []int64) ([]*service.Account, error)
}

// Worker probes the paused accounts. Every replica runs one; the Redis lock and
// the shared status make one probe per account per RetryAfter.
type Worker struct {
	src      Source
	accounts Accounts
	tester   Tester
	clearer  Clearer
	store    *Store
	now      func() time.Time
	log      *slog.Logger

	sem      chan struct{}
	mu       sync.Mutex
	inflight map[int64]bool
	wg       sync.WaitGroup
	// wake: the next due time of an account a finished probe left paused,
	// for Run to scan at.
	wake chan time.Time
}

// Deps are the worker's collaborators. Now is optional (time.Now).
type Deps struct {
	Source   Source
	Accounts Accounts
	Tester   Tester
	Clearer  Clearer
	Store    *Store
	Now      func() time.Time
	Log      *slog.Logger
}

// New returns a worker.
func New(d Deps) *Worker {
	now := d.Now
	if now == nil {
		now = time.Now
	}
	log := d.Log
	if log == nil {
		log = slog.Default()
	}
	return &Worker{
		src: d.Source, accounts: d.Accounts, tester: d.Tester, clearer: d.Clearer, store: d.Store,
		now: now, log: log.With("component", "gatex.pauseprobe"),
		sem: make(chan struct{}, MaxConcurrent), inflight: map[int64]bool{},
		wake: make(chan time.Time, MaxConcurrent),
	}
}

// Run scans at once, then every ScanInterval and whenever a known probe falls
// due before that (see nextScan), until ctx ends; then it waits for running
// probes.
func (w *Worker) Run(ctx context.Context) {
	defer w.Wait()
	timer := time.NewTimer(0)
	defer timer.Stop()
	var at time.Time // when the timer fires
	for {
		select {
		case <-ctx.Done():
			return
		case due := <-w.wake:
			if due.Before(at) {
				at = due
				timer.Reset(at.Sub(w.now()))
			}
			continue
		case <-timer.C:
		}
		due := w.Tick(ctx)
		now := w.now()
		at = nextScan(now, due)
		timer.Reset(at.Sub(now))
	}
}

// nextScan: when the scan after one that ended at now runs: ScanInterval
// later, or at due (the earliest probe it saw coming) if that is sooner.
func nextScan(now, due time.Time) time.Time {
	next := now.Add(ScanInterval)
	if !due.IsZero() && due.Before(next) {
		return due
	}
	return next
}

// wakeBy asks Run to scan by due (zero: no ask). A full queue drops the ask:
// the regular scan still comes within ScanInterval.
func (w *Worker) wakeBy(due time.Time) {
	if due.IsZero() {
		return
	}
	select {
	case w.wake <- due:
	default:
	}
}

// Wait waits for the probes Tick started.
func (w *Worker) Wait() { w.wg.Wait() }

// Tick is one scan: it reads the paused accounts and starts the probes that
// are due (at most MaxConcurrent running; one that finds no slot is due again
// next scan). It does not wait for them. It returns the earliest time a probe
// of an account it left falls due (zero: none).
func (w *Worker) Tick(ctx context.Context) time.Time {
	now := w.now()
	ids, err := w.src.PausedAccountIDs(ctx, now, ScanLimit)
	if err != nil {
		if ctx.Err() == nil {
			w.log.Warn("gatex_pause_probe_scan_failed", "error", err)
		}
		return time.Time{}
	}
	ids = w.notInflight(ids)
	if len(ids) == 0 {
		return time.Time{}
	}
	accs, err := w.accounts.GetByIDs(ctx, ids)
	if err != nil {
		if ctx.Err() == nil {
			w.log.Warn("gatex_pause_probe_load_failed", "error", err)
		}
		return time.Time{}
	}
	sort.Slice(accs, func(i, j int) bool { return accs[i].ID < accs[j].ID })
	statuses, err := w.store.Statuses(ctx, ids)
	if err != nil {
		w.log.Warn("gatex_pause_probe_status_read_failed", "error", err)
		return time.Time{}
	}
	var soonest time.Time
	for _, a := range accs {
		if a == nil || ctx.Err() != nil {
			continue
		}
		d, err := w.decide(ctx, a, statuses[a.ID], now)
		if err != nil {
			w.log.Warn("gatex_pause_probe_decide_failed", "account_id", a.ID, "error", err)
			continue
		}
		if !d.probe {
			if next := w.keepNextLocked(ctx, a.ID, statuses[a.ID], d); !next.IsZero() && (soonest.IsZero() || next.Before(soonest)) {
				soonest = next
			}
			continue
		}
		select {
		case w.sem <- struct{}{}:
		default:
			continue // every slot busy: due again next scan
		}
		w.mu.Lock()
		w.inflight[a.ID] = true
		w.mu.Unlock()
		w.wg.Add(1)
		go func(id int64) {
			defer func() {
				w.mu.Lock()
				delete(w.inflight, id)
				w.mu.Unlock()
				<-w.sem
				w.wg.Done()
			}()
			w.probeLocked(ctx, id)
		}(a.ID)
	}
	return soonest
}

func (w *Worker) notInflight(ids []int64) []int64 {
	w.mu.Lock()
	defer w.mu.Unlock()
	out := ids[:0:0]
	for _, id := range ids {
		if !w.inflight[id] {
			out = append(out, id)
		}
	}
	return out
}

// decision is what one look at an account concludes.
type decision struct {
	probe bool
	// skip: why the account is not probed ("" = it may be).
	skip string
	// The pauses the probe tests (due now) and the ones it leaves.
	due, later []Pause
	// pick: the model to probe with (probe only).
	pick choice
	// next: when the account is due next; until: the latest end of its
	// probeable pauses (zero: none).
	next, until time.Time
	// reason: why a due probe cannot run (no model).
	reason string
}

// decide classifies account a at now and says whether a probe is due.
func (w *Worker) decide(ctx context.Context, a *service.Account, st Status, now time.Time) (decision, error) {
	if a.Platform == service.PlatformGrok {
		// The Grok test writes its own temporary pause when it fails, which
		// could outlast the one probed: a probe must never extend a pause.
		return decision{skip: "platform_grok"}, nil
	}
	fb := false
	if a.RateLimitResetAt != nil && now.Before(*a.RateLimitResetAt) {
		var err error
		if fb, err = w.store.IsFallback429(ctx, a.ID, *a.RateLimitResetAt); err != nil {
			return decision{}, err
		}
	}
	plan := Classify(a, fb, now)
	if plan.Skip != "" || plan.Empty() {
		return decision{skip: plan.Skip}, nil
	}
	var d decision
	all := append(append([]Pause{}, plan.Account...), plan.Models...)
	for i := range all {
		p := &all[i]
		if p.Start.IsZero() {
			seen, err := w.store.FirstSeen(ctx, a.ID, *p, now)
			if err != nil {
				return decision{}, err
			}
			p.Start = seen
		}
		if p.Until.After(d.until) {
			d.until = p.Until
		}
		if !now.Before(p.Start.Add(FirstProbeAfter)) {
			d.due = append(d.due, *p)
		} else {
			d.later = append(d.later, *p)
		}
	}
	retryAt := time.Time{}
	if st.LastAt != nil {
		retryAt = st.LastAt.Add(RetryAfter)
	}
	d.next = nextDue(all, retryAt)
	if len(d.due) == 0 || now.Before(retryAt) {
		return d, nil
	}

	var dueAccount, dueModels []Pause
	for _, p := range d.due {
		if p.Kind == KindModel {
			dueModels = append(dueModels, p)
		} else {
			dueAccount = append(dueAccount, p)
		}
	}
	cands, err := w.src.CatalogModels(ctx, a.ID)
	if err != nil {
		return decision{}, err
	}
	if len(cands) == 0 {
		cands = MappingCandidates(a)
	}
	if len(dueAccount) > 0 {
		if pick, ok := pickModel(a, cands, plan.Blocked, "", dueModels); ok {
			d.probe, d.pick = true, pick
			return d, nil
		}
	} else {
		for _, p := range dueModels {
			if pick, ok := pickModel(a, cands, plan.Blocked, p.Scope, dueModels); ok {
				d.probe, d.pick = true, pick
				return d, nil
			}
		}
	}
	d.reason = "no_model"
	return d, nil
}

// nextDue: the earliest time a probe of pauses will be due, no earlier than
// retryAt, among the pauses that are still running then (zero: none).
func nextDue(pauses []Pause, retryAt time.Time) time.Time {
	var next time.Time
	for _, p := range pauses {
		at := p.Start.Add(FirstProbeAfter)
		if at.Before(retryAt) {
			at = retryAt
		}
		if !at.Before(p.Until) {
			continue // the pause ends first
		}
		if next.IsZero() || at.Before(next) {
			next = at
		}
	}
	return next
}

// keepNext keeps the shared status's next probe time (and, for a due probe
// that cannot run, records why) in step with decision d. It returns that next
// probe time (zero: none).
func (w *Worker) keepNext(ctx context.Context, id int64, st Status, d decision) time.Time {
	now := w.now()
	if d.reason != "" {
		// Due, but no model to probe with: recorded as a failed attempt so the
		// list says why, and retried after RetryAfter.
		st.LastAt, st.LastOK, st.LastReason, st.LastModel, st.Cleared = &now, false, d.reason, "", nil
		next := now.Add(RetryAfter)
		st.NextAt, st.Until = timePtr(next, d.until), timePtr(d.until, time.Time{})
		w.writeStatus(ctx, id, st)
		w.log.Info("gatex_pause_probe", "account_id", id, "result", "skipped", "reason", d.reason,
			"kinds", kinds(d.due), "classes", classes(d.due), "next_at", next)
		return derefTime(st.NextAt)
	}
	next, until := plannedNext(d)
	if !sameTime(st.NextAt, next) || !sameTime(st.Until, until) {
		st.NextAt, st.Until = next, until
		w.writeStatus(ctx, id, st)
	}
	return derefTime(next)
}

// plannedNext: the next probe time and pause end the status keeps for d.
func plannedNext(d decision) (next, until *time.Time) {
	if d.skip != "" || (d.next.IsZero() && d.until.IsZero()) {
		return nil, nil
	}
	return timePtr(d.next, d.until), timePtr(d.until, time.Time{})
}

// keepNextLocked is keepNext for a scan, whose account and status were read
// apart: a probe on another replica may have ended between the two reads, and
// writing the status from them would put back the pause that probe cleared. A
// change is written under the account's lock from both read again, as
// probeLocked does; while another replica holds the lock, its probe writes the
// status.
func (w *Worker) keepNextLocked(ctx context.Context, id int64, st Status, d decision) time.Time {
	next, until := plannedNext(d)
	if d.reason == "" && sameTime(st.NextAt, next) && sameTime(st.Until, until) {
		return derefTime(next)
	}
	token, ok, err := w.store.Lock(ctx, id, lockTTL)
	if err != nil || !ok {
		if err != nil {
			w.log.Warn("gatex_pause_probe_lock_failed", "account_id", id, "error", err)
		}
		return derefTime(next)
	}
	defer w.store.Unlock(ctx, id, token)
	accs, err := w.accounts.GetByIDs(ctx, []int64{id})
	if err != nil || len(accs) == 0 || accs[0] == nil {
		return time.Time{}
	}
	if st, err = w.store.Status(ctx, id); err != nil {
		return time.Time{}
	}
	now := w.now()
	if d, err = w.decide(ctx, accs[0], st, now); err != nil {
		return time.Time{}
	}
	if d.probe {
		return now // due now: the next scan probes it
	}
	return w.keepNext(ctx, id, st, d)
}

// probeLocked takes the account's lock, looks again (another replica may have
// probed or the pause ended), probes, and ends the pauses a success disproves.
func (w *Worker) probeLocked(ctx context.Context, id int64) {
	token, ok, err := w.store.Lock(ctx, id, lockTTL)
	if err != nil || !ok {
		if err != nil {
			w.log.Warn("gatex_pause_probe_lock_failed", "account_id", id, "error", err)
		}
		return
	}
	defer w.store.Unlock(ctx, id, token)

	accs, err := w.accounts.GetByIDs(ctx, []int64{id})
	if err != nil || len(accs) == 0 || accs[0] == nil {
		return
	}
	a := accs[0]
	st, err := w.store.Status(ctx, id)
	if err != nil {
		return
	}
	now := w.now()
	d, err := w.decide(ctx, a, st, now)
	if err != nil || !d.probe {
		if err == nil {
			w.wakeBy(w.keepNext(ctx, id, st, d))
		}
		return
	}

	pctx, cancel := context.WithTimeout(ctx, ProbeTimeout)
	res, err := w.tester.RunTestBackground(pctx, id, d.pick.Model)
	timedOut := errors.Is(pctx.Err(), context.DeadlineExceeded)
	cancel()
	if ctx.Err() != nil {
		return // shutting down: no verdict
	}
	ok = err == nil && res != nil && res.Status == "success" && !timedOut
	reason := ""
	latency := int64(0)
	if res != nil {
		latency = res.LatencyMs
	}
	switch {
	case ok:
	case timedOut:
		reason = "timeout"
	case err != nil:
		reason = err.Error()
	case res == nil:
		reason = "no result"
	default:
		reason = res.ErrorMessage
	}

	var cleared []Kind
	var clearErrs []string
	remaining := append([]Pause{}, d.later...)
	for _, p := range d.due {
		if !ok || (p.Kind == KindModel && !d.pick.Covers[p.Scope]) {
			remaining = append(remaining, p)
			continue
		}
		done, err := w.clear(ctx, id, p)
		if err != nil {
			clearErrs = append(clearErrs, string(p.Kind)+": "+err.Error())
			remaining = append(remaining, p)
			continue
		}
		if done {
			cleared = append(cleared, p.Kind)
		}
	}

	end := w.now()
	until := time.Time{}
	for _, p := range remaining {
		if p.Until.After(until) {
			until = p.Until
		}
	}
	next := nextDue(remaining, end.Add(RetryAfter))
	st = Status{
		LastAt: &end, LastOK: ok, LastReason: shorten(reason), LastModel: d.pick.Model, Cleared: cleared,
		NextAt: timePtr(next, time.Time{}), Until: timePtr(until, time.Time{}),
	}
	w.writeStatus(ctx, id, st)
	w.wakeBy(next)

	attrs := []any{
		"account_id", id, "platform", a.Platform, "model", d.pick.Model, "upstream_model", d.pick.Upstream,
		"kinds", kinds(d.due), "classes", classes(d.due), "scopes", scopes(d.due),
		"paused_for_ms", end.Sub(earliestStart(d.due)).Milliseconds(),
		"result", map[bool]string{true: "success", false: "failure"}[ok],
		"latency_ms", latency, "cleared", cleared,
	}
	if reason != "" {
		attrs = append(attrs, "reason", shorten(reason))
	}
	if len(clearErrs) > 0 {
		attrs = append(attrs, "clear_errors", clearErrs)
	}
	if !next.IsZero() {
		attrs = append(attrs, "next_at", next)
	}
	w.log.Info("gatex_pause_probe", attrs...)
}

// clear ends pause p of account id through the matching service clear.
func (w *Worker) clear(ctx context.Context, id int64, p Pause) (bool, error) {
	switch p.Kind {
	case KindOverload:
		return w.clearer.GatexClearOverload(ctx, id, p.Until)
	case KindTempUnsched:
		return w.clearer.GatexClearTempUnschedulable(ctx, id, p.Until, p.Reason)
	case KindRateLimit:
		return w.clearer.GatexClearFallbackRateLimit(ctx, id, p.Until)
	case KindModel:
		return w.clearer.GatexClearModelRateLimit(ctx, id, p.Scope, p.Until)
	}
	return false, nil
}

func (w *Worker) writeStatus(ctx context.Context, id int64, st Status) {
	if err := w.store.SetStatus(ctx, id, st); err != nil && ctx.Err() == nil {
		w.log.Warn("gatex_pause_probe_status_write_failed", "account_id", id, "error", err)
	}
}

func timePtr(t, unless time.Time) *time.Time {
	if t.IsZero() || (!unless.IsZero() && !t.Before(unless)) {
		return nil
	}
	return &t
}

func derefTime(t *time.Time) time.Time {
	if t == nil {
		return time.Time{}
	}
	return *t
}

func sameTime(a, b *time.Time) bool {
	if a == nil || b == nil {
		return a == nil && b == nil
	}
	return a.UnixMilli() == b.UnixMilli()
}

func shorten(s string) string {
	s = strings.Join(strings.Fields(s), " ")
	if utf8.RuneCountInString(s) <= reasonMaxRunes {
		return s
	}
	r := []rune(s)
	return string(r[:reasonMaxRunes]) + "…"
}

func earliestStart(ps []Pause) time.Time {
	var t time.Time
	for _, p := range ps {
		if t.IsZero() || p.Start.Before(t) {
			t = p.Start
		}
	}
	return t
}

func kinds(ps []Pause) []string {
	out := make([]string, len(ps))
	for i, p := range ps {
		out[i] = string(p.Kind)
	}
	return out
}

func classes(ps []Pause) []string {
	out := make([]string, len(ps))
	for i, p := range ps {
		out[i] = p.Class
	}
	return out
}

func scopes(ps []Pause) []string {
	var out []string
	for _, p := range ps {
		if p.Scope != "" {
			out = append(out, p.Scope)
		}
	}
	return out
}
