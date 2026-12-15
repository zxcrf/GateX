//go:build unit

package catalog

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func TestIsVersionAvailable(t *testing.T) {
	require.False(t, isVersionAvailable(nil))
	require.False(t, isVersionAvailable(&Version{}))
	require.False(t, isVersionAvailable(&Version{Sources: []Source{
		{AccountID: 1, Enabled: false, Health: HealthHealthy},
		{AccountID: 2, Enabled: true, Health: HealthError},
		{AccountID: 3, Enabled: true, Health: HealthUnschedulable},
		{AccountID: 4, Enabled: true, Health: HealthDisabled},
		{AccountID: 5, Enabled: true, Health: HealthMissing},
	}}))
	require.True(t, isVersionAvailable(&Version{Sources: []Source{
		{AccountID: 1, Enabled: true, Health: HealthError},
		{AccountID: 2, Enabled: true, Health: HealthHealthy, SourceRole: RolePrimary},
	}}))
	require.True(t, isVersionAvailable(&Version{Sources: []Source{
		{AccountID: 3, Enabled: true, Health: HealthHealthy, SourceRole: RoleFallback},
	}}))
}

func TestFilterAppliedAliases(t *testing.T) {
	empty := filterAppliedAliases([]string{"a", "b"}, "m", nil)
	require.NotNil(t, empty)
	require.Empty(t, empty)

	applied := map[string]string{
		"Alias-One": "model-a",
		"Alias-Two": "model-b",
	}
	got := filterAppliedAliases([]string{"Alias-One", "Alias-Two", "Unapplied"}, "model-a", applied)
	require.Equal(t, []string{"Alias-One"}, got)

	none := filterAppliedAliases([]string{"Unapplied"}, "model-a", applied)
	require.NotNil(t, none)
	require.Empty(t, none)
}
