//go:build integration

package teamsvc_test

import (
	"bytes"
	"context"
	"log/slog"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
	"golang.org/x/crypto/bcrypt"

	"github.com/Wei-Shaw/sub2api/internal/gatex/domain"
	"github.com/Wei-Shaw/sub2api/internal/gatex/store"
	"github.com/Wei-Shaw/sub2api/internal/gatex/teamsvc"
	"github.com/Wei-Shaw/sub2api/internal/service"
)

// C1: a root-team member can never become a non-platform actor, and upstream
// admin rows are invisible to everybody but the platform.
func TestRootTeamMemberCannotActAsTeamActor(t *testing.T) {
	e := newEnv(t)
	bg := context.Background()
	// platform creates a root team_admin whose upstream row is NOT an admin
	res, err := e.svc.CreateMember(bg, e.rootAdm, teamsvc.CreateMemberInput{TeamID: e.root.ID, Email: "evil@x.com", Role: domain.RoleTeamAdmin})
	require.NoError(t, err)
	md := e.detail(res.Member.ID)
	_, err = teamsvc.NewMemberActor(md, service.RoleUser)
	require.ErrorIs(t, err, teamsvc.ErrRootReserved)
	require.ErrorIs(t, err, teamsvc.ErrForbidden)
	// and an upstream admin row never acts through NewMemberActor either
	_, err = teamsvc.NewMemberActor(e.detail(e.mustMemberOf(e.adminNID)), service.RoleAdmin)
	require.ErrorIs(t, err, teamsvc.ErrForbidden)
}

func (e *env) mustMemberOf(nativeID int64) int64 {
	e.t.Helper()
	m, err := e.st.GetMemberByNativeUserIDRaw(context.Background(), nativeID)
	require.NoError(e.t, err)
	return m.ID
}

// The reviewer's sequences against (a) the platform admin's own row and (b) a
// member row tampered to role=admin in a NON-root team.
func TestAdminRowsAreInvisibleAndUntouchableForTeamAdmins(t *testing.T) {
	e := newEnv(t)
	bg := context.Background()
	tr := newTree(e)
	platformRow := e.detail(e.mustMemberOf(e.adminNID))
	_, victim := e.member(tr.a1, domain.RoleTeamMember) // will be tampered
	e.fund(victim.NativeUserID, 60)
	e.tamper(victim.NativeUserID)
	adminA := e.actor(tr.adm["aa"])
	sibling := e.actor(tr.adm["aa1"])

	pw := e.upstream(victim.NativeUserID).PasswordHash
	for name, act := range map[string]teamsvc.Actor{"A-admin": adminA, "A1-admin": sibling} {
		for label, target := range map[string]*domain.MemberDetail{"tampered": victim, "platform": platformRow} {
			if name == "A1-admin" && label == "platform" {
				continue
			}
			t.Run(name+"/"+label, func(t *testing.T) {
				require.ErrorIs(t, e.svc.ForceLogoutMember(bg, act, target.ID), domain.ErrNotFound)
				_, err := e.svc.Transfer(bg, act, teamsvc.TransferInput{MemberID: target.ID, Amount: 10, Direction: teamsvc.DirectionReclaim})
				require.ErrorIs(t, err, domain.ErrNotFound)
				_, err = e.svc.Transfer(bg, act, teamsvc.TransferInput{MemberID: target.ID, Amount: 1, Direction: teamsvc.DirectionGrant})
				require.ErrorIs(t, err, domain.ErrNotFound)
				require.ErrorIs(t, e.svc.SetMemberRole(bg, act, target.ID, domain.RoleTeamMember), domain.ErrNotFound)
				require.ErrorIs(t, e.svc.SetMemberStatus(bg, act, target.ID, domain.StatusDisabled), domain.ErrNotFound)
				_, err = e.svc.RemoveMember(bg, act, target.ID)
				require.ErrorIs(t, err, domain.ErrNotFound)
				_, err = e.svc.GetMember(bg, act, target.ID)
				require.ErrorIs(t, err, domain.ErrNotFound)
				_, _, err = e.svc.ListMemberKeys(bg, act, target.ID, 1, 10)
				require.ErrorIs(t, err, domain.ErrNotFound)
				_, _, err = e.svc.ListMemberTransfers(bg, act, target.ID, store.TransferFilter{}, store.Page{})
				require.ErrorIs(t, err, domain.ErrNotFound)
			})
		}
	}
	require.Equal(t, pw, e.upstream(victim.NativeUserID).PasswordHash, "password untouched")
	require.Equal(t, 60.0, e.balance(victim.NativeUserID), "balance untouched")
	require.Equal(t, domain.RoleTeamMember, e.detail(victim.ID).Role)
	require.Equal(t, domain.StatusActive, e.detail(victim.ID).Status)
	require.Equal(t, 1000.0, e.balance(e.adminNID))

	// listings and counts do not show them to a team admin, do show them to platform
	for _, subtree := range []bool{false, true} {
		views, total, err := e.svc.ListMembers(bg, adminA, tr.a1.ID, teamsvc.MemberQuery{Subtree: subtree})
		require.NoError(t, err)
		for _, v := range views {
			require.NotEqual(t, victim.ID, v.Member.ID)
		}
		pviews, ptotal, err := e.svc.ListMembers(bg, e.rootAdm, tr.a1.ID, teamsvc.MemberQuery{Subtree: subtree})
		require.NoError(t, err)
		require.Equal(t, total+1, ptotal)
		found := false
		for _, v := range pviews {
			found = found || v.Member.ID == victim.ID
		}
		require.True(t, found)
	}
	c, err := e.svc.Counts(bg, adminA, tr.a1.ID, false)
	require.NoError(t, err)
	pc, err := e.svc.Counts(bg, e.rootAdm, tr.a1.ID, false)
	require.NoError(t, err)
	require.Equal(t, pc[domain.StatusActive], c[domain.StatusActive]+1)

	// the platform may use the row (it is the owner of such rows)
	require.NoError(t, e.svc.ForceLogoutMember(bg, e.rootAdm, victim.ID))
}

