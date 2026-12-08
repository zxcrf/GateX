package audit

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/lib/pq"
)

// Run statuses.
const (
	StatusQueued    = "queued"
	StatusRunning   = "running"
	StatusDone      = "done"
	StatusFailed    = "failed"
	StatusCancelled = "cancelled"
)

// Run triggers.
const (
	TriggerManual   = "manual"
	TriggerSchedule = "schedule"
)

// RunSettings is what a run was made with (never the key).
type RunSettings struct {
	Model    string `json:"model"`
	Samples  int    `json:"samples"`
	Top      int    `json:"top"`
	MinScore int    `json:"min_score"`
	Biggest  int    `json:"biggest"`
	MaxDocs  int    `json:"max_docs"`
	// Review: the run reviewed its candidates (a model was set when it was
	// carried out), Model the one it asked.
	Review bool `json:"review"`
}

func runSettingsOf(s Settings) RunSettings {
	return RunSettings{Model: s.LLMModel, Samples: s.Samples, Top: s.Top, MinScore: s.MinScore, Biggest: s.Biggest, MaxDocs: s.MaxDocs, Review: s.Reviewable()}
}

// Run is one audit run.
type Run struct {
	ID              int64       `json:"id"`
	Status          string      `json:"status"`
	Trigger         string      `json:"trigger"`
	WindowStart     time.Time   `json:"window_start"`
	WindowEnd       time.Time   `json:"window_end"`
	CreatedBy       *int64      `json:"created_by"`
	CreatedAt       time.Time   `json:"created_at"`
	StartedAt       *time.Time  `json:"started_at"`
	FinishedAt      *time.Time  `json:"finished_at"`
	CancelRequested bool        `json:"cancel_requested"`
	Settings        RunSettings `json:"settings"`
	DocsRead        int64       `json:"docs_read"`
	DocsParsed      int64       `json:"docs_parsed"`
	Sources         int         `json:"sources"`
	Candidates      int         `json:"candidates"`
	// Reviewed counts the sources the model judged; ReviewErrors those whose
	// review failed (unreachable model, samples gone).
	Reviewed     int    `json:"reviewed"`
	ReviewErrors int    `json:"review_errors"`
	Farming      int    `json:"farming"`
	Suspicious   int    `json:"suspicious"`
	Truncated    bool   `json:"truncated"`
	Error        string `json:"error"`
	// RequestsPurgedAt: when the retention deleted the run's request ids (the
	// call list's audit verdict filter no longer finds its calls).
	RequestsPurgedAt *time.Time `json:"requests_purged_at"`
	heartbeat        *time.Time
}

const runCols = `id, status, trigger, window_start, window_end, created_by, created_at, started_at, finished_at, cancel_requested,
settings, docs_read, docs_parsed, sources, candidates, reviewed, review_errors, farming, suspicious, truncated, error, heartbeat_at,
requests_purged_at`

type scanner interface{ Scan(dest ...any) error }

func scanRun(r scanner) (*Run, error) {
	var run Run
	var settings []byte
	if err := r.Scan(&run.ID, &run.Status, &run.Trigger, &run.WindowStart, &run.WindowEnd, &run.CreatedBy, &run.CreatedAt, &run.StartedAt,
		&run.FinishedAt, &run.CancelRequested, &settings, &run.DocsRead, &run.DocsParsed, &run.Sources, &run.Candidates, &run.Reviewed,
		&run.ReviewErrors, &run.Farming, &run.Suspicious, &run.Truncated, &run.Error, &run.heartbeat, &run.RequestsPurgedAt); err != nil {
		return nil, err
	}
	_ = json.Unmarshal(settings, &run.Settings)
	return &run, nil
}

// SampleRef is a sampled request: its client request id and completion time.
type SampleRef struct {
	ID string    `json:"id"`
	At time.Time `json:"at"`
}

// SourceRow is a stored source.
type SourceRow struct {
	ID          int64       `json:"id"`
	RunID       int64       `json:"run_id"`
	Fingerprint string      `json:"fingerprint"`
	Requests    int64       `json:"requests"`
	OutShare    float64     `json:"out_share"`
	AvgOut      int64       `json:"avg_out"`
	Score       int         `json:"score"`
	Flags       []string    `json:"flags"`
	Stats       Stats       `json:"stats"`
	Model       string      `json:"model"`
	Client      string      `json:"client"`
	FirstAt     time.Time   `json:"first_at"`
	LastAt      time.Time   `json:"last_at"`
	Samples     []SampleRef `json:"samples"`
	Candidate   bool        `json:"candidate"`
	Allowlisted bool        `json:"allowlisted"`
	Verdict     *string     `json:"verdict"`
	Confidence  *float64    `json:"confidence"`
	Reasons     []string    `json:"reasons"`
	ReviewModel string      `json:"review_model"`
	ReviewedAt  *time.Time  `json:"reviewed_at"`
	// RequestIDs are the source's requests in usage_logs form ("client:" +
	// the document id), kept for a candidate only (SaveSources); never read
	// back with the row.
	RequestIDs []string `json:"-"`
}

