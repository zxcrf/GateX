package httpapi

import (
	"net"
	"net/http"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/gin-gonic/gin"

	"github.com/Wei-Shaw/sub2api/internal/gatex/usage"
	"github.com/Wei-Shaw/sub2api/internal/pkg/response"
	"github.com/Wei-Shaw/sub2api/internal/service"
)

// usageRange reads start / end: RFC 3339 instants or YYYY-MM-DD dates in the
// `timezone` query parameter's zone (UTC by default); a date-only end includes
// that day. They go together. When both are absent the last 30 days apply,
// unless the endpoint requires a range. loc is the zone date-only values are
// read in.
func usageRange(c *gin.Context, required bool, loc *time.Location) (start, end time.Time, ok bool) {
	rs, re := c.Query("start"), c.Query("end")
	switch {
	case rs == "" && re == "" && required:
		failReason(c, http.StatusBadRequest, ReasonInvalidRequest, "start and end are required")
		return start, end, false
	case rs == "" && re == "":
		end = time.Now().UTC()
		return end.Add(-defaultUsageWindow), end, true
	case rs == "" || re == "":
		failReason(c, http.StatusBadRequest, ReasonInvalidRequest, "start and end go together")
		return start, end, false
	}
	var err error
	if start, _, err = parseTimeParam(rs, loc); err != nil {
		failReason(c, http.StatusBadRequest, ReasonInvalidRequest, "invalid start")
		return start, end, false
	}
	var dateOnly bool
	if end, dateOnly, err = parseTimeParam(re, loc); err != nil {
		failReason(c, http.StatusBadRequest, ReasonInvalidRequest, "invalid end")
		return start, end, false
	}
	if dateOnly {
		end = end.AddDate(0, 0, 1)
	}
	return start, end, true
}

// queryID reads an optional strict positive id; absent is 0.
func queryID(c *gin.Context, name string) (int64, bool) {
	raw := c.Query(name)
	if raw == "" {
		return 0, true
	}
	id, ok := parseID(raw)
	if !ok {
		failReason(c, http.StatusBadRequest, ReasonInvalidRequest, "invalid "+name)
	}
	return id, ok
}

// queryText reads an optional exact-match text filter of at most max characters.
func queryText(c *gin.Context, name string, max int) (string, bool) {
	v := strings.TrimSpace(c.Query(name))
	if utf8.RuneCountInString(v) > max || !utf8.ValidString(v) || strings.ContainsRune(v, 0) {
		failReason(c, http.StatusBadRequest, ReasonInvalidRequest, "invalid "+name)
		return "", false
	}
	return v, true
}

// recordFilter reads the usage-record filters.
func recordFilter(c *gin.Context) (f usage.RecordFilter, ok bool) {
	if f.MemberID, ok = queryID(c, "member_id"); !ok {
		return f, false
	}
	if f.APIKeyID, ok = queryID(c, "api_key_id"); !ok {
		return f, false
	}
	if f.GroupID, ok = queryID(c, "group_id"); !ok {
		return f, false
	}
	if f.Model, ok = queryText(c, "model", 200); !ok {
		return f, false
	}
	if f.RequestID, ok = queryText(c, "request_id", 255); !ok {
		return f, false
	}
	if f.ResponseID, ok = queryText(c, "response_id", 255); !ok {
		return f, false
	}
	if f.SessionID, ok = queryText(c, "session_id", maxSessionIDLength); !ok {
		return f, false
	}
	if c.Query("stream") != "" {
		v, ok := queryBool(c, "stream")
		if !ok {
			return f, false
		}
		f.Stream = &v
	}
	if raw := c.Query("billing_type"); raw != "" {
		v, err := strconv.ParseInt(raw, 10, 8)
		if err != nil || v < 0 {
			failReason(c, http.StatusBadRequest, ReasonInvalidRequest, "invalid billing_type")
			return f, false
		}
		bt := int8(v)
		f.BillingType = &bt
	}
	return f, true
}

// maxSessionIDLength is the longest session id a filter takes: the width of
// usage_logs.session_id (VARCHAR(255)); a longer one names no row.
const maxSessionIDLength = 255

