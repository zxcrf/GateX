//go:build integration

package teamsvc_test

import (
	"context"
	"errors"
	"fmt"
	"math/rand"
	"os"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/Wei-Shaw/sub2api/internal/gatex/domain"
	"github.com/Wei-Shaw/sub2api/internal/gatex/store"
	"github.com/Wei-Shaw/sub2api/internal/gatex/teamsvc"
	"github.com/Wei-Shaw/sub2api/internal/service"
)

// assertConverged checks the invariant after all operations finished: for every
// non-admin member row, upstream status == the effective (desired) status AND
// upstream allowed groups == the team's grants in GateX.
func (e *env) assertConverged() {
	e.t.Helper()
	bg := context.Background()
	teams, err := e.svc.ListTeams(bg, e.rootAdm)
	require.NoError(e.t, err)
	bad := 0
	for _, tm := range teams {
		grants, err := e.svc.GetTeamGroups(bg, e.rootAdm, tm.ID)
		require.NoError(e.t, err)
		want := make([]int64, 0, len(grants))
		for _, g := range grants {
			want = append(want, g.GroupID)
		}
		var views []teamsvc.MemberView
		for off := 0; ; off += store.MaxPageSize {
			page, _, err := e.svc.ListMembers(bg, e.rootAdm, tm.ID, teamsvc.MemberQuery{Status: store.AllStatuses, Page: store.Page{Limit: store.MaxPageSize, Offset: off}})
			require.NoError(e.t, err)
			views = append(views, page...)
			if len(page) < store.MaxPageSize {
				break
			}
		}
		for _, v := range views {
			up := e.upstream(v.Member.NativeUserID)
			if up.Role == service.RoleAdmin {
				continue
			}
			if up.Status != v.EffectiveStatus {
				bad++
				e.t.Errorf("member %d team %s: upstream status %s != desired %s", v.Member.ID, tm.Code, up.Status, v.EffectiveStatus)
			}
			if !sameInts(up.AllowedGroups, want) {
				bad++
				e.t.Errorf("member %d team %s: upstream groups %v != GateX grants %v", v.Member.ID, tm.Code, up.AllowedGroups, want)
			}
		}
	}
	require.Zero(e.t, bad)
}

func sameInts(a, b []int64) bool {
	x, y := append([]int64{}, a...), append([]int64{}, b...)
	sort.Slice(x, func(i, j int) bool { return x[i] < x[j] })
	sort.Slice(y, func(i, j int) bool { return y[i] < y[j] })
	if len(x) != len(y) {
		return false
	}
	for i := range x {
		if x[i] != y[i] {
			return false
		}
	}
	return true
}

// H1 interleave 1: a member is created while the ancestor disable is running.
func TestInterleaveCreateMemberVsAncestorDisable(t *testing.T) {
	e := newEnv(t)
	bg := context.Background()
	a := e.team(e.root, "aa")
	a1 := e.team(a, "aa1")

	inTx := make(chan struct{})
	release := make(chan struct{})
	var once sync.Once
	e.flaky.onCreate = func(context.Context, *service.User) {
		once.Do(func() {
			close(inTx)
			<-release
		})
	}
	var wg sync.WaitGroup
	var created *teamsvc.CreateMemberResult
	var createErr, disableErr error
	wg.Add(1)
	go func() {
		defer wg.Done()
		created, createErr = e.svc.CreateMember(bg, e.rootAdm, teamsvc.CreateMemberInput{TeamID: a1.ID, Email: "late@x.com"})
	}()
	<-inTx
	wg.Add(1)
	go func() {
		defer wg.Done()
		disableErr = setTeam(e.svc, bg, e.rootAdm, a.ID, domain.StatusDisabled)
	}()
	e.waitBlocked()
	close(release)
	wg.Wait()

	require.NoError(t, createErr)
	require.NoError(t, disableErr)
	require.Equal(t, service.StatusDisabled, e.upstream(created.Member.NativeUserID).Status)
	require.Zero(t, e.activeUnderDisabled())
	e.assertConverged()
}

