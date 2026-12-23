//go:build unit

package autorouter

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"regexp"
	"sync"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/stretchr/testify/require"
)

// memSettingsStore is an in-memory SettingsStore with the same CAS semantics
// as SQLStore.
type memSettingsStore struct {
	mu   sync.Mutex
	raw  string
	ok   bool
	base Config
}

func newMemSettingsStore() *memSettingsStore {
	return &memSettingsStore{base: testBase()}
}

func (m *memSettingsStore) Get(context.Context) (string, bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.raw, m.ok, nil
}

func (m *memSettingsStore) validStored(raw string) bool {
	var sc StoredConfig
	if err := json.Unmarshal([]byte(raw), &sc); err != nil || sc.Version < 1 {
		return false
	}
	return sc.Config.Validate(m.base) == nil
}

func (m *memSettingsStore) Save(_ context.Context, value string, expectedVersion int) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if expectedVersion == 0 {
		if m.ok {
			if m.validStored(m.raw) {
				return ErrVersionConflict
			}
			m.raw = value
			return nil
		}
		m.raw = value
		m.ok = true
		return nil
	}
	if !m.ok {
		return ErrVersionConflict
	}
	cur, valid := parseStoredVersion(m.raw)
	if !valid || cur != expectedVersion {
		return ErrVersionConflict
	}
	m.raw = value
	return nil
}

func (m *memSettingsStore) setRaw(raw string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.raw = raw
	m.ok = true
}

func testBase() Config {
	c := DefaultConfig()
	c.TierPools = map[Tier][]string{
		TierEco:      {"claude-haiku-4-5"},
		TierBalanced: {"claude-sonnet-4-5"},
		TierQuality:  {"claude-opus-4-1"},
	}
	return c
}

func TestSettingsStateMachine(t *testing.T) {
	store := newMemSettingsStore()
	s := NewSettings(testBase(), store, nil)
	s.SetPollInterval(10 * time.Millisecond)
	s.Start(context.Background())
	defer s.Stop()

	v := s.View(context.Background())
	require.Equal(t, SourceYAML, v.Source)
	require.Equal(t, 0, v.Version)
	require.Equal(t, ModeOff, v.Config.Mode)

	res, err := s.Update(context.Background(), DBConfig{Mode: ModeActive}, 0)
	require.NoError(t, err)
	require.Equal(t, 1, res.Version)
	require.True(t, res.Applied)
	require.Equal(t, ModeActive, res.Config.Mode)

	v = s.View(context.Background())
	require.Equal(t, SourceDB, v.Source)
	require.Equal(t, 1, v.Version)
	require.Equal(t, ModeActive, v.Config.Mode)

	res, err = s.Update(context.Background(), DBConfig{Mode: ModeShadow, ShadowFallbackModel: strPtr("gpt-4o-mini")}, 1)
	require.NoError(t, err)
	require.Equal(t, 2, res.Version)
	require.Equal(t, ModeShadow, res.Config.Mode)

	// Stale versions are refused.
	_, err = s.Update(context.Background(), DBConfig{Mode: ModeActive}, 1)
	require.ErrorIs(t, err, ErrVersionConflict)
	_, err = s.Update(context.Background(), DBConfig{Mode: ModeActive}, 0)
	require.ErrorIs(t, err, ErrVersionConflict)

	// Invalid input is refused before touching the store.
	var ie *InvalidError
	_, err = s.Update(context.Background(), DBConfig{Mode: "bogus"}, 2)
	require.ErrorAs(t, err, &ie)
	require.Equal(t, "config", ie.Field)
	_, err = s.Update(context.Background(), DBConfig{Mode: ModeActive}, -1)
	require.ErrorAs(t, err, &ie)
	require.Equal(t, "expected_version", ie.Field)

	// The refused updates changed nothing.
	v = s.View(context.Background())
	require.Equal(t, 2, v.Version)
	require.Equal(t, ModeShadow, v.Config.Mode)
}