// recordPaging reads the paging of a record listing: the cursor, the optional
// total, the order (newest first by default) and the page size.
func recordPaging(c *gin.Context) (cursor string, withTotal, asc bool, size int, ok bool) {
	cursor = c.Query("cursor")
	if withTotal, ok = queryBool(c, "with_total"); !ok {
		return cursor, withTotal, asc, size, false
	}
	switch c.Query("sort_order") {
	case "", "desc":
	case "asc":
		asc = true
	default:
		failReason(c, http.StatusBadRequest, ReasonInvalidRequest, "invalid sort_order")
		return cursor, withTotal, asc, size, false
	}
	if raw := c.Query("page_size"); raw != "" {
		v, ok := parseID(raw)
		if !ok {
			failReason(c, http.StatusBadRequest, ReasonInvalidRequest, "invalid page_size")
			return cursor, withTotal, asc, size, false
		}
		size = int(min(v, usage.MaxRecordPageSize))
	}
	return cursor, withTotal, asc, size, true
}

// teamRecordQuery reads what a team's records and their summary share: the
// team, 含下级, the range (in `timezone`) and the filters.
func teamRecordQuery(c *gin.Context) (id int64, q usage.RecordQuery, ok bool) {
	if id, ok = pathID(c, "id"); !ok {
		return id, q, false
	}
	if q.Subtree, ok = queryBool(c, "subtree"); !ok {
		return id, q, false
	}
	loc, ok := strictLocation(c)
	if !ok {
		return id, q, false
	}
	if q.Start, q.End, ok = usageRange(c, true, loc); !ok {
		return id, q, false
	}
	if q.Filter, ok = recordFilter(c); !ok {
		return id, q, false
	}
	return id, q, true
}

// usageRecordsSummary is GET /team/teams/:id/usage-records/summary: the totals
// (requests, tokens, actual cost, average duration) of the records
// GET /teams/:id/usage-records lists for the same parameters.
func (a *API) usageRecordsSummary(c *gin.Context) {
	id, q, ok := teamRecordQuery(c)
	if !ok {
		return
	}
	sc := scopeOf(c)
	res, err := a.d.Usage.RecordsSummary(c.Request.Context(), sc.Actor.Scope(), sc.Platform, id, q)
	if err != nil {
		fail(c, err, nil)
		return
	}
	response.Success(c, res)
}

func (a *API) usageRecords(c *gin.Context) {
	id, q, ok := teamRecordQuery(c)
	if !ok {
		return
	}
	if q.Cursor, q.WithTotal, q.Asc, q.PageSize, ok = recordPaging(c); !ok {
		return
	}
	sc := scopeOf(c)
	res, err := a.d.Usage.Records(c.Request.Context(), sc.Actor.Scope(), sc.Platform, id, q)
	if err != nil {
		fail(c, err, nil)
		return
	}
	response.Success(c, res)
}

// ownRecordQuery reads the query of the caller's own records: the team list's
// range (in `timezone`) and filters; a member filter does not apply (the rows
// are the caller's).
func ownRecordQuery(c *gin.Context) (q usage.RecordQuery, ok bool) {
	loc, ok := strictLocation(c)
	if !ok {
		return q, false
	}
	if q.Start, q.End, ok = usageRange(c, true, loc); !ok {
		return q, false
	}
	if q.Filter, ok = recordFilter(c); !ok {
		return q, false
	}
	q.Filter.MemberID = 0
	return q, true
}

// ownUsageRecords is GET /team/me/usage-records: the caller's own usage
// records (their upstream user in the current team), keyset-paged like the
// team records, with the team list's filters. 调用明细's session view reads a
// conversation of the caller's from it (session_id).
func (a *API) ownUsageRecords(c *gin.Context) {
	q, ok := ownRecordQuery(c)
	if !ok {
		return
	}
	if q.Cursor, q.WithTotal, q.Asc, q.PageSize, ok = recordPaging(c); !ok {
		return
	}
	res, err := a.d.Usage.OwnRecords(c.Request.Context(), scopeOf(c).Detail.NativeUserID, q)
	if err != nil {
		fail(c, err, nil)
		return
	}
	response.Success(c, res)
}

// ownUsageRecordsSummary is GET /team/me/usage-records/summary: the totals of
// what GET /team/me/usage-records lists for the same parameters.
func (a *API) ownUsageRecordsSummary(c *gin.Context) {
	q, ok := ownRecordQuery(c)
	if !ok {
		return
	}
	res, err := a.d.Usage.OwnRecordsSummary(c.Request.Context(), scopeOf(c).Detail.NativeUserID, q)
	if err != nil {
		fail(c, err, nil)
		return
	}
	response.Success(c, res)
}