// N5: a tampered admin row inside a team no longer blocks or leaks: the team and
// all non-admin rows are handled, the admin row is skipped and only counted.
func TestHiddenAdminRowIsSkippedNotLeaked(t *testing.T) {
	e := newEnv(t)
	bg := context.Background()
	tr := newTree(e)
	_, hidden := e.member(tr.a1, domain.RoleTeamMember)
	_, plain := e.member(tr.a1, domain.RoleTeamMember)
	e.tamper(hidden.NativeUserID)
	adminA := e.actor(tr.adm["aa"])

	res, err := e.svc.SetTeamStatus(bg, adminA, tr.a1.ID, domain.StatusDisabled)
	require.NoError(t, err, "a hidden admin row must not break the team disable")
	require.Equal(t, 1, res.SkippedProtected)
	require.Empty(t, res.SkippedMembers, "no ids for non-platform actors")
	ta1, err := e.st.GetTeamByIDRaw(bg, tr.a1.ID)
	require.NoError(t, err)
	require.Equal(t, domain.StatusDisabled, ta1.Status)
	require.Equal(t, service.StatusDisabled, e.upstream(plain.NativeUserID).Status)
	require.Equal(t, service.StatusDisabled, e.upstream(tr.mem["aa1"].NativeUserID).Status)
	require.Equal(t, service.StatusActive, e.upstream(hidden.NativeUserID).Status, "admin rows are never written")

	// attaching the hidden row's human gives the same uniform answer as any
	// other membership the caller may not add
	_, dupErr := e.svc.CreateMember(bg, adminA, teamsvc.CreateMemberInput{TeamID: tr.a1.ID, Email: tr.mem["aa1"].User.Email})
	hiddenEmail := e.detail(hidden.ID).User.Email
	_, hidErr := e.svc.CreateMember(bg, adminA, teamsvc.CreateMemberInput{TeamID: tr.a1.ID, Email: hiddenEmail})
	require.ErrorIs(t, dupErr, teamsvc.ErrCannotAddPerson)
	require.ErrorIs(t, hidErr, teamsvc.ErrCannotAddPerson)
	require.ErrorIs(t, hidErr, domain.ErrConflict)
	require.Equal(t, dupErr.Error(), hidErr.Error(), "the hidden-row case is indistinguishable")
	require.NotContains(t, hidErr.Error(), "admin")

	// the platform acts on such a row: it demotes it (NEW-2) instead of skipping it
	pres, err := e.svc.SetTeamStatus(bg, e.rootAdm, tr.a1.ID, domain.StatusActive)
	require.NoError(t, err)
	require.Equal(t, 0, pres.SkippedProtected)
	require.Equal(t, service.RoleUser, e.upstream(hidden.NativeUserID).Role)
	require.Equal(t, service.StatusActive, e.upstream(plain.NativeUserID).Status)

	_, err = e.svc.RemoveMember(bg, e.rootAdm, hidden.ID)
	require.NoError(t, err)
	require.Equal(t, domain.StatusRemoved, e.detail(hidden.ID).Status)
	require.Equal(t, service.StatusDisabled, e.upstream(hidden.NativeUserID).Status)
}

