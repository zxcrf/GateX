package usage

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/lib/pq"

	"github.com/Wei-Shaw/sub2api/internal/service"
)

// Platform records are the usage_logs rows of the whole platform, for the
// platform administrator only (the handler's route sits behind AdminScope). The
// page is the team records' page (viewPageQuery: the same keyset cursor, the
// same chunked per-id and ANY forms) with two more things:
//
//   - formAll: without a team or user filter there is no id list at all and the
//     scan is the created_at range itself (idx_usage_logs_created_at, read
//     backwards), or the index of a selective filter that the planner prefers:
//     idx_usage_logs_account_created_at, idx_usage_logs_api_key_latest_ip
//     (api_key_id, created_at DESC, id DESC), idx_usage_logs_group_created_at_not_null,
//     idx_usage_logs_ip_address, idx_usage_logs_request_id_api_key_unique
//     (request_id leads) or the partial idx_usage_logs_upstream_model_mismatch_created_at.
//     A team or a user filter reads idx_usage_logs_user_created per id, as the
//     team page does. No new index: the latency and token ranges are residual
//     filters over one of these paths, bounded by the same statement timeout
//     (ErrQueryTimeout tells the caller to narrow the range).
//   - the platform view: the serving account, the mapped upstream model and the
//     upstream user, which the team view never selects.
//
// The filters that upstream's GET /admin/usage also has (user, key, account,
// group, model, request type, billing type and mode, upstream model mismatch)
// keep upstream's semantics (repository/usage_log_repo*.go), so the same filter
// means the same rows on both endpoints. GateX's own, shared with the team
// list: the request id also matches with "client:" in front (the lists show the
// bare id), the response id matches a part of it in any case, stream is the
// team list's effective stream flag, and the audit verdict reads the usage
// audit's results (gatex_audit_requests, migration gatex_0019).

// PlatformRecordFilter narrows a platform listing; zero values match everything.
type PlatformRecordFilter struct {
	// TeamID with Subtree: the member rows of a team (and its descendants).
	TeamID  int64
	Subtree bool
	// UserID is the upstream user (users.id).
	UserID    int64
	APIKeyID  int64
	AccountID int64
	GroupID   int64
	Model     string // the requested model, exact, or a standard code (RecordFilter.Model)
	// RequestID: exact, bare or "client:" form (RecordFilter).
	RequestID string
	// ResponseID: a case-insensitive part of the response id (RecordFilter).
	ResponseID string
	// Stream is the team list's effective stream flag (RecordFilter).
	Stream *bool
	// ClientAborted: what gatex_response_ids recorded (RecordFilter).
	ClientAborted *bool
	RequestType   *service.RequestType
	BillingType   *int8
	// BillingMode is one of service.BillingMode*.
	BillingMode           string
	UpstreamModelMismatch *bool
	ClientIP              string // exact
	// Inclusive ranges; nil is open. A row without a measured duration or
	// first-token time never matches a bound on it.
	DurationMin, DurationMax     *int64
	FirstTokenMin, FirstTokenMax *int64
	TokensMin, TokensMax         *int64
	// CacheHitMin and CacheHitMax bound the cache hit rate in whole percent
	// (0..MaxCacheHitRate): the share of the call's input read from the cache,
	// cache_read / (input + cache_read + cache_creation), as the lists show it.
	// A row without input has no rate and never matches a bound on it.
	CacheHitMin, CacheHitMax *int64
	// AuditVerdict: the requests of the usage audit's sources the model judged
	// so (AuditFarming, AuditSuspicious, or AuditFlagged for either), in any
	// run whose window meets the range; a source marked known business is
	// left out. Only reviewed sources keep their requests.
	AuditVerdict string
}

// The values of PlatformRecordFilter.AuditVerdict.
const (
	AuditFarming    = "farming"
	AuditSuspicious = "suspicious"
	AuditFlagged    = "flagged"
)

// PlatformRecordQuery selects a page of platform records.
type PlatformRecordQuery struct {
	Start, End time.Time // [Start, End), required
	Filter     PlatformRecordFilter
	Asc        bool
	Cursor     string
	PageSize   int
	WithTotal  bool
}

