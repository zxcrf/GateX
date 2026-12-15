//go:build integration

package teamsvc_test

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"golang.org/x/crypto/bcrypt"

	"github.com/Wei-Shaw/sub2api/internal/gatex/domain"
	"github.com/Wei-Shaw/sub2api/internal/gatex/store"
	"github.com/Wei-Shaw/sub2api/internal/gatex/teamsvc"
	"github.com/Wei-Shaw/sub2api/internal/service"
)

// keyEnv: root > aa > aa1, root > bb.
//
//	aa: adm (admin), al, same (also in bb), bad (upstream-admin row), gone (removed)
//	aa1: dv            bb: admB (admin), ca, same
type keyEnv struct {
	*env
	a, a1, b                         *domain.Team
	adm, al, dv, ca, admB, bad, gone *domain.MemberDetail
	sameA, sameB                     *domain.MemberDetail
	raw                              map[int64]string // key id -> raw key value
}

func newKeyEnv(t *testing.T) *keyEnv {
	e := newEnv(t)
	k := &keyEnv{env: e, raw: map[int64]string{}}
	k.a, k.b = e.team(e.root, "aa"), e.team(e.root, "bb")
	k.a1 = e.team(k.a, "aa1")
	_, k.adm = e.member(k.a, domain.RoleTeamAdmin)
	_, k.al = e.memberEmail(k.a, "al@example.com", domain.RoleTeamMember)
	_, k.dv = e.member(k.a1, domain.RoleTeamMember)
	_, k.admB = e.member(k.b, domain.RoleTeamAdmin)
	_, k.ca = e.member(k.b, domain.RoleTeamMember)
	_, k.sameA = e.memberEmail(k.a, "same@example.com", domain.RoleTeamMember)
	_, k.sameB = e.memberEmail(k.b, "same@example.com", domain.RoleTeamMember)
	_, k.bad = e.member(k.a, domain.RoleTeamMember)
	_, k.gone = e.member(k.a, domain.RoleTeamMember)
	return k
}

// key inserts an upstream API key and remembers its raw value.
func (k *keyEnv) key(m *domain.MemberDetail, name, status string, group *int64) int64 {
	k.t.Helper()
	raw := "sk-" + uniq("RAWSECRET") + "-0123456789abcdefTAIL"
	var id int64
	require.NoError(k.t, k.db.QueryRow(`
INSERT INTO api_keys (user_id, key, name, status, group_id, quota, quota_used, expires_at, ip_whitelist, ip_blacklist,
  rate_limit_5h, rate_limit_1d, rate_limit_7d, usage_5h, usage_1d, usage_7d, window_5h_start, window_1d_start, window_7d_start, last_used_at)
VALUES ($1, $2, $3, $4, $5, 50, 12.5, NOW() + interval '30 days', '["10.0.0.0/8"]', '["203.0.113.9"]',
  5, 20, 100, 1.25, 2.5, 3.75, NOW() - interval '1 hour', NOW() - interval '2 days', NOW() - interval '1 day', NOW() - interval '5 minutes')
RETURNING id`, m.NativeUserID, raw, name, status, group).Scan(&id))
	k.raw[id] = raw
	return id
}

func keyIDs(vs []teamsvc.KeyView) []int64 {
	out := []int64{}
	for _, v := range vs {
		out = append(out, v.ID)
	}
	return out
}

func (k *keyEnv) list(a teamsvc.Actor, team *domain.Team, q teamsvc.KeyQuery) ([]teamsvc.KeyView, int) {
	k.t.Helper()
	vs, total, err := k.svc.ListTeamKeys(context.Background(), a, team.ID, q)
	require.NoError(k.t, err)
	// Whatever was asked, no raw key value is anywhere in the answer.
	dump := fmt.Sprintf("%+v", vs)
	for id, raw := range k.raw {
		require.NotContains(k.t, dump, raw, "key %d", id)
		require.NotContains(k.t, dump, raw[8:len(raw)-8], "key %d", id)
	}
	return vs, total
}