func TestSettingsForceOff(t *testing.T) {
	base := testBase()
	base.ForceOff = true
	store := newMemSettingsStore()
	var mu sync.Mutex
	var installed []Config
	s := NewSettings(base, store, nil)
	s.SetPollInterval(10 * time.Millisecond)
	s.SetInstaller(func(c Config) {
		mu.Lock()
		installed = append(installed, c)
		mu.Unlock()
	})
	s.Start(context.Background())
	defer s.Stop()

	v := s.View(context.Background())
	require.Equal(t, SourceForceOff, v.Source)
	require.Equal(t, 0, v.Version)
	require.Contains(t, v.Warnings, WarningForceOffActive)

	res, err := s.Update(context.Background(), DBConfig{Mode: ModeActive}, 0)
	require.NoError(t, err)
	require.False(t, res.Applied)
	require.Equal(t, 1, res.Version)
	require.Contains(t, res.Warnings, WarningForceOffActive)

	v = s.View(context.Background())
	require.Equal(t, SourceForceOff, v.Source)
	require.Equal(t, 1, v.Version)
	require.Equal(t, ModeActive, v.Config.Mode, "the saved config is still shown")

	mu.Lock()
	defer mu.Unlock()
	require.NotEmpty(t, installed)
	require.True(t, installed[len(installed)-1].ForceOff, "the installer sees force_off and keeps the router nil")
}

func TestSettingsCorruptColdStart(t *testing.T) {
	store := newMemSettingsStore()
	store.setRaw("{not json")
	s := NewSettings(testBase(), store, nil)
	s.SetPollInterval(10 * time.Millisecond)
	s.Start(context.Background())
	defer s.Stop()

	v := s.View(context.Background())
	require.Equal(t, SourceYAML, v.Source)
	require.Equal(t, 0, v.Version)
	require.Contains(t, v.Warnings, WarningDBConfigCorrupt)
	require.Equal(t, ModeOff, v.Config.Mode)

	// expected_version 0 repairs the corrupt row.
	res, err := s.Update(context.Background(), DBConfig{Mode: ModeActive}, 0)
	require.NoError(t, err)
	require.Equal(t, 1, res.Version)
	v = s.View(context.Background())
	require.Equal(t, SourceDB, v.Source)
	require.Equal(t, 1, v.Version)
	require.Equal(t, ModeActive, v.Config.Mode)
	require.NotContains(t, v.Warnings, WarningDBConfigCorrupt)
}

func TestSettingsInvalidConfigColdStart(t *testing.T) {
	store := newMemSettingsStore()
	store.setRaw(`{"version":2,"config":{"mode":"bogus"}}`)
	s := NewSettings(testBase(), store, nil)
	s.SetPollInterval(10 * time.Millisecond)
	s.Start(context.Background())
	defer s.Stop()

	v := s.View(context.Background())
	require.Equal(t, SourceYAML, v.Source)
	require.Equal(t, 0, v.Version)
	require.Contains(t, v.Warnings, WarningDBConfigCorrupt)
	require.Equal(t, ModeOff, v.Config.Mode)

	// expected_version 0 repairs the invalid row.
	res, err := s.Update(context.Background(), DBConfig{Mode: ModeActive}, 0)
	require.NoError(t, err)
	require.Equal(t, 1, res.Version)
	v = s.View(context.Background())
	require.Equal(t, SourceDB, v.Source)
	require.Equal(t, ModeActive, v.Config.Mode)
}

func TestSettingsCorruptHotKeepsLastGood(t *testing.T) {
	store := newMemSettingsStore()
	var mu sync.Mutex
	var installed []Config
	s := NewSettings(testBase(), store, nil)
	s.SetPollInterval(10 * time.Millisecond)
	s.SetInstaller(func(c Config) {
		mu.Lock()
		installed = append(installed, c)
		mu.Unlock()
	})
	s.Start(context.Background())
	defer s.Stop()

	_, err := s.Update(context.Background(), DBConfig{Mode: ModeActive}, 0)
	require.NoError(t, err)

	// Another writer corrupts the row.
	store.setRaw("{broken")
	require.Eventually(t, func() bool {
		v := s.View(context.Background())
		return v.Source == SourceYAML && v.Version == 0
	}, time.Second, 10*time.Millisecond)

	v := s.View(context.Background())
	require.Contains(t, v.Warnings, WarningDBConfigCorrupt)
	require.Equal(t, ModeActive, v.Config.Mode, "the hot instance keeps the last known good config")

	mu.Lock()
	last := installed[len(installed)-1]
	mu.Unlock()
	require.Equal(t, ModeActive, last.Mode, "the installer keeps the last known good config")

	// expected_version 0 repairs it.
	res, err := s.Update(context.Background(), DBConfig{Mode: ModeShadow, ShadowFallbackModel: strPtr("gpt-4o-mini")}, 0)
	require.NoError(t, err)
	require.Equal(t, 1, res.Version)
	v = s.View(context.Background())
	require.Equal(t, SourceDB, v.Source)
	require.Equal(t, ModeShadow, v.Config.Mode)
}

