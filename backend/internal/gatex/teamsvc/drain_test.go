//go:build integration

package teamsvc_test

import (
	"context"
	"errors"
	"os"
	"strconv"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/Wei-Shaw/sub2api/internal/gatex/domain"
	"github.com/Wei-Shaw/sub2api/internal/gatex/teamsvc"
	"github.com/Wei-Shaw/sub2api/internal/service"
)

// Crash simulation: the GateX change and its queue rows are committed, the
// projection never runs. DrainPending finishes the job and empties the table.
func TestDrainPendingConvergesAfterCrash(t *testing.T) {
	e := newEnv(t)
	bg := context.Background()
	a := e.team(e.root, "aa")
	g := e.group("g")
	e.grant(a, g)
	var ms []*domain.MemberDetail
	for i := 0; i < 12; i++ {
		_, m := e.member(a, domain.RoleTeamMember)
		ms = append(ms, m)
	}
	require.Zero(t, e.pendingCount(), "confirmed projections leave nothing queued")

	// the very transaction SetTeamStatus commits, then the process "dies"
	require.NoError(t, e.st.WithTx(bg, func(ctx context.Context) error {
		if err := e.st.SetTeamStatus(ctx, a.ID, domain.StatusDisabled); err != nil {
			return err
		}
		return e.st.EnqueueProjectionSubtree(ctx, a.ID, "team_status")
	}))
	require.Equal(t, 12, e.pendingCount())
	for _, m := range ms {
		require.Equal(t, service.StatusActive, e.upstream(m.NativeUserID).Status, "nothing was projected")
	}
	st, err := e.svc.PendingStats(bg)
	require.NoError(t, err)
	require.Equal(t, 12, st.Count)
	require.Positive(t, st.OldestAge)

	rep, err := e.svc.DrainPending(bg, 100)
	require.NoError(t, err)
	require.Equal(t, 12, rep.Attempted)
	require.Equal(t, 12, rep.Drained)
	require.Zero(t, rep.Remaining)
	for _, m := range ms {
		require.Equal(t, service.StatusDisabled, e.upstream(m.NativeUserID).Status)
	}
	require.Zero(t, e.pendingCount())
	e.assertConverged()

	// same for a group change that never got projected
	require.NoError(t, e.st.WithTx(bg, func(ctx context.Context) error {
		if err := e.st.ReplaceTeamGroups(ctx, a.ID, nil, nil); err != nil {
			return err
		}
		return e.st.EnqueueProjectionTeam(ctx, a.ID, "team_groups")
	}))
	_, err = e.svc.DrainPending(bg, 100)
	require.NoError(t, err)
	for _, m := range ms {
		require.Empty(t, e.upstream(m.NativeUserID).AllowedGroups)
	}
	require.Zero(t, e.pendingCount())
}