const sourceCols = `id, run_id, fingerprint, requests, out_share, avg_out, score, flags, stats, model, client, first_at, last_at, samples,
candidate, allowlisted, verdict, confidence, reasons, review_model, reviewed_at`

func scanSource(r scanner) (*SourceRow, error) {
	var s SourceRow
	var stats, samples []byte
	if err := r.Scan(&s.ID, &s.RunID, &s.Fingerprint, &s.Requests, &s.OutShare, &s.AvgOut, &s.Score, pq.Array(&s.Flags), &stats, &s.Model,
		&s.Client, &s.FirstAt, &s.LastAt, &samples, &s.Candidate, &s.Allowlisted, &s.Verdict, &s.Confidence, pq.Array(&s.Reasons),
		&s.ReviewModel, &s.ReviewedAt); err != nil {
		return nil, err
	}
	_ = json.Unmarshal(stats, &s.Stats)
	_ = json.Unmarshal(samples, &s.Samples)
	if s.Flags == nil {
		s.Flags = []string{}
	}
	if s.Reasons == nil {
		s.Reasons = []string{}
	}
	if s.Samples == nil {
		s.Samples = []SampleRef{}
	}
	return &s, nil
}

// asSource is the stored source as Source, for a review.
func (s *SourceRow) asSource() *Source {
	return &Source{Fingerprint: s.Fingerprint, Requests: int(s.Requests), Model: s.Model, Client: s.Client, OutShare: s.OutShare,
		AvgOut: int(s.AvgOut), First: s.FirstAt, Last: s.LastAt, Stats: s.Stats, Score: s.Score, Flags: s.Flags}
}

// AllowEntry is a fingerprint marked as known business.
type AllowEntry struct {
	Fingerprint string    `json:"fingerprint"`
	Note        string    `json:"note"`
	CreatedBy   *int64    `json:"created_by"`
	CreatedAt   time.Time `json:"created_at"`
}

// ErrNotFound: no such run, source or entry.
var ErrNotFound = errors.New("audit: not found")

// Store is the PostgreSQL side of the audit (migration gatex_0018).
type Store struct{ db *sql.DB }

func NewStore(db *sql.DB) *Store { return &Store{db: db} }

// CreateRun queues a run. A scheduled run of a window that already has one is
// not queued again (nil, nil).
func (st *Store) CreateRun(ctx context.Context, start, end time.Time, trigger string, by *int64, s RunSettings) (*Run, error) {
	raw, _ := json.Marshal(s)
	conflict := ""
	if trigger == TriggerSchedule {
		conflict = " ON CONFLICT (window_start) WHERE trigger = 'schedule' DO NOTHING"
	}
	run, err := scanRun(st.db.QueryRowContext(ctx, `INSERT INTO gatex_audit_runs (trigger, window_start, window_end, created_by, settings)
VALUES ($1, $2, $3, $4, $5)`+conflict+` RETURNING `+runCols, trigger, start, end, by, raw))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	return run, err
}

// ListRuns lists the runs newest first, before beforeID when it is set.
func (st *Store) ListRuns(ctx context.Context, limit int, beforeID int64) ([]Run, error) {
	q := `SELECT ` + runCols + ` FROM gatex_audit_runs`
	args := []any{limit}
	if beforeID > 0 {
		q += ` WHERE id < $2`
		args = append(args, beforeID)
	}
	rows, err := st.db.QueryContext(ctx, q+` ORDER BY id DESC LIMIT $1`, args...)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	out := []Run{}
	for rows.Next() {
		r, err := scanRun(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, *r)
	}
	return out, rows.Err()
}

func (st *Store) GetRun(ctx context.Context, id int64) (*Run, error) {
	r, err := scanRun(st.db.QueryRowContext(ctx, `SELECT `+runCols+` FROM gatex_audit_runs WHERE id = $1`, id))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	return r, err
}