func TestSettingsPollAppliesOtherInstance(t *testing.T) {
	store := newMemSettingsStore()
	s1 := NewSettings(testBase(), store, nil)
	s1.SetPollInterval(10 * time.Millisecond)
	s1.Start(context.Background())
	defer s1.Stop()

	s2 := NewSettings(testBase(), store, nil)
	s2.SetPollInterval(10 * time.Millisecond)
	s2.Start(context.Background())
	defer s2.Stop()

	_, err := s1.Update(context.Background(), DBConfig{Mode: ModeActive}, 0)
	require.NoError(t, err)

	require.Eventually(t, func() bool {
		return s2.Current().Mode == ModeActive
	}, time.Second, 10*time.Millisecond)
	v := s2.View(context.Background())
	require.Equal(t, SourceDB, v.Source)
	require.Equal(t, 1, v.Version)
}

func TestSettingsConcurrentUpdateConflict(t *testing.T) {
	store := newMemSettingsStore()
	s1 := NewSettings(testBase(), store, nil)
	s2 := NewSettings(testBase(), store, nil)

	start := make(chan struct{})
	errs := make(chan error, 2)
	var wg sync.WaitGroup
	for _, s := range []*Settings{s1, s2} {
		wg.Add(1)
		go func(s *Settings) {
			defer wg.Done()
			<-start
			_, err := s.Update(context.Background(), DBConfig{Mode: ModeActive}, 0)
			errs <- err
		}(s)
	}
	close(start)
	wg.Wait()
	close(errs)

	var ok, conflict int
	for err := range errs {
		switch {
		case err == nil:
			ok++
		case errors.Is(err, ErrVersionConflict):
			conflict++
		default:
			t.Fatalf("unexpected error: %v", err)
		}
	}
	require.Equal(t, 1, ok, "exactly one writer wins")
	require.Equal(t, 1, conflict, "the other gets a version conflict")
}

func TestSettingsNoStore(t *testing.T) {
	s := NewSettings(testBase(), nil, nil)
	s.Start(context.Background())
	defer s.Stop()
	_, err := s.Update(context.Background(), DBConfig{Mode: ModeActive}, 0)
	require.ErrorIs(t, err, ErrNoStore)
	v := s.View(context.Background())
	require.Equal(t, SourceYAML, v.Source)
	require.Equal(t, 0, v.Version)
}

func TestSettingsWarningsUseCatalogPlatforms(t *testing.T) {
	base := testBase()
	base.TierPools = map[Tier][]string{
		TierEco:      {"my-eco-model"},
		TierBalanced: {"claude-sonnet-4-5"},
		TierQuality:  {"gpt-4o"},
	}
	store := newMemSettingsStore()
	s := NewSettings(base, store, nil)
	s.SetPlatformLookup(func(_ context.Context, codes []string) (map[string]string, error) {
		out := map[string]string{}
		for _, code := range codes {
			switch code {
			case "my-eco-model":
				out[code] = "anthropic"
			case "claude-sonnet-4-5":
				out[code] = "openai"
			case "gpt-4o":
				out[code] = "openai"
			}
		}
		return out, nil
	})
	s.SetPollInterval(10 * time.Millisecond)
	s.Start(context.Background())
	defer s.Stop()

	v := s.View(context.Background())
	// The catalog says my-eco-model is Anthropic (quiet), claude-sonnet-4-5 is
	// OpenAI (warn) and gpt-4o is OpenAI (warn).
	require.NotContains(t, v.Warnings, "pool_missing_anthropic:eco")
	require.Contains(t, v.Warnings, "pool_missing_anthropic:balanced")
	require.Contains(t, v.Warnings, "pool_missing_anthropic:quality")
}

