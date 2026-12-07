//go:build unit

package guard

// Internal tests for the retention round. They live in package guard because
// runOnce is unexported, and because the round is the only writer that deletes
// audit rows: it must delete the expired events and nothing else.

import (
	"context"
	"strings"
	"testing"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/stretchr/testify/require"
)

// newRetentionMockWorker is a retention worker over a sqlmock pool.
func newRetentionMockWorker(t *testing.T) (*retentionWorker, sqlmock.Sqlmock) {
	t.Helper()
	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	st := New(db)
	w := newRetentionWorker(st, func() Policy { return Policy{AuditRetentionDays: 7} },
		RuntimeOptions{}, nil)
	return w, mock
}

// expectRetentionLock registers the advisory lock the round takes.
func expectRetentionLock(mock sqlmock.Sqlmock) {
	mock.ExpectQuery(`pg_try_advisory_lock`).
		WillReturnRows(sqlmock.NewRows([]string{"locked"}).AddRow(true))
}

// expectRetentionUnlock registers the release. It runs in a deferred call, so it
// is the last statement of the round.
func expectRetentionUnlock(mock sqlmock.Sqlmock) {
	mock.ExpectQuery(`pg_advisory_unlock`).
		WillReturnRows(sqlmock.NewRows([]string{"unlocked"}).AddRow(true))
}

// expectEventBatch registers one cleanup transaction of the event table.
func expectEventBatch(mock sqlmock.Sqlmock, rows int64) {
	mock.ExpectBegin()
	mock.ExpectExec(`SET LOCAL lock_timeout`).WillReturnResult(sqlmock.NewResult(0, 0))
	mock.ExpectExec(`DELETE FROM gatex_guard_events`).WillReturnResult(sqlmock.NewResult(0, rows))
	mock.ExpectCommit()
}

// TestRetentionDeletesTheExpiredEvents: one round takes the lock, sweeps the
// events and releases the lock, in that order.
func TestRetentionDeletesTheExpiredEvents(t *testing.T) {
	w, mock := newRetentionMockWorker(t)

	expectRetentionLock(mock)
	expectEventBatch(mock, 3)
	expectRetentionUnlock(mock)

	w.runOnce(context.Background())
	require.NoError(t, mock.ExpectationsWereMet())
}

// TestRetentionTouchesNothingButTheEventTable: Pass 1 removed the payload table,
// so a round that still pruned one would fail on every tick. The mock records
// every statement it is asked to match, which is what makes "no other table" a
// real assertion instead of an artefact of the expectation queue.
func TestRetentionTouchesNothingButTheEventTable(t *testing.T) {
	rec := &sqlRecorder{}
	db, mock, err := sqlmock.New(sqlmock.QueryMatcherOption(rec))
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	w := newRetentionWorker(New(db), func() Policy { return Policy{AuditRetentionDays: 7} },
		RuntimeOptions{}, nil)
	mock.MatchExpectationsInOrder(false)

	expectRetentionLock(mock)
	expectEventBatch(mock, 3)
	expectRetentionUnlock(mock)
	// Spares: a second cleanup transaction would be absorbed and recorded rather
	// than refused by the mock.
	for i := 0; i < 2; i++ {
		mock.ExpectBegin()
		mock.ExpectExec("").WillReturnResult(sqlmock.NewResult(0, 0))
		mock.ExpectExec("").WillReturnResult(sqlmock.NewResult(0, 0))
		mock.ExpectCommit()
	}

	w.runOnce(context.Background())

	for _, sql := range rec.statements() {
		require.NotContains(t, sql, "gatex_guard_payloads")
		if strings.Contains(sql, "DELETE") {
			require.Contains(t, sql, "gatex_guard_events")
		}
	}
}

// TestRetentionStopsAtTheRoundCap: a full batch means there may be more, so the
// loop keeps going; a short batch ends the round. The cap is what bounds one
// call, and the next tick picks up whatever is left.
func TestRetentionStopsAtTheRoundCap(t *testing.T) {
	w, mock := newRetentionMockWorker(t)

	expectRetentionLock(mock)
	expectEventBatch(mock, deleteEventsBatch)
	expectEventBatch(mock, 2)
	expectRetentionUnlock(mock)

	w.runOnce(context.Background())
	require.NoError(t, mock.ExpectationsWereMet())
}
