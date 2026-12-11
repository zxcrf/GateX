package usage

import (
	"context"
	"database/sql"
	"encoding/base64"
	"errors"
	"fmt"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/lib/pq"

	"github.com/Wei-Shaw/sub2api/internal/gatex/domain"
	"github.com/Wei-Shaw/sub2api/internal/gatex/store"
	"github.com/Wei-Shaw/sub2api/internal/service"
)

// Usage records are single usage_logs rows of the member rows of a team (or its
// subtree), read only. The row set is the one TeamUsage totals: every member row
// of the team(s), disabled, removed and soft-deleted ones included, without the
// upstream-admin rows for non-platform callers.
//
// The fields are the user-level whitelist of upstream's own usage DTO
// (handler/dto UsageLog, usageLogFromServiceUser): the model is the REQUESTED
// model, and nothing about the serving account, the mapped upstream model or the
// account-side cost is selected at all.
//
// Paging is keyset on (created_at, id): a page costs the same wherever it is,
// and rows inserted while paging never shift or repeat a row. Each chunk of
// ChunkSize ids is one query for the chunk's first rows; the chunks are merged
// and cut in Go (see pageQuery for the two query forms).

const (
	// DefaultRecordPageSize and MaxRecordPageSize bound RecordQuery.PageSize.
	DefaultRecordPageSize = 20
	MaxRecordPageSize     = 100
	// MaxHourlyRange is the longest range served with hourly buckets.
	MaxHourlyRange = 7 * 24 * time.Hour
	// MaxMinuteRange is the longest range served with minute buckets (1440 of them).
	MaxMinuteRange = 24 * time.Hour
	// MaxSessionRange is the longest range of a record query that names a
	// session (RecordFilter.SessionID) instead of MaxRange: the session index
	// (migration gatex_0033) bounds its cost however long the range, and the
	// session view reads a conversation from its first turn.
	MaxSessionRange = 370 * 24 * time.Hour
)

// Every usage read of this file and of trend.go runs through readTx. They are
// variables only so tests can shrink them.
var (
	// queryTimeout bounds a record page, a trend or a model split (all chunks).
	queryTimeout = 5 * time.Second
	// countTimeout bounds the optional total count (all chunks).
	countTimeout = 2 * time.Second
)

var (
	// ErrQueryTimeout: a usage query did not finish in time; narrowing the range
	// or the filters helps.
	ErrQueryTimeout = errors.New("gatex usage: query took too long")
	// ErrInvalidCursor: the cursor is malformed or belongs to the other sort order.
	ErrInvalidCursor = errors.New("gatex usage: invalid cursor")
	// ErrHourlyRangeTooLarge: hourly buckets were asked for more than MaxHourlyRange.
	ErrHourlyRangeTooLarge = errors.New("gatex usage: hourly buckets are limited to 7 days")
	// ErrMinuteRangeTooLarge: minute buckets were asked for more than MaxMinuteRange.
	ErrMinuteRangeTooLarge = errors.New("gatex usage: minute buckets are limited to 24 hours")
	// ErrSessionRangeTooLarge: a record query naming a session spans more than
	// MaxSessionRange.
	ErrSessionRangeTooLarge = errors.New("gatex usage: a session query is limited to 370 days")
)

// RecordFilter narrows a record listing; zero values match everything.
type RecordFilter struct {
	MemberID int64
	APIKeyID int64
	GroupID  int64
	// Model: the requested model, exact; a standard code also matches the
	// calls served as it on the public group (its aliases; modelFilterExpr).
	Model string
	// RequestID matches exactly, as given or with requestIDPrefix in front.
	RequestID string
	// ResponseID matches a case-insensitive part of the recorded response id
	// (gatex_response_ids).
	ResponseID string
	// SessionID matches usage_logs.session_id exactly: the conversation
	// identifier the client sent (service.ExtractClientSessionID). A query
	// that names one may span MaxSessionRange.
	SessionID   string
	Stream      *bool
	BillingType *int8
}

// RecordQuery selects a page of usage records.
type RecordQuery struct {
	Subtree    bool
	Start, End time.Time // [Start, End), required
	Filter     RecordFilter
	Asc        bool   // oldest first; default newest first
	Cursor     string // RecordPage.NextCursor of the previous page
	PageSize   int
	// WithTotal also counts the matching rows (bounded by countTimeout).
	WithTotal bool
}

