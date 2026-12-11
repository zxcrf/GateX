//go:build integration

package usage_test

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/lib/pq"
	"github.com/stretchr/testify/require"

	"github.com/Wei-Shaw/sub2api/internal/gatex/domain"
	"github.com/Wei-Shaw/sub2api/internal/gatex/usage"
	"github.com/Wei-Shaw/sub2api/internal/service"
)

// prec is one seeded usage_logs row of the platform tests; zero values get
// neutral defaults (no duration, no first token, no IP, no mode).
type prec struct {
	native, acct            int64
	at                      time.Time
	requested, upstream     string
	in, out, cc, cr, images int
	dur, ttft               *int64
	ip, mode                string
	reqType                 int
	stream, ws              bool
	mismatch                *bool
}

func (e *env) pput(r prec) int64 {
	e.t.Helper()
	e.seq++
	if r.acct == 0 {
		r.acct = e.acct
	}
	if r.at.IsZero() {
		r.at = t1
	}
	if r.requested == "" {
		r.requested = "m"
	}
	var id int64
	require.NoError(e.t, e.db.QueryRow(`
INSERT INTO usage_logs (user_id, api_key_id, account_id, request_id, model, requested_model, upstream_model,
  input_tokens, output_tokens, cache_creation_tokens, cache_read_tokens, image_count, total_cost, actual_cost,
  request_type, stream, openai_ws_mode, duration_ms, first_token_ms, ip_address, billing_mode, upstream_model_mismatch, created_at)
VALUES ($1,$2,$3,$4,'billing-model',$5,NULLIF($6,''),$7,$8,$9,$10,$11,1,1,$12,$13,$14,$15,$16,NULLIF($17,''),NULLIF($18,''),$19,$20)
RETURNING id`,
		r.native, e.key(r.native, "k"), r.acct, fmt.Sprintf("preq-%d", e.seq), r.requested, r.upstream,
		r.in, r.out, r.cc, r.cr, r.images, r.reqType, r.stream, r.ws, r.dur, r.ttft, r.ip, r.mode, r.mismatch, r.at).Scan(&id))
	return id
}

func (e *env) ppage(q usage.PlatformRecordQuery) *usage.PlatformRecordPage {
	e.t.Helper()
	if q.Start.IsZero() {
		q.Start, q.End = t0, t2
	}
	// The platform administrator's scope: the root team's path.
	var root string
	require.NoError(e.t, e.db.QueryRow(`SELECT path FROM gatex_teams WHERE path = '/' || id || '/' ORDER BY id LIMIT 1`).Scan(&root))
	p, err := e.svc.PlatformRecords(context.Background(), root, q)
	require.NoError(e.t, err)
	return p
}

func pids(p *usage.PlatformRecordPage) []int64 {
	out := []int64{}
	for _, r := range p.Items {
		out = append(out, r.ID)
	}
	return out
}

func ms(v int64) *int64 { return &v }

// auditJudge records a finished usage audit run over window whose one source,
// judged verdict (and marked known business or not), holds the rows' requests.
func (e *env) auditJudge(verdict string, allowlisted bool, window [2]time.Time, rows ...int64) {
	e.t.Helper()
	var run, src int64
	require.NoError(e.t, e.db.QueryRow(`INSERT INTO gatex_audit_runs (status, window_start, window_end) VALUES ('done', $1, $2) RETURNING id`,
		window[0], window[1]).Scan(&run))
	require.NoError(e.t, e.db.QueryRow(`INSERT INTO gatex_audit_sources (run_id, fingerprint, requests, first_at, last_at, candidate, allowlisted, verdict)
VALUES ($1, substr(md5(random()::text), 1, 12), $2, $3, $3, TRUE, $4, $5) RETURNING id`, run, len(rows), window[0], allowlisted, verdict).Scan(&src))
	_, err := e.db.Exec(`INSERT INTO gatex_audit_requests (request_id, source_id) SELECT request_id, $1 FROM usage_logs WHERE id = ANY($2)`, src, pq.Array(rows))
	require.NoError(e.t, err)
}

func TestPlatformRecordsScopeAndView(t *testing.T) { bothForms(t, platformRecordsScopeAndView) }
func TestPlatformRecordsPaging(t *testing.T)       { bothForms(t, platformRecordsPaging) }

