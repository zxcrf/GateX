//go:build integration

package teamsvc_test

import (
	"context"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
	"golang.org/x/crypto/bcrypt"

	"github.com/Wei-Shaw/sub2api/internal/gatex/domain"
	"github.com/Wei-Shaw/sub2api/internal/gatex/teamsvc"
	"github.com/Wei-Shaw/sub2api/internal/service"
)

func TestCreateMemberNewHumanCreatesUpstreamRow(t *testing.T) {
	e := newEnv(t)
	bg := context.Background()
	a := e.team(e.root, "acme")
	g1, g2 := e.group("g1"), e.group("g2")
	e.grant(a, g1, g2)

	res, err := e.svc.CreateMember(bg, e.rootAdm, teamsvc.CreateMemberInput{
		TeamID: a.ID, Email: "  Bob@Example.COM ", DisplayName: "Bob", Role: domain.RoleTeamMember})
	require.NoError(t, err)
	require.True(t, res.NewPerson)
	require.NotEmpty(t, res.TempPassword)
	require.Equal(t, "bob@example.com", res.Person.Email)
	require.True(t, res.Person.MustChangePassword)

	u, err := e.st.GetUserByEmail(bg, "bob@example.com")
	require.NoError(t, err)
	require.True(t, u.MustChangePassword)
	require.NoError(t, bcrypt.CompareHashAndPassword([]byte(u.PasswordHash), []byte(res.TempPassword)))

	up := e.upstream(res.Member.NativeUserID)
	require.Equal(t, "acme-bob@example.com", up.Email)
	require.Equal(t, service.RoleUser, up.Role)
	require.Equal(t, service.StatusActive, up.Status)
	require.True(t, up.RestrictPublicGroups)
	require.ElementsMatch(t, []int64{g1, g2}, up.AllowedGroups)
	require.Equal(t, 3, up.Concurrency)
	require.Zero(t, up.Balance)
	// the unusable password matches nothing we know
	require.False(t, up.CheckPassword(res.TempPassword))
	require.Equal(t, 1, e.count(`SELECT COUNT(*) FROM gatex_gateway_users WHERE email = 'acme-bob@example.com'`))
	// no default subscriptions for member rows (ruling 4)
	require.Zero(t, e.count(`SELECT COUNT(*) FROM user_subscriptions WHERE user_id = $1`, up.ID))
}

func TestCreateMemberExistingHumanKeepsPasswordAndName(t *testing.T) {
	e := newEnv(t)
	bg := context.Background()
	a, b := e.team(e.root, "acme"), e.team(e.root, "beta")
	first, err := e.svc.CreateMember(bg, e.rootAdm, teamsvc.CreateMemberInput{TeamID: a.ID, Email: "h@x.com", DisplayName: "Original"})
	require.NoError(t, err)
	before, err := e.st.GetUserByEmail(bg, "h@x.com")
	require.NoError(t, err)

	second, err := e.svc.CreateMember(bg, e.rootAdm, teamsvc.CreateMemberInput{
		TeamID: b.ID, Email: "H@x.com", DisplayName: "Hijack", TempPassword: "hijack-password"})
	require.NoError(t, err)
	require.False(t, second.NewPerson)
	require.Empty(t, second.TempPassword)
	after, err := e.st.GetUserByEmail(bg, "h@x.com")
	require.NoError(t, err)
	require.Equal(t, before.PasswordHash, after.PasswordHash)
	require.Equal(t, "Original", after.DisplayName)
	require.NotEqual(t, first.Member.NativeUserID, second.Member.NativeUserID)
	require.Equal(t, "beta-h@x.com", e.upstream(second.Member.NativeUserID).Email)
	require.Equal(t, 1, e.count(`SELECT COUNT(*) FROM gatex_users WHERE email = 'h@x.com'`))
}

func TestCreateMemberRollsBackEverything(t *testing.T) {
	e := newEnv(t)
	bg := context.Background()
	a := e.team(e.root, "acme")
	// A disabled team is refused before anything is written.
	_, err := e.db.Exec(`UPDATE gatex_teams SET status = 'disabled' WHERE id = $1`, a.ID)
	require.NoError(t, err)
	_, err = e.svc.CreateMember(bg, e.rootAdm, teamsvc.CreateMemberInput{TeamID: a.ID, Email: "x@x.com"})
	require.ErrorIs(t, err, domain.ErrTeamDisabled)
	require.Zero(t, e.count(`SELECT COUNT(*) FROM gatex_users WHERE email = 'x@x.com'`))
	require.Zero(t, e.count(`SELECT COUNT(*) FROM gatex_gateway_users WHERE email = 'acme-x@x.com'`))

	// Failure inside the transaction after the GateX user and the upstream row
	// were written: a trigger makes the member insert fail.
	_, err = e.db.Exec(`UPDATE gatex_teams SET status = 'active' WHERE id = $1`, a.ID)
	require.NoError(t, err)
	_, err = e.db.Exec(`
CREATE OR REPLACE FUNCTION gx_test_block_member() RETURNS trigger AS $$
BEGIN RAISE EXCEPTION 'injected member failure'; END $$ LANGUAGE plpgsql;
CREATE TRIGGER gx_test_block BEFORE INSERT ON team_memberships FOR EACH ROW EXECUTE FUNCTION gx_test_block_member();`)
	require.NoError(t, err)
	_, err = e.svc.CreateMember(bg, e.rootAdm, teamsvc.CreateMemberInput{TeamID: a.ID, Email: "y@x.com"})
	require.Error(t, err)
	require.Zero(t, e.count(`SELECT COUNT(*) FROM gatex_users WHERE email = 'y@x.com'`))
	require.Zero(t, e.count(`SELECT COUNT(*) FROM gatex_gateway_users WHERE email = 'acme-y@x.com'`))
	require.Zero(t, e.count(`SELECT COUNT(*) FROM gatex_members WHERE team_id = $1`, a.ID))
}