// ownUsageExtras is GET /team/me/usage-extras?request_ids=a,b,c: the response
// id and status of the caller's own usage rows, which upstream's GET /usage
// (the caller's own list) does not carry, for one page of that list. Values
// are comma-separated (the parameter may also repeat), bare or "client:" form;
// a value naming no row of the caller is absent from items.
func (a *API) ownUsageExtras(c *gin.Context) {
	var ids []string
	seen := map[string]bool{}
	for _, raw := range c.QueryArray("request_ids") {
		for _, v := range strings.Split(raw, ",") {
			v = strings.TrimSpace(v)
			if v == "" || seen[v] {
				continue
			}
			if utf8.RuneCountInString(v) > 255 || !utf8.ValidString(v) || strings.ContainsRune(v, 0) {
				failReason(c, http.StatusBadRequest, ReasonInvalidRequest, "invalid request_ids")
				return
			}
			seen[v] = true
			ids = append(ids, v)
		}
	}
	switch {
	case len(ids) == 0:
		failReason(c, http.StatusBadRequest, ReasonInvalidRequest, "request_ids is required")
		return
	case len(ids) > usage.MaxOwnExtrasIDs:
		failReason(c, http.StatusBadRequest, ReasonInvalidRequest, "at most "+strconv.Itoa(usage.MaxOwnExtrasIDs)+" request_ids")
		return
	}
	items, err := a.d.Usage.OwnUsageExtras(c.Request.Context(), scopeOf(c).Detail.NativeUserID, ids)
	if err != nil {
		fail(c, err, nil)
		return
	}
	response.Success(c, gin.H{"items": items})
}

// maxRangeBound caps a latency (ms) or token bound: anything larger matches
// nothing a real row holds and only makes a bigger number.
const maxRangeBound = int64(1) << 40

// queryBound reads an optional non-negative integer bound; absent is nil.
func queryBound(c *gin.Context, name string) (*int64, bool) {
	raw := strings.TrimSpace(c.Query(name))
	if raw == "" {
		return nil, true
	}
	v, err := strconv.ParseInt(raw, 10, 64)
	if err != nil || v < 0 || v > maxRangeBound {
		failReason(c, http.StatusBadRequest, ReasonInvalidRequest, "invalid "+name)
		return nil, false
	}
	return &v, true
}

// platformRecordFilter reads the filters of GET /admin/usage-records.
func platformRecordFilter(c *gin.Context) (f usage.PlatformRecordFilter, ok bool) {
	// Fixed order (not a map): with several bad values the answer always names the same one.
	for _, p := range []struct {
		name string
		dst  *int64
	}{{"team_id", &f.TeamID}, {"user_id", &f.UserID}, {"api_key_id", &f.APIKeyID}, {"account_id", &f.AccountID}, {"group_id", &f.GroupID}} {
		if *p.dst, ok = queryID(c, p.name); !ok {
			return f, false
		}
	}
	if f.Subtree, ok = queryBool(c, "subtree"); !ok {
		return f, false
	}
	if f.Model, ok = queryText(c, "model", 200); !ok {
		return f, false
	}
	if f.RequestID, ok = queryText(c, "request_id", 255); !ok {
		return f, false
	}
	if f.ResponseID, ok = queryText(c, "response_id", 255); !ok {
		return f, false
	}
	if f.SessionID, ok = queryText(c, "session_id", maxSessionIDLength); !ok {
		return f, false
	}
	if f.ClientIP, ok = queryText(c, "client_ip", 64); !ok {
		return f, false
	}
	if f.ClientIP != "" && net.ParseIP(f.ClientIP) == nil {
		failReason(c, http.StatusBadRequest, ReasonInvalidRequest, "invalid client_ip")
		return f, false
	}
	if raw := strings.TrimSpace(c.Query("request_type")); raw != "" {
		rt, err := service.ParseUsageRequestType(raw)
		if err != nil {
			failReason(c, http.StatusBadRequest, ReasonInvalidRequest, "invalid request_type")
			return f, false
		}
		f.RequestType = &rt
	}
	if c.Query("stream") != "" {
		v, ok := queryBool(c, "stream")
		if !ok {
			return f, false
		}
		f.Stream = &v
	}
	if raw := c.Query("billing_type"); raw != "" {
		v, err := strconv.ParseInt(raw, 10, 8)
		if err != nil || v < 0 {
			failReason(c, http.StatusBadRequest, ReasonInvalidRequest, "invalid billing_type")
			return f, false
		}
		bt := int8(v)
		f.BillingType = &bt
	}
	if f.BillingMode, ok = queryText(c, "billing_mode", 32); !ok {
		return f, false
	}
	if f.AuditVerdict, ok = queryText(c, "audit_verdict", 32); !ok {
		return f, false
	}
	if c.Query("upstream_model_mismatch") != "" {
		v, ok := queryBool(c, "upstream_model_mismatch")
		if !ok {
			return f, false
		}
		f.UpstreamModelMismatch = &v
	}
	for _, p := range []struct {
		name string
		dst  **int64
	}{
		{"duration_min", &f.DurationMin}, {"duration_max", &f.DurationMax},
		{"first_token_min", &f.FirstTokenMin}, {"first_token_max", &f.FirstTokenMax},
		{"tokens_min", &f.TokensMin}, {"tokens_max", &f.TokensMax},
	} {
		if *p.dst, ok = queryBound(c, p.name); !ok {
			return f, false
		}
	}
	return f, true
}

