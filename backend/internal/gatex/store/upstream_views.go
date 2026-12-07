package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"strconv"
	"time"

	"github.com/lib/pq"
)

// Read-only views of upstream tables (api_keys, users, user_platform_quotas)
// joined to the member rows that own them. Nothing here writes upstream.

// maskedKeyExpr never lets the key value leave the database. It is
// teamsvc.MaskKey's rule applied in SQL, character for character (the two are
// tested against each other): the first 4 and last 4 characters only for a key
// of at least 24 characters, the first 4 only for a key of 12 to 23, nothing below.
const maskedKeyExpr = `CASE WHEN length(btrim(k.key)) >= 24 THEN left(btrim(k.key), 4) || '****' || right(btrim(k.key), 4)
     WHEN length(btrim(k.key)) >= 12 THEN left(btrim(k.key), 4) || '****'
     ELSE '****' END`

// ScopedKey is an upstream API key (value masked) with the membership that owns it.
type ScopedKey struct {
	ID          int64
	Name        string
	MaskedKey   string
	GroupID     *int64
	GroupName   string
	Status      string
	IPWhitelist []string
	IPBlacklist []string
	LastUsedAt  *time.Time
	CreatedAt   time.Time
	UpdatedAt   time.Time
	ExpiresAt   *time.Time
	Quota       float64
	QuotaUsed   float64
	// AdminLocked: an administrator switched the key off (gatex_key_locks).
	AdminLocked bool

	RateLimit5h, RateLimit1d, RateLimit7d       float64
	Usage5h, Usage1d, Usage7d                   float64
	Window5hStart, Window1dStart, Window7dStart *time.Time

	NativeUserID      int64
	MemberID          int64
	MemberStatus      string
	MemberEmail       string
	MemberDisplayName string
	TeamID            int64
	TeamCode          string
	TeamName          string
}

// KeyFilter narrows a key listing; zero values match everything.
type KeyFilter struct {
	// Query is a case-insensitive substring of the key NAME (LIKE wildcards are
	// literal). The key value is never searched.
	Query    string
	Status   string
	MemberID int64
	GroupID  int64
}

// KeySummary is the read-only, masked view of one upstream API key used by the
// guard audit pages. The key value never leaves the database.
type KeySummary struct {
	ID        int64
	Name      string
	KeyPrefix string // maskedKeyExpr output: first 4 + **** + last 4
	UserID    int64
	GroupID   *int64
	Deleted   bool
}

// keySummaryCols is the column list of KeySummary, in scan order.
const keySummaryCols = `k.id, k.name, ` + maskedKeyExpr + `, k.user_id, k.group_id, k.deleted_at IS NOT NULL`

func scanKeySummary(r scanner) (KeySummary, error) {
	var (
		k     KeySummary
		group sql.NullInt64
	)
	if err := r.Scan(&k.ID, &k.Name, &k.KeyPrefix, &k.UserID, &group, &k.Deleted); err != nil {
		return k, err
	}
	if group.Valid {
		k.GroupID = &group.Int64
	}
	return k, nil
}

// KeySummariesByIDs returns the summaries of the given key ids, soft-deleted
// ones included (Deleted reports it). Missing ids are absent from the map.
func (s *Store) KeySummariesByIDs(ctx context.Context, ids []int64) (map[int64]KeySummary, error) {
	out := make(map[int64]KeySummary, len(ids))
	if len(ids) == 0 {
		return out, nil
	}
	rows, err := queryAll(ctx, s.ex(ctx), scanKeySummary,
		`SELECT `+keySummaryCols+` FROM api_keys k WHERE k.id = ANY($1::bigint[])`, pq.Array(ids))
	if err != nil {
		return nil, err
	}
	for _, k := range rows {
		out[k.ID] = k
	}
	return out, nil
}

// KeySearchFilter narrows SearchKeys; zero values match everything.
type KeySearchFilter struct {
	// Query matches the key NAME (case-insensitive substring), the MASKED key
	// value prefix, or — when it is all digits — the key id exactly.
	Query string
	// NativeUserIDs narrows to keys owned by any of these upstream users.
	NativeUserIDs []int64
	// KeyID, when positive, matches exactly one key id and includes soft-deleted
	// keys: the audit filter must be able to confirm a key the audit rows still
	// reference. It is ANDed with the other fields, not ORed into Query.
	KeyID int64
}

