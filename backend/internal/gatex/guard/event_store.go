package guard

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/lib/pq"
)

// eventInsertCols is the column list of the event INSERT, in the order the
// arguments are bound. id is left to the sequence and created_at is written
// explicitly (a batch carries the instant the request was decided, not the
// instant it was flushed).
//
// It is a slice rather than a hand-written SQL literal because the read lists and
// the jsonb casts are derived from it: a column added here is read back, cast and
// bound without a second edit, and the index constants that used to drift out of
// step with the list are gone.
var eventInsertCols = []string{
	"request_id", "source", "api_key_id", "user_id", "group_id", "protocol",
	"endpoint", "model", "final_action", "data_level", "sensitive_content",
	"hit_count", "hits_json", "input_excerpt", "latency_us", "snapshot_version",
	"created_at", "excerpt_mode", "policy_version", "attachment_hit",
	"dedup_key", "decision_json",
}

// eventListCols is the console list's SELECT list: id plus every inserted column
// except input_excerpt. The excerpt is the only column that carries request text,
// and the list renders a whole page of rows, so it is read by GetEvent only.
var eventListCols = withoutColumn(append([]string{"id"}, eventInsertCols...), "input_excerpt")

// eventDetailCols is GetEvent's SELECT list: the list plus the excerpt. The
// excerpt is appended last so the scan order of the shared prefix is the same in
// both reads.
var eventDetailCols = append(append([]string{}, eventListCols...), "input_excerpt")

// The jsonb columns of the INSERT, resolved by name. writeRow casts exactly these
// placeholders, and a name that is not in eventInsertCols resolves to -1, which
// matches no column.
var (
	eventHitsJSONCol     = colIndex("hits_json")
	eventDecisionJSONCol = colIndex("decision_json")
)

const (
	// eventBatchSize is how many events one INSERT carries.
	eventBatchSize = 500
	// maxEventHits is the cap the hits_json check enforces; HitCount keeps the
	// true number, so the two may differ.
	maxEventHits = 200
	// maxEventExcerptRunes is the cap the input_excerpt check enforces.
	maxEventExcerptRunes = 1024
)

// colIndex returns the position of name in eventInsertCols, or -1.
func colIndex(name string) int { return slices.Index(eventInsertCols, name) }

// withoutColumn returns cols without name, in order.
func withoutColumn(cols []string, name string) []string {
	out := make([]string, 0, len(cols))
	for _, c := range cols {
		if c != name {
			out = append(out, c)
		}
	}
	return out
}

// eventScanDests maps a SELECT list onto the fields it fills, in order. Building
// the targets by column name is what keeps the Scan order and the SELECT list
// from drifting: a column the list names but this map does not is an error rather
// than a value read into the neighbouring field.
func eventScanDests(ev *AuditEvent, hitsRaw, decisionRaw *[]byte, cols []string) ([]any, error) {
	targets := map[string]any{
		"id":                &ev.ID,
		"request_id":        &ev.RequestID,
		"source":            &ev.Source,
		"api_key_id":        &ev.APIKeyID,
		"user_id":           &ev.UserID,
		"group_id":          &ev.GroupID,
		"protocol":          &ev.Protocol,
		"endpoint":          &ev.Endpoint,
		"model":             &ev.Model,
		"final_action":      &ev.FinalAction,
		"data_level":        &ev.DataLevel,
		"sensitive_content": &ev.SensitiveContent,
		"hit_count":         &ev.HitCount,
		"hits_json":         hitsRaw,
		"input_excerpt":     &ev.InputExcerpt,
		"latency_us":        &ev.LatencyUS,
		"snapshot_version":  &ev.SnapshotVersion,
		"created_at":        &ev.CreatedAt,
		"excerpt_mode":      &ev.ExcerptMode,
		"policy_version":    &ev.PolicyVersion,
		"attachment_hit":    &ev.AttachmentHit,
		"dedup_key":         &ev.DedupKey,
		"decision_json":     decisionRaw,
	}
	out := make([]any, 0, len(cols))
	for _, c := range cols {
		d, ok := targets[c]
		if !ok {
			return nil, fmt.Errorf("guard: no scan target for column %q", c)
		}
		out = append(out, d)
	}
	return out, nil
}

