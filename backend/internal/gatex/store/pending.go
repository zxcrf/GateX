package store

import (
	"context"
	"time"

	"github.com/lib/pq"

	"github.com/Wei-Shaw/sub2api/internal/gatex/domain"
)

// The projection queue (gatex_projection_pending): upstream rows whose status and
// allowed groups must be recomputed from the GateX truth. Enqueue in the SAME
// transaction as the GateX change (the ctx of Store.WithTx); the projector
// removes a row only through ClearPending's compare-and-delete.
//
// Why a version and not enqueued_at: enqueued_at is the transaction START time,
// so a transaction that began before the projector read the truth but commits
// after it would look "old" and its enqueue would be deleted unseen. The version
// is bumped by every enqueue (an upsert takes the row lock, so a delete that
// raced it re-evaluates and matches nothing).

// A re-enqueue resets next_attempt_at (the state changed: try at once) but keeps
// attempts.
const enqueueTail = ` ON CONFLICT (native_user_id) DO UPDATE
SET reason = EXCLUDED.reason, enqueued_at = NOW(), next_attempt_at = NOW(), version = nextval('gatex_projection_pending_seq')`

// EnqueueProjectionIDs enqueues upstream user ids (set-based).
func (s *Store) EnqueueProjectionIDs(ctx context.Context, ids []int64, reason string) error {
	if len(ids) == 0 {
		return nil
	}
	_, err := s.ex(ctx).ExecContext(ctx,
		`INSERT INTO gatex_projection_pending (native_user_id, reason) SELECT DISTINCT x, $2 FROM unnest($1::bigint[]) AS x`+enqueueTail,
		pq.Array(ids), reason)
	return mapErr(err)
}

// EnqueueAllMembers enqueues every non-removed member row on ex (a caller's
// *sql.Tx). Used when the public gateway group is created: every member's
// allowed groups gain it (ReadMemberTruth), so every row needs projecting.
func EnqueueAllMembers(ctx context.Context, ex Executor, reason string) error {
	_, err := ex.ExecContext(ctx,
		`INSERT INTO gatex_projection_pending (native_user_id, reason)
SELECT m.native_user_id, $1 FROM gatex_members m WHERE m.deleted_at IS NULL AND m.status <> 'removed'`+enqueueTail,
		reason)
	return mapErr(err)
}

// EnqueueProjectionMember enqueues one member's upstream row.
func (s *Store) EnqueueProjectionMember(ctx context.Context, memberID int64, reason string) error {
	_, err := s.ex(ctx).ExecContext(ctx,
		`INSERT INTO gatex_projection_pending (native_user_id, reason) SELECT native_user_id, $2 FROM gatex_members WHERE id = $1`+enqueueTail,
		memberID, reason)
	return mapErr(err)
}

// EnqueueProjectionUser enqueues every non-removed member row of a person.
func (s *Store) EnqueueProjectionUser(ctx context.Context, gatexUserID int64, reason string) error {
	_, err := s.ex(ctx).ExecContext(ctx,
		`INSERT INTO gatex_projection_pending (native_user_id, reason)
SELECT m.native_user_id, $2 FROM gatex_members m WHERE m.gatex_user_id = $1 AND m.deleted_at IS NULL AND m.status <> 'removed'`+enqueueTail,
		gatexUserID, reason)
	return mapErr(err)
}

// EnqueueProjectionTeam enqueues the non-removed member rows of exactly one team.
func (s *Store) EnqueueProjectionTeam(ctx context.Context, teamID int64, reason string) error {
	_, err := s.ex(ctx).ExecContext(ctx,
		`INSERT INTO gatex_projection_pending (native_user_id, reason)
SELECT m.native_user_id, $2 FROM gatex_members m WHERE m.team_id = $1 AND m.deleted_at IS NULL AND m.status <> 'removed'`+enqueueTail,
		teamID, reason)
	return mapErr(err)
}

