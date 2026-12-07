//go:build unit

package guard

// Internal tests for the audit-event column lists. They live in package guard
// because eventInsertCols, eventListCols and eventDetailCols are unexported, and
// because the lists have to agree with each other and with the Scan/args order: a
// column added to one and not the others reads a neighbouring value into the
// wrong field, which no compiler catches.
//
// The lists are derived from eventInsertCols rather than written out three times,
// so most of what these tests pin is the derivation itself: the list must not
// carry the excerpt, the detail must, and both must stay in step with the INSERT.

import (
	"context"
	"database/sql/driver"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/stretchr/testify/require"
)

// newInternalMockStore is the DAO over a sqlmock pool, for the internal tests.
func newInternalMockStore(t *testing.T) (*Store, sqlmock.Sqlmock) {
	t.Helper()
	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	return New(db), mock
}

// TestEventColumnListsAgree pins the three lists against each other.
func TestEventColumnListsAgree(t *testing.T) {
	require.NotEmpty(t, eventInsertCols)
	require.NotContains(t, eventInsertCols, "id", "id is left to the sequence")
	require.Contains(t, eventInsertCols, "input_excerpt")
	require.Contains(t, eventInsertCols, "decision_json")
	require.Contains(t, eventInsertCols, "dedup_key")

	// The list is id plus the inserted columns, minus the excerpt.
	require.Equal(t, "id", eventListCols[0])
	require.NotContains(t, eventListCols, "input_excerpt",
		"the list renders a page of rows and must not drag the request text out")
	require.Equal(t, withoutColumn(eventInsertCols, "input_excerpt"), eventListCols[1:])

	// The detail is the list plus the excerpt, appended last so the scan order of
	// the shared prefix is the same in both reads.
	require.Equal(t, append(append([]string{}, eventListCols...), "input_excerpt"), eventDetailCols)
	require.Equal(t, "input_excerpt", eventDetailCols[len(eventDetailCols)-1])

	// No column twice: a duplicate would bind two placeholders to one value and
	// shift every column after it.
	seen := make(map[string]struct{}, len(eventDetailCols))
	for _, c := range eventDetailCols {
		_, dup := seen[c]
		require.False(t, dup, "column %q appears twice", c)
		seen[c] = struct{}{}
	}
}

// TestEventJSONBColumnsResolveByName: the two jsonb casts are looked up by name,
// so a column inserted anywhere in the list cannot shift them.
func TestEventJSONBColumnsResolveByName(t *testing.T) {
	require.Equal(t, slices.Index(eventInsertCols, "hits_json"), eventHitsJSONCol)
	require.Equal(t, slices.Index(eventInsertCols, "decision_json"), eventDecisionJSONCol)
	require.GreaterOrEqual(t, eventHitsJSONCol, 0)
	require.GreaterOrEqual(t, eventDecisionJSONCol, 0)
	require.Equal(t, -1, colIndex("no_such_column"),
		"an unknown name matches no column, so writeRow casts nothing")
}

// TestEventInsertColsCarryNoPayloadText: the payload table is gone. A column for
// it would put the raw text back on the event row, which is exactly what Pass 1
// removed.
func TestEventInsertColsCarryNoPayloadText(t *testing.T) {
	for _, gone := range []string{"hit_fields_json", "payloads", "content", "content_hash",
		"dedup_bucket", "repeat_count", "last_seen_at", "recent_request_ids"} {
		require.NotContains(t, eventInsertCols, gone)
		require.NotContains(t, eventListCols, gone)
		require.NotContains(t, eventDetailCols, gone)
	}
}

