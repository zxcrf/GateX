package autorouter

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"log/slog"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// SettingKey is the row of upstream's settings table that holds the auto
// router's business-policy JSON.
const SettingKey = "gatex_auto_router"

// PollInterval is how often an instance reads the runtime settings.
const PollInterval = 15 * time.Second

const loadTimeout = 3 * time.Second

// Sources of an effective configuration (View.Source).
const (
	SourceYAML     = "yaml"
	SourceDB       = "db"
	SourceForceOff = "force_off"
)

// Warning codes that describe the settings state rather than the policy.
const (
	// WarningDBConfigCorrupt: the stored row is not valid JSON or does not
	// validate; the runtime keeps the last known good configuration (or YAML on
	// a cold start) and the console may overwrite it with expected_version 0.
	WarningDBConfigCorrupt = "db_config_corrupt"
	// WarningForceOffActive: the deployment's force_off is on; the saved
	// configuration is stored but not installed.
	WarningForceOffActive = "force_off_active"
)

// Errors returned by Settings.Update.
var (
	// ErrVersionConflict: the stored version differs from expected_version.
	ErrVersionConflict = errors.New("autorouter: config version conflict")
	// ErrNoStore: the settings cannot be saved (no database).
	ErrNoStore = errors.New("autorouter: auto router settings are not available")
)

// InvalidError is a refused configuration; Field names the offending part.
type InvalidError struct {
	Field   string
	Message string
}

func (e *InvalidError) Error() string { return "autorouter: " + e.Field + ": " + e.Message }

// SettingsStore persists the business-policy JSON in the settings table. Save
// is a compare-and-swap on the stored version: expectedVersion 0 inserts a new
// row (or repairs a corrupt one), a positive value updates only when the
// stored version matches.
type SettingsStore interface {
	Get(ctx context.Context) (string, bool, error)
	Save(ctx context.Context, value string, expectedVersion int) error
}

// View is the answer of GET /admin/auto-router/config (minus the classifier
// health, which the HTTP layer probes).
type View struct {
	Config   DBConfig `json:"config"`
	Source   string   `json:"source"`
	Version  int      `json:"version"`
	Warnings []string `json:"warnings,omitempty"`
	// AllowedHosts is the YAML-only probe allowlist. It is not part of the
	// console DTO; the HTTP layer reads it to configure the probe client.
	AllowedHosts []string `json:"-"`
}

// UpdateResult is the answer of PUT /admin/auto-router/config.
type UpdateResult struct {
	Config   DBConfig `json:"config"`
	Version  int      `json:"version"`
	Applied  bool     `json:"applied"`
	Warnings []string `json:"warnings,omitempty"`
}

// Settings holds the effective auto-router configuration of this instance: the
// YAML base with the DB business-policy layer over it. A nil *Settings is off.
type Settings struct {
	base             Config
	store            SettingsStore
	log              *slog.Logger
	poll             time.Duration
	install          func(Config)
	platforms        PlatformLookup
	platformPresence PlatformPresence

	cur     atomic.Pointer[applied]
	storeMu sync.Mutex
	// lastGood is the last effective configuration applied from a valid DB
	// row; a corrupt row keeps it on a hot instance.
	lastGood    Config
	hasLastGood bool

	stopOnce sync.Once
	stopCh   chan struct{}
	done     chan struct{}
}

type applied struct {
	cfg      Config
	source   string
	version  int
	raw      string
	warnings []string
}

// NewSettings returns the settings of base, read from store (nil: the
// deployment configuration only). Call Start to read the store.
func NewSettings(base Config, store SettingsStore, log *slog.Logger) *Settings {
	if log == nil {
		log = slog.Default()
	}
	s := &Settings{base: base, store: store, log: log, poll: PollInterval,
		stopCh: make(chan struct{}), done: make(chan struct{})}
	warnings := base.Warnings()
	if base.ForceOff {
		warnings = prependWarning(warnings, WarningForceOffActive)
	}
	s.cur.Store(&applied{cfg: base, source: SourceYAML, version: 0, warnings: warnings})
	return s
}

// SetPollInterval changes the poll interval (tests); before Start.
func (s *Settings) SetPollInterval(d time.Duration) { s.poll = d }

// SetInstaller sets the callback that installs (or removes) the runtime router
// for an effective configuration; before Start.
func (s *Settings) SetInstaller(fn func(Config)) { s.install = fn }

// SetPlatformLookup sets the catalog platform resolver used by warnings;
// before Start.
func (s *Settings) SetPlatformLookup(fn PlatformLookup) { s.platforms = fn }

