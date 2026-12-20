//go:build unit

package gatex

import (
	"context"
	"database/sql"
	"log/slog"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/stretchr/testify/require"

	"github.com/Wei-Shaw/sub2api/internal/gatex/autorouter"
	"github.com/Wei-Shaw/sub2api/internal/gatex/autorouter/sandbox"
	servermiddleware "github.com/Wei-Shaw/sub2api/internal/server/middleware"
)

func TestInstallAutoRouter(t *testing.T) {
	defer servermiddleware.SetGatexAutoRouter(nil)
	m := &Module{log: slog.New(slog.DiscardHandler)}

	cfg := autorouter.DefaultConfig()
	cfg.Mode = autorouter.ModeActive
	m.installAutoRouter(cfg, nil)
	require.True(t, servermiddleware.GatexAutoRouterInstalled())
	require.NotNil(t, m.autoRouter)
	require.Equal(t, autorouter.ModeActive, m.autoRouter.Config().Mode)

	cfg.Mode = autorouter.ModeOff
	m.installAutoRouter(cfg, nil)
	require.False(t, servermiddleware.GatexAutoRouterInstalled())
	require.Nil(t, m.autoRouter)

	cfg.Mode = autorouter.ModeActive
	cfg.ForceOff = true
	m.installAutoRouter(cfg, nil)
	require.False(t, servermiddleware.GatexAutoRouterInstalled(), "force_off keeps the router nil")
	require.Nil(t, m.autoRouter)
}

func TestStartAutoRouterYAMLOffDBActive(t *testing.T) {
	defer servermiddleware.SetGatexAutoRouter(nil)
	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	defer func() { _ = db.Close() }()
	mock.ExpectQuery(`SELECT value FROM settings WHERE key = \$1`).
		WithArgs(autorouter.SettingKey).
		WillReturnRows(sqlmock.NewRows([]string{"value"}).AddRow(`{"version":1,"config":{"mode":"active"}}`))

	m := &Module{log: slog.New(slog.DiscardHandler), deps: ModuleDeps{DB: db}}
	m.opt.AutoRouter = autorouter.DefaultConfig() // YAML mode off
	m.opt.AutoRouterPoll = 10 * time.Millisecond
	m.startAutoRouter(context.Background(), nil)
	m.autoRouterSettings.Stop()

	require.True(t, servermiddleware.GatexAutoRouterInstalled(), "the DB setting turns the router on even when YAML is off")
	require.NotNil(t, m.autoRouter)
	require.Equal(t, autorouter.ModeActive, m.autoRouter.Config().Mode)
	require.NotNil(t, m.shadowRecorder)
}

func TestInstallAutoRouterReusesShadowRecorder(t *testing.T) {
	defer servermiddleware.SetGatexAutoRouter(nil)
	m := &Module{log: slog.New(slog.DiscardHandler), shadowRecorder: autorouter.NewShadowRecorder()}

	cfg := autorouter.DefaultConfig()
	cfg.Mode = autorouter.ModeShadow
	cfg.ShadowFallbackModel = "fb-1"
	cfg.TierPools = map[autorouter.Tier][]string{
		autorouter.TierEco:      {"eco-1"},
		autorouter.TierBalanced: {"bal-1"},
		autorouter.TierQuality:  {"qual-1"},
	}
	m.installAutoRouter(cfg, nil)
	require.NotNil(t, m.autoRouter)
	dec, err := m.autoRouter.Decide(context.Background(), autorouter.Input{
		RequestedModel: "auto",
		Signals:        autorouter.Signals{TotalChars: 100},
	})
	require.NoError(t, err)
	require.True(t, dec.Shadow)
	require.Equal(t, 1, m.shadowRecorder.Stats("", 20).Summary.Total)

	// A hot reload installs a new router but keeps the same recorder.
	cfg.Mode = autorouter.ModeActive
	m.installAutoRouter(cfg, nil)
	require.Equal(t, 1, m.shadowRecorder.Stats("", 20).Summary.Total)
}

func TestStartAutoRouterYAMLOffDBOff(t *testing.T) {
	defer servermiddleware.SetGatexAutoRouter(nil)
	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	defer func() { _ = db.Close() }()
	mock.ExpectQuery(`SELECT value FROM settings WHERE key = \$1`).
		WithArgs(autorouter.SettingKey).
		WillReturnError(sql.ErrNoRows)

	m := &Module{log: slog.New(slog.DiscardHandler), deps: ModuleDeps{DB: db}}
	m.opt.AutoRouter = autorouter.DefaultConfig()
	m.opt.AutoRouterPoll = 10 * time.Millisecond
	m.startAutoRouter(context.Background(), nil)
	m.autoRouterSettings.Stop()

	require.False(t, servermiddleware.GatexAutoRouterInstalled())
	require.Nil(t, m.autoRouter)
}

func TestStartAutoRouterForceOff(t *testing.T) {
	defer servermiddleware.SetGatexAutoRouter(nil)
	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	defer func() { _ = db.Close() }()
	mock.ExpectQuery(`SELECT value FROM settings WHERE key = \$1`).
		WithArgs(autorouter.SettingKey).
		WillReturnRows(sqlmock.NewRows([]string{"value"}).AddRow(`{"version":1,"config":{"mode":"active"}}`))

	m := &Module{log: slog.New(slog.DiscardHandler), deps: ModuleDeps{DB: db}}
	cfg := autorouter.DefaultConfig()
	cfg.ForceOff = true
	m.opt.AutoRouter = cfg
	m.opt.AutoRouterPoll = 10 * time.Millisecond
	m.startAutoRouter(context.Background(), nil)
	m.autoRouterSettings.Stop()

	require.False(t, servermiddleware.GatexAutoRouterInstalled(), "force_off keeps the router nil")
	require.Nil(t, m.autoRouter)
}

func TestInitSandboxAgentStatus(t *testing.T) {
	settings := autorouter.NewSettings(autorouter.DefaultConfig(), nil, slog.New(slog.DiscardHandler))
	settings.Start(context.Background())
	defer settings.Stop()
	m := &Module{log: slog.New(slog.DiscardHandler), autoRouterSettings: settings}

	// Disabled by default: the stub answers 503 and the console sees the reason.
	m.initSandboxAgent(Options{}, ModuleDeps{})
	require.NotNil(t, m.sandbox)
	require.False(t, m.sandbox.Enabled())
	v := settings.View(context.Background())
	require.False(t, v.SandboxAgent.Enabled)
	require.Equal(t, sandbox.ReasonDisabled, v.SandboxAgent.Reason)

	// Enabled without a model channel: still off, with its own reason.
	cfg := sandbox.DefaultConfig()
	cfg.Enabled = true
	m.initSandboxAgent(Options{SandboxAgent: cfg}, ModuleDeps{})
	require.False(t, m.sandbox.Enabled())
	v = settings.View(context.Background())
	require.False(t, v.SandboxAgent.Enabled)
	require.Equal(t, sandbox.ReasonNoLLM, v.SandboxAgent.Reason)
}