// decodeEventJSON fills the two jsonb columns of a scanned row.
func decodeEventJSON(ev *AuditEvent, hitsRaw, decisionRaw []byte) error {
	if err := json.Unmarshal(hitsRaw, &ev.Hits); err != nil {
		return fmt.Errorf("guard: decode hits_json: %w", err)
	}
	// A row written before decision_json existed carries the column default, so
	// an empty document is a zero Decision rather than an error.
	if len(decisionRaw) > 0 {
		if err := json.Unmarshal(decisionRaw, &ev.Decision); err != nil {
			return fmt.Errorf("guard: decode decision_json: %w", err)
		}
	}
	return nil
}

// scanEvent reads one event row selected with cols.
func scanEvent(r scanner, cols []string) (AuditEvent, error) {
	var (
		ev          AuditEvent
		hitsRaw     []byte
		decisionRaw []byte
	)
	dests, err := eventScanDests(&ev, &hitsRaw, &decisionRaw, cols)
	if err != nil {
		return AuditEvent{}, err
	}
	if err := r.Scan(dests...); err != nil {
		return AuditEvent{}, err
	}
	if err := decodeEventJSON(&ev, hitsRaw, decisionRaw); err != nil {
		return AuditEvent{}, err
	}
	ev.CreatedAt = ev.CreatedAt.UTC()
	return ev, nil
}

// scanEventGroup reads one grouped row: the four group columns, then the
// representative event selected with eventListCols.
func scanEventGroup(r scanner) (EventGroup, error) {
	var (
		g           EventGroup
		hitsRaw     []byte
		decisionRaw []byte
	)
	evDests, err := eventScanDests(&g.Event, &hitsRaw, &decisionRaw, eventListCols)
	if err != nil {
		return EventGroup{}, err
	}
	dests := make([]any, 0, 4+len(evDests))
	dests = append(dests, &g.DedupKey, &g.GroupCount, &g.FirstSeenAt, &g.LastSeenAt)
	dests = append(dests, evDests...)
	if err := r.Scan(dests...); err != nil {
		return EventGroup{}, err
	}
	if err := decodeEventJSON(&g.Event, hitsRaw, decisionRaw); err != nil {
		return EventGroup{}, err
	}
	g.FirstSeenAt = g.FirstSeenAt.UTC()
	g.LastSeenAt = g.LastSeenAt.UTC()
	return g, nil
}

// BatchInsertEvents appends audit events in batches of eventBatchSize.
//
// One audited request is one row: the statement is a plain INSERT with no
// conflict clause, so a repeated hit is a new row rather than an update of the
// row its first occurrence created. The console groups the repeats by dedup_key
// when it wants one line per incident (see ListEventGroups).
//
// The caps are applied here rather than left to the database: a request with
// thousands of hits must still be recorded, and a rejected insert would lose the
// whole batch. Hits is truncated to maxEventHits and InputExcerpt to
// maxEventExcerptRunes runes (runes, not bytes: a byte cut would split a Chinese
// character and the column would then hold invalid UTF-8).
//
// The lock_timeout is kept even though a plain INSERT takes no row lock on an
// existing row: it bounds the wait behind a DDL that holds ACCESS EXCLUSIVE on
// the table, so the audit worker is never stuck behind a migration. There is no
// deadlock retry any more — without the upsert there is no same-key row lock for
// two instances to cycle on.
func (s *Store) BatchInsertEvents(ctx context.Context, events []AuditEvent) error {
	if len(events) == 0 {
		return nil
	}
	rows, err := prepareEventRows(events)
	if err != nil {
		return err
	}
	return s.WithTx(ctx, func(ctx context.Context) error {
		ex := s.ex(ctx)
		if _, err := ex.ExecContext(ctx, `SET LOCAL lock_timeout = '2s'`); err != nil {
			return fmt.Errorf("guard: event insert lock timeout: %w", err)
		}
		for start := 0; start < len(rows); start += eventBatchSize {
			end := min(start+eventBatchSize, len(rows))
			if err := insertEventChunk(ctx, ex, rows[start:end]); err != nil {
				return err
			}
		}
		return nil
	})
}