// SearchKeys returns live (not soft-deleted) key summaries, newest id first.
// An explicit KeyID also matches a soft-deleted key.
//
// The masked form is matched instead of the raw value so a caller cannot
// confirm a guessed middle one character at a time. The cost is that no index
// serves this predicate (the trgm GIN indexes are on the raw columns), so the
// scan is sequential; api_keys is small and the route is rate limited. A
// trigram expression index on the masked form is the follow-up fix.
func (s *Store) SearchKeys(ctx context.Context, f KeySearchFilter, limit int) ([]KeySummary, error) {
	where := ``
	args := []any{}
	// An exact id is asked for by a caller that already knows the key, so it is
	// also allowed to match a soft-deleted row.
	switch {
	case f.KeyID > 0:
		args = append(args, f.KeyID)
		where = ` WHERE k.id = $` + itoa(len(args))
	default:
		where = ` WHERE k.deleted_at IS NULL`
	}
	if f.Query != "" {
		// The name is matched as a substring, the value only as a prefix of the
		// MASKED form: matching the raw value would let a caller confirm a
		// guessed middle one character at a time, and matching the masked form
		// reveals nothing beyond the first 4 characters the caller already sees.
		args = append(args, "%"+escapeLike(f.Query)+"%", escapeLike(f.Query)+"%")
		cond := `(k.name ILIKE $` + itoa(len(args)-1) + ` ESCAPE '\' OR ` + maskedKeyExpr + ` LIKE $` + itoa(len(args)) + ` ESCAPE '\'`
		if id, ok := parseKeyIDQuery(f.Query); ok {
			args = append(args, id)
			cond += ` OR k.id = $` + itoa(len(args))
		}
		where += ` AND ` + cond + `)`
	}
	if len(f.NativeUserIDs) > 0 {
		args = append(args, pq.Array(f.NativeUserIDs))
		where += ` AND k.user_id = ANY($` + itoa(len(args)) + `::bigint[])`
	}
	args = append(args, limit)
	return queryAll(ctx, s.ex(ctx), scanKeySummary,
		`SELECT `+keySummaryCols+` FROM api_keys k`+where+` ORDER BY k.id DESC LIMIT $`+itoa(len(args)), args...)
}

// parseKeyIDQuery reads an all-digit query as a key id. Anything else (empty, a
// sign, a letter, an overflow) is not an id.
func parseKeyIDQuery(raw string) (int64, bool) {
	if raw == "" || len(raw) > 19 {
		return 0, false
	}
	for i := 0; i < len(raw); i++ {
		if raw[i] < '0' || raw[i] > '9' {
			return 0, false
		}
	}
	v, err := strconv.ParseInt(raw, 10, 64)
	if err != nil || v <= 0 {
		return 0, false
	}
	return v, true
}

const scopedKeyCols = `k.id, k.name, ` + maskedKeyExpr + `, k.group_id, COALESCE(g.name, ''), k.status,
k.ip_whitelist, k.ip_blacklist, k.last_used_at, k.created_at, k.updated_at, k.expires_at,
COALESCE(k.quota, 0)::double precision, COALESCE(k.quota_used, 0)::double precision,
COALESCE(k.rate_limit_5h, 0)::double precision, COALESCE(k.rate_limit_1d, 0)::double precision, COALESCE(k.rate_limit_7d, 0)::double precision,
COALESCE(k.usage_5h, 0)::double precision, COALESCE(k.usage_1d, 0)::double precision, COALESCE(k.usage_7d, 0)::double precision,
k.window_5h_start, k.window_1d_start, k.window_7d_start,
k.user_id, m.id, m.status, u.email, u.display_name, t.id, t.code, t.name, (kl.api_key_id IS NOT NULL)`

const scopedKeyFrom = `
FROM api_keys k
JOIN gatex_members m ON m.native_user_id = k.user_id
JOIN gatex_teams t ON t.id = m.team_id
JOIN gatex_users u ON u.id = m.gatex_user_id
LEFT JOIN groups g ON g.id = k.group_id
LEFT JOIN gatex_key_locks kl ON kl.api_key_id = k.id`