func platformRecordsScopeAndView(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	root := e.team(0, "")
	a, b := e.team(root.ID, "alpha"), e.team(root.ID, "beta")
	sub := e.team(a.ID, "sub")
	alice, dave, carol := e.first(a.ID, "alice@x.co"), e.first(sub.ID, "dave@x.co"), e.first(b.ID, "carol@x.co")
	gone := e.first(a.ID, "gone@x.co")
	stray := e.native(ctx, "stray@native.test")
	var acct2 int64
	require.NoError(t, e.db.QueryRow(`INSERT INTO accounts (name, platform, type) VALUES ('second','openai','apikey') RETURNING id`).Scan(&acct2))

	al := e.pput(prec{native: alice.NativeUserID, at: t1, upstream: "up-model"})
	dv := e.pput(prec{native: dave.NativeUserID, at: t1.Add(time.Minute), acct: acct2})
	ca := e.pput(prec{native: carol.NativeUserID, at: t1.Add(2 * time.Minute)})
	gn := e.pput(prec{native: gone.NativeUserID, at: t1.Add(3 * time.Minute)})
	st := e.pput(prec{native: stray, at: t1.Add(4 * time.Minute)})
	e.pput(prec{native: alice.NativeUserID, at: t0.Add(-time.Second)}) // before the range
	e.pput(prec{native: alice.NativeUserID, at: t2})                   // the end is exclusive
	_, err := e.st.RemoveMember(ctx, gone.ID)
	require.NoError(t, err)
	require.NoError(t, e.st.MarkMemberDeleted(ctx, gone.ID))

	// Everything of the platform, a non-member upstream user and a purged member included.
	all := e.ppage(usage.PlatformRecordQuery{WithTotal: true})
	require.Equal(t, []int64{st, gn, ca, dv, al}, pids(all))
	require.EqualValues(t, 5, *all.Total)
	by := map[int64]usage.PlatformRecord{}
	for _, r := range all.Items {
		by[r.ID] = r
	}
	// The platform view: the account, the upstream model and the upstream user.
	require.Equal(t, []any{e.acct, "acc", "up-model", alice.NativeUserID, alice.ID, "alpha", "alice@x.co"},
		[]any{*by[al].AccountID, by[al].AccountName, *by[al].UpstreamModel, by[al].UserID, by[al].MemberID, by[al].TeamCode, by[al].MemberEmail})
	require.Equal(t, []any{acct2, "second"}, []any{*by[dv].AccountID, by[dv].AccountName})
	require.Nil(t, by[dv].UpstreamModel)
	require.Equal(t, []any{stray, "stray@native.test", int64(0), ""}, []any{by[st].UserID, by[st].UserEmail, by[st].MemberID, by[st].TeamCode})
	require.Equal(t, []any{gone.ID, domain.StatusRemoved}, []any{by[gn].MemberID, by[gn].MemberStatus})
	require.Equal(t, "m", by[al].Model, "the requested model, as everywhere")

	// Team, subtree, user, and both.
	for name, c := range map[string]struct {
		f    usage.PlatformRecordFilter
		want []int64
	}{
		"team":                  {usage.PlatformRecordFilter{TeamID: a.ID}, []int64{gn, al}},
		"subtree":               {usage.PlatformRecordFilter{TeamID: a.ID, Subtree: true}, []int64{gn, dv, al}},
		"root subtree":          {usage.PlatformRecordFilter{TeamID: root.ID, Subtree: true}, []int64{gn, ca, dv, al}},
		"user":                  {usage.PlatformRecordFilter{UserID: carol.NativeUserID}, []int64{ca}},
		"stray user":            {usage.PlatformRecordFilter{UserID: stray}, []int64{st}},
		"user in team":          {usage.PlatformRecordFilter{TeamID: a.ID, Subtree: true, UserID: dave.NativeUserID}, []int64{dv}},
		"user outside the team": {usage.PlatformRecordFilter{TeamID: a.ID, UserID: carol.NativeUserID}, []int64{}},
		"account":               {usage.PlatformRecordFilter{AccountID: acct2}, []int64{dv}},
		"account in team":       {usage.PlatformRecordFilter{TeamID: b.ID, AccountID: acct2}, []int64{}},
	} {
		p := e.ppage(usage.PlatformRecordQuery{Filter: c.f, WithTotal: true})
		require.Equal(t, c.want, pids(p), name)
		require.EqualValues(t, len(c.want), *p.Total, name)
	}
	// A team that does not exist is not found.
	_, err = e.svc.PlatformRecords(ctx, root.Path, usage.PlatformRecordQuery{Start: t0, End: t2, Filter: usage.PlatformRecordFilter{TeamID: 999999}})
	require.ErrorIs(t, err, domain.ErrNotFound)
	// Seconds count: a window of one second holds exactly the row at its start.
	require.Equal(t, []int64{dv}, pids(e.ppage(usage.PlatformRecordQuery{Start: t1.Add(time.Minute), End: t1.Add(time.Minute + time.Second)})))
}

