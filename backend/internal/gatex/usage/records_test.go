//go:build integration

package usage_test

import (
	"context"
	"database/sql"
	"fmt"
	"os"
	"testing"
	"time"

	"github.com/lib/pq"
	"github.com/stretchr/testify/require"

	"github.com/Wei-Shaw/sub2api/internal/gatex/domain"
	"github.com/Wei-Shaw/sub2api/internal/gatex/usage"
)

// rec is one seeded usage_logs row; zero values get neutral defaults.
type rec struct {
	native, key      int64
	at               time.Time
	model, requested string
	reqID            string
	in, out, cc, cr  int
	cost             float64
	group            int64
	stream           bool
	reqType, billing int
}

func (e *env) key(native int64, name string) int64 {
	e.t.Helper()
	var id int64
	e.seq++
	require.NoError(e.t, e.db.QueryRow(`INSERT INTO api_keys (user_id, key, name) VALUES ($1,$2,$3) RETURNING id`,
		native, fmt.Sprintf("sk-rec-%d", e.seq), name).Scan(&id))
	return id
}

func (e *env) group(name string) int64 {
	e.t.Helper()
	var id int64
	require.NoError(e.t, e.db.QueryRow(`INSERT INTO groups (name) VALUES ($1) RETURNING id`, name).Scan(&id))
	return id
}

// put inserts a row with every column the record view must never show filled
// with a recognisable value.
func (e *env) put(r rec) int64 {
	e.t.Helper()
	e.seq++
	if r.key == 0 {
		r.key = e.key(r.native, "k")
	}
	if r.model == "" {
		r.model = "m"
	}
	if r.reqID == "" {
		r.reqID = fmt.Sprintf("req-%d", e.seq)
	}
	if r.at.IsZero() {
		r.at = t1
	}
	var id int64
	require.NoError(e.t, e.db.QueryRow(`
INSERT INTO usage_logs (user_id, api_key_id, account_id, request_id, model, requested_model, upstream_model, group_id,
  input_tokens, output_tokens, cache_creation_tokens, cache_read_tokens, input_cost, output_cost, total_cost, actual_cost,
  rate_multiplier, account_rate_multiplier, billing_type, request_type, stream, duration_ms, first_token_ms,
  user_agent, ip_address, created_at)
VALUES ($1,$2,$3,$4,$5,NULLIF($6,''),'secret-upstream-model',$7,$8,$9,$10,$11,$12,$13,$14,$14,1.5,7.75,$15,$16,$17,1234,56,'curl/8','203.0.113.9',$18)
RETURNING id`,
		r.native, r.key, e.acct, r.reqID, r.model, r.requested, sql.NullInt64{Int64: r.group, Valid: r.group != 0},
		r.in, r.out, r.cc, r.cr, r.cost/4, r.cost/2, r.cost, r.billing, r.reqType, r.stream, r.at).Scan(&id))
	return id
}

func (e *env) page(scope string, platform bool, team int64, q usage.RecordQuery) *usage.RecordPage {
	e.t.Helper()
	if q.Start.IsZero() {
		q.Start, q.End = t0, t2
	}
	p, err := e.svc.Records(context.Background(), scope, platform, team, q)
	require.NoError(e.t, err)
	return p
}

func ids(p *usage.RecordPage) []int64 {
	out := []int64{}
	for _, r := range p.Items {
		out = append(out, r.ID)
	}
	return out
}

func (e *env) tamper(native int64) {
	e.t.Helper()
	_, err := e.db.Exec(`UPDATE gatex_gateway_users SET role='admin' WHERE id=$1`, native)
	require.NoError(e.t, err)
}

// bothForms runs a test once with each query form of the record page (per-id
// lateral for small id lists, single scan for large ones).
func bothForms(t *testing.T, fn func(t *testing.T)) {
	for name, max := range map[string]int{"per-id": 1 << 30, "single-scan": 0} {
		t.Run(name, func(t *testing.T) {
			defer usage.SetLateralMaxForTest(max)()
			fn(t)
		})
	}
}

func TestRecordsIsolation(t *testing.T)       { bothForms(t, recordsIsolation) }
func TestRecordFieldsAndFilters(t *testing.T) { bothForms(t, recordFieldsAndFilters) }
func TestRecordsKeysetPaging(t *testing.T)    { bothForms(t, recordsKeysetPaging) }
func TestRecordsAcrossChunks(t *testing.T)    { bothForms(t, recordsAcrossChunks) }

