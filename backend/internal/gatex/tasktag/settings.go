package tasktag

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

// SettingKey is the row of upstream's settings table that holds the runtime
// settings the platform administrator saved in 系统设置 「任务打标」 (JSON of
// Runtime). Every field left out keeps the deployment value; no row: the
// deployment configuration applies as a whole. Like logmirror, every instance
// polls the row and applies a change within PollInterval.
const SettingKey = "gatex_task_tag"

// PollInterval is how often an instance reads the runtime settings.
const PollInterval = 15 * time.Second

const loadTimeout = 3 * time.Second

// Sources of an effective value (Item.Source).
const (
	SourceRuntime    = "runtime_setting"
	SourceDeployment = "deployment_config"
	SourceDefault    = "default"
	// SourceUsageAudit: the classifier model is the usage audit's (用量审计).
	SourceUsageAudit = "usage_audit"
)

// Runtime is what the platform administrator may change; nil leaves the
// deployment value. The credential and the queue size are not here.
type Runtime struct {
	Enabled            *bool     `json:"enabled,omitempty"`
	TitleHeaders       *[]string `json:"title_headers,omitempty"`
	RefererHeaders     *[]string `json:"referer_headers,omitempty"`
	SampleRate         *float64  `json:"sample_rate,omitempty"`
	SampleMaxPerMinute *int      `json:"sample_max_per_minute,omitempty"`
	SampleTurnChars    *int      `json:"sample_turn_chars,omitempty"`
	SampleTotalChars   *int      `json:"sample_total_chars,omitempty"`
	SampleMinSamples   *int      `json:"sample_min_samples,omitempty"`
	LLMBaseURL         *string   `json:"llm_base_url,omitempty"`
	LLMModel           *string   `json:"llm_model,omitempty"`
	LLMTimeoutSeconds  *int      `json:"llm_timeout_seconds,omitempty"`
}

// Effective is what applies now: the deployment configuration with the
// runtime settings over it.
type Effective struct {
	Enabled        bool
	TitleHeaders   []string
	RefererHeaders []string
	Sample         SampleConfig
	LLM            LLMConfig
}

// Item is one setting as answered: the value that applies, where it comes
// from, the deployment value it falls back to, and whether the console may
// change it.
type Item struct {
	Value      any    `json:"value"`
	Source     string `json:"source"`
	Deployment any    `json:"deployment"`
	Editable   bool   `json:"editable"`
}

// Status is this instance's stage 2 counters (since start).
type Status struct {
	// Sampled: calls picked by the rate; Classified: labels written;
	// Dropped: samples given up (queue full, over the per-minute cap, no
	// model); Failed: model calls or writes that failed.
	Sampled    int64 `json:"sampled"`
	Classified int64 `json:"classified"`
	Dropped    int64 `json:"dropped"`
	Failed     int64 `json:"failed"`
}

// View is the answer of the settings endpoints. Items are keyed by the JSON
// names of Runtime.
type View struct {
	Items map[string]Item `json:"items"`
	// LLMAPIKeySet: the deployment configuration holds a key for the
	// classifier (never answered). LLMSource: where the classifier model
	// comes from (deployment_config, runtime_setting, usage_audit) or "" when
	// none is set: samples are then dropped.
	LLMAPIKeySet bool   `json:"llm_api_key_set"`
	LLMSource    string `json:"llm_source"`
	// BaseURLLocked: the deployment holds a key, so the console cannot point
	// the classifier at another address (the key never goes to a host the
	// operator did not configure).
	BaseURLLocked bool   `json:"base_url_locked"`
	RulesVersion  int    `json:"rules_version"`
	Status        Status `json:"status"`
}

// InvalidError is a refused runtime setting; Field is its JSON name.
type InvalidError struct {
	Field   string
	Message string
}

func (e *InvalidError) Error() string { return "tasktag: " + e.Field + ": " + e.Message }

// SettingsStore keeps the runtime settings (upstream's settings table).
type SettingsStore interface {
	Get(ctx context.Context) (string, bool, error)
	Set(ctx context.Context, value string) error
	Delete(ctx context.Context) error
}