func TestPlatformRecordFilters(t *testing.T) {
	e := newEnv(t)
	root := e.team(0, "")
	a := e.team(root.ID, "alpha")
	alice := e.first(a.ID, "alice@x.co")
	n := alice.NativeUserID
	yes, no := true, false

	sync := e.pput(prec{native: n, at: t1, reqType: 1, dur: ms(100), ttft: ms(10), in: 10, out: 5, ip: "10.0.0.1", mode: "token", mismatch: &no})
	str := e.pput(prec{native: n, at: t1.Add(time.Second), reqType: 2, stream: true, dur: ms(2000), ttft: ms(300), in: 1000, out: 500, cc: 100, cr: 400, ip: "10.0.0.2", mode: "per_request", mismatch: &yes})
	legacyStream := e.pput(prec{native: n, at: t1.Add(2 * time.Second), stream: true, dur: ms(5000), in: 1, ip: "2001:db8::1"})
	legacyWS := e.pput(prec{native: n, at: t1.Add(3 * time.Second), ws: true})
	img := e.pput(prec{native: n, at: t1.Add(4 * time.Second), images: 2})
	video := e.pput(prec{native: n, at: t1.Add(5 * time.Second), reqType: 1, mode: "video"})

	rt := func(r service.RequestType) *service.RequestType { return &r }
	list := func(f usage.PlatformRecordFilter) []int64 { return pids(e.ppage(usage.PlatformRecordQuery{Filter: f})) }
	for name, c := range map[string]struct {
		f    usage.PlatformRecordFilter
		want []int64
	}{
		"none":                {usage.PlatformRecordFilter{}, []int64{video, img, legacyWS, legacyStream, str, sync}},
		"sync incl. legacy":   {usage.PlatformRecordFilter{RequestType: rt(service.RequestTypeSync)}, []int64{video, img, sync}},
		"stream incl. legacy": {usage.PlatformRecordFilter{RequestType: rt(service.RequestTypeStream)}, []int64{legacyStream, str}},
		"ws incl. legacy":     {usage.PlatformRecordFilter{RequestType: rt(service.RequestTypeWSV2)}, []int64{legacyWS}},
		"token mode":          {usage.PlatformRecordFilter{BillingMode: "token"}, []int64{legacyWS, legacyStream, sync}},
		"image mode (legacy)": {usage.PlatformRecordFilter{BillingMode: "image"}, []int64{img}},
		"per request":         {usage.PlatformRecordFilter{BillingMode: "per_request"}, []int64{str}},
		"video":               {usage.PlatformRecordFilter{BillingMode: "video"}, []int64{video}},
		"mismatch":            {usage.PlatformRecordFilter{UpstreamModelMismatch: &yes}, []int64{str}},
		"no mismatch":         {usage.PlatformRecordFilter{UpstreamModelMismatch: &no}, []int64{sync}},
		"ip":                  {usage.PlatformRecordFilter{ClientIP: "10.0.0.2"}, []int64{str}},
		"ipv6":                {usage.PlatformRecordFilter{ClientIP: "2001:db8::1"}, []int64{legacyStream}},
		"ip prefix is no ip":  {usage.PlatformRecordFilter{ClientIP: "10.0.0"}, []int64{}},
		"duration from":       {usage.PlatformRecordFilter{DurationMin: ms(2000)}, []int64{legacyStream, str}},
		"duration between":    {usage.PlatformRecordFilter{DurationMin: ms(100), DurationMax: ms(2000)}, []int64{str, sync}},
		"duration up to":      {usage.PlatformRecordFilter{DurationMax: ms(99)}, []int64{}},
		"ttft up to":          {usage.PlatformRecordFilter{FirstTokenMax: ms(10)}, []int64{sync}},
		"ttft from":           {usage.PlatformRecordFilter{FirstTokenMin: ms(11)}, []int64{str}},
		"tokens from":         {usage.PlatformRecordFilter{TokensMin: ms(2000)}, []int64{str}},
		"tokens exactly":      {usage.PlatformRecordFilter{TokensMin: ms(15), TokensMax: ms(15)}, []int64{sync}},
		"tokens up to 1":      {usage.PlatformRecordFilter{TokensMax: ms(1)}, []int64{video, img, legacyWS, legacyStream}},
		"combined":            {usage.PlatformRecordFilter{UserID: n, RequestType: rt(service.RequestTypeStream), DurationMin: ms(1000), FirstTokenMin: ms(1)}, []int64{str}},
		"audit: none yet":     {usage.PlatformRecordFilter{AuditVerdict: usage.AuditFlagged}, []int64{}},
	} {
		require.Equal(t, c.want, list(c.f), name)
	}

	// The audit verdict: the requests of the sources judged so, in runs meeting the range; known business is left out.
	e.auditJudge("farming", false, [2]time.Time{t0, t2}, sync, str)
	e.auditJudge("suspicious", false, [2]time.Time{t0, t2}, img)
	e.auditJudge("farming", true, [2]time.Time{t0, t2}, video)
	e.auditJudge("legit", false, [2]time.Time{t0, t2}, legacyWS)
	e.auditJudge("farming", false, [2]time.Time{t2.Add(72 * time.Hour), t2.Add(96 * time.Hour)}, legacyStream)
	for name, c := range map[string]struct {
		f    usage.PlatformRecordFilter
		want []int64
	}{
		"farming":       {usage.PlatformRecordFilter{AuditVerdict: usage.AuditFarming}, []int64{str, sync}},
		"suspicious":    {usage.PlatformRecordFilter{AuditVerdict: usage.AuditSuspicious}, []int64{img}},
		"flagged":       {usage.PlatformRecordFilter{AuditVerdict: usage.AuditFlagged}, []int64{img, str, sync}},
		"with a user":   {usage.PlatformRecordFilter{UserID: n, AuditVerdict: usage.AuditFarming}, []int64{str, sync}},
		"with a filter": {usage.PlatformRecordFilter{AuditVerdict: usage.AuditFlagged, BillingMode: "token"}, []int64{sync}},
		"with a team":   {usage.PlatformRecordFilter{TeamID: a.ID, AuditVerdict: usage.AuditSuspicious}, []int64{img}},
	} {
		require.Equal(t, c.want, list(c.f), name)
	}

	// The rows carry the stored mismatch flag the filter reads (nil when the row has none), so a marker
	// drawn from it means what the filter means.
	flags := map[int64]*bool{}
	for _, r := range e.ppage(usage.PlatformRecordQuery{}).Items {
		flags[r.ID] = r.UpstreamModelMismatch
	}
	require.Equal(t, &yes, flags[str])
	require.Equal(t, &no, flags[sync])
	require.Nil(t, flags[img])

	// Invalid filters.
	for name, f := range map[string]usage.PlatformRecordFilter{
		"min over max":    {DurationMin: ms(5), DurationMax: ms(4)},
		"negative":        {TokensMin: ms(-1)},
		"negative max":    {FirstTokenMax: ms(-1)},
		"unknown mode":    {BillingMode: "free"},
		"tokens inverted": {TokensMin: ms(10), TokensMax: ms(1)},
		"unknown verdict": {AuditVerdict: "legit"},
	} {
		_, err := e.svc.PlatformRecords(context.Background(), root.Path, usage.PlatformRecordQuery{Start: t0, End: t2, Filter: f})
		require.ErrorIs(t, err, usage.ErrInvalidFilter, name)
	}
	for name, r := range map[string][2]time.Time{"empty": {}, "inverted": {t2, t0}, "too long": {t0, t0.Add(usage.MaxRange + time.Second)}} {
		_, err := e.svc.PlatformRecords(context.Background(), root.Path, usage.PlatformRecordQuery{Start: r[0], End: r[1]})
		require.Error(t, err, name)
	}
}