// N7: the genuine platform-admin row cannot be disabled or removed through GateX,
// and nothing changes before the refusal.
func TestPlatformAdminRowCannotBeDisabledOrRemoved(t *testing.T) {
	e := newEnv(t)
	bg := context.Background()
	tr := newTree(e)
	// the platform admin also sits in team A (a second membership of the same person)
	rootMember := e.detail(e.mustMemberOf(e.adminNID))
	res, err := e.svc.CreateMember(bg, e.rootAdm, teamsvc.CreateMemberInput{TeamID: tr.a.ID, Email: rootMember.User.Email})
	require.NoError(t, err)
	require.False(t, res.NewPerson)
	other := res.Member

	before := e.upstream(e.adminNID)
	err = setPerson(e.svc, bg, e.rootAdm, rootMember.GatexUserID, domain.StatusDisabled)
	require.ErrorIs(t, err, teamsvc.ErrPlatformAdminHolder)
	require.ErrorIs(t, err, domain.ErrConflict)
	require.Equal(t, service.StatusActive, e.upstream(other.NativeUserID).Status, "no half state: the A-row was not touched")
	require.Equal(t, domain.StatusActive, e.detail(other.ID).User.Status)
	require.Equal(t, before.Status, e.upstream(e.adminNID).Status)

	require.ErrorIs(t, e.svc.SetMemberStatus(bg, e.rootAdm, rootMember.ID, domain.StatusDisabled), teamsvc.ErrPlatformAdminHolder)
	_, err = e.svc.RemoveMember(bg, e.rootAdm, rootMember.ID)
	require.ErrorIs(t, err, teamsvc.ErrPlatformAdminHolder)
	require.Equal(t, domain.StatusActive, e.detail(rootMember.ID).Status)
	// nor demoted: a root-team team_member row with upstream role admin is no
	// longer protected and the projector would demote the upstream admin
	require.ErrorIs(t, e.svc.SetMemberRole(bg, e.rootAdm, rootMember.ID, domain.RoleTeamMember), teamsvc.ErrPlatformAdminHolder)
	require.Equal(t, domain.RoleTeamAdmin, e.detail(rootMember.ID).Role)
	require.NoError(t, e.svc.SetMemberRole(bg, e.rootAdm, rootMember.ID, domain.RoleTeamAdmin), "restating the role is a no-op")
	require.Equal(t, service.RoleAdmin, e.upstream(e.adminNID).Role)
	// a non-genuine row of the same person is a normal member row
	require.NoError(t, e.svc.SetMemberRole(bg, e.rootAdm, other.ID, domain.RoleTeamAdmin))
	_, err = e.svc.RemoveMember(bg, e.rootAdm, other.ID)
	require.NoError(t, err)
}