func recordsIsolation(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	root := e.team(0, "")
	a, b := e.team(root.ID, "alpha"), e.team(root.ID, "beta")
	sub := e.team(a.ID, "sub")
	alice, dave, carol := e.first(a.ID, "alice@x.co"), e.first(sub.ID, "dave@x.co"), e.first(b.ID, "carol@x.co")
	hA := e.first(a.ID, "same@x.co")
	person, err := e.st.GetUserByEmail(ctx, "same@x.co")
	require.NoError(t, err)
	hB := e.join(b.ID, person)
	bad, gone := e.first(a.ID, "bad@x.co"), e.first(a.ID, "gone@x.co")

	al1 := e.put(rec{native: alice.NativeUserID, at: t1})
	al2 := e.put(rec{native: alice.NativeUserID, at: t1.Add(time.Minute)})
	dv := e.put(rec{native: dave.NativeUserID, at: t1.Add(2 * time.Minute)})
	ca := e.put(rec{native: carol.NativeUserID, at: t1.Add(3 * time.Minute), reqID: "req-other-team", group: e.group("g-beta-only")})
	ha := e.put(rec{native: hA.NativeUserID, at: t1.Add(4 * time.Minute)})
	hb := e.put(rec{native: hB.NativeUserID, at: t1.Add(5 * time.Minute)})
	bd := e.put(rec{native: bad.NativeUserID, at: t1.Add(6 * time.Minute)})
	gn := e.put(rec{native: gone.NativeUserID, at: t1.Add(7 * time.Minute)})
	e.put(rec{native: alice.NativeUserID, at: t0.Add(-time.Hour)}) // before the range
	e.put(rec{native: alice.NativeUserID, at: t2})                 // end is exclusive
	e.tamper(bad.NativeUserID)
	_, err = e.st.RemoveMember(ctx, gone.ID)
	require.NoError(t, err)
	require.NoError(t, e.st.MarkMemberDeleted(ctx, gone.ID))

	// Team admin of alpha: its own rows, newest first; a purged member's history stays.
	own := e.page(a.Path, false, a.ID, usage.RecordQuery{})
	require.Equal(t, []int64{gn, ha, al2, al1}, ids(own))
	require.False(t, own.HasMore)
	require.Empty(t, own.NextCursor)
	require.Nil(t, own.Total)
	// ... plus the subtree on request. Never team beta, the sibling's row of the
	// same person, or the upstream-admin row.
	require.Equal(t, []int64{gn, ha, dv, al2, al1}, ids(e.page(a.Path, false, a.ID, usage.RecordQuery{Subtree: true})))
	require.Equal(t, []int64{dv}, ids(e.page(a.Path, false, sub.ID, usage.RecordQuery{})))
	require.Equal(t, []int64{dv}, ids(e.page(sub.Path, false, sub.ID, usage.RecordQuery{Subtree: true})))

	// The same person in two teams: each membership's rows under its own team only.
	beta := e.page(b.Path, false, b.ID, usage.RecordQuery{Subtree: true})
	require.Equal(t, []int64{hb, ca}, ids(beta))
	require.Equal(t, []any{hB.ID, "same@x.co", b.ID, "beta", "beta"},
		[]any{beta.Items[0].MemberID, beta.Items[0].MemberEmail, beta.Items[0].TeamID, beta.Items[0].TeamCode, beta.Items[0].TeamName})
	byID := map[int64]usage.Record{}
	for _, r := range own.Items {
		byID[r.ID] = r
	}
	require.Equal(t, []any{hA.ID, a.ID, "alpha", domain.StatusActive}, []any{byID[ha].MemberID, byID[ha].TeamID, byID[ha].TeamCode, byID[ha].MemberStatus})
	require.Equal(t, []any{gone.ID, "gone@x.co", domain.StatusRemoved}, []any{byID[gn].MemberID, byID[gn].MemberEmail, byID[gn].MemberStatus})

	// Outside the actor's scope a team is not found: sibling, parent, root, unknown.
	for name, c := range map[string][2]any{"sibling": {a.Path, b.ID}, "parent": {sub.Path, a.ID}, "root": {a.Path, root.ID}, "unknown": {a.Path, int64(999999)}} {
		for _, subtree := range []bool{false, true} {
			_, err := e.svc.Records(ctx, c[0].(string), false, c[1].(int64), usage.RecordQuery{Start: t0, End: t2, Subtree: subtree})
			require.ErrorIs(t, err, domain.ErrNotFound, name)
		}
	}
	// A member filter never widens the scope.
	for _, m := range []int64{carol.ID, hB.ID, bad.ID, 999999} {
		require.Empty(t, e.page(a.Path, false, a.ID, usage.RecordQuery{Subtree: true, Filter: usage.RecordFilter{MemberID: m}}).Items, "member %d", m)
	}
	require.Empty(t, e.page(a.Path, false, a.ID, usage.RecordQuery{Filter: usage.RecordFilter{MemberID: dave.ID}}).Items, "subtree off")
	// Neither does any other filter: another team's API key, request id or group
	// (and the upstream-admin row's) match nothing, exactly like unknown values.
	var foreign usage.Record
	for _, r := range beta.Items {
		if r.ID == ca {
			foreign = r
		}
	}
	require.Equal(t, "req-other-team", foreign.RequestID)
	adminRow, err := e.svc.Record(ctx, root.Path, true, bd)
	require.NoError(t, err)
	for name, f := range map[string]usage.RecordFilter{
		"api key of another team": {APIKeyID: foreign.APIKeyID}, "request id of another team": {RequestID: foreign.RequestID},
		"group of another team": {GroupID: *foreign.GroupID}, "all three": {APIKeyID: foreign.APIKeyID, RequestID: foreign.RequestID, GroupID: *foreign.GroupID},
		"api key of the admin row": {APIKeyID: adminRow.APIKeyID}, "request id of the admin row": {RequestID: adminRow.RequestID},
		"unknown api key": {APIKeyID: 999999}, "unknown request id": {RequestID: "nope"}, "unknown group": {GroupID: 999999},
	} {
		for _, subtree := range []bool{false, true} {
			p := e.page(a.Path, false, a.ID, usage.RecordQuery{Subtree: subtree, WithTotal: true, Filter: f})
			require.Empty(t, p.Items, name)
			require.EqualValues(t, 0, *p.Total, name)
		}
	}
	require.Equal(t, []int64{ca}, ids(e.page(b.Path, false, b.ID, usage.RecordQuery{Filter: usage.RecordFilter{
		APIKeyID: foreign.APIKeyID, RequestID: foreign.RequestID, GroupID: *foreign.GroupID}})), "the owner's team finds it")
	require.Equal(t, []int64{dv}, ids(e.page(a.Path, false, a.ID, usage.RecordQuery{Subtree: true, Filter: usage.RecordFilter{MemberID: dave.ID}})))

	// The platform admin sees everything, the upstream-admin row included.
	require.Equal(t, []int64{gn, bd, hb, ha, ca, dv, al2, al1}, ids(e.page(root.Path, true, root.ID, usage.RecordQuery{Subtree: true})))
	require.Equal(t, []int64{gn, bd, ha, al2, al1}, ids(e.page(root.Path, true, a.ID, usage.RecordQuery{})))
	require.Equal(t, []int64{bd}, ids(e.page(root.Path, true, a.ID, usage.RecordQuery{Filter: usage.RecordFilter{MemberID: bad.ID}})))

	// One record: the same rules, and everything else is "not found".
	type who struct {
		scope    string
		platform bool
	}
	alphaAdmin, subAdmin, betaAdmin, platform := who{a.Path, false}, who{sub.Path, false}, who{b.Path, false}, who{root.Path, true}
	for _, c := range []struct {
		name string
		w    who
		id   int64
		ok   bool
	}{
		{"own row", alphaAdmin, al1, true}, {"subtree row", alphaAdmin, dv, true}, {"purged member", alphaAdmin, gn, true},
		{"sibling team", alphaAdmin, ca, false}, {"same person other team", alphaAdmin, hb, false},
		{"upstream admin row", alphaAdmin, bd, false}, {"missing", alphaAdmin, 999999, false},
		{"parent team", subAdmin, al1, false}, {"own sub row", subAdmin, dv, true},
		{"beta own", betaAdmin, hb, true}, {"beta other", betaAdmin, ha, false},
		{"platform admin row", platform, bd, true}, {"platform any", platform, ca, true}, {"platform missing", platform, 999999, false},
	} {
		r, err := e.svc.Record(ctx, c.w.scope, c.w.platform, c.id)
		if !c.ok {
			require.ErrorIs(t, err, domain.ErrNotFound, c.name)
			require.Nil(t, r, c.name)
			continue
		}
		require.NoError(t, err, c.name)
		require.Equal(t, c.id, r.ID, c.name)
		require.NotZero(t, r.MemberID, c.name)
	}
	// A usage row of an upstream user that is no member row at all is nobody's.
	stray := e.put(rec{native: e.native(ctx, "stray@native.test")})
	_, err = e.svc.Record(ctx, root.Path, true, stray)
	require.ErrorIs(t, err, domain.ErrNotFound)
	require.NotContains(t, ids(e.page(root.Path, true, root.ID, usage.RecordQuery{Subtree: true})), stray)
}