// PlatformRecord is a Record plus what only the platform may see.
type PlatformRecord struct {
	Record
	// UserID and UserEmail are the upstream user row (its synthetic address).
	UserID           int64   `json:"user_id"`
	UserEmail        string  `json:"user_email"`
	AccountID        *int64  `json:"account_id"`
	AccountName      string  `json:"account_name"`
	UpstreamModel    *string `json:"upstream_model"`
	UpstreamEndpoint *string `json:"upstream_endpoint"`
	ReasoningEffort  *string `json:"reasoning_effort"`
	ImageCount       int64   `json:"image_count"`
	// UpstreamModelMismatch is the stored flag the mismatch filter reads (nil on
	// rows written before it existed); UpstreamResponseModel is the model the
	// upstream answered with.
	UpstreamModelMismatch *bool   `json:"upstream_model_mismatch"`
	UpstreamResponseModel *string `json:"upstream_response_model"`
}

// PlatformRecordPage is one page of a platform listing.
type PlatformRecordPage struct {
	Items         []PlatformRecord `json:"items"`
	NextCursor    string           `json:"next_cursor"`
	HasMore       bool             `json:"has_more"`
	PageSize      int              `json:"page_size"`
	Total         *int64           `json:"total,omitempty"`
	TotalTimedOut bool             `json:"total_timed_out,omitempty"`
}

// ErrInvalidFilter: a range bound is negative (or a cache hit rate above 100)
// or a minimum exceeds its maximum, or a value is not one the filter knows.
var ErrInvalidFilter = errors.New("gatex usage: invalid filter")

var platformView = recordView{
	cols: recordCols + `, ul.account_id, ul.upstream_model, ul.upstream_endpoint, ul.reasoning_effort, COALESCE(ul.image_count, 0),
  ul.upstream_model_mismatch, ul.upstream_response_model`,
	alias: strings.TrimSuffix(recordAlias, ")") + `, account_id, upstream_model, upstream_endpoint, reasoning_effort, image_count,
  upstream_model_mismatch, upstream_response_model)`,
	joins: recordJoins + `
LEFT JOIN accounts a ON a.id = r.account_id
LEFT JOIN gatex_gateway_users nu ON nu.id = r.user_id`,
	tail: `, COALESCE(a.name, ''), COALESCE(nu.email, '')`,
}

// tokensExpr is Record.TotalTokens.
const tokensExpr = `(COALESCE(ul.input_tokens, 0) + COALESCE(ul.output_tokens, 0) + COALESCE(ul.cache_creation_tokens, 0) + COALESCE(ul.cache_read_tokens, 0))`

// MaxCacheHitRate is the largest cache hit rate bound: 100 percent.
const MaxCacheHitRate = 100

// cacheInputExpr is all the input of a call (the stored input excludes the
// cache): the denominator of its cache hit rate. bigint: the columns are int
// and the rate compares them multiplied by a percentage.
const cacheInputExpr = `(COALESCE(ul.input_tokens, 0)::bigint + COALESCE(ul.cache_read_tokens, 0) + COALESCE(ul.cache_creation_tokens, 0))`

func (f PlatformRecordFilter) validate() error {
	for _, b := range [][2]*int64{{f.DurationMin, f.DurationMax}, {f.FirstTokenMin, f.FirstTokenMax}, {f.TokensMin, f.TokensMax}, {f.CacheHitMin, f.CacheHitMax}} {
		if (b[0] != nil && *b[0] < 0) || (b[1] != nil && *b[1] < 0) || (b[0] != nil && b[1] != nil && *b[0] > *b[1]) {
			return ErrInvalidFilter
		}
	}
	if (f.CacheHitMin != nil && *f.CacheHitMin > MaxCacheHitRate) || (f.CacheHitMax != nil && *f.CacheHitMax > MaxCacheHitRate) {
		return ErrInvalidFilter
	}
	switch service.BillingMode(f.BillingMode) {
	case "", service.BillingModeToken, service.BillingModePerRequest, service.BillingModeImage, service.BillingModeVideo:
	default:
		return ErrInvalidFilter
	}
	switch f.AuditVerdict {
	case "", AuditFarming, AuditSuspicious, AuditFlagged:
	default:
		return ErrInvalidFilter
	}
	return nil
}

