//go:build integration

package guard_test

// Integration tests for the grouped audit view: the pagination contract of
// ListEventGroups and the plan its query gets on a table the size of a real
// deployment.
//
// Both need a real PostgreSQL. The pagination contract is a property of the SQL
// (the ORDER BY tiebreaker and the LATERAL join), and the plan is a property of
// the planner and the partial index — neither can be asserted against a stub.
//
// TestMain lives in main_test.go and is shared by every file of this package.

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"encoding/json"
	"fmt"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/lib/pq"
	"github.com/stretchr/testify/require"

	"github.com/Wei-Shaw/sub2api/internal/gatex/guard"
)

// ---------------------------------------------------------------------------
// Pagination
// ---------------------------------------------------------------------------

// groupFixture is one dedup_key group of the pagination test: how many rows
// share the key and when the newest of them was decided.
type groupFixture struct {
	key      string
	rows     int
	lastSeen time.Time
}

// firstSeen is the oldest row of the group: the rows are one minute apart.
func (f groupFixture) firstSeen() time.Time {
	return f.lastSeen.Add(-time.Duration(f.rows-1) * time.Minute)
}

// walkEventGroups pages through the grouped view with pageSize and returns the
// groups in the order the pages delivered them.
func walkEventGroups(t *testing.T, st *guard.Store, pageSize int) []guard.EventGroup {
	t.Helper()
	var out []guard.EventGroup
	for offset := 0; ; offset += pageSize {
		page, _, err := st.ListEventGroups(context.Background(),
			guard.EventFilter{}, guard.Page{Limit: pageSize, Offset: offset})
		require.NoError(t, err)
		if len(page) == 0 {
			return out
		}
		out = append(out, page...)
		require.Less(t, len(out), 1000, "the walk must terminate")
	}
}

// groupKeys is the dedup_key list of groups, in order.
func groupKeys(groups []guard.EventGroup) []string {
	out := make([]string, len(groups))
	for i, g := range groups {
		out[i] = g.DedupKey
	}
	return out
}