// AuditModel answers the classifier model of the usage audit settings
// (base URL, model, key); ok false when none is set.
type AuditModel func(ctx context.Context) (LLMConfig, bool)

// Settings holds the effective task tagging settings of this instance. A nil
// *Settings is off.
type Settings struct {
	base  Config
	store SettingsStore
	log   *slog.Logger
	poll  time.Duration
	audit AuditModel

	cur     atomic.Pointer[applied]
	storeMu sync.Mutex
	stats   *counters

	stopOnce sync.Once
	stopCh   chan struct{}
	done     chan struct{}
}

type applied struct {
	eff Effective
	rt  Runtime
	raw string
}

type counters struct {
	sampled, classified, dropped, failed atomic.Int64
}

// NewSettings returns the settings of base, read from store (nil: the
// deployment configuration only). Call Start to read the store.
func NewSettings(base Config, store SettingsStore, log *slog.Logger) *Settings {
	if log == nil {
		log = slog.Default()
	}
	if base.TitleHeaders == nil {
		base.TitleHeaders = []string{}
	}
	if base.RefererHeaders == nil {
		base.RefererHeaders = []string{}
	}
	s := &Settings{base: base, store: store, log: log, poll: PollInterval, stats: &counters{},
		stopCh: make(chan struct{}), done: make(chan struct{})}
	s.cur.Store(&applied{eff: effectiveOf(base, Runtime{})})
	return s
}

// SetPollInterval changes the poll interval (tests); before Start.
func (s *Settings) SetPollInterval(d time.Duration) { s.poll = d }

// SetAuditModel makes an empty classifier model fall back to the usage
// audit's; before Start.
func (s *Settings) SetAuditModel(f AuditModel) { s.audit = f }

// Current is what applies now. Zero (off) on nil.
func (s *Settings) Current() Effective {
	if s == nil {
		return Effective{}
	}
	return s.cur.Load().eff
}

