package higressimport

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/lib/pq"
)

const table = "gatex_higress_import_keys"

// ErrNotFound: no staged key with that id.
var ErrNotFound = errors.New("higressimport: staged key not found")

// KeyRow is a staged key as the page gets it: the value is masked.
type KeyRow struct {
	ID           int64      `json:"id"`
	KeyMasked    string     `json:"key_masked"`
	Status       string     `json:"status"`
	Issues       []string   `json:"issues"`
	KeyName      string     `json:"key_name"`
	Email        string     `json:"email"`
	DisplayName  string     `json:"display_name"`
	Models       []string   `json:"models"`
	Decision     string     `json:"decision"`
	Edited       bool       `json:"edited"`
	UserName     string     `json:"user_name"`
	PhoneNumber  string     `json:"phone_number"`
	ConsumerName string     `json:"consumer_name"`
	AppName      string     `json:"app_name"`
	Creator      string     `json:"creator"`
	MemberID     *int64     `json:"member_id"`
	KeyID        *int64     `json:"key_id"`
	Error        string     `json:"error"`
	Warning      string     `json:"warning"`
	ExtractedAt  time.Time  `json:"extracted_at"`
	UpdatedAt    time.Time  `json:"updated_at"`
	SyncedAt     *time.Time `json:"synced_at"`

	key string // the value, for the sync only
}

const rowColumns = `id, api_key, status, issues, key_name, email, display_name, models, decision, edited,
	user_name, phone_number, consumer_name, app_name, creator, member_id, key_id, error, warning, extracted_at, updated_at, synced_at`

type scanner interface{ Scan(dest ...any) error }

func scanRow(sc scanner) (KeyRow, error) {
	var r KeyRow
	var member, key sql.NullInt64
	var synced sql.NullTime
	err := sc.Scan(&r.ID, &r.key, &r.Status, pq.Array(&r.Issues), &r.KeyName, &r.Email, &r.DisplayName, pq.Array(&r.Models),
		&r.Decision, &r.Edited, &r.UserName, &r.PhoneNumber, &r.ConsumerName, &r.AppName, &r.Creator, &member, &key,
		&r.Error, &r.Warning, &r.ExtractedAt, &r.UpdatedAt, &synced)
	if err != nil {
		return r, err
	}
	r.KeyMasked = MaskKey(r.key)
	if r.Issues == nil {
		r.Issues = []string{}
	}
	if r.Models == nil {
		r.Models = []string{}
	}
	if member.Valid {
		r.MemberID = &member.Int64
	}
	if key.Valid {
		r.KeyID = &key.Int64
	}
	if synced.Valid {
		r.SyncedAt = &synced.Time
	}
	return r, nil
}

type keyStore struct{ db *sql.DB }

// ExtractResult counts what an extraction did to the staged keys.
type ExtractResult struct {
	Rows int `json:"rows"`
	Keys int `json:"keys"`
	// New keys were not staged before; Refreshed ones were analysed again;
	// Kept ones were left alone (carried over, skipped, failed or corrected by
	// the administrator).
	New       int `json:"new"`
	Refreshed int `json:"refreshed"`
	Kept      int `json:"kept"`
}

// merge stages the analysed keys. A key that was already decided about, or
// carried over, keeps what it has.
func (s keyStore) merge(ctx context.Context, keys []StagedKey) (ExtractResult, error) {
	res := ExtractResult{Keys: len(keys)}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return res, err
	}
	defer func() { _ = tx.Rollback() }()
	stmt, err := tx.PrepareContext(ctx, `INSERT INTO `+table+` AS t
		(api_key, status, issues, key_name, email, display_name, models, user_name, phone_number, consumer_name, app_name, creator)
		VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12)
		ON CONFLICT (api_key) DO UPDATE SET status = EXCLUDED.status, issues = EXCLUDED.issues, key_name = EXCLUDED.key_name,
			email = EXCLUDED.email, display_name = EXCLUDED.display_name, models = EXCLUDED.models, user_name = EXCLUDED.user_name,
			phone_number = EXCLUDED.phone_number, consumer_name = EXCLUDED.consumer_name, app_name = EXCLUDED.app_name,
			creator = EXCLUDED.creator, extracted_at = now(), updated_at = now()
		WHERE t.status IN ('ready','hold') AND NOT t.edited
		RETURNING (xmax = 0)`)
	if err != nil {
		return res, err
	}
	defer func() { _ = stmt.Close() }()
	for _, k := range keys {
		var inserted bool
		err := stmt.QueryRowContext(ctx, k.Key, k.Status, pq.Array(k.Issues), k.KeyName, k.Email, k.DisplayName, pq.Array(k.Models),
			k.User, k.Phone, k.Consumer, k.App, k.Creator).Scan(&inserted)
		switch {
		case errors.Is(err, sql.ErrNoRows):
			res.Kept++
		case err != nil:
			return res, fmt.Errorf("stage key %s: %w", MaskKey(k.Key), err)
		case inserted:
			res.New++
		default:
			res.Refreshed++
		}
	}
	return res, tx.Commit()
}