// prepareEventRows validates and normalises one batch.
//
// The normalisation is a backstop for a caller that builds an AuditEvent by hand
// (the moderation API does): the caps are CHECKs in the database, and one
// over-long row would lose the whole batch.
func prepareEventRows(events []AuditEvent) ([]AuditEvent, error) {
	out := make([]AuditEvent, 0, len(events))
	for _, ev := range events {
		// A zero Decision serialises to a complete object — every field at its
		// zero value — so chk_guard_events_decision_json, which only asks
		// jsonb_typeof = 'object', cannot catch a caller that forgot to fill it.
		// The row would then claim a verdict it never had, and the console would
		// render an empty card for an audited request. Refuse it here instead.
		if ev.Decision.SchemaVersion == 0 {
			return nil, fmt.Errorf("%w: audit event has no decision", ErrInvalidInput)
		}
		if !ev.FinalAction.valid() {
			return nil, fmt.Errorf("%w: final_action %q", ErrInvalidInput, ev.FinalAction)
		}
		if ev.Source != EventSourceGateway && ev.Source != EventSourceModerationAPI {
			return nil, fmt.Errorf("%w: source %q", ErrInvalidInput, ev.Source)
		}
		if ev.DataLevel < 1 || ev.DataLevel > 7 {
			return nil, fmt.Errorf("%w: data_level %d is not in 1..7", ErrInvalidInput, ev.DataLevel)
		}
		// request_id is the join key to usage_logs, so it is rejected rather
		// than truncated: a shortened id would silently point at nothing.
		if n := utf8.RuneCountInString(ev.RequestID); n < 1 || n > 128 {
			return nil, fmt.Errorf("%w: request_id is %d characters, the limit is 1..128", ErrInvalidInput, n)
		}
		if ev.CreatedAt.IsZero() {
			ev.CreatedAt = time.Now().UTC()
		}
		if len(ev.Hits) > maxEventHits {
			ev.Hits = ev.Hits[:maxEventHits]
		}
		ev.InputExcerpt = truncateRunes(ev.InputExcerpt, maxEventExcerptRunes)
		out = append(out, ev)
	}
	return out, nil
}

// insertEventChunk writes one statement. The arguments are bound in the order
// eventInsertCols names them.
func insertEventChunk(ctx context.Context, ex executor, rows []AuditEvent) error {
	var (
		sb   strings.Builder
		args []any
	)
	_, _ = sb.WriteString(`INSERT INTO gatex_guard_events (` + strings.Join(eventInsertCols, ", ") + `) VALUES `)
	for i, ev := range rows {
		hits := ev.Hits
		if hits == nil {
			hits = []AuditHit{}
		}
		hitsRaw, err := json.Marshal(hits)
		if err != nil {
			return fmt.Errorf("guard: encode hits_json: %w", err)
		}
		decisionRaw, err := json.Marshal(ev.Decision)
		if err != nil {
			return fmt.Errorf("guard: encode decision_json: %w", err)
		}
		if i > 0 {
			_, _ = sb.WriteString(", ")
		}
		writeRow(&sb, len(args)+1, len(eventInsertCols), eventHitsJSONCol, eventDecisionJSONCol)
		args = append(args, ev.RequestID, string(ev.Source), nullableInt64(ev.APIKeyID),
			nullableInt64(ev.UserID), nullableInt64(ev.GroupID), ev.Protocol, ev.Endpoint, ev.Model,
			string(ev.FinalAction), ev.DataLevel, ev.SensitiveContent, ev.HitCount, hitsRaw,
			ev.InputExcerpt, ev.LatencyUS, ev.SnapshotVersion, ev.CreatedAt.UTC(),
			string(ev.ExcerptMode), ev.PolicyVersion, ev.AttachmentHit,
			ev.DedupKey, decisionRaw)
	}
	if _, err := ex.ExecContext(ctx, sb.String(), args...); err != nil {
		return mapErr(err)
	}
	return nil
}