func TestPlatformRecordCacheHitRate(t *testing.T) {
	e := newEnv(t)
	root := e.team(0, "")
	a := e.team(root.ID, "alpha")
	n := e.first(a.ID, "alice@x.co").NativeUserID
	at := func(i int) time.Time { return t1.Add(time.Duration(i) * time.Second) }

	// The rate is cache_read / (input + cache_read + cache_creation), the stored input excluding the cache.
	none := e.pput(prec{native: n, at: at(0), out: 7})                        // no input: no rate
	cold := e.pput(prec{native: n, at: at(1), in: 100, out: 1})               // 0%
	half := e.pput(prec{native: n, at: at(2), in: 40, cc: 10, cr: 50})        // 50% exactly
	hot := e.pput(prec{native: n, at: at(3), in: 1, cr: 999})                 // 99.9%
	all := e.pput(prec{native: n, at: at(4), cr: 500})                        // 100%
	big := e.pput(prec{native: n, at: at(5), in: 30_000_000, cr: 30_000_000}) // 50%: times 100 is past an int
	list := func(f usage.PlatformRecordFilter) []int64 { return pids(e.ppage(usage.PlatformRecordQuery{Filter: f})) }
	for name, c := range map[string]struct {
		f    usage.PlatformRecordFilter
		want []int64
	}{
		"none":             {usage.PlatformRecordFilter{}, []int64{big, all, hot, half, cold, none}},
		"from 0: any rate": {usage.PlatformRecordFilter{CacheHitMin: ms(0)}, []int64{big, all, hot, half, cold}},
		"up to 0":          {usage.PlatformRecordFilter{CacheHitMax: ms(0)}, []int64{cold}},
		"exactly 50":       {usage.PlatformRecordFilter{CacheHitMin: ms(50), CacheHitMax: ms(50)}, []int64{big, half}},
		"from 50":          {usage.PlatformRecordFilter{CacheHitMin: ms(50)}, []int64{big, all, hot, half}},
		"from 51":          {usage.PlatformRecordFilter{CacheHitMin: ms(51)}, []int64{all, hot}},
		"up to 99":         {usage.PlatformRecordFilter{CacheHitMax: ms(99)}, []int64{big, half, cold}},
		"100: all cached":  {usage.PlatformRecordFilter{CacheHitMin: ms(100)}, []int64{all}},
		"0 to 100":         {usage.PlatformRecordFilter{CacheHitMin: ms(0), CacheHitMax: ms(100)}, []int64{big, all, hot, half, cold}},
		"with tokens":      {usage.PlatformRecordFilter{CacheHitMin: ms(50), TokensMax: ms(1000)}, []int64{all, hot, half}},
	} {
		require.Equal(t, c.want, list(c.f), name)
	}

	// The summary (the cards) counts the same rows.
	sum, err := e.svc.PlatformRecordsSummary(context.Background(), root.Path, usage.PlatformRecordQuery{Start: t0, End: t2, Filter: usage.PlatformRecordFilter{CacheHitMin: ms(51)}})
	require.NoError(t, err)
	require.Equal(t, int64(2), sum.Requests)

	for name, f := range map[string]usage.PlatformRecordFilter{
		"over 100":     {CacheHitMin: ms(101)},
		"max over 100": {CacheHitMax: ms(101)},
		"negative":     {CacheHitMax: ms(-1)},
		"inverted":     {CacheHitMin: ms(60), CacheHitMax: ms(40)},
	} {
		_, err := e.svc.PlatformRecords(context.Background(), root.Path, usage.PlatformRecordQuery{Start: t0, End: t2, Filter: f})
		require.ErrorIs(t, err, usage.ErrInvalidFilter, name)
		_, err = e.svc.PlatformRecordsSummary(context.Background(), root.Path, usage.PlatformRecordQuery{Start: t0, End: t2, Filter: f})
		require.ErrorIs(t, err, usage.ErrInvalidFilter, name)
	}
}

