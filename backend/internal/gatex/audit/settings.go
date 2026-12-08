package audit

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"net/url"
	"strings"
)

// SettingKey is the row of upstream's settings table that holds the audit
// settings (JSON of Settings). Absent, the defaults apply.
const SettingKey = "gatex_usage_audit"

// Settings are what the platform administrator sets on the 用量审计 page.
// APIKey is write-only: never answered (View).
type Settings struct {
	LLMBaseURL      string `json:"llm_base_url"`
	LLMModel        string `json:"llm_model"`
	LLMAPIKey       string `json:"llm_api_key,omitempty"`
	Samples         int    `json:"samples"`
	Top             int    `json:"top"`
	MinScore        int    `json:"min_score"`
	Biggest         int    `json:"biggest"`
	MaxDocs         int    `json:"max_docs"`
	ScheduleEnabled bool   `json:"schedule_enabled"`
	// ScheduleHour is the hour (Beijing time) the daily run of the day before
	// is queued.
	ScheduleHour int `json:"schedule_hour"`
	// KeepDays: a finished run whose window ended longer ago is deleted with
	// its sources; KeepRequestDays (at most KeepDays): its request ids are
	// (the call list's audit verdict filter no longer finds its calls).
	KeepDays        int `json:"keep_days"`
	KeepRequestDays int `json:"keep_request_days"`
}

// DefaultSettings: 5 samples of the top 20 sources scoring 30 or more and of
// the 5 biggest, at most 200 000 requests a run, no schedule (03:00 when on);
// runs kept a year, their request ids 90 days.
func DefaultSettings() Settings {
	return Settings{Samples: 5, Top: 20, MinScore: 30, Biggest: 5, MaxDocs: 200000, ScheduleHour: 3, KeepDays: 365, KeepRequestDays: 90}
}

// Limits of the settings.
const (
	MaxSamples  = 10
	MaxTop      = 50
	MaxBiggest  = 20
	MinMaxDocs  = 1000
	MaxMaxDocs  = 1000000
	MaxKeepDays = 3650
	maxURLLen   = 2048
	maxModelLen = 200
	maxKeyLen   = 4096
)

// View is the settings as answered: the key replaced by whether one is set.
type View struct {
	LLMBaseURL      string `json:"llm_base_url"`
	LLMModel        string `json:"llm_model"`
	LLMAPIKeySet    bool   `json:"llm_api_key_set"`
	Samples         int    `json:"samples"`
	Top             int    `json:"top"`
	MinScore        int    `json:"min_score"`
	Biggest         int    `json:"biggest"`
	MaxDocs         int    `json:"max_docs"`
	ScheduleEnabled bool   `json:"schedule_enabled"`
	ScheduleHour    int    `json:"schedule_hour"`
	KeepDays        int    `json:"keep_days"`
	KeepRequestDays int    `json:"keep_request_days"`
	// Reviewable: a model is set (base URL and model name), so runs ask it.
	Reviewable bool `json:"reviewable"`
}

func (s Settings) View() View {
	return View{LLMBaseURL: s.LLMBaseURL, LLMModel: s.LLMModel, LLMAPIKeySet: s.LLMAPIKey != "", Samples: s.Samples, Top: s.Top,
		MinScore: s.MinScore, Biggest: s.Biggest, MaxDocs: s.MaxDocs, ScheduleEnabled: s.ScheduleEnabled, ScheduleHour: s.ScheduleHour,
		KeepDays: s.KeepDays, KeepRequestDays: s.KeepRequestDays, Reviewable: s.Reviewable()}
}

// Reviewable: a model is set.
func (s Settings) Reviewable() bool { return s.LLMBaseURL != "" && s.LLMModel != "" }

// LLM is the model of the settings.
func (s Settings) LLM() LLM {
	return LLM{BaseURL: s.LLMBaseURL, Model: s.LLMModel, APIKey: s.LLMAPIKey}
}

// FieldError names the setting a write was refused for.
type FieldError struct{ Field string }

func (e *FieldError) Error() string { return "audit setting " + e.Field + " is invalid" }

// ErrInvalid is what FieldError and every refused input unwrap to.
var ErrInvalid = errors.New("audit: invalid input")

func (e *FieldError) Unwrap() error { return ErrInvalid }

// Update is a write of the settings: every field as given; APIKey nil keeps
// the stored key, a pointer to "" clears it.
type Update struct {
	Settings
	APIKey *string
}