func scanScopedKey(r scanner) (ScopedKey, error) {
	var (
		k          ScopedKey
		allow, ban []byte
		group      sql.NullInt64
	)
	err := r.Scan(&k.ID, &k.Name, &k.MaskedKey, &group, &k.GroupName, &k.Status,
		&allow, &ban, &k.LastUsedAt, &k.CreatedAt, &k.UpdatedAt, &k.ExpiresAt,
		&k.Quota, &k.QuotaUsed, &k.RateLimit5h, &k.RateLimit1d, &k.RateLimit7d,
		&k.Usage5h, &k.Usage1d, &k.Usage7d, &k.Window5hStart, &k.Window1dStart, &k.Window7dStart,
		&k.NativeUserID, &k.MemberID, &k.MemberStatus, &k.MemberEmail, &k.MemberDisplayName, &k.TeamID, &k.TeamCode, &k.TeamName, &k.AdminLocked)
	if err != nil {
		return k, err
	}
	if group.Valid {
		k.GroupID = &group.Int64
	}
	k.IPWhitelist, k.IPBlacklist = stringList(allow), stringList(ban)
	return k, nil
}

// stringList decodes a JSON string array column; NULL or anything else is empty.
func stringList(raw []byte) []string {
	out := []string{}
	if len(raw) > 0 {
		_ = json.Unmarshal(raw, &out)
	}
	if out == nil {
		out = []string{}
	}
	return out
}

// ListKeysByTeam pages the live API keys of the members of one team (members of
// every status, soft-deleted members and teams excluded), newest key first.
func (s *Store) ListKeysByTeam(ctx context.Context, teamID int64, f KeyFilter, p Page, o ListOpts) ([]ScopedKey, int, error) {
	return s.listKeys(ctx, `m.team_id = $1`, teamID, f, p, o)
}

// ListKeysByScope is ListKeysByTeam over every team under scopePath (inclusive).
func (s *Store) ListKeysByScope(ctx context.Context, scopePath string, f KeyFilter, p Page, o ListOpts) ([]ScopedKey, int, error) {
	if err := validScope(scopePath); err != nil {
		return nil, 0, err
	}
	return s.listKeys(ctx, `t.path LIKE $1 || '%'`, scopePath, f, p, o)
}

// listKeys counts and pages in SQL with the same WHERE clause.
func (s *Store) listKeys(ctx context.Context, cond string, arg any, f KeyFilter, p Page, o ListOpts) ([]ScopedKey, int, error) {
	where := ` WHERE ` + cond + ` AND k.deleted_at IS NULL AND m.deleted_at IS NULL AND t.deleted_at IS NULL` + o.cond()
	args := []any{arg}
	add := func(expr string, v any) {
		args = append(args, v)
		where += ` AND ` + expr + itoa(len(args))
	}
	if f.Query != "" {
		add(`k.name ILIKE $`, "%"+escapeLike(f.Query)+"%")
		where += ` ESCAPE '\'`
	}
	if f.Status != "" {
		add(`k.status = $`, f.Status)
	}
	if f.MemberID > 0 {
		add(`m.id = $`, f.MemberID)
	}
	if f.GroupID > 0 {
		add(`k.group_id = $`, f.GroupID)
	}
	total, err := queryCount(ctx, s.ex(ctx), `SELECT COUNT(*)`+scopedKeyFrom+where, args...)
	if err != nil {
		return nil, 0, err
	}
	limit, offset := p.norm()
	args = append(args, limit, offset)
	rows, err := queryAll(ctx, s.ex(ctx), scanScopedKey,
		`SELECT `+scopedKeyCols+scopedKeyFrom+where+` ORDER BY k.id DESC LIMIT $`+itoa(len(args)-1)+` OFFSET $`+itoa(len(args)), args...)
	return rows, total, err
}