// eventConds renders the WHERE conditions of filter, with the arguments numbered
// from the first one.
func eventConds(filter EventFilter) (conds []string, args []any) {
	add := func(cond string, v any) {
		args = append(args, v)
		conds = append(conds, fmt.Sprintf(cond, len(args)))
	}
	if filter.RequestID != "" {
		add("request_id = $%d", filter.RequestID)
	}
	if filter.FinalAction != nil {
		add("final_action = $%d", string(*filter.FinalAction))
	}
	if filter.DataLevel != nil {
		add("data_level = $%d", *filter.DataLevel)
	}
	if filter.APIKeyID != nil {
		add("api_key_id = $%d", *filter.APIKeyID)
	}
	if len(filter.UserIDs) > 0 {
		// UserIDs wins over UserID: the caller asked for a set, and the two
		// conditions would otherwise intersect into nothing.
		add("user_id = ANY($%d)", pq.Array(filter.UserIDs))
	} else if filter.UserID != nil {
		add("user_id = $%d", *filter.UserID)
	}
	if filter.GroupID != nil {
		add("group_id = $%d", *filter.GroupID)
	}
	if filter.DedupKey != "" {
		add("dedup_key = $%d", filter.DedupKey)
	}
	if filter.From != nil {
		add("created_at >= $%d", filter.From.UTC())
	}
	if filter.To != nil {
		add("created_at < $%d", filter.To.UTC())
	}
	return conds, args
}

// ListEvents returns one page of the audit trail, newest first, and the total
// count the filter matches.
//
// The SELECT list is eventListCols, which carries no input_excerpt: the excerpt
// is the only column with request text in it, and a page of rows does not need
// it. GetEvent reads it.
func (s *Store) ListEvents(ctx context.Context, filter EventFilter, page Page) ([]AuditEvent, int, error) {
	conds, args := eventConds(filter)
	ex := s.ex(ctx)
	clause := where(conds)
	total, err := queryCount(ctx, ex, `SELECT COUNT(*) FROM gatex_guard_events`+clause, args...)
	if err != nil {
		return nil, 0, err
	}
	limit, offset := page.norm()
	args = append(args, limit, offset)
	rows, err := queryAll(ctx, ex, func(r scanner) (AuditEvent, error) {
		return scanEvent(r, eventListCols)
	}, `SELECT `+strings.Join(eventListCols, ", ")+` FROM gatex_guard_events`+clause+
		fmt.Sprintf(` ORDER BY created_at DESC, id DESC LIMIT $%d OFFSET $%d`, len(args)-1, len(args)), args...)
	if err != nil {
		return nil, 0, err
	}
	return rows, total, nil
}