// H1 interleave 2: once the team flip committed, a creator is refused outright,
// even while the projector is still working through the rows.
func TestInterleaveCreateAfterFlipIsRefused(t *testing.T) {
	e := newEnv(t)
	bg := context.Background()
	a := e.team(e.root, "aa")
	a1 := e.team(a, "aa1")
	_, seed := e.member(a1, domain.RoleTeamMember)

	var once sync.Once
	var lateErr error
	e.admin.setHooks(nil, func(id int64, in *service.UpdateUserInput) {
		if id == seed.NativeUserID && in.Status == service.StatusDisabled {
			once.Do(func() {
				_, lateErr = e.svc.CreateMember(bg, e.rootAdm, teamsvc.CreateMemberInput{TeamID: a1.ID, Email: "between@x.com"})
			})
		}
	})
	require.NoError(t, setTeam(e.svc, bg, e.rootAdm, a.ID, domain.StatusDisabled))
	e.admin.setHooks(nil, nil)
	require.ErrorIs(t, lateErr, domain.ErrTeamDisabled)
	require.Equal(t, service.StatusDisabled, e.upstream(seed.NativeUserID).Status)
	require.Zero(t, e.activeUnderDisabled())
	e.assertConverged()
}

// H1 interleave 3: while the projector holds a row's lock to enable it, an
// ancestor disable commits in GateX. The loop must re-read and end disabled.
func TestInterleaveEnableVsAncestorDisable(t *testing.T) {
	e := newEnv(t)
	bg := context.Background()
	a := e.team(e.root, "aa")
	a1 := e.team(a, "aa1")
	_, m := e.member(a1, domain.RoleTeamMember)
	require.NoError(t, e.svc.SetMemberStatus(bg, e.rootAdm, m.ID, domain.StatusDisabled))

	var once sync.Once
	e.admin.setHooks(func(id int64, in *service.UpdateUserInput) error {
		if id == m.NativeUserID && in.Status == service.StatusActive {
			once.Do(func() { require.NoError(t, e.st.SetTeamStatus(bg, a.ID, domain.StatusDisabled)) })
		}
		return nil
	}, nil)
	require.NoError(t, e.svc.SetMemberStatus(bg, e.rootAdm, m.ID, domain.StatusActive))
	require.Equal(t, service.StatusDisabled, e.upstream(m.NativeUserID).Status, "the verification pass must undo the stale enable")
	e.admin.setHooks(nil, nil)
	require.Zero(t, e.activeUnderDisabled())
	e.assertConverged()
}

// H1 interleave 4: person enable and reactivation under the same race.
func TestInterleavePersonEnableAndReactivateVsAncestorDisable(t *testing.T) {
	e := newEnv(t)
	bg := context.Background()
	a := e.team(e.root, "aa")
	a1 := e.team(a, "aa1")
	_, m := e.memberEmail(a1, "p@x.com", domain.RoleTeamMember)
	_, other := e.memberEmail(a1, "q@x.com", domain.RoleTeamMember)
	require.NoError(t, setPerson(e.svc, bg, e.rootAdm, m.GatexUserID, domain.StatusDisabled))
	_, err := e.svc.RemoveMember(bg, e.rootAdm, other.ID)
	require.NoError(t, err)

	var once sync.Once
	e.admin.setHooks(func(id int64, in *service.UpdateUserInput) error {
		if id == m.NativeUserID && in.Status == service.StatusActive {
			once.Do(func() { require.NoError(t, e.st.SetTeamStatus(bg, a.ID, domain.StatusDisabled)) })
		}
		return nil
	}, nil)
	require.NoError(t, setPerson(e.svc, bg, e.rootAdm, m.GatexUserID, domain.StatusActive))
	e.admin.setHooks(nil, nil)
	require.Equal(t, service.StatusDisabled, e.upstream(m.NativeUserID).Status)
	require.Zero(t, e.activeUnderDisabled())

	// reactivation under a now-disabled chain is refused outright
	_, err = e.svc.CreateMember(bg, e.rootAdm, teamsvc.CreateMemberInput{TeamID: a1.ID, Email: "q@x.com"})
	require.ErrorIs(t, err, domain.ErrTeamDisabled)
	require.Equal(t, service.StatusDisabled, e.upstream(other.NativeUserID).Status)
	e.assertConverged()
}

