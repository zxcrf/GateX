package usage

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"sort"
	"strconv"
	"time"

	"github.com/lib/pq"

	"github.com/Wei-Shaw/sub2api/internal/gatex/domain"
	"github.com/Wei-Shaw/sub2api/internal/gatex/store"
	"github.com/Wei-Shaw/sub2api/internal/service"
)

// A team's failed requests (调用明细 → 团队 → 错误请求): the ops_error_logs rows
// whose upstream user is one of the member rows a team's usage records cover
// (scopeIDs: the team, or its subtree, without upstream-admin rows for
// non-platform callers). Only requests that authenticated with an API key carry
// a user, so a failure without an owner (an invalid key, say) is in no team.
//
// The row set is the one a member sees of their own failures (upstream's
// OpsService.ListUserErrorRequests): every status the client got >= 400 (and
// cyber_policy blocks, which a stream answers with 200), business limits
// included, count_tokens requests excluded.
//
// The fields are a whitelist decided for team administrators (issue #3): time,
// member, API key, model, status, error category, message, request id, stream
// and client IP. Nothing about the serving account, the upstream's own status or
// error text, or the platform's internal attribution (error_owner, error_source)
// is selected at all.

// MaxTeamErrorOffset bounds how deep a team error listing pages: each chunk of
// ids reads its first offset + page size rows, merged in Go.
const MaxTeamErrorOffset = 10000

// ErrPageTooDeep: the page starts after MaxTeamErrorOffset rows; narrowing the
// range or the filters helps.
var ErrPageTooDeep = errors.New("gatex usage: the page is too deep")

// TeamErrorFilter narrows a team error listing; zero values match everything.
type TeamErrorFilter struct {
	MemberID int64
	APIKeyID int64
	// Model is the requested model (else the recorded one), exact.
	Model string
	// StatusCode is the status the client got, exact.
	StatusCode int
	// RequestID is the request's client request id (X-Client-Request-ID), exact.
	RequestID string
}

// TeamErrorQuery selects a page of a team's failed requests, newest first.
type TeamErrorQuery struct {
	Subtree    bool
	Start, End time.Time // [Start, End), required
	Filter     TeamErrorFilter
	// Page counts from 1.
	Page     int
	PageSize int
}

// TeamError is one failed request as a team administrator may see it.
type TeamError struct {
	ID        int64     `json:"id"`
	CreatedAt time.Time `json:"created_at"`
	// RequestID is the client request id (X-Client-Request-ID), the id the
	// stored request body is filed under; "" when none was recorded.
	RequestID  string `json:"request_id"`
	Model      string `json:"model"`
	APIKeyID   int64  `json:"api_key_id"`
	APIKeyName string `json:"api_key_name"`
	// StatusCode is the HTTP status the client got.
	StatusCode int `json:"status_code"`
	// Category is the member-facing coarse class of the error
	// (service.MapUserErrorCategory): auth, rate_limit, quota, upstream, ...
	Category string `json:"category"`
	// Message is the gateway's error message to the client.
	Message  string  `json:"message"`
	Stream   bool    `json:"stream"`
	ClientIP *string `json:"client_ip"`

	// The membership the row belongs to; MemberID is 0 only if the member row
	// vanished between the two reads.
	MemberID          int64  `json:"member_id"`
	MemberEmail       string `json:"member_email"`
	MemberDisplayName string `json:"member_display_name"`
	MemberStatus      string `json:"member_status"`
	TeamID            int64  `json:"team_id"`
	TeamCode          string `json:"team_code"`
	TeamName          string `json:"team_name"`

	nativeUserID int64
}

// TeamErrorPage is one page of a team error listing.
type TeamErrorPage struct {
	Items    []TeamError `json:"items"`
	Total    int64       `json:"total"`
	Page     int         `json:"page"`
	PageSize int         `json:"page_size"`
	// ErrorLog says whether the ops error log holds the whole range: it is
	// written only while ops monitoring is on (ErrorsReasonOpsDisabled), and its
	// cleanup removes old rows (ErrorsReasonBeforeRetention).
	ErrorLog ErrorsInfo `json:"error_log"`
}

// teamErrorCols is the whitelist. Nothing else of ops_error_logs is ever selected.
const teamErrorCols = `e.id, e.user_id, COALESCE(e.api_key_id, 0), COALESCE(e.client_request_id, ''), e.created_at,
COALESCE(NULLIF(BTRIM(e.requested_model), ''), e.model, ''), COALESCE(e.status_code, 0),
COALESCE(e.error_phase, ''), COALESCE(e.error_type, ''), COALESCE(e.error_message, ''), COALESCE(e.stream, FALSE),
host(e.client_ip)`

// teamErrorSource is what a page's inner query carries to teamErrorCols: the
// columns it reads and nothing else (not the stored request, the error body or
// any upstream detail).
const teamErrorSource = `e.id, e.user_id, e.api_key_id, e.client_request_id, e.created_at, e.requested_model, e.model,
e.status_code, e.error_phase, e.error_type, e.error_message, e.stream, e.client_ip`