func recordFieldsAndFilters(t *testing.T) {
	e := newEnv(t)
	root := e.team(0, "")
	a := e.team(root.ID, "alpha")
	alice, bob := e.first(a.ID, "alice@x.co"), e.first(a.ID, "bob@x.co")
	g1, g2 := e.group("g-one"), e.group("g-two")
	k1, k2 := e.key(alice.NativeUserID, "laptop"), e.key(bob.NativeUserID, "ci")

	r1 := e.put(rec{native: alice.NativeUserID, key: k1, at: t1, model: "billing-model", requested: "claude-x", reqID: "req-one",
		in: 100, out: 10, cc: 5, cr: 1, cost: 2, group: g1, stream: true, reqType: 2, billing: 0})
	r2 := e.put(rec{native: alice.NativeUserID, key: k1, at: t1.Add(time.Minute), model: "gpt-y", reqID: "client:req-two",
		group: g2, reqType: 1, billing: 1, cost: 1})
	r3 := e.put(rec{native: bob.NativeUserID, key: k2, at: t1.Add(2 * time.Minute), model: "gpt-y", stream: true, reqType: 0}) // legacy row
	r4 := e.put(rec{native: bob.NativeUserID, key: k2, at: t1.Add(3 * time.Minute), model: "claude-x", reqType: 3, group: g1})

	list := func(f usage.RecordFilter) []int64 {
		return ids(e.page(a.Path, false, a.ID, usage.RecordQuery{Filter: f}))
	}
	yes, no := true, false
	sub, bal := int8(1), int8(0)
	require.Equal(t, []int64{r4, r3, r2, r1}, list(usage.RecordFilter{}))
	require.Equal(t, []int64{r2, r1}, list(usage.RecordFilter{MemberID: alice.ID}))
	require.Equal(t, []int64{r4, r3}, list(usage.RecordFilter{APIKeyID: k2}))
	require.Equal(t, []int64{r4, r1}, list(usage.RecordFilter{GroupID: g1}))
	require.Equal(t, []int64{r4, r1}, list(usage.RecordFilter{Model: "claude-x"}), "the requested model, not the stored billing model")
	require.Empty(t, list(usage.RecordFilter{Model: "billing-model"}))
	require.Empty(t, list(usage.RecordFilter{Model: "secret-upstream-model"}))
	require.Equal(t, []int64{r3, r2}, list(usage.RecordFilter{Model: "gpt-y"}))
	require.Equal(t, []int64{r4, r3, r1}, list(usage.RecordFilter{Stream: &yes}), "stream, legacy stream and ws")
	require.Equal(t, []int64{r2}, list(usage.RecordFilter{Stream: &no}))
	require.Equal(t, []int64{r2}, list(usage.RecordFilter{BillingType: &sub}))
	require.Equal(t, []int64{r4, r3, r1}, list(usage.RecordFilter{BillingType: &bal}))
	require.Equal(t, []int64{r1}, list(usage.RecordFilter{RequestID: "req-one"}))
	require.Empty(t, list(usage.RecordFilter{RequestID: "req-on"}), "exact match")
	require.Empty(t, list(usage.RecordFilter{RequestID: "req-%"}))
	require.Equal(t, []int64{r2}, list(usage.RecordFilter{RequestID: "req-two"}), "the bare id finds the client: form")
	require.Equal(t, []int64{r2}, list(usage.RecordFilter{RequestID: "client:req-two"}))
	require.Empty(t, list(usage.RecordFilter{RequestID: "client:req-one"}), "the prefix is only ever added")
	require.Empty(t, list(usage.RecordFilter{RequestID: "req-tw"}), "still exact")
	require.Equal(t, []int64{r1}, list(usage.RecordFilter{MemberID: alice.ID, GroupID: g1, Model: "claude-x", Stream: &yes, APIKeyID: k1}))
	require.Empty(t, list(usage.RecordFilter{MemberID: alice.ID, APIKeyID: k2}))
	// The range is part of every query.
	require.Equal(t, []int64{r2}, ids(e.page(a.Path, false, a.ID, usage.RecordQuery{Start: t1.Add(time.Minute), End: t1.Add(2 * time.Minute)})))

	// The row as shown.
	got, err := e.svc.Record(context.Background(), a.Path, false, r1)
	require.NoError(t, err)
	stream, dur, first := "stream", int64(1234), int64(56)
	ip, ua := "203.0.113.9", "curl/8"
	require.Equal(t, &usage.Record{
		ID: r1, RequestID: "req-one", CreatedAt: t1, Model: "claude-x", GroupID: &g1, GroupName: "g-one", APIKeyID: k1, APIKeyName: "laptop",
		InputTokens: 100, OutputTokens: 10, CacheCreationTokens: 5, CacheReadTokens: 1, TotalTokens: 116,
		InputCost: 0.5, OutputCost: 1, TotalCost: 2, ActualCost: 2, RateMultiplier: 1.5,
		RequestType: stream, Stream: true, DurationMs: &dur, FirstTokenMs: &first, IPAddress: &ip, UserAgent: &ua,
		MemberID: alice.ID, MemberEmail: "alice@x.co", MemberStatus: domain.StatusActive, TeamID: a.ID, TeamCode: "alpha", TeamName: "alpha",
	}, usage.StripForTest(got))
	// The listing carries the same view.
	all := e.page(a.Path, false, a.ID, usage.RecordQuery{})
	require.Equal(t, usage.StripForTest(got), usage.StripForTest(&all.Items[3]))
	types := map[int64][2]any{}
	for _, r := range all.Items {
		types[r.ID] = [2]any{r.RequestType, r.Stream}
	}
	require.Equal(t, map[int64][2]any{r1: {"stream", true}, r2: {"sync", false}, r3: {"stream", true}, r4: {"ws_v2", true}}, types)

	// The optional total counts the filtered set.
	p := e.page(a.Path, false, a.ID, usage.RecordQuery{WithTotal: true, PageSize: 1, Filter: usage.RecordFilter{Stream: &yes}})
	require.Len(t, p.Items, 1)
	require.True(t, p.HasMore)
	require.NotNil(t, p.Total)
	require.EqualValues(t, 3, *p.Total)
	require.False(t, p.TotalTimedOut)
	empty := e.page(a.Path, false, a.ID, usage.RecordQuery{WithTotal: true, Filter: usage.RecordFilter{MemberID: 999999}})
	require.EqualValues(t, 0, *empty.Total)
}