// LockKeyOff is an administrator switching an API key off: in ONE transaction it
// records the lock (idempotent; the first locker is kept) and writes status
// 'inactive' to the key if it was 'active' (any other status stays). locked says
// whether this call inserted the lock, changed whether it changed the status.
//
// Together with the trigger of migration gatex_0005 this keeps "a locked key is
// never active" true at every instant: a concurrent owner update either commits
// first, and is then overwritten here, or runs after this commit, and is then
// coerced by the trigger.
//
// The status is written here and not through the upstream repository because it
// must share the transaction of the lock; it is the same single-column write
// (status, updated_at) the repository's field mask produces. The caller
// invalidates the key's auth cache afterwards.
func (s *Store) LockKeyOff(ctx context.Context, keyID int64, byMemberID *int64, byNativeUserID int64) (locked, changed bool, err error) {
	var native *int64
	if byNativeUserID > 0 {
		native = &byNativeUserID
	}
	err = s.WithTx(ctx, func(ctx context.Context) error {
		res, err := s.ex(ctx).ExecContext(ctx, `INSERT INTO gatex_key_locks (api_key_id, locked_by_member_id, locked_by_native_user_id)
VALUES ($1, $2, $3) ON CONFLICT (api_key_id) DO NOTHING`, keyID, byMemberID, native)
		if err != nil {
			return mapErr(err)
		}
		n, _ := res.RowsAffected()
		locked = n > 0
		res, err = s.ex(ctx).ExecContext(ctx,
			`UPDATE api_keys SET status = 'inactive', updated_at = NOW() WHERE id = $1 AND status = 'active' AND deleted_at IS NULL`, keyID)
		if err != nil {
			return mapErr(err)
		}
		n, _ = res.RowsAffected()
		changed = n > 0
		return nil
	})
	return locked, changed, err
}

// UnlockKeyOn is an administrator switching an API key on: in ONE transaction it
// removes the lock (first, so the gatex_0005 trigger no longer sees it) and
// writes status 'active' to the key if its status is one of from. changed says
// whether the status changed.
func (s *Store) UnlockKeyOn(ctx context.Context, keyID int64, from ...string) (changed bool, err error) {
	err = s.WithTx(ctx, func(ctx context.Context) error {
		if _, err := s.ex(ctx).ExecContext(ctx, `DELETE FROM gatex_key_locks WHERE api_key_id = $1`, keyID); err != nil {
			return mapErr(err)
		}
		res, err := s.ex(ctx).ExecContext(ctx,
			`UPDATE api_keys SET status = 'active', updated_at = NOW() WHERE id = $1 AND status = ANY($2::text[]) AND deleted_at IS NULL`,
			keyID, pq.Array(from))
		if err != nil {
			return mapErr(err)
		}
		n, _ := res.RowsAffected()
		changed = n > 0
		return nil
	})
	return changed, err
}

// LockedKeys returns which of the given keys carry an administrative lock.
func (s *Store) LockedKeys(ctx context.Context, keyIDs []int64) (map[int64]bool, error) {
	out := make(map[int64]bool, len(keyIDs))
	if len(keyIDs) == 0 {
		return out, nil
	}
	ids, err := queryAll(ctx, s.ex(ctx), func(r scanner) (int64, error) {
		var id int64
		return id, r.Scan(&id)
	}, `SELECT api_key_id FROM gatex_key_locks WHERE api_key_id = ANY($1::bigint[])`, pq.Array(keyIDs))
	if err != nil {
		return nil, err
	}
	for _, id := range ids {
		out[id] = true
	}
	return out, nil
}

// NativeFunds is the money on an upstream users row: the spendable balance and
// the frozen balance (upstream's holds for in-flight batch work, which settle
// into or out of the balance later).
type NativeFunds struct {
	Balance float64
	Frozen  float64
}

// Zero reports whether the row holds nothing at all.
func (f NativeFunds) Zero() bool { return f.Balance == 0 && f.Frozen == 0 }

const nativeFundsQuery = `SELECT id, balance::double precision, COALESCE(frozen_balance, 0)::double precision
FROM users WHERE id = ANY($1::bigint[]) ORDER BY id`

func (s *Store) nativeFunds(ctx context.Context, query string, ids []int64) (map[int64]NativeFunds, error) {
	out := make(map[int64]NativeFunds, len(ids))
	if len(ids) == 0 {
		return out, nil
	}
	type row struct {
		id int64
		f  NativeFunds
	}
	rows, err := queryAll(ctx, s.ex(ctx), func(r scanner) (row, error) {
		var x row
		return x, r.Scan(&x.id, &x.f.Balance, &x.f.Frozen)
	}, query, pq.Array(ids))
	if err != nil {
		return nil, err
	}
	for _, x := range rows {
		out[x.id] = x.f
	}
	return out, nil
}

// NativeFundsByIDs returns balance and frozen balance of the given upstream
// users rows (soft-deleted rows included). Missing rows are absent from the map.
func (s *Store) NativeFundsByIDs(ctx context.Context, nativeUserIDs []int64) (map[int64]NativeFunds, error) {
	return s.nativeFunds(ctx, nativeFundsQuery, nativeUserIDs)
}

