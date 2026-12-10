//go:build integration

package gatex_test

import (
	"fmt"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

// Review fixes of slice S3 (grants side).

func (g *grantsEnv) changes() int {
	g.t.Helper()
	var n int
	require.NoError(g.t, g.db.QueryRow(`SELECT count(*) FROM gatex_grant_changes`).Scan(&n))
	return n
}

// The snapshot's change log moves for what the snapshot reads and for nothing
// else: a balance write (the hot path of every billed request) does not.
func TestGrantChangeLogOnlyMovesForWhatTheSnapshotReads(t *testing.T) {
	g := newGrantsEnv(t)
	base := g.changes()

	_, err := g.db.Exec(`UPDATE gatex_gateway_users SET balance = balance + 1, updated_at = NOW() WHERE id = $1`, g.bob.NativeUserID)
	require.NoError(t, err)
	_, err = g.db.Exec(`UPDATE gatex_users SET last_login_at = NOW(), updated_at = NOW() WHERE id = (SELECT gatex_user_id FROM gatex_members WHERE id = $1)`, g.bob.MemberID)
	require.NoError(t, err)
	require.Equal(t, base, g.changes(), "billing and login writes leave it alone")

	require.Equal(t, 200, g.grant(g.adm, g.x, g.bob.MemberID).Status)
	require.Greater(t, g.changes(), base, "a grant")
	n := g.changes()
	require.Equal(t, 200, g.revoke(g.adm, g.x, g.bob.MemberID).Status)
	require.Greater(t, g.changes(), n, "a deletion")

	n = g.changes()
	_, err = g.db.Exec(`UPDATE gatex_gateway_users SET status = 'disabled' WHERE id = $1`, g.bob.NativeUserID)
	require.NoError(t, err)
	require.Greater(t, g.changes(), n, "an upstream user's status")
	n = g.changes()
	_, err = g.db.Exec(`UPDATE gatex_models SET access = 'all' WHERE id = $1`, g.x)
	require.NoError(t, err)
	require.Greater(t, g.changes(), n, "a model's access")
}

// A grant request names the member it stopped at, locks the members in
// ascending order, and applies nothing when one is refused.
func TestGrantErrorsNameTheMember(t *testing.T) {
	g := newGrantsEnv(t)
	require.Equal(t, 200, g.grant(g.adm, g.x, g.alice.MemberID).Status)
	// erin is in another branch: alice's request stops at her, bob is not granted.
	r := g.grant(g.as, g.x, g.erin.MemberID, g.bob.MemberID)
	require.Equal(t, 404, r.Status, r.raw)
	require.Equal(t, "GATEX_GRANT_MEMBER_NOT_FOUND", r.Reason)
	require.Equal(t, fmt.Sprint(g.erin.MemberID), fmt.Sprint(r.Meta["member_id"]))
	require.NotContains(t, g.allowed(g.bob.NativeUserID), "secret-x")
	// Self: named too.
	r = g.grant(g.as, g.x, g.alice.MemberID)
	require.Equal(t, "GATEX_SELF_TARGET", r.Reason)
	require.Equal(t, fmt.Sprint(g.alice.MemberID), fmt.Sprint(r.Meta["member_id"]))
	// Descending ids are fine (the order is the server's).
	ids := []int64{g.dave.MemberID, g.bob.MemberID}
	slices.SortFunc(ids, func(a, b int64) int { return int(b - a) })
	require.Equal(t, 200, g.grant(g.as, g.x, ids...).Status)
}

// A team admin's own grant is locked while the transfer runs: a revoke of it
// in flight decides first, and the transfer then finds nothing held.
func TestPassOnWaitsForTheActorsOwnGrant(t *testing.T) {
	g := newGrantsEnv(t)
	require.Equal(t, 200, g.grant(g.adm, g.x, g.alice.MemberID).Status)

	tx, err := g.db.Begin()
	require.NoError(t, err)
	_, err = tx.Exec(`DELETE FROM gatex_model_grants WHERE model_id = $1 AND member_id = $2`, g.x, g.alice.MemberID)
	require.NoError(t, err)

	done := make(chan *reply, 1)
	go func() { done <- g.grant(g.as, g.x, g.bob.MemberID) }()
	select {
	case r := <-done:
		_ = tx.Rollback()
		t.Fatalf("the transfer did not wait for the revoke in flight: %d %s", r.Status, r.raw)
	case <-time.After(400 * time.Millisecond):
	}
	require.NoError(t, tx.Commit())
	r := <-done
	require.Equal(t, 404, r.Status, r.raw)
	require.Equal(t, "GATEX_GRANT_MODEL_NOT_FOUND", r.Reason)
	require.NotContains(t, g.allowed(g.bob.NativeUserID), "secret-x")
}

// Many writers at once: the snapshot ends up equal to the database, whatever
// reloads overlapped.
func TestSnapshotConvergesUnderConcurrentChanges(t *testing.T) {
	g := newGrantsEnv(t)
	members := []created{g.alice, g.bob, g.dave, g.carol, g.erin}
	var wg sync.WaitGroup
	for round := 0; round < 4; round++ {
		for _, m := range members {
			for _, model := range []int64{g.x, g.y} {
				wg.Add(1)
				go func() {
					defer wg.Done()
					if (int(m.MemberID)+int(model)+round)%3 == 0 {
						_ = g.revoke(g.adm, model, m.MemberID)
					} else {
						_ = g.grant(g.adm, model, m.MemberID)
					}
				}()
			}
		}
	}
	wg.Wait()
	want := map[int64][]string{}
	for _, m := range members {
		rows, err := g.db.Query(`SELECT gm.code FROM gatex_model_grants gr JOIN gatex_models gm ON gm.id = gr.model_id WHERE gr.member_id = $1 ORDER BY gm.code`, m.MemberID)
		require.NoError(t, err)
		codes := []string{"pub-model"}
		for rows.Next() {
			var c string
			require.NoError(t, rows.Scan(&c))
			codes = append(codes, c)
		}
		require.NoError(t, rows.Close())
		slices.Sort(codes)
		want[m.NativeUserID] = codes
	}
	for _, m := range members {
		m := m
		require.Eventually(t, func() bool {
			got, _ := g.module.Grants.Allowlist(m.NativeUserID)
			got = slices.Clone(got)
			slices.Sort(got)
			return slices.Equal(got, want[m.NativeUserID])
		}, 5*time.Second, 20*time.Millisecond, "member %d", m.MemberID)
	}
}

// Grants stay when a model is opened; the catalog says how many come back.
func TestGrantCountSurvivesOpeningTheModel(t *testing.T) {
	g := newGrantsEnv(t)
	require.Equal(t, 200, g.grant(g.adm, g.x, g.bob.MemberID, g.dave.MemberID).Status)
	require.Equal(t, float64(2), g.catalogModel(g.x)["grant_count"])
	d := g.catalogModel(g.x)
	r := g.call("POST", fmt.Sprintf("/admin/catalog/models/%d/access", g.x), g.adm, map[string]any{"row_version": d["row_version"], "access": "all"})
	require.Equal(t, 200, r.Status, r.raw)
	require.Equal(t, float64(2), g.catalogModel(g.x)["grant_count"], "kept while open to everybody")
	var n int
	require.NoError(t, g.db.QueryRow(`SELECT count(*) FROM gatex_model_grants WHERE model_id = $1`, g.x).Scan(&n))
	require.Equal(t, 2, n)
	d = g.catalogModel(g.x)
	r = g.call("POST", fmt.Sprintf("/admin/catalog/models/%d/access", g.x), g.adm, map[string]any{"row_version": d["row_version"], "access": "granted"})
	require.Equal(t, 200, r.Status, r.raw)
	require.Contains(t, g.allowed(g.bob.NativeUserID), "secret-x", "the old grants apply again")
	require.NotContains(t, g.allowed(g.carol.NativeUserID), "secret-x")
	// The list carries it too.
	pr := g.call("GET", "/admin/catalog/models", g.adm, nil)
	require.Equal(t, 200, pr.Status, pr.raw)
	var page struct {
		Items []map[string]any `json:"items"`
	}
	pr.into(t, &page)
	found := false
	for _, it := range page.Items {
		if it["code"] == "secret-x" {
			found = true
			require.Equal(t, float64(2), it["grant_count"])
		}
	}
	require.True(t, found)
}
