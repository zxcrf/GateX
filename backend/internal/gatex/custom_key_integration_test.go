//go:build integration

package gatex_test

import (
	"fmt"
	"strings"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/handler"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/stretchr/testify/require"
)

// TestMemberCreatesKeyWithOwnValue: a member carries an existing key over by
// creating it with its value through upstream's own POST /api/v1/keys, which is
// what the web app's 新建密钥 → 手动填写 sends. The value is stored as typed and
// found by the lookup the gateway authenticates with; a value somebody else
// holds is refused; a value longer than the gateway accepts (and than
// api_keys.key holds) is a 400, not an internal error from the insert.
func TestMemberCreatesKeyWithOwnValue(t *testing.T) {
	k := newKeysEnv(t)
	r := k.call("PUT", fmt.Sprintf("/team/teams/%d/groups", k.alpha), k.adm, map[string]any{"group_ids": []int64{k.group}})
	require.Equal(t, 200, r.Status, r.raw)

	keys, ok := k.deps.KeyImporter.(*service.APIKeyService)
	require.True(t, ok, "the env wires upstream's key service")
	k.router.POST("/api/v1/keys", k.deps.JWTAuth, handler.NewAPIKeyHandler(keys).Create)
	create := func(s *session, value string) *reply {
		t.Helper()
		return k.do("POST", "/api/v1/keys", s.jwt, map[string]any{"name": "carried over", "group_id": k.group, "custom_key": value})
	}
	rows := func(value string) int {
		t.Helper()
		var n int
		require.NoError(t, k.db.QueryRow(`SELECT count(*) FROM api_keys WHERE key = $1`, value).Scan(&n))
		return n
	}

	const legacy = "sk-legacy_AIStack-0123456789abcdefXYZ"
	r = create(k.bs, legacy)
	require.Equal(t, 200, r.Status, r.raw)
	require.Equal(t, legacy, r.field(t, "key"), "the one-time answer carries the value as typed")
	var owner int64
	require.NoError(t, k.db.QueryRow(`SELECT user_id FROM api_keys WHERE key = $1`, legacy).Scan(&owner))
	require.Equal(t, k.bob.NativeUserID, owner)
	found, err := keys.GetByKey(t.Context(), legacy)
	require.NoError(t, err)
	require.Equal(t, k.bob.NativeUserID, found.UserID)

	// Unique across everybody: another member of the same team cannot take it.
	r = create(k.as, legacy)
	require.Equal(t, 409, r.Status, r.raw)
	require.Equal(t, "API_KEY_EXISTS", r.Reason)
	require.Equal(t, 1, rows(legacy))

	// The longest value the gateway accepts is stored; one character more is refused before the insert.
	longest := "sk-" + strings.Repeat("a", service.MaxAPIKeyCredentialBytes-3)
	r = create(k.bs, longest)
	require.Equal(t, 200, r.Status, r.raw)
	require.Equal(t, 1, rows(longest))
	tooLong := longest + "b"
	r = create(k.bs, tooLong)
	require.Equal(t, 400, r.Status, r.raw)
	require.Equal(t, "API_KEY_TOO_LONG", r.Reason)
	require.Equal(t, 0, rows(tooLong))

	// Upstream's other rules.
	r = create(k.bs, "sk-0123456789a")
	require.Equal(t, 400, r.Status, r.raw)
	require.Equal(t, "API_KEY_TOO_SHORT", r.Reason)
	r = create(k.bs, "sk-has space-0123456789")
	require.Equal(t, 400, r.Status, r.raw)
	require.Equal(t, "API_KEY_INVALID_CHARS", r.Reason)
}