// N4: an existing membership whose upstream row was promoted is never reactivated.
func TestPromotedRowIsNeverReactivated(t *testing.T) {
	e := newEnv(t)
	bg := context.Background()
	tr := newTree(e)
	adminA := e.actor(tr.adm["aa"])
	_, m := e.memberEmail(tr.a1, "promo@x.com", domain.RoleTeamMember)
	_, err := e.svc.RemoveMember(bg, e.rootAdm, m.ID)
	require.NoError(t, err)
	e.tamper(m.NativeUserID)

	_, err = e.svc.CreateMember(bg, adminA, teamsvc.CreateMemberInput{TeamID: tr.a1.ID, Email: "promo@x.com"})
	require.ErrorIs(t, err, teamsvc.ErrCannotAddPerson)
	require.Equal(t, domain.StatusRemoved, e.detail(m.ID).Status)
	require.Equal(t, service.StatusDisabled, e.upstream(m.NativeUserID).Status)

	_, err = e.svc.CreateMember(bg, e.rootAdm, teamsvc.CreateMemberInput{TeamID: tr.a1.ID, Email: "promo@x.com"})
	require.ErrorIs(t, err, teamsvc.ErrTamperedAdminRow)
	require.ErrorIs(t, err, domain.ErrConflict)
	require.Equal(t, domain.StatusRemoved, e.detail(m.ID).Status, "nothing reactivated")
	require.Equal(t, service.StatusDisabled, e.upstream(m.NativeUserID).Status)
}

func TestRootTeamAdminRoleIsPlatformOnly(t *testing.T) {
	e := newEnv(t)
	bg := context.Background()
	tr := newTree(e)
	// out of scope for team admins (NotFound), allowed for the platform
	_, err := e.svc.CreateMember(bg, e.actor(tr.adm["aa"]), teamsvc.CreateMemberInput{TeamID: e.root.ID, Email: "x@x.com", Role: domain.RoleTeamAdmin})
	require.ErrorIs(t, err, domain.ErrNotFound)
	_, err = e.svc.CreateMember(bg, e.rootAdm, teamsvc.CreateMemberInput{TeamID: e.root.ID, Email: "x@x.com", Role: domain.RoleTeamAdmin})
	require.NoError(t, err)
}

// M1: no cross-tenant disclosure when attaching an existing human.
func TestExistingHumanDisclosure(t *testing.T) {
	e := newEnv(t)
	bg := context.Background()
	tr := newTree(e)
	res, err := e.svc.CreateMember(bg, e.rootAdm, teamsvc.CreateMemberInput{TeamID: tr.b.ID, Email: "secret@x.com", DisplayName: "Top Secret"})
	require.NoError(t, err)
	_, err = e.db.Exec(`UPDATE gatex_users SET last_login_at = NOW() WHERE id = $1`, res.Person.ID)
	require.NoError(t, err)

	adminA := e.actor(tr.adm["aa"])
	got, err := e.svc.CreateMember(bg, adminA, teamsvc.CreateMemberInput{TeamID: tr.a.ID, Email: "secret@x.com"})
	require.NoError(t, err)
	require.False(t, got.NewPerson)
	require.Equal(t, teamsvc.PersonInfo{ID: res.Person.ID, Email: "secret@x.com"}, got.Person)

	// a human who already lives inside the actor's scope is fully visible
	_, inA1 := e.memberEmail(tr.a1, "known@x.com", domain.RoleTeamMember)
	_ = inA1
	got, err = e.svc.CreateMember(bg, adminA, teamsvc.CreateMemberInput{TeamID: tr.a.ID, Email: "known@x.com"})
	require.NoError(t, err)
	require.NotEmpty(t, got.Person.Status)

	// and the platform sees everything
	got, err = e.svc.CreateMember(bg, e.rootAdm, teamsvc.CreateMemberInput{TeamID: tr.a1.ID, Email: "secret@x.com"})
	require.NoError(t, err)
	require.Equal(t, "Top Secret", got.Person.DisplayName)
	require.NotNil(t, got.Person.LastLoginAt)
}