// normalize trims and checks the settings (the key aside).
func (s *Settings) normalize() error {
	s.LLMBaseURL = strings.TrimRight(strings.TrimSpace(s.LLMBaseURL), "/")
	s.LLMModel = strings.TrimSpace(s.LLMModel)
	if s.LLMBaseURL != "" {
		u, err := url.Parse(s.LLMBaseURL)
		if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" || len(s.LLMBaseURL) > maxURLLen {
			return &FieldError{Field: "llm_base_url"}
		}
	}
	switch {
	case len(s.LLMModel) > maxModelLen || strings.ContainsAny(s.LLMModel, "\r\n"):
		return &FieldError{Field: "llm_model"}
	case s.Samples < 1 || s.Samples > MaxSamples:
		return &FieldError{Field: "samples"}
	case s.Top < 1 || s.Top > MaxTop:
		return &FieldError{Field: "top"}
	case s.MinScore < 0 || s.MinScore > 100:
		return &FieldError{Field: "min_score"}
	case s.Biggest < 0 || s.Biggest > MaxBiggest:
		return &FieldError{Field: "biggest"}
	case s.MaxDocs < MinMaxDocs || s.MaxDocs > MaxMaxDocs:
		return &FieldError{Field: "max_docs"}
	case s.ScheduleHour < 0 || s.ScheduleHour > 23:
		return &FieldError{Field: "schedule_hour"}
	case s.KeepDays < 1 || s.KeepDays > MaxKeepDays:
		return &FieldError{Field: "keep_days"}
	case s.KeepRequestDays < 1 || s.KeepRequestDays > s.KeepDays:
		return &FieldError{Field: "keep_request_days"}
	}
	return nil
}

// sameOrigin: two model addresses name the same scheme and host. A stored key
// goes only to the origin it was saved for: an address moved to another host
// does not take the key along unless it is typed again.
func sameOrigin(a, b string) bool {
	ua, errA := url.Parse(a)
	ub, errB := url.Parse(b)
	return errA == nil && errB == nil && ua.Host != "" &&
		strings.EqualFold(ua.Scheme, ub.Scheme) && strings.EqualFold(ua.Host, ub.Host)
}

// SettingsStore keeps the settings in upstream's settings table.
type SettingsStore struct{ db *sql.DB }

func NewSettingsStore(db *sql.DB) *SettingsStore { return &SettingsStore{db: db} }

// Get returns the stored settings over the defaults.
func (st *SettingsStore) Get(ctx context.Context) (Settings, error) {
	s := DefaultSettings()
	var raw string
	err := st.db.QueryRowContext(ctx, `SELECT value FROM settings WHERE key = $1`, SettingKey).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		return s, nil
	}
	if err != nil {
		return s, err
	}
	if json.Unmarshal([]byte(raw), &s) != nil {
		// A row another hand broke reads as the defaults (the key kept if it parses).
		return DefaultSettings(), nil
	}
	if s.normalize() != nil {
		key := s.LLMAPIKey
		s = DefaultSettings()
		s.LLMAPIKey = key
	}
	return s, nil
}

// Set writes the settings (normalized first) and returns them. The key is
// the one given ("" clears it), else the stored one while the address keeps
// its origin (sameOrigin).
func (st *SettingsStore) Set(ctx context.Context, u Update) (Settings, error) {
	s := u.Settings
	old, err := st.Get(ctx)
	if err != nil {
		return Settings{}, err
	}
	// A writer that does not know the retention (0) keeps the stored one.
	if s.KeepDays == 0 {
		s.KeepDays = old.KeepDays
	}
	if s.KeepRequestDays == 0 {
		s.KeepRequestDays = min(old.KeepRequestDays, s.KeepDays)
	}
	if err := s.normalize(); err != nil {
		return Settings{}, err
	}
	s.LLMAPIKey = "" // the key comes from u.APIKey or the stored one only
	if sameOrigin(old.LLMBaseURL, s.LLMBaseURL) {
		s.LLMAPIKey = old.LLMAPIKey
	}
	if u.APIKey != nil {
		k := strings.TrimSpace(*u.APIKey)
		if len(k) > maxKeyLen || strings.ContainsAny(k, "\r\n") {
			return Settings{}, &FieldError{Field: "llm_api_key"}
		}
		s.LLMAPIKey = k
	}
	raw, err := json.Marshal(s)
	if err != nil {
		return Settings{}, err
	}
	if _, err := st.db.ExecContext(ctx, `INSERT INTO settings (key, value, updated_at) VALUES ($1, $2, NOW())
ON CONFLICT (key) DO UPDATE SET value = EXCLUDED.value, updated_at = NOW()`, SettingKey, string(raw)); err != nil {
		return Settings{}, err
	}
	return s, nil
}