func recordsKeysetPaging(t *testing.T) {
	e := newEnv(t)
	root := e.team(0, "")
	a := e.team(root.ID, "alpha")
	alice, bob := e.first(a.ID, "alice@x.co"), e.first(a.ID, "bob@x.co")
	same := t1.Add(time.Hour)
	// Four rows share one timestamp across two members; two are older, one newer.
	var want []int64
	want = append(want, e.put(rec{native: alice.NativeUserID, at: t1}))
	want = append(want, e.put(rec{native: bob.NativeUserID, at: t1.Add(time.Microsecond)}))
	for i := 0; i < 4; i++ {
		n := alice.NativeUserID
		if i%2 == 1 {
			n = bob.NativeUserID
		}
		want = append(want, e.put(rec{native: n, at: same}))
	}
	want = append(want, e.put(rec{native: bob.NativeUserID, at: same.Add(time.Hour)}))
	desc := make([]int64, len(want))
	for i, id := range want {
		desc[len(want)-1-i] = id // insertion order is (created_at, id) ascending
	}

	walk := func(asc bool, size int, between func(page int)) []int64 {
		var got []int64
		cur := ""
		for page := 1; ; page++ {
			p := e.page(a.Path, false, a.ID, usage.RecordQuery{Asc: asc, Cursor: cur, PageSize: size})
			require.LessOrEqual(t, len(p.Items), size)
			require.Equal(t, size, p.PageSize)
			got = append(got, ids(p)...)
			require.Equal(t, p.HasMore, p.NextCursor != "")
			if !p.HasMore {
				return got
			}
			require.Len(t, p.Items, size)
			cur = p.NextCursor
			if between != nil {
				between(page)
			}
			require.Less(t, page, 50)
		}
	}
	for _, size := range []int{1, 2, 3, 7, 100} {
		require.Equal(t, desc, walk(false, size, nil), "desc, page size %d", size)
		require.Equal(t, want, walk(true, size, nil), "asc, page size %d", size)
	}

	// Rows inserted between pages: a newer one never shifts the pages, one with the
	// boundary's own timestamp is not repeated or skipped, an older one comes last.
	var older int64
	got := walk(false, 2, func(page int) {
		if page != 2 { // after page 2 the cursor sits inside the equal timestamps
			return
		}
		e.put(rec{native: alice.NativeUserID, at: same.Add(2 * time.Hour)})
		e.put(rec{native: alice.NativeUserID, at: same})
		older = e.put(rec{native: bob.NativeUserID, at: t1.Add(-time.Minute)})
	})
	require.Equal(t, append(append([]int64{}, desc...), older), got)

	// Cursors are opaque, bound to their sort order, and validated.
	first := e.page(a.Path, false, a.ID, usage.RecordQuery{PageSize: 2})
	for _, c := range []usage.RecordQuery{
		{Cursor: first.NextCursor, Asc: true}, {Cursor: "not-a-cursor"}, {Cursor: "ZA"}, {Cursor: "ZDEuMA"}, {Cursor: "!!"},
	} {
		c.Start, c.End = t0, t2
		_, err := e.svc.Records(context.Background(), a.Path, false, a.ID, c)
		require.ErrorIs(t, err, usage.ErrInvalidCursor, c.Cursor)
	}
	// Page size bounds.
	require.Equal(t, usage.DefaultRecordPageSize, e.page(a.Path, false, a.ID, usage.RecordQuery{}).PageSize)
	require.Equal(t, usage.MaxRecordPageSize, e.page(a.Path, false, a.ID, usage.RecordQuery{PageSize: 5000}).PageSize)
}

// More ids than one chunk: the per-chunk pages are merged into one ordering.
func recordsAcrossChunks(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	root := e.team(0, "")
	n := usage.ChunkSize + 37
	key := e.key(e.native(ctx, "keyowner@native.test"), "k")
	_, err := e.db.Exec(`
WITH nu AS (INSERT INTO gatex_gateway_users (email, password_hash) SELECT 'c'||g||'@n.test','x' FROM generate_series(1,$1::int) g RETURNING id, email),
gu AS (INSERT INTO gatex_users (email, password_hash) SELECT 'c'||g||'@x.test','h' FROM generate_series(1,$1::int) g RETURNING id, email),
mm AS (INSERT INTO gatex_members (gatex_user_id, team_id, role, native_user_id)
  SELECT gu.id, $2, 'team_member', nu.id FROM nu JOIN gu ON split_part(gu.email,'@',1) = split_part(nu.email,'@',1) RETURNING native_user_id)
INSERT INTO usage_logs (user_id, api_key_id, account_id, request_id, model, actual_cost, total_cost, created_at)
SELECT native_user_id, $3, $4, 'chunk-'||native_user_id, 'm', 0.5, 0.5, $5::timestamptz + (native_user_id % 97) * interval '1 second' FROM mm`,
		n, root.ID, key, e.acct, t1)
	require.NoError(t, err)

	var got []usage.Record
	cur := ""
	for {
		p := e.page(root.Path, true, root.ID, usage.RecordQuery{Cursor: cur, PageSize: 100, WithTotal: cur == ""})
		if cur == "" {
			require.EqualValues(t, n, *p.Total)
		}
		got = append(got, p.Items...)
		if !p.HasMore {
			break
		}
		cur = p.NextCursor
	}
	require.Len(t, got, n)
	seen := map[int64]bool{}
	for i, r := range got {
		require.False(t, seen[r.ID])
		seen[r.ID] = true
		require.NotZero(t, r.MemberID)
		if i > 0 {
			prev := got[i-1]
			require.True(t, prev.CreatedAt.After(r.CreatedAt) || (prev.CreatedAt.Equal(r.CreatedAt) && prev.ID > r.ID), "row %d out of order", i)
		}
	}
}