// eventRowValues is one row of eventListCols, by column name, so the tests do not
// depend on the order of the list.
func eventRowValues(t *testing.T, overrides map[string]driver.Value) []driver.Value {
	t.Helper()
	now := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	defaults := map[string]driver.Value{
		"id":                int64(7),
		"request_id":        "req-7",
		"source":            "gateway",
		"api_key_id":        nil,
		"user_id":           nil,
		"group_id":          nil,
		"protocol":          "openai_chat",
		"endpoint":          "/v1/chat/completions",
		"model":             "gpt-4o",
		"final_action":      "mask",
		"data_level":        int16(3),
		"sensitive_content": false,
		"hit_count":         1,
		"hits_json":         []byte(`[]`),
		"input_excerpt":     "excerpt",
		"latency_us":        12,
		"snapshot_version":  int64(5),
		"created_at":        now,
		"excerpt_mode":      "raw_excerpt",
		"policy_version":    int64(9),
		"attachment_hit":    true,
		"dedup_key":         "dedup-key",
		"decision_json": []byte(`{"schema_version":1,"final_action":"mask","data_level":3,` +
			`"sensitive_content":false,"attachment_hit":true,"masked":true,` +
			`"exempt_applied":"","header_level":4,"snapshot_version":5,"policy_version":9,` +
			`"excerpt_mode":"raw_excerpt","latency_us":12,"hit_count":1}`),
	}
	out := make([]driver.Value, 0, len(eventListCols))
	for _, c := range eventListCols {
		if v, ok := overrides[c]; ok {
			out = append(out, v)
			continue
		}
		v, ok := defaults[c]
		require.True(t, ok, "no fixture value for column %q", c)
		out = append(out, v)
	}
	return out
}

// TestGetEventScansEveryColumn: the detail SELECT list and the Scan order must
// agree, including the excerpt and the decision document.
func TestGetEventScansEveryColumn(t *testing.T) {
	st, mock := newInternalMockStore(t)
	mock.ExpectQuery(`SELECT .* FROM gatex_guard_events WHERE id = \$1`).
		WithArgs(int64(7)).
		WillReturnRows(sqlmock.NewRows(eventDetailCols).AddRow(
			append(eventRowValues(t, nil), "excerpt")...))

	ev, err := st.GetEvent(context.Background(), 7)
	require.NoError(t, err)
	require.Equal(t, "req-7", ev.RequestID)
	require.Equal(t, ExcerptRawExcerpt, ev.ExcerptMode)
	require.Equal(t, "excerpt", ev.InputExcerpt)
	require.EqualValues(t, 5, ev.SnapshotVersion)
	require.EqualValues(t, 9, ev.PolicyVersion)
	require.True(t, ev.AttachmentHit)
	require.Equal(t, "dedup-key", ev.DedupKey)
	require.Equal(t, ActionMask, ev.Decision.FinalAction)
	require.EqualValues(t, 1, ev.Decision.SchemaVersion)
	require.EqualValues(t, 4, ev.Decision.HeaderLevel)
	require.True(t, ev.Decision.Masked)
	require.NoError(t, mock.ExpectationsWereMet())
}

// TestListEventsDoesNotSelectTheExcerpt: the excerpt is the only column that
// carries request text, and the list is rendered for a whole page.
func TestListEventsDoesNotSelectTheExcerpt(t *testing.T) {
	rec := &sqlRecorder{}
	db, mock, err := sqlmock.New(sqlmock.QueryMatcherOption(rec))
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	st := New(db)

	mock.ExpectQuery("").WillReturnRows(sqlmock.NewRows([]string{"count"}).AddRow(0))
	mock.ExpectQuery("").WillReturnRows(sqlmock.NewRows(eventListCols))

	_, _, err = st.ListEvents(context.Background(), EventFilter{}, Page{Limit: 20})
	require.NoError(t, err)
	require.NoError(t, mock.ExpectationsWereMet())

	sqls := rec.statements()
	require.Len(t, sqls, 2)
	require.NotContains(t, sqls[1], "input_excerpt")
	require.Contains(t, sqls[1], "decision_json")
	require.Contains(t, sqls[1], "ORDER BY created_at DESC, id DESC")
}

// TestListEventsFiltersByDedupKey: the console drills from a group into its rows.
func TestListEventsFiltersByDedupKey(t *testing.T) {
	rec := &sqlRecorder{}
	db, mock, err := sqlmock.New(sqlmock.QueryMatcherOption(rec))
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	st := New(db)

	mock.ExpectQuery("").WillReturnRows(sqlmock.NewRows([]string{"count"}).AddRow(0))
	mock.ExpectQuery("").WillReturnRows(sqlmock.NewRows(eventListCols))

	_, _, err = st.ListEvents(context.Background(), EventFilter{DedupKey: "key-a"}, Page{Limit: 20})
	require.NoError(t, err)
	require.NoError(t, mock.ExpectationsWereMet())

	for _, sql := range rec.statements() {
		require.Contains(t, sql, "dedup_key = $1")
	}
}