// where is RecordFilter.where (args[0] reserved for the id list) plus the
// platform filters. Only fixed fragments are spliced.
func (f PlatformRecordFilter) where(start, end time.Time) (string, []any) {
	cond, args := RecordFilter{APIKeyID: f.APIKeyID, GroupID: f.GroupID, Model: f.Model, RequestID: f.RequestID, ResponseID: f.ResponseID,
		Stream: f.Stream, BillingType: f.BillingType, ClientAborted: f.ClientAborted}.where(start, end)
	next := func(v any) string {
		args = append(args, v)
		return `$` + strconv.Itoa(len(args))
	}
	if f.AccountID > 0 {
		cond += ` AND ul.account_id = ` + next(f.AccountID)
	}
	if f.ClientIP != "" {
		cond += ` AND ul.ip_address = ` + next(f.ClientIP)
	}
	if f.RequestType != nil {
		cond += ` AND ` + requestTypeCond(*f.RequestType, next)
	}
	if f.BillingMode != "" {
		cond += ` AND ` + billingModeCond(service.BillingMode(f.BillingMode), next)
	}
	if f.UpstreamModelMismatch != nil {
		if *f.UpstreamModelMismatch {
			cond += ` AND ul.upstream_model_mismatch IS TRUE`
		} else {
			cond += ` AND ul.upstream_model_mismatch IS FALSE`
		}
	}
	bound := func(expr string, lo, hi *int64) {
		if lo != nil {
			cond += ` AND ` + expr + ` >= ` + next(*lo)
		}
		if hi != nil {
			cond += ` AND ` + expr + ` <= ` + next(*hi)
		}
	}
	bound(`ul.duration_ms`, f.DurationMin, f.DurationMax)
	bound(`ul.first_token_ms`, f.FirstTokenMin, f.FirstTokenMax)
	bound(tokensExpr, f.TokensMin, f.TokensMax)
	if f.CacheHitMin != nil || f.CacheHitMax != nil {
		// read / input >= lo/100 as read*100 >= lo*input: exact, no rounding at
		// either end (100 is all input read from the cache, 0 none of it).
		cond += ` AND ` + cacheInputExpr + ` > 0`
		read := `COALESCE(ul.cache_read_tokens, 0)::bigint * 100`
		if f.CacheHitMin != nil {
			cond += ` AND ` + read + ` >= ` + next(*f.CacheHitMin) + `::bigint * ` + cacheInputExpr
		}
		if f.CacheHitMax != nil {
			cond += ` AND ` + read + ` <= ` + next(*f.CacheHitMax) + `::bigint * ` + cacheInputExpr
		}
	}
	if f.AuditVerdict != "" {
		verdicts := []string{f.AuditVerdict}
		if f.AuditVerdict == AuditFlagged {
			verdicts = []string{AuditFarming, AuditSuspicious}
		}
		// Uncorrelated: the requests of the judged sources of the runs meeting
		// the range (a day of slack: the request log's time and the usage row's
		// created_at are taken a request apart) are found once, then joined to
		// the rows by request_id (stored in its usage_logs form).
		cond += ` AND ul.request_id IN (SELECT q.request_id FROM gatex_audit_requests q
  JOIN gatex_audit_sources s ON s.id = q.source_id
  JOIN gatex_audit_runs ar ON ar.id = s.run_id
  WHERE s.verdict = ANY(` + next(pq.Array(verdicts)) + `::text[]) AND NOT s.allowlisted
    AND ar.window_start < $3::timestamptz + INTERVAL '1 day' AND ar.window_end > $2::timestamptz - INTERVAL '1 day')`
	}
	return cond, args
}