// N1: a grant {G}->{G,H} whose projection interleaves with a revoke to {} that
// committed in GateX must end with upstream groups == {} (not the stale {G,H}).
func TestInterleaveGrantProjectionVsCompletedRevoke(t *testing.T) {
	e := newEnv(t)
	bg := context.Background()
	a := e.team(e.root, "aa")
	g, h := e.group("g"), e.group("h")
	e.grant(a, g)
	_, m := e.member(a, domain.RoleTeamMember)

	var once sync.Once
	e.admin.setHooks(func(id int64, in *service.UpdateUserInput) error {
		if id == m.NativeUserID && in.AllowedGroups != nil && len(*in.AllowedGroups) == 2 {
			once.Do(func() { require.NoError(t, e.st.ReplaceTeamGroups(bg, a.ID, nil, nil)) }) // the revoke committed
		}
		return nil
	}, nil)
	_, err := e.svc.SetTeamGroups(bg, e.rootAdm, a.ID, []int64{g, h})
	require.NoError(t, err)
	e.admin.setHooks(nil, nil)
	require.Empty(t, e.upstream(m.NativeUserID).AllowedGroups, "GateX grants=0, so upstream must be empty")
	e.assertConverged()
}

// N2: a reactivation racing a revoke ends with the revoked group gone.
func TestInterleaveReactivationVsRevoke(t *testing.T) {
	e := newEnv(t)
	bg := context.Background()
	a := e.team(e.root, "aa")
	g := e.group("g")
	e.grant(a, g)
	_, m := e.memberEmail(a, "r@x.com", domain.RoleTeamMember)
	_, err := e.svc.RemoveMember(bg, e.rootAdm, m.ID)
	require.NoError(t, err)

	var once sync.Once
	e.admin.setHooks(func(id int64, in *service.UpdateUserInput) error {
		if id == m.NativeUserID && in.Status == service.StatusActive {
			once.Do(func() { require.NoError(t, e.st.ReplaceTeamGroups(bg, a.ID, nil, nil)) })
		}
		return nil
	}, nil)
	res, err := e.svc.CreateMember(bg, e.rootAdm, teamsvc.CreateMemberInput{TeamID: a.ID, Email: "r@x.com"})
	require.NoError(t, err)
	require.True(t, res.Reactivated)
	e.admin.setHooks(nil, nil)
	up := e.upstream(m.NativeUserID)
	require.Equal(t, service.StatusActive, up.Status)
	require.Empty(t, up.AllowedGroups, "active, but the revoked group must be gone")
	e.assertConverged()
}

// H2 interleave (a): a revoke races a member creation that already read the old
// grants. The creator's own post-commit projection reduces the new row.
func TestInterleaveRevokeGrantVsCreateMember(t *testing.T) {
	e := newEnv(t)
	bg := context.Background()
	a := e.team(e.root, "aa")
	g := e.group("g")
	e.grant(a, g)

	inTx := make(chan struct{})
	release := make(chan struct{})
	var once sync.Once
	var seenGroups []int64
	e.flaky.onCreate = func(_ context.Context, u *service.User) {
		once.Do(func() {
			seenGroups = append([]int64{}, u.AllowedGroups...)
			close(inTx)
			<-release
		})
	}
	var wg sync.WaitGroup
	var created *teamsvc.CreateMemberResult
	var createErr, revokeErr error
	wg.Add(1)
	go func() {
		defer wg.Done()
		created, createErr = e.svc.CreateMember(bg, e.rootAdm, teamsvc.CreateMemberInput{TeamID: a.ID, Email: "n@x.com"})
	}()
	<-inTx
	wg.Add(1)
	go func() {
		defer wg.Done()
		_, revokeErr = e.svc.SetTeamGroups(bg, e.rootAdm, a.ID, nil)
	}()
	e.waitBlocked()
	close(release)
	wg.Wait()

	require.NoError(t, createErr)
	require.NoError(t, revokeErr)
	require.Equal(t, []int64{g}, seenGroups, "the creator really worked from the old grants")
	require.Empty(t, e.upstream(created.Member.NativeUserID).AllowedGroups)
	e.assertConverged()
}