func TestCreateMemberDuplicateAndCollisions(t *testing.T) {
	e := newEnv(t)
	bg := context.Background()
	a := e.team(e.root, "acme")
	e.memberEmail(a, "dup@x.com", domain.RoleTeamMember)

	_, err := e.svc.CreateMember(bg, e.rootAdm, teamsvc.CreateMemberInput{TeamID: a.ID, Email: "dup@x.com"})
	require.ErrorIs(t, err, domain.ErrConflict)
	require.NotErrorIs(t, err, teamsvc.ErrUpstreamEmailTaken)
	require.Equal(t, 1, e.count(`SELECT COUNT(*) FROM gatex_members WHERE team_id = $1`, a.ID))

	// ruling 2: team "xx-y" + c@x and team "xx" + y-c@x produce the same address
	ab, aa := e.team(e.root, "xx-y"), e.team(e.root, "xx")
	e.memberEmail(ab, "c@x.com", domain.RoleTeamMember)
	_, err = e.svc.CreateMember(bg, e.rootAdm, teamsvc.CreateMemberInput{TeamID: aa.ID, Email: "y-c@x.com"})
	require.ErrorIs(t, err, teamsvc.ErrUpstreamEmailTaken)
	require.ErrorIs(t, err, domain.ErrConflict)
	require.Contains(t, err.Error(), "already taken")
	require.Zero(t, e.count(`SELECT COUNT(*) FROM gatex_users WHERE email = 'y-c@x.com'`))

	// a pre-existing legacy upstream user owning the address
	_, err = e.db.Exec(`INSERT INTO gatex_gateway_users (email, password_hash) VALUES ('acme-legacy@x.com', 'x')`)
	require.NoError(t, err)
	_, err = e.svc.CreateMember(bg, e.rootAdm, teamsvc.CreateMemberInput{TeamID: a.ID, Email: "legacy@x.com"})
	require.ErrorIs(t, err, teamsvc.ErrUpstreamEmailTaken)
	require.Zero(t, e.count(`SELECT COUNT(*) FROM gatex_users WHERE email = 'legacy@x.com'`))
}

func TestCreateMemberSyntheticEmailTooLong(t *testing.T) {
	e := newEnv(t)
	a := e.team(e.root, "acme")
	local := strings.Repeat("a", 247)
	_, err := e.svc.CreateMember(context.Background(), e.rootAdm, teamsvc.CreateMemberInput{TeamID: a.ID, Email: local + "@x.com"})
	require.ErrorIs(t, err, domain.ErrEmailTooLong)
	require.Zero(t, e.count(`SELECT COUNT(*) FROM gatex_users WHERE email LIKE 'aaaa%'`))
}

func TestRemoveLastMembershipThenReAdd(t *testing.T) {
	e := newEnv(t)
	bg := context.Background()
	a := e.team(e.root, "acme")
	res, md := e.memberEmail(a, "p@x.com", domain.RoleTeamMember)
	nid := md.NativeUserID
	g := e.group("g")
	e.grant(a, g)

	disabled, err := e.svc.RemoveMember(bg, e.rootAdm, md.ID)
	require.NoError(t, err)
	require.True(t, disabled.PersonDisabled)
	u, err := e.st.GetUserByEmail(bg, "p@x.com")
	require.NoError(t, err)
	require.Equal(t, domain.StatusDisabled, u.Status)
	require.Equal(t, domain.DisabledNoTeam, u.DisabledReason)
	require.Equal(t, service.StatusDisabled, e.upstream(nid).Status)
	require.Equal(t, 1, e.sessions.revoked(nid))
	require.Contains(t, e.people.ids, u.ID)

	// grants changed while removed: the re-add must refresh them
	g2 := e.group("g2")
	e.grant(a, g, g2)
	again, err := e.svc.CreateMember(bg, e.rootAdm, teamsvc.CreateMemberInput{TeamID: a.ID, Email: "p@x.com", Role: domain.RoleTeamAdmin})
	require.NoError(t, err)
	require.True(t, again.Reactivated)
	require.Equal(t, res.Member.ID, again.Member.ID)
	require.Equal(t, nid, again.Member.NativeUserID)
	require.Equal(t, domain.RoleTeamAdmin, again.Member.Role)
	up := e.upstream(nid)
	require.Equal(t, service.StatusActive, up.Status)
	require.ElementsMatch(t, []int64{g, g2}, up.AllowedGroups)
	u, err = e.st.GetUserByEmail(bg, "p@x.com")
	require.NoError(t, err)
	require.Equal(t, domain.StatusActive, u.Status)
	require.Equal(t, 1, e.count(`SELECT COUNT(*) FROM gatex_members WHERE team_id = $1 AND gatex_user_id = $2`, a.ID, u.ID))
}

