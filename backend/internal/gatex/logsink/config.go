// Package logsink exports GateX's request log (package reqlog, the
// gatex-body-log-* indices) to hourly JSONL files in the site's Higress/MSE
// access-log shape: one line per request,
//
//	{"_index":"ai_model_log_YYYYMM","_id":"<uuid>","_score":1,"_source":{...}}
//
// where _source is exactly what the log mirror (package logmirror) would have
// written to the site's ai_model_log_YYYYMM index.
//
// It runs as its own process (cmd/gatex-logsink), one instance, on the node
// whose directory receives the files. It never touches the gateway: it reads
// Elasticsearch, and PostgreSQL for the API keys and group names the request
// log does not store.
//
// Files: a request belongs to the hour (in Timezone) its completion time
// (@timestamp) falls in; the file of the hour [H, H+1h) is named
// Prefix + (H + HourOffset) as yyyyMMddHH + ".jsonl" (the site names a file
// after the end of its hour). A file is written as name + ".tmp" and renamed
// once every request of its hour has been exported, so a reader never sees a
// partial file under the final name.
//
// Progress: requests are read in (@timestamp, client_request_id) order, only
// those completed at least SafetyWindow ago (the gateway writes a document
// after the request completed, batched); the position is saved in StateFile
// after every page, so a restart or an outage of the node resumes where it
// stopped, as long as the request log still holds the documents.
package logsink

import (
	"errors"
	"fmt"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/spf13/viper"

	"github.com/Wei-Shaw/sub2api/internal/gatex/reqlog"
)

// Config keys (env GATEX_LOGSINK_*). The Elasticsearch connection is the
// gateway's (gatex.request_log.es.*, GATEX_REQUEST_LOG_ES_*), the database the
// gateway's (DATABASE_*): in Kubernetes the same ConfigMap and Secret.
const (
	keyPrefix = "gatex.logsink."

	KeyOutputDir         = keyPrefix + "output_dir"
	KeyFilePrefix        = keyPrefix + "file_prefix"
	KeyTimezone          = keyPrefix + "timezone"
	KeyHourOffset        = keyPrefix + "hour_offset"
	KeySafetyWindow      = keyPrefix + "safety_window"
	KeyPollInterval      = keyPrefix + "poll_interval"
	KeyPageSize          = keyPrefix + "page_size"
	KeyMaxDocsPerSecond  = keyPrefix + "max_docs_per_second"
	KeyStateFile         = keyPrefix + "state_file"
	KeyStartFrom         = keyPrefix + "start_from"
	KeySkipStatus        = keyPrefix + "skip_status"
	KeyIndexPrefix       = keyPrefix + "index_prefix"
	KeyRouteNameTemplate = keyPrefix + "route_name_template"
	KeyRawCredentials    = keyPrefix + "raw_credentials"
	KeyWrap              = keyPrefix + "wrap"
	KeyListen            = keyPrefix + "listen"
)

// Defaults.
const (
	DefaultFilePrefix        = "AGENT_INFER_"
	DefaultTimezone          = "Asia/Shanghai"
	DefaultHourOffset        = time.Hour
	DefaultSafetyWindow      = 2 * time.Minute
	DefaultPollInterval      = 15 * time.Second
	DefaultPageSize          = 20
	DefaultMaxDocsPerSecond  = 200
	DefaultIndexPrefix       = "ai_model_log_"
	DefaultRouteNameTemplate = "{group}"
	DefaultListen            = ":8091"
	// StartFromHour starts, without a saved position, at the beginning of the
	// current hour, so the first file is whole.
	StartFromHour = "hour"
	// StartFromNow starts at the current time.
	StartFromNow = "now"

	stateFileName = ".gatex-logsink-state.json"
	fileSuffix    = ".jsonl"
	tempSuffix    = ".tmp"
	maxPageSize   = 1000
)

// DBConfig is the gateway's PostgreSQL connection (DATABASE_*).
type DBConfig struct {
	Host     string
	Port     int
	User     string
	Password string
	DBName   string
	SSLMode  string
}