// ListFilter selects staged keys. Empty fields match everything.
type ListFilter struct {
	Status string
	Issue  string
	Query  string
	Limit  int
	Offset int
}

func (s keyStore) list(ctx context.Context, f ListFilter) ([]KeyRow, int, error) {
	where, args := []string{"TRUE"}, []any{}
	arg := func(v any) string {
		args = append(args, v)
		return fmt.Sprintf("$%d", len(args))
	}
	if f.Status != "" {
		where = append(where, "status = "+arg(f.Status))
	}
	if f.Issue != "" {
		where = append(where, arg(f.Issue)+" = ANY(issues)")
	}
	if q := strings.TrimSpace(f.Query); q != "" {
		p := arg("%" + strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`).Replace(strings.ToLower(q)) + "%")
		where = append(where, "(lower(email) LIKE "+p+" OR lower(display_name) LIKE "+p+" OR lower(key_name) LIKE "+p+
			" OR lower(user_name) LIKE "+p+" OR phone_number LIKE "+p+" OR lower(consumer_name) LIKE "+p+")")
	}
	cond := strings.Join(where, " AND ")
	var total int
	if err := s.db.QueryRowContext(ctx, `SELECT count(*) FROM `+table+` WHERE `+cond, args...).Scan(&total); err != nil {
		return nil, 0, err
	}
	rows, err := s.db.QueryContext(ctx, `SELECT `+rowColumns+` FROM `+table+` WHERE `+cond+
		` ORDER BY phone_number, email, id LIMIT `+arg(f.Limit)+` OFFSET `+arg(f.Offset), args...)
	if err != nil {
		return nil, 0, err
	}
	defer func() { _ = rows.Close() }()
	out := []KeyRow{}
	for rows.Next() {
		r, err := scanRow(rows)
		if err != nil {
			return nil, 0, err
		}
		out = append(out, r)
	}
	return out, total, rows.Err()
}

func (s keyStore) get(ctx context.Context, id int64) (KeyRow, error) {
	r, err := scanRow(s.db.QueryRowContext(ctx, `SELECT `+rowColumns+` FROM `+table+` WHERE id = $1`, id))
	if errors.Is(err, sql.ErrNoRows) {
		return r, ErrNotFound
	}
	return r, err
}

// Summary counts the staged keys.
type Summary struct {
	Total         int            `json:"total"`
	ByStatus      map[string]int `json:"by_status"`
	ByIssue       map[string]int `json:"by_issue"`
	LastExtractAt *time.Time     `json:"last_extract_at"`
	LastSyncAt    *time.Time     `json:"last_sync_at"`
}

func (s keyStore) summary(ctx context.Context) (Summary, error) {
	out := Summary{ByStatus: map[string]int{}, ByIssue: map[string]int{}}
	for _, st := range []string{StatusReady, StatusHold, StatusSkip, StatusDone, StatusFailed} {
		out.ByStatus[st] = 0
	}
	var extract, synced sql.NullTime
	if err := s.db.QueryRowContext(ctx, `SELECT count(*), max(extracted_at), max(synced_at) FROM `+table).Scan(&out.Total, &extract, &synced); err != nil {
		return out, err
	}
	if extract.Valid {
		out.LastExtractAt = &extract.Time
	}
	if synced.Valid {
		out.LastSyncAt = &synced.Time
	}
	for q, into := range map[string]map[string]int{
		`SELECT status, count(*) FROM ` + table + ` GROUP BY 1`: out.ByStatus,
		// Only the keys still waiting count as open issues.
		`SELECT i, count(*) FROM ` + table + `, unnest(issues) AS i WHERE status = 'hold' GROUP BY 1`: out.ByIssue,
	} {
		rows, err := s.db.QueryContext(ctx, q)
		if err != nil {
			return out, err
		}
		for rows.Next() {
			var k string
			var n int
			if err := rows.Scan(&k, &n); err != nil {
				_ = rows.Close()
				return out, err
			}
			into[k] = n
		}
		if err := errors.Join(rows.Err(), rows.Close()); err != nil {
			return out, err
		}
	}
	return out, nil
}

// resolve writes the administrator's decision. A key that was carried over is
// not touched.
func (s keyStore) resolve(ctx context.Context, id int64, status, keyName, email, displayName, decision string, models []string) (KeyRow, error) {
	r, err := scanRow(s.db.QueryRowContext(ctx, `UPDATE `+table+` SET status = $2, key_name = $3, email = $4, display_name = $5,
		decision = $6, models = $7, edited = TRUE, error = '', updated_at = now()
		WHERE id = $1 AND status <> 'done' RETURNING `+rowColumns, id, status, keyName, email, displayName, decision, pq.Array(models)))
	if errors.Is(err, sql.ErrNoRows) {
		return r, ErrNotFound
	}
	return r, err
}

// resolveBulk decides about every key on hold that carries the issue. ready
// only takes the keys that need no correction: nothing but the issues in
// acceptable is wrong with them and what the sync needs is filled in.
func (s keyStore) resolveBulk(ctx context.Context, issue, status, decision string, acceptable []string) (int, error) {
	q := `UPDATE ` + table + ` SET status = $2, decision = $3, edited = TRUE, error = '', updated_at = now()
		WHERE status = 'hold' AND $1 = ANY(issues)`
	args := []any{issue, status, decision}
	if status == StatusReady {
		q += ` AND issues <@ $4 AND btrim(email) <> '' AND btrim(display_name) <> '' AND btrim(key_name) <> ''`
		args = append(args, pq.Array(acceptable))
	}
	res, err := s.db.ExecContext(ctx, q, args...)
	if err != nil {
		return 0, err
	}
	n, err := res.RowsAffected()
	return int(n), err
}

// retryFailed puts every failed key back to ready.
func (s keyStore) retryFailed(ctx context.Context) (int, error) {
	res, err := s.db.ExecContext(ctx, `UPDATE `+table+` SET status = 'ready', updated_at = now() WHERE status = 'failed'`)
	if err != nil {
		return 0, err
	}
	n, err := res.RowsAffected()
	return int(n), err
}

// readyBatch returns the ready keys of the first maxPeople emails (a key
// without an email is its own "person").
func (s keyStore) readyBatch(ctx context.Context, maxPeople int) ([]KeyRow, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT `+rowColumns+` FROM `+table+`
		WHERE status = 'ready' AND lower(btrim(email)) IN (
			SELECT lower(btrim(email)) FROM `+table+` WHERE status = 'ready' GROUP BY 1 ORDER BY 1 LIMIT $1)
		ORDER BY lower(btrim(email)), id`, maxPeople)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var out []KeyRow
	for rows.Next() {
		r, err := scanRow(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

func (s keyStore) countReady(ctx context.Context) (int, error) {
	var n int
	err := s.db.QueryRowContext(ctx, `SELECT count(*) FROM `+table+` WHERE status = 'ready'`).Scan(&n)
	return n, err
}

// record writes the outcome of a sync round: one statement for the keys that
// went over, one for those that failed, whatever their number.
func (s keyStore) record(ctx context.Context, done, failed []outcome) error {
	if len(done) > 0 {
		ids, members, keys, warnings := make([]int64, len(done)), make([]int64, len(done)), make([]int64, len(done)), make([]string, len(done))
		for i, o := range done {
			ids[i], members[i], keys[i], warnings[i] = o.id, o.memberID, o.keyID, o.warning
		}
		if _, err := s.db.ExecContext(ctx, `UPDATE `+table+` t SET status = 'done', member_id = v.member_id, key_id = v.key_id, error = '',
			warning = v.warning, synced_at = now(), updated_at = now()
			FROM unnest($1::bigint[], $2::bigint[], $3::bigint[], $4::text[]) AS v(id, member_id, key_id, warning)
			WHERE t.id = v.id`, pq.Array(ids), pq.Array(members), pq.Array(keys), pq.Array(warnings)); err != nil {
			return err
		}
	}
	if len(failed) > 0 {
		ids, msgs := make([]int64, len(failed)), make([]string, len(failed))
		for i, o := range failed {
			ids[i], msgs[i] = o.id, o.failure
		}
		if _, err := s.db.ExecContext(ctx, `UPDATE `+table+` t SET status = 'failed', error = v.error, synced_at = now(), updated_at = now()
			FROM unnest($1::bigint[], $2::text[]) AS v(id, error) WHERE t.id = v.id`, pq.Array(ids), pq.Array(msgs)); err != nil {
			return err
		}
	}
	return nil
}