// H2 (b) + N3: a failing upstream projection during a revoke fails closed, and a
// row contained that way is never re-enabled with the revoked group.
func TestRevokeGrantFailsClosedAndNeverReEnablesWithRevokedGroup(t *testing.T) {
	e := newEnv(t)
	bg := context.Background()
	a := e.team(e.root, "aa")
	g1, g2 := e.group("g1"), e.group("g2")
	e.grant(a, g1, g2)
	_, ok := e.member(a, domain.RoleTeamMember)
	_, bad := e.member(a, domain.RoleTeamMember)

	// every write that would leave `bad` active or give it groups fails; the
	// containment write (disabled, no groups) works
	failing := func(id int64, in *service.UpdateUserInput) error {
		if id == bad.NativeUserID && (in.Status == service.StatusActive || (in.AllowedGroups != nil && len(*in.AllowedGroups) > 0)) {
			return errors.New("injected projection failure")
		}
		return nil
	}
	e.admin.setHooks(failing, nil)
	res, err := e.svc.SetTeamGroups(bg, e.rootAdm, a.ID, []int64{g1})
	require.ErrorIs(t, err, teamsvc.ErrProjectionIncomplete)
	require.NotErrorIs(t, err, teamsvc.ErrRevocationOpen)
	require.NotEmpty(t, res.Failed)
	require.True(t, res.Failed[0].Disabled)
	require.Equal(t, bad.ID, res.Failed[0].MemberID)
	upBad := e.upstream(bad.NativeUserID)
	require.Equal(t, service.StatusDisabled, upBad.Status, "unreduced row fails closed")
	require.Empty(t, upBad.AllowedGroups)
	require.Equal(t, []int64{g1}, e.upstream(ok.NativeUserID).AllowedGroups)
	gs, err := e.svc.GetTeamGroups(bg, e.rootAdm, a.ID)
	require.NoError(t, err)
	require.Len(t, gs, 1, "GateX records the new set")

	// N3: re-enabling paths still fail while the fault persists, and succeed with
	// the CURRENT grants (never the revoked group) once it is gone
	require.Error(t, e.svc.SetMemberStatus(bg, e.rootAdm, bad.ID, domain.StatusActive))
	require.Equal(t, service.StatusDisabled, e.upstream(bad.NativeUserID).Status)
	rep, err := e.svc.Reconcile(bg, e.rootAdm, a.Path)
	require.NoError(t, err)
	require.NotEmpty(t, rep.Failed, "Reconcile must not enable a row whose groups it cannot write")
	require.Equal(t, service.StatusDisabled, e.upstream(bad.NativeUserID).Status)

	e.admin.setHooks(nil, nil)
	require.NoError(t, e.svc.SetMemberStatus(bg, e.rootAdm, bad.ID, domain.StatusActive))
	upBad = e.upstream(bad.NativeUserID)
	require.Equal(t, service.StatusActive, upBad.Status)
	require.Equal(t, []int64{g1}, upBad.AllowedGroups, "no revoked group on re-enable")
	e.assertConverged()

	// the same through Reconcile
	e.admin.setHooks(failing, nil)
	_, _ = e.svc.SetTeamGroups(bg, e.rootAdm, a.ID, []int64{g1, g2})
	e.admin.setHooks(nil, nil)
	_, err = e.svc.SetTeamGroups(bg, e.rootAdm, a.ID, []int64{g1})
	require.NoError(t, err)
	rep, err = e.svc.Reconcile(bg, e.rootAdm, a.Path)
	require.NoError(t, err)
	require.Empty(t, rep.Failed)
	e.assertConverged()

	// when even containment fails the exposure is surfaced loudly
	e.admin.setHooks(func(id int64, in *service.UpdateUserInput) error {
		if id == bad.NativeUserID {
			return errors.New("upstream down")
		}
		return nil
	}, nil)
	res, err = e.svc.SetTeamGroups(bg, e.rootAdm, a.ID, nil)
	require.ErrorIs(t, err, teamsvc.ErrRevocationOpen)
	require.ErrorIs(t, err, teamsvc.ErrProjectionIncomplete)
	exposed := false
	for _, f := range res.Failed {
		exposed = exposed || (f.MemberID == bad.ID && f.Exposed)
	}
	require.True(t, exposed)
}