// EnqueueProjectionSubtree enqueues the non-removed member rows of a team and all
// its descendants, using the team's path AS SEEN BY THE TRANSACTION (so call it
// after MoveTeam in the same transaction to cover the new position).
func (s *Store) EnqueueProjectionSubtree(ctx context.Context, teamID int64, reason string) error {
	_, err := s.ex(ctx).ExecContext(ctx,
		`INSERT INTO gatex_projection_pending (native_user_id, reason)
SELECT m.native_user_id, $2 FROM gatex_members m JOIN gatex_teams t ON t.id = m.team_id
WHERE t.path LIKE (SELECT path FROM gatex_teams WHERE id = $1) || '%' AND t.deleted_at IS NULL
  AND m.deleted_at IS NULL AND m.status <> 'removed'`+enqueueTail,
		teamID, reason)
	return mapErr(err)
}

// PendingVersion returns the queue version of a row (ok=false when not queued)
// using ex (nil = the pool). Read it BEFORE reading the truth.
func (s *Store) PendingVersion(ctx context.Context, ex Executor, nativeUserID int64) (version int64, ok bool, err error) {
	if ex == nil {
		ex = s.db
	}
	rows, err := ex.QueryContext(ctx, `SELECT version FROM gatex_projection_pending WHERE native_user_id = $1`, nativeUserID)
	if err != nil {
		return 0, false, err
	}
	defer func() { _ = rows.Close() }()
	if rows.Next() {
		ok = true
		err = rows.Scan(&version)
	}
	return version, ok, err
}

// ClearPending deletes the queue row if its version is still `version`
// (compare-and-delete: a concurrent re-enqueue survives). It requires the row's
// advisory lock: a *RowLock can only be produced by AcquireRowLock, so deleting a
// queue entry without holding the lock does not compile. Call it only after a
// truth read and an upstream read that were both taken under that lock, with
// `version` read before the truth.
func (s *Store) ClearPending(ctx context.Context, lk *RowLock, version int64) (bool, error) {
	res, err := lk.conn.ExecContext(ctx, `DELETE FROM gatex_projection_pending WHERE native_user_id = $1 AND version = $2`, lk.nativeID, version)
	if err != nil {
		return false, err
	}
	n, _ := res.RowsAffected()
	return n > 0, nil
}

// Retry policy of a failing row: 5 s * 2^(attempts-1), capped at 10 minutes, with
// +-20% jitter.
const (
	backoffBase = 5.0
	backoffCap  = 600.0
)

// StuckAttempts is the attempts threshold above which a row is reported as stuck.
const StuckAttempts = 10

// MarkPendingFailed records a failed projection: it upserts the queue row, bumps
// attempts, stores last_error and pushes next_attempt_at out by the backoff. If
// the row was re-enqueued since `seenVersion` was read (a newer state to
// project), next_attempt_at is left alone so the new state is tried at once.
// seenVersion 0 means "no version known".
func (s *Store) MarkPendingFailed(ctx context.Context, ex Executor, nativeUserID int64, reason, lastError string, seenVersion int64) error {
	if ex == nil {
		ex = s.db
	}
	if len(lastError) > 500 {
		lastError = lastError[:500]
	}
	_, err := ex.ExecContext(ctx, `
INSERT INTO gatex_projection_pending (native_user_id, reason, attempts, last_error, next_attempt_at)
VALUES ($1, $2, 1, $3, NOW() + make_interval(secs => $4::double precision * (0.8 + random() * 0.4)))
ON CONFLICT (native_user_id) DO UPDATE SET
  attempts = gatex_projection_pending.attempts + 1,
  last_error = EXCLUDED.last_error,
  next_attempt_at = CASE WHEN $5::bigint = 0 OR gatex_projection_pending.version = $5::bigint
    THEN NOW() + make_interval(secs => LEAST($6::double precision, $4::double precision * power(2, gatex_projection_pending.attempts)) * (0.8 + random() * 0.4))
    ELSE gatex_projection_pending.next_attempt_at END`,
		nativeUserID, reason, lastError, backoffBase, seenVersion, backoffCap)
	return err
}

// PendingRow is a queue entry.
type PendingRow struct {
	NativeUserID  int64
	Reason        string
	EnqueuedAt    time.Time
	NextAttemptAt time.Time
	Attempts      int
	LastError     string
}

func scanPending(r scanner) (PendingRow, error) {
	var p PendingRow
	var le *string
	err := r.Scan(&p.NativeUserID, &p.Reason, &p.EnqueuedAt, &p.NextAttemptAt, &p.Attempts, &le)
	if le != nil {
		p.LastError = *le
	}
	return p, err
}

