package logmirror

import (
	"fmt"
	"net/url"
	"strings"
	"time"
)

// SettingKey is the row of upstream's settings table that holds the runtime
// settings the platform administrator saved (JSON of Runtime). Absent, the
// deployment configuration applies.
const SettingKey = "gatex_log_mirror"

// Sources of the effective settings (View.Source).
const (
	SourceRuntime    = "runtime_setting"
	SourceDeployment = "deployment_config"
)

// Limits of the runtime settings.
const (
	MaxURLs             = 10
	maxRouteTemplateLen = 128
	maxIndexPrefixLen   = 200
	maxURLLen           = 2048
)

// DefaultTimezone is the timezone of the monthly index when none is set; the
// site gateway writes in Beijing time.
const DefaultTimezone = "Asia/Shanghai"

// Runtime is what the admin console may change. Credentials, raw_credentials
// and TLS settings exist only in the deployment configuration.
type Runtime struct {
	Enabled           bool     `json:"enabled"`
	URLs              []string `json:"urls"`
	IndexPrefix       string   `json:"index_prefix"`
	Timezone          string   `json:"timezone"`
	RouteNameTemplate string   `json:"route_name_template"`
}

// DeploymentInfo shows the deployment-only settings without any credential.
type DeploymentInfo struct {
	RawCredentials     bool   `json:"raw_credentials"`
	AuthMode           string `json:"auth_mode"` // none | basic | api_key
	InsecureSkipVerify bool   `json:"insecure_skip_verify"`
	// URLsLocked: the deployment configuration carries credentials, so the
	// console may only use the deployment URLs (the credentials never go to a
	// host the operator did not configure).
	URLsLocked bool `json:"urls_locked"`
}

// Status is the state of the output on the instance that answers the request.
// Every instance applies the saved settings on its own (within PollInterval),
// so another instance may briefly differ; the counters are this process's.
type Status struct {
	Active   bool     `json:"active"`
	URLs     []string `json:"urls"`
	Dropped  int64    `json:"dropped"`
	Failures int64    `json:"failures"`
}

// View is the answer of the admin endpoints.
type View struct {
	Source string `json:"source"`
	Runtime
	Deployment DeploymentInfo `json:"deployment"`
	Status     Status         `json:"status"`
}

// TestResult is the connectivity check of one URL. Error is a short category
// (invalid_url, timeout, unreachable, http_<status>, invalid_response), never
// the answer of the server.
type TestResult struct {
	URL     string `json:"url"`
	OK      bool   `json:"ok"`
	Version string `json:"version"`
	Error   string `json:"error"`
}

// InvalidError is a refused runtime setting or test request. Message is safe
// to show to the administrator.
type InvalidError struct {
	Code    string
	Message string
}

func (e *InvalidError) Error() string { return "logmirror: " + e.Message }

func invalid(code, msg string) error { return &InvalidError{Code: code, Message: msg} }

// NormalizeRuntime trims blanks and the trailing slashes of the URLs, so that
// comparison and storage agree.
func NormalizeRuntime(r Runtime) Runtime {
	r.URLs = NormalizeURLs(r.URLs)
	r.IndexPrefix = strings.TrimSpace(r.IndexPrefix)
	r.Timezone = strings.TrimSpace(r.Timezone)
	r.RouteNameTemplate = strings.TrimSpace(r.RouteNameTemplate)
	return r
}

// NormalizeURLs trims every URL, drops empty ones and trailing slashes. The
// result is never nil.
func NormalizeURLs(urls []string) []string {
	out := make([]string, 0, len(urls))
	for _, raw := range urls {
		if trimmed := strings.TrimRight(strings.TrimSpace(raw), "/"); trimmed != "" {
			out = append(out, trimmed)
		}
	}
	return out
}

// ValidateRuntime checks a normalized runtime setting.
func ValidateRuntime(r Runtime) error {
	if r.Enabled && len(r.URLs) == 0 {
		return invalid("URLS_REQUIRED", "urls is required when enabled")
	}
	if len(r.URLs) > MaxURLs {
		return invalid("TOO_MANY_URLS", fmt.Sprintf("at most %d urls are allowed", MaxURLs))
	}
	for _, raw := range r.URLs {
		if err := ValidateURL(raw); err != nil {
			return err
		}
	}
	if err := validateIndexPrefix(r.IndexPrefix); err != nil {
		return err
	}
	if r.Timezone == "" {
		return invalid("TIMEZONE_REQUIRED", "timezone is required")
	}
	if !validTimezone(r.Timezone) {
		return invalid("TIMEZONE_INVALID", "timezone is not a valid IANA name")
	}
	if len(r.RouteNameTemplate) > maxRouteTemplateLen {
		return invalid("ROUTE_TEMPLATE_TOO_LONG", fmt.Sprintf("route_name_template is longer than %d bytes", maxRouteTemplateLen))
	}
	return nil
}

// validateIndexPrefix accepts a lowercase Elasticsearch index name prefix.
func validateIndexPrefix(p string) error {
	if p == "" {
		return invalid("INDEX_PREFIX_REQUIRED", "index_prefix is required")
	}
	if len(p) > maxIndexPrefixLen || p != strings.ToLower(p) ||
		strings.ContainsAny(p, "\\/*?\"<>| ,#:") || strings.ContainsAny(p[:1], "-_+.") {
		return invalid("INDEX_PREFIX_INVALID", "index_prefix must be a lowercase Elasticsearch index name prefix")
	}
	return nil
}

// validTimezone accepts IANA names; Asia/Shanghai also without tzdata (a fixed
// UTC+8 is used then).
func validTimezone(name string) bool {
	if name == DefaultTimezone {
		return true
	}
	_, err := time.LoadLocation(name)
	return err == nil
}

// ValidateURL accepts http(s)://host[:port][/path] without credentials, query
// or fragment. The message never repeats the URL (it may hold a secret).
func ValidateURL(raw string) error {
	if len(raw) > maxURLLen {
		return invalid("URL_INVALID", "url is too long")
	}
	u, err := url.Parse(raw)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" || u.User != nil ||
		u.RawQuery != "" || u.Fragment != "" || u.Opaque != "" {
		return invalid("URL_INVALID", "each url must be http(s)://host[:port] without credentials, query or fragment")
	}
	return nil
}

// loadLocation returns the zone of the monthly index. The image may lack
// tzdata: the default zone falls back to a fixed UTC+8.
func loadLocation(name string) *time.Location {
	name = strings.TrimSpace(name)
	if name == "" {
		name = DefaultTimezone
	}
	if loc, err := time.LoadLocation(name); err == nil {
		return loc
	}
	if name == DefaultTimezone {
		return time.FixedZone("CST", 8*3600)
	}
	return time.Local
}
