package guard

// The audit trail is deleted by age, on a timer, by exactly one instance at a
// time.
//
// Why an advisory lock: every instance runs the same timer, and a DELETE that
// ran on all of them at once would fight over the same rows and hold locks long
// enough to block the gateway's inserts. pg_try_advisory_lock is the cheapest
// cross-instance mutex PostgreSQL offers: it is session-scoped, it never blocks,
// and it disappears with the connection if the holder dies.
//
// Why a dedicated connection: the lock belongs to the session, not to the
// transaction. Taking it on a pooled connection would leave it held by whatever
// query ran on that connection next, so the lock is taken, used and released on
// one *sql.Conn that is closed afterwards.

import (
	"context"
	"database/sql"
	"log/slog"
	"sync"
	"time"
)

const (
	// retentionRoundTimeout bounds one cleanup round, including the wait for a
	// connection.
	retentionRoundTimeout = 30 * time.Second
	// defaultRetentionInterval is how often the cleanup tries to run. An hour is
	// far below any sane retention window, so a skipped round costs nothing.
	defaultRetentionInterval = time.Hour
	// defaultAuditRetentionDays applies when the policy carries no window.
	defaultAuditRetentionDays = 90
	// RetentionLockID is the advisory lock key of the cleanup. It is a fixed
	// constant so every instance agrees on it, and it is exported because an
	// operator running a manual cleanup has to take the same lock. The value
	// spells "gtxguard".
	RetentionLockID int64 = 0x6774786775617264
	// retentionLockTimeout bounds releasing the lock. The loop's context may
	// already be cancelled by then, so the unlock gets its own short deadline
	// instead of inheriting a dead one.
	retentionLockTimeout = 5 * time.Second
)

// retentionWorker deletes the audit rows past the policy's retention window.
// RetentionWorker deletes the audit rows past the policy's retention window.
// It is exported so a caller can hold the value NewRetentionWorker returns.
type RetentionWorker = retentionWorker

type retentionWorker struct {
	st     *Store
	db     *sql.DB
	policy func() Policy
	log    *slog.Logger

	interval time.Duration

	// mu guards the lifecycle fields only, so Start and Stop never wait for a
	// cleanup round in progress.
	mu      sync.Mutex
	started bool
	cancel  context.CancelFunc
	done    chan struct{}
}

// newRetentionWorker builds a worker that is not running yet. policy is read on
// every round rather than captured once, so a console edit of the retention
// window takes effect without a restart.
func newRetentionWorker(st *Store, policy func() Policy, opts RuntimeOptions, log *slog.Logger) *retentionWorker {
	if opts.RetentionInterval <= 0 {
		opts.RetentionInterval = defaultRetentionInterval
	}
	if log == nil {
		log = slog.Default()
	}
	w := &retentionWorker{st: st, policy: policy, log: log, interval: opts.RetentionInterval}
	if st != nil {
		w.db = st.DB()
	}
	return w
}

// NewRetentionWorker is the exported entry point of newRetentionWorker, for the
// composition root and the integration tests, which live outside this package.
func NewRetentionWorker(st *Store, policy func() Policy, opts RuntimeOptions, log *slog.Logger) *retentionWorker {
	return newRetentionWorker(st, policy, opts, log)
}

// Start launches the cleanup loop. It is idempotent.
//
// The goroutine deliberately does not inherit ctx: it is derived from
// context.Background() and lives until Stop is called, exactly the way
// Runtime.Start detaches its poll loops. The composition root passes the
// startup context of the wiring phase, and that context is cancelled as soon as
// wiring returns; a worker that followed it would exit before its first tick
// and the trail would never be pruned. ctx is kept in the signature for the
// callers and tests that pass one, and is intentionally ignored.
func (w *retentionWorker) Start(ctx context.Context) {
	w.mu.Lock()
	if w.started {
		w.mu.Unlock()
		return
	}
	w.started = true
	bg, cancel := context.WithCancel(context.Background())
	w.cancel = cancel
	done := make(chan struct{})
	w.done = done
	w.mu.Unlock()

	go func() {
		defer close(done)
		w.loop(bg)
	}()
}