// An injected upstream failure for one row: the operation says "recorded, will
// converge", the row stays queued with attempts, and a later drain converges it.
func TestFailedProjectionStaysQueuedAndConvergesLater(t *testing.T) {
	e := newEnv(t)
	bg := context.Background()
	a := e.team(e.root, "aa")
	_, ok := e.member(a, domain.RoleTeamMember)
	_, bad := e.member(a, domain.RoleTeamMember)

	e.admin.setHooks(func(id int64, in *service.UpdateUserInput) error {
		if id == bad.NativeUserID {
			return errors.New("upstream is down for this row")
		}
		return nil
	}, nil)
	_, err := e.svc.SetTeamStatus(bg, e.rootAdm, a.ID, domain.StatusDisabled)
	require.ErrorIs(t, err, teamsvc.ErrProjectionPending, "recorded, distinguishable from nothing happened")
	require.ErrorIs(t, err, teamsvc.ErrProjectionIncomplete)
	require.Equal(t, service.StatusDisabled, e.upstream(ok.NativeUserID).Status)
	require.Equal(t, 1, e.count(`SELECT COUNT(*) FROM gatex_projection_pending WHERE native_user_id = $1 AND attempts >= 1 AND last_error <> ''`, bad.NativeUserID))
	require.Zero(t, e.count(`SELECT COUNT(*) FROM gatex_projection_pending WHERE native_user_id = $1`, ok.NativeUserID), "the confirmed row left the queue")
	ta, err := e.st.GetTeamByIDRaw(bg, a.ID)
	require.NoError(t, err)
	require.Equal(t, domain.StatusDisabled, ta.Status, "the GateX change is recorded")

	// the failed row is in backoff: a drain right now skips it
	rep, err := e.svc.DrainPending(bg, 10)
	require.NoError(t, err)
	require.Zero(t, rep.Attempted)
	require.Equal(t, 1, rep.NotDue)
	require.Equal(t, 1, rep.Remaining)
	e.makeDue()
	rep, err = e.svc.DrainPending(bg, 10)
	require.ErrorIs(t, err, teamsvc.ErrProjectionIncomplete)
	require.Equal(t, 1, rep.Failed)
	require.Equal(t, 1, rep.Remaining)
	st, err := e.svc.PendingStats(bg)
	require.NoError(t, err)
	require.GreaterOrEqual(t, st.MaxAttempts, 2)

	e.admin.setHooks(nil, nil) // the failure is lifted
	e.makeDue()
	rep, err = e.svc.DrainPending(bg, 10)
	require.NoError(t, err)
	require.Zero(t, rep.Remaining)
	require.Equal(t, service.StatusDisabled, e.upstream(bad.NativeUserID).Status)
	require.Zero(t, e.pendingCount())
}

// Compare-and-delete: an enqueue that lands while a projection is running
// survives it.
func TestInterleavePendingReEnqueueIsNotLost(t *testing.T) {
	e := newEnv(t)
	bg := context.Background()
	a := e.team(e.root, "aa")
	g := e.group("g")
	_, m := e.member(a, domain.RoleTeamMember)
	// a grant change committed with its enqueue, not yet projected
	require.NoError(t, e.st.WithTx(bg, func(ctx context.Context) error {
		if err := e.st.ReplaceTeamGroups(ctx, a.ID, []int64{g}, nil); err != nil {
			return err
		}
		return e.st.EnqueueProjectionTeam(ctx, a.ID, "team_groups")
	}))
	require.Equal(t, 1, e.pendingCount())

	var once sync.Once
	e.admin.setHooks(nil, func(id int64, in *service.UpdateUserInput) {
		if id == m.NativeUserID {
			once.Do(func() { require.NoError(t, e.st.EnqueueProjectionIDs(bg, []int64{id}, "concurrent")) })
		}
	})
	_, err := e.svc.DrainPending(bg, 10)
	e.admin.setHooks(nil, nil)
	require.NoError(t, err)
	require.Equal(t, 1, e.pendingCount(), "the re-enqueue made during the projection must survive the compare-and-delete")
	require.Equal(t, []int64{g}, e.upstream(m.NativeUserID).AllowedGroups)

	_, err = e.svc.DrainPending(bg, 10)
	require.NoError(t, err)
	require.Zero(t, e.pendingCount())
}

// Several drainers and live operations at once: the invariant holds and the queue empties.
func TestConcurrentDrainersAndLiveOperations(t *testing.T) {
	e := newEnv(t)
	bg := context.Background()
	a := e.team(e.root, "aa")
	g1, g2 := e.group("g1"), e.group("g2")
	e.grant(a, g1)
	var ms []*domain.MemberDetail
	for i := 0; i < 8; i++ {
		_, m := e.member(a, domain.RoleTeamMember)
		ms = append(ms, m)
	}
	e.bulkMembers(a, 150)
	require.NoError(t, e.st.WithTx(bg, func(ctx context.Context) error {
		if err := e.st.SetTeamStatus(ctx, a.ID, domain.StatusDisabled); err != nil {
			return err
		}
		return e.st.EnqueueProjectionSubtree(ctx, a.ID, "team_status")
	}))

	var wg sync.WaitGroup
	for i := 0; i < 4; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for j := 0; j < 3; j++ {
				if _, err := e.svc.DrainPending(bg, 500); err != nil {
					t.Errorf("drain: %v", err)
				}
			}
		}()
	}
	wg.Add(1)
	go func() {
		defer wg.Done()
		for i := 0; i < 6; i++ {
			_, err := e.svc.SetTeamGroups(bg, e.rootAdm, a.ID, []int64{g1, g2}[:1+i%2])
			require.NoError(t, err)
			_ = e.svc.SetMemberStatus(bg, e.rootAdm, ms[i].ID, domain.StatusDisabled)
		}
	}()
	wg.Wait()
	for i := 0; i < 5 && e.pendingCount() > 0; i++ {
		_, err := e.svc.DrainPending(bg, 1000)
		require.NoError(t, err)
	}
	require.Zero(t, e.pendingCount())
	e.assertConverged()
}