func TestTeamKeysListIsolationAndFilters(t *testing.T) {
	k := newKeyEnv(t)
	bg := context.Background()
	g1, g2 := k.group("g-one"), k.group("g-two")
	al1 := k.key(k.al, "laptop", "active", &g1)
	al2 := k.key(k.al, "ci_runner", "inactive", &g2)
	adm1 := k.key(k.adm, "admin own", "active", nil)
	dv1 := k.key(k.dv, "50% off", "quota_exhausted", &g1)
	ca1 := k.key(k.ca, "laptop", "active", &g1)
	sa := k.key(k.sameA, "same in aa", "active", nil)
	sb := k.key(k.sameB, "same in bb", "active", nil)
	bd := k.key(k.bad, "tampered", "active", nil)
	gn := k.key(k.gone, "left behind", "expired", nil)
	dead := k.key(k.al, "deleted key", "active", nil)
	_, err := k.db.Exec(`UPDATE api_keys SET deleted_at = NOW() WHERE id = $1`, dead)
	require.NoError(t, err)
	k.tamper(k.bad.NativeUserID)
	_, err = k.svc.RemoveMember(bg, k.rootAdm, k.gone.ID)
	require.NoError(t, err)
	stray := k.keyOf(k.adminNID) // the platform admin's own key; and one of nobody's member row:
	var outsider int64
	require.NoError(t, k.db.QueryRow(`INSERT INTO gatex_gateway_users (email, password_hash) VALUES ('outsider@native.test','x') RETURNING id`).Scan(&outsider))
	nobody := k.keyOf(outsider)

	admA, admB := k.actor(k.adm), k.actor(k.admB)
	// Team admin of aa: its team, newest first; a removed member's key stays
	// listed; never bb, the same person's bb key, or the upstream-admin row.
	vs, total := k.list(admA, k.a, teamsvc.KeyQuery{})
	require.Equal(t, []int64{gn, sa, adm1, al2, al1}, keyIDs(vs))
	require.Equal(t, 5, total)
	vs, total = k.list(admA, k.a, teamsvc.KeyQuery{Subtree: true})
	require.Equal(t, []int64{gn, sa, dv1, adm1, al2, al1}, keyIDs(vs))
	require.Equal(t, 6, total)
	vs, _ = k.list(admA, k.a1, teamsvc.KeyQuery{})
	require.Equal(t, []int64{dv1}, keyIDs(vs))
	vs, _ = k.list(admB, k.b, teamsvc.KeyQuery{Subtree: true})
	require.Equal(t, []int64{sb, ca1}, keyIDs(vs))
	require.Equal(t, []any{k.sameB.ID, "same@example.com", k.b.ID, "bb"}, []any{vs[0].MemberID, vs[0].MemberEmail, vs[0].TeamID, vs[0].TeamCode})
	for _, c := range []struct {
		a    teamsvc.Actor
		team *domain.Team
	}{{admA, k.b}, {admB, k.a}, {admA, k.root}, {k.actor(k.dv), k.a1}} {
		_, _, err := k.svc.ListTeamKeys(bg, c.a, c.team.ID, teamsvc.KeyQuery{Subtree: true})
		require.Error(t, err)
		require.True(t, classify(err) == notFound || classify(err) == forbidden, "%v", err)
	}
	// The platform admin sees everything that belongs to a member row.
	vs, total = k.list(k.rootAdm, k.root, teamsvc.KeyQuery{Subtree: true})
	require.ElementsMatch(t, []int64{gn, bd, sb, sa, ca1, dv1, adm1, al2, al1, stray}, keyIDs(vs))
	require.Equal(t, 10, total)
	require.NotContains(t, keyIDs(vs), nobody)
	require.NotContains(t, keyIDs(vs), dead)

	// Filters, in SQL, with totals of the filtered set.
	for name, c := range map[string]struct {
		q    teamsvc.KeyQuery
		want []int64
	}{
		"name substring":      {teamsvc.KeyQuery{Query: "LAPTOP"}, []int64{al1}},
		"underscore literal":  {teamsvc.KeyQuery{Query: "ci_"}, []int64{al2}},
		"percent literal":     {teamsvc.KeyQuery{Query: "50%"}, []int64{dv1}},
		"bare percent":        {teamsvc.KeyQuery{Query: "%"}, []int64{dv1}},
		"never the key value": {teamsvc.KeyQuery{Query: "RAWSECRET"}, []int64{}},
		"injection":           {teamsvc.KeyQuery{Query: `%' OR 1=1 --`}, []int64{}},
		"status active":       {teamsvc.KeyQuery{Status: "active"}, []int64{sa, adm1, al1}},
		"status inactive":     {teamsvc.KeyQuery{Status: "inactive"}, []int64{al2}},
		"status exhausted":    {teamsvc.KeyQuery{Status: "quota_exhausted"}, []int64{dv1}},
		"status expired":      {teamsvc.KeyQuery{Status: "expired"}, []int64{gn}},
		"member":              {teamsvc.KeyQuery{MemberID: k.al.ID}, []int64{al2, al1}},
		"member of bb":        {teamsvc.KeyQuery{MemberID: k.ca.ID}, []int64{}},
		"same person, bb row": {teamsvc.KeyQuery{MemberID: k.sameB.ID}, []int64{}},
		"upstream-admin row":  {teamsvc.KeyQuery{MemberID: k.bad.ID}, []int64{}},
		"group":               {teamsvc.KeyQuery{GroupID: g1}, []int64{dv1, al1}},
		"group two":           {teamsvc.KeyQuery{GroupID: g2}, []int64{al2}},
		"combined":            {teamsvc.KeyQuery{Query: "lap", Status: "active", MemberID: k.al.ID, GroupID: g1}, []int64{al1}},
		"combined, no match":  {teamsvc.KeyQuery{Query: "lap", Status: "inactive"}, []int64{}},
	} {
		c.q.Subtree = true
		vs, total := k.list(admA, k.a, c.q)
		require.Equal(t, c.want, keyIDs(vs), name)
		require.Equal(t, len(c.want), total, name)
	}
	for _, bad := range []teamsvc.KeyQuery{{Status: "deleted"}, {Query: string(make([]byte, 101))}} {
		_, _, err := k.svc.ListTeamKeys(bg, admA, k.a.ID, bad)
		require.ErrorIs(t, err, teamsvc.ErrInvalidInput)
	}
	// Paging: stable order, total of the whole set.
	var paged []int64
	for off := 0; off < 8; off += 2 {
		vs, total := k.list(admA, k.a, teamsvc.KeyQuery{Subtree: true, Page: store.Page{Limit: 2, Offset: off}})
		require.Equal(t, 6, total)
		paged = append(paged, keyIDs(vs)...)
	}
	require.Equal(t, []int64{gn, sa, dv1, adm1, al2, al1}, paged)

	// The fields of one key, and the mask.
	vs, _ = k.list(admA, k.a, teamsvc.KeyQuery{MemberID: k.al.ID, Status: "active"})
	v := vs[0]
	raw := k.raw[al1]
	require.Equal(t, raw[:4]+"****"+raw[len(raw)-4:], v.MaskedKey)
	require.Equal(t, []any{"laptop", "active", 50.0, 12.5, []string{"10.0.0.0/8"}, []string{"203.0.113.9"}},
		[]any{v.Name, v.Status, v.Quota, v.QuotaUsed, v.IPWhitelist, v.IPBlacklist})
	require.Contains(t, v.GroupName, "g-one")
	require.Equal(t, []float64{5, 20, 100}, []float64{v.RateLimit5h, v.RateLimit1d, v.RateLimit7d})
	// The 5h and 7d windows are running; the 1d window started two days ago, so
	// its usage reads as zero and it has no reset time, as upstream shows it.
	require.Equal(t, []float64{1.25, 0, 3.75}, []float64{v.Usage5h, v.Usage1d, v.Usage7d})
	require.NotNil(t, v.Reset5hAt)
	require.Nil(t, v.Reset1dAt)
	require.NotNil(t, v.Reset7dAt)
	require.WithinDuration(t, time.Now().Add(4*time.Hour), *v.Reset5hAt, time.Minute)
	require.NotNil(t, v.ExpiresAt)
	require.NotNil(t, v.LastUsedAt)
	require.Equal(t, []any{k.al.ID, "al@example.com", domain.StatusActive, k.a.ID, "aa", "aa"},
		[]any{v.MemberID, v.MemberEmail, v.MemberStatus, v.TeamID, v.TeamCode, v.TeamName})
	_, err = k.db.Exec(`UPDATE api_keys SET key = 'short' WHERE id = $1`, al2)
	require.NoError(t, err)
	vs, _ = k.list(admA, k.a, teamsvc.KeyQuery{Status: "inactive"})
	require.Equal(t, "****", vs[0].MaskedKey)

	// The per-member listing returns the same view of the same key.
	one, n, err := k.svc.ListMemberKeys(bg, admA, k.al.ID, 1, 10)
	require.NoError(t, err)
	require.EqualValues(t, 2, n)
	for _, o := range one {
		if o.ID == al1 {
			o.LastUsedAt, v.LastUsedAt = nil, nil
			require.Equal(t, normalise(v), normalise(o))
		}
		require.NotContains(t, fmt.Sprintf("%+v", o), raw)
	}
}