// Cancel asks a run to stop: a queued one is cancelled at once, a running one
// when its worker next looks. A finished run is answered as it is.
func (st *Store) Cancel(ctx context.Context, id int64) (*Run, error) {
	r, err := scanRun(st.db.QueryRowContext(ctx, `UPDATE gatex_audit_runs SET cancel_requested = TRUE,
  status = CASE WHEN status = 'queued' THEN 'cancelled' ELSE status END,
  finished_at = CASE WHEN status = 'queued' THEN NOW() ELSE finished_at END
WHERE id = $1 AND status IN ('queued', 'running') RETURNING `+runCols, id))
	if errors.Is(err, sql.ErrNoRows) {
		return st.GetRun(ctx, id)
	}
	return r, err
}

// Claim takes the oldest queued run for this instance (nil when none).
func (st *Store) Claim(ctx context.Context) (*Run, error) {
	r, err := scanRun(st.db.QueryRowContext(ctx, `UPDATE gatex_audit_runs SET status = 'running', started_at = NOW(), heartbeat_at = NOW()
WHERE id = (SELECT id FROM gatex_audit_runs WHERE status = 'queued' ORDER BY id LIMIT 1 FOR UPDATE SKIP LOCKED) RETURNING `+runCols))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	return r, err
}

// errLost: the run is no longer this worker's (failed stale meanwhile).
var errLost = errors.New("audit: the run is no longer running")

// Beat records progress and answers whether the run was asked to stop. A run
// that is no longer running (failed stale) answers errLost.
func (st *Store) Beat(ctx context.Context, id, read, parsed int64) (cancel bool, err error) {
	err = st.db.QueryRowContext(ctx, `UPDATE gatex_audit_runs SET heartbeat_at = NOW(), docs_read = $2, docs_parsed = $3
WHERE id = $1 AND status = 'running' RETURNING cancel_requested`, id, read, parsed).Scan(&cancel)
	if errors.Is(err, sql.ErrNoRows) {
		return false, errLost
	}
	return cancel, err
}

// FailStale fails the running runs whose worker has not beaten for stale (an
// instance that died or restarted), by the database's clock, the one the
// beats are written with.
func (st *Store) FailStale(ctx context.Context, stale time.Duration, msg string) (int64, error) {
	res, err := st.db.ExecContext(ctx, `UPDATE gatex_audit_runs SET status = 'failed', finished_at = NOW(), error = $2
WHERE status = 'running' AND COALESCE(heartbeat_at, started_at, created_at) < NOW() - make_interval(secs => $1)`, stale.Seconds(), msg)
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
}

// Outcome is what a finished run records.
type Outcome struct {
	Status     string
	DocsRead   int64
	DocsParsed int64
	Sources    int
	Candidates int
	Truncated  bool
	Error      string
}

// Finish records the end of a running run (errLost when it is not running
// any more: failed stale meanwhile, its outcome is not written over it); the
// review counts come from its sources.
func (st *Store) Finish(ctx context.Context, id int64, o Outcome) error {
	res, err := st.db.ExecContext(ctx, `UPDATE gatex_audit_runs SET status = $2, finished_at = NOW(), heartbeat_at = NOW(),
  docs_read = $3, docs_parsed = $4, sources = $5, candidates = $6, truncated = $7, error = $8
WHERE id = $1 AND status = 'running'`, id, o.Status, o.DocsRead, o.DocsParsed, o.Sources, o.Candidates, o.Truncated, o.Error)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return errLost
	}
	return st.Recount(ctx, id)
}

// SetCounts records the source figures of a running run before its reviews
// start, and whether (and with which model) it reviews.
func (st *Store) SetCounts(ctx context.Context, id int64, read, parsed int64, sources, candidates int, truncated bool, rs RunSettings) error {
	raw, _ := json.Marshal(rs)
	res, err := st.db.ExecContext(ctx, `UPDATE gatex_audit_runs SET heartbeat_at = NOW(), docs_read = $2, docs_parsed = $3,
  sources = $4, candidates = $5, truncated = $6, settings = $7 WHERE id = $1 AND status = 'running'`, id, read, parsed, sources, candidates, truncated, raw)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return errLost
	}
	return nil
}

// Recount takes the review counts of a run from its sources.
func (st *Store) Recount(ctx context.Context, id int64) error {
	_, err := st.db.ExecContext(ctx, `UPDATE gatex_audit_runs r SET
  reviewed = c.reviewed, review_errors = c.errors, farming = c.farming, suspicious = c.suspicious
FROM (SELECT COUNT(*) FILTER (WHERE verdict IN ('farming', 'suspicious', 'legit')) AS reviewed,
             COUNT(*) FILTER (WHERE verdict = 'error') AS errors,
             COUNT(*) FILTER (WHERE verdict = 'farming') AS farming,
             COUNT(*) FILTER (WHERE verdict = 'suspicious') AS suspicious
      FROM gatex_audit_sources WHERE run_id = $1) c
WHERE r.id = $1`, id)
	return err
}