func platformRecordsPaging(t *testing.T) {
	e := newEnv(t)
	root := e.team(0, "")
	a := e.team(root.ID, "alpha")
	alice, bob := e.first(a.ID, "alice@x.co"), e.first(a.ID, "bob@x.co")
	stray := e.native(context.Background(), "stray@native.test")
	same := t1.Add(time.Hour)
	var want []int64
	want = append(want, e.pput(prec{native: alice.NativeUserID, at: t1}))
	for _, n := range []int64{alice.NativeUserID, bob.NativeUserID, stray, bob.NativeUserID} {
		want = append(want, e.pput(prec{native: n, at: same}))
	}
	want = append(want, e.pput(prec{native: stray, at: same.Add(time.Second)}))
	desc := make([]int64, len(want))
	for i, id := range want {
		desc[len(want)-1-i] = id
	}

	walk := func(f usage.PlatformRecordFilter, asc bool, size int) []int64 {
		var got []int64
		cur := ""
		for page := 1; ; page++ {
			p := e.ppage(usage.PlatformRecordQuery{Filter: f, Asc: asc, Cursor: cur, PageSize: size})
			got = append(got, pids(p)...)
			require.Equal(t, p.HasMore, p.NextCursor != "")
			if !p.HasMore {
				return got
			}
			require.Len(t, p.Items, size)
			cur = p.NextCursor
			require.Less(t, page, 50)
		}
	}
	var team []int64
	for _, id := range desc {
		var uid int64
		require.NoError(t, e.db.QueryRow(`SELECT user_id FROM usage_logs WHERE id=$1`, id).Scan(&uid))
		if uid != stray {
			team = append(team, id)
		}
	}
	for _, size := range []int{1, 2, 3, 100} {
		require.Equal(t, desc, walk(usage.PlatformRecordFilter{}, false, size), "all desc %d", size)
		asc := walk(usage.PlatformRecordFilter{}, true, size)
		require.Equal(t, want, asc, "all asc %d", size)
		require.Equal(t, team, walk(usage.PlatformRecordFilter{TeamID: a.ID}, false, size), "team desc %d", size)
	}
	// A cursor of one order is refused by the other; the page size is bounded.
	first := e.ppage(usage.PlatformRecordQuery{PageSize: 1})
	_, err := e.svc.PlatformRecords(context.Background(), root.Path, usage.PlatformRecordQuery{Start: t0, End: t2, Cursor: first.NextCursor, Asc: true})
	require.ErrorIs(t, err, usage.ErrInvalidCursor)
	require.Equal(t, usage.MaxRecordPageSize, e.ppage(usage.PlatformRecordQuery{PageSize: 5000}).PageSize)
	require.Equal(t, usage.DefaultRecordPageSize, e.ppage(usage.PlatformRecordQuery{}).PageSize)
}