// TestSettingsAllowedHosts: the YAML-only probe allowlist is exposed to the
// HTTP layer through View without leaking into the console DTO.
func TestSettingsAllowedHosts(t *testing.T) {
	base := testBase()
	base.DecisionServiceAllowedHosts = []string{"decision-service.internal", "10.0.0.0/8"}
	s := NewSettings(base, nil, nil)
	s.Start(context.Background())
	defer s.Stop()
	require.Equal(t, []string{"decision-service.internal", "10.0.0.0/8"}, s.View(context.Background()).AllowedHosts)

	// The returned slice is a copy: a caller cannot mutate the live config.
	v := s.View(context.Background())
	v.AllowedHosts[0] = "mutated"
	require.Equal(t, "decision-service.internal", s.View(context.Background()).AllowedHosts[0])
}

// TestSettingsWarningsSuppressAnthropicWithoutCatalogModels: the backend is
// the single source of truth for the pool_missing_anthropic warning.
func TestSettingsWarningsSuppressAnthropicWithoutCatalogModels(t *testing.T) {
	base := testBase() // three claude-* pools
	store := newMemSettingsStore()
	s := NewSettings(base, store, nil)
	s.SetPlatformLookup(func(_ context.Context, codes []string) (map[string]string, error) {
		out := make(map[string]string, len(codes))
		for _, code := range codes {
			out[code] = "openai"
		}
		return out, nil
	})
	s.SetPlatformPresence(func(context.Context, string) (bool, error) { return false, nil })
	s.Start(context.Background())
	defer s.Stop()

	for _, w := range s.View(context.Background()).Warnings {
		require.NotContains(t, w, WarningPoolMissingAnthropic)
	}

	// A catalog with an Anthropic model restores the warning.
	s2 := NewSettings(base, store, nil)
	s2.SetPlatformLookup(func(_ context.Context, codes []string) (map[string]string, error) {
		out := make(map[string]string, len(codes))
		for _, code := range codes {
			out[code] = "openai"
		}
		return out, nil
	})
	s2.SetPlatformPresence(func(context.Context, string) (bool, error) { return true, nil })
	s2.Start(context.Background())
	defer s2.Stop()
	require.Contains(t, s2.View(context.Background()).Warnings, WarningPoolMissingAnthropic+":eco")
}

func TestDBConfigFromConfigRoundTrip(t *testing.T) {
	base := testBase()
	base.Mode = ModeShadow
	base.ShadowFallbackModel = "gpt-4o-mini"
	base.ExposeInModelsList = false
	base.AllowTierFallback = false
	base.ExplicitTierFallback = true
	base.Bias = BiasCost
	base.ToolFloor = TierQuality
	base.ToolErrorUpgrade = false
	base.Session.TTL = 10 * time.Minute
	base.DecisionServiceURL = "http://decision-service:8000"
	base.DecisionTimeout = 400 * time.Millisecond

	db := DBConfigFromConfig(base)
	got := ApplyDBConfig(base, db)
	require.Equal(t, base.Mode, got.Mode)
	require.Equal(t, base.ShadowFallbackModel, got.ShadowFallbackModel)
	require.Equal(t, base.ExposeInModelsList, got.ExposeInModelsList)
	require.Equal(t, base.AllowTierFallback, got.AllowTierFallback)
	require.Equal(t, base.ExplicitTierFallback, got.ExplicitTierFallback)
	require.Equal(t, base.Bias, got.Bias)
	require.Equal(t, base.ToolFloor, got.ToolFloor)
	require.Equal(t, base.ToolErrorUpgrade, got.ToolErrorUpgrade)
	require.Equal(t, base.Session.TTL, got.Session.TTL)
	require.Equal(t, base.DecisionServiceURL, got.DecisionServiceURL)
	require.Equal(t, base.DecisionTimeout, got.DecisionTimeout)
	require.Equal(t, base.TierPools, got.TierPools)
	require.Equal(t, base.Profiles, got.Profiles)
}