// M2: every upstream admin row is reported; non-bootstrap ones are suspicious.
func TestReconcileReportsAdminRows(t *testing.T) {
	var buf bytes.Buffer
	old := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&buf, &slog.HandlerOptions{Level: slog.LevelDebug})))
	t.Cleanup(func() { slog.SetDefault(old) })

	e := newEnv(t)
	bg := context.Background()
	a := e.team(e.root, "aa")
	_, plain := e.member(a, domain.RoleTeamMember)
	_, rootMember := e.member(e.root, domain.RoleTeamMember)
	e.tamper(plain.NativeUserID)
	e.tamper(rootMember.NativeUserID)

	rep, err := e.svc.Reconcile(bg, e.rootAdm, e.root.Path)
	require.NoError(t, err)
	byMember := map[int64]teamsvc.AdminRow{}
	for _, r := range rep.AdminRows {
		byMember[r.MemberID] = r
	}
	boot := byMember[e.mustMemberOf(e.adminNID)]
	require.True(t, boot.InRootTeam)
	require.False(t, boot.Suspicious, "the bootstrap admin row is expected")
	require.True(t, byMember[plain.ID].Suspicious)
	require.False(t, byMember[plain.ID].InRootTeam)
	require.True(t, byMember[rootMember.ID].Suspicious, "root member that is not a team_admin")
	require.Contains(t, buf.String(), "suspicious upstream admin row")
	require.Contains(t, buf.String(), "level=ERROR")
	// reported, never changed
	require.Equal(t, service.RoleAdmin, e.upstream(plain.NativeUserID).Role)
	var roleTampers int
	for _, tp := range rep.Tampered {
		if tp.Field == "role" && tp.MemberID == plain.ID {
			roleTampers++
		}
	}
	require.Equal(t, 1, roleTampers)
	// a team_admin in the root team with an admin row is the legitimate shape
	require.Len(t, byMember, 3)
}

// M4: Preflight surfaces the operational prerequisites.
func TestPreflightWarnings(t *testing.T) {
	e := newEnv(t)
	for _, w := range e.svc.Preflight(context.Background()) {
		require.Equal(t, "pool_unlimited", w.Code, "an unlimited pool is the only warning on a default environment")
	}
	e.settings.ungrouped, e.settings.register, e.settings.back = true, true, true
	// Service reads the settings value through the interface, not a copy
	w := e.svc.Preflight(context.Background())
	codes := []string{}
	for _, x := range w {
		codes = append(codes, x.Code)
	}
	require.Subset(t, codes, []string{"ungrouped_key_scheduling", "registration_enabled", "backend_mode"})
	for _, x := range w {
		require.NotEmpty(t, x.Message)
	}
}

// M7 + L2.
func TestNewRequiresCachesAndClampsPasswordCost(t *testing.T) {
	e := newEnv(t)
	for name, mut := range map[string]func(*teamsvc.Deps){
		"auth cache":     func(d *teamsvc.Deps) { d.AuthCache = nil },
		"billing cache":  func(d *teamsvc.Deps) { d.BillingCache = nil },
		"person creds":   func(d *teamsvc.Deps) { d.PersonSessions = nil },
		"sessions":       func(d *teamsvc.Deps) { d.Sessions = nil },
		"api key lister": func(d *teamsvc.Deps) { d.APIKeys = nil },
		"redeem codes":   func(d *teamsvc.Deps) { d.RedeemCodes = nil },
	} {
		d := e.deps()
		mut(&d)
		_, err := teamsvc.New(e.st, d)
		require.Error(t, err, name)
	}
	// the balance history may be opted out of explicitly
	d0 := e.deps()
	d0.RedeemCodes, d0.NoBalanceHistory = nil, true
	_, err := teamsvc.New(e.st, d0)
	require.NoError(t, err)
	// production path: a low PasswordCost is raised to bcrypt.DefaultCost
	d := teamsvc.Deps{Users: e.flaky, Admin: e.admin, Sessions: e.sessions, Settings: e.settings, APIKeys: e.apiKeys,
		AuthCache: e.cache, BillingCache: e.cache, PersonSessions: e.people, RedeemCodes: e.redeem}
	d.PasswordCost = bcrypt.MinCost
	svc, err := teamsvc.New(e.st, d)
	require.NoError(t, err)
	a := e.team(e.root, "aa")
	res, err := svc.CreateMember(context.Background(), e.rootAdm, teamsvc.CreateMemberInput{TeamID: a.ID, Email: "cost@x.com"})
	require.NoError(t, err)
	u, err := e.st.GetUserByIDRaw(context.Background(), res.Person.ID)
	require.NoError(t, err)
	cost, err := bcrypt.Cost([]byte(u.PasswordHash))
	require.NoError(t, err)
	require.GreaterOrEqual(t, cost, bcrypt.DefaultCost)
}