// requestTypeCond is upstream's buildRequestTypeFilterConditionWithAlias: a
// legacy row (request_type 0) is classified by its stream and WS flags.
func requestTypeCond(rt service.RequestType, next func(any) string) string {
	n := rt.Normalize()
	p := next(int16(n))
	legacy := strconv.Itoa(int(service.RequestTypeUnknown))
	switch n {
	case service.RequestTypeSync:
		return `(ul.request_type = ` + p + ` OR (ul.request_type = ` + legacy + ` AND ul.stream = FALSE AND ul.openai_ws_mode = FALSE))`
	case service.RequestTypeStream:
		return `(ul.request_type = ` + p + ` OR (ul.request_type = ` + legacy + ` AND ul.stream = TRUE AND ul.openai_ws_mode = FALSE))`
	case service.RequestTypeWSV2:
		return `(ul.request_type = ` + p + ` OR (ul.request_type = ` + legacy + ` AND ul.openai_ws_mode = TRUE))`
	default:
		return `ul.request_type = ` + p
	}
}

// billingModeCond is upstream's appendUsageLogBillingModeWhereConditionWithAlias:
// a row without a stored mode is an image call when it counted images.
func billingModeCond(mode service.BillingMode, next func(any) string) string {
	p := next(string(mode))
	switch mode {
	case service.BillingModeImage:
		return `(ul.billing_mode = ` + p + ` OR ((ul.billing_mode IS NULL OR ul.billing_mode = '') AND COALESCE(ul.image_count, 0) > 0))`
	case service.BillingModeToken:
		return `(ul.billing_mode = ` + p + ` OR ((ul.billing_mode IS NULL OR ul.billing_mode = '') AND COALESCE(ul.image_count, 0) <= 0))`
	default:
		return `ul.billing_mode = ` + p
	}
}