// SetPlatformPresence sets the catalog platform-presence resolver used by
// warnings; before Start.
func (s *Settings) SetPlatformPresence(fn PlatformPresence) { s.platformPresence = fn }

// Current is the effective configuration. Zero (off) on nil.
func (s *Settings) Current() Config {
	if s == nil {
		return Config{}
	}
	return s.cur.Load().cfg
}

// Start installs the current configuration and keeps polling the store.
func (s *Settings) Start(ctx context.Context) {
	// Recompute the initial warnings now that the platform lookup is set.
	s.storeMu.Lock()
	cur := s.cur.Load()
	updated := *cur
	updated.warnings = s.warningsFor(ctx, cur.cfg)
	if s.base.ForceOff {
		updated.warnings = prependWarning(updated.warnings, WarningForceOffActive)
	}
	s.cur.Store(&updated)
	s.storeMu.Unlock()
	if s.install != nil {
		s.install(s.cur.Load().cfg)
	}
	if s.store == nil || s.poll <= 0 {
		close(s.done)
		return
	}
	lctx, cancel := context.WithTimeout(ctx, loadTimeout)
	if err := s.reload(lctx); err != nil {
		s.log.Warn("gatex: auto router runtime settings unavailable at startup; the deployment configuration applies", "error", err)
	}
	cancel()
	go func() {
		defer close(s.done)
		t := time.NewTicker(s.poll)
		defer t.Stop()
		var lastWarn time.Time
		for {
			select {
			case <-s.stopCh:
				return
			case <-t.C:
				c, cancel := context.WithTimeout(context.Background(), loadTimeout)
				if err := s.reload(c); err != nil && time.Since(lastWarn) > time.Minute {
					lastWarn = time.Now()
					s.log.Warn("gatex: auto router runtime settings reload failed; keeping the current ones", "error", err)
				}
				cancel()
			}
		}
	}()
}

// Stop ends the polling. Safe on nil and more than once.
func (s *Settings) Stop() {
	if s == nil {
		return
	}
	s.stopOnce.Do(func() { close(s.stopCh) })
	<-s.done
}

// reload reads the row and applies it. A read failure keeps the current
// settings; a corrupt or invalid row keeps the last known good configuration
// (or YAML on a cold start) and reports db_config_corrupt.
func (s *Settings) reload(ctx context.Context) error {
	s.storeMu.Lock()
	defer s.storeMu.Unlock()
	raw, ok, err := s.store.Get(ctx)
	if err != nil {
		return err
	}
	if !ok {
		raw = ""
	}
	if raw == s.cur.Load().raw {
		return nil
	}
	if raw == "" {
		s.hasLastGood = false
		return s.applyLocked(&applied{
			cfg: s.base, source: SourceYAML, version: 0, raw: "",
			warnings: s.warningsFor(ctx, s.base),
		})
	}
	var sc StoredConfig
	if err := json.Unmarshal([]byte(raw), &sc); err != nil || sc.Version < 1 {
		return s.applyCorruptLocked(ctx, raw)
	}
	if err := sc.Config.Validate(s.base); err != nil {
		return s.applyCorruptLocked(ctx, raw)
	}
	eff := ApplyDBConfig(s.base, sc.Config)
	s.lastGood = eff
	s.hasLastGood = true
	return s.applyLocked(&applied{
		cfg: eff, source: SourceDB, version: sc.Version, raw: raw,
		warnings: s.warningsFor(ctx, eff),
	})
}

func (s *Settings) applyCorruptLocked(ctx context.Context, raw string) error {
	cfg := s.base
	if s.hasLastGood {
		cfg = s.lastGood
	}
	s.log.Error("gatex: auto router runtime settings are corrupt; keeping the last known good configuration", "key", SettingKey)
	warnings := prependWarning(s.warningsFor(ctx, cfg), WarningDBConfigCorrupt)
	return s.applyLocked(&applied{
		cfg: cfg, source: SourceYAML, version: 0, raw: raw, warnings: warnings,
	})
}

func (s *Settings) applyLocked(a *applied) error {
	if s.base.ForceOff {
		a.warnings = prependWarning(a.warnings, WarningForceOffActive)
	}
	s.cur.Store(a)
	if s.install != nil {
		s.install(a.cfg)
	}
	return nil
}

