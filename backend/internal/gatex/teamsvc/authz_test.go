//go:build integration

package teamsvc_test

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/Wei-Shaw/sub2api/internal/gatex/domain"
	"github.com/Wei-Shaw/sub2api/internal/gatex/store"
	"github.com/Wei-Shaw/sub2api/internal/gatex/teamsvc"
)

type outcome string

const (
	ok        outcome = "ok"
	notFound  outcome = "not_found"
	forbidden outcome = "forbidden"
	// refused: authorised, but upstream itself refuses (cannot disable an admin row).
	refused outcome = "upstream_refused"
)

func classify(err error) outcome {
	switch {
	case err == nil:
		return ok
	case errors.Is(err, domain.ErrNotFound):
		return notFound
	case errors.Is(err, teamsvc.ErrForbidden):
		return forbidden
	case strings.Contains(err.Error(), "ADMIN_DISABLE_FORBIDDEN"):
		return refused
	default:
		return outcome("other: " + err.Error())
	}
}

// tree: root -> A -> A1, root -> B
type tree struct {
	root, a, a1, b *domain.Team
	// one standing member per team (a funded team admin and a plain member)
	adm map[string]*domain.MemberDetail // team code -> admin
	mem map[string]*domain.MemberDetail // team code -> member
}

func newTree(e *env) *tree {
	tr := &tree{root: e.root, adm: map[string]*domain.MemberDetail{}, mem: map[string]*domain.MemberDetail{}}
	tr.a = e.team(e.root, "aa")
	tr.a1 = e.team(tr.a, "aa1")
	tr.b = e.team(e.root, "bb")
	e.fund(e.adminNID, 1000)
	for _, tm := range []*domain.Team{tr.a, tr.a1, tr.b} {
		_, adm := e.member(tm, domain.RoleTeamAdmin)
		_, mem := e.member(tm, domain.RoleTeamMember)
		e.fund(adm.NativeUserID, 100)
		e.fund(mem.NativeUserID, 50)
		tr.adm[tm.Code], tr.mem[tm.Code] = adm, mem
	}
	return tr
}

type actorCase struct {
	name string
	a    teamsvc.Actor
	// own team code ("" for platform)
	own string
}

// scratchTeam creates a fresh empty child of parent; scratchMember a fresh
// member of team. Both are created with the platform actor so the operation
// under test sees an in-scope or out-of-scope target purely by position.
func (e *env) scratchTeam(parent *domain.Team) *domain.Team { return e.team(parent, uniq("sc")) }

type teamOp struct {
	name string
	// platformOnly: in-scope team admins get forbidden.
	platformOnly bool
	// ownForbidden: forbidden when the target is the actor's own team.
	ownForbidden bool
	// scratch: the op runs against a fresh child of the target.
	scratch bool
	run     func(e *env, a teamsvc.Actor, t *domain.Team) error
}

type memberOp struct {
	name         string
	platformOnly bool
	// selfForbidden: forbidden when the target is the actor's own member row
	// (covered by TestSelfProtection; the matrix targets never are the actor).
	scratch bool // a fresh member of the target's team
	run     func(e *env, a teamsvc.Actor, m *domain.MemberDetail) error
}

// methodOf maps each matrix operation to the Service method it exercises.
var methodOf = map[string]string{
	"GetTeam": "GetTeam", "ListMembers": "ListMembers", "ListMembersSubtree": "ListMembers", "Counts": "Counts",
	"TeamBalances": "TeamBalances", "TeamBalancesSubtree": "TeamBalances",
	"ListTransfers": "ListTransfers", "CreateChildTeam": "CreateTeam", "RenameTeam": "RenameTeam",
	"DisableTeam": "SetTeamStatus", "EnableTeam": "SetTeamStatus", "MoveTeam": "MoveTeam", "DeleteTeam": "DeleteTeam",
	"PurgeTeam": "PurgeTeam", "CreateMemberNewHuman": "CreateMember", "CreateMemberExistingHuman": "CreateMember",
	"GetTeamGroups": "GetTeamGroups", "SetTeamGroupsEmpty": "SetTeamGroups",
	"GetMember": "GetMember", "SetMemberRole": "SetMemberRole", "DisableMember": "SetMemberStatus",
	"EnableMember": "SetMemberStatus", "RemoveMember": "RemoveMember", "ForceLogout": "ForceLogoutMember",
	"ListKeys": "ListMemberKeys", "ListMemberTransfers": "ListMemberTransfers", "TransferTo": "Transfer",
	"ReclaimFrom": "Transfer", "Mint": "Mint", "ImportKey": "ImportKey", "Deduct": "Deduct", "ContainTampered": "ContainTamperedAdminRow",
	"ListTeamKeys": "ListTeamKeys", "ListTeamKeysSubtree": "ListTeamKeys", "ListMemberLimits": "ListMemberLimits",
	"SetKeyStatus": "SetKeyStatus", "SetMemberLimits": "SetMemberLimits", "SetMemberQuotas": "SetMemberLimits",
	"ResetMemberQuotaWindow": "ResetMemberQuotaWindow", "GetMemberLimits": "GetMemberLimits",
	"CreateMemberKey": "CreateMemberKey", "UpdateMemberKey": "UpdateMemberKey", "DeleteMemberKey": "DeleteMemberKey",
	"MemberCallableModels": "MemberCallableModels", "ScopeImportedKey": "ScopeImportedKey",
}

