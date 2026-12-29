package rollup

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	"github.com/lib/pq"
)

// Monthly declarative partitions. Two largest practical ranges are guarded
// against: a typo in a backfill window would otherwise try to create thousands
// of partitions.
const (
	maxPartitionMonths = 240
	// autovacuumScaleFactor keeps a rewritten slice from bloating: #177
	// measured 10.8x growth without it.
	autovacuumScaleFactor = "0.02"
)

// partitionSet is the DDL shape of one partitioned fact table.
type partitionSet struct {
	parent string
	// hourBounds says the partition bounds are TIMESTAMPTZ (the hourly table);
	// otherwise they are DATEs (the daily table).
	hourBounds bool
}

func partitionSetFor(table string) (partitionSet, error) {
	switch table {
	case hourlyTable, GranularityHour, "hourly":
		return partitionSet{parent: hourlyTable, hourBounds: true}, nil
	case dailyTable, GranularityDay, "daily":
		return partitionSet{parent: dailyTable}, nil
	}
	return partitionSet{}, fmt.Errorf("%w: %q", ErrUnknownTable, table)
}

// ensurePartitions creates the month partitions a write to [from, to) needs,
// plus one month ahead (so the first hour of a new month never waits for DDL).
func (s *Store) ensurePartitions(ctx context.Context, table string, from, to time.Time) error {
	set, err := partitionSetFor(table)
	if err != nil {
		return err
	}
	first := monthStart(from)
	last := monthStart(to.Add(-time.Nanosecond)).AddDate(0, 1, 0)
	// A range shorter than a month still covers (at least) its own month, and
	// the write always keeps one month of headroom created.
	if last.Before(first) {
		last = first
	}
	months := 0
	for m := first; !m.After(last); m = m.AddDate(0, 1, 0) {
		months++
	}
	if months > maxPartitionMonths {
		return fmt.Errorf("rollup: %s would need %d partitions (%s..%s)", set.parent, months, from, to)
	}
	for m := first; !m.After(last); m = m.AddDate(0, 1, 0) {
		if err := s.createPartition(ctx, set, m); err != nil {
			return err
		}
	}
	return nil
}

// createPartition creates one month partition (and its autovacuum setting) if
// it does not exist yet. CREATE TABLE IF NOT EXISTS keeps concurrent replicas
// from failing: the loser sees the object already there.
func (s *Store) createPartition(ctx context.Context, set partitionSet, month time.Time) error {
	part := set.parent + "_p" + monthName(month)
	var ddl string
	if set.hourBounds {
		end := month.AddDate(0, 1, 0)
		ddl = fmt.Sprintf(
			`CREATE TABLE IF NOT EXISTS %s PARTITION OF %s FOR VALUES FROM (%s) TO (%s)`,
			part, set.parent, quoteTime(month), quoteTime(end))
	} else {
		end := month.AddDate(0, 1, 0)
		ddl = fmt.Sprintf(
			`CREATE TABLE IF NOT EXISTS %s PARTITION OF %s FOR VALUES FROM (%s) TO (%s)`,
			part, set.parent, quoteDate(month), quoteDate(end))
	}
	if _, err := s.db.ExecContext(ctx, ddl); err != nil {
		// CREATE TABLE IF NOT EXISTS still races another replica's concurrent
		// create (the loser gets duplicate_table instead of "already exists").
		var pe *pq.Error
		if !errors.As(err, &pe) || pe.Code != "42P07" {
			return fmt.Errorf("rollup: create partition %s: %w", part, err)
		}
	}
	if _, err := s.db.ExecContext(ctx,
		fmt.Sprintf(`ALTER TABLE %s SET (autovacuum_vacuum_scale_factor = %s)`, part, autovacuumScaleFactor)); err != nil {
		return fmt.Errorf("rollup: autovacuum setting of %s: %w", part, err)
	}
	s.log.Debug("gatex usage rollup: partition ready", "partition", part)
	return nil
}

func quoteTime(t time.Time) string { return "'" + t.UTC().Format("2006-01-02T15:04:05Z") + "'" }

func quoteDate(t time.Time) string { return "'" + t.UTC().Format("2006-01-02") + "'" }

// DetachMonth unmounts the partition of one month so an operator can archive
// and drop it. DETACH PARTITION CONCURRENTLY does not block the readers of the
// remaining partitions and cannot run inside a transaction block, so it is a
// plain autocommit statement here. The detached table is left in place (it
// still holds its rows); the returned name is the relation to drop after
// archiving.
func (s *Store) DetachMonth(ctx context.Context, table string, month time.Time) (string, error) {
	set, err := partitionSetFor(table)
	if err != nil {
		return "", err
	}
	part := set.parent + "_p" + monthName(month)
	var exists sql.NullString
	if err := s.db.QueryRowContext(ctx, `SELECT to_regclass($1)::text`, part).Scan(&exists); err != nil {
		return "", fmt.Errorf("rollup: look up partition %s: %w", part, err)
	}
	if !exists.Valid {
		return "", fmt.Errorf("rollup: %s has no partition %s", set.parent, part)
	}
	if _, err := s.db.ExecContext(ctx,
		fmt.Sprintf(`ALTER TABLE %s DETACH PARTITION %s CONCURRENTLY`, set.parent, part)); err != nil {
		return "", fmt.Errorf("rollup: detach partition %s: %w", part, err)
	}
	s.log.Info("gatex usage rollup: partition detached", "partition", part, "parent", set.parent)
	return part, nil
}
