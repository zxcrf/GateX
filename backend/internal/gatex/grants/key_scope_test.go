//go:build unit

package grants

import (
	"testing"

	"github.com/stretchr/testify/require"
)

// Key 级模型限定 (#58): a key's allowlist is its owner's narrowed to the scope's
// codes and their aliases (a case-only alias included); a scope never adds a
// code the owner cannot call; a key without a scope gets the owner's list.
func TestSnapshotKeyAllowlist(t *testing.T) {
	s := &Service{}
	_, ready := s.KeyAllowlist(1, 10)
	require.False(t, ready, "no snapshot")

	public := []string{"glm-5.3", "pub-model", "GLM-5.3", "glm5-old"}
	snap := &snapshot{
		public:  public,
		active:  map[int64]struct{}{1: {}, 2: {}},
		own:     map[int64][]string{2: append(append([]string{}, public...), "secret-x", "Secret-Old")},
		aliases: map[string]string{"GLM-5.3": "glm-5.3", "glm5-old": "glm-5.3", "Secret-Old": "secret-x"},
		keys:    map[int64]keyScope{},
	}
	scope := func(key, user int64, codes ...string) {
		set := map[string]struct{}{}
		for _, c := range codes {
			set[c] = struct{}{}
		}
		snap.keys[key] = keyScope{user: user, codes: set, allow: snap.narrow(snap.allowlist(user), set)}
	}
	scope(20, 2, "glm-5.3")
	scope(21, 2, "secret-x")
	scope(10, 1, "secret-x", "pub-model") // user 1 does not hold secret-x
	scope(30, 3, "pub-model")             // user 3 is no effective member
	s.snap.Store(snap)

	got, ready := s.KeyAllowlist(2, 20)
	require.True(t, ready)
	require.Equal(t, []string{"glm-5.3", "GLM-5.3", "glm5-old"}, got, "the code and its aliases")
	got, _ = s.KeyAllowlist(2, 21)
	require.Equal(t, []string{"secret-x", "Secret-Old"}, got)
	got, _ = s.KeyAllowlist(1, 10)
	require.Equal(t, []string{"pub-model"}, got, "a scope never adds a model")
	got, _ = s.KeyAllowlist(3, 30)
	require.Empty(t, got, "not an effective member: nothing, scope or not")
	got, _ = s.KeyAllowlist(2, 99)
	require.Equal(t, snap.allowlist(2), got, "no scope: the owner's list")
	// A key presented with another user than its owner is narrowed for that user.
	got, _ = s.KeyAllowlist(1, 21)
	require.Empty(t, got)
}