// TestStoreEventGroupsPaginationIsStable pins the paging contract of the grouped
// view: total counts distinct keys (a clean pass belongs to no group), a small
// page size walks the whole set without repeating or skipping a group, each
// group carries its own count and window, and the order is a total order so a
// page boundary cannot jitter.
//
// The last four groups share their newest instant on purpose. MAX(created_at)
// alone is not a total order, and a page boundary that falls inside a tie is
// exactly where a missing tiebreaker shows up as a duplicate or a gap: with a
// page size of 3 the boundary at offset 6 lands inside the four-way tie.
func TestStoreEventGroupsPaginationIsStable(t *testing.T) {
	ctx := context.Background()
	st, _ := newGuardStore(t)

	base := time.Now().UTC().Truncate(time.Second)
	tied := base.Add(-72 * time.Hour)
	fixtures := []groupFixture{
		{key: "key-a", rows: 1, lastSeen: base.Add(-1 * time.Hour)},
		{key: "key-b", rows: 2, lastSeen: base.Add(-5 * time.Hour)},
		{key: "key-c", rows: 3, lastSeen: base.Add(-12 * time.Hour)},
		{key: "key-d", rows: 4, lastSeen: tied},
		{key: "key-e", rows: 5, lastSeen: tied},
		{key: "key-f", rows: 6, lastSeen: tied},
		{key: "key-g", rows: 7, lastSeen: tied},
	}

	events := make([]guard.AuditEvent, 0, 40)
	for _, f := range fixtures {
		for j := 0; j < f.rows; j++ {
			ev := gatewayEvent(fmt.Sprintf("req-%s-%d", f.key, j))
			ev.FinalAction = guard.ActionMask
			ev.DataLevel = 3
			ev.HitCount = 1
			ev.CreatedAt = f.lastSeen.Add(-time.Duration(j) * time.Minute)
			ev.DedupKey = f.key
			events = append(events, ev)
		}
	}
	// Clean passes carry no key and belong to no group. The first of them is the
	// newest row in the table, so a query that left the predicate implicit would
	// show it as an extra group and inflate the total.
	for i := 0; i < 5; i++ {
		ev := gatewayEvent(fmt.Sprintf("req-clean-%d", i))
		ev.CreatedAt = base.Add(-time.Duration(i) * time.Minute)
		events = append(events, ev)
	}
	require.NoError(t, st.BatchInsertEvents(ctx, events))

	// The expected order: MAX(created_at) DESC, dedup_key DESC as the tiebreaker.
	ordered := append([]groupFixture(nil), fixtures...)
	sort.Slice(ordered, func(i, j int) bool {
		if !ordered[i].lastSeen.Equal(ordered[j].lastSeen) {
			return ordered[i].lastSeen.After(ordered[j].lastSeen)
		}
		return ordered[i].key > ordered[j].key
	})
	wantKeys := make([]string, len(ordered))
	for i, f := range ordered {
		wantKeys[i] = f.key
	}

	// total is the number of distinct keys, not the number of rows and not the
	// number of rows plus the clean passes.
	_, total, err := st.ListEventGroups(ctx, guard.EventFilter{}, guard.Page{Limit: 3})
	require.NoError(t, err)
	require.Equal(t, len(fixtures), total,
		"total counts distinct dedup_key; a clean pass belongs to no group")

	// A page size of 3 over 7 groups crosses two page boundaries, the second of
	// them inside the four-way tie.
	first := walkEventGroups(t, st, 3)
	require.Len(t, first, len(fixtures), "every group appears exactly once across the pages")
	require.Equal(t, wantKeys, groupKeys(first),
		"the pages must deliver MAX(created_at) DESC with dedup_key as the tiebreaker")

	// A second walk must deliver the same sequence. A page boundary that fell
	// inside a tie would otherwise show up as a duplicate or a gap.
	second := walkEventGroups(t, st, 3)
	require.Equal(t, groupKeys(first), groupKeys(second),
		"paging must not jitter: the same query twice is the same sequence")

	// Every page reports the same total, so a console that renders "N groups"
	// next to page 3 does not contradict page 1.
	for offset := 0; offset < len(fixtures); offset += 3 {
		_, pageTotal, err := st.ListEventGroups(ctx, guard.EventFilter{}, guard.Page{Limit: 3, Offset: offset})
		require.NoError(t, err)
		require.Equal(t, len(fixtures), pageTotal, "offset %d", offset)
	}

	// Each group carries its own count and window, and its representative row is
	// the newest row of the group.
	byKey := make(map[string]groupFixture, len(fixtures))
	for _, f := range fixtures {
		byKey[f.key] = f
	}
	for _, g := range first {
		f, ok := byKey[g.DedupKey]
		require.True(t, ok, "unexpected group %q", g.DedupKey)
		require.NotEmpty(t, g.DedupKey, "a clean pass must never be returned as a group")
		require.Equal(t, f.rows, g.GroupCount, "group_count of %q", g.DedupKey)
		require.True(t, f.firstSeen().Equal(g.FirstSeenAt),
			"first_seen_at of %q: want %s, got %s", g.DedupKey, f.firstSeen(), g.FirstSeenAt)
		require.True(t, f.lastSeen.Equal(g.LastSeenAt),
			"last_seen_at of %q: want %s, got %s", g.DedupKey, f.lastSeen, g.LastSeenAt)
		require.True(t, f.lastSeen.Equal(g.Event.CreatedAt),
			"the representative row of %q must be the group's newest", g.DedupKey)
		require.Equal(t, g.DedupKey, g.Event.DedupKey)
	}
}

// ---------------------------------------------------------------------------
// Plan
// ---------------------------------------------------------------------------

// planNode is the part of an EXPLAIN (FORMAT JSON) node these tests read. The
// plan is parsed rather than matched as a string: the text form of a plan
// changes with the PostgreSQL version and with the cost estimates, and a test
// that pinned it would fail on an upgrade that changed nothing that matters.
type planNode struct {
	NodeType     string     `json:"Node Type"`
	RelationName string     `json:"Relation Name"`
	IndexName    string     `json:"Index Name"`
	Plans        []planNode `json:"Plans"`
}

// walkPlan visits n and every node below it.
func walkPlan(n planNode, fn func(planNode)) {
	fn(n)
	for _, c := range n.Plans {
		walkPlan(c, fn)
	}
}

// planTree renders the node types of a plan, for the test log.
func planTree(n planNode, depth int) string {
	var sb strings.Builder
	sb.WriteString(strings.Repeat("  ", depth))
	sb.WriteString(n.NodeType)
	if n.RelationName != "" {
		sb.WriteString(" on " + n.RelationName)
	}
	if n.IndexName != "" {
		sb.WriteString(" using " + n.IndexName)
	}
	sb.WriteString("\n")
	for _, c := range n.Plans {
		sb.WriteString(planTree(c, depth+1))
	}
	return sb.String()
}