// warningsFor computes the policy warnings, using the catalog when available.
func (s *Settings) warningsFor(ctx context.Context, cfg Config) []string {
	if s.platforms == nil {
		return cfg.Warnings()
	}
	if s.platformPresence != nil {
		return cfg.WarningsWithCatalog(ctx, s.platforms, s.platformPresence)
	}
	return cfg.WarningsWithPlatforms(ctx, s.platforms)
}

// WarningsFor reports the policy warnings of an arbitrary configuration (the
// dry-run's draft) using the same catalog lookup as the saved one.
func (s *Settings) WarningsFor(ctx context.Context, cfg Config) []string {
	if s == nil {
		return cfg.Warnings()
	}
	return s.warningsFor(ctx, cfg)
}

// View answers the settings that apply on this instance.
func (s *Settings) View(ctx context.Context) View {
	a := s.cur.Load()
	source := a.source
	if s.base.ForceOff {
		source = SourceForceOff
	}
	return View{
		Config:       DBConfigFromConfig(a.cfg),
		Source:       source,
		Version:      a.version,
		Warnings:     a.warnings,
		AllowedHosts: cloneStrings(s.base.DecisionServiceAllowedHosts),
	}
}

// Update validates db, saves it with a compare-and-swap on expectedVersion and
// applies it on this instance at once; the others follow within PollInterval.
func (s *Settings) Update(ctx context.Context, db DBConfig, expectedVersion int) (UpdateResult, error) {
	if s.store == nil {
		return UpdateResult{}, ErrNoStore
	}
	if expectedVersion < 0 {
		return UpdateResult{}, &InvalidError{Field: "expected_version", Message: "must be >= 0"}
	}
	if err := db.Validate(s.base); err != nil {
		return UpdateResult{}, &InvalidError{Field: "config", Message: err.Error()}
	}
	s.storeMu.Lock()
	defer s.storeMu.Unlock()
	next := StoredConfig{Version: expectedVersion + 1, Config: db}
	raw, err := json.Marshal(next)
	if err != nil {
		return UpdateResult{}, err
	}
	if err := s.store.Save(ctx, string(raw), expectedVersion); err != nil {
		return UpdateResult{}, err
	}
	eff := ApplyDBConfig(s.base, db)
	s.lastGood = eff
	s.hasLastGood = true
	warnings := s.warningsFor(ctx, eff)
	isApplied := !s.base.ForceOff
	if s.base.ForceOff {
		warnings = prependWarning(warnings, WarningForceOffActive)
	}
	s.cur.Store(&applied{cfg: eff, source: SourceDB, version: next.Version, raw: string(raw), warnings: warnings})
	if s.install != nil {
		s.install(eff)
	}
	return UpdateResult{Config: DBConfigFromConfig(eff), Version: next.Version, Applied: isApplied, Warnings: warnings}, nil
}

// DBConfigFromConfig extracts the business-policy layer from an effective
// configuration. Every field is populated, so the console always sees the
// values that apply (including any legacy singular YAML fallback surfaced in
// shadow_fallback_models).
func DBConfigFromConfig(c Config) DBConfig {
	expose := c.ExposeInModelsList
	allow := c.AllowTierFallback
	explicit := c.ExplicitTierFallback
	toolErr := c.ToolErrorUpgrade
	ttl := int(c.Session.TTL / time.Second)
	timeout := int(c.DecisionTimeout / time.Millisecond)
	fb := c.ShadowFallbackModel
	fallbacks := mergeFallbackList(c.ShadowFallbackModels, c.ShadowFallbackModel)
	profiles := cloneProfiles(c.Profiles)
	for i := range profiles {
		if pfb := strings.TrimSpace(profiles[i].ShadowFallbackModel); pfb != "" {
			profiles[i].ShadowFallbackModels = mergeFallbackList(profiles[i].ShadowFallbackModels, pfb)
		}
	}
	url := c.DecisionServiceURL
	return DBConfig{
		Mode:                 c.Mode,
		ShadowFallbackModel:  &fb,
		ShadowFallbackModels: &fallbacks,
		ExposeInModelsList:   &expose,
		AllowTierFallback:    &allow,
		ExplicitTierFallback: &explicit,
		Bias:                 c.Bias,
		ToolFloor:            c.ToolFloor,
		ToolErrorUpgrade:     &toolErr,
		SessionTTLSec:        &ttl,
		DecisionServiceURL:   &url,
		DecisionTimeoutMS:    &timeout,
		TierPools:            cloneTierPools(c.TierPools),
		Profiles:             profiles,
	}
}