// normalise strips what differs only in representation between the two paths.
func normalise(v teamsvc.KeyView) teamsvc.KeyView {
	utc := func(t *time.Time) *time.Time {
		if t == nil {
			return nil
		}
		u := t.UTC().Truncate(time.Millisecond)
		return &u
	}
	v.CreatedAt, v.UpdatedAt = v.CreatedAt.UTC().Truncate(time.Millisecond), v.UpdatedAt.UTC().Truncate(time.Millisecond)
	v.ExpiresAt, v.Window5hStart, v.Window1dStart, v.Window7dStart = utc(v.ExpiresAt), utc(v.Window5hStart), utc(v.Window1dStart), utc(v.Window7dStart)
	v.Reset5hAt, v.Reset1dAt, v.Reset7dAt = utc(v.Reset5hAt), utc(v.Reset1dAt), utc(v.Reset7dAt)
	return v
}

func TestSetKeyStatusInvalidatesTheAuthCache(t *testing.T) {
	k := newKeyEnv(t)
	bg := context.Background()
	id := k.key(k.al, "laptop", "active", nil)
	raw := k.raw[id]
	admA, admB := k.actor(k.adm), k.actor(k.admB)
	state := func(id int64) (status, name string, used float64) {
		require.NoError(t, k.db.QueryRow(`SELECT status, name, quota_used::double precision FROM api_keys WHERE id = $1`, id).Scan(&status, &name, &used))
		return
	}

	// Nobody outside the scope reaches the key, and nothing changes or is invalidated.
	for name, a := range map[string]teamsvc.Actor{"sibling admin": admB, "sub-team admin": func() teamsvc.Actor {
		_, sub := k.member(k.a1, domain.RoleTeamAdmin)
		return k.actor(sub)
	}()} {
		_, err := k.svc.SetKeyStatus(bg, a, id, teamsvc.KeyStatusInactive)
		require.ErrorIs(t, err, domain.ErrNotFound, name)
	}
	_, err := k.svc.SetKeyStatus(bg, k.actor(k.al), id, teamsvc.KeyStatusInactive)
	require.ErrorIs(t, err, teamsvc.ErrNotTeamAdmin, "a member, even on its own key")
	_, err = k.svc.SetKeyStatus(bg, admA, 999999, teamsvc.KeyStatusInactive)
	require.ErrorIs(t, err, domain.ErrNotFound)
	_, err = k.svc.SetKeyStatus(bg, admA, id, "disabled")
	require.ErrorIs(t, err, teamsvc.ErrInvalidInput)
	_, err = k.svc.SetKeyStatus(bg, admA, id, "expired")
	require.ErrorIs(t, err, teamsvc.ErrInvalidInput)
	status, _, _ := state(id)
	require.Equal(t, "active", status)
	require.Zero(t, k.cache.keyInvalidations(raw))

	// Switch off: the status column changes, nothing else, and the key's cache entry is dropped.
	v, err := k.svc.SetKeyStatus(bg, admA, id, teamsvc.KeyStatusInactive)
	require.NoError(t, err)
	require.Equal(t, []any{id, "inactive", k.al.ID, "aa"}, []any{v.ID, v.Status, v.MemberID, v.TeamCode})
	require.NotContains(t, fmt.Sprintf("%+v", *v), raw)
	status, name, used := state(id)
	require.Equal(t, []any{"inactive", "laptop", 12.5}, []any{status, name, used})
	require.Equal(t, 1, k.cache.keyInvalidations(raw))
	// Again: nothing to do, nothing invalidated.
	_, err = k.svc.SetKeyStatus(bg, admA, id, teamsvc.KeyStatusInactive)
	require.NoError(t, err)
	require.Equal(t, 1, k.cache.keyInvalidations(raw))
	// Switch on again.
	v, err = k.svc.SetKeyStatus(bg, admA, id, teamsvc.KeyStatusActive)
	require.NoError(t, err)
	require.Equal(t, "active", v.Status)
	status, _, _ = state(id)
	require.Equal(t, "active", status)
	require.Equal(t, 2, k.cache.keyInvalidations(raw))
	// A stored "disabled" (an upstream administrator's doing) is closed to a team
	// admin in both directions; only the platform admin re-opens it.
	_, err = k.db.Exec(`UPDATE api_keys SET status = 'disabled' WHERE id = $1`, id)
	require.NoError(t, err)
	for _, to := range []string{teamsvc.KeyStatusInactive, teamsvc.KeyStatusActive} {
		_, err = k.svc.SetKeyStatus(bg, admA, id, to)
		require.ErrorIs(t, err, domain.ErrInvalidState, to)
	}
	status, _, _ = state(id)
	require.Equal(t, "disabled", status)
	require.Equal(t, 2, k.cache.keyInvalidations(raw))
	v, err = k.svc.SetKeyStatus(bg, k.rootAdm, id, teamsvc.KeyStatusInactive)
	require.NoError(t, err)
	require.Equal(t, []any{"disabled", true}, []any{v.Status, v.AdminLocked}, "already off: the status stays, the lock is recorded")
	v, err = k.svc.SetKeyStatus(bg, k.rootAdm, id, teamsvc.KeyStatusActive)
	require.NoError(t, err)
	require.Equal(t, []any{"active", false}, []any{v.Status, v.AdminLocked})
	require.Equal(t, 3, k.cache.keyInvalidations(raw))

	// The key of a removed member is not changed.
	goneKey := k.key(k.gone, "left behind", "active", nil)
	_, err = k.svc.RemoveMember(bg, k.rootAdm, k.gone.ID)
	require.NoError(t, err)
	for _, a := range []teamsvc.Actor{admA, k.rootAdm} {
		for _, to := range []string{teamsvc.KeyStatusInactive, teamsvc.KeyStatusActive} {
			_, err = k.svc.SetKeyStatus(bg, a, goneKey, to)
			require.ErrorIs(t, err, domain.ErrInvalidState, to)
		}
	}
	status, _, _ = state(goneKey)
	require.Equal(t, "active", status)
	require.Zero(t, k.cache.keyInvalidations(k.raw[goneKey]))
	require.Zero(t, k.count(`SELECT COUNT(*) FROM gatex_key_locks WHERE api_key_id = $1`, goneKey))

	// What upstream closed itself is neither re-opened nor relabelled.
	for _, closed := range []string{"quota_exhausted", "expired"} {
		kid := k.key(k.al, closed, closed, nil)
		for _, to := range []string{teamsvc.KeyStatusActive, teamsvc.KeyStatusInactive} {
			_, err := k.svc.SetKeyStatus(bg, admA, kid, to)
			require.ErrorIs(t, err, domain.ErrInvalidState, "%s -> %s", closed, to)
		}
		status, _, _ := state(kid)
		require.Equal(t, closed, status)
		require.Zero(t, k.cache.keyInvalidations(k.raw[kid]))
	}

	// Scope: the subtree and the admin's own key are in; the same person's key in
	// another team, an upstream-admin row and a non-member's key are not.
	sub := k.key(k.dv, "sub", "active", nil)
	own := k.key(k.adm, "own", "active", nil)
	for _, kid := range []int64{sub, own} {
		_, err := k.svc.SetKeyStatus(bg, admA, kid, teamsvc.KeyStatusInactive)
		require.NoError(t, err)
	}
	other := k.key(k.sameB, "same person, other team", "active", nil)
	hidden := k.key(k.bad, "admin row", "active", nil)
	k.tamper(k.bad.NativeUserID)
	var outsider int64
	require.NoError(t, k.db.QueryRow(`INSERT INTO gatex_gateway_users (email, password_hash) VALUES ('outsider@native.test','x') RETURNING id`).Scan(&outsider))
	nobody := k.keyOf(outsider)
	for name, kid := range map[string]int64{"other team": other, "admin row": hidden, "non-member": nobody} {
		_, err := k.svc.SetKeyStatus(bg, admA, kid, teamsvc.KeyStatusInactive)
		require.ErrorIs(t, err, domain.ErrNotFound, name)
		status, _, _ := state(kid)
		require.Equal(t, "active", status, name)
	}
	// The platform admin reaches every member row's key, and still no stray one.
	for _, kid := range []int64{other, hidden} {
		_, err := k.svc.SetKeyStatus(bg, k.rootAdm, kid, teamsvc.KeyStatusInactive)
		require.NoError(t, err)
		require.Equal(t, 1, k.cache.keyInvalidations(k.raw[kid]))
	}
	_, err = k.svc.SetKeyStatus(bg, k.rootAdm, nobody, teamsvc.KeyStatusInactive)
	require.ErrorIs(t, err, domain.ErrNotFound)
}