// explainPlan runs EXPLAIN on q with args and returns the parsed plan and, when
// analyze is set, the measured execution time in milliseconds.
func explainPlan(t *testing.T, ctx context.Context, db *sql.DB, q string, args []any, analyze bool) (planNode, float64) {
	t.Helper()
	prefix := `EXPLAIN (FORMAT JSON) `
	if analyze {
		prefix = `EXPLAIN (ANALYZE, FORMAT JSON) `
	}
	var raw []byte
	require.NoError(t, db.QueryRowContext(ctx, prefix+q, args...).Scan(&raw))

	var out []struct {
		Plan          planNode `json:"Plan"`
		ExecutionTime float64  `json:"Execution Time"`
	}
	require.NoError(t, json.Unmarshal(raw, &out))
	require.Len(t, out, 1)
	return out[0].Plan, out[0].ExecutionTime
}

// capturedStmt is one statement a capturing pool sent.
type capturedStmt struct {
	query string
	args  []any
}

// sqlCapture records the statements a *sql.DB sends, so the plan test can
// EXPLAIN the exact query the store issues instead of a copy of it that would
// drift the moment the store changes.
type sqlCapture struct {
	mu    sync.Mutex
	stmts []capturedStmt
}

func (c *sqlCapture) record(q string, args []driver.NamedValue) {
	vals := make([]any, len(args))
	for i, a := range args {
		vals[i] = a.Value
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	c.stmts = append(c.stmts, capturedStmt{query: q, args: vals})
}

// find returns the last recorded statement whose text contains fragment.
func (c *sqlCapture) find(fragment string) (string, []any, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	for i := len(c.stmts) - 1; i >= 0; i-- {
		if strings.Contains(c.stmts[i].query, fragment) {
			return c.stmts[i].query, c.stmts[i].args, true
		}
	}
	return "", nil, false
}

// captureDriver is pq with a recorder in front of it.
type captureDriver struct{ rec *sqlCapture }

func (d captureDriver) Open(name string) (driver.Conn, error) {
	conn, err := (&pq.Driver{}).Open(name)
	if err != nil {
		return nil, err
	}
	return &captureConn{Conn: conn, rec: d.rec}, nil
}

// captureConn records every query before handing it to the real connection.
type captureConn struct {
	driver.Conn
	rec *sqlCapture
}

func (c *captureConn) QueryContext(ctx context.Context, q string, args []driver.NamedValue) (driver.Rows, error) {
	c.rec.record(q, args)
	qc, ok := c.Conn.(driver.QueryerContext)
	if !ok {
		return nil, fmt.Errorf("guard test: the wrapped driver does not support QueryContext")
	}
	return qc.QueryContext(ctx, q, args)
}

// openCapturingDB opens dsn through a driver that records every statement.
func openCapturingDB(t *testing.T, dsn string, rec *sqlCapture) *sql.DB {
	t.Helper()
	// A unique name per call: sql.Register panics on a duplicate, and the tests
	// of this package share one process.
	name := fmt.Sprintf("pqcapture_%d", time.Now().UnixNano())
	sql.Register(name, captureDriver{rec: rec})
	db, err := sql.Open(name, dsn)
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	return db
}

// TestStoreEventGroupsExplainUsesThePartialIndex pins the plan of the grouped
// query on a table the size of a real deployment: the partial index on
// dedup_key <> ” has to carry the aggregate, and the query must not fall back
// to a sequential scan of the whole audit trail.
//
// The row count is 200k with half of the rows keyed, which is the shape the
// console sees: every hit is recorded and clean passes are sampled, so the keyed
// rows are a large fraction of the table and the planner has a real choice to
// make. The execution time is logged, not asserted: it depends on the machine.
func TestStoreEventGroupsExplainUsesThePartialIndex(t *testing.T) {
	ctx := context.Background()
	_, db := newGuardStore(t)

	// The harness gives every test its own throw-away database, so this load
	// cannot reach another test. The truncate is a belt-and-braces for a run
	// against a shared DSN.
	t.Cleanup(func() {
		_, _ = db.ExecContext(context.Background(), `TRUNCATE gatex_guard_events`)
	})

	const rows = 200_000
	// The window is fixed before the load, so the rows land strictly inside it
	// and the assertion below does not depend on how long the load takes.
	to := time.Now().UTC()
	from := to.Add(-7 * 24 * time.Hour)

	// One statement, not a Go loop: 200k rows through the driver would dominate
	// the runtime of the test. Half the rows carry a key drawn from 2500 groups,
	// and created_at is spread across the whole 7-day window the query asks for
	// (604000s, so the oldest row is still inside the half-open range).
	_, err := db.ExecContext(ctx, `
INSERT INTO gatex_guard_events (request_id, source, final_action, data_level, created_at, dedup_key)
SELECT 'req-' || g, 'gateway', 'allow', 1,
       $2::timestamptz - ((g * 604000 / $1) * interval '1 second'),
       CASE WHEN g % 2 = 0 THEN 'key-' || (g % 5000) ELSE '' END
FROM generate_series(1, $1::bigint) g`, rows, to)
	require.NoError(t, err)

	// VACUUM, not just ANALYZE. The aggregate reads only (created_at, dedup_key),
	// which idx_gatex_guard_events_dedup_created covers, so the planner can
	// answer it with an index-only scan — but only once the visibility map says
	// the pages are all-visible. With a bare ANALYZE the same query is a Seq
	// Scan, which is what this test would otherwise be measuring.
	_, err = db.ExecContext(ctx, `VACUUM (ANALYZE) gatex_guard_events`)
	require.NoError(t, err)

	var keyed, groups int
	require.NoError(t, db.QueryRowContext(ctx,
		`SELECT count(*) FILTER (WHERE dedup_key <> ''), count(DISTINCT dedup_key) FILTER (WHERE dedup_key <> '')
		   FROM gatex_guard_events`).Scan(&keyed, &groups))
	require.Equal(t, rows/2, keyed)
	require.Equal(t, 2500, groups)

	// The query under test is the one the store actually sends: a capturing pool
	// records it, and the plan below is EXPLAIN of that exact text with the same
	// arguments.
	rec := &sqlCapture{}
	capStore := guard.New(openCapturingDB(t, db.DSN, rec))

	page, total, err := capStore.ListEventGroups(ctx,
		guard.EventFilter{From: &from, To: &to}, guard.Page{Limit: 3})
	require.NoError(t, err)
	require.Equal(t, groups, total, "the 7-day window covers every keyed row")
	require.Len(t, page, 3)

	q, args, ok := rec.find("JOIN LATERAL")
	require.True(t, ok, "the grouped query must have been sent")
	require.Contains(t, q, "dedup_key <> ''",
		"the partial index is defined on this predicate, so the query has to spell it out")

	plan, _ := explainPlan(t, ctx, db.DB, q, args, false)
	t.Logf("grouped query plan over %d rows (%d keyed, %d groups):\n%s", rows, keyed, groups, planTree(plan, 0))

	var seqScan, dedupIndex bool
	walkPlan(plan, func(n planNode) {
		if n.NodeType == "Seq Scan" && n.RelationName == "gatex_guard_events" {
			seqScan = true
		}
		if n.IndexName == "idx_gatex_guard_events_dedup_created" ||
			n.IndexName == "idx_gatex_guard_events_dedup_key" {
			dedupIndex = true
		}
	})
	require.False(t, seqScan,
		"the grouped query must not sequentially scan gatex_guard_events")
	require.True(t, dedupIndex,
		"the grouped query must be answered by one of the two dedup indexes")

	// The timing is reported, not asserted: it depends on the machine.
	_, execMs := explainPlan(t, ctx, db.DB, q, args, true)
	t.Logf("grouped query execution time over %d rows: %.2f ms", rows, execMs)
	require.Positive(t, execMs)

	// The store still returns the right page on the loaded table, so the plan
	// above is the plan of a query that works: the page is ordered by the group's
	// newest row, and every group counts the rows that share its key.
	require.Len(t, page, 3)
	require.True(t, page[0].LastSeenAt.After(page[1].LastSeenAt) ||
		page[0].LastSeenAt.Equal(page[1].LastSeenAt), "the page is newest group first")
	require.True(t, page[1].LastSeenAt.After(page[2].LastSeenAt) ||
		page[1].LastSeenAt.Equal(page[2].LastSeenAt), "the page is newest group first")
	for _, g := range page {
		require.NotEmpty(t, g.DedupKey)
		require.Positive(t, g.GroupCount)
		require.True(t, g.LastSeenAt.Equal(g.Event.CreatedAt),
			"the representative row of %q must be the group's newest", g.DedupKey)
	}
}