// ListEventGroups returns one page of the audit trail grouped by dedup_key,
// newest group first, and the number of groups the filter matches.
//
// The group is the incident: a client that resends the same sensitive prompt
// writes one row per request, and the console shows one line per key with the
// count and the window. The representative row is the newest row of the group,
// fetched through LATERAL so the page costs one index lookup per group instead of
// a second round trip.
//
// Two details are load-bearing:
//
//   - The group query spells out the non-empty dedup_key predicate. The partial
//     index is defined on that predicate, and a query that leaves it implicit
//     cannot use it.
//   - Both ORDER BYs carry a tiebreaker. Two rows of one group can share a
//     created_at, and without the id the LATERAL join would return both and the
//     page would show the group twice.
func (s *Store) ListEventGroups(ctx context.Context, filter EventFilter, page Page) ([]EventGroup, int, error) {
	conds, args := eventConds(filter)
	// A clean pass carries no key and belongs to no group.
	conds = append(conds, "dedup_key <> ''")
	ex := s.ex(ctx)
	clause := where(conds)
	total, err := queryCount(ctx, ex,
		`SELECT COUNT(DISTINCT dedup_key) FROM gatex_guard_events`+clause, args...)
	if err != nil {
		return nil, 0, err
	}
	limit, offset := page.norm()
	args = append(args, limit, offset)
	// The outer SELECT has to qualify the event columns: g carries dedup_key and
	// the window bounds, so an unqualified dedup_key would be ambiguous.
	cols := strings.Join(eventListCols, ", ")
	outerCols := "e." + strings.Join(eventListCols, ", e.")
	q := `WITH g AS (
  SELECT dedup_key, COUNT(*) AS group_count,
         MIN(created_at) AS first_seen_at, MAX(created_at) AS last_seen_at
  FROM gatex_guard_events` + clause + `
  GROUP BY dedup_key
  ORDER BY MAX(created_at) DESC, dedup_key DESC
  LIMIT $` + fmt.Sprint(len(args)-1) + ` OFFSET $` + fmt.Sprint(len(args)) + `
)
SELECT g.dedup_key, g.group_count, g.first_seen_at, g.last_seen_at, ` + outerCols + `
FROM g
JOIN LATERAL (
  SELECT ` + cols + `
  FROM gatex_guard_events e
  WHERE e.dedup_key = g.dedup_key
  ORDER BY e.created_at DESC, e.id DESC
  LIMIT 1
) e ON TRUE
ORDER BY g.last_seen_at DESC, g.dedup_key DESC`
	groups, err := queryAll(ctx, ex, scanEventGroup, q, args...)
	if err != nil {
		return nil, 0, err
	}
	return groups, total, nil
}

// GetEvent reads one audit event, excerpt included.

func (s *Store) GetEvent(ctx context.Context, id int64) (AuditEvent, error) {
	return queryOne(ctx, s.ex(ctx), func(r scanner) (AuditEvent, error) {
		return scanEvent(r, eventDetailCols)
	}, `SELECT `+strings.Join(eventDetailCols, ", ")+` FROM gatex_guard_events WHERE id = $1`, id)
}

const (
	// deleteEventsBatch is how many rows one cleanup transaction deletes.
	deleteEventsBatch = 5000
	// deleteEventsRound caps one call. A writer that keeps inserting rows with an
	// old created_at would otherwise keep the loop alive forever.
	deleteEventsRound = 1_000_000
)

// DeleteEventsBefore deletes the audit events older than cutoff, in batches, and
// returns how many rows it removed.
//
// The round cap is reachable in practice — the first run after retention is
// enabled, or a jump of audit_retention_days from 90 to 7, expires far more than
// a million rows at once — and 200 batches of 5000 finish well inside
// retentionRoundTimeout. A round that stops at the cap leaves the rest to the next
// tick, which is why the caller does not need to know: there is nothing else to
// prune.
//
// Each batch is its own transaction with a short lock_timeout, so a cleanup never
// holds locks long enough to block the gateway's inserts. The subquery has no
// ORDER BY on purpose: ordering by id would make the planner walk the primary key
// instead of the created_at index.
func (s *Store) DeleteEventsBefore(ctx context.Context, cutoff time.Time) (int64, error) {
	var total int64
	for total < deleteEventsRound {
		n, err := s.deleteEventBatch(ctx, cutoff)
		if err != nil {
			return total, err
		}
		total += n
		if n < deleteEventsBatch {
			return total, nil
		}
	}
	return total, nil
}

func (s *Store) deleteEventBatch(ctx context.Context, cutoff time.Time) (int64, error) {
	var n int64
	err := s.WithTx(ctx, func(ctx context.Context) error {
		ex := s.ex(ctx)
		if _, err := ex.ExecContext(ctx, `SET LOCAL lock_timeout = '5s'`); err != nil {
			return fmt.Errorf("guard: event cleanup lock timeout: %w", err)
		}
		res, err := ex.ExecContext(ctx, `DELETE FROM gatex_guard_events
WHERE id IN (SELECT id FROM gatex_guard_events WHERE created_at < $1 LIMIT $2)`,
			cutoff.UTC(), deleteEventsBatch)
		if err != nil {
			return mapErr(err)
		}
		n, err = res.RowsAffected()
		if err != nil {
			return mapErr(err)
		}
		return nil
	})
	return n, err
}