// authorisedWithoutImporter: this environment has no key importer, and that
// check comes after the scope and platform checks, so reaching it means the
// call was authorised.
func authorisedWithoutImporter(err error) error {
	if errors.Is(err, teamsvc.ErrKeyImportUnavailable) {
		return nil
	}
	return err
}

// keyOf gives the member an API key and returns its id.
func (e *env) keyOf(nativeID int64) int64 {
	e.t.Helper()
	var id int64
	require.NoError(e.t, e.db.QueryRow(`INSERT INTO api_keys (user_id, key, name) VALUES ($1, $2, 'k') RETURNING id`,
		nativeID, "sk-"+uniq("authz-key-value-")).Scan(&id))
	return id
}

func teamOps() []teamOp {
	bg := context.Background()
	return []teamOp{
		{name: "GetTeam", run: func(e *env, a teamsvc.Actor, t *domain.Team) error { _, err := e.svc.GetTeam(bg, a, t.ID); return err }},
		{name: "ListMembers", run: func(e *env, a teamsvc.Actor, t *domain.Team) error {
			_, _, err := e.svc.ListMembers(bg, a, t.ID, teamsvc.MemberQuery{})
			return err
		}},
		{name: "ListMembersSubtree", run: func(e *env, a teamsvc.Actor, t *domain.Team) error {
			_, _, err := e.svc.ListMembers(bg, a, t.ID, teamsvc.MemberQuery{Subtree: true})
			return err
		}},
		{name: "Counts", run: func(e *env, a teamsvc.Actor, t *domain.Team) error {
			_, err := e.svc.Counts(bg, a, t.ID, true)
			return err
		}},
		{name: "TeamBalances", run: func(e *env, a teamsvc.Actor, t *domain.Team) error {
			_, err := e.svc.TeamBalances(bg, a, t.ID, false, store.Page{})
			return err
		}},
		{name: "TeamBalancesSubtree", run: func(e *env, a teamsvc.Actor, t *domain.Team) error {
			_, err := e.svc.TeamBalances(bg, a, t.ID, true, store.Page{})
			return err
		}},
		{name: "ListTransfers", run: func(e *env, a teamsvc.Actor, t *domain.Team) error {
			_, _, err := e.svc.ListTransfers(bg, a, t.ID, store.TransferFilter{}, store.Page{})
			return err
		}},
		{name: "CreateChildTeam", run: func(e *env, a teamsvc.Actor, t *domain.Team) error {
			_, err := e.svc.CreateTeam(bg, a, t.ID, uniq("cc"), "child")
			return err
		}},
		{name: "RenameTeam", run: func(e *env, a teamsvc.Actor, t *domain.Team) error {
			return e.svc.RenameTeam(bg, a, t.ID, "renamed "+t.Code)
		}},
		{name: "DisableTeam", ownForbidden: true, run: func(e *env, a teamsvc.Actor, t *domain.Team) error {
			err := setTeam(e.svc, bg, a, t.ID, domain.StatusDisabled)
			if err == nil {
				require.NoError(e.t, setTeam(e.svc, bg, e.rootAdm, t.ID, domain.StatusActive))
			}
			return err
		}},
		{name: "EnableTeam", ownForbidden: true, run: func(e *env, a teamsvc.Actor, t *domain.Team) error {
			return setTeam(e.svc, bg, a, t.ID, domain.StatusActive)
		}},
		{name: "MoveTeam", platformOnly: true, scratch: true, run: func(e *env, a teamsvc.Actor, t *domain.Team) error {
			return e.svc.MoveTeam(bg, a, t.ID, e.root.ID)
		}},
		{name: "DeleteTeam", platformOnly: true, scratch: true, run: func(e *env, a teamsvc.Actor, t *domain.Team) error {
			_, err := e.svc.DeleteTeam(bg, a, t.ID)
			return err
		}},
		{name: "PurgeTeam", platformOnly: true, scratch: true, run: func(e *env, a teamsvc.Actor, t *domain.Team) error {
			_, err := e.svc.PurgeTeam(bg, a, t.ID)
			return err
		}},
		{name: "CreateMemberNewHuman", run: func(e *env, a teamsvc.Actor, t *domain.Team) error {
			_, err := e.svc.CreateMember(bg, a, teamsvc.CreateMemberInput{TeamID: t.ID, Email: uniq("n") + "@example.com"})
			return err
		}},
		{name: "CreateMemberExistingHuman", run: func(e *env, a teamsvc.Actor, t *domain.Team) error {
			// an existing human from another (out-of-everyone's-scope) team
			email := uniq("ex") + "@example.com"
			e.memberEmail(e.scratchTeam(e.root), email, domain.RoleTeamMember)
			_, err := e.svc.CreateMember(bg, a, teamsvc.CreateMemberInput{TeamID: t.ID, Email: email})
			return err
		}},
		{name: "GetTeamGroups", run: func(e *env, a teamsvc.Actor, t *domain.Team) error {
			_, err := e.svc.GetTeamGroups(bg, a, t.ID)
			return err
		}},
		{name: "SetTeamGroupsEmpty", run: func(e *env, a teamsvc.Actor, t *domain.Team) error {
			_, err := e.svc.SetTeamGroups(bg, a, t.ID, nil)
			return err
		}},
		{name: "ListTeamKeys", run: func(e *env, a teamsvc.Actor, t *domain.Team) error {
			_, _, err := e.svc.ListTeamKeys(bg, a, t.ID, teamsvc.KeyQuery{})
			return err
		}},
		{name: "ListTeamKeysSubtree", run: func(e *env, a teamsvc.Actor, t *domain.Team) error {
			_, _, err := e.svc.ListTeamKeys(bg, a, t.ID, teamsvc.KeyQuery{Subtree: true})
			return err
		}},
		{name: "ListMemberLimits", run: func(e *env, a teamsvc.Actor, t *domain.Team) error {
			_, _, err := e.svc.ListMemberLimits(bg, a, t.ID, true, store.Page{})
			return err
		}},
	}
}

