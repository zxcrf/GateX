//go:build unit

package grants

import (
	"testing"

	"github.com/stretchr/testify/require"
)

// The alias reads of the snapshot (correctness review S2): CanonicalModel
// folds by the applied mapping only, OwnAliases lists the aliases of the
// user's own projection, PublicNames what everybody may call; nothing before
// a snapshot is loaded.
func TestSnapshotAliasReads(t *testing.T) {
	s := &Service{}
	require.Equal(t, "GLM-5.3", s.CanonicalModel("GLM-5.3"), "no snapshot: the name itself")
	_, ready := s.OwnAliases(1)
	require.False(t, ready)
	_, ready = s.PublicNames()
	require.False(t, ready)

	public := []string{"glm-5.3", "pub-model", "GLM-5.3", "glm5-old"}
	s.snap.Store(&snapshot{
		public: public,
		active: map[int64]struct{}{1: {}, 2: {}},
		own:    map[int64][]string{2: append(append([]string{}, public...), "secret-x", "Secret-Old")},
		// Applied by the last reconciliation. Moved-Old was moved since and is
		// in nobody's projection until its route is rewritten, but the gateway
		// still folds it by the route it has.
		aliases: map[string]string{"GLM-5.3": "glm-5.3", "glm5-old": "glm-5.3", "Secret-Old": "secret-x", "Moved-Old": "secret-x"},
	})

	require.Equal(t, "glm-5.3", s.CanonicalModel("GLM-5.3"))
	require.Equal(t, "secret-x", s.CanonicalModel("Moved-Old"))
	require.Equal(t, "glm-5.3", s.CanonicalModel("glm-5.3"), "a code is itself")
	require.Equal(t, "glm5-OLD", s.CanonicalModel("glm5-OLD"), "with case, as the routes compare")

	got, ready := s.OwnAliases(1)
	require.True(t, ready)
	require.Equal(t, []AliasOf{{Alias: "GLM-5.3", Model: "glm-5.3"}, {Alias: "glm5-old", Model: "glm-5.3"}}, got, "open models' aliases only")
	got, _ = s.OwnAliases(2)
	require.Equal(t, []AliasOf{{Alias: "GLM-5.3", Model: "glm-5.3"}, {Alias: "glm5-old", Model: "glm-5.3"}, {Alias: "Secret-Old", Model: "secret-x"}}, got,
		"the holder's granted model's aliases too")
	got, ready = s.OwnAliases(3)
	require.True(t, ready)
	require.Empty(t, got, "not an effective member: nothing")

	names, ready := s.PublicNames()
	require.True(t, ready)
	require.Equal(t, public, names)
}