func TestRecordAndTrendRangeValidation(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	root := e.team(0, "")
	type call func(start, end time.Time) error
	calls := map[string]call{
		"records": func(s, en time.Time) error {
			_, err := e.svc.Records(ctx, root.Path, true, root.ID, usage.RecordQuery{Start: s, End: en})
			return err
		},
		"trend": func(s, en time.Time) error {
			_, err := e.svc.Trend(ctx, root.Path, true, root.ID, false, s, en, usage.GranularityDay, time.UTC)
			return err
		},
		"models": func(s, en time.Time) error {
			_, err := e.svc.Models(ctx, root.Path, true, root.ID, false, s, en)
			return err
		},
	}
	for name, do := range calls {
		require.ErrorIs(t, do(time.Time{}, time.Time{}), usage.ErrInvalidRange, name)
		require.ErrorIs(t, do(t2, t0), usage.ErrInvalidRange, name)
		require.ErrorIs(t, do(t0, t0), usage.ErrInvalidRange, name)
		require.ErrorIs(t, do(t0, t0.Add(usage.MaxRange+time.Second)), usage.ErrRangeTooLarge, name)
		require.NoError(t, do(t0, t0.Add(usage.MaxRange)), name)
	}
	hour := func(d time.Duration) error {
		_, err := e.svc.Trend(ctx, root.Path, true, root.ID, false, t0, t0.Add(d), usage.GranularityHour, time.UTC)
		return err
	}
	require.NoError(t, hour(usage.MaxHourlyRange))
	require.ErrorIs(t, hour(usage.MaxHourlyRange+time.Second), usage.ErrHourlyRangeTooLarge)
	_, err := e.svc.Trend(ctx, root.Path, true, root.ID, false, t0, t2, "week", time.UTC)
	require.Error(t, err)
	// Scope applies before anything is read.
	a, b := e.team(root.ID, "alpha"), e.team(root.ID, "beta")
	_, err = e.svc.Trend(ctx, a.Path, false, b.ID, true, t0, t2, usage.GranularityDay, time.UTC)
	require.ErrorIs(t, err, domain.ErrNotFound)
	_, err = e.svc.Models(ctx, a.Path, false, b.ID, true, t0, t2)
	require.ErrorIs(t, err, domain.ErrNotFound)
}

// The sums of the trend and of the model split equal TeamUsage's totals for the
// same team, subtree flag, caller and range.
func TestTrendAndModelsAddUpToTeamUsage(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	root := e.team(0, "")
	a, b := e.team(root.ID, "alpha"), e.team(root.ID, "beta")
	sub := e.team(a.ID, "sub")
	alice, dave, carol := e.first(a.ID, "alice@x.co"), e.first(sub.ID, "dave@x.co"), e.first(b.ID, "carol@x.co")
	bad, gone := e.first(a.ID, "bad@x.co"), e.first(sub.ID, "gone@x.co")

	seed := []rec{
		{native: alice.NativeUserID, at: t0, requested: "claude-x", model: "bill", in: 100, out: 10, cc: 5, cr: 1, cost: 1.25}, // == start
		{native: alice.NativeUserID, at: t1, model: "gpt-y", in: 200, out: 20, cr: 2, cost: 0.3},
		{native: alice.NativeUserID, at: t1.Add(90 * time.Minute), model: "gpt-y", in: 7, out: 3, cost: 0}, // failed: a request, no cost
		{native: alice.NativeUserID, at: t2, model: "gpt-y", in: 999, cost: 9},                             // == end: excluded
		{native: alice.NativeUserID, at: t0.Add(-time.Second), model: "gpt-y", in: 999, cost: 9},           // before
		{native: dave.NativeUserID, at: t1.Add(26 * time.Hour), requested: "claude-x", in: 50, out: 5, cc: 1, cr: 1, cost: 0.1},
		{native: dave.NativeUserID, at: t1.Add(27 * time.Hour), model: "o-z", in: 1, out: 1, cost: 0.07},
		{native: carol.NativeUserID, at: t1, model: "gpt-y", in: 1000, out: 100, cc: 10, cr: 1, cost: 5},
		{native: bad.NativeUserID, at: t1, model: "admin-only", in: 900, out: 90, cc: 9, cr: 9, cost: 10},
		{native: gone.NativeUserID, at: t1.Add(3 * time.Hour), model: "o-z", in: 40, out: 4, cc: 2, cr: 2, cost: 0.6},
	}
	for _, r := range seed {
		e.put(r)
	}
	e.tamper(bad.NativeUserID)
	_, err := e.st.RemoveMember(ctx, gone.ID)
	require.NoError(t, err)
	require.NoError(t, e.st.MarkMemberDeleted(ctx, gone.ID))

	kolkata, err := time.LoadLocation("Asia/Kolkata")
	require.NoError(t, err)
	cases := 0
	for _, c := range []struct {
		name     string
		scope    string
		platform bool
		team     int64
	}{
		{"alpha admin", a.Path, false, a.ID}, {"alpha admin on sub", a.Path, false, sub.ID}, {"beta admin", b.Path, false, b.ID},
		{"platform on alpha", root.Path, true, a.ID}, {"platform on root", root.Path, true, root.ID},
	} {
		for _, subtree := range []bool{false, true} {
			for _, rng := range [][2]time.Time{{t0, t2}, {t1, t1.Add(30 * time.Hour)}, {t0.Add(time.Minute), t1.Add(91 * time.Minute)}} {
				name := fmt.Sprintf("%s subtree=%v %s", c.name, subtree, rng[1].Sub(rng[0]))
				tu, err := e.svc.TeamUsage(ctx, c.scope, c.platform, c.team, subtree, rng[0], rng[1])
				require.NoError(t, err, name)
				check := func(kind string, got usage.Totals, parts []usage.Totals) {
					require.Equal(t, tu.Metrics, got.Metrics, "%s %s: requests and tokens", name, kind)
					require.InDelta(t, tu.TotalCost, got.Cost, 1e-9, "%s %s: cost", name, kind)
					var sum usage.Totals
					for _, p := range parts {
						sum.Requests += p.Requests
						sum.InputTokens += p.InputTokens
						sum.OutputTokens += p.OutputTokens
						sum.CacheCreationTokens += p.CacheCreationTokens
						sum.CacheReadTokens += p.CacheReadTokens
						sum.TotalTokens += p.TotalTokens
						sum.Cost += p.Cost
						require.Equal(t, p.InputTokens+p.OutputTokens+p.CacheCreationTokens+p.CacheReadTokens, p.TotalTokens)
					}
					require.Equal(t, tu.Metrics, sum.Metrics, "%s %s: the parts add up", name, kind)
					require.InDelta(t, tu.TotalCost, sum.Cost, 1e-9, "%s %s: the parts add up", name, kind)
				}
				for _, g := range []string{usage.GranularityDay, usage.GranularityHour} {
					for _, loc := range []*time.Location{time.UTC, kolkata} {
						tr, err := e.svc.Trend(ctx, c.scope, c.platform, c.team, subtree, rng[0], rng[1], g, loc)
						require.NoError(t, err, name)
						parts := make([]usage.Totals, len(tr.Buckets))
						for i, bk := range tr.Buckets {
							parts[i] = bk.Totals
						}
						check("trend/"+g+"/"+loc.String(), tr.Totals, parts)
					}
				}
				md, err := e.svc.Models(ctx, c.scope, c.platform, c.team, subtree, rng[0], rng[1])
				require.NoError(t, err, name)
				parts := make([]usage.Totals, len(md.Models))
				for i, m := range md.Models {
					parts[i] = m.Totals
					if i > 0 {
						require.GreaterOrEqual(t, md.Models[i-1].Cost, m.Cost, "%s: sorted by cost", name)
					}
				}
				check("models", md.Totals, parts)
				cases++
			}
		}
	}
	require.Equal(t, 30, cases)

	// The totals are not trivially zero, and the split is the expected one.
	md, err := e.svc.Models(ctx, a.Path, false, a.ID, true, t0, t2)
	require.NoError(t, err)
	type line struct {
		model    string
		requests int64
		tokens   int64
		cost     float64
	}
	got := []line{}
	for _, m := range md.Models {
		got = append(got, line{m.Model, m.Requests, m.TotalTokens, m.Cost})
	}
	require.Len(t, got, 3)
	require.Equal(t, "claude-x", got[0].model, "the requested model names the row; the billing model never shows")
	require.Equal(t, int64(2), got[0].requests)
	require.Equal(t, int64(116+57), got[0].tokens)
	require.InDelta(t, 1.35, got[0].cost, 1e-9)
	require.Equal(t, []any{"o-z", int64(2)}, []any{got[1].model, got[1].requests})
	require.InDelta(t, 0.67, got[1].cost, 1e-9)
	require.Equal(t, []any{"gpt-y", int64(2), int64(232)}, []any{got[2].model, got[2].requests, got[2].tokens})
	require.InDelta(t, 0.3, got[2].cost, 1e-9)
	for _, m := range md.Models {
		require.NotEqual(t, "admin-only", m.Model)
		require.NotEqual(t, "bill", m.Model)
	}
}