func TestDBConfigFromConfigSurfacesLegacyYAMLAndClearsAcrossReload(t *testing.T) {
	base := testBase()
	base.Mode = ModeShadow
	base.ShadowFallbackModel = "legacy-yaml-fb"
	base.ShadowFallbackModels = []string{"yaml-fb-1"}
	base.Profiles[1].ShadowFallbackModel = "profile-legacy-fb"

	db := DBConfigFromConfig(base)
	require.NotNil(t, db.ShadowFallbackModels)
	require.Equal(t, []string{"yaml-fb-1", "legacy-yaml-fb"}, *db.ShadowFallbackModels)
	require.Equal(t, []string{"profile-legacy-fb"}, db.Profiles[1].ShadowFallbackModels)

	store := newMemSettingsStore()
	s := NewSettings(base, store, nil)
	s.Start(context.Background())
	defer s.Stop()

	// Clear global shadow fallbacks explicitly and reload into a fresh instance
	// (simulating another pod or a restart against the same YAML base).
	empty := []string{}
	_, err := s.Update(context.Background(), DBConfig{
		Mode:                 ModeShadow,
		ShadowFallbackModels: &empty,
		TierPools:            base.TierPools,
	}, 0)
	require.NoError(t, err)

	s2 := NewSettings(base, store, nil)
	s2.Start(context.Background())
	defer s2.Stop()

	eff := s2.cur.Load().cfg
	require.Empty(t, eff.ShadowFallbackModels)
	require.Empty(t, eff.ShadowFallbackModel)
	view := s2.View(context.Background()).Config
	require.NotNil(t, view.ShadowFallbackModels)
	require.Empty(t, *view.ShadowFallbackModels)
	require.NotNil(t, view.ShadowFallbackModel)
	require.Empty(t, *view.ShadowFallbackModel)
}

