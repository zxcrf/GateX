//go:build unit

package gatex_test

import (
	"strings"
	"testing"

	"github.com/spf13/viper"
	"github.com/stretchr/testify/require"

	"github.com/Wei-Shaw/sub2api/internal/gatex"
)

// The Higress import is off unless the configuration switches it on: nothing
// set, the shipped example, and a value that is not true all leave it off;
// config.yaml or GATEX_HIGRESS_IMPORT_ENABLED turn it on.
func TestLoadHigressImport(t *testing.T) {
	require.False(t, gatex.LoadHigressImport(nil))
	require.False(t, gatex.LoadHigressImport(viper.New()), "off by default")

	v := viper.New()
	v.SetConfigFile("../../../deploy/config.example.yaml")
	require.NoError(t, v.ReadInConfig())
	require.True(t, v.IsSet(gatex.HigressImportKey), "the example lists the switch")
	require.False(t, gatex.LoadHigressImport(v), "the example ships switched off")

	v = viper.New()
	v.SetConfigType("yaml")
	require.NoError(t, v.ReadConfig(strings.NewReader("gatex:\n  higress_import:\n    enabled: true\n")))
	require.True(t, gatex.LoadHigressImport(v))

	for raw, want := range map[string]bool{"true": true, "false": false, "": false, "yes-please": false} {
		t.Setenv("GATEX_HIGRESS_IMPORT_ENABLED", raw)
		v = viper.New()
		v.SetEnvKeyReplacer(strings.NewReplacer(".", "_"))
		v.AutomaticEnv()
		require.Equal(t, want, gatex.LoadHigressImport(v), "GATEX_HIGRESS_IMPORT_ENABLED=%q", raw)
	}
}