func TestTrendBucketsAreZeroFilledAndZoned(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	root := e.team(0, "")
	m := e.first(root.ID, "m@x.co")
	day := time.Date(2026, 3, 10, 0, 0, 0, 0, time.UTC)
	// 20:00 UTC on the 10th is 01:30 on the 11th in Kolkata (+05:30).
	e.put(rec{native: m.NativeUserID, at: day.Add(20 * time.Hour), in: 10, cost: 1})
	e.put(rec{native: m.NativeUserID, at: day.Add(20*time.Hour + 20*time.Minute), in: 5, cost: 0})
	e.put(rec{native: m.NativeUserID, at: day.Add(50 * time.Hour), in: 3, cost: 2})

	start, end := day, day.AddDate(0, 0, 4)
	utc, err := e.svc.Trend(ctx, root.Path, true, root.ID, false, start, end, usage.GranularityDay, time.UTC)
	require.NoError(t, err)
	require.Equal(t, "day", utc.Granularity)
	require.Equal(t, "UTC", utc.Timezone)
	type b struct {
		start    string
		requests int64
		in       int64
		cost     float64
	}
	view := func(tr *usage.TrendResult) []b {
		out := []b{}
		for _, x := range tr.Buckets {
			out = append(out, b{x.Start.Format(time.RFC3339), x.Requests, x.InputTokens, x.Cost})
		}
		return out
	}
	require.Equal(t, []b{
		{"2026-03-10T00:00:00Z", 2, 15, 1}, {"2026-03-11T00:00:00Z", 0, 0, 0},
		{"2026-03-12T00:00:00Z", 1, 3, 2}, {"2026-03-13T00:00:00Z", 0, 0, 0},
	}, view(utc))

	kolkata, err := time.LoadLocation("Asia/Kolkata")
	require.NoError(t, err)
	ks := time.Date(2026, 3, 10, 0, 0, 0, 0, kolkata)
	ist, err := e.svc.Trend(ctx, root.Path, true, root.ID, false, ks, ks.AddDate(0, 0, 3), usage.GranularityDay, kolkata)
	require.NoError(t, err)
	require.Equal(t, "Asia/Kolkata", ist.Timezone)
	require.Equal(t, []b{
		{"2026-03-10T00:00:00+05:30", 0, 0, 0}, {"2026-03-11T00:00:00+05:30", 2, 15, 1}, {"2026-03-12T00:00:00+05:30", 1, 3, 2},
	}, view(ist))

	// Hours: whole wall-clock hours of the zone, zero-filled; a range that starts
	// mid-hour still gets that hour's bucket, counting only rows inside the range.
	hs := day.Add(19*time.Hour + 45*time.Minute)
	hr, err := e.svc.Trend(ctx, root.Path, true, root.ID, false, hs, hs.Add(3*time.Hour), usage.GranularityHour, kolkata)
	require.NoError(t, err)
	require.Equal(t, []b{
		{"2026-03-11T01:00:00+05:30", 2, 15, 1}, {"2026-03-11T02:00:00+05:30", 0, 0, 0},
		{"2026-03-11T03:00:00+05:30", 0, 0, 0}, {"2026-03-11T04:00:00+05:30", 0, 0, 0},
	}, view(hr))
	full, err := e.svc.Trend(ctx, root.Path, true, root.ID, false, day, day.Add(usage.MaxHourlyRange), usage.GranularityHour, time.UTC)
	require.NoError(t, err)
	require.Len(t, full.Buckets, 7*24)
	require.EqualValues(t, 3, full.Totals.Requests)

	// A day with a DST change is one bucket of 23 hours.
	berlin, err := time.LoadLocation("Europe/Berlin")
	require.NoError(t, err)
	bs := time.Date(2026, 3, 28, 0, 0, 0, 0, berlin)
	e.put(rec{native: m.NativeUserID, at: time.Date(2026, 3, 29, 23, 30, 0, 0, berlin), in: 1})
	dst, err := e.svc.Trend(ctx, root.Path, true, root.ID, false, bs, bs.AddDate(0, 0, 3), usage.GranularityDay, berlin)
	require.NoError(t, err)
	require.Equal(t, []b{
		{"2026-03-28T00:00:00+01:00", 0, 0, 0}, {"2026-03-29T00:00:00+01:00", 1, 1, 0}, {"2026-03-30T00:00:00+02:00", 0, 0, 0},
	}, view(dst))
}