func TestOwnTransfersShowOnlyTheCallersRows(t *testing.T) {
	k := newKeyEnv(t)
	bg := context.Background()
	k.fund(k.adminNID, 1000)
	admA := k.actor(k.adm)
	move := func(a teamsvc.Actor, m *domain.MemberDetail, amount float64, dir, notes string) int64 {
		t.Helper()
		tr, err := k.svc.Transfer(bg, a, teamsvc.TransferInput{MemberID: m.ID, Amount: amount, Direction: dir, Notes: notes})
		require.NoError(t, err)
		return tr.ID
	}
	seed := move(k.rootAdm, k.adm, 100, teamsvc.DirectionGrant, "platform to admin")
	g1 := move(admA, k.al, 10, teamsvc.DirectionGrant, "welcome")
	g2 := move(admA, k.sameA, 5, teamsvc.DirectionGrant, "for same")
	r1 := move(admA, k.al, 4, teamsvc.DirectionReclaim, "too much")
	direct := move(k.rootAdm, k.al, 7, teamsvc.DirectionGrant, "from above")
	mint, err := k.svc.Mint(bg, k.rootAdm, teamsvc.MintInput{MemberID: k.al.ID, Amount: 3, Notes: "minted"})
	require.NoError(t, err)

	type row struct {
		id        int64
		dir, kind string
		amount    float64
		notes     string
		masked    bool
	}
	list := func(a teamsvc.Actor, f store.TransferFilter, p store.Page) ([]row, int) {
		t.Helper()
		ts, total, err := k.svc.ListOwnTransfers(bg, a, f, p)
		require.NoError(t, err)
		out := []row{}
		for _, x := range ts {
			out = append(out, row{x.ID, x.Direction, x.Kind, x.Amount, x.Notes, x.FromExternal || x.ToExternal || x.ActorExternal})
		}
		return out, total
	}
	// The member: every row that touches its own upstream row, newest first, and
	// no other. Whoever is outside its team (here the platform admin) is masked,
	// but the note stays: it is the member's own money.
	rows, total := list(k.actor(k.al), store.TransferFilter{}, store.Page{})
	require.Equal(t, 4, total)
	require.Equal(t, []row{
		{mint.ID, "in", domain.TransferKindMint, 3, "minted", true},
		{direct, "in", domain.TransferKindTransfer, 7, "from above", true},
		{r1, "out", domain.TransferKindReclaim, 4, "too much", false},
		{g1, "in", domain.TransferKindTransfer, 10, "welcome", false},
	}, rows)
	ts, _, err := k.svc.ListOwnTransfers(bg, k.actor(k.al), store.TransferFilter{}, store.Page{})
	require.NoError(t, err)
	require.Nil(t, ts[1].From, "the outside sender has no id")
	require.Equal(t, k.al.NativeUserID, *ts[1].To)
	require.Equal(t, k.adm.NativeUserID, *ts[3].From, "a team mate is visible")
	require.Nil(t, ts[0].ActorMemberID, "who minted stays masked")
	require.True(t, ts[0].ActorExternal)

	// The own-row rule widens nothing else: in the member and team listings a
	// team admin still gets no note on a row with a party outside its scope.
	notes := func(vs []teamsvc.TransferView) map[int64]string {
		out := map[int64]string{}
		for _, v := range vs {
			out[v.ID] = v.Notes
		}
		return out
	}
	ofMember, _, err := k.svc.ListMemberTransfers(bg, admA, k.al.ID, store.TransferFilter{}, store.Page{})
	require.NoError(t, err)
	require.Equal(t, map[int64]string{mint.ID: "", direct: "", r1: "too much", g1: "welcome"}, notes(ofMember))
	ofTeam, _, err := k.svc.ListTransfers(bg, admA, k.a.ID, store.TransferFilter{}, store.Page{})
	require.NoError(t, err)
	require.Equal(t, map[int64]string{mint.ID: "", direct: "", r1: "too much", g1: "welcome", g2: "for same", seed: ""}, notes(ofTeam))
	// Nor does a member get at anybody else's notes: its ledger has only its rows.
	for _, x := range ts {
		require.NotEqual(t, "for same", x.Notes)
		require.NotEqual(t, "platform to admin", x.Notes)
	}

	// The same person's other membership has its own (empty) ledger.
	rows, total = list(k.actor(k.sameB), store.TransferFilter{}, store.Page{})
	require.Empty(t, rows)
	require.Zero(t, total)
	rows, _ = list(k.actor(k.sameA), store.TransferFilter{}, store.Page{})
	require.Equal(t, []row{{g2, "in", domain.TransferKindTransfer, 5, "for same", false}}, rows)
	// The team admin: what it received and what it handed out or took back.
	rows, total = list(admA, store.TransferFilter{}, store.Page{})
	require.Equal(t, 4, total)
	require.Equal(t, []row{
		{r1, "in", domain.TransferKindReclaim, 4, "too much", false},
		{g2, "out", domain.TransferKindTransfer, 5, "for same", false},
		{g1, "out", domain.TransferKindTransfer, 10, "welcome", false},
		{seed, "in", domain.TransferKindTransfer, 100, "platform to admin", true},
	}, rows)
	// The platform admin sees its own rows unmasked.
	rows, total = list(k.rootAdm, store.TransferFilter{}, store.Page{})
	require.Equal(t, 2, total)
	require.Equal(t, []row{
		{direct, "out", domain.TransferKindTransfer, 7, "from above", false},
		{seed, "out", domain.TransferKindTransfer, 100, "platform to admin", false},
	}, rows)

	// Paging and the time filter.
	rows, total = list(k.actor(k.al), store.TransferFilter{}, store.Page{Limit: 2, Offset: 2})
	require.Equal(t, 4, total)
	require.Equal(t, []int64{r1, g1}, []int64{rows[0].id, rows[1].id})
	past, future := time.Now().Add(-time.Hour), time.Now().Add(time.Hour)
	_, total = list(k.actor(k.al), store.TransferFilter{From: &future}, store.Page{})
	require.Zero(t, total)
	_, total = list(k.actor(k.al), store.TransferFilter{From: &past, To: &future}, store.Page{})
	require.Equal(t, 4, total)
	_, total = list(k.actor(k.al), store.TransferFilter{To: &past}, store.Page{})
	require.Zero(t, total)
}

