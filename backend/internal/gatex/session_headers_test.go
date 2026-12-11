//go:build unit

package gatex_test

import (
	"strings"
	"testing"

	"github.com/spf13/viper"
	"github.com/stretchr/testify/require"

	"github.com/Wei-Shaw/sub2api/internal/gatex"
)

// Unset (and the shipped example, which only shows the key in a comment) keeps
// the defaults; config.yaml or GATEX_SESSION_HEADERS replace them; an invalid
// name is an error that names it.
func TestLoadSessionHeaders(t *testing.T) {
	got, err := gatex.LoadSessionHeaders(nil)
	require.NoError(t, err)
	require.Nil(t, got)
	got, err = gatex.LoadSessionHeaders(viper.New())
	require.NoError(t, err)
	require.Nil(t, got, "unset: the defaults")

	v := viper.New()
	v.SetConfigFile("../../../deploy/config.example.yaml")
	require.NoError(t, v.ReadInConfig())
	got, err = gatex.LoadSessionHeaders(v)
	require.NoError(t, err)
	require.Nil(t, got, "the example keeps the defaults")

	yaml := func(s string) *viper.Viper {
		v := viper.New()
		v.SetConfigType("yaml")
		require.NoError(t, v.ReadConfig(strings.NewReader(s)))
		return v
	}
	got, err = gatex.LoadSessionHeaders(yaml("gatex:\n  session_headers:\n    - x-thread-id\n    - ' X-Client-Id '\n    - X-THREAD-ID\n    - ''\n"))
	require.NoError(t, err)
	require.Equal(t, []string{"X-Thread-Id", "X-Client-Id"}, got)

	got, err = gatex.LoadSessionHeaders(yaml("gatex:\n  session_headers: []\n"))
	require.NoError(t, err)
	require.Equal(t, []string{}, got, "an empty list reads none")

	_, err = gatex.LoadSessionHeaders(yaml("gatex:\n  session_headers:\n    - 'X Client Id'\n"))
	require.ErrorContains(t, err, `"X Client Id"`)
	_, err = gatex.LoadSessionHeaders(yaml("gatex:\n  session_headers:\n    - 12\n"))
	require.Error(t, err)

	t.Setenv("GATEX_SESSION_HEADERS", "X-Chat-Id, client_id")
	v = viper.New()
	v.SetEnvKeyReplacer(strings.NewReplacer(".", "_"))
	v.AutomaticEnv()
	got, err = gatex.LoadSessionHeaders(v)
	require.NoError(t, err)
	require.Equal(t, []string{"X-Chat-Id", "Client_id"}, got)
}

func TestNormalizeSessionHeaders_Bounds(t *testing.T) {
	names := make([]string, gatex.MaxSessionHeaders+1)
	for i := range names {
		names[i] = "X-H" + strings.Repeat("a", i+1)
	}
	_, err := gatex.NormalizeSessionHeaders(names)
	require.Error(t, err)
	_, err = gatex.NormalizeSessionHeaders(names[:gatex.MaxSessionHeaders])
	require.NoError(t, err)
	_, err = gatex.NormalizeSessionHeaders([]string{"X-" + strings.Repeat("a", 64)})
	require.Error(t, err)
	_, err = gatex.NormalizeSessionHeaders([]string{"X-Bad:Name"})
	require.Error(t, err)
}