// L6: ledger listings mask counterparts outside the viewer's scope.
func TestLedgerMasksOutOfScopeCounterparts(t *testing.T) {
	e := newEnv(t)
	bg := context.Background()
	tr := newTree(e)
	inA, inB := tr.mem["aa"], tr.mem["bb"]
	ext := inB.NativeUserID
	own := inA.NativeUserID
	row := &domain.BalanceTransfer{FromNativeUserID: &ext, ToNativeUserID: &own, Amount: 3, Kind: domain.TransferKindTransfer, Notes: "secret-b-note"}
	require.NoError(t, e.st.InsertBalanceTransfer(bg, row))
	// platform mint into A: the actor (admin row) is external to A-admin
	_, err := e.svc.Mint(bg, e.rootAdm, teamsvc.MintInput{MemberID: inA.ID, Amount: 2, Notes: "platform-note"})
	require.NoError(t, err)

	adminA := e.actor(tr.adm["aa"])
	views, _, err := e.svc.ListMemberTransfers(bg, adminA, inA.ID, store.TransferFilter{}, store.Page{})
	require.NoError(t, err)
	require.Len(t, views, 2)
	for _, v := range views {
		switch v.Kind {
		case domain.TransferKindTransfer:
			require.True(t, v.FromExternal)
			require.Nil(t, v.From)
			require.Equal(t, own, *v.To)
			require.Empty(t, v.Notes)
		case domain.TransferKindMint:
			require.True(t, v.ActorExternal)
			require.Nil(t, v.ActorMemberID)
			require.Empty(t, v.Notes)
		}
	}
	teamViews, _, err := e.svc.ListTransfers(bg, adminA, tr.a.ID, store.TransferFilter{}, store.Page{})
	require.NoError(t, err)
	for _, v := range teamViews {
		require.NotContains(t, v.Notes, "note")
	}
	// the platform sees everything unmasked
	pviews, _, err := e.svc.ListMemberTransfers(bg, e.rootAdm, inA.ID, store.TransferFilter{}, store.Page{})
	require.NoError(t, err)
	notes := []string{}
	for _, v := range pviews {
		require.False(t, v.FromExternal || v.ToExternal || v.ActorExternal)
		notes = append(notes, v.Notes)
	}
	require.ElementsMatch(t, []string{"secret-b-note", "platform-note"}, notes)
	require.True(t, strings.Contains(strings.Join(notes, ","), "secret"))
}