func memberOps() []memberOp {
	bg := context.Background()
	return []memberOp{
		{name: "GetMember", run: func(e *env, a teamsvc.Actor, m *domain.MemberDetail) error {
			_, err := e.svc.GetMember(bg, a, m.ID)
			return err
		}},
		{name: "SetMemberRole", run: func(e *env, a teamsvc.Actor, m *domain.MemberDetail) error {
			return e.svc.SetMemberRole(bg, a, m.ID, domain.RoleTeamMember)
		}},
		{name: "DisableMember", run: func(e *env, a teamsvc.Actor, m *domain.MemberDetail) error {
			return e.svc.SetMemberStatus(bg, a, m.ID, domain.StatusDisabled)
		}},
		{name: "EnableMember", run: func(e *env, a teamsvc.Actor, m *domain.MemberDetail) error {
			return e.svc.SetMemberStatus(bg, a, m.ID, domain.StatusActive)
		}},
		{name: "RemoveMember", scratch: true, run: func(e *env, a teamsvc.Actor, m *domain.MemberDetail) error {
			_, err := e.svc.RemoveMember(bg, a, m.ID)
			return err
		}},
		{name: "ForceLogout", run: func(e *env, a teamsvc.Actor, m *domain.MemberDetail) error {
			return e.svc.ForceLogoutMember(bg, a, m.ID)
		}},
		{name: "ListKeys", run: func(e *env, a teamsvc.Actor, m *domain.MemberDetail) error {
			_, _, err := e.svc.ListMemberKeys(bg, a, m.ID, 1, 10)
			return err
		}},
		{name: "ListMemberTransfers", run: func(e *env, a teamsvc.Actor, m *domain.MemberDetail) error {
			_, _, err := e.svc.ListMemberTransfers(bg, a, m.ID, store.TransferFilter{}, store.Page{})
			return err
		}},
		{name: "TransferTo", run: func(e *env, a teamsvc.Actor, m *domain.MemberDetail) error {
			_, err := e.svc.Transfer(bg, a, teamsvc.TransferInput{MemberID: m.ID, Amount: 0.5, Direction: teamsvc.DirectionGrant})
			return err
		}},
		{name: "ReclaimFrom", run: func(e *env, a teamsvc.Actor, m *domain.MemberDetail) error {
			_, err := e.svc.Transfer(bg, a, teamsvc.TransferInput{MemberID: m.ID, Amount: 0.5, Direction: teamsvc.DirectionReclaim})
			return err
		}},
		{name: "SetKeyStatus", run: func(e *env, a teamsvc.Actor, m *domain.MemberDetail) error {
			_, err := e.svc.SetKeyStatus(bg, a, e.keyOf(m.NativeUserID), teamsvc.KeyStatusInactive)
			return err
		}},
		{name: "SetMemberLimits", run: func(e *env, a teamsvc.Actor, m *domain.MemberDetail) error {
			n := 7
			_, err := e.svc.SetMemberLimits(bg, a, m.ID, teamsvc.LimitsInput{Concurrency: &n})
			return err
		}},
		{name: "GetMemberLimits", run: func(e *env, a teamsvc.Actor, m *domain.MemberDetail) error {
			_, err := e.svc.GetMemberLimits(bg, a, m.ID)
			return err
		}},
		{name: "SetMemberQuotas", run: func(e *env, a teamsvc.Actor, m *domain.MemberDetail) error {
			lim := 3.0
			qs := []teamsvc.PlatformQuotaInput{{Platform: "anthropic", DailyLimitUSD: &lim}}
			_, err := e.svc.SetMemberLimits(bg, a, m.ID, teamsvc.LimitsInput{Quotas: &qs})
			return err
		}},
		{name: "ResetMemberQuotaWindow", run: func(e *env, a teamsvc.Actor, m *domain.MemberDetail) error {
			// The target has a quota whoever asks, so a permitted reset succeeds.
			_, err := e.db.Exec(`INSERT INTO user_platform_quotas (user_id, platform, daily_limit_usd)
SELECT $1, 'anthropic', 5 WHERE NOT EXISTS (SELECT 1 FROM user_platform_quotas WHERE user_id = $1 AND platform = 'anthropic' AND deleted_at IS NULL)`, m.NativeUserID)
			require.NoError(e.t, err)
			_, err = e.svc.ResetMemberQuotaWindow(bg, a, m.ID, "anthropic", teamsvc.QuotaWindowDaily)
			return err
		}},
		{name: "ContainTampered", platformOnly: true, run: func(e *env, a teamsvc.Actor, m *domain.MemberDetail) error {
			_, err := e.svc.ContainTamperedAdminRow(bg, a, m.ID)
			return err
		}},
		{name: "Mint", platformOnly: true, run: func(e *env, a teamsvc.Actor, m *domain.MemberDetail) error {
			_, err := e.svc.Mint(bg, a, teamsvc.MintInput{MemberID: m.ID, Amount: 1})
			return err
		}},
		{name: "ImportKey", platformOnly: true, run: func(e *env, a teamsvc.Actor, m *domain.MemberDetail) error {
			_, _, err := e.svc.ImportKey(bg, a, teamsvc.ImportKeyInput{MemberID: m.ID, Name: "k", Key: "sk-" + uniq("authz-import-"), GroupID: 1})
			return authorisedWithoutImporter(err)
		}},
		{name: "CreateMemberKey", platformOnly: true, run: func(e *env, a teamsvc.Actor, m *domain.MemberDetail) error {
			_, err := e.svc.CreateMemberKey(bg, a, teamsvc.ImportKeyInput{MemberID: m.ID, Name: "k", GroupID: 1})
			return authorisedWithoutImporter(err)
		}},
		{name: "UpdateMemberKey", platformOnly: true, run: func(e *env, a teamsvc.Actor, m *domain.MemberDetail) error {
			name := "renamed"
			_, _, err := e.svc.UpdateMemberKey(bg, a, e.keyOf(m.NativeUserID), teamsvc.KeyUpdate{Name: &name})
			return authorisedWithoutImporter(err)
		}},
		{name: "DeleteMemberKey", platformOnly: true, run: func(e *env, a teamsvc.Actor, m *domain.MemberDetail) error {
			_, err := e.svc.DeleteMemberKey(bg, a, e.keyOf(m.NativeUserID))
			return authorisedWithoutImporter(err)
		}},
		{name: "MemberCallableModels", platformOnly: true, run: func(e *env, a teamsvc.Actor, m *domain.MemberDetail) error {
			_, err := e.svc.MemberCallableModels(bg, a, m.ID)
			return err
		}},
		{name: "ScopeImportedKey", platformOnly: true, run: func(e *env, a teamsvc.Actor, m *domain.MemberDetail) error {
			_, _, err := e.svc.ScopeImportedKey(bg, a, e.keyOf(m.NativeUserID), []string{"some-model"})
			return authorisedWithoutImporter(err)
		}},
		{name: "Deduct", platformOnly: true, run: func(e *env, a teamsvc.Actor, m *domain.MemberDetail) error {
			_, err := e.svc.Deduct(bg, a, teamsvc.DeductInput{MemberID: m.ID, Amount: 1})
			// The balance check runs after scope and platform checks: reaching it means authorised.
			if errors.Is(err, teamsvc.ErrMemberBalanceInsufficient) {
				return nil
			}
			return err
		}},
	}
}