// The plain (no id list) form leans on an index of the range or of a
// selective filter, never a sequential scan of usage_logs, once the table is big
// enough for the planner to care.
func TestPlatformRecordsPlan(t *testing.T) {
	e := newEnv(t)
	root := e.team(0, "")
	a := e.team(root.ID, "alpha")
	alice := e.first(a.ID, "alice@x.co")
	key := e.key(alice.NativeUserID, "bulk")
	// 500 models, so one of them is selective; requested_model is set on half the rows (with stray blanks) so the
	// filter has to go through the effective-model expression.
	_, err := e.db.Exec(`INSERT INTO usage_logs (user_id, api_key_id, account_id, request_id, model, requested_model, total_cost, actual_cost, created_at, ip_address, duration_ms)
SELECT $1, $2, $3, 'bulk-' || g, 'm' || (g % 500), CASE WHEN g % 2 = 0 THEN ' m' || (g % 500) || ' ' ELSE NULL END, 0, 0,
       $4::timestamptz - (g || ' seconds')::interval, '10.0.' || (g % 200) || '.' || (g % 250), g % 3000
FROM generate_series(1, 60000) g`, alice.NativeUserID, key, e.acct, t2)
	require.NoError(t, err)
	// A day's audit whose farming source holds every 10th request.
	var run, src int64
	require.NoError(t, e.db.QueryRow(`INSERT INTO gatex_audit_runs (status, window_start, window_end) VALUES ('done', $1::timestamptz - INTERVAL '1 day', $1) RETURNING id`, t2).Scan(&run))
	require.NoError(t, e.db.QueryRow(`INSERT INTO gatex_audit_sources (run_id, fingerprint, requests, first_at, last_at, candidate, verdict)
VALUES ($1, 'aaaaaaaaaaaa', 6000, $2, $2, TRUE, 'farming') RETURNING id`, run, t2).Scan(&src))
	_, err = e.db.Exec(`INSERT INTO gatex_audit_requests (request_id, source_id) SELECT 'bulk-' || g, $1 FROM generate_series(10, 60000, 10) g`, src)
	require.NoError(t, err)
	_, err = e.db.Exec(`ANALYZE usage_logs; ANALYZE gatex_audit_requests; ANALYZE gatex_audit_sources; ANALYZE gatex_audit_runs`)
	require.NoError(t, err)

	plan := func(name string, f usage.PlatformRecordFilter) string {
		query, args := usage.PlatformPageQueryForTest(f, t2.Add(-6*time.Hour), t2, 21)
		var out string
		rows, err := e.db.Query(`EXPLAIN `+query, args...)
		require.NoError(t, err, name)
		for rows.Next() {
			var line string
			require.NoError(t, rows.Scan(&line))
			out += line + "\n"
		}
		require.NoError(t, rows.Close())
		return out
	}
	for _, c := range []struct {
		name string
		f    usage.PlatformRecordFilter
		// want is an index the plan must use; "" = any index, as long as usage_logs is not read sequentially.
		want string
	}{
		{"range only", usage.PlatformRecordFilter{}, "idx_usage_logs_created_at"},
		{"account", usage.PlatformRecordFilter{AccountID: e.acct}, ""},
		{"ip", usage.PlatformRecordFilter{ClientIP: "10.0.1.1"}, ""},
		{"tokens", usage.PlatformRecordFilter{TokensMin: ms(1)}, ""},
		// The model filter is upstream's effective requested model, the expression of migration 226's index.
		{"model", usage.PlatformRecordFilter{Model: "m7"}, "idx_usage_logs_effective_requested_model_created"},
		// A residual filter that matches almost nothing still walks an index, never the table.
		{"selective residual", usage.PlatformRecordFilter{DurationMin: ms(2990), TokensMax: ms(0)}, ""},
		// The audit verdict: the judged requests are found once and the rows reached by them or by the range.
		{"audit verdict", usage.PlatformRecordFilter{AuditVerdict: usage.AuditFlagged}, ""},
	} {
		p := plan(c.name, c.f)
		require.NotContains(t, p, "Seq Scan on usage_logs", "%s:\n%s", c.name, p)
		require.Contains(t, p, "Index", "%s:\n%s", c.name, p)
		if c.want != "" {
			require.Contains(t, p, c.want, "%s:\n%s", c.name, p)
		}
	}
}

