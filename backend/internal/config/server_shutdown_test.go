package config

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func TestLoadDefaultGracefulShutdown(t *testing.T) {
	resetViperWithJWTSecret(t)

	cfg, err := Load()
	require.NoError(t, err)
	require.Equal(t, 10, cfg.Server.DrainDelaySeconds)
	require.Equal(t, 600, cfg.Server.ShutdownTimeoutSeconds)
}

func TestLoadGracefulShutdownFromEnv(t *testing.T) {
	resetViperWithJWTSecret(t)
	t.Setenv("SERVER_DRAIN_DELAY_SECONDS", "0")
	t.Setenv("SERVER_SHUTDOWN_TIMEOUT_SECONDS", "45")

	cfg, err := Load()
	require.NoError(t, err)
	require.Equal(t, 0, cfg.Server.DrainDelaySeconds)
	require.Equal(t, 45, cfg.Server.ShutdownTimeoutSeconds)
}

func TestValidateGracefulShutdownRange(t *testing.T) {
	cases := []struct {
		name    string
		env     map[string]string
		wantErr string
	}{
		{"negative drain", map[string]string{"SERVER_DRAIN_DELAY_SECONDS": "-1"}, "server.drain_delay_seconds"},
		{"drain too long", map[string]string{"SERVER_DRAIN_DELAY_SECONDS": "301"}, "server.drain_delay_seconds"},
		{"zero timeout", map[string]string{"SERVER_SHUTDOWN_TIMEOUT_SECONDS": "0"}, "server.shutdown_timeout_seconds"},
		{"timeout too long", map[string]string{"SERVER_SHUTDOWN_TIMEOUT_SECONDS": "3601"}, "server.shutdown_timeout_seconds"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			resetViperWithJWTSecret(t)
			for k, v := range tc.env {
				t.Setenv(k, v)
			}
			_, err := Load()
			require.ErrorContains(t, err, tc.wantErr)
		})
	}
}
