//go:build integration

package gatex_test

import (
	"fmt"
	"testing"

	"github.com/stretchr/testify/require"
)

// TestImportKeyOverHTTP: POST /admin/members/:id/keys creates a key with the
// given value for the member's upstream row, never echoes the value, answers a
// repeat with the same key, and refuses a value somebody else holds.
func TestImportKeyOverHTTP(t *testing.T) {
	k := newKeysEnv(t)
	defer k.noRawKeys()
	const raw = "sk-tn_IMPORTEDvalue0123456789abcdef"
	k.raw[-1] = raw
	path := fmt.Sprintf("/admin/members/%d/keys", k.bob.MemberID)
	body := map[string]any{"name": "carried over", "key": raw, "group_id": k.group, "quota": 25.5}

	// A group the team was not granted is refused (upstream's group rule).
	r := k.call("POST", path, k.adm, body)
	require.Equal(t, 403, r.Status, r.raw)
	require.Equal(t, "GROUP_NOT_ALLOWED", r.Reason)
	for _, team := range []int64{k.alpha, k.beta} {
		r = k.call("PUT", fmt.Sprintf("/team/teams/%d/groups", team), k.adm, map[string]any{"group_ids": []int64{k.group}})
		require.Equal(t, 200, r.Status, r.raw)
	}

	r = k.call("POST", path, k.adm, body)
	require.Equal(t, 201, r.Status, r.raw)
	id := r.id(t, "id")
	require.Equal(t, "sk-t****cdef", r.field(t, "masked_key"))
	require.Equal(t, float64(k.bob.MemberID), r.field(t, "member_id"))

	var owner int64
	var stored, name string
	var group int64
	var quota float64
	require.NoError(t, k.db.QueryRow(`SELECT user_id, key, name, group_id, quota FROM api_keys WHERE id = $1`, id).
		Scan(&owner, &stored, &name, &group, &quota))
	require.Equal(t, k.bob.NativeUserID, owner)
	require.Equal(t, raw, stored)
	require.Equal(t, "carried over", name)
	require.Equal(t, k.group, group)
	require.Equal(t, 25.5, quota)

	// Again: the same key, not a second one.
	r = k.call("POST", path, k.adm, body)
	require.Equal(t, 200, r.Status, r.raw)
	require.Equal(t, id, r.id(t, "id"))
	var n int
	require.NoError(t, k.db.QueryRow(`SELECT count(*) FROM api_keys WHERE key = $1`, raw).Scan(&n))
	require.Equal(t, 1, n)

	// The same value for another member: refused.
	r = k.call("POST", fmt.Sprintf("/admin/members/%d/keys", k.erin.MemberID), k.adm, body)
	require.Equal(t, 409, r.Status, r.raw)
	require.Equal(t, "API_KEY_EXISTS", r.Reason)

	// Upstream's custom-key rules apply.
	bad := map[string]any{"name": "x", "key": "sk-has space 0123456789", "group_id": k.group}
	r = k.call("POST", path, k.adm, bad)
	require.Equal(t, 400, r.Status, r.raw)

	// A member that does not exist, and a caller that is not the platform admin.
	r = k.call("POST", "/admin/members/999999/keys", k.adm, body)
	require.Equal(t, 404, r.Status, r.raw)
	r = k.call("POST", path, k.as, body)
	require.Contains(t, []int{401, 403}, r.Status, r.raw)
}