// Start reads the runtime settings and keeps polling them.
func (s *Settings) Start(ctx context.Context) {
	if s.store == nil || s.poll <= 0 {
		close(s.done)
		return
	}
	lctx, cancel := context.WithTimeout(ctx, loadTimeout)
	if err := s.reload(lctx); err != nil {
		s.log.Warn("gatex: task tagging runtime settings unavailable at startup; the deployment configuration applies", "error", err)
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
					s.log.Warn("gatex: task tagging runtime settings reload failed; keeping the current ones", "error", err)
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

// reload reads the row and applies it. A read failure or an invalid value
// keeps the current settings.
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
	rt := Runtime{}
	if raw != "" {
		if err := json.Unmarshal([]byte(raw), &rt); err != nil {
			return err
		}
	}
	return s.apply(rt, raw)
}

func (s *Settings) apply(rt Runtime, raw string) error {
	eff := effectiveOf(s.base, rt)
	if err := validateEffective(eff); err != nil {
		return err
	}
	s.cur.Store(&applied{eff: eff, rt: rt, raw: raw})
	return nil
}

// effectiveOf lays rt over the deployment configuration. The classifier's
// address stays the deployment's while the deployment holds its key.
func effectiveOf(base Config, rt Runtime) Effective {
	e := Effective{Enabled: base.Enabled, TitleHeaders: base.TitleHeaders, RefererHeaders: base.RefererHeaders,
		Sample: base.Sample, LLM: base.LLM}
	if rt.Enabled != nil {
		e.Enabled = *rt.Enabled
	}
	if rt.TitleHeaders != nil {
		e.TitleHeaders = NormalizeHeaders(*rt.TitleHeaders)
	}
	if rt.RefererHeaders != nil {
		e.RefererHeaders = NormalizeHeaders(*rt.RefererHeaders)
	}
	setF(&e.Sample.Rate, rt.SampleRate)
	setI(&e.Sample.MaxPerMinute, rt.SampleMaxPerMinute)
	setI(&e.Sample.TurnChars, rt.SampleTurnChars)
	setI(&e.Sample.TotalChars, rt.SampleTotalChars)
	setI(&e.Sample.MinSamples, rt.SampleMinSamples)
	if rt.LLMBaseURL != nil && base.LLM.APIKey == "" {
		e.LLM.BaseURL = strings.TrimRight(strings.TrimSpace(*rt.LLMBaseURL), "/")
	}
	if rt.LLMModel != nil {
		e.LLM.Model = strings.TrimSpace(*rt.LLMModel)
	}
	if rt.LLMTimeoutSeconds != nil {
		e.LLM.Timeout = time.Duration(*rt.LLMTimeoutSeconds) * time.Second
	}
	return e
}

func setF(dst *float64, v *float64) {
	if v != nil {
		*dst = *v
	}
}

func setI(dst *int, v *int) {
	if v != nil {
		*dst = *v
	}
}

// validateEffective checks what a runtime setting would make apply, naming
// the runtime field at fault.
func validateEffective(e Effective) error {
	if err := validateHeaders(KeyTitleHeaders, e.TitleHeaders); err != nil {
		return &InvalidError{Field: "title_headers", Message: err.Error()}
	}
	if err := validateHeaders(KeyRefererHeaders, e.RefererHeaders); err != nil {
		return &InvalidError{Field: "referer_headers", Message: err.Error()}
	}
	if err := e.Sample.validate(); err != nil {
		return &InvalidError{Field: fieldOfKey(err.Error()), Message: err.Error()}
	}
	if err := e.LLM.validate(); err != nil {
		return &InvalidError{Field: fieldOfKey(err.Error()), Message: err.Error()}
	}
	return nil
}

// fieldOfKey maps a configuration key named in a message to its runtime field.
func fieldOfKey(msg string) string {
	for key, field := range map[string]string{
		KeySampleRate: "sample_rate", KeySampleMaxPerMinute: "sample_max_per_minute", KeySampleTurnChars: "sample_turn_chars",
		KeySampleTotalChars: "sample_total_chars", KeySampleMinSamples: "sample_min_samples", KeyLLMBaseURL: "llm_base_url",
		KeyLLMModel: "llm_model", KeyLLMTimeout: "llm_timeout_seconds",
	} {
		if strings.HasPrefix(msg, key) {
			return field
		}
	}
	return "settings"
}

// Model is the classifier model that applies now: the settings', else the
// usage audit's. ok false when neither names one.
func (s *Settings) Model(ctx context.Context) (LLMConfig, string, bool) {
	e := s.Current()
	if e.LLM.BaseURL != "" && e.LLM.Model != "" {
		src := SourceDeployment
		if rt := s.cur.Load().rt; (rt.LLMModel != nil || rt.LLMBaseURL != nil) && s.base.LLM.APIKey == "" {
			src = SourceRuntime
		}
		return e.LLM, src, true
	}
	if s.audit != nil {
		if m, ok := s.audit(ctx); ok && m.BaseURL != "" && m.Model != "" {
			m.Timeout = e.LLM.Timeout
			return m, SourceUsageAudit, true
		}
	}
	return LLMConfig{}, "", false
}

// View answers the settings that apply on this instance.
func (s *Settings) View(ctx context.Context) View {
	a := s.cur.Load()
	e, rt, b := a.eff, a.rt, s.base
	src := func(runtimeSet bool, key string) string {
		switch {
		case runtimeSet:
			return SourceRuntime
		case b.set[key]:
			return SourceDeployment
		}
		return SourceDefault
	}
	locked := b.LLM.APIKey != ""
	items := map[string]Item{
		"enabled":               {Value: e.Enabled, Source: src(rt.Enabled != nil, KeyEnabled), Deployment: b.Enabled, Editable: true},
		"title_headers":         {Value: e.TitleHeaders, Source: src(rt.TitleHeaders != nil, KeyTitleHeaders), Deployment: b.TitleHeaders, Editable: true},
		"referer_headers":       {Value: e.RefererHeaders, Source: src(rt.RefererHeaders != nil, KeyRefererHeaders), Deployment: b.RefererHeaders, Editable: true},
		"sample_rate":           {Value: e.Sample.Rate, Source: src(rt.SampleRate != nil, KeySampleRate), Deployment: b.Sample.Rate, Editable: true},
		"sample_max_per_minute": {Value: e.Sample.MaxPerMinute, Source: src(rt.SampleMaxPerMinute != nil, KeySampleMaxPerMinute), Deployment: b.Sample.MaxPerMinute, Editable: true},
		"sample_turn_chars":     {Value: e.Sample.TurnChars, Source: src(rt.SampleTurnChars != nil, KeySampleTurnChars), Deployment: b.Sample.TurnChars, Editable: true},
		"sample_total_chars":    {Value: e.Sample.TotalChars, Source: src(rt.SampleTotalChars != nil, KeySampleTotalChars), Deployment: b.Sample.TotalChars, Editable: true},
		"sample_min_samples":    {Value: e.Sample.MinSamples, Source: src(rt.SampleMinSamples != nil, KeySampleMinSamples), Deployment: b.Sample.MinSamples, Editable: true},
		"llm_base_url":          {Value: e.LLM.BaseURL, Source: src(rt.LLMBaseURL != nil && !locked, KeyLLMBaseURL), Deployment: b.LLM.BaseURL, Editable: !locked},
		"llm_model":             {Value: e.LLM.Model, Source: src(rt.LLMModel != nil, KeyLLMModel), Deployment: b.LLM.Model, Editable: true},
		"llm_timeout_seconds":   {Value: int(e.LLM.Timeout / time.Second), Source: src(rt.LLMTimeoutSeconds != nil, KeyLLMTimeout), Deployment: int(b.LLM.Timeout / time.Second), Editable: true},
	}
	_, llmSrc, _ := s.Model(ctx)
	return View{Items: items, LLMAPIKeySet: locked, LLMSource: llmSrc, BaseURLLocked: locked, RulesVersion: Version,
		Status: Status{Sampled: s.stats.sampled.Load(), Classified: s.stats.classified.Load(), Dropped: s.stats.dropped.Load(), Failed: s.stats.failed.Load()}}
}

// ErrNoStore: the settings cannot be saved (no database).
var ErrNoStore = errors.New("tasktag: runtime settings are not available")

// Update saves rt (every field left nil keeps the deployment value) and
// applies it on this instance at once; the others follow within PollInterval.
func (s *Settings) Update(ctx context.Context, rt Runtime) (View, error) {
	if s.store == nil {
		return View{}, ErrNoStore
	}
	if rt.LLMBaseURL != nil && s.base.LLM.APIKey != "" {
		return View{}, &InvalidError{Field: "llm_base_url", Message: "the deployment configuration holds the key of the classifier; its address cannot be changed here"}
	}
	if err := validateEffective(effectiveOf(s.base, rt)); err != nil {
		return View{}, err
	}
	raw, err := json.Marshal(rt)
	if err != nil {
		return View{}, err
	}
	s.storeMu.Lock()
	defer s.storeMu.Unlock()
	if err := s.store.Set(ctx, string(raw)); err != nil {
		return View{}, err
	}
	if err := s.apply(rt, string(raw)); err != nil {
		return View{}, err
	}
	return s.View(ctx), nil
}

// Reset removes the runtime settings: the deployment configuration applies.
func (s *Settings) Reset(ctx context.Context) (View, error) {
	if s.store == nil {
		return View{}, ErrNoStore
	}
	s.storeMu.Lock()
	defer s.storeMu.Unlock()
	if err := s.store.Delete(ctx); err != nil {
		return View{}, err
	}
	if err := s.apply(Runtime{}, ""); err != nil {
		return View{}, err
	}
	return s.View(ctx), nil
}

// SQLStore keeps the runtime settings in upstream's settings table under
// SettingKey; every instance reads the same row.
type SQLStore struct{ db *sql.DB }

// NewSQLStore is the PostgreSQL SettingsStore.
func NewSQLStore(db *sql.DB) *SQLStore { return &SQLStore{db: db} }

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

func (s *SQLStore) Set(ctx context.Context, value string) error {
	_, err := s.db.ExecContext(ctx, `INSERT INTO settings (key, value, updated_at) VALUES ($1, $2, NOW())
ON CONFLICT (key) DO UPDATE SET value = EXCLUDED.value, updated_at = NOW()`, SettingKey, value)
	return err
}

func (s *SQLStore) Delete(ctx context.Context) error {
	_, err := s.db.ExecContext(ctx, `DELETE FROM settings WHERE key = $1`, SettingKey)
	return err
}
