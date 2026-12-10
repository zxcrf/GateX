//go:build integration

package gatex_test

import (
	"fmt"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

// TestOwnTransfersNameFollowsCurrentState: the name of an administrator
// counterpart is given only while that row is in good standing; it is masked
// again when the row is disabled, removed, tampered with, or in the root team,
// and a person without a display name is named by role only.
func TestOwnTransfersNameFollowsCurrentState(t *testing.T) {
	k := newKeysEnv(t)
	ds := k.firstLogin(k.dave) // dave: member of sub, below alpha
	exec := func(q string, args ...any) {
		t.Helper()
		_, err := k.db.Exec(q, args...)
		require.NoError(t, err)
	}
	exec(`UPDATE gatex_users SET display_name = 'Alice A' WHERE id = $1`, k.alice.PersonID)
	require.Equal(t, 200, k.call("POST", fmt.Sprintf("/admin/members/%d/mint", k.alice.MemberID), k.adm, gin.H{"amount": 100}).Status)
	grant := k.call("POST", fmt.Sprintf("/team/members/%d/balance", k.dave.MemberID), k.as, gin.H{"amount": 5, "direction": "grant", "notes": "hi"})
	require.Equal(t, 200, grant.Status, grant.raw)

	// from reads the granting party of the row as dave sees it: name, role.
	from := func() []any {
		t.Helper()
		r := k.call("GET", "/team/me/transfers", ds, nil)
		require.Equal(t, 200, r.Status, r.raw)
		var p struct {
			Items []map[string]any `json:"items"`
		}
		r.into(t, &p)
		for _, it := range p.Items {
			if it["notes"] == "hi" {
				require.Nil(t, it["from"], "never an id")
				require.Equal(t, true, it["from_external"])
				return []any{it["from_name"], it["from_role"]}
			}
		}
		t.Fatalf("row not found: %s", r.raw)
		return nil
	}
	named, masked := []any{"Alice A", "team_admin"}, []any{nil, nil}
	require.Equal(t, named, from())

	// No display name: no name to give, the role stays.
	exec(`UPDATE gatex_users SET display_name = '' WHERE id = $1`, k.alice.PersonID)
	require.Equal(t, []any{nil, "team_admin"}, from())
	exec(`UPDATE gatex_users SET display_name = 'Alice A' WHERE id = $1`, k.alice.PersonID)

	// A tampered row (upstream role admin, not the platform-admin row).
	exec(`UPDATE gatex_gateway_users SET role = 'admin' WHERE id = $1`, k.alice.NativeUserID)
	require.Equal(t, masked, from(), "a tampered admin row is never named")
	exec(`UPDATE gatex_gateway_users SET role = 'user' WHERE id = $1`, k.alice.NativeUserID)
	require.Equal(t, named, from())

	// The upstream row disabled or deleted.
	exec(`UPDATE gatex_gateway_users SET status = 'disabled' WHERE id = $1`, k.alice.NativeUserID)
	require.Equal(t, masked, from(), "a disabled upstream row")
	exec(`UPDATE gatex_gateway_users SET status = 'active' WHERE id = $1`, k.alice.NativeUserID)
	require.Equal(t, named, from())

	// A team admin of the root team (the root is everyone's ancestor, and its
	// admin role is reserved for the platform admin).
	tx, err := k.db.Begin()
	require.NoError(t, err)
	var rootNative, rootPerson int64
	require.NoError(t, tx.QueryRow(`INSERT INTO gatex_gateway_users (email, password_hash, role) VALUES ('rootadmin@synthetic.test', 'x', 'user') RETURNING id`).Scan(&rootNative))
	require.NoError(t, tx.QueryRow(`INSERT INTO gatex_users (email, password_hash, display_name) VALUES ('rootadmin@example.com', 'x', 'Root R') RETURNING id`).Scan(&rootPerson))
	var rootMember int64
	require.NoError(t, tx.QueryRow(`INSERT INTO gatex_members (gatex_user_id, team_id, role, native_user_id) VALUES ($1, $2, 'team_admin', $3) RETURNING id`,
		rootPerson, k.adm.teamID, rootNative).Scan(&rootMember))
	require.NoError(t, tx.Commit())
	exec(`INSERT INTO gatex_balance_transfers (actor_member_id, actor_native_user_id, from_native_user_id, to_native_user_id, amount, kind, notes)
VALUES ($1,$2,$2,$3,1,'transfer','root')`, rootMember, rootNative, k.dave.NativeUserID)
	r := k.call("GET", "/team/me/transfers", ds, nil)
	require.Equal(t, 200, r.Status, r.raw)
	require.NotContains(t, r.raw, "Root R", "a root-team team_admin row is never named")
	require.NotContains(t, r.raw, "rootadmin")

	// The member disabled, then removed.
	dis := k.call("PATCH", fmt.Sprintf("/team/members/%d", k.alice.MemberID), k.adm, gin.H{"status": "disabled"})
	require.Equal(t, 200, dis.Status, dis.raw)
	require.Equal(t, masked, from(), "a disabled member")
	en := k.call("PATCH", fmt.Sprintf("/team/members/%d", k.alice.MemberID), k.adm, gin.H{"status": "active"})
	require.Equal(t, 200, en.Status, en.raw)
	require.Equal(t, named, from())
	rm := k.call("DELETE", fmt.Sprintf("/team/members/%d", k.alice.MemberID), k.adm, nil)
	require.Equal(t, 200, rm.Status, rm.raw)
	require.Equal(t, masked, from(), "a removed member")
}