// Record is one usage_logs row as a team admin may see it.
type Record struct {
	ID              int64     `json:"id"`
	RequestID       string    `json:"request_id"`
	CreatedAt       time.Time `json:"created_at"`
	Model           string    `json:"model"`
	ServiceTier     *string   `json:"service_tier"`
	InboundEndpoint *string   `json:"inbound_endpoint"`
	GroupID         *int64    `json:"group_id"`
	GroupName       string    `json:"group_name"`
	APIKeyID        int64     `json:"api_key_id"`
	APIKeyName      string    `json:"api_key_name"`

	InputTokens         int64 `json:"input_tokens"`
	OutputTokens        int64 `json:"output_tokens"`
	CacheCreationTokens int64 `json:"cache_creation_tokens"`
	CacheReadTokens     int64 `json:"cache_read_tokens"`
	TotalTokens         int64 `json:"total_tokens"`

	InputCost         float64 `json:"input_cost"`
	OutputCost        float64 `json:"output_cost"`
	CacheCreationCost float64 `json:"cache_creation_cost"`
	CacheReadCost     float64 `json:"cache_read_cost"`
	// The image parts, split out of input and output by upstream's billing
	// (migrations 089, 179): total_cost is input + image_input + output +
	// image_output + cache_creation + cache_read. The tokens are not in
	// total_tokens, as in upstream's UsageLog.TotalTokens.
	ImageInputTokens  int64   `json:"image_input_tokens"`
	ImageInputCost    float64 `json:"image_input_cost"`
	ImageOutputTokens int64   `json:"image_output_tokens"`
	ImageOutputCost   float64 `json:"image_output_cost"`
	TotalCost         float64 `json:"total_cost"`
	ActualCost        float64 `json:"actual_cost"`
	RateMultiplier    float64 `json:"rate_multiplier"`

	BillingType  int8    `json:"billing_type"`
	BillingMode  *string `json:"billing_mode"`
	RequestType  string  `json:"request_type"`
	Stream       bool    `json:"stream"`
	OpenAIWSMode bool    `json:"openai_ws_mode"`
	DurationMs   *int64  `json:"duration_ms"`
	FirstTokenMs *int64  `json:"first_token_ms"`
	IPAddress    *string `json:"ip_address"`
	UserAgent    *string `json:"user_agent"`

	// ResponseID is the id the answer written to the client carried
	// (chatcmpl-…, msg_…, resp_…) and StatusCode the HTTP status it was
	// answered with, as the request log's gateway tap saw them
	// (gatex_response_ids). Both are nil when the call was not observed (the
	// request log was off, a WebSocket call, a usage row of another id form);
	// ResponseID alone is nil when the answer carried none.
	ResponseID *string `json:"response_id"`
	StatusCode *int    `json:"status_code"`

	// SessionID is the conversation identifier the client sent with the call
	// (a session or client id header, usage_logs.session_id); nil when it sent
	// none. The calls of one session are the turns of one conversation.
	SessionID *string `json:"session_id"`

	// The membership the row belongs to. MemberID is 0 only if the member row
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

// RecordPage is one page of a record listing.
type RecordPage struct {
	Items []Record `json:"items"`
	// NextCursor continues the listing; empty on the last page.
	NextCursor string `json:"next_cursor"`
	HasMore    bool   `json:"has_more"`
	PageSize   int    `json:"page_size"`
	// Total is set only with WithTotal, and stays nil when the count did not
	// finish within countTimeout (TotalTimedOut).
	Total         *int64 `json:"total,omitempty"`
	TotalTimedOut bool   `json:"total_timed_out,omitempty"`
}

// modelExpr is the model a user sees: the requested one (older rows only have model).
// It is upstream's effective requested model (usage_log_repo: the trimmed requested_model, else model), written
// exactly as the expression of migration 226's index idx_usage_logs_effective_requested_model_created, so a
// model filter can use that index.
const modelExpr = `COALESCE(NULLIF(BTRIM(ul.requested_model), ''), ul.model)`

// modelFilterExpr matches a model filter ($n): the requested name (modelExpr),
// or a call on a GateX public group (the public group or a subscription
// plan's, gatex_0031) served as that model. On the public groups
// usage_logs.model is the standard model an alias (映射) rewrote the call to,
// so a standard code also finds the calls made through its aliases, by the
// model each call was actually served as (an alias later moved or deleted
// keeps its old calls with the old model). Other groups keep matching the
// requested name only: their stored model is the channel-mapped one, which
// the record views never show (a filter on it would be an oracle).
// idx_usage_logs_model_created_at serves the second branch.
func modelFilterExpr(n string) string {
	return `(` + modelExpr + ` = $` + n + ` OR (ul.model = $` + n + ` AND ul.group_id IN (SELECT pg.group_id FROM gatex_public_gateway pg WHERE pg.id = 1
  UNION ALL SELECT sp.group_id FROM gatex_subscription_plans sp WHERE sp.group_id IS NOT NULL)))`

}

// streamExpr is upstream's effective stream flag (service.UsageLog
// EffectiveRequestType + ApplyLegacyRequestFields) for filtering.
const streamExpr = `(CASE WHEN ul.request_type = 1 THEN FALSE WHEN ul.request_type IN (2, 3) THEN TRUE
WHEN ul.request_type IN (4, 5) THEN ul.stream ELSE (ul.stream OR ul.openai_ws_mode) END)`

// recordCols is the whitelist. Nothing else of usage_logs is ever selected.
const recordCols = `ul.id, ul.user_id, ul.api_key_id, COALESCE(ul.request_id, ''), ul.created_at, ` + modelExpr + `,
ul.service_tier, ul.inbound_endpoint, ul.group_id,
COALESCE(ul.input_tokens, 0), COALESCE(ul.output_tokens, 0), COALESCE(ul.cache_creation_tokens, 0), COALESCE(ul.cache_read_tokens, 0),
COALESCE(ul.input_cost, 0), COALESCE(ul.output_cost, 0), COALESCE(ul.cache_creation_cost, 0), COALESCE(ul.cache_read_cost, 0),
COALESCE(ul.image_input_tokens, 0), COALESCE(ul.image_input_cost, 0), COALESCE(ul.image_output_tokens, 0), COALESCE(ul.image_output_cost, 0),
COALESCE(ul.total_cost, 0), COALESCE(ul.actual_cost, 0), COALESCE(ul.rate_multiplier, 1),
COALESCE(ul.billing_type, 0), ul.billing_mode, COALESCE(ul.request_type, 0), COALESCE(ul.stream, FALSE), COALESCE(ul.openai_ws_mode, FALSE),
ul.duration_ms, ul.first_token_ms, ul.ip_address, ul.user_agent, ul.session_id`

// recordJoins: the key and group names, and the response the call got (one
// primary-key lookup per row; the api_key_id must agree as well).
const recordJoins = `
LEFT JOIN api_keys k ON k.id = r.api_key_id
LEFT JOIN groups g ON g.id = r.group_id
LEFT JOIN gatex_response_ids x ON x.request_id = r.request_id AND x.api_key_id = r.api_key_id`

// recordNames are the columns of recordJoins, selected after r.*.
const recordNames = `COALESCE(k.name, ''), COALESCE(g.name, ''), x.response_id, x.status_code`

// scanRecord scans recordCols, recordNames and then `extra`.
func scanRecord(rows *sql.Rows, r *Record, extra ...any) error {
	return scanRecordView(rows, r, nil, extra...)
}

// scanRecordView scans recordCols, then `mid` (the view's own columns of r.*,
// see recordView), recordNames and then `extra`.
func scanRecordView(rows *sql.Rows, r *Record, mid []any, extra ...any) error {
	var (
		tier, endpoint, mode, ip, ua     sql.NullString
		session                          sql.NullString
		group, dur, first                sql.NullInt64
		reqType                          int16
		stream, ws                       bool
		billing                          int64
		keyName, groupName               string
		respID                           sql.NullString
		status                           sql.NullInt64
		in, out, cacheCreate, cacheReads int64
	)
	dst := append([]any{&r.ID, &r.nativeUserID, &r.APIKeyID, &r.RequestID, &r.CreatedAt, &r.Model,
		&tier, &endpoint, &group, &in, &out, &cacheCreate, &cacheReads,
		&r.InputCost, &r.OutputCost, &r.CacheCreationCost, &r.CacheReadCost,
		&r.ImageInputTokens, &r.ImageInputCost, &r.ImageOutputTokens, &r.ImageOutputCost,
		&r.TotalCost, &r.ActualCost, &r.RateMultiplier,
		&billing, &mode, &reqType, &stream, &ws, &dur, &first, &ip, &ua, &session}, mid...)
	dst = append(append(dst, &keyName, &groupName, &respID, &status), extra...)
	if err := rows.Scan(dst...); err != nil {
		return err
	}
	str := func(v sql.NullString) *string {
		if !v.Valid {
			return nil
		}
		return &v.String
	}
	num := func(v sql.NullInt64) *int64 {
		if !v.Valid {
			return nil
		}
		return &v.Int64
	}
	r.ServiceTier, r.InboundEndpoint, r.BillingMode, r.IPAddress, r.UserAgent = str(tier), str(endpoint), str(mode), str(ip), str(ua)
	r.SessionID = str(session)
	r.GroupID, r.DurationMs, r.FirstTokenMs = num(group), num(dur), num(first)
	r.APIKeyName, r.GroupName = keyName, groupName
	r.ResponseID = str(respID)
	if status.Valid {
		code := int(status.Int64)
		r.StatusCode = &code
	}
	r.InputTokens, r.OutputTokens, r.CacheCreationTokens, r.CacheReadTokens = in, out, cacheCreate, cacheReads
	r.TotalTokens = in + out + cacheCreate + cacheReads
	r.BillingType = int8(billing)
	// The same derivation as upstream's user DTO.
	ul := service.UsageLog{RequestType: service.RequestTypeFromInt16(reqType), Stream: stream, OpenAIWSMode: ws}
	rt := ul.EffectiveRequestType()
	r.RequestType = rt.String()
	r.Stream, r.OpenAIWSMode = service.ApplyLegacyRequestFields(rt, stream, ws)
	r.CreatedAt = r.CreatedAt.UTC()
	return nil
}

// cursor is the position after a row: its created_at (microseconds, the
// precision of the column) and id, bound to the sort order it was issued for.
type cursor struct {
	asc bool
	at  time.Time
	id  int64
}

func (c cursor) String() string {
	dir := "d"
	if c.asc {
		dir = "a"
	}
	return base64.RawURLEncoding.EncodeToString([]byte(dir + strconv.FormatInt(c.at.UnixMicro(), 10) + "." + strconv.FormatInt(c.id, 10)))
}

func parseCursor(raw string, asc bool) (*cursor, error) {
	if raw == "" {
		return nil, nil
	}
	if len(raw) > 128 {
		return nil, ErrInvalidCursor
	}
	b, err := base64.RawURLEncoding.DecodeString(raw)
	if err != nil || len(b) < 4 {
		return nil, ErrInvalidCursor
	}
	want := byte('d')
	if asc {
		want = 'a'
	}
	if b[0] != want {
		return nil, ErrInvalidCursor
	}
	micro, id, ok := strings.Cut(string(b[1:]), ".")
	if !ok {
		return nil, ErrInvalidCursor
	}
	us, err1 := strconv.ParseInt(micro, 10, 64)
	n, err2 := strconv.ParseInt(id, 10, 64)
	if err1 != nil || err2 != nil || n <= 0 {
		return nil, ErrInvalidCursor
	}
	return &cursor{asc: asc, at: time.UnixMicro(us).UTC(), id: n}, nil
}

func checkRange(start, end time.Time) error {
	return checkRangeOf(start, end, MaxRange)
}

// checkRecordRange is checkRange for a record query: one that names a session
// may span MaxSessionRange.
func checkRecordRange(start, end time.Time, sessionID string) error {
	if sessionID == "" {
		return checkRange(start, end)
	}
	err := checkRangeOf(start, end, MaxSessionRange)
	if errors.Is(err, ErrRangeTooLarge) {
		return ErrSessionRangeTooLarge
	}
	return err
}

func checkRangeOf(start, end time.Time, longest time.Duration) error {
	if start.IsZero() || end.IsZero() || !end.After(start) {
		return ErrInvalidRange
	}
	if end.Sub(start) > longest {
		return ErrRangeTooLarge
	}
	return nil
}

// scopeIDs resolves the team inside the actor's scope and the upstream ids of
// its member rows: exactly the id set TeamUsage totals.
func (s *Service) scopeIDs(ctx context.Context, actorScopePath string, platform bool, teamID int64, subtree bool) ([]int64, error) {
	team, err := s.st.GetTeamByIDRaw(ctx, teamID)
	if err != nil {
		return nil, err
	}
	if !domain.InScope(actorScopePath, team.Path) {
		return nil, domain.ErrNotFound
	}
	opts := store.ListOpts{ExcludeUpstreamAdmins: !platform}
	if subtree {
		return s.st.ListNativeUserIDsByScopeOpts(ctx, team.Path, opts)
	}
	return s.st.ListNativeUserIDsByTeamOpts(ctx, team.ID, opts)
}

// where builds the row predicate shared by the page and the count; args[0] is
// reserved for the id (list). Only fixed fragments are spliced.
func (f RecordFilter) where(start, end time.Time) (string, []any) {
	args := []any{nil, start, end}
	cond := ` AND ul.created_at >= $2 AND ul.created_at < $3`
	add := func(expr string, v any) {
		args = append(args, v)
		cond += ` AND ` + expr + ` = $` + strconv.Itoa(len(args))
	}
	if f.APIKeyID > 0 {
		add(`ul.api_key_id`, f.APIKeyID)
	}
	if f.GroupID > 0 {
		add(`ul.group_id`, f.GroupID)
	}
	if f.Model != "" {
		args = append(args, f.Model)
		cond += ` AND ` + modelFilterExpr(strconv.Itoa(len(args)))
	}
	if f.RequestID != "" {
		// A plainly forwarded request is stored as "client:" + the client's
		// request id, and the lists show and copy the bare id: either form
		// finds the row (both probe idx_usage_logs_request_id_api_key_unique).
		args = append(args, f.RequestID, requestIDPrefix+f.RequestID)
		cond += ` AND ul.request_id IN ($` + strconv.Itoa(len(args)-1) + `, $` + strconv.Itoa(len(args)) + `)`
	}
	if f.ResponseID != "" {
		// Uncorrelated: the matching responses are found once (the trigram
		// index of gatex_0016, bounded to the range with a day of slack: the
		// tap's completion time and the usage row's created_at are taken a
		// moment apart), then joined to the rows by request_id.
		args = append(args, "%"+likeEscape(f.ResponseID)+"%")
		cond += ` AND (ul.request_id, ul.api_key_id) IN (SELECT x.request_id, x.api_key_id FROM gatex_response_ids x
  WHERE x.response_id ILIKE $` + strconv.Itoa(len(args)) + ` AND x.created_at >= $2::timestamptz - INTERVAL '1 day' AND x.created_at < $3::timestamptz + INTERVAL '1 day')`
	}
	if f.SessionID != "" {
		// idx_gatex_usage_logs_session_at (gatex_0033).
		add(`ul.session_id`, f.SessionID)
	}
	if f.Stream != nil {
		add(streamExpr, *f.Stream)
	}
	if f.BillingType != nil {
		add(`ul.billing_type`, int64(*f.BillingType))
	}
	return cond, args
}

// requestIDPrefix is what upstream puts in front of the client's request id for
// a plainly forwarded request (usage_logs.request_id "client:<id>").
const requestIDPrefix = "client:"

// likeEscape makes v match itself literally inside a LIKE pattern (the
// default escape character is the backslash).
func likeEscape(v string) string {
	return strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`).Replace(v)
}

// recordAlias names the columns of recordCols, in order.
const recordAlias = `r(id, user_id, api_key_id, request_id, created_at, model, service_tier, inbound_endpoint, group_id,
    input_tokens, output_tokens, cache_creation_tokens, cache_read_tokens,
    input_cost, output_cost, cache_creation_cost, cache_read_cost,
    image_input_tokens, image_input_cost, image_output_tokens, image_output_cost,
    total_cost, actual_cost, rate_multiplier,
    billing_type, billing_mode, request_type, stream, openai_ws_mode, duration_ms, first_token_ms, ip_address, user_agent, session_id)`

// lateralMaxIDs is the largest id list read with the per-id form of pageQuery.
// Measured (TestMeasureRecordPages, 2M rows): the per-id form costs ids x page
// size rows whatever the table holds, which is right for a few ids that own a
// small share of the table and wasteful for hundreds; the single-scan form lets
// the planner walk created_at backwards, which is fast exactly when the ids own
// a large share. It is a variable only so tests can run both forms.
var lateralMaxIDs = 50

// perIDForm reports whether a page over n ids uses the per-id form. Never with
// a response id filter: inside the per-id form its trigram search would run
// once per id (TestMeasureResponseIDFilter, 20 ids: a whole id 430 ms against
// 28 ms, 8 characters 40 ms against 8 ms), while the single scan finds the few
// matching responses once and joins them to the rows by request_id. Never with
// a session filter either: one scan of the session index finds the session's
// few rows, where the per-id form would walk each id's rows of the range.
func perIDForm(n int, f RecordFilter) bool {
	return n <= lateralMaxIDs && f.ResponseID == "" && f.SessionID == ""
}

// recordView is what a page selects: the team view is recordCols and nothing
// else; the platform view (platform_records.go) adds the serving account and
// the upstream model inside r.* and the account and upstream user names after
// the key and group names.
type recordView struct {
	cols, alias, joins, tail string
}

var teamView = recordView{cols: recordCols, alias: recordAlias, joins: recordJoins}

// The three access paths of a page (see pageQuery).
type pageForm int

const (
	formAny     pageForm = iota // one scan over user_id = ANY($1)
	formLateral                 // per id, merged
	formAll                     // no id list: every user ($1 is NULL)
)

// pageQuery builds the query of one chunk of ids ($1): the first `limit`
// matching rows after the cursor. cond and args come from RecordFilter.where.
//
// lateral: for every id its own first `limit` rows (an ordered range of
// idx_usage_logs_user_created), merged and cut again. Otherwise one scan over
// user_id = ANY($1) whose access path is the planner's choice.
func pageQuery(cond string, args []any, cur *cursor, asc bool, limit int, lateral bool) (string, []any) {
	form := formAny
	if lateral {
		form = formLateral
	}
	return viewPageQuery(teamView, cond, args, cur, asc, limit, form)
}

// viewPageQuery is pageQuery for any view and form. formAll reads no id list:
// $1 is bound to NULL and only typed (`$1::bigint[] IS NULL`, folded away by
// the planner, which plans the unnamed statement with its values), so the scan
// is the created_at range itself, or an index of a selective filter.
func viewPageQuery(v recordView, cond string, args []any, cur *cursor, asc bool, limit int, form pageForm) (string, []any) {
	keyset, order, cmp := "", "DESC", "<"
	if asc {
		order, cmp = "ASC", ">"
	}
	args = append([]any{}, args...)
	if cur != nil {
		args = append(args, cur.at, cur.id)
		keyset = fmt.Sprintf(` AND (ul.created_at, ul.id) %s ($%d, $%d)`, cmp, len(args)-1, len(args))
	}
	args = append(args, limit)
	n := `$` + strconv.Itoa(len(args))
	top := `
  ORDER BY ul.created_at ` + order + `, ul.id ` + order + ` LIMIT ` + n
	var from string
	switch form {
	case formLateral:
		from = `FROM unnest($1::bigint[]) AS u(id)
CROSS JOIN LATERAL (
  SELECT ` + v.cols + `
  FROM usage_logs ul
  WHERE ul.user_id = u.id` + cond + keyset + top + `
) `
	case formAll:
		from = `FROM (
  SELECT ` + v.cols + `
  FROM usage_logs ul
  WHERE $1::bigint[] IS NULL` + cond + keyset + top + `
) `
	default:
		from = `FROM (
  SELECT ` + v.cols + `
  FROM usage_logs ul
  WHERE ul.user_id = ANY($1::bigint[])` + cond + keyset + top + `
) `
	}
	return `SELECT r.*, ` + recordNames + v.tail + `
` + from + v.alias + v.joins + `
ORDER BY r.created_at ` + order + `, r.id ` + order + ` LIMIT ` + n, args
}

// Records lists the usage records of teamID (and its descendants with
// q.Subtree) in [q.Start, q.End). The team must lie inside actorScopePath,
// otherwise domain.ErrNotFound. A member filter that names a member outside the
// selected team(s) simply matches nothing.
func (s *Service) Records(ctx context.Context, actorScopePath string, platform bool, teamID int64, q RecordQuery) (*RecordPage, error) {
	if err := checkRecordRange(q.Start, q.End, q.Filter.SessionID); err != nil {
		return nil, err
	}
	cur, err := parseCursor(q.Cursor, q.Asc)
	if err != nil {
		return nil, err
	}
	ids, err := s.scopeIDs(ctx, actorScopePath, platform, teamID, q.Subtree)
	if err != nil {
		return nil, err
	}
	if q.Filter.MemberID > 0 {
		ids, err = s.onlyMember(ctx, ids, q.Filter.MemberID)
		if err != nil {
			return nil, err
		}
	}
	return s.recordPage(ctx, ids, q, cur)
}

// OwnRecords lists the caller's own usage records: those of nativeUserID, the
// caller's upstream user in the current team, in [q.Start, q.End), with the
// team list's filters (Filter.MemberID and Subtree are ignored). It is the
// team page over that one id, so the two agree row for row.
func (s *Service) OwnRecords(ctx context.Context, nativeUserID int64, q RecordQuery) (*RecordPage, error) {
	if err := checkRecordRange(q.Start, q.End, q.Filter.SessionID); err != nil {
		return nil, err
	}
	cur, err := parseCursor(q.Cursor, q.Asc)
	if err != nil {
		return nil, err
	}
	return s.recordPage(ctx, ownIDs(nativeUserID), q, cur)
}

// ownIDs is the id list of the caller's own rows: none without an upstream user.
func ownIDs(nativeUserID int64) []int64 {
	if nativeUserID <= 0 {
		return nil
	}
	return []int64{nativeUserID}
}

// recordPage reads one page of the rows of ids that match q (the range and the
// cursor already checked).
func (s *Service) recordPage(ctx context.Context, ids []int64, q RecordQuery, cur *cursor) (*RecordPage, error) {
	size := q.PageSize
	if size <= 0 {
		size = DefaultRecordPageSize
	}
	if size > MaxRecordPageSize {
		size = MaxRecordPageSize
	}
	page := &RecordPage{Items: []Record{}, PageSize: size}

	cond, args := q.Filter.where(q.Start, q.End)
	query, pageArgs := pageQuery(cond, args, cur, q.Asc, size+1, perIDForm(len(ids), q.Filter))

	var rows []Record
	err := s.readTx(ctx, queryTimeout, func(ctx context.Context, tx *sql.Tx) error {
		rows = rows[:0]
		for i := 0; i < len(ids); i += ChunkSize {
			pageArgs[0] = pq.Array(ids[i:min(i+ChunkSize, len(ids))])
			got, err := queryRecords(ctx, tx, nil, query, pageArgs...)
			if err != nil {
				return err
			}
			rows = append(rows, got...)
		}
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("gatex usage: records: %w", err)
	}
	sort.Slice(rows, func(i, j int) bool {
		a, b := rows[i], rows[j]
		if q.Asc {
			a, b = b, a
		}
		if !a.CreatedAt.Equal(b.CreatedAt) {
			return a.CreatedAt.After(b.CreatedAt)
		}
		return a.ID > b.ID
	})
	if len(rows) > size {
		rows, page.HasMore = rows[:size], true
		last := rows[size-1]
		page.NextCursor = cursor{asc: q.Asc, at: last.CreatedAt, id: last.ID}.String()
	}
	if err := s.attachMembers(ctx, rows); err != nil {
		return nil, err
	}
	page.Items = append(page.Items, rows...)

	if q.WithTotal {
		total, timedOut, err := s.countRecords(ctx, ids, cond, args)
		if err != nil {
			return nil, fmt.Errorf("gatex usage: count records: %w", err)
		}
		if timedOut {
			page.TotalTimedOut = true
		} else {
			page.Total = &total
		}
	}
	return page, nil
}

// onlyMember narrows ids to the member's upstream id when it is one of them.
func (s *Service) onlyMember(ctx context.Context, ids []int64, memberID int64) ([]int64, error) {
	m, err := s.st.GetMemberByIDRaw(ctx, memberID)
	if errors.Is(err, domain.ErrNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	for _, id := range ids {
		if id == m.NativeUserID {
			return []int64{id}, nil
		}
	}
	return nil, nil
}

// readTx runs fn in a read-only REPEATABLE READ transaction (the several queries
// of one answer see one snapshot) that is bounded twice: the server
// cancels any statement after `limit` (SET LOCAL statement_timeout) and the
// whole transaction shares one deadline of `limit`, however many chunks it
// reads. Hitting either bound is ErrQueryTimeout; a request the caller itself
// cancelled keeps its own error.
func (s *Service) readTx(ctx context.Context, limit time.Duration, fn func(ctx context.Context, tx *sql.Tx) error) error {
	tctx, cancel := context.WithTimeout(ctx, limit)
	defer cancel()
	err := func() error {
		tx, err := s.st.DB().BeginTx(tctx, &sql.TxOptions{ReadOnly: true, Isolation: sql.LevelRepeatableRead})
		if err != nil {
			return err
		}
		defer func() { _ = tx.Rollback() }()
		ms := max(limit.Milliseconds(), 1)
		if _, err := tx.ExecContext(tctx, `SET LOCAL statement_timeout = `+strconv.FormatInt(ms, 10)); err != nil {
			return err
		}
		return fn(tctx, tx)
	}()
	if err == nil || ctx.Err() != nil {
		return err
	}
	var pe *pq.Error
	if (errors.As(err, &pe) && pe.Code == "57014") || // query_canceled: statement_timeout or our deadline
		errors.Is(err, context.DeadlineExceeded) || tctx.Err() != nil {
		return fmt.Errorf("%w (%v)", ErrQueryTimeout, err)
	}
	return err
}

// queryRecords scans record rows; scanExtra, when set, receives the columns that
// follow the record's own.
func queryRecords(ctx context.Context, tx *sql.Tx, extra func(r *Record) []any, query string, args ...any) ([]Record, error) {
	rows, err := tx.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var out []Record
	for rows.Next() {
		var r Record
		var more []any
		if extra != nil {
			more = extra(&r)
		}
		if err := scanRecord(rows, &r, more...); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// attachMembers fills the membership fields of the rows (one query per page).
func (s *Service) attachMembers(ctx context.Context, rows []Record) error {
	ptrs := make([]*Record, len(rows))
	for i := range rows {
		ptrs[i] = &rows[i]
	}
	return s.attachMemberPtrs(ctx, ptrs)
}

// attachMemberPtrs is attachMembers over pointers; a row whose upstream user
// is no member row keeps its zero membership fields.
func (s *Service) attachMemberPtrs(ctx context.Context, rows []*Record) error {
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
			rows[i].setMember(m)
		}
	}
	return nil
}

func (r *Record) setMember(m *domain.MemberDetail) {
	r.MemberID, r.MemberEmail, r.MemberDisplayName, r.MemberStatus = m.ID, m.User.Email, m.User.DisplayName, m.Status
	r.TeamID, r.TeamCode, r.TeamName = m.Team.ID, m.Team.Code, m.Team.Name
}

// countRecords counts the matching rows under ONE deadline of countTimeout for
// the whole count, however many chunks it has. A count that does not finish is
// reported as timedOut, never as an error: the page itself is unaffected.
func (s *Service) countRecords(ctx context.Context, ids []int64, cond string, args []any) (total int64, timedOut bool, err error) {
	if len(ids) == 0 {
		return 0, false, nil
	}
	cargs := append([]any{}, args...)
	err = s.readTx(ctx, countTimeout, func(ctx context.Context, tx *sql.Tx) error {
		total = 0
		for i := 0; i < len(ids); i += ChunkSize {
			cargs[0] = pq.Array(ids[i:min(i+ChunkSize, len(ids))])
			var n int64
			if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM usage_logs ul WHERE ul.user_id = ANY($1::bigint[])`+cond, cargs...).Scan(&n); err != nil {
				return err
			}
			total += n
		}
		return nil
	})
	if errors.Is(err, ErrQueryTimeout) {
		return 0, true, nil
	}
	return total, false, err
}