func TestCreateAndDeletePerson(t *testing.T) {
	k := newKeyEnv(t)
	bg := context.Background()
	person := func(id int64) (status, reason string, mustChange, deleted bool, hash string) {
		var r *string
		require.NoError(t, k.db.QueryRow(`SELECT status, disabled_reason, must_change_password, deleted_at IS NOT NULL, password_hash FROM gatex_users WHERE id = $1`, id).
			Scan(&status, &r, &mustChange, &deleted, &hash))
		if r != nil {
			reason = *r
		}
		return
	}

	// Create: in a team, usable at once.
	create := func(team int64, email, name, pw string) (*teamsvc.CreateMemberResult, error) {
		return k.svc.CreatePerson(bg, k.rootAdm, teamsvc.CreateMemberInput{TeamID: team, Email: email, DisplayName: name, TempPassword: pw})
	}
	added, err := create(k.a.ID, "  New.Person@Example.com ", "New Person", "")
	require.NoError(t, err)
	require.True(t, added.NewPerson)
	require.Equal(t, []any{"new.person@example.com", "New Person", domain.StatusActive, true},
		[]any{added.Person.Email, added.Person.DisplayName, added.Person.Status, added.Person.MustChangePassword})
	require.Len(t, added.TempPassword, 22)
	status, reason, must, deleted, hash := person(added.Person.ID)
	require.Equal(t, []any{"active", "", true, false}, []any{status, reason, must, deleted})
	require.NoError(t, bcrypt.CompareHashAndPassword([]byte(hash), []byte(added.TempPassword)))
	ms, err := k.svc.ListPersonMemberships(bg, k.rootAdm, added.Person.ID)
	require.NoError(t, err)
	require.Len(t, ms, 1)
	require.Equal(t, []any{k.a.ID, domain.RoleTeamMember}, []any{ms[0].Team.ID, ms[0].Member.Role})

	chosen, err := create(k.a.ID, "chosen@example.com", "", "chosen-temp-pass-1")
	require.NoError(t, err)
	require.Equal(t, "chosen-temp-pass-1", chosen.TempPassword)
	_, err = create(999999, "nobody@example.com", "", "")
	require.ErrorIs(t, err, domain.ErrNotFound, "no such team")
	require.Zero(t, k.count(`SELECT COUNT(*) FROM gatex_users WHERE email = 'nobody@example.com'`))
	for name, c := range map[string]struct {
		email, pw string
		is        error
	}{
		"taken":           {"new.person@example.com", "", teamsvc.ErrPersonExists},
		"taken, any case": {"NEW.person@example.com", "", teamsvc.ErrPersonExists},
		"a member's":      {"al@example.com", "", teamsvc.ErrPersonExists},
		"bad email":       {"not-an-email", "", domain.ErrInvalidEmail},
		"short password":  {"x@example.com", "short", teamsvc.ErrInvalidInput},
	} {
		_, err := create(k.a.ID, c.email, "", c.pw)
		require.ErrorIs(t, err, c.is, name)
	}

	// Delete: refused while a membership is not removed, and for the platform admin.
	res := added
	_, err = k.svc.DeletePerson(bg, k.rootAdm, res.Person.ID)
	require.ErrorIs(t, err, teamsvc.ErrPersonHasMemberships)
	adm, err := k.st.GetMemberByNativeUserIDRaw(bg, k.adminNID)
	require.NoError(t, err)
	_, err = k.svc.DeletePerson(bg, k.rootAdm, adm.GatexUserID)
	require.ErrorIs(t, err, teamsvc.ErrPlatformAdminHolder)
	_, err = k.svc.DeletePerson(bg, k.rootAdm, 999999)
	require.ErrorIs(t, err, domain.ErrNotFound)
	_, _, _, deleted, _ = person(res.Person.ID)
	require.False(t, deleted)

	require.NoError(t, k.svc.SetMemberStatus(bg, k.rootAdm, added.Member.ID, domain.StatusDisabled))
	_, err = k.svc.DeletePerson(bg, k.rootAdm, res.Person.ID)
	require.ErrorIs(t, err, teamsvc.ErrPersonHasMemberships, "a disabled membership is still a membership")
	_, err = k.svc.RemoveMember(bg, k.rootAdm, added.Member.ID)
	require.NoError(t, err)
	k.fund(added.Member.NativeUserID, 2.5) // a leftover that reached the row after the removal

	// Money first: a removed membership that still holds balance refuses the
	// deletion, names the row and the amount, and nothing is purged.
	rep, err := k.svc.DeletePerson(bg, k.rootAdm, res.Person.ID)
	require.ErrorIs(t, err, teamsvc.ErrPersonHasBalance)
	require.Nil(t, rep)
	var held *teamsvc.BalanceHeldError
	require.ErrorAs(t, err, &held)
	require.Equal(t, []teamsvc.HeldBalance{{MemberID: added.Member.ID, NativeUserID: added.Member.NativeUserID, TeamID: k.a.ID, TeamCode: "aa", Balance: 2.5}}, held.Held)
	_, _, _, deleted, _ = person(res.Person.ID)
	require.False(t, deleted)
	require.Equal(t, 2.5, k.balance(added.Member.NativeUserID), "the upstream row and its balance are untouched")
	require.Equal(t, 1, k.count(`SELECT COUNT(*) FROM gatex_members WHERE id = $1 AND deleted_at IS NULL`, added.Member.ID))
	// Reclaiming from the removed member is how it is settled.
	_, err = k.svc.Transfer(bg, k.rootAdm, teamsvc.TransferInput{MemberID: added.Member.ID, Amount: 2.5, Direction: teamsvc.DirectionReclaim})
	require.NoError(t, err)
	require.Zero(t, k.balance(added.Member.NativeUserID))

	// A purge that fails leaves the person in place; repeating finishes it.
	k.admin.mu.Lock()
	k.admin.failDelete[added.Member.NativeUserID] = true
	k.admin.mu.Unlock()
	rep, err = k.svc.DeletePerson(bg, k.rootAdm, res.Person.ID)
	require.ErrorIs(t, err, teamsvc.ErrPurgeIncomplete)
	require.Len(t, rep.Failed, 1)
	_, _, _, deleted, _ = person(res.Person.ID)
	require.False(t, deleted)
	require.Equal(t, 1, k.count(`SELECT COUNT(*) FROM gatex_members m JOIN gatex_gateway_users u ON u.id = m.native_user_id
WHERE m.id = $1 AND m.deleted_at IS NOT NULL AND m.status = 'removed' AND u.deleted_at IS NULL`, added.Member.ID),
		"the member stays claimed (it cannot come back) with its upstream row still there; the next attempt finishes it")
	k.admin.mu.Lock()
	delete(k.admin.failDelete, added.Member.NativeUserID)
	k.admin.mu.Unlock()

	rep, err = k.svc.DeletePerson(bg, k.rootAdm, res.Person.ID)
	require.NoError(t, err)
	require.Equal(t, []int64{added.Member.ID}, rep.Purged)
	_, _, _, deleted, _ = person(res.Person.ID)
	require.True(t, deleted)
	require.Contains(t, k.people.ids, res.Person.ID, "the person's sessions were ended")
	_, uerr := k.users.GetByID(bg, added.Member.NativeUserID)
	require.ErrorIs(t, uerr, service.ErrUserNotFound, "the removed membership's upstream row is purged")
	require.Equal(t, 1, k.count(`SELECT COUNT(*) FROM gatex_members WHERE id = $1 AND deleted_at IS NOT NULL`, added.Member.ID))
	_, err = k.svc.DeletePerson(bg, k.rootAdm, res.Person.ID)
	require.ErrorIs(t, err, domain.ErrNotFound, "gone")
	ps, _, err := k.svc.ListPeople(bg, k.rootAdm, store.ListUsersFilter{Search: "new.person"}, store.Page{})
	require.NoError(t, err)
	require.Empty(t, ps)

	// The email is free again, also for the very same team.
	again, err := k.svc.CreateMember(bg, k.rootAdm, teamsvc.CreateMemberInput{TeamID: k.a.ID, Email: "new.person@example.com"})
	require.NoError(t, err)
	require.True(t, again.NewPerson)
	require.NotEqual(t, res.Person.ID, again.Person.ID)
	require.NotEqual(t, added.Member.NativeUserID, again.Member.NativeUserID)

	// Losing the last team disables the person (no_team); then they can be deleted.
	_, err = k.svc.RemoveMember(bg, k.rootAdm, chosen.Member.ID)
	require.NoError(t, err)
	status, reason, _, _, _ = person(chosen.Person.ID)
	require.Equal(t, []any{"disabled", "no_team"}, []any{status, reason})
	rep, err = k.svc.DeletePerson(bg, k.rootAdm, chosen.Person.ID)
	require.NoError(t, err)
	require.Equal(t, []int64{chosen.Member.ID}, rep.Purged)
	recreated, err := create(k.a.ID, "chosen@example.com", "", "")
	require.NoError(t, err)
	require.NotEqual(t, chosen.Person.ID, recreated.Person.ID)
}