// ListPending returns up to limit queue rows that are DUE (next_attempt_at <= now),
// ordered by next_attempt_at then id, so rows in backoff never block healthy ones.
func (s *Store) ListPending(ctx context.Context, limit int) ([]PendingRow, error) {
	if limit <= 0 {
		limit = 100
	}
	return queryAll(ctx, s.ex(ctx), scanPending, `SELECT native_user_id, reason, enqueued_at, next_attempt_at, attempts, last_error
FROM gatex_projection_pending WHERE next_attempt_at <= NOW() ORDER BY next_attempt_at, native_user_id LIMIT $1`, limit)
}

// StuckRow describes a queue row that keeps failing.
type StuckRow struct {
	NativeUserID int64
	Attempts     int
	LastError    string // truncated to 200 characters
}

// PendingStats summarises the queue.
type PendingStats struct {
	Count       int
	OldestAge   time.Duration // age of the oldest entry, zero when empty
	MaxAttempts int
	Due         int // ready now
	Backoff     int // waiting for next_attempt_at
	Stuck       int // attempts >= StuckAttempts
	// StuckRows lists up to 20 stuck rows for the operator.
	StuckRows []StuckRow
}

// PendingStats reads the queue summary (for monitoring).
func (s *Store) PendingStats(ctx context.Context) (PendingStats, error) {
	var st PendingStats
	var age *float64
	rows, err := s.ex(ctx).QueryContext(ctx, `SELECT COUNT(*), EXTRACT(EPOCH FROM (NOW() - MIN(enqueued_at))), COALESCE(MAX(attempts), 0),
  COUNT(*) FILTER (WHERE next_attempt_at <= NOW()), COUNT(*) FILTER (WHERE next_attempt_at > NOW()),
  COUNT(*) FILTER (WHERE attempts >= $1) FROM gatex_projection_pending`, StuckAttempts)
	if err != nil {
		return st, err
	}
	if rows.Next() {
		if err := rows.Scan(&st.Count, &age, &st.MaxAttempts, &st.Due, &st.Backoff, &st.Stuck); err != nil {
			_ = rows.Close()
			return st, err
		}
	}
	if err := rows.Close(); err != nil {
		return st, err
	}
	if age != nil && *age > 0 {
		st.OldestAge = time.Duration(*age * float64(time.Second))
	}
	if st.Stuck > 0 {
		st.StuckRows, err = queryAll(ctx, s.ex(ctx), func(r scanner) (StuckRow, error) {
			var x StuckRow
			var le *string
			err := r.Scan(&x.NativeUserID, &x.Attempts, &le)
			if le != nil {
				x.LastError = *le
				if len(x.LastError) > 200 {
					x.LastError = x.LastError[:200]
				}
			}
			return x, err
		}, `SELECT native_user_id, attempts, last_error FROM gatex_projection_pending WHERE attempts >= $1
ORDER BY attempts DESC, native_user_id LIMIT 20`, StuckAttempts)
	}
	return st, err
}

// ProjectionRow is a member row prepared for projection ordering.
type ProjectionRow struct {
	MemberID       int64
	NativeUserID   int64
	UpstreamStatus string
}

// ListProjectionRows lists the non-removed members under scopePath with the
// current upstream status of their rows (one query), so a caller can project
// rows that are active first when disabling.
func (s *Store) ListProjectionRows(ctx context.Context, scopePath string) ([]ProjectionRow, error) {
	if err := domain.ValidatePath(scopePath); err != nil {
		return nil, err
	}
	return queryAll(ctx, s.ex(ctx), func(r scanner) (ProjectionRow, error) {
		var p ProjectionRow
		var st *string
		err := r.Scan(&p.MemberID, &p.NativeUserID, &st)
		if st != nil {
			p.UpstreamStatus = *st
		}
		return p, err
	}, `SELECT m.id, m.native_user_id, u.status FROM gatex_members m JOIN gatex_teams t ON t.id = m.team_id
LEFT JOIN gatex_gateway_users u ON u.id = m.native_user_id AND u.deleted_at IS NULL
WHERE t.path LIKE $1 || '%' AND t.deleted_at IS NULL AND m.deleted_at IS NULL AND m.status <> 'removed'
ORDER BY m.id`, scopePath)
}