// TestListEventGroupsGroupsByDedupKey pins the grouped query: the partial index
// predicate is spelled out, the group is counted and windowed, and the
// representative row is the newest row of the group with the id as a tiebreaker.
func TestListEventGroupsGroupsByDedupKey(t *testing.T) {
	rec := &sqlRecorder{}
	db, mock, err := sqlmock.New(sqlmock.QueryMatcherOption(rec))
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	st := New(db)

	now := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	mock.ExpectQuery("").WillReturnRows(sqlmock.NewRows([]string{"count"}).AddRow(1))
	groupCols := append([]string{"dedup_key", "group_count", "first_seen_at", "last_seen_at"},
		eventListCols...)
	mock.ExpectQuery("").WillReturnRows(sqlmock.NewRows(groupCols).AddRow(
		append([]driver.Value{"key-a", 3, now.Add(-time.Hour), now},
			eventRowValues(t, map[string]driver.Value{"dedup_key": "key-a"})...)...))

	groups, total, err := st.ListEventGroups(context.Background(), EventFilter{}, Page{Limit: 20})
	require.NoError(t, err)
	require.Equal(t, 1, total)
	require.Len(t, groups, 1)
	require.Equal(t, "key-a", groups[0].DedupKey)
	require.Equal(t, 3, groups[0].GroupCount)
	require.True(t, now.Equal(groups[0].LastSeenAt))
	require.Equal(t, "key-a", groups[0].Event.DedupKey, "the representative row is the group's newest")
	require.NoError(t, mock.ExpectationsWereMet())

	sqls := rec.statements()
	require.Len(t, sqls, 2)
	require.Contains(t, sqls[0], "COUNT(DISTINCT dedup_key)")
	require.Contains(t, sqls[0], "dedup_key <> ''",
		"the partial index is defined on this predicate, so it has to be explicit")
	q := sqls[1]
	require.Contains(t, q, "GROUP BY dedup_key")
	require.Contains(t, q, "COUNT(*) AS group_count")
	require.Contains(t, q, "MIN(created_at) AS first_seen_at")
	require.Contains(t, q, "MAX(created_at) AS last_seen_at")
	require.Contains(t, q, "JOIN LATERAL")
	require.Contains(t, q, "ORDER BY e.created_at DESC, e.id DESC",
		"without the id tiebreaker two rows of one group would both join and the group would repeat")
	require.Contains(t, q, "ORDER BY g.last_seen_at DESC, g.dedup_key DESC")
	require.NotContains(t, q, "input_excerpt")
}

// TestBatchInsertEventsWritesEveryColumn: the INSERT carries one placeholder per
// column, the two jsonb columns are the ones cast, and the arguments are bound in
// the order the column list names them.
func TestBatchInsertEventsWritesEveryColumn(t *testing.T) {
	rec := &sqlRecorder{}
	db, mock, err := sqlmock.New(sqlmock.QueryMatcherOption(rec))
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	st := New(db)

	now := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	mock.ExpectBegin()
	mock.ExpectExec(`SET LOCAL lock_timeout`).WillReturnResult(sqlmock.NewResult(0, 0))
	mock.ExpectExec(`INSERT INTO gatex_guard_events`).WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectCommit()

	err = st.BatchInsertEvents(context.Background(), []AuditEvent{{
		RequestID: "req-7", Source: EventSourceGateway, Protocol: "openai_chat",
		Endpoint: "/v1/chat/completions", Model: "gpt-4o", FinalAction: ActionMask,
		DataLevel: 3, HitCount: 1, InputExcerpt: "excerpt", LatencyUS: 12,
		SnapshotVersion: 5, ExcerptMode: ExcerptRawExcerpt, PolicyVersion: 9,
		AttachmentHit: true, CreatedAt: now, DedupKey: "key-a",
		Decision: NewDecision(EvalResult{FinalAction: ActionMask, DataLevel: 3,
			HitCount: 1, SnapshotVersion: 5, PolicyVersion: 9, LatencyUS: 12},
			4, ExcerptRawExcerpt),
	}})
	require.NoError(t, err)
	require.NoError(t, mock.ExpectationsWereMet())

	sqls := rec.statements()
	require.Len(t, sqls, 2, "the lock timeout and the INSERT; the commit is not a statement")
	insert := sqls[1]
	require.Contains(t, insert, strings.Join(eventInsertCols, ", "))
	// One row: len(eventInsertCols) placeholders, and exactly the two jsonb casts.
	require.Equal(t, len(eventInsertCols), strings.Count(insert, "$"))
	require.Equal(t, 2, strings.Count(insert, "::jsonb"))
	require.Contains(t, insert, "$"+strconv.Itoa(eventHitsJSONCol+1)+"::jsonb")
	require.Contains(t, insert, "$"+strconv.Itoa(eventDecisionJSONCol+1)+"::jsonb")
}