// expectation encodes the rule table of design section 5.
func expectation(ac actorCase, inScope bool, platformOnly, ownTeamForbidden bool, targetTeam string) outcome {
	if ac.name == "member-A" {
		return forbidden // a team_member may do nothing except read its own context
	}
	if !inScope {
		return notFound
	}
	if platformOnly && !ac.a.IsPlatform() {
		return forbidden
	}
	if ownTeamForbidden && !ac.a.IsPlatform() && ac.own == targetTeam {
		return forbidden
	}
	return ok
}

// TestAuthorizationMatrix is the one table-driven authorisation test: every
// operation x actor x target of the tree root -> A -> A1, root -> B.
func TestAuthorizationMatrix(t *testing.T) {
	e := newEnv(t)
	tr := newTree(e)
	teams := map[string]*domain.Team{"A": tr.a, "A1": tr.a1, "B": tr.b}
	scope := map[string]string{"A": tr.a.Path, "A1": tr.a1.Path, "B": tr.b.Path}
	actors := []actorCase{
		{"admin-A", e.actor(tr.adm["aa"]), "aa"},
		{"admin-A1", e.actor(tr.adm["aa1"]), "aa1"},
		{"admin-B", e.actor(tr.adm["bb"]), "bb"},
		{"member-A", e.actor(tr.mem["aa"]), "aa"},
		{"platform", e.rootAdm, ""},
	}
	codeOf := map[string]string{"A": "aa", "A1": "aa1", "B": "bb"}

	for _, op := range teamOps() {
		for _, ac := range actors {
			for _, tn := range []string{"A", "A1", "B"} {
				t.Run(fmt.Sprintf("team/%s/%s/%s", op.name, ac.name, tn), func(t *testing.T) {
					target := teams[tn]
					if op.scratch {
						target = e.scratchTeam(target)
					}
					inScope := domain.InScope(ac.a.Scope(), scope[tn])
					want := expectation(ac, inScope, op.platformOnly, op.ownForbidden, codeOf[tn])
					got := classify(op.run(e, ac.a, target))
					require.Equal(t, want, got)
				})
			}
		}
	}

	// A team admin of one team has no scope outside; the root team itself is
	// out of scope for every business-team admin and untouchable for all.
	for _, ac := range actors {
		t.Run("team/root/"+ac.name, func(t *testing.T) {
			want := notFound
			switch ac.name {
			case "member-A":
				want = forbidden
			case "platform":
				want = ok // GetTeam works; disabling is checked below
			}
			_, err := e.svc.GetTeam(context.Background(), ac.a, e.root.ID)
			require.Equal(t, want, classify(err))
		})
	}
	// root can never be disabled
	require.ErrorIs(t, setTeam(e.svc, context.Background(), e.rootAdm, e.root.ID, domain.StatusDisabled), domain.ErrRootImmutable)

	for _, op := range memberOps() {
		for _, ac := range actors {
			for _, tn := range []string{"A", "A1", "B", "A1-adminrow"} {
				t.Run(fmt.Sprintf("member/%s/%s/%s", op.name, ac.name, tn), func(t *testing.T) {
					teamName, adminRow := tn, false
					if tn == "A1-adminrow" {
						teamName, adminRow = "A1", true
					}
					target := tr.mem[codeOf[teamName]]
					if op.scratch || adminRow {
						_, target = e.member(teams[teamName], domain.RoleTeamMember)
						if adminRow {
							e.fund(target.NativeUserID, 20)
							e.tamper(target.NativeUserID)
						}
					}
					inScope := domain.InScope(ac.a.Scope(), scope[teamName])
					want := expectation(ac, inScope, op.platformOnly, false, "")
					if adminRow && ac.name != "member-A" {
						// admin rows are invisible to every non-platform actor, in scope or not
						want = notFound
						if ac.a.IsPlatform() {
							want = ok // the projector skips tampered admin rows instead of failing
						}
					}
					got := classify(op.run(e, ac.a, target))
					require.Equal(t, want, got)
				})
			}
		}
	}

	// ListTeams: members get nothing; admins see exactly their subtree.
	for _, ac := range actors {
		t.Run("teams/ListTeams/"+ac.name, func(t *testing.T) {
			got, err := e.svc.ListTeams(context.Background(), ac.a)
			if ac.name == "member-A" {
				require.ErrorIs(t, err, teamsvc.ErrForbidden)
				return
			}
			require.NoError(t, err)
			for _, tm := range got {
				require.True(t, domain.InScope(ac.a.Scope(), tm.Path), "%s leaked team %s", ac.name, tm.Code)
			}
			if ac.a.IsPlatform() {
				require.GreaterOrEqual(t, len(got), 4)
			}
		})
	}

	// ListTeamSummaries: the same teams as ListTeams, and a count that never
	// includes a row the actor cannot list.
	for _, ac := range actors {
		t.Run("teams/ListTeamSummaries/"+ac.name, func(t *testing.T) {
			got, err := e.svc.ListTeamSummaries(context.Background(), ac.a)
			if ac.name == "member-A" {
				require.ErrorIs(t, err, teamsvc.ErrForbidden)
				return
			}
			require.NoError(t, err)
			plain, err := e.svc.ListTeams(context.Background(), ac.a)
			require.NoError(t, err)
			require.Len(t, got, len(plain))
			for i, tm := range got {
				require.Equal(t, plain[i].ID, tm.ID)
				require.True(t, domain.InScope(ac.a.Scope(), tm.Path), "%s leaked team %s", ac.name, tm.Code)
				_, listed, err := e.svc.ListMembers(context.Background(), ac.a, tm.ID, teamsvc.MemberQuery{})
				require.NoError(t, err)
				require.Equal(t, listed, tm.MemberCount, "%s: team %s", ac.name, tm.Code)
			}
		})
	}

	// Root-team actors cannot be built for non-platform callers, whatever the
	// upstream role of the row (C1).
	rootMem, err := e.svc.CreateMember(context.Background(), e.rootAdm, teamsvc.CreateMemberInput{TeamID: e.root.ID, Email: "rootm@example.com", Role: domain.RoleTeamAdmin})
	require.NoError(t, err)
	for _, role := range []string{"user", "admin"} {
		_, err := teamsvc.NewMemberActor(e.detail(rootMem.Member.ID), role)
		require.ErrorIs(t, err, teamsvc.ErrForbidden, role)
	}

	// Coverage: every exported Service method must appear in this matrix (or be
	// listed as exempt) so a new operation cannot ship without an isolation case.
	covered := map[string]bool{"ListPeople": true, "SetPersonStatus": true, "ResetPersonPassword": true,
		"ListPersonMemberships": true, "ForceLogoutPerson": true, "CreatePerson": true, "DeletePerson": true, "SettleMember": true, "ResolveNativeUsers": true, "SearchNativeUsers": true, "ListAllTransfers": true, "ListLeftovers": true,
		"ListOwnTransfers": true, "OwnKeyModels": true, "Reconcile": true, "ReconcileWith": true, "Context": true, "ListTeams": true, "ListTeamSummaries": true}
	for _, op := range teamOps() {
		covered[methodOf[op.name]] = true
	}
	for _, op := range memberOps() {
		covered[methodOf[op.name]] = true
	}
	exempt := map[string]string{"Preflight": "no actor, reads settings only", "ProjectionLimit": "no actor, reports a number", "DrainPending": "infrastructure called by the wiring, no actor", "DrainPendingWith": "infrastructure called by the wiring, no actor", "PendingStats": "infrastructure called by the wiring, no actor"}
	typ := reflect.TypeOf(e.svc)
	for i := 0; i < typ.NumMethod(); i++ {
		name := typ.Method(i).Name
		if _, ok := exempt[name]; ok {
			continue
		}
		require.True(t, covered[name], "exported Service method %s is missing from the isolation matrix", name)
	}
	for op, m := range methodOf {
		_, found := typ.MethodByName(m)
		require.True(t, found, "matrix op %s maps to unknown method %s", op, m)
	}

	// Person-level operations and Reconcile: platform only, and a team admin is told so
	// directly (there is no target scope to hide).
	for _, ac := range actors {
		t.Run("people/"+ac.name, func(t *testing.T) {
			want := forbidden
			if ac.a.IsPlatform() {
				want = ok
			}
			bg := context.Background()
			_, _, err := e.svc.ListPeople(bg, ac.a, store.ListUsersFilter{}, store.Page{})
			require.Equal(t, want, classify(err))
			uid := tr.mem["bb"].GatexUserID
			require.Equal(t, want, classify(setPerson(e.svc, bg, ac.a, uid, domain.StatusDisabled)))
			if ac.a.IsPlatform() {
				require.NoError(t, setPerson(e.svc, bg, ac.a, uid, domain.StatusActive))
			}
			_, err = e.svc.ResetPersonPassword(bg, ac.a, uid, "")
			require.Equal(t, want, classify(err))
			_, err = e.svc.ListPersonMemberships(bg, ac.a, uid)
			require.Equal(t, want, classify(err))
			_, err = e.svc.ForceLogoutPerson(bg, ac.a, uid)
			require.Equal(t, want, classify(err))
			created, err := e.svc.CreatePerson(bg, ac.a, uniq("np")+"@example.com", "", "")
			require.Equal(t, want, classify(err))
			if created == nil { // a refused caller cannot delete either, whoever the target is
				created, err = e.svc.CreatePerson(bg, e.rootAdm, uniq("np")+"@example.com", "", "")
				require.NoError(t, err)
			}
			_, err = e.svc.DeletePerson(bg, ac.a, created.Person.ID)
			require.Equal(t, want, classify(err))
			_, gone := e.member(tr.a, domain.RoleTeamMember)
			_, err = e.svc.RemoveMember(bg, e.rootAdm, gone.ID)
			require.NoError(t, err)
			_, err = e.svc.SettleMember(bg, ac.a, gone.ID)
			require.Equal(t, want, classify(err))
			_, err = e.svc.ResolveNativeUsers(bg, ac.a, []int64{gone.NativeUserID})
			require.Equal(t, want, classify(err))
			_, err = e.svc.SearchNativeUsers(bg, ac.a, "example")
			require.Equal(t, want, classify(err))
			_, _, err = e.svc.ListAllTransfers(bg, ac.a, teamsvc.LedgerQuery{TeamID: tr.a.ID}, store.Page{})
			require.Equal(t, want, classify(err))
			_, _, err = e.svc.ListLeftovers(bg, ac.a, store.Page{})
			require.Equal(t, want, classify(err))
			_, err = e.svc.Reconcile(bg, ac.a, tr.a.Path)
			require.Equal(t, want, classify(err))
			_, err = e.svc.ReconcileWith(bg, ac.a, tr.a.Path, teamsvc.ReconcileOptions{})
			require.Equal(t, want, classify(err))
		})
	}

	// Context and the caller's own ledger are the only operations open to a team_member.
	for _, ac := range actors {
		cx, err := e.svc.Context(context.Background(), ac.a)
		require.NoError(t, err, ac.name)
		require.Equal(t, ac.a.IsPlatform(), cx.Platform)
		_, _, err = e.svc.ListOwnTransfers(context.Background(), ac.a, store.TransferFilter{}, store.Page{})
		require.NoError(t, err, ac.name)
	}
}