// The model filter matches the effective requested model as upstream does: a trimmed requested_model, else model.
func TestPlatformRecordsModelIsTheEffectiveRequestedModel(t *testing.T) {
	e := newEnv(t)
	root := e.team(0, "")
	a := e.team(root.ID, "alpha")
	alice := e.first(a.ID, "alice@x.co")
	key := e.key(alice.NativeUserID, "k")
	_, err := e.db.Exec(`INSERT INTO usage_logs (user_id, api_key_id, account_id, request_id, model, requested_model, total_cost, actual_cost, created_at) VALUES
($1, $2, $4, 'r1', 'served-a', '  asked  ', 0, 0, $3),
($1, $2, $4, 'r2', 'asked', NULL, 0, 0, $3),
($1, $2, $4, 'r3', 'asked', '   ', 0, 0, $3),
($1, $2, $4, 'r4', 'asked', 'other', 0, 0, $3)`, alice.NativeUserID, key, t2.Add(-time.Minute), e.acct)
	require.NoError(t, err)
	page := e.ppage(usage.PlatformRecordQuery{Start: t2.Add(-time.Hour), End: t2, Filter: usage.PlatformRecordFilter{Model: "asked"}, PageSize: 10})
	got := []string{}
	for _, r := range page.Items {
		got = append(got, r.RequestID+"="+r.Model)
	}
	require.ElementsMatch(t, []string{"r1=asked", "r2=asked", "r3=asked"}, got)
}
