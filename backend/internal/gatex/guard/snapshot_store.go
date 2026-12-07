package guard

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
)

const snapshotCols = `version, rule_count, checksum, payload, status, note, published_at,
       published_by, rolled_back_at, rolled_back_by`

// snapshotMetaCols is snapshotCols without the payload. A published rule set is
// tens of megabytes, so the history list reads the metadata only; GetSnapshot
// reads one payload on demand.

const snapshotMetaCols = `version, rule_count, checksum, status, note, published_at,
       published_by, rolled_back_at, rolled_back_by`

// snapshotPublishLockID is the advisory lock that serialises publications
// ("gatexgua" as ASCII). It is a single bigint key, so it cannot collide with the
// two-int4 locks of the catalog and the projector.

const snapshotPublishLockID int64 = 0x6761746578677561

func scanSnapshot(r scanner) (SnapshotRecord, error) {
	var (
		sr      SnapshotRecord
		payload []byte
		by      sql.NullInt64
		backAt  sql.NullTime
		backBy  sql.NullInt64
	)
	if err := r.Scan(&sr.Version, &sr.RuleCount, &sr.Checksum, &payload, &sr.Status, &sr.Note,
		&sr.PublishedAt, &by, &backAt, &backBy); err != nil {
		return SnapshotRecord{}, err
	}
	if payload != nil {
		sr.Payload = json.RawMessage(payload)
	}
	if by.Valid {
		sr.PublishedBy = &by.Int64
	}
	if backAt.Valid {
		t := backAt.Time.UTC()
		sr.RolledBackAt = &t
	}
	if backBy.Valid {
		sr.RolledBackBy = &backBy.Int64
	}
	sr.PublishedAt = sr.PublishedAt.UTC()
	return sr, nil
}

// scanSnapshotMeta reads a row of snapshotMetaCols: the same record without the
// payload, which the history list never loads.

func scanSnapshotMeta(r scanner) (SnapshotRecord, error) {
	var (
		sr     SnapshotRecord
		by     sql.NullInt64
		backAt sql.NullTime
		backBy sql.NullInt64
	)
	if err := r.Scan(&sr.Version, &sr.RuleCount, &sr.Checksum, &sr.Status, &sr.Note,
		&sr.PublishedAt, &by, &backAt, &backBy); err != nil {
		return SnapshotRecord{}, err
	}
	if by.Valid {
		sr.PublishedBy = &by.Int64
	}
	if backAt.Valid {
		t := backAt.Time.UTC()
		sr.RolledBackAt = &t
	}
	if backBy.Valid {
		sr.RolledBackBy = &backBy.Int64
	}
	sr.PublishedAt = sr.PublishedAt.UTC()
	return sr, nil
}

// GetSnapshot reads one published snapshot, payload included. It is the only
// read that loads a payload: a rule set is tens of megabytes, so the history
// list stays on the metadata.

func (s *Store) GetSnapshot(ctx context.Context, version int64) (SnapshotRecord, error) {
	return queryOne(ctx, s.ex(ctx), scanSnapshot,
		`SELECT `+snapshotCols+` FROM gatex_guard_snapshots WHERE version = $1`, version)
}

// PublishSnapshot appends a snapshot and points the policy at it.
//
// Lock order invariant: the advisory lock is always taken before the policy row
// lock, never after. Every writer of the policy row (UpdatePolicy included) takes
// the row lock only, so a publication that took them in the other order could
// deadlock against a console edit. The payload must be serialised before this
// call: building it inside the transaction would hold the advisory lock for the
// whole build and stall every other publisher.
//
// policy_version is deliberately not bumped: active_snapshot_version is itself
// the change signal, and bumping the optimistic lock would make every console
// edit that was open at publication time fail with a false conflict.

func (s *Store) PublishSnapshot(ctx context.Context, ruleCount int, checksum string, payload json.RawMessage, note string, actorID int64) (SnapshotRecord, error) {
	var (
		out        SnapshotRecord
		payloadArg any
		actor      any
	)
	if payload != nil {
		payloadArg = []byte(payload)
	}
	if actorID > 0 {
		actor = actorID
	}
	err := s.WithTx(ctx, func(ctx context.Context) error {
		ex := s.ex(ctx)
		if _, err := ex.ExecContext(ctx, `SELECT pg_advisory_xact_lock($1::int8)`, snapshotPublishLockID); err != nil {
			return fmt.Errorf("guard: snapshot publish lock: %w", err)
		}
		rec, err := queryOne(ctx, ex, scanSnapshot, `INSERT INTO gatex_guard_snapshots
  (rule_count, checksum, payload, note, published_by)
VALUES ($1, $2, $3::jsonb, $4, $5)
RETURNING `+snapshotCols, ruleCount, checksum, payloadArg, note, actor)
		if err != nil {
			return err
		}
		res, err := ex.ExecContext(ctx, `UPDATE gatex_guard_policy
SET active_snapshot_version = $1, updated_at = NOW()
WHERE id = 1`, rec.Version)
		if err != nil {
			return mapErr(err)
		}
		n, err := res.RowsAffected()
		if err != nil {
			return mapErr(err)
		}
		if n != 1 {
			// Without the policy row the snapshot would be published to nobody:
			// fail so the whole transaction rolls back.
			return fmt.Errorf("guard: the policy row is missing (migration gatex_0017 not applied): %w", ErrNotFound)
		}
		out = rec
		return nil
	})
	if err != nil {
		return SnapshotRecord{}, err
	}
	return out, nil
}

// ListSnapshots returns one page of the publication history, newest first, and
// the total count.

func (s *Store) ListSnapshots(ctx context.Context, page Page) ([]SnapshotRecord, int, error) {
	ex := s.ex(ctx)
	total, err := queryCount(ctx, ex, `SELECT COUNT(*) FROM gatex_guard_snapshots`)
	if err != nil {
		return nil, 0, err
	}
	limit, offset := page.norm()
	rows, err := queryAll(ctx, ex, scanSnapshotMeta, `SELECT `+snapshotMetaCols+` FROM gatex_guard_snapshots
ORDER BY version DESC LIMIT $1 OFFSET $2`, limit, offset)
	if err != nil {
		return nil, 0, err
	}
	return rows, total, nil
}