// teamErrorRows is the row set a member sees of their own failures (see the
// file comment), as SQL over ops_error_logs e.
const teamErrorRows = ` AND (COALESCE(e.status_code, 0) >= 400 OR e.error_type = 'cyber_policy') AND NOT COALESCE(e.is_count_tokens, FALSE)`

// where builds the row predicate of a listing; args[0] is reserved for the id list.
func (f TeamErrorFilter) where(start, end time.Time) (string, []any) {
	args := []any{nil, start, end}
	cond := ` AND e.created_at >= $2 AND e.created_at < $3` + teamErrorRows
	add := func(expr string, v any) {
		args = append(args, v)
		cond += ` AND ` + expr + ` = $` + strconv.Itoa(len(args))
	}
	if f.APIKeyID > 0 {
		add(`e.api_key_id`, f.APIKeyID)
	}
	if f.Model != "" {
		add(`COALESCE(NULLIF(BTRIM(e.requested_model), ''), e.model)`, f.Model)
	}
	if f.StatusCode > 0 {
		add(`e.status_code`, int64(f.StatusCode))
	}
	if f.RequestID != "" {
		add(`e.client_request_id`, f.RequestID)
	}
	return cond, args
}

// scanTeamError scans teamErrorCols, the key name and then `extra`.
func scanTeamError(rows *sql.Rows, r *TeamError, extra ...any) error {
	var phase, typ string
	var ip sql.NullString
	dst := append([]any{&r.ID, &r.nativeUserID, &r.APIKeyID, &r.RequestID, &r.CreatedAt,
		&r.Model, &r.StatusCode, &phase, &typ, &r.Message, &r.Stream, &ip, &r.APIKeyName}, extra...)
	if err := rows.Scan(dst...); err != nil {
		return err
	}
	r.Category = service.MapUserErrorCategory(phase, typ)
	if ip.Valid {
		r.ClientIP = &ip.String
	}
	r.CreatedAt = r.CreatedAt.UTC()
	return nil
}