func TestMemberLimitsReadAndWrite(t *testing.T) {
	k := newKeyEnv(t)
	bg := context.Background()
	admA, admB := k.actor(k.adm), k.actor(k.admB)
	_, err := k.db.Exec(`INSERT INTO user_platform_quotas (user_id, platform, daily_limit_usd, monthly_limit_usd, daily_usage_usd, monthly_usage_usd, daily_window_start, monthly_window_start)
VALUES ($1, 'anthropic', 10, 200, 4, 50, NOW(), NOW()), ($1, 'openai', NULL, 0, 0, 0, NULL, NULL), ($2, 'anthropic', 1, NULL, 0, 0, NULL, NULL)`,
		k.al.NativeUserID, k.ca.NativeUserID)
	require.NoError(t, err)
	_, err = k.db.Exec(`UPDATE gatex_gateway_users SET rpm_limit = 60 WHERE id = $1`, k.al.NativeUserID)
	require.NoError(t, err)
	k.tamper(k.bad.NativeUserID)
	_, err = k.svc.RemoveMember(bg, k.rootAdm, k.gone.ID)
	require.NoError(t, err)

	byMember := func(ls []teamsvc.MemberLimits) map[int64]teamsvc.MemberLimits {
		out := map[int64]teamsvc.MemberLimits{}
		for _, l := range ls {
			out[l.Member.ID] = l
		}
		return out
	}
	ls, total, err := k.svc.ListMemberLimits(bg, admA, k.a.ID, false, store.Page{})
	require.NoError(t, err)
	require.Equal(t, 3, total, "adm, al and same; not the removed member, the upstream-admin row or another team")
	got := byMember(ls)
	require.Len(t, got, 3)
	require.Equal(t, []int{3, 60}, []int{got[k.al.ID].Concurrency, got[k.al.ID].RPMLimit})
	require.Equal(t, []int{3, 0}, []int{got[k.adm.ID].Concurrency, got[k.adm.ID].RPMLimit})
	require.Empty(t, got[k.adm.ID].Quotas)
	qs := got[k.al.ID].Quotas
	require.Len(t, qs, 2)
	require.Equal(t, []any{"anthropic", 10.0, 200.0, 4.0, 50.0}, []any{qs[0].Platform, *qs[0].DailyLimitUSD, *qs[0].MonthlyLimitUSD, qs[0].DailyUsageUSD, qs[0].MonthlyUsageUSD})
	require.Nil(t, qs[0].WeeklyLimitUSD)
	require.Equal(t, []any{"openai", 0.0}, []any{qs[1].Platform, *qs[1].MonthlyLimitUSD})
	require.Nil(t, qs[1].DailyLimitUSD)
	require.Equal(t, "al@example.com", got[k.al.ID].Person.Email)

	ls, total, err = k.svc.ListMemberLimits(bg, admA, k.a.ID, true, store.Page{})
	require.NoError(t, err)
	require.Equal(t, 4, total)
	require.Contains(t, byMember(ls), k.dv.ID)
	ls, total, err = k.svc.ListMemberLimits(bg, admA, k.a.ID, true, store.Page{Limit: 1, Offset: 1})
	require.NoError(t, err)
	require.Equal(t, 4, total)
	require.Len(t, ls, 1)
	for _, c := range []struct {
		a    teamsvc.Actor
		team *domain.Team
		is   error
	}{{admA, k.b, domain.ErrNotFound}, {admB, k.a, domain.ErrNotFound}, {k.actor(k.al), k.a, teamsvc.ErrNotTeamAdmin}} {
		_, _, err := k.svc.ListMemberLimits(bg, c.a, c.team.ID, true, store.Page{})
		require.ErrorIs(t, err, c.is)
	}
	ls, _, err = k.svc.ListMemberLimits(bg, k.rootAdm, k.root.ID, true, store.Page{Limit: 100})
	require.NoError(t, err)
	require.Contains(t, byMember(ls), k.bad.ID, "the platform admin sees the upstream-admin row")
	require.Len(t, byMember(ls)[k.ca.ID].Quotas, 1)

	// Write: through upstream's admin service, only the columns given.
	n := func(v int) *int { return &v }
	upstream := func(m *domain.MemberDetail) []int {
		u := k.upstream(m.NativeUserID)
		return []int{u.Concurrency, u.RPMLimit}
	}
	updates := 0
	k.admin.setHooks(nil, func(int64, *service.UpdateUserInput) { updates++ })
	l, err := k.svc.SetMemberLimits(bg, admA, k.al.ID, teamsvc.LimitsInput{Concurrency: n(8)})
	require.NoError(t, err)
	require.Equal(t, []int{8, 60}, []int{l.Concurrency, l.RPMLimit})
	require.Len(t, l.Quotas, 2)
	require.Equal(t, []int{8, 60}, upstream(k.al))
	l, err = k.svc.SetMemberLimits(bg, admA, k.dv.ID, teamsvc.LimitsInput{Concurrency: n(1), RPMLimit: n(120)})
	require.NoError(t, err)
	require.Equal(t, []int{1, 120}, []int{l.Concurrency, l.RPMLimit})
	require.Equal(t, []int{1, 120}, upstream(k.dv))
	_, err = k.svc.SetMemberLimits(bg, admA, k.dv.ID, teamsvc.LimitsInput{RPMLimit: n(0)})
	require.NoError(t, err, "rpm 0 is upstream's unlimited, what every new member row starts with")
	require.Equal(t, []int{1, 0}, upstream(k.dv))
	updates-- // the count below is about the two changes above
	require.Equal(t, 2, updates, "one upstream admin call per change")
	require.Equal(t, service.StatusActive, k.upstream(k.al.NativeUserID).Status, "nothing else was written")

	// Refusals change nothing and never reach upstream.
	for name, c := range map[string]struct {
		a  teamsvc.Actor
		m  *domain.MemberDetail
		in teamsvc.LimitsInput
		is error
	}{
		"own limits":         {admA, k.adm, teamsvc.LimitsInput{Concurrency: n(99)}, teamsvc.ErrSelfTarget},
		"sibling team":       {admB, k.al, teamsvc.LimitsInput{Concurrency: n(99)}, domain.ErrNotFound},
		"same person, other": {admA, k.sameB, teamsvc.LimitsInput{Concurrency: n(99)}, domain.ErrNotFound},
		"upstream-admin row": {admA, k.bad, teamsvc.LimitsInput{Concurrency: n(99)}, domain.ErrNotFound},
		"member":             {k.actor(k.al), k.sameA, teamsvc.LimitsInput{Concurrency: n(99)}, teamsvc.ErrNotTeamAdmin},
		"nothing given":      {admA, k.al, teamsvc.LimitsInput{}, teamsvc.ErrInvalidInput},
		"negative":           {admA, k.al, teamsvc.LimitsInput{Concurrency: n(-1)}, teamsvc.ErrInvalidInput},
		"zero concurrency":   {admA, k.al, teamsvc.LimitsInput{Concurrency: n(0)}, teamsvc.ErrInvalidInput},
		"zero, by platform":  {k.rootAdm, k.al, teamsvc.LimitsInput{Concurrency: n(0), RPMLimit: n(5)}, teamsvc.ErrInvalidInput},
		"negative rpm":       {admA, k.al, teamsvc.LimitsInput{RPMLimit: n(-5)}, teamsvc.ErrInvalidInput},
		"absurd":             {admA, k.al, teamsvc.LimitsInput{RPMLimit: n(teamsvc.MaxLimitValue + 1)}, teamsvc.ErrInvalidInput},
		"bad quota + limit":  {admA, k.al, teamsvc.LimitsInput{Concurrency: n(9), Quotas: &[]teamsvc.PlatformQuotaInput{{Platform: "nope"}}}, teamsvc.ErrInvalidInput},
		"removed member":     {admA, k.gone, teamsvc.LimitsInput{Concurrency: n(9)}, domain.ErrInvalidState},
		"missing member":     {admA, &domain.MemberDetail{Member: domain.Member{ID: 999999}}, teamsvc.LimitsInput{Concurrency: n(9)}, domain.ErrNotFound},
	} {
		_, err := k.svc.SetMemberLimits(bg, c.a, c.m.ID, c.in)
		require.ErrorIs(t, err, c.is, name)
	}
	require.Equal(t, 2, updates)
	require.Equal(t, []int{8, 60}, upstream(k.al))
	require.Equal(t, []int{3, 0}, upstream(k.adm))

	// The platform admin may change anyone, the team admin's own row included.
	_, err = k.svc.SetMemberLimits(bg, k.rootAdm, k.adm.ID, teamsvc.LimitsInput{Concurrency: n(20), RPMLimit: n(0)})
	require.NoError(t, err)
	require.Equal(t, []int{20, 0}, upstream(k.adm))
	_, err = k.svc.SetMemberLimits(bg, k.rootAdm, k.bad.ID, teamsvc.LimitsInput{RPMLimit: n(30)})
	require.NoError(t, err)
	require.Equal(t, "admin", k.upstream(k.bad.NativeUserID).Role, "a limits change is not a containment")
}