func TestSQLStoreSave(t *testing.T) {
	ctx := context.Background()
	insertSQL := regexp.QuoteMeta(`INSERT INTO settings (key, value, updated_at) VALUES ($1, $2, NOW())
ON CONFLICT (key) DO NOTHING`)
	selectSQL := regexp.QuoteMeta(`SELECT value FROM settings WHERE key = $1`)
	repairSQL := regexp.QuoteMeta(`UPDATE settings SET value = $1, updated_at = NOW() WHERE key = $2 AND value = $3`)
	updateSQL := regexp.QuoteMeta(`UPDATE settings SET value = $1, updated_at = NOW()
WHERE key = $2 AND (value::jsonb->>'version')::int = $3`)

	t.Run("insert new row", func(t *testing.T) {
		db, mock, err := sqlmock.New()
		require.NoError(t, err)
		defer func() { _ = db.Close() }()
		mock.ExpectExec(insertSQL).WithArgs(SettingKey, "v1").WillReturnResult(sqlmock.NewResult(1, 1))
		require.NoError(t, NewSQLStore(db, testBase()).Save(ctx, "v1", 0))
		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("insert conflict with valid row", func(t *testing.T) {
		db, mock, err := sqlmock.New()
		require.NoError(t, err)
		defer func() { _ = db.Close() }()
		mock.ExpectExec(insertSQL).WithArgs(SettingKey, "v1").WillReturnResult(sqlmock.NewResult(0, 0))
		mock.ExpectQuery(selectSQL).WithArgs(SettingKey).
			WillReturnRows(sqlmock.NewRows([]string{"value"}).AddRow(`{"version":1,"config":{}}`))
		require.ErrorIs(t, NewSQLStore(db, testBase()).Save(ctx, "v1", 0), ErrVersionConflict)
		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("insert conflict repairs corrupt row", func(t *testing.T) {
		db, mock, err := sqlmock.New()
		require.NoError(t, err)
		defer func() { _ = db.Close() }()
		mock.ExpectExec(insertSQL).WithArgs(SettingKey, "v1").WillReturnResult(sqlmock.NewResult(0, 0))
		mock.ExpectQuery(selectSQL).WithArgs(SettingKey).
			WillReturnRows(sqlmock.NewRows([]string{"value"}).AddRow(`{broken`))
		mock.ExpectExec(repairSQL).WithArgs("v1", SettingKey, `{broken`).WillReturnResult(sqlmock.NewResult(0, 1))
		require.NoError(t, NewSQLStore(db, testBase()).Save(ctx, "v1", 0))
		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("insert conflict repairs invalid config", func(t *testing.T) {
		db, mock, err := sqlmock.New()
		require.NoError(t, err)
		defer func() { _ = db.Close() }()
		mock.ExpectExec(insertSQL).WithArgs(SettingKey, "v1").WillReturnResult(sqlmock.NewResult(0, 0))
		mock.ExpectQuery(selectSQL).WithArgs(SettingKey).
			WillReturnRows(sqlmock.NewRows([]string{"value"}).AddRow(`{"version":1,"config":{"mode":"bogus"}}`))
		mock.ExpectExec(repairSQL).WithArgs("v1", SettingKey, `{"version":1,"config":{"mode":"bogus"}}`).WillReturnResult(sqlmock.NewResult(0, 1))
		require.NoError(t, NewSQLStore(db, testBase()).Save(ctx, "v1", 0))
		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("insert conflict repair loses the race", func(t *testing.T) {
		db, mock, err := sqlmock.New()
		require.NoError(t, err)
		defer func() { _ = db.Close() }()
		mock.ExpectExec(insertSQL).WithArgs(SettingKey, "v1").WillReturnResult(sqlmock.NewResult(0, 0))
		mock.ExpectQuery(selectSQL).WithArgs(SettingKey).
			WillReturnRows(sqlmock.NewRows([]string{"value"}).AddRow(`{broken`))
		mock.ExpectExec(repairSQL).WithArgs("v1", SettingKey, `{broken`).WillReturnResult(sqlmock.NewResult(0, 0))
		require.ErrorIs(t, NewSQLStore(db, testBase()).Save(ctx, "v1", 0), ErrVersionConflict)
		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("update matching version", func(t *testing.T) {
		db, mock, err := sqlmock.New()
		require.NoError(t, err)
		defer func() { _ = db.Close() }()
		mock.ExpectQuery(selectSQL).WithArgs(SettingKey).
			WillReturnRows(sqlmock.NewRows([]string{"value"}).AddRow(`{"version":2,"config":{}}`))
		mock.ExpectExec(updateSQL).WithArgs("v3", SettingKey, 2).WillReturnResult(sqlmock.NewResult(0, 1))
		require.NoError(t, NewSQLStore(db, testBase()).Save(ctx, "v3", 2))
		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("update stale version", func(t *testing.T) {
		db, mock, err := sqlmock.New()
		require.NoError(t, err)
		defer func() { _ = db.Close() }()
		mock.ExpectQuery(selectSQL).WithArgs(SettingKey).
			WillReturnRows(sqlmock.NewRows([]string{"value"}).AddRow(`{"version":2,"config":{}}`))
		require.ErrorIs(t, NewSQLStore(db, testBase()).Save(ctx, "v3", 1), ErrVersionConflict)
		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("update corrupt row is a conflict", func(t *testing.T) {
		db, mock, err := sqlmock.New()
		require.NoError(t, err)
		defer func() { _ = db.Close() }()
		mock.ExpectQuery(selectSQL).WithArgs(SettingKey).
			WillReturnRows(sqlmock.NewRows([]string{"value"}).AddRow(`{broken`))
		require.ErrorIs(t, NewSQLStore(db, testBase()).Save(ctx, "v3", 1), ErrVersionConflict)
		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("update missing row is a conflict", func(t *testing.T) {
		db, mock, err := sqlmock.New()
		require.NoError(t, err)
		defer func() { _ = db.Close() }()
		mock.ExpectQuery(selectSQL).WithArgs(SettingKey).WillReturnError(sql.ErrNoRows)
		require.ErrorIs(t, NewSQLStore(db, testBase()).Save(ctx, "v3", 1), ErrVersionConflict)
		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("update race loses", func(t *testing.T) {
		db, mock, err := sqlmock.New()
		require.NoError(t, err)
		defer func() { _ = db.Close() }()
		mock.ExpectQuery(selectSQL).WithArgs(SettingKey).
			WillReturnRows(sqlmock.NewRows([]string{"value"}).AddRow(`{"version":2,"config":{}}`))
		mock.ExpectExec(updateSQL).WithArgs("v3", SettingKey, 2).WillReturnResult(sqlmock.NewResult(0, 0))
		require.ErrorIs(t, NewSQLStore(db, testBase()).Save(ctx, "v3", 2), ErrVersionConflict)
		require.NoError(t, mock.ExpectationsWereMet())
	})
}