// SaveSources stores the sources of a run, and the requests of its
// candidates (gatex_audit_requests, read by the call list's audit verdict
// filter); it returns their ids by fingerprint.
func (st *Store) SaveSources(ctx context.Context, runID int64, rows []SourceRow) (map[string]int64, error) {
	ids := make(map[string]int64, len(rows))
	tx, err := st.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback() }()
	stmt, err := tx.PrepareContext(ctx, `INSERT INTO gatex_audit_sources (run_id, fingerprint, requests, out_share, avg_out, score, flags, stats,
  model, client, first_at, last_at, samples, candidate, allowlisted)
VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,$14,$15) RETURNING id`)
	if err != nil {
		return nil, err
	}
	defer func() { _ = stmt.Close() }()
	for _, r := range rows {
		stats, _ := json.Marshal(r.Stats)
		samples, _ := json.Marshal(r.Samples)
		var id int64
		if err := stmt.QueryRowContext(ctx, runID, r.Fingerprint, r.Requests, r.OutShare, r.AvgOut, r.Score, pq.Array(r.Flags), stats,
			r.Model, r.Client, r.FirstAt, r.LastAt, samples, r.Candidate, r.Allowlisted).Scan(&id); err != nil {
			return nil, err
		}
		ids[r.Fingerprint] = id
		for rest := r.RequestIDs; len(rest) > 0; {
			n := min(len(rest), requestChunk)
			if _, err := tx.ExecContext(ctx, `INSERT INTO gatex_audit_requests (request_id, source_id)
SELECT DISTINCT unnest($1::text[]), $2::bigint ON CONFLICT DO NOTHING`, pq.Array(rest[:n]), id); err != nil {
				return nil, err
			}
			rest = rest[n:]
		}
	}
	return ids, tx.Commit()
}

// requestChunk is how many request ids one insert carries.
const requestChunk = 5000

// SaveVerdict records a review of a source.
func (st *Store) SaveVerdict(ctx context.Context, sourceID int64, v Verdict, model string) error {
	reasons := v.Reasons
	if reasons == nil {
		reasons = []string{}
	}
	_, err := st.db.ExecContext(ctx, `UPDATE gatex_audit_sources SET verdict = $2, confidence = $3, reasons = $4, review_model = $5, reviewed_at = NOW()
WHERE id = $1`, sourceID, v.Verdict, v.Confidence, pq.Array(reasons), model)
	return err
}

// SourceFilter narrows the sources of a run.
type SourceFilter struct {
	// View: "candidates" (default), "all", "farming", "suspicious", "legit", "unreviewed".
	View  string
	Limit int
}

// ListSources lists the sources of a run, highest score first.
func (st *Store) ListSources(ctx context.Context, runID int64, f SourceFilter) ([]SourceRow, error) {
	cond := ""
	switch f.View {
	case "", "candidates":
		cond = ` AND candidate`
	case "all":
	case VerdictFarming, VerdictSuspicious, VerdictLegit:
		cond = fmt.Sprintf(` AND verdict = '%s'`, f.View) // one of three constants
	case "unreviewed":
		cond = ` AND candidate AND verdict IS NULL`
	default:
		return nil, &FieldError{Field: "view"}
	}
	rows, err := st.db.QueryContext(ctx, `SELECT `+sourceCols+` FROM gatex_audit_sources WHERE run_id = $1`+cond+`
ORDER BY score DESC, out_share DESC, id LIMIT $2`, runID, f.Limit)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	out := []SourceRow{}
	for rows.Next() {
		s, err := scanSource(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, *s)
	}
	return out, rows.Err()
}

func (st *Store) GetSource(ctx context.Context, runID, id int64) (*SourceRow, error) {
	s, err := scanSource(st.db.QueryRowContext(ctx, `SELECT `+sourceCols+` FROM gatex_audit_sources WHERE run_id = $1 AND id = $2`, runID, id))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	return s, err
}

// Allowlist lists the fingerprints marked as known business, newest first.
func (st *Store) Allowlist(ctx context.Context) ([]AllowEntry, error) {
	rows, err := st.db.QueryContext(ctx, `SELECT fingerprint, note, created_by, created_at FROM gatex_audit_allowlist ORDER BY created_at DESC, fingerprint`)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	out := []AllowEntry{}
	for rows.Next() {
		var e AllowEntry
		if err := rows.Scan(&e.Fingerprint, &e.Note, &e.CreatedBy, &e.CreatedAt); err != nil {
			return nil, err
		}
		out = append(out, e)
	}
	return out, rows.Err()
}