// TestBatchInsertEventsIsAPlainInsert: one request is one row. There is no
// conflict clause, no payload statement and no fold, so a repeated dedup key in
// one batch is simply two rows.
func TestBatchInsertEventsIsAPlainInsert(t *testing.T) {
	rec := &sqlRecorder{}
	db, mock, err := sqlmock.New(sqlmock.QueryMatcherOption(rec))
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	st := New(db)

	now := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	hit := func(id, key string) AuditEvent {
		return AuditEvent{RequestID: id, Source: EventSourceGateway,
			FinalAction: ActionMask, DataLevel: 3, CreatedAt: now, DedupKey: key,
			Decision: NewDecision(EvalResult{FinalAction: ActionMask, DataLevel: 3}, 0, ExcerptMaskedContext)}
	}
	mock.ExpectBegin()
	mock.ExpectExec(`SET LOCAL lock_timeout`).WillReturnResult(sqlmock.NewResult(0, 0))
	mock.ExpectExec(`INSERT INTO gatex_guard_events`).WillReturnResult(sqlmock.NewResult(0, 3))
	mock.ExpectCommit()

	// The same key twice in one batch: legal now, and the whole point of the
	// change — the fold and the upsert are gone.
	require.NoError(t, st.BatchInsertEvents(context.Background(),
		[]AuditEvent{hit("req-1", "key-a"), hit("req-2", "key-a"), hit("req-3", "")}))
	require.NoError(t, mock.ExpectationsWereMet())

	sqls := rec.statements()
	require.Len(t, sqls, 2, "the lock timeout and one INSERT for the whole batch")
	for _, sql := range sqls {
		require.NotContains(t, sql, "ON CONFLICT")
		require.NotContains(t, sql, "DO UPDATE")
		require.NotContains(t, sql, "gatex_guard_payloads")
	}
}

// TestPrepareEventRowsCapsTheHitsAndTheExcerpt: both are CHECKs in the database,
// so one over-long row must not lose the whole batch.
func TestPrepareEventRowsCapsTheHitsAndTheExcerpt(t *testing.T) {
	hits := make([]AuditHit, 0, maxEventHits+5)
	for i := 0; i < maxEventHits+5; i++ {
		hits = append(hits, AuditHit{RuleID: int64(i)})
	}
	rows, err := prepareEventRows([]AuditEvent{{
		RequestID: "req-1", Source: EventSourceGateway, FinalAction: ActionMask,
		DataLevel: 3, Hits: hits, InputExcerpt: strings.Repeat("敏", maxEventExcerptRunes+10),
		Decision: NewDecision(EvalResult{FinalAction: ActionMask, DataLevel: 3}, 0, ExcerptMaskedContext),
	}})
	require.NoError(t, err)
	require.Len(t, rows, 1)
	require.Len(t, rows[0].Hits, maxEventHits)
	require.Equal(t, maxEventExcerptRunes, len([]rune(rows[0].InputExcerpt)))
}