// Stop ends the loop and waits for it, bounded by ctx. It is idempotent and safe
// on a worker that was never started.
func (w *retentionWorker) Stop(ctx context.Context) {
	w.mu.Lock()
	if !w.started {
		w.mu.Unlock()
		return
	}
	w.started = false
	cancel, done := w.cancel, w.done
	w.cancel, w.done = nil, nil
	w.mu.Unlock()

	if cancel != nil {
		cancel()
	}
	if done == nil {
		return
	}
	select {
	case <-done:
	case <-ctx.Done():
		w.log.Warn("gatex: guard audit retention did not stop before the deadline", "error", ctx.Err())
	}
}

func (w *retentionWorker) loop(ctx context.Context) {
	// One round immediately: a restart must not delay the cleanup by a whole
	// interval, and the lock makes the extra round harmless when several
	// instances start together.
	w.runOnce(ctx)
	ticker := time.NewTicker(w.interval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			w.runOnce(ctx)
		}
	}
}

// runOnce deletes one round of expired rows. Every failure is logged and
// swallowed: the next tick retries, and a cleanup must never take the process
// down.
func (w *retentionWorker) runOnce(ctx context.Context) {
	// A pool that is exhausted must not park this goroutine forever: the round
	// is best effort and the next tick tries again.
	ctx, cancel := context.WithTimeout(ctx, retentionRoundTimeout)
	defer cancel()
	if w.db == nil || w.st == nil {
		return
	}
	conn, err := w.db.Conn(ctx)
	if err != nil {
		w.log.Warn("gatex: guard audit retention could not take a connection", "error", err)
		return
	}
	locked, err := w.lock(ctx, conn)
	if err != nil {
		_ = conn.Close()
		w.log.Warn("gatex: guard audit retention could not take the advisory lock", "error", err)
		return
	}
	if !locked {
		// Another instance is cleaning up right now; skipping the round is the
		// whole point of the lock.
		_ = conn.Close()
		return
	}
	defer w.release(conn)

	days := defaultAuditRetentionDays
	if w.policy != nil {
		if d := w.policy().AuditRetentionDays; d > 0 {
			days = d
		}
	}
	cutoff := time.Now().UTC().AddDate(0, 0, -days)
	n, err := w.st.DeleteEventsBefore(ctx, cutoff)
	if err != nil {
		w.log.Warn("gatex: guard audit retention could not delete the expired rows",
			"cutoff", cutoff, "deleted", n, "error", err)
		return
	}
	if n > 0 {
		w.log.Info("gatex: guard audit retention deleted expired rows",
			"cutoff", cutoff, "deleted", n)
	}
}

// lock takes the advisory lock on conn and reports whether it got it.
func (w *retentionWorker) lock(ctx context.Context, conn *sql.Conn) (bool, error) {
	var locked bool
	if err := conn.QueryRowContext(ctx, `SELECT pg_try_advisory_lock($1)`, RetentionLockID).Scan(&locked); err != nil {
		return false, err
	}
	return locked, nil
}

// release unlocks and closes the connection. The unlock must happen before the
// close: a connection returned to the pool still holding the session lock would
// block every later cleanup on this instance, and the pool would never notice.
func (w *retentionWorker) release(conn *sql.Conn) {
	ctx, cancel := context.WithTimeout(context.Background(), retentionLockTimeout)
	defer cancel()
	var unlocked bool
	if err := conn.QueryRowContext(ctx, `SELECT pg_advisory_unlock($1)`, RetentionLockID).Scan(&unlocked); err != nil {
		w.log.Warn("gatex: guard audit retention could not release the advisory lock", "error", err)
	}
	if err := conn.Close(); err != nil {
		w.log.Warn("gatex: guard audit retention could not close its connection", "error", err)
	}
}