func TestAdminDisabledPersonStaysDisabledAfterReAdd(t *testing.T) {
	e := newEnv(t)
	bg := context.Background()
	a, b := e.team(e.root, "acme"), e.team(e.root, "beta")
	_, md := e.memberEmail(a, "q@x.com", domain.RoleTeamMember)
	require.NoError(t, setPerson(e.svc, bg, e.rootAdm, md.GatexUserID, domain.StatusDisabled))
	_, err := e.svc.RemoveMember(bg, e.rootAdm, md.ID)
	require.NoError(t, err)

	// re-add to the same team: row comes back but stays disabled upstream
	again, err := e.svc.CreateMember(bg, e.rootAdm, teamsvc.CreateMemberInput{TeamID: a.ID, Email: "q@x.com"})
	require.NoError(t, err)
	require.True(t, again.Reactivated)
	require.Equal(t, domain.StatusDisabled, again.Person.Status)
	require.Equal(t, service.StatusDisabled, e.upstream(md.NativeUserID).Status)
	// and a brand-new membership in another team starts disabled upstream
	other, err := e.svc.CreateMember(bg, e.rootAdm, teamsvc.CreateMemberInput{TeamID: b.ID, Email: "q@x.com"})
	require.NoError(t, err)
	require.Equal(t, service.StatusDisabled, e.upstream(other.Member.NativeUserID).Status)
}

// Acceptance 7: the same human in two teams owns two independent rows.
func TestSameHumanInTwoTeamsIsIsolated(t *testing.T) {
	e := newEnv(t)
	bg := context.Background()
	a, b := e.team(e.root, "acme"), e.team(e.root, "beta")
	ga, gb := e.group("ga"), e.group("gb")
	e.grant(a, ga)
	e.grant(b, gb)
	_, ma := e.memberEmail(a, "h@x.com", domain.RoleTeamMember)
	_, mb := e.memberEmail(b, "h@x.com", domain.RoleTeamMember)
	require.NotEqual(t, ma.NativeUserID, mb.NativeUserID)
	require.Equal(t, ma.GatexUserID, mb.GatexUserID)

	e.fund(ma.NativeUserID, 10)
	require.Zero(t, e.balance(mb.NativeUserID))
	require.Equal(t, []int64{ga}, e.upstream(ma.NativeUserID).AllowedGroups)
	require.Equal(t, []int64{gb}, e.upstream(mb.NativeUserID).AllowedGroups)

	e.fund(mb.NativeUserID, 1)
	_, err := e.db.Exec(`INSERT INTO api_keys (user_id, key, name, status) VALUES ($1, 'sk-aaaaaaaaaaaaaaaa', 'ka', 'active'), ($2, 'sk-bbbbbbbbbbbbbbbb', 'kb', 'active')`, ma.NativeUserID, mb.NativeUserID)
	require.NoError(t, err)

	keysA, _, err := e.svc.ListMemberKeys(bg, e.rootAdm, ma.ID, 1, 50)
	require.NoError(t, err)
	keysB, _, err := e.svc.ListMemberKeys(bg, e.rootAdm, mb.ID, 1, 50)
	require.NoError(t, err)
	require.Len(t, keysA, 1)
	require.Len(t, keysB, 1)
	require.Equal(t, "ka", keysA[0].Name)
	require.Equal(t, "kb", keysB[0].Name)
	require.Equal(t, "sk-a****", keysA[0].MaskedKey, "a 19-character key shows its first 4 only")

	// removing from A leaves B untouched
	_, err = e.svc.RemoveMember(bg, e.rootAdm, ma.ID)
	require.NoError(t, err)
	require.Equal(t, service.StatusDisabled, e.upstream(ma.NativeUserID).Status)
	require.Equal(t, service.StatusActive, e.upstream(mb.NativeUserID).Status)
	require.Equal(t, float64(1), e.balance(mb.NativeUserID))
	require.Equal(t, []int64{gb}, e.upstream(mb.NativeUserID).AllowedGroups)
	u, err := e.st.GetUserByEmail(bg, "h@x.com")
	require.NoError(t, err)
	require.Equal(t, domain.StatusActive, u.Status) // still has team B
	keysB, _, err = e.svc.ListMemberKeys(bg, e.rootAdm, mb.ID, 1, 50)
	require.NoError(t, err)
	require.Len(t, keysB, 1)
}