// AllowSet is the allowlist as a set.
func (st *Store) AllowSet(ctx context.Context) (map[string]bool, error) {
	list, err := st.Allowlist(ctx)
	if err != nil {
		return nil, err
	}
	out := make(map[string]bool, len(list))
	for _, e := range list {
		out[e.Fingerprint] = true
	}
	return out, nil
}

// Allow marks a fingerprint as known business (the note replaced when it is
// marked already); its sources in stored runs are flagged too.
func (st *Store) Allow(ctx context.Context, fp, note string, by *int64) (*AllowEntry, error) {
	var e AllowEntry
	if err := st.db.QueryRowContext(ctx, `INSERT INTO gatex_audit_allowlist (fingerprint, note, created_by) VALUES ($1, $2, $3)
ON CONFLICT (fingerprint) DO UPDATE SET note = EXCLUDED.note RETURNING fingerprint, note, created_by, created_at`, fp, note, by).
		Scan(&e.Fingerprint, &e.Note, &e.CreatedBy, &e.CreatedAt); err != nil {
		return nil, err
	}
	_, err := st.db.ExecContext(ctx, `UPDATE gatex_audit_sources SET allowlisted = TRUE WHERE fingerprint = $1`, fp)
	return &e, err
}

// Disallow removes the mark (ErrNotFound when there was none).
func (st *Store) Disallow(ctx context.Context, fp string) error {
	res, err := st.db.ExecContext(ctx, `DELETE FROM gatex_audit_allowlist WHERE fingerprint = $1`, fp)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	_, err = st.db.ExecContext(ctx, `UPDATE gatex_audit_sources SET allowlisted = FALSE WHERE fingerprint = $1`, fp)
	return err
}

// validFingerprint: a fingerprint is 12 lowercase hex characters.
func validFingerprint(fp string) bool {
	if len(fp) != 12 {
		return false
	}
	return strings.Trim(fp, "0123456789abcdef") == ""
}

/* ---- retention (migration gatex_0020) ---- */

// purgeBatch is how many request ids one delete removes (a variable only so
// tests can shrink it).
var purgeBatch int64 = 20000

// RunsHoldingRequests are finished runs whose window ended before cutoff and
// that still hold their request ids, oldest first, at most limit.
func (st *Store) RunsHoldingRequests(ctx context.Context, cutoff time.Time, limit int) ([]int64, error) {
	rows, err := st.db.QueryContext(ctx, `SELECT id FROM gatex_audit_runs
WHERE status NOT IN ('queued', 'running') AND window_end < $1 AND requests_purged_at IS NULL ORDER BY id LIMIT $2`, cutoff, limit)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var out []int64
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		out = append(out, id)
	}
	return out, rows.Err()
}

// PurgeRequests deletes the request ids of a run, a batch at a time, at most
// about max of them; once none remain the run is marked (done). Each batch is
// its own statement, so a large run never holds one long transaction.
func (st *Store) PurgeRequests(ctx context.Context, runID int64, max int64) (deleted int64, done bool, err error) {
	for deleted < max {
		res, err := st.db.ExecContext(ctx, `DELETE FROM gatex_audit_requests WHERE ctid IN (
  SELECT q.ctid FROM gatex_audit_requests q JOIN gatex_audit_sources s ON s.id = q.source_id WHERE s.run_id = $1 LIMIT $2)`, runID, purgeBatch)
		if err != nil {
			return deleted, false, err
		}
		n, _ := res.RowsAffected()
		deleted += n
		if n < purgeBatch {
			_, err := st.db.ExecContext(ctx, `UPDATE gatex_audit_runs SET requests_purged_at = NOW() WHERE id = $1 AND requests_purged_at IS NULL`, runID)
			return deleted, err == nil, err
		}
	}
	return deleted, false, nil
}

// DeleteRuns deletes the finished runs whose window ended before cutoff and
// whose request ids are gone (their sources go with them), at most limit.
func (st *Store) DeleteRuns(ctx context.Context, cutoff time.Time, limit int) (int64, error) {
	res, err := st.db.ExecContext(ctx, `DELETE FROM gatex_audit_runs WHERE id IN (SELECT id FROM gatex_audit_runs
WHERE status NOT IN ('queued', 'running') AND window_end < $1 AND requests_purged_at IS NOT NULL ORDER BY id LIMIT $2)`, cutoff, limit)
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
}