func queryTeamErrors(ctx context.Context, tx *sql.Tx, extra func(r *TeamError) []any, query string, args ...any) ([]TeamError, error) {
	rows, err := tx.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var out []TeamError
	for rows.Next() {
		var r TeamError
		var more []any
		if extra != nil {
			more = extra(&r)
		}
		if err := scanTeamError(rows, &r, more...); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// TeamErrors lists the failed requests of teamID's members (and its
// descendants' with q.Subtree) in [q.Start, q.End), newest first. The team must
// lie inside actorScopePath, otherwise domain.ErrNotFound. A member filter that
// names a member outside the selected team(s) simply matches nothing.
func (s *Service) TeamErrors(ctx context.Context, actorScopePath string, platform bool, teamID int64, q TeamErrorQuery) (*TeamErrorPage, error) {
	if err := checkRange(q.Start, q.End); err != nil {
		return nil, err
	}
	size := q.PageSize
	if size <= 0 {
		size = DefaultRecordPageSize
	}
	if size > MaxRecordPageSize {
		size = MaxRecordPageSize
	}
	pageNo := max(q.Page, 1)
	offset := (pageNo - 1) * size
	if offset > MaxTeamErrorOffset {
		return nil, ErrPageTooDeep
	}
	ids, err := s.scopeIDs(ctx, actorScopePath, platform, teamID, q.Subtree)
	if err != nil {
		return nil, err
	}
	if q.Filter.MemberID > 0 {
		if ids, err = s.onlyMember(ctx, ids, q.Filter.MemberID); err != nil {
			return nil, err
		}
	}
	page := &TeamErrorPage{Items: []TeamError{}, Page: pageNo, PageSize: size}

	cond, args := q.Filter.where(q.Start, q.End)
	// Every chunk's first offset + size rows (idx_ops_error_logs_user_time), merged and cut in Go.
	pageArgs := append(append([]any{}, args...), offset+size)
	query := `SELECT ` + teamErrorCols + `, COALESCE(k.name, '')
FROM (SELECT ` + teamErrorSource + ` FROM ops_error_logs e WHERE e.user_id = ANY($1::bigint[])` + cond + `
  ORDER BY e.created_at DESC, e.id DESC LIMIT $` + strconv.Itoa(len(pageArgs)) + `) e
LEFT JOIN api_keys k ON k.id = e.api_key_id
ORDER BY e.created_at DESC, e.id DESC`
	countArgs := append([]any{}, args...)
	count := `SELECT COUNT(*) FROM ops_error_logs e WHERE e.user_id = ANY($1::bigint[])` + cond

	var rows []TeamError
	err = s.readTx(ctx, queryTimeout, func(ctx context.Context, tx *sql.Tx) error {
		rows, page.Total = rows[:0], 0
		for i := 0; i < len(ids); i += ChunkSize {
			chunk := pq.Array(ids[i:min(i+ChunkSize, len(ids))])
			pageArgs[0], countArgs[0] = chunk, chunk
			got, err := queryTeamErrors(ctx, tx, nil, query, pageArgs...)
			if err != nil {
				return err
			}
			rows = append(rows, got...)
			var n int64
			if err := tx.QueryRowContext(ctx, count, countArgs...).Scan(&n); err != nil {
				return err
			}
			page.Total += n
		}
		var err error
		page.ErrorLog, err = s.errorsInfo(ctx, tx, q.Start)
		return err
	})
	if err != nil {
		return nil, fmt.Errorf("gatex usage: team errors: %w", err)
	}
	sort.Slice(rows, func(i, j int) bool {
		if !rows[i].CreatedAt.Equal(rows[j].CreatedAt) {
			return rows[i].CreatedAt.After(rows[j].CreatedAt)
		}
		return rows[i].ID > rows[j].ID
	})
	if offset >= len(rows) {
		rows = nil
	} else {
		rows = rows[offset:min(offset+size, len(rows))]
	}
	if err := s.attachTeamErrorMembers(ctx, rows); err != nil {
		return nil, err
	}
	page.Items = append(page.Items, rows...)
	return page, nil
}

// attachTeamErrorMembers fills the membership fields of the rows (one query
// per page), as attachMemberPtrs does for usage records.
func (s *Service) attachTeamErrorMembers(ctx context.Context, rows []TeamError) error {
	seen := map[int64]struct{}{}
	var ids []int64
	for _, r := range rows {
		if _, ok := seen[r.nativeUserID]; !ok {
			seen[r.nativeUserID] = struct{}{}
			ids = append(ids, r.nativeUserID)
		}
	}
	if len(ids) == 0 {
		return nil
	}
	ms, err := s.st.ListMembersByNativeUserIDsRaw(ctx, ids, store.ListOpts{})
	if err != nil {
		return err
	}
	by := make(map[int64]*domain.MemberDetail, len(ms))
	for i := range ms {
		by[ms[i].NativeUserID] = &ms[i]
	}
	for i := range rows {
		if m := by[rows[i].nativeUserID]; m != nil {
			r := &rows[i]
			r.MemberID, r.MemberEmail, r.MemberDisplayName, r.MemberStatus = m.ID, m.User.Email, m.User.DisplayName, m.Status
			r.TeamID, r.TeamCode, r.TeamName = m.Team.ID, m.Team.Code, m.Team.Name
		}
	}
	return nil
}

// teamErrorScopeQuery reads one failed request together with its membership in
// ONE statement whose joins ARE the authorisation, like recordScopeQuery: the
// row's upstream user must be a member row (soft-deleted ones included, like
// the listing) of a team under the actor's scope path ($2) and, unless the
// caller is the platform ($3), not an upstream-admin row. The row must also be
// one the listing shows. A missing row and a row outside the scope are the same
// empty result of the same statement.
const teamErrorScopeQuery = `SELECT ` + teamErrorCols + `, COALESCE(k.name, ''),
       m.id, m.status, u.email, u.display_name, t.id, t.code, t.name
FROM ops_error_logs e
JOIN gatex_members m ON m.native_user_id = e.user_id
JOIN gatex_teams t ON t.id = m.team_id
JOIN gatex_users u ON u.id = m.gatex_user_id
LEFT JOIN api_keys k ON k.id = e.api_key_id
WHERE e.id = $1` + teamErrorRows + `
  AND t.path LIKE $2 || '%'
  AND ($3 OR NOT EXISTS (SELECT 1 FROM users ua WHERE ua.id = m.native_user_id AND ua.role = 'admin'))
LIMIT 1`

// TeamError returns one failed request. It is found only when its upstream
// user is a member row of a team inside actorScopePath (and, for non-platform
// callers, not an upstream-admin row); everything else is domain.ErrNotFound,
// exactly like a row that does not exist.
func (s *Service) TeamError(ctx context.Context, actorScopePath string, platform bool, id int64) (*TeamError, error) {
	if domain.ValidatePath(actorScopePath) != nil {
		return nil, domain.ErrNotFound
	}
	var rows []TeamError
	err := s.readTx(ctx, queryTimeout, func(ctx context.Context, tx *sql.Tx) (err error) {
		rows, err = queryTeamErrors(ctx, tx, func(r *TeamError) []any {
			return []any{&r.MemberID, &r.MemberStatus, &r.MemberEmail, &r.MemberDisplayName, &r.TeamID, &r.TeamCode, &r.TeamName}
		}, teamErrorScopeQuery, id, actorScopePath, platform)
		return err
	})
	if err != nil {
		return nil, fmt.Errorf("gatex usage: team error: %w", err)
	}
	if len(rows) == 0 {
		return nil, domain.ErrNotFound
	}
	return &rows[0], nil
}