// TestIsolationNoSideEffects: denied operations leave the data untouched.
func TestIsolationNoSideEffects(t *testing.T) {
	e := newEnv(t)
	tr := newTree(e)
	bg := context.Background()
	adminA := e.actor(tr.adm["aa"])
	mB := tr.mem["bb"]
	before := e.balance(mB.NativeUserID)
	beforeAdmin := e.balance(tr.adm["aa"].NativeUserID)

	require.ErrorIs(t, e.svc.RenameTeam(bg, adminA, tr.b.ID, "pwn"), domain.ErrNotFound)
	require.ErrorIs(t, e.svc.SetMemberRole(bg, adminA, mB.ID, domain.RoleTeamAdmin), domain.ErrNotFound)
	_, err := e.svc.RemoveMember(bg, adminA, mB.ID)
	require.ErrorIs(t, err, domain.ErrNotFound)
	_, err = e.svc.Transfer(bg, adminA, teamsvc.TransferInput{MemberID: mB.ID, Amount: 1, Direction: teamsvc.DirectionGrant})
	require.ErrorIs(t, err, domain.ErrNotFound)
	_, err = e.svc.Transfer(bg, adminA, teamsvc.TransferInput{MemberID: mB.ID, Amount: 1, Direction: teamsvc.DirectionReclaim})
	require.ErrorIs(t, err, domain.ErrNotFound)
	_, err = e.svc.SetTeamGroups(bg, adminA, tr.b.ID, nil)
	require.ErrorIs(t, err, domain.ErrNotFound)

	require.Equal(t, before, e.balance(mB.NativeUserID))
	require.Equal(t, beforeAdmin, e.balance(tr.adm["aa"].NativeUserID))
	require.Zero(t, e.count(`SELECT COUNT(*) FROM gatex_balance_transfers`))
	tb, err := e.st.GetTeamByIDRaw(bg, tr.b.ID)
	require.NoError(t, err)
	require.Equal(t, "bb", tb.Name)
	require.Equal(t, domain.StatusActive, e.detail(mB.ID).Status)

	// unknown ids look exactly like out-of-scope ones
	_, err = e.svc.GetTeam(bg, adminA, 987654)
	require.ErrorIs(t, err, domain.ErrNotFound)
	_, err = e.svc.GetMember(bg, adminA, 987654)
	require.ErrorIs(t, err, domain.ErrNotFound)
}