// DSN is a libpq connection string; it holds the password: never log it.
func (d DBConfig) DSN() string {
	parts := []string{
		"host=" + quoteDSN(d.Host),
		"port=" + strconv.Itoa(d.Port),
		"user=" + quoteDSN(d.User),
		"dbname=" + quoteDSN(d.DBName),
		"sslmode=" + quoteDSN(d.SSLMode),
	}
	if d.Password != "" {
		parts = append(parts, "password="+quoteDSN(d.Password))
	}
	return strings.Join(parts, " ")
}

func quoteDSN(v string) string {
	if v != "" && !strings.ContainsAny(v, ` '\`) {
		return v
	}
	return "'" + strings.NewReplacer(`\`, `\\`, `'`, `\'`).Replace(v) + "'"
}

// Config is the export configuration. It holds credentials: never log it.
type Config struct {
	ES reqlog.Config
	DB DBConfig

	OutputDir  string
	FilePrefix string
	Location   *time.Location
	// HourOffset is added to the hour of the data to name its file (the site
	// names a file after the end of its hour: +1h).
	HourOffset   time.Duration
	SafetyWindow time.Duration
	PollInterval time.Duration
	PageSize     int
	// MaxDocsPerSecond bounds the export while it catches up (0: unbounded).
	MaxDocsPerSecond int
	StateFile        string
	// StartFrom is where an export without a saved position starts:
	// StartFromHour, StartFromNow or an RFC 3339 time.
	StartFrom string
	// SkipStatus are the answer statuses not exported.
	SkipStatus        []int
	IndexPrefix       string
	RouteNameTemplate string
	// RawCredentials writes the API key in clear, like the site's files.
	RawCredentials bool
	// Wrap writes the search-hit wrapper (_index, _id, _score, _source), like
	// the site's files; false writes the _source alone.
	Wrap bool
	// Listen is the address of /healthz ("" or "off": none).
	Listen string
}

// LoadConfig reads the configuration from v (AutomaticEnv with "." -> "_").
func LoadConfig(v *viper.Viper) (Config, error) {
	c := Config{
		ES: reqlog.LoadConfig(v),
		DB: DBConfig{
			Host:     strings.TrimSpace(v.GetString("database.host")),
			Port:     v.GetInt("database.port"),
			User:     v.GetString("database.user"),
			Password: v.GetString("database.password"),
			DBName:   strings.TrimSpace(v.GetString("database.dbname")),
			SSLMode:  strings.TrimSpace(v.GetString("database.sslmode")),
		},
		OutputDir:         strings.TrimSpace(v.GetString(KeyOutputDir)),
		FilePrefix:        DefaultFilePrefix,
		HourOffset:        DefaultHourOffset,
		SafetyWindow:      DefaultSafetyWindow,
		PollInterval:      DefaultPollInterval,
		PageSize:          DefaultPageSize,
		MaxDocsPerSecond:  DefaultMaxDocsPerSecond,
		StartFrom:         StartFromHour,
		SkipStatus:        []int{401, 404},
		IndexPrefix:       DefaultIndexPrefix,
		RouteNameTemplate: DefaultRouteNameTemplate,
		RawCredentials:    true,
		Wrap:              true,
		Listen:            DefaultListen,
	}
	if c.DB.Port == 0 {
		c.DB.Port = 5432
	}
	if c.DB.SSLMode == "" {
		c.DB.SSLMode = "disable"
	}
	set := func(key string) (string, bool) {
		if !v.IsSet(key) {
			return "", false
		}
		s := strings.TrimSpace(v.GetString(key))
		return s, s != ""
	}
	var err error
	if s, ok := set(KeyFilePrefix); ok {
		c.FilePrefix = s
	}
	tz := DefaultTimezone
	if s, ok := set(KeyTimezone); ok {
		tz = s
	}
	if c.Location, err = time.LoadLocation(tz); err != nil {
		return c, fmt.Errorf("%s: unknown time zone %q", KeyTimezone, tz)
	}
	durations := []struct {
		key string
		dst *time.Duration
	}{
		{KeyHourOffset, &c.HourOffset},
		{KeySafetyWindow, &c.SafetyWindow},
		{KeyPollInterval, &c.PollInterval},
	}
	for _, d := range durations {
		if s, ok := set(d.key); ok {
			if *d.dst, err = time.ParseDuration(s); err != nil {
				return c, fmt.Errorf("%s: %q is not a duration (e.g. 1h, 2m)", d.key, s)
			}
		}
	}
	ints := []struct {
		key string
		dst *int
	}{
		{KeyPageSize, &c.PageSize},
		{KeyMaxDocsPerSecond, &c.MaxDocsPerSecond},
	}
	for _, i := range ints {
		if s, ok := set(i.key); ok {
			if *i.dst, err = strconv.Atoi(s); err != nil {
				return c, fmt.Errorf("%s: %q is not a whole number", i.key, s)
			}
		}
	}
	if s, ok := set(KeyStateFile); ok {
		c.StateFile = s
	}
	if s, ok := set(KeyStartFrom); ok {
		c.StartFrom = s
	}
	if v.IsSet(KeySkipStatus) {
		c.SkipStatus = nil
		for _, f := range strings.FieldsFunc(v.GetString(KeySkipStatus), func(r rune) bool { return r == ',' || r == ' ' }) {
			n, err := strconv.Atoi(f)
			if err != nil || n < 100 || n > 999 {
				return c, fmt.Errorf("%s: %q is not an HTTP status", KeySkipStatus, f)
			}
			c.SkipStatus = append(c.SkipStatus, n)
		}
	}
	if s, ok := set(KeyIndexPrefix); ok {
		c.IndexPrefix = s
	}
	if s, ok := set(KeyRouteNameTemplate); ok {
		c.RouteNameTemplate = s
	}
	if v.IsSet(KeyRawCredentials) {
		c.RawCredentials = v.GetBool(KeyRawCredentials)
	}
	if v.IsSet(KeyWrap) {
		c.Wrap = v.GetBool(KeyWrap)
	}
	if v.IsSet(KeyListen) {
		c.Listen = strings.TrimSpace(v.GetString(KeyListen))
	}
	return c, c.validate()
}

func (c *Config) validate() error {
	if err := c.ES.ValidateForRead(); err != nil {
		return fmt.Errorf("request log (GATEX_REQUEST_LOG_ES_*): %w", err)
	}
	if c.DB.Host == "" || c.DB.User == "" || c.DB.DBName == "" {
		return errors.New("database: DATABASE_HOST, DATABASE_USER and DATABASE_DBNAME are required")
	}
	if c.OutputDir == "" {
		return fmt.Errorf("%s is required", KeyOutputDir)
	}
	if !filepath.IsAbs(c.OutputDir) {
		return fmt.Errorf("%s must be an absolute path", KeyOutputDir)
	}
	if c.StateFile == "" {
		c.StateFile = filepath.Join(c.OutputDir, stateFileName)
	}
	if strings.ContainsAny(c.FilePrefix, `/\`) {
		return fmt.Errorf("%s must not contain a path separator", KeyFilePrefix)
	}
	if c.HourOffset%time.Hour != 0 || c.HourOffset < -24*time.Hour || c.HourOffset > 24*time.Hour {
		return fmt.Errorf("%s must be whole hours between -24h and 24h", KeyHourOffset)
	}
	if c.SafetyWindow < 0 {
		return fmt.Errorf("%s must not be negative", KeySafetyWindow)
	}
	if c.PollInterval < time.Second {
		c.PollInterval = time.Second
	}
	if c.PageSize <= 0 {
		c.PageSize = DefaultPageSize
	}
	c.PageSize = min(c.PageSize, maxPageSize)
	if c.MaxDocsPerSecond < 0 {
		c.MaxDocsPerSecond = 0
	}
	switch c.StartFrom {
	case StartFromHour, StartFromNow:
	default:
		if _, err := time.Parse(time.RFC3339, c.StartFrom); err != nil {
			return fmt.Errorf("%s must be %q, %q or an RFC 3339 time", KeyStartFrom, StartFromHour, StartFromNow)
		}
	}
	if c.Listen == "off" {
		c.Listen = ""
	}
	return nil
}