// PlatformRecords lists the usage records of the platform in [q.Start, q.End).
// actorScopePath is the platform administrator's (the root); a team filter
// outside it is domain.ErrNotFound like an unknown team.
func (s *Service) PlatformRecords(ctx context.Context, actorScopePath string, q PlatformRecordQuery) (*PlatformRecordPage, error) {
	if err := checkRange(q.Start, q.End); err != nil {
		return nil, err
	}
	if err := q.Filter.validate(); err != nil {
		return nil, err
	}
	cur, err := parseCursor(q.Cursor, q.Asc)
	if err != nil {
		return nil, err
	}
	size := q.PageSize
	if size <= 0 {
		size = DefaultRecordPageSize
	}
	if size > MaxRecordPageSize {
		size = MaxRecordPageSize
	}
	page := &PlatformRecordPage{Items: []PlatformRecord{}, PageSize: size}

	// The id list: none (every user), the user's, or the team's (narrowed to
	// the user when both are set).
	var ids []int64
	form := formAll
	if f := q.Filter; f.TeamID > 0 {
		if ids, err = s.scopeIDs(ctx, actorScopePath, true, f.TeamID, f.Subtree); err != nil {
			return nil, err
		}
		if f.UserID > 0 {
			ids = onlyID(ids, f.UserID)
		}
	} else if f.UserID > 0 {
		ids = []int64{f.UserID}
	}
	if q.Filter.TeamID > 0 || q.Filter.UserID > 0 {
		if len(ids) == 0 {
			if q.WithTotal {
				page.Total = new(int64)
			}
			return page, nil
		}
		form = formAny
		if perIDForm(len(ids), RecordFilter{ResponseID: q.Filter.ResponseID, ClientAborted: q.Filter.ClientAborted}) {
			form = formLateral
		}
	}

	cond, args := q.Filter.where(q.Start, q.End)

	// The count (asked for on a query's first page) runs beside the page on its
	// own connection, so the first page costs max(page, count) instead of the sum;
	// it is cancelled when the page fails.
	type counted struct {
		total    int64
		timedOut bool
		err      error
	}
	var countDone chan counted
	if q.WithTotal {
		countDone = make(chan counted, 1)
		cctx, cancel := context.WithCancel(ctx)
		defer cancel()
		cargs := append([]any(nil), args...)
		go func() {
			total, timedOut, err := s.countPlatform(cctx, ids, form, cond, cargs)
			countDone <- counted{total, timedOut, err}
		}()
	}

	query, pageArgs := viewPageQuery(platformView, cond, args, cur, q.Asc, size+1, form)

	var rows []PlatformRecord
	err = s.readTx(ctx, queryTimeout, func(ctx context.Context, tx *sql.Tx) error {
		rows = rows[:0]
		return eachChunk(ids, form, func(chunk any) error {
			pageArgs[0] = chunk
			got, err := queryPlatformRecords(ctx, tx, query, pageArgs...)
			rows = append(rows, got...)
			return err
		})
	})
	if err != nil {
		return nil, fmt.Errorf("gatex usage: platform records: %w", err)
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
	ptrs := make([]*Record, len(rows))
	for i := range rows {
		ptrs[i] = &rows[i].Record
	}
	if err := s.attachMemberPtrs(ctx, ptrs); err != nil {
		return nil, err
	}
	page.Items = append(page.Items, rows...)

	if countDone != nil {
		c := <-countDone
		if c.err != nil {
			return nil, fmt.Errorf("gatex usage: count platform records: %w", c.err)
		}
		if c.timedOut {
			page.TotalTimedOut = true
		} else {
			page.Total = &c.total
		}
	}
	return page, nil
}

func onlyID(ids []int64, id int64) []int64 {
	for _, v := range ids {
		if v == id {
			return []int64{id}
		}
	}
	return nil
}

// eachChunk calls fn with the id-list argument of every chunk; formAll has one
// call with NULL.
func eachChunk(ids []int64, form pageForm, fn func(chunk any) error) error {
	if form == formAll {
		return fn(nil)
	}
	for i := 0; i < len(ids); i += ChunkSize {
		if err := fn(pq.Array(ids[i:min(i+ChunkSize, len(ids))])); err != nil {
			return err
		}
	}
	return nil
}

func queryPlatformRecords(ctx context.Context, tx *sql.Tx, query string, args ...any) ([]PlatformRecord, error) {
	rows, err := tx.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var out []PlatformRecord
	for rows.Next() {
		var (
			r                                    PlatformRecord
			account                              sql.NullInt64
			upstream, endpoint, effort, response sql.NullString
			mismatch                             sql.NullBool
		)
		if err := scanRecordView(rows, &r.Record, []any{&account, &upstream, &endpoint, &effort, &r.ImageCount, &mismatch, &response}, &r.AccountName, &r.UserEmail); err != nil {
			return nil, err
		}
		if mismatch.Valid {
			r.UpstreamModelMismatch = &mismatch.Bool
		}
		r.UserID = r.nativeUserID
		if account.Valid {
			r.AccountID = &account.Int64
		}
		str := func(v sql.NullString) *string {
			if !v.Valid {
				return nil
			}
			return &v.String
		}
		r.UpstreamModel, r.UpstreamEndpoint, r.ReasoningEffort, r.UpstreamResponseModel = str(upstream), str(endpoint), str(effort), str(response)
		out = append(out, r)
	}
	return out, rows.Err()
}

// countPlatform is countRecords for any form, under one countTimeout.
func (s *Service) countPlatform(ctx context.Context, ids []int64, form pageForm, cond string, args []any) (total int64, timedOut bool, err error) {
	where := `ul.user_id = ANY($1::bigint[])`
	if form == formAll {
		where = `$1::bigint[] IS NULL`
	}
	cargs := append([]any{}, args...)
	err = s.readTx(ctx, countTimeout, func(ctx context.Context, tx *sql.Tx) error {
		total = 0
		return eachChunk(ids, form, func(chunk any) error {
			cargs[0] = chunk
			var n int64
			if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM usage_logs ul WHERE `+where+cond, cargs...).Scan(&n); err != nil {
				return err
			}
			total += n
			return nil
		})
	})
	if errors.Is(err, ErrQueryTimeout) {
		return 0, true, nil
	}
	return total, false, err
}