// recordScopeQuery reads one record together with its membership in ONE
// statement whose joins ARE the authorisation: the row's upstream user must be a
// member row (soft-deleted ones included, like the listing) of a team under the
// actor's scope path ($2) and, unless the caller is the platform ($3), not an
// upstream-admin row (the same predicate as store.ListOpts.ExcludeUpstreamAdmins).
// A missing row and a row outside the scope are the same empty result of the
// same statement.
const recordScopeQuery = `SELECT r.*, ` + recordNames + `,
       m.id, m.status, u.email, u.display_name, t.id, t.code, t.name
FROM (SELECT ` + recordCols + ` FROM usage_logs ul WHERE ul.id = $1 LIMIT 1
) ` + recordAlias + `
JOIN gatex_members m ON m.native_user_id = r.user_id
JOIN gatex_teams t ON t.id = m.team_id
JOIN gatex_users u ON u.id = m.gatex_user_id` + recordJoins + `
WHERE t.path LIKE $2 || '%'
  AND ($3 OR NOT EXISTS (SELECT 1 FROM users ua WHERE ua.id = m.native_user_id AND ua.role = 'admin'))
LIMIT 1`

// Record returns one usage record. It is found only when its upstream user is a
// member row of a team inside actorScopePath (and, for non-platform callers, not
// an upstream-admin row); everything else is domain.ErrNotFound, exactly like a
// row that does not exist.
func (s *Service) Record(ctx context.Context, actorScopePath string, platform bool, id int64) (*Record, error) {
	if domain.ValidatePath(actorScopePath) != nil {
		return nil, domain.ErrNotFound
	}
	var rows []Record
	err := s.readTx(ctx, queryTimeout, func(ctx context.Context, tx *sql.Tx) (err error) {
		rows, err = queryRecords(ctx, tx, func(r *Record) []any {
			return []any{&r.MemberID, &r.MemberStatus, &r.MemberEmail, &r.MemberDisplayName, &r.TeamID, &r.TeamCode, &r.TeamName}
		}, recordScopeQuery, id, actorScopePath, platform)
		return err
	})
	if err != nil {
		return nil, fmt.Errorf("gatex usage: record: %w", err)
	}
	if len(rows) == 0 {
		return nil, domain.ErrNotFound
	}
	return &rows[0], nil
}