// LockNativeFunds is NativeFundsByIDs that takes the rows FOR UPDATE, in
// ascending id order (the order every balance movement uses), inside the
// transaction carried by ctx: until that transaction ends nobody else can change
// these balances, so an amount read here is the amount that can be moved.
func (s *Store) LockNativeFunds(ctx context.Context, nativeUserIDs ...int64) (map[int64]NativeFunds, error) {
	return s.nativeFunds(ctx, nativeFundsQuery+` FOR UPDATE`, nativeUserIDs)
}

// NativeLimits are the request limits stored on an upstream users row.
type NativeLimits struct {
	Concurrency int
	RPMLimit    int
}

// NativeLimitsByIDs returns the limits of the given upstream users rows in one
// query. Ids without a live row are absent from the map.
func (s *Store) NativeLimitsByIDs(ctx context.Context, nativeUserIDs []int64) (map[int64]NativeLimits, error) {
	return s.NativeLimitsOn(ctx, s.ex(ctx), nativeUserIDs)
}

// NativeLimitsOn is NativeLimitsByIDs on a given connection (a held row lock's
// own, so that the read needs no second pooled connection).
func (s *Store) NativeLimitsOn(ctx context.Context, ex Executor, nativeUserIDs []int64) (map[int64]NativeLimits, error) {
	out := make(map[int64]NativeLimits, len(nativeUserIDs))
	if len(nativeUserIDs) == 0 {
		return out, nil
	}
	type row struct {
		id int64
		l  NativeLimits
	}
	rows, err := queryAll(ctx, ex, func(r scanner) (row, error) {
		var x row
		return x, r.Scan(&x.id, &x.l.Concurrency, &x.l.RPMLimit)
	}, `SELECT id, COALESCE(concurrency, 0), COALESCE(rpm_limit, 0) FROM users WHERE id = ANY($1::bigint[]) AND deleted_at IS NULL`,
		pq.Array(nativeUserIDs))
	if err != nil {
		return nil, err
	}
	for _, x := range rows {
		out[x.id] = x.l
	}
	return out, nil
}

// NativeQuota is one live user_platform_quotas row as stored (limits nil =
// unlimited; usage and window starts are raw, the caller applies upstream's
// lazy window reset).
type NativeQuota struct {
	NativeUserID                                       int64
	Platform                                           string
	DailyLimit, WeeklyLimit, MonthlyLimit              *float64
	DailyUsage, WeeklyUsage, MonthlyUsage              float64
	DailyWindowStart, WeeklyWindowStart, MonthlyWindow *time.Time
}

// NativeQuotasByIDs returns the live platform quotas of the given upstream
// users rows in one query, ordered by user and platform.
func (s *Store) NativeQuotasByIDs(ctx context.Context, nativeUserIDs []int64) ([]NativeQuota, error) {
	return s.NativeQuotasOn(ctx, s.ex(ctx), nativeUserIDs)
}

// NativeQuotasOn is NativeQuotasByIDs on a given connection.
func (s *Store) NativeQuotasOn(ctx context.Context, ex Executor, nativeUserIDs []int64) ([]NativeQuota, error) {
	if len(nativeUserIDs) == 0 {
		return nil, nil
	}
	return queryAll(ctx, ex, func(r scanner) (NativeQuota, error) {
		var q NativeQuota
		var d, w, m sql.NullFloat64
		err := r.Scan(&q.NativeUserID, &q.Platform, &d, &w, &m, &q.DailyUsage, &q.WeeklyUsage, &q.MonthlyUsage,
			&q.DailyWindowStart, &q.WeeklyWindowStart, &q.MonthlyWindow)
		lim := func(v sql.NullFloat64) *float64 {
			if !v.Valid {
				return nil
			}
			return &v.Float64
		}
		q.DailyLimit, q.WeeklyLimit, q.MonthlyLimit = lim(d), lim(w), lim(m)
		return q, err
	}, `SELECT user_id, platform, daily_limit_usd::double precision, weekly_limit_usd::double precision, monthly_limit_usd::double precision,
       daily_usage_usd::double precision, weekly_usage_usd::double precision, monthly_usage_usd::double precision,
       daily_window_start, weekly_window_start, monthly_window_start
FROM user_platform_quotas WHERE user_id = ANY($1::bigint[]) AND deleted_at IS NULL ORDER BY user_id, platform`,
		pq.Array(nativeUserIDs))
}