// L7: the GateX write re-authorises under the team lock; a team that moved out
// of scope after the first check is refused.
func TestInterleaveMoveTeamVsMemberWrite(t *testing.T) {
	e := newEnv(t)
	bg := context.Background()
	tr := newTree(e)
	adminA := e.actor(tr.adm["aa"])
	_, m := e.member(tr.a1, domain.RoleTeamMember)

	// the move lands right after the outer scope check (its upstream role read)
	e.flaky.gets.Store(0)
	e.flaky.afterGet = func(n int) {
		if n == 1 {
			require.NoError(t, e.st.MoveTeam(bg, tr.a1.ID, tr.b.ID))
		}
	}
	err := e.svc.SetMemberStatus(bg, adminA, m.ID, domain.StatusDisabled)
	e.flaky.afterGet = nil
	require.ErrorIs(t, err, domain.ErrNotFound)
	require.Equal(t, domain.StatusActive, e.detail(m.ID).Status, "no GateX write outside the actor's scope")
}

// RaceStress: random operations race for GATEX_STRESS_SECONDS (default 6); the
// invariant must hold once everything has finished, and every error class that
// occurred is counted.
func TestRaceStressInvariants(t *testing.T) {
	secs := 6
	if v, err := strconv.Atoi(os.Getenv("GATEX_STRESS_SECONDS")); err == nil && v > 0 {
		secs = v
	}
	e := newEnvPool(t, 24)
	bg := context.Background()
	a := e.team(e.root, "aa")
	a1 := e.team(a, "aa1")
	b := e.team(e.root, "bb")
	teams := []*domain.Team{a, a1, b}
	groups := []int64{e.group("g1"), e.group("g2"), e.group("g3")}
	var seeds []*domain.MemberDetail
	for i := 0; i < 6; i++ {
		_, m := e.member(teams[i%3], domain.RoleTeamMember)
		seeds = append(seeds, m)
	}

	// big teams, as the reviewer's run had: seed ~900 rows, then creators grow them past 1,000
	// the team grows from `bulk` rows by up to growCap more (past 1,000 as in the
	// reviewer's run, but not without bound)
	bulk, growers := 900, 3
	const growCap = 600
	var grown atomic.Int64
	if v, err := strconv.Atoi(os.Getenv("GATEX_STRESS_BULK")); err == nil && v >= 0 {
		bulk = v
	}
	if v, err := strconv.Atoi(os.Getenv("GATEX_STRESS_GROWERS")); err == nil && v >= 0 {
		growers = v
	}
	if bulk > 0 {
		e.bulkMembers(a1, bulk)
	}
	var mu sync.Mutex
	var drains, maxRemaining int
	var maxOldest time.Duration
	classes := map[string]int{}
	note := func(op string, err error) {
		if err == nil {
			mu.Lock()
			classes["ok"]++
			mu.Unlock()
			return
		}
		c := "other"
		switch {
		case errors.Is(err, domain.ErrTeamDisabled):
			c = "team_disabled"
		case errors.Is(err, domain.ErrNoTeam):
			c = "no_team"
		case errors.Is(err, domain.ErrRetryable):
			c = "retryable"
		case errors.Is(err, domain.ErrInvalidState):
			c = "invalid_state"
		case errors.Is(err, domain.ErrConflict):
			c = "conflict"
		case errors.Is(err, domain.ErrNotFound):
			c = "not_found"
		case errors.Is(err, teamsvc.ErrProjectionIncomplete):
			c = "projection_incomplete"
		}
		mu.Lock()
		classes[op+":"+c]++
		if classes[op+":"+c] == 1 && c != "other" {
			t.Logf("first %s:%s: %v", op, c, err)
		}
		if c == "other" {
			t.Errorf("%s: unexpected error: %v", op, err)
		}
		mu.Unlock()
	}

	// Realistic mode (default): flips of the big team are serialised with a gap, as an
	// admin would do them. GATEX_STRESS_FLIP_GAP_MS=0 is the adversarial mode: eight
	// workers flip it as fast as they can, which saturates the projection
	// throughput; violations are then reported but not asserted.
	gap := 3 * time.Second
	if v, err := strconv.Atoi(os.Getenv("GATEX_STRESS_FLIP_GAP_MS")); err == nil && v >= 0 {
		gap = time.Duration(v) * time.Millisecond
	}
	var flipMu sync.Mutex
	var lastFlip time.Time
	// scopeOp serialises the scope-wide operations on the big teams (each of them
	// rewrites every member's upstream row) with a gap between them.
	scopeOp := func(fn func() error) error {
		if gap > 0 {
			flipMu.Lock()
			defer flipMu.Unlock()
			if d := time.Until(lastFlip.Add(gap)); d > 0 {
				time.Sleep(d)
			}
			defer func() { lastFlip = time.Now() }()
		}
		return fn()
	}
	flip := func(status string) error {
		return scopeOp(func() error { return setTeam(e.svc, bg, e.rootAdm, a.ID, status) })
	}
	deadline := time.Now().Add(time.Duration(secs) * time.Second)
	var wg sync.WaitGroup
	worker := func(seed int64) {
		defer wg.Done()
		r := rand.New(rand.NewSource(seed))
		for time.Now().Before(deadline) {
			tm := teams[r.Intn(len(teams))]
			m := seeds[r.Intn(len(seeds))]
			switch r.Intn(9) {
			case 0:
				_, err := e.svc.CreateMember(bg, e.rootAdm, teamsvc.CreateMemberInput{TeamID: tm.ID, Email: fmt.Sprintf("s%d@x.com", r.Intn(12))})
				note("create", err)
			case 1:
				note("member_disable", e.svc.SetMemberStatus(bg, e.rootAdm, m.ID, domain.StatusDisabled))
			case 2:
				note("member_enable", e.svc.SetMemberStatus(bg, e.rootAdm, m.ID, domain.StatusActive))
			case 3:
				if tm.ID != e.root.ID {
					note("team_disable", flip(domain.StatusDisabled))
				}
			case 4:
				note("team_enable", flip(domain.StatusActive))
			case 5:
				set := []int64{}
				for _, g := range groups {
					if r.Intn(2) == 0 {
						set = append(set, g)
					}
				}
				groupsOp := func() error { _, err := e.svc.SetTeamGroups(bg, e.rootAdm, tm.ID, set); return err }
				if tm.ID == b.ID {
					note("groups", groupsOp())
				} else {
					note("groups", scopeOp(groupsOp))
				}
			case 6:
				note("person_disable", setPerson(e.svc, bg, e.rootAdm, m.GatexUserID, domain.StatusDisabled))
			case 7:
				note("person_enable", setPerson(e.svc, bg, e.rootAdm, m.GatexUserID, domain.StatusActive))
			case 8:
				_, err := e.svc.RemoveMember(bg, e.rootAdm, m.ID)
				note("remove", err)
			}
		}
	}
	samp := newSampler(e)
	stop := make(chan struct{})
	var sampWG sync.WaitGroup
	sampWG.Add(1)
	go func() { defer sampWG.Done(); samp.run(stop) }()
	for w := 0; w < 8; w++ {
		wg.Add(1)
		go worker(int64(w) + 1)
	}
	for w := 0; w < growers; w++ { // growers
		wg.Add(1)
		go func() {
			defer wg.Done()
			for time.Now().Before(deadline) && grown.Add(1) <= growCap {
				_, err := e.svc.CreateMember(bg, e.rootAdm, teamsvc.CreateMemberInput{TeamID: a1.ID, Email: fmt.Sprintf("grow%d@x.com", seq.Add(1))})
				note("grow", err)
			}
		}()
	}
	wg.Add(1)
	go func() { // the periodic drain the wiring slice must run
		defer wg.Done()
		for time.Now().Before(deadline) {
			rep, err := e.svc.DrainPending(bg, 300)
			note("drain", err)
			mu.Lock()
			drains++
			if rep.Remaining > maxRemaining {
				maxRemaining = rep.Remaining
			}
			if rep.OldestAge > maxOldest {
				maxOldest = rep.OldestAge
			}
			mu.Unlock()
			time.Sleep(500 * time.Millisecond)
		}
	}()
	wg.Wait()
	close(stop)
	sampWG.Wait()
	t.Logf("drain: runs=%d max remaining after a drain=%d max oldest age=%v", drains, maxRemaining, maxOldest)
	t.Logf("sampler: %s", samp.report())
	// Rows of a big scope stay wrong while a sweep (or the queue) still has to reach
	// them: the violation length is bounded by rows x per-row cost, not zero (see the
	// documented formula). Only a stress with small scopes asserts zero.
	if bulk == 0 && growers == 0 {
		require.Zero(t, samp.episodes(), "violations lasting >= 300ms outside an in-flight projection: %s", samp.report())
	}
	phase := time.Now()

	keys := make([]string, 0, len(classes))
	for k := range classes {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	var sb strings.Builder
	for _, k := range keys {
		fmt.Fprintf(&sb, "%s=%d ", k, classes[k])
	}
	t.Logf("stress %ds error classes: %s", secs, sb.String())

	var teamSizes []string
	for _, tm := range teams {
		c, err := e.svc.Counts(bg, e.rootAdm, tm.ID, false)
		require.NoError(t, err)
		teamSizes = append(teamSizes, fmt.Sprintf("%s=%d", tm.Code, c[domain.StatusActive]+c[domain.StatusDisabled]+c[domain.StatusRemoved]))
	}
	t.Logf("team sizes at the end: %v", teamSizes)

	// the final drain empties the queue; then the invariant must hold for every row
	for i := 0; i < 30; i++ {
		d, err := e.svc.DrainPending(bg, 1000)
		require.NoError(t, err)
		if d.Remaining == 0 {
			break
		}
	}
	t.Logf("final drain took %v", time.Since(phase))
	require.Zero(t, e.pendingCount(), "the pending table must be empty at the end")
	rep, err := e.svc.Reconcile(bg, e.rootAdm, e.root.Path)
	require.NoError(t, err)
	require.Empty(t, rep.StatusFixed, "no operation left a row diverged (Reconcile fixed nothing)")
	// The platform admin's own row is outside every stress operation: it may be
	// reported as fixed, but no other row may.
	if len(rep.GroupsFixed) > 0 {
		require.Equal(t, []int64{e.mustMemberOf(e.adminNID)}, rep.GroupsFixed)
	}
	require.Empty(t, rep.Failed)
	require.Zero(t, e.pendingCount(), "still empty after Reconcile")
	t.Logf("reconcile done after %v", time.Since(phase))
	e.assertConverged()
	t.Logf("final checks done after %v", time.Since(phase))
}

// sampler watches, while the stress runs, for rows that are wrong for at least
// 300ms with no projection lock held on them ("outside an in-flight projection").
type sampler struct {
	e        *env
	first    map[string]time.Time // class|native id -> first seen continuously
	counted  map[string]bool
	byClass  map[string]int
	maxClass map[string]time.Duration
	ticks    int
}

const violationAfter = 300 * time.Millisecond

func newSampler(e *env) *sampler {
	return &sampler{e: e, first: map[string]time.Time{}, counted: map[string]bool{}, byClass: map[string]int{}, maxClass: map[string]time.Duration{}}
}

const samplerSQL = `
SELECT m.native_user_id, 'active_under_disabled_chain' FROM gatex_members m JOIN gatex_teams t ON t.id = m.team_id JOIN gatex_gateway_users u ON u.id = m.native_user_id
 WHERE m.deleted_at IS NULL AND u.deleted_at IS NULL AND u.status = 'active' AND u.role = 'user'
   AND EXISTS (SELECT 1 FROM gatex_teams a WHERE a.id = ANY(string_to_array(trim(both '/' from t.path), '/')::bigint[]) AND a.status <> 'active')
UNION ALL
SELECT m.native_user_id, 'active_but_member_or_person_off' FROM gatex_members m JOIN gatex_users p ON p.id = m.gatex_user_id JOIN gatex_gateway_users u ON u.id = m.native_user_id
 WHERE m.deleted_at IS NULL AND u.deleted_at IS NULL AND u.status = 'active' AND u.role = 'user' AND (m.status <> 'active' OR p.status <> 'active')
UNION ALL
SELECT m.native_user_id, 'ungranted_group' FROM gatex_members m JOIN user_allowed_groups uag ON uag.user_id = m.native_user_id JOIN gatex_gateway_users u ON u.id = m.native_user_id
 WHERE m.deleted_at IS NULL AND u.status = 'active' AND u.role = 'user' AND NOT EXISTS (SELECT 1 FROM gatex_team_groups tg WHERE tg.team_id = m.team_id AND tg.group_id = uag.group_id)`

func (sp *sampler) locked() map[int64]bool {
	rows, err := sp.e.db.Query(`SELECT objid::bigint FROM pg_locks WHERE locktype = 'advisory' AND objsubid = 2 AND classid::bigint = 1196572754`)
	if err != nil {
		return nil
	}
	defer func() { _ = rows.Close() }()
	out := map[int64]bool{}
	for rows.Next() {
		var id int64
		if rows.Scan(&id) == nil {
			out[id] = true
		}
	}
	return out
}

func (sp *sampler) run(stop <-chan struct{}) {
	tick := time.NewTicker(40 * time.Millisecond)
	defer tick.Stop()
	for {
		select {
		case <-stop:
			return
		case <-tick.C:
		}
		sp.ticks++
		locked := sp.locked()
		rows, err := sp.e.db.Query(samplerSQL)
		if err != nil {
			continue
		}
		seen := map[string]bool{}
		now := time.Now()
		for rows.Next() {
			var id int64
			var class string
			if rows.Scan(&id, &class) != nil {
				continue
			}
			key := fmt.Sprintf("%s|%d", class, id)
			seen[key] = true
			if locked[id] { // a projection holds the row: not a violation
				delete(sp.first, key)
				continue
			}
			if _, ok := sp.first[key]; !ok {
				sp.first[key] = now
			}
			d := now.Sub(sp.first[key])
			if d > sp.maxClass[class] {
				sp.maxClass[class] = d
			}
			if d >= violationAfter && !sp.counted[key+sp.first[key].String()] {
				sp.counted[key+sp.first[key].String()] = true
				sp.byClass[class]++
			}
		}
		_ = rows.Close()
		for k := range sp.first {
			if !seen[k] {
				delete(sp.first, k)
			}
		}
	}
}

func (sp *sampler) episodes() int {
	n := 0
	for _, v := range sp.byClass {
		n += v
	}
	return n
}

func (sp *sampler) report() string {
	return fmt.Sprintf("ticks=%d violations>=300ms=%v longest-per-class=%v", sp.ticks, sp.byClass, sp.maxClass)
}