// Acceptance 2: self-protection and escalation.
func TestSelfProtectionAndEscalation(t *testing.T) {
	e := newEnv(t)
	tr := newTree(e)
	bg := context.Background()
	adm := tr.adm["aa"]
	a := e.actor(adm)

	require.ErrorIs(t, e.svc.SetMemberRole(bg, a, adm.ID, domain.RoleTeamMember), teamsvc.ErrSelfTarget)
	require.ErrorIs(t, e.svc.SetMemberStatus(bg, a, adm.ID, domain.StatusDisabled), teamsvc.ErrSelfTarget)
	_, err := e.svc.RemoveMember(bg, a, adm.ID)
	require.ErrorIs(t, err, teamsvc.ErrSelfTarget)
	require.ErrorIs(t, e.svc.ForceLogoutMember(bg, a, adm.ID), teamsvc.ErrSelfTarget)
	_, err = e.svc.Transfer(bg, a, teamsvc.TransferInput{MemberID: adm.ID, Amount: 1, Direction: teamsvc.DirectionGrant})
	require.ErrorIs(t, err, teamsvc.ErrSelfTarget)
	require.ErrorIs(t, setTeam(e.svc, bg, a, tr.a.ID, domain.StatusDisabled), teamsvc.ErrOwnTeam)
	require.Equal(t, domain.StatusActive, e.detail(adm.ID).Status)
	require.Equal(t, domain.RoleTeamAdmin, e.detail(adm.ID).Role)

	// every self error is also a plain forbidden
	require.ErrorIs(t, teamsvc.ErrSelfTarget, teamsvc.ErrForbidden)

	// group escalation: A holds g1 only
	g1, g2 := e.group("g1"), e.group("g2")
	e.grant(tr.a, g1)
	_, err = e.svc.SetTeamGroups(bg, a, tr.a1.ID, []int64{g1, g2})
	require.ErrorIs(t, err, teamsvc.ErrEscalation)
	res, err := e.svc.SetTeamGroups(bg, a, tr.a1.ID, []int64{g1})
	require.NoError(t, err)
	require.Equal(t, []int64{g1}, res.Granted)
	// the child admin holds only g1 now and cannot hand g2 to its own team
	_, err = e.svc.SetTeamGroups(bg, e.actor(tr.adm["aa1"]), tr.a1.ID, []int64{g1, g2})
	require.ErrorIs(t, err, teamsvc.ErrEscalation)
	// platform may grant any existing group, but not a missing one
	_, err = e.svc.SetTeamGroups(bg, e.rootAdm, tr.a1.ID, []int64{g1, g2})
	require.NoError(t, err)
	_, err = e.svc.SetTeamGroups(bg, e.rootAdm, tr.a1.ID, []int64{g1, 424242})
	require.ErrorIs(t, err, domain.ErrInvalidGroups)

	// no minting, no tree surgery, no person-level operations
	_, err = e.svc.Mint(bg, a, teamsvc.MintInput{MemberID: tr.mem["aa"].ID, Amount: 1})
	require.ErrorIs(t, err, teamsvc.ErrPlatformOnly)
	require.ErrorIs(t, e.svc.MoveTeam(bg, a, tr.a1.ID, e.root.ID), teamsvc.ErrPlatformOnly)
	_, err = e.svc.DeleteTeam(bg, a, tr.a1.ID)
	require.ErrorIs(t, err, teamsvc.ErrPlatformOnly)
	require.ErrorIs(t, setPerson(e.svc, bg, a, tr.mem["aa"].GatexUserID, domain.StatusDisabled), teamsvc.ErrPlatformOnly)
	_, err = e.svc.ResetPersonPassword(bg, a, tr.mem["aa"].GatexUserID, "")
	require.ErrorIs(t, err, teamsvc.ErrPlatformOnly)

	// create-child rules: depth, code, parent state
	_, err = e.svc.CreateTeam(bg, a, tr.a.ID, "root", "x")
	require.ErrorIs(t, err, domain.ErrReservedTeamCode)
	_, err = e.svc.CreateTeam(bg, a, tr.a.ID, "aa1", "dup")
	require.ErrorIs(t, err, domain.ErrConflict)
	cur := tr.a1
	for i := 0; i < domain.MaxTeamDepth; i++ {
		next, err := e.svc.CreateTeam(bg, e.rootAdm, cur.ID, uniq("dd"), "d")
		if cur.Depth+1 > domain.MaxTeamDepth {
			require.ErrorIs(t, err, domain.ErrDepthExceeded)
			break
		}
		require.NoError(t, err)
		cur = next
	}
	require.Equal(t, domain.MaxTeamDepth, cur.Depth)
	require.NoError(t, setTeam(e.svc, bg, e.rootAdm, tr.a1.ID, domain.StatusDisabled))
	_, err = e.svc.CreateTeam(bg, a, tr.a1.ID, uniq("dis"), "x")
	require.ErrorIs(t, err, domain.ErrTeamDisabled)
}