// Enabling with the queue: a group grant on a big team converges through the queue too.
func TestOperationsLeaveTheQueueEmptyWhenConfirmed(t *testing.T) {
	e := newEnv(t)
	bg := context.Background()
	a := e.team(e.root, "aa")
	g := e.group("g")
	_, m := e.member(a, domain.RoleTeamMember)
	require.NoError(t, e.svc.SetMemberStatus(bg, e.rootAdm, m.ID, domain.StatusDisabled))
	require.NoError(t, setTeam(e.svc, bg, e.rootAdm, a.ID, domain.StatusDisabled))
	require.NoError(t, setTeam(e.svc, bg, e.rootAdm, a.ID, domain.StatusActive))
	_, err := e.svc.SetTeamGroups(bg, e.rootAdm, a.ID, []int64{g})
	require.NoError(t, err)
	require.NoError(t, setPerson(e.svc, bg, e.rootAdm, m.GatexUserID, domain.StatusDisabled))
	require.NoError(t, setPerson(e.svc, bg, e.rootAdm, m.GatexUserID, domain.StatusActive))
	require.Zero(t, e.pendingCount())
	st, err := e.svc.PendingStats(bg)
	require.NoError(t, err)
	require.Zero(t, st.Count)
	require.Zero(t, st.OldestAge)
}

// Time-to-disable for large scopes (measurement; GATEX_MEASURE=1 adds 5,000 members).
func TestMeasureTimeToDisableLargeTeam(t *testing.T) {
	sizes := []int{400}
	if measure5000() {
		sizes = append(sizes, 5000)
	}
	pool := 24
	if v := os.Getenv("GATEX_MEASURE_POOL"); v != "" {
		pool, _ = strconv.Atoi(v)
	}
	for _, n := range sizes {
		e := newEnvPool(t, pool)
		bg := context.Background()
		a := e.team(e.root, "aa")
		e.bulkMembers(a, n)
		// time until the LAST active row is closed (a poller watches the table)
		start := time.Now()
		lastRow := make(chan time.Duration, 1)
		stop := make(chan struct{})
		go func() {
			for {
				select {
				case <-stop:
					lastRow <- -1
					return
				case <-time.After(10 * time.Millisecond):
				}
				var active int
				if err := e.db.QueryRow(`SELECT COUNT(*) FROM gatex_gateway_users WHERE status = 'active' AND role = 'user' AND id IN (SELECT native_user_id FROM gatex_members WHERE team_id = $1)`, a.ID).Scan(&active); err == nil && active == 0 {
					lastRow <- time.Since(start)
					return
				}
			}
		}()
		_, err := e.svc.SetTeamStatus(bg, e.rootAdm, a.ID, domain.StatusDisabled)
		d := time.Since(start)
		close(stop)
		reached := <-lastRow
		require.NoError(t, err)
		require.Zero(t, e.activeUnderDisabled())
		require.Zero(t, e.pendingCount())
		t.Logf("MEASURED team disable: %d members, pool %d (projection limit %d): last row closed after %v (%.2f ms/row), operation returned after %v", n, pool, e.svc.ProjectionLimit(), reached, float64(reached.Microseconds())/1000/float64(n), d)
	}
}