// platformRecordQuery reads what the platform's records and their summary
// share: the range (in `timezone`) and the filters.
func platformRecordQuery(c *gin.Context) (q usage.PlatformRecordQuery, ok bool) {
	loc, ok := strictLocation(c)
	if !ok {
		return q, false
	}
	if q.Start, q.End, ok = usageRange(c, true, loc); !ok {
		return q, false
	}
	if q.Filter, ok = platformRecordFilter(c); !ok {
		return q, false
	}
	return q, true
}

// adminUsageRecordsSummary is GET /admin/usage-records/summary: the totals of
// the records GET /admin/usage-records lists for the same parameters.
func (a *API) adminUsageRecordsSummary(c *gin.Context) {
	q, ok := platformRecordQuery(c)
	if !ok {
		return
	}
	res, err := a.d.Usage.PlatformRecordsSummary(c.Request.Context(), scopeOf(c).Actor.Scope(), q)
	if err != nil {
		fail(c, err, nil)
		return
	}
	response.Success(c, res)
}

// adminUsageRecords is GET /admin/usage-records: every usage record of the
// platform, keyset-paged like the team records (platform administrator only).
func (a *API) adminUsageRecords(c *gin.Context) {
	q, ok := platformRecordQuery(c)
	if !ok {
		return
	}
	if q.Cursor, q.WithTotal, q.Asc, q.PageSize, ok = recordPaging(c); !ok {
		return
	}
	res, err := a.d.Usage.PlatformRecords(c.Request.Context(), scopeOf(c).Actor.Scope(), q)
	if err != nil {
		fail(c, err, nil)
		return
	}
	response.Success(c, res)
}

func (a *API) usageRecord(c *gin.Context) {
	id, ok := pathID(c, "id")
	if !ok {
		return
	}
	sc := scopeOf(c)
	res, err := a.d.Usage.Record(c.Request.Context(), sc.Actor.Scope(), sc.Platform, id)
	if err != nil {
		fail(c, err, nil)
		return
	}
	response.Success(c, res)
}

func (a *API) usageTrend(c *gin.Context) {
	id, ok := pathID(c, "id")
	if !ok {
		return
	}
	sub, ok := queryBool(c, "subtree")
	if !ok {
		return
	}
	gran, ok := queryGranularity(c)
	if !ok {
		return
	}
	loc, ok := strictLocation(c)
	if !ok {
		return
	}
	start, end, ok := usageRange(c, false, loc)
	if !ok {
		return
	}
	sc := scopeOf(c)
	res, err := a.d.Usage.Trend(c.Request.Context(), sc.Actor.Scope(), sc.Platform, id, sub, start, end, gran, loc)
	if err != nil {
		fail(c, err, nil)
		return
	}
	response.Success(c, res)
}

func (a *API) usageModels(c *gin.Context) {
	id, ok := pathID(c, "id")
	if !ok {
		return
	}
	sub, ok := queryBool(c, "subtree")
	if !ok {
		return
	}
	loc, ok := strictLocation(c)
	if !ok {
		return
	}
	start, end, ok := usageRange(c, false, loc)
	if !ok {
		return
	}
	sc := scopeOf(c)
	res, err := a.d.Usage.Models(c.Request.Context(), sc.Actor.Scope(), sc.Platform, id, sub, start, end)
	if err != nil {
		fail(c, err, nil)
		return
	}
	response.Success(c, res)
}