func mergeFallbackList(list []string, legacy string) []string {
	out := cloneStrings(list)
	if out == nil {
		out = []string{}
	}
	if fb := strings.TrimSpace(legacy); fb != "" {
		found := false
		for _, existing := range out {
			if existing == fb {
				found = true
				break
			}
		}
		if !found {
			out = append(out, fb)
		}
	}
	return out
}

func prependWarning(warnings []string, w string) []string {
	for _, existing := range warnings {
		if existing == w {
			return warnings
		}
	}
	out := make([]string, 0, len(warnings)+1)
	out = append(out, w)
	out = append(out, warnings...)
	return out
}

// SQLStore keeps the business-policy JSON in upstream's settings table under
// SettingKey; every instance reads the same row.
type SQLStore struct {
	db   *sql.DB
	base Config
}

// NewSQLStore is the PostgreSQL SettingsStore. base is the deployment
// configuration the stored business-policy layer is validated over.
func NewSQLStore(db *sql.DB, base Config) *SQLStore { return &SQLStore{db: db, base: base} }

func (s *SQLStore) Get(ctx context.Context) (string, bool, error) {
	var value string
	err := s.db.QueryRowContext(ctx, `SELECT value FROM settings WHERE key = $1`, SettingKey).Scan(&value)
	if errors.Is(err, sql.ErrNoRows) {
		return "", false, nil
	}
	if err != nil {
		return "", false, err
	}
	return value, true, nil
}

// Save is the compare-and-swap described on SettingsStore.
func (s *SQLStore) Save(ctx context.Context, value string, expectedVersion int) error {
	if expectedVersion == 0 {
		res, err := s.db.ExecContext(ctx, `INSERT INTO settings (key, value, updated_at) VALUES ($1, $2, NOW())
ON CONFLICT (key) DO NOTHING`, SettingKey, value)
		if err != nil {
			return err
		}
		n, err := res.RowsAffected()
		if err != nil {
			return err
		}
		if n == 1 {
			return nil
		}
		// The row exists. Repair it only when it is corrupt (no valid version),
		// and only over the exact value that was read: a concurrent repair must
		// lose the race instead of overwriting the winner.
		var raw string
		if err := s.db.QueryRowContext(ctx, `SELECT value FROM settings WHERE key = $1`, SettingKey).Scan(&raw); err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				return ErrVersionConflict
			}
			return err
		}
		if _, ok := parseStoredVersion(raw); ok && s.validStored(raw) {
			return ErrVersionConflict
		}
		res, err = s.db.ExecContext(ctx, `UPDATE settings SET value = $1, updated_at = NOW() WHERE key = $2 AND value = $3`, value, SettingKey, raw)
		if err != nil {
			return err
		}
		n, err = res.RowsAffected()
		if err != nil {
			return err
		}
		if n == 0 {
			return ErrVersionConflict
		}
		return nil
	}
	// expectedVersion > 0: read the raw value first so a corrupt row (whose
	// JSON cast would fail) is reported as a conflict, not a database error.
	var raw string
	err := s.db.QueryRowContext(ctx, `SELECT value FROM settings WHERE key = $1`, SettingKey).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		return ErrVersionConflict
	}
	if err != nil {
		return err
	}
	if cur, ok := parseStoredVersion(raw); !ok || cur != expectedVersion {
		return ErrVersionConflict
	}
	res, err := s.db.ExecContext(ctx, `UPDATE settings SET value = $1, updated_at = NOW()
WHERE key = $2 AND (value::jsonb->>'version')::int = $3`, value, SettingKey, expectedVersion)
	if err != nil {
		return err
	}
	n, err := res.RowsAffected()
	if err != nil {
		return err
	}
	if n == 0 {
		return ErrVersionConflict
	}
	return nil
}

// parseStoredVersion returns the version of a stored row, or false when the
// row is not valid JSON or carries no positive version.
func parseStoredVersion(raw string) (int, bool) {
	var sc StoredConfig
	if err := json.Unmarshal([]byte(raw), &sc); err != nil {
		return 0, false
	}
	if sc.Version < 1 {
		return 0, false
	}
	return sc.Version, true
}

// validStored reports whether raw is a parseable row whose config validates
// over the deployment base. A row that fails either check is repairable with
// expected_version 0.
func (s *SQLStore) validStored(raw string) bool {
	var sc StoredConfig
	if err := json.Unmarshal([]byte(raw), &sc); err != nil || sc.Version < 1 {
		return false
	}
	return sc.Config.Validate(s.base) == nil
}