// Every usage read is bounded. A query that cannot finish (here: usage_logs is
// locked by another session) ends as ErrQueryTimeout shortly after the limit; a
// count that cannot finish costs only the total.
func TestUsageQueriesAreBounded(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	root := e.team(0, "")
	m := e.first(root.ID, "m@x.co")
	id := e.put(rec{native: m.NativeUserID})
	q := usage.RecordQuery{Start: t0, End: t2, WithTotal: true}

	// The count alone runs out of time: the page is still returned.
	restore := usage.SetTimeoutsForTest(5*time.Second, time.Nanosecond)
	p, err := e.svc.Records(ctx, root.Path, true, root.ID, q)
	restore()
	require.NoError(t, err)
	require.Equal(t, []int64{id}, ids(p))
	require.True(t, p.TotalTimedOut)
	require.Nil(t, p.Total)

	lock, err := e.db.Begin()
	require.NoError(t, err)
	t.Cleanup(func() { _ = lock.Rollback() })
	_, err = lock.Exec(`LOCK TABLE usage_logs IN ACCESS EXCLUSIVE MODE`)
	require.NoError(t, err)

	// The same through the server-side statement timeout: the page (first
	// transaction) cannot run either now, so this is the page's own error ...
	defer usage.SetTimeoutsForTest(300*time.Millisecond, 300*time.Millisecond)()
	calls := map[string]func(ctx context.Context) error{
		"records": func(ctx context.Context) error {
			_, err := e.svc.Records(ctx, root.Path, true, root.ID, q)
			return err
		},
		"record": func(ctx context.Context) error {
			_, err := e.svc.Record(ctx, root.Path, true, id)
			return err
		},
		"trend": func(ctx context.Context) error {
			_, err := e.svc.Trend(ctx, root.Path, true, root.ID, true, t0, t2, usage.GranularityDay, time.UTC)
			return err
		},
		"models": func(ctx context.Context) error {
			_, err := e.svc.Models(ctx, root.Path, true, root.ID, true, t0, t2)
			return err
		},
	}
	for name, call := range calls {
		began := time.Now()
		err := call(ctx)
		require.ErrorIs(t, err, usage.ErrQueryTimeout, name)
		require.NotErrorIs(t, err, context.DeadlineExceeded, "%s: the cause is not part of the chain", name)
		require.Less(t, time.Since(began), 3*time.Second, name)
		require.GreaterOrEqual(t, time.Since(began), 250*time.Millisecond, name)
	}
	// ... while a caller that gives up keeps its own error.
	gone, cancel := context.WithTimeout(ctx, 50*time.Millisecond)
	defer cancel()
	err = calls["records"](gone)
	require.Error(t, err)
	require.NotErrorIs(t, err, usage.ErrQueryTimeout)

	// With the lock gone everything answers again, total included.
	require.NoError(t, lock.Rollback())
	p, err = e.svc.Records(ctx, root.Path, true, root.ID, q)
	require.NoError(t, err)
	require.EqualValues(t, 1, *p.Total)
	for name, call := range calls {
		require.NoError(t, call(ctx), name)
	}
}

// Hourly buckets follow the wall clock bucket by bucket, also where the offset
// changes by half an hour (Australia/Lord_Howe: +10:30 <-> +11:00).
func TestTrendHourlyBucketsAcrossHalfHourShift(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	root := e.team(0, "")
	m := e.first(root.ID, "m@x.co")
	lh, err := time.LoadLocation("Australia/Lord_Howe")
	require.NoError(t, err)
	std, dst := time.FixedZone("std", 10*3600+1800), time.FixedZone("dst", 11*3600)
	at := func(day, hour, min int, month time.Month, zone *time.Location) time.Time {
		return time.Date(2026, month, day, hour, min, 0, 0, zone)
	}
	type b struct {
		start    string
		requests int64
	}
	view := func(start, end time.Time) []b {
		tr, err := e.svc.Trend(ctx, root.Path, true, root.ID, false, start, end, usage.GranularityHour, lh)
		require.NoError(t, err)
		out := []b{}
		for i, x := range tr.Buckets {
			out = append(out, b{x.Start.Format(time.RFC3339), x.Requests})
			if i > 0 {
				require.True(t, x.Start.After(tr.Buckets[i-1].Start))
			}
			if x.Start.After(start) {
				_, min, sec := x.Start.Clock()
				zs, _ := x.Start.ZoneBounds()
				require.True(t, (min == 0 && sec == 0) || x.Start.Equal(zs), "bucket %s starts on the hour or at the change", x.Start)
			}
		}
		return out
	}

	// Clocks forward, 4 Oct 2026: 02:00 +10:30 becomes 02:30 +11:00.
	e.put(rec{native: m.NativeUserID, at: at(4, 1, 45, time.October, std)})
	e.put(rec{native: m.NativeUserID, at: at(4, 2, 40, time.October, dst)})
	e.put(rec{native: m.NativeUserID, at: at(4, 3, 10, time.October, dst)})
	e.put(rec{native: m.NativeUserID, at: at(4, 3, 59, time.October, dst)})
	from := at(4, 0, 0, time.October, std)
	require.Equal(t, []b{
		{"2026-10-04T00:00:00+10:30", 0}, {"2026-10-04T01:00:00+10:30", 1}, {"2026-10-04T02:30:00+11:00", 1},
		{"2026-10-04T03:00:00+11:00", 2}, {"2026-10-04T04:00:00+11:00", 0}, {"2026-10-04T05:00:00+11:00", 0},
	}, view(from, from.Add(5*time.Hour)))

	// Clocks back, 5 Apr 2026: 02:00 +11:00 becomes 01:30 +10:30, so the hour
	// "01" lasts 90 minutes and stays one bucket.
	e.put(rec{native: m.NativeUserID, at: at(5, 1, 45, time.April, dst)})
	e.put(rec{native: m.NativeUserID, at: at(5, 1, 45, time.April, std)})
	e.put(rec{native: m.NativeUserID, at: at(5, 2, 5, time.April, std)})
	from = at(5, 0, 0, time.April, dst)
	back := []b{
		{"2026-04-05T00:00:00+11:00", 0}, {"2026-04-05T01:00:00+11:00", 2}, {"2026-04-05T02:00:00+10:30", 1}, {"2026-04-05T03:00:00+10:30", 0},
	}
	require.Equal(t, back, view(from, from.Add(4*time.Hour)))
	// A range that begins inside that long hour, after the change, gets the same bucket.
	require.Equal(t, []b{{"2026-04-05T01:00:00+11:00", 1}, {"2026-04-05T02:00:00+10:30", 1}},
		view(at(5, 1, 40, time.April, std), at(5, 2, 30, time.April, std)))
	// A week across the change stays aligned to the end.
	week := view(at(1, 0, 0, time.April, dst), at(1, 0, 0, time.April, dst).Add(usage.MaxHourlyRange))
	require.Len(t, week, 7*24, "167 full buckets (one is 90 minutes long) and the half hour left at the end")
	require.Equal(t, "2026-04-07T23:00:00+10:30", week[len(week)-1].start)
}