// NEW-A: a platform admin whose upstream email drifted is still a protected row:
// never demoted, never disabled or removed, only reported.
func TestDriftedPlatformAdminRowIsNeverDemoted(t *testing.T) {
	e := newEnv(t)
	bg := context.Background()
	newTree(e)
	root := e.detail(e.mustMemberOf(e.adminNID))
	_, err := e.db.Exec(`UPDATE gatex_gateway_users SET email = 'drifted@aistack.gatex' WHERE id = $1`, e.adminNID)
	require.NoError(t, err)

	// the reviewer's sequence: a no-op "enable", then a "disable"
	_, err = e.svc.SetPersonStatus(bg, e.rootAdm, root.GatexUserID, domain.StatusActive)
	require.NoError(t, err)
	require.Equal(t, service.RoleAdmin, e.upstream(e.adminNID).Role, "the drifted platform admin must stay an admin")
	_, err = e.svc.SetPersonStatus(bg, e.rootAdm, root.GatexUserID, domain.StatusDisabled)
	require.ErrorIs(t, err, teamsvc.ErrPlatformAdminHolder)
	require.Equal(t, domain.StatusActive, e.detail(root.ID).User.Status)

	require.ErrorIs(t, e.svc.SetMemberStatus(bg, e.rootAdm, root.ID, domain.StatusDisabled), teamsvc.ErrPlatformAdminHolder)
	_, err = e.svc.RemoveMember(bg, e.rootAdm, root.ID)
	require.ErrorIs(t, err, teamsvc.ErrPlatformAdminHolder)
	require.ErrorIs(t, e.svc.ForceLogoutMember(bg, e.rootAdm, root.ID), teamsvc.ErrPlatformAdminHolder)
	_, err = e.svc.ContainTamperedAdminRow(bg, e.rootAdm, root.ID)
	require.ErrorIs(t, err, teamsvc.ErrPlatformAdminHolder)

	// reported as an anomaly, never acted on, even with ContainTampered
	rep, err := e.svc.ReconcileWith(bg, e.rootAdm, e.root.Path, teamsvc.ReconcileOptions{ContainTampered: true})
	require.NoError(t, err)
	require.NotContains(t, rep.ContainedTampered, root.ID)
	var reasons []string
	for _, an := range rep.AdminRowAnomalies {
		if an.MemberID == root.ID {
			reasons = append(reasons, an.Reason)
		}
	}
	require.Len(t, reasons, 1)
	require.Contains(t, reasons[0], "email")
	require.Equal(t, service.RoleAdmin, e.upstream(e.adminNID).Role)

	// other anomaly reasons: the person is disabled in GateX
	_, err = e.db.Exec(`UPDATE gatex_users SET status = 'disabled', disabled_reason = 'admin' WHERE id = $1`, root.GatexUserID)
	require.NoError(t, err)
	rep, err = e.svc.Reconcile(bg, e.rootAdm, e.root.Path)
	require.NoError(t, err)
	reasons = nil
	for _, an := range rep.AdminRowAnomalies {
		if an.MemberID == root.ID {
			reasons = append(reasons, an.Reason)
		}
	}
	require.Len(t, reasons, 1)
	require.Contains(t, reasons[0], "person is disabled")
	require.Equal(t, service.RoleAdmin, e.upstream(e.adminNID).Role)
	// a healthy platform admin is not an anomaly
	_, err = e.db.Exec(`UPDATE gatex_users SET status = 'active', disabled_reason = NULL WHERE id = $1`, root.GatexUserID)
	require.NoError(t, err)
	_, err = e.db.Exec(`UPDATE gatex_gateway_users SET email = 'admin@aistack.gatex' WHERE id = $1`, e.adminNID)
	require.NoError(t, err)
	rep, err = e.svc.Reconcile(bg, e.rootAdm, e.root.Path)
	require.NoError(t, err)
	require.Empty(t, rep.AdminRowAnomalies)
}

// NEW-A: a promoted member row is still demoted by platform operations, in a
// business team and in the root team (where its upstream email is the synthetic one).
func TestPromotedSyntheticRowsAreStillDemoted(t *testing.T) {
	e := newEnv(t)
	bg := context.Background()
	tr := newTree(e)
	for name, team := range map[string]*domain.Team{"business": tr.a, "root": e.root} {
		t.Run(name, func(t *testing.T) {
			_, m := e.member(team, domain.RoleTeamMember)
			require.Contains(t, e.upstream(m.NativeUserID).Email, team.Code+"-")
			e.tamper(m.NativeUserID)
			require.NoError(t, e.svc.SetMemberStatus(bg, e.rootAdm, m.ID, domain.StatusDisabled))
			up := e.upstream(m.NativeUserID)
			require.Equal(t, service.RoleUser, up.Role)
			require.Equal(t, service.StatusDisabled, up.Status)
		})
	}
}