// TestPrepareEventRowsRejectsAnInvalidRow: a row the columns would refuse is
// refused here, so the batch is not lost to a constraint violation.
func TestPrepareEventRowsRejectsAnInvalidRow(t *testing.T) {
	valid := AuditEvent{RequestID: "req-1", Source: EventSourceGateway,
		FinalAction: ActionAllow, DataLevel: 1,
		Decision: NewDecision(EvalResult{FinalAction: ActionAllow, DataLevel: 1}, 0, ExcerptMaskedContext)}

	for _, tc := range []struct {
		name string
		ev   AuditEvent
	}{
		{"no decision", func() AuditEvent { ev := valid; ev.Decision = Decision{}; return ev }()},
		{"final_action", func() AuditEvent { ev := valid; ev.FinalAction = "bogus"; return ev }()},
		{"source", func() AuditEvent { ev := valid; ev.Source = "bogus"; return ev }()},
		{"data_level low", func() AuditEvent { ev := valid; ev.DataLevel = 0; return ev }()},
		{"data_level high", func() AuditEvent { ev := valid; ev.DataLevel = 8; return ev }()},
		{"request_id empty", func() AuditEvent { ev := valid; ev.RequestID = ""; return ev }()},
		{"request_id long", func() AuditEvent {
			ev := valid
			ev.RequestID = strings.Repeat("r", 129)
			return ev
		}()},
	} {
		_, err := prepareEventRows([]AuditEvent{tc.ev})
		require.ErrorIs(t, err, ErrInvalidInput, tc.name)
	}
}

// TestDeleteEventsBeforeBatchesUnderALockTimeout: one short transaction per
// batch, a 5s lock timeout, and a subquery with no ORDER BY, because ordering by
// id would make the planner walk the primary key instead of the created_at index.
func TestDeleteEventsBeforeBatchesUnderALockTimeout(t *testing.T) {
	rec := &sqlRecorder{}
	db, mock, err := sqlmock.New(sqlmock.QueryMatcherOption(rec))
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	st := New(db)

	cutoff := time.Now().UTC()
	// A full batch means there may be more, so the loop runs again.
	mock.ExpectBegin()
	mock.ExpectExec(`SET LOCAL lock_timeout`).WillReturnResult(sqlmock.NewResult(0, 0))
	mock.ExpectExec(`DELETE FROM gatex_guard_events`).
		WithArgs(cutoff, deleteEventsBatch).
		WillReturnResult(sqlmock.NewResult(0, deleteEventsBatch))
	mock.ExpectCommit()
	mock.ExpectBegin()
	mock.ExpectExec(`SET LOCAL lock_timeout`).WillReturnResult(sqlmock.NewResult(0, 0))
	mock.ExpectExec(`DELETE FROM gatex_guard_events`).
		WithArgs(cutoff, deleteEventsBatch).
		WillReturnResult(sqlmock.NewResult(0, 2))
	mock.ExpectCommit()

	n, err := st.DeleteEventsBefore(context.Background(), cutoff)
	require.NoError(t, err)
	require.EqualValues(t, deleteEventsBatch+2, n)
	require.NoError(t, mock.ExpectationsWereMet())

	sqls := rec.statements()
	require.Len(t, sqls, 4, "two batches, each with its own lock timeout")
	for i, sql := range sqls {
		if i%2 == 0 {
			require.Contains(t, sql, "SET LOCAL lock_timeout = '5s'")
			continue
		}
		require.Contains(t, sql, "DELETE FROM gatex_guard_events")
		require.NotContains(t, strings.ToUpper(sql), "ORDER BY",
			"an ORDER BY would walk the primary key instead of the created_at index")
	}
}

// sqlRecorder is a sqlmock query matcher that records every statement it is
// asked to match. It matches everything: the assertions are made on the recorded
// text after the call, which is the only way to assert that a statement does NOT
// carry a clause.
type sqlRecorder struct {
	mu   sync.Mutex
	sqls []string
}

func (r *sqlRecorder) Match(_, actual string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.sqls = append(r.sqls, actual)
	return nil
}

func (r *sqlRecorder) statements() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]string(nil), r.sqls...)
}
