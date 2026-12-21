//go:build unit

package externalsync

import (
	"strings"
	"testing"

	"github.com/spf13/viper"
	"github.com/stretchr/testify/require"
)

func TestLoadConfigDisabledByDefaultAndExample(t *testing.T) {
	cfg, err := LoadConfig(nil)
	require.NoError(t, err)
	require.False(t, cfg.Enabled)

	cfg, err = LoadConfig(viper.New())
	require.NoError(t, err)
	require.False(t, cfg.Enabled)

	v := viper.New()
	v.SetConfigFile("../../../../deploy/config.example.yaml")
	require.NoError(t, v.ReadInConfig())
	require.True(t, v.IsSet(EnabledConfigKey))
	cfg, err = LoadConfig(v)
	require.NoError(t, err)
	require.False(t, cfg.Enabled)
}

func TestLoadConfigDefaultsAndExplicitZeroInitialBalance(t *testing.T) {
	keyB64, _ := genAESKeyB64(t)
	yamlCfg := `
gatex:
  external_sync:
    enabled: true
    sources:
      - name: upstream-gw
        tokens:
          - sync_tok_new
          - sync_tok_old
        encryption_keys:
          - "` + keyB64 + `"
        default_team_id: 2
      - name: secondary-gw
        tokens:
          - sync_tok_sec
        encryption_keys:
          - "` + keyB64 + `"
        default_team_code: dept-default
        email_domain: corp.example.com
        initial_balance: 0
`
	v := viper.New()
	v.SetConfigType("yaml")
	require.NoError(t, v.ReadConfig(strings.NewReader(yamlCfg)))

	cfg, err := LoadConfig(v)
	require.NoError(t, err)
	require.True(t, cfg.Enabled)

	compiled, err := compileConfig(cfg)
	require.NoError(t, err)
	require.Len(t, compiled, 2)
	require.Equal(t, DefaultEmailDomain, compiled[0].cfg.EmailDomain)
	require.Equal(t, DefaultInitialBalance, compiled[0].initialBalance)
	require.Equal(t, "corp.example.com", compiled[1].cfg.EmailDomain)
	require.Equal(t, 0.0, compiled[1].initialBalance)

	svc, err := New(cfg, Deps{})
	require.NoError(t, err)
	src, ok := svc.Authenticate("sync_tok_old")
	require.True(t, ok)
	require.Equal(t, "upstream-gw", src)
	src, ok = svc.Authenticate("sync_tok_sec")
	require.True(t, ok)
	require.Equal(t, "secondary-gw", src)
	_, ok = svc.Authenticate("wrong")
	require.False(t, ok)
}

func TestLoadConfigValidationErrors(t *testing.T) {
	keyB64, _ := genAESKeyB64(t)
	neg := -1.0
	huge := 1e10
	cases := []struct {
		name string
		cfg  Config
	}{
		{"no sources", Config{Enabled: true}},
		{"empty name", Config{Enabled: true, Sources: []SourceConfig{{Tokens: []string{"t"}, EncryptionKeys: []string{keyB64}, DefaultTeamID: 1}}}},
		{"duplicate source name", Config{Enabled: true, Sources: []SourceConfig{
			{Name: "a", Tokens: []string{"t1"}, EncryptionKeys: []string{keyB64}, DefaultTeamID: 1},
			{Name: "a", Tokens: []string{"t2"}, EncryptionKeys: []string{keyB64}, DefaultTeamID: 1},
		}}},
		{"missing tokens", Config{Enabled: true, Sources: []SourceConfig{{Name: "a", EncryptionKeys: []string{keyB64}, DefaultTeamID: 1}}}},
		{"duplicate token across sources", Config{Enabled: true, Sources: []SourceConfig{
			{Name: "a", Tokens: []string{"same"}, EncryptionKeys: []string{keyB64}, DefaultTeamID: 1},
			{Name: "b", Tokens: []string{"same"}, EncryptionKeys: []string{keyB64}, DefaultTeamID: 1},
		}}},
		{"missing encryption key", Config{Enabled: true, Sources: []SourceConfig{{Name: "a", Tokens: []string{"t"}, DefaultTeamID: 1}}}},
		{"missing default team", Config{Enabled: true, Sources: []SourceConfig{{Name: "a", Tokens: []string{"t"}, EncryptionKeys: []string{keyB64}}}}},
		{"invalid default team code", Config{Enabled: true, Sources: []SourceConfig{{Name: "a", Tokens: []string{"t"}, EncryptionKeys: []string{keyB64}, DefaultTeamCode: "root"}}}},
		{"invalid email domain", Config{Enabled: true, Sources: []SourceConfig{{Name: "a", Tokens: []string{"t"}, EncryptionKeys: []string{keyB64}, DefaultTeamID: 1, EmailDomain: "invalid"}}}},
		{"negative initial balance", Config{Enabled: true, Sources: []SourceConfig{{Name: "a", Tokens: []string{"t"}, EncryptionKeys: []string{keyB64}, DefaultTeamID: 1, InitialBalance: &neg}}}},
		{"excessive initial balance", Config{Enabled: true, Sources: []SourceConfig{{Name: "a", Tokens: []string{"t"}, EncryptionKeys: []string{keyB64}, DefaultTeamID: 1, InitialBalance: &huge}}}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := compileConfig(tc.cfg)
			require.Error(t, err)
		})
	}
}