// TestMeasureRecordPages is a measurement, not a regression test (GATEX_MEASURE=1):
// 2,000 member rows with 500 usage rows each over ~35 days (1M rows) plus 1M rows
// of 2,000 other users, then EXPLAIN ANALYZE of the first page of 500 ids.
func TestMeasureRecordPages(t *testing.T) {
	if os.Getenv("GATEX_MEASURE") == "" {
		t.Skip("set GATEX_MEASURE=1")
	}
	e := newEnv(t)
	ctx := context.Background()
	root := e.team(0, "")
	_, err := e.db.Exec(`INSERT INTO gatex_gateway_users (email, password_hash) SELECT 'm'||g||'@n.test','x' FROM generate_series(1,4000) g`)
	require.NoError(t, err)
	_, err = e.db.Exec(`
WITH gu AS (INSERT INTO gatex_users (email, password_hash) SELECT 'm'||g||'@x.test','h' FROM generate_series(1,2000) g RETURNING id, email)
INSERT INTO gatex_members (gatex_user_id, team_id, role, native_user_id)
SELECT gu.id, $1, 'team_member', u.id FROM gu JOIN gatex_gateway_users u ON split_part(u.email,'@',1) = split_part(gu.email,'@',1)`, root.ID)
	require.NoError(t, err)
	var key int64
	require.NoError(t, e.db.QueryRow(`INSERT INTO api_keys (user_id, key, name) SELECT id,'sk-measure','k' FROM gatex_gateway_users LIMIT 1 RETURNING id`).Scan(&key))
	_, err = e.db.Exec(`
INSERT INTO usage_logs (user_id, api_key_id, account_id, request_id, model, input_tokens, output_tokens, actual_cost, total_cost, created_at)
SELECT u.id, $1, $2, 'r'||u.id||'-'||g, 'm'||(g % 5), 100, 10, 0.01, 0.01, NOW() - (g * 100 + u.id % 100 || ' minutes')::interval
FROM (SELECT id FROM gatex_gateway_users WHERE email LIKE 'm%@n.test') u, generate_series(1, 500) g`, key, e.acct)
	require.NoError(t, err)
	_, err = e.db.Exec(`ANALYZE usage_logs`)
	require.NoError(t, err)
	var n int
	require.NoError(t, e.db.QueryRow(`SELECT COUNT(*) FROM usage_logs`).Scan(&n))
	t.Logf("seeded %d usage_logs rows", n)
	irows, err := e.db.Query(`SELECT indexname, indexdef FROM pg_indexes WHERE tablename = 'usage_logs' AND indexdef LIKE '%(user_id%' ORDER BY 1`)
	require.NoError(t, err)
	for irows.Next() {
		var name, def string
		require.NoError(t, irows.Scan(&name, &def))
		t.Logf("index %s: %s", name, def)
	}
	require.NoError(t, irows.Close())

	end := time.Now()
	start := end.Add(-30 * 24 * time.Hour)
	for _, c := range []struct {
		name string
		q    usage.RecordQuery
	}{
		{"first page, 2000 ids", usage.RecordQuery{PageSize: 100}},
		{"first page + total", usage.RecordQuery{PageSize: 100, WithTotal: true}},
		{"model filter", usage.RecordQuery{PageSize: 100, Filter: usage.RecordFilter{Model: "m3"}}},
	} {
		c.q.Start, c.q.End, c.q.Subtree = start, end, true
		for i := 0; i < 3; i++ {
			began := time.Now()
			p, err := e.svc.Records(ctx, root.Path, true, root.ID, c.q)
			require.NoError(t, err)
			t.Logf("%s run %d: %s (%d rows, total=%v timed_out=%v)", c.name, i+1, time.Since(began).Round(time.Millisecond), len(p.Items), p.Total, p.TotalTimedOut)
		}
	}
	// Deep page: walk 20 pages and time the last.
	cur := ""
	var last time.Duration
	for i := 0; i < 20; i++ {
		began := time.Now()
		p, err := e.svc.Records(ctx, root.Path, true, root.ID, usage.RecordQuery{Start: start, End: end, Subtree: true, PageSize: 100, Cursor: cur})
		require.NoError(t, err)
		last, cur = time.Since(began), p.NextCursor
	}
	t.Logf("page 20: %s", last.Round(time.Millisecond))

	all, err := e.st.ListNativeUserIDsByScope(ctx, root.Path)
	require.NoError(t, err)
	explain := func(label, query string, args ...any) {
		rows, err := e.db.Query(`EXPLAIN (ANALYZE, BUFFERS, COSTS OFF) `+query, args...)
		require.NoError(t, err)
		defer func() { _ = rows.Close() }()
		for rows.Next() {
			var l string
			require.NoError(t, rows.Scan(&l))
			if len(l) > 200 {
				l = l[:200] + "..."
			}
			t.Log(label + ": " + l)
		}
	}
	// Both query forms, for many ids (a large share of the table) and for few.
	for _, n := range []int{usage.ChunkSize, 20, 1} {
		for _, lateral := range []bool{true, false} {
			query, args := usage.PageQueryForTest(usage.RecordFilter{}, start, end, 101, lateral)
			args[0] = pq.Array(all[:n])
			form := "single-scan"
			if lateral {
				form = "per-id"
			}
			explain(fmt.Sprintf("EXPLAIN %s, %d ids", form, n), query, args...)
		}
	}
}
