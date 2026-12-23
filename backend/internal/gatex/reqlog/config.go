// Package reqlog captures gateway request and response bodies and writes them
// to Elasticsearch asynchronously. It is off by default. Nothing in it may
// block or fail a gateway request: every overload or Elasticsearch failure ends
// in a counted drop.
//
// The documents follow AIStack's gateway body log (its index is named
// sub2api-gateway-body-log; GateX's is gatex-body-log): the request metadata
// stays in PostgreSQL (usage_logs, ops_error_logs), the
// bodies are here, joined by the client request id.
//
// What is stored
//
//   - One document per authenticated HTTP request on the gateway chains, in the
//     monthly index of index_pattern (default gatex-body-log-{yyyy.mm}, the
//     month of the document's @timestamp in UTC). Earlier versions wrote
//     sub2api-gateway-body-log-{yyyy.mm} by default; a deployment that never set
//     index_pattern still reads and expires those indices (LegacyIndexPatterns)
//     but writes only the new ones. The document id is the
//     bare client request id (usage_logs.request_id without "client:",
//     ops_error_logs.client_request_id). WebSocket upgrades are not captured.
//   - request_body is the body as the gateway forwarded it to the handler, not
//     the bytes on the wire: a Content-Encoding is already decoded
//     (request_body_bytes is the decoded size), a UTF-8 BOM is stripped, and for
//     composite groups the model has already been rewritten to the upstream model.
//   - Bodies are stored verbatim up to max_request_bytes / max_response_bytes;
//     binary and multipart bodies, and every body of the routes in
//     bodyDeniedRoutes, are replaced by their size and body_omitted_reason.
//   - Headers are an allowlist; credentials are never written.
//   - Tokens and cost are not stored here: PostgreSQL is the source of truth.
//   - The response id of the answer (response_id.go) is in the document, and,
//     with the status the client was answered with and whether the client
//     left, in PostgreSQL (response_store.go, gatex_response_ids) for the call
//     lists. That table does not depend on this feature: with it off, the
//     bodiless ResponseTap fills it (response_tap.go).
//
// Retention: the platform administrator sets it on the 系统设置 page (on by
// default, 7 days, like AIStack); every day at 02:00 Beijing time one GateX
// instance deletes the documents older than that (retention.go). With
// es.manage_template=false GateX does not PUT the index template, and the
// operator must provide a mapping that does not index the bodies.
package reqlog

import (
	"errors"
	"fmt"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/spf13/viper"
)

// Config keys (config.yaml gatex.request_log.*, or env GATEX_REQUEST_LOG_*).
// They are read once at startup from the process-wide viper.
const (
	keyPrefix = "gatex.request_log."

	KeyEnabled            = keyPrefix + "enabled"
	KeyESURL              = keyPrefix + "es.url"
	KeyESURLs             = keyPrefix + "es.urls"
	KeyESUsername         = keyPrefix + "es.username"
	KeyESPassword         = keyPrefix + "es.password"
	KeyESAPIKey           = keyPrefix + "es.api_key"
	KeyESTLSSkipVerify    = keyPrefix + "es.tls_skip_verify"
	KeyESCAFile           = keyPrefix + "es.ca_file"
	KeyESProxyURL         = keyPrefix + "es.proxy_url"
	KeyESManageTemplate   = keyPrefix + "es.manage_template"
	KeyESNumberOfReplicas = keyPrefix + "es.number_of_replicas"
	KeyESNumberOfShards   = keyPrefix + "es.number_of_shards"
	KeyIndexPattern       = keyPrefix + "index_pattern"
	// KeyLegacyIndexPrefix is the daily-index prefix of earlier versions. It is
	// no longer read: GateX writes and reads index_pattern only (see warnAtStartup).
	KeyLegacyIndexPrefix   = keyPrefix + "index_prefix"
	KeyQueueSize           = keyPrefix + "queue_size"
	KeyMaxRequestBytes     = keyPrefix + "max_request_bytes"
	KeyMaxResponseBytes    = keyPrefix + "max_response_bytes"
	KeyInflightBudgetBytes = keyPrefix + "inflight_budget_bytes"
	KeyFlushInterval       = keyPrefix + "flush_interval"
	KeyBulkMaxBytes        = keyPrefix + "bulk_max_bytes"
	KeyCaptureErrors       = keyPrefix + "capture_errors"
	KeyTeamAdminRead       = keyPrefix + "team_admin_read"
	// KeyRequestHeaders and KeyRequestHeaderPrefixes are the request headers
	// a document keeps (an allowlist; names containing key, token, secret,
	// auth, cookie, password, credential or session are never kept, whatever
	// is configured). The headers an application declares itself in
	// (gatex.task_tag.attribution.*) are added to it.
	KeyRequestHeaders        = keyPrefix + "request_headers"
	KeyRequestHeaderPrefixes = keyPrefix + "request_header_prefixes"
	// KeyBodyScope is which calls keep their bodies: all (default) or
	// sampled (only the calls of the task sample, gatex.task_tag.sample.rate;
	// the others keep their metadata, body_omitted_reason not_sampled).
	KeyBodyScope = keyPrefix + "body_scope"
)

// Body scopes (KeyBodyScope).
const (
	BodyScopeAll     = "all"
	BodyScopeSampled = "sampled"
)

// ESConfig is the Elasticsearch connection. APIKey wins over basic auth.
type ESConfig struct {
	URL           string
	URLs          []string
	Username      string
	Password      string
	APIKey        string
	TLSSkipVerify bool
	CAFile        string
	// ProxyURL is the only proxy ever used. Empty (the default) dials
	// Elasticsearch directly: HTTP(S)_PROXY from the environment is ignored, so
	// prompts and credentials never travel through an egress proxy by accident.
	ProxyURL string
	// ManageTemplate (default true) lets GateX PUT the index template of
	// index pattern. When false the operator owns the mapping.
	ManageTemplate bool
	// NumberOfReplicas, when set, is written to the index template as
	// index.number_of_replicas. Nil (the default) sends no setting at all, so
	// Elasticsearch's own default (1) applies. A single-node cluster needs 0, or
	// its indices stay yellow. Ignored when ManageTemplate is false. It applies to
	// indices created after the template is written (from the next month's index).
	NumberOfReplicas *int
	// NumberOfShards, when set, is written to the index template as
	// index.number_of_shards (primary shards). Nil (the default) sends no
	// setting, so Elasticsearch's own default (1) applies. A busy log fills one
	// primary shard per month far past the size Elasticsearch handles well;
	// spread it over more. Same scope as NumberOfReplicas: new indices only.
	NumberOfShards *int
}

func (e ESConfig) endpoints() []string {
	if len(e.URLs) > 0 {
		return e.URLs
	}
	if e.URL != "" {
		return []string{e.URL}
	}
	return nil
}

// Config is the request-log configuration. It holds credentials: never log it.
type Config struct {
	Enabled bool
	ES      ESConfig
	// IndexPattern names the index, AIStack's convention: a lowercase prefix
	// ending in "-" and the placeholder {yyyy.mm}, the month of the document's
	// @timestamp (UTC). Default gatex-body-log-{yyyy.mm}.
	IndexPattern string
	// LegacyIndexPatterns are patterns of earlier versions: their indices are
	// read (the detail of an older call) and expired by the retention round,
	// never written. By default the earlier default pattern, so a deployment
	// that never set index_pattern keeps its old documents readable and
	// cleaned after the rename; an explicit index_pattern leaves none (the
	// operator owns the naming). Same rule as index_pattern.
	LegacyIndexPatterns []string
	QueueSize           int
	MaxRequestBytes     int
	MaxResponseBytes    int
	InflightBudgetBytes int64
	FlushInterval       time.Duration
	BulkMaxBytes        int
	CaptureErrors       bool
	// TeamAdminRead (default true) lets a team admin read the stored bodies of
	// the members in its scope. Off, only the owner of a request and the
	// platform admin can. It is enforced by the read endpoint, not here.
	TeamAdminRead bool
	// ReadTimeout bounds one document read (default 5s). It is not read from
	// configuration; tests shorten it.
	ReadTimeout time.Duration
	// RequestHeaders and RequestHeaderPrefixes: the request headers kept
	// (lower case). The sensitive names are dropped whatever they say.
	RequestHeaders        []string
	RequestHeaderPrefixes []string
	// BodyScope: BodyScopeAll or BodyScopeSampled.
	BodyScope string
	// legacyPrefix: index_prefix is set (it is ignored; a warning says so).
	legacyPrefix bool
}

// DefaultIndexPattern is the default body-log index pattern.
const DefaultIndexPattern = "gatex-body-log-{yyyy.mm}"

// PreviousDefaultIndexPattern is the default of earlier versions (AIStack's
// own body-log pattern): read and expired, no longer written (LegacyIndexPatterns).
const PreviousDefaultIndexPattern = "sub2api-gateway-body-log-{yyyy.mm}"

// monthPlaceholder is the one placeholder of an index pattern.
const monthPlaceholder = "{yyyy.mm}"

// DefaultBodyCapBytes is the default per-body cap: AIStack's
// gateway.body_log.max_entry_mb (20). Agent sessions send request bodies of
// several hundred KB (160K-token prompts); 20 MB keeps them whole.
const DefaultBodyCapBytes = 20 << 20

// DefaultConfig is the configuration with nothing set: the feature is off.
func DefaultConfig() Config {
	return Config{
		ES:                  ESConfig{ManageTemplate: true},
		IndexPattern:        DefaultIndexPattern,
		LegacyIndexPatterns: []string{PreviousDefaultIndexPattern},
		QueueSize:           2048,
		MaxRequestBytes:     DefaultBodyCapBytes,
		MaxResponseBytes:    DefaultBodyCapBytes,
		// The raw bodies of requests in flight and queued, reserved as they
		// arrive (ordinary traffic holds far less): six requests with both
		// bodies at the default cap (40 MB each). The writer's encoded batch
		// has a budget of its own (queue.go encodeBudget: at most
		// max(bulk_max_bytes, 90 MB), so a captured document is never refused
		// its bodies at encode time), and so have reads (reader.go readBudget).
		InflightBudgetBytes:   256 << 20,
		FlushInterval:         time.Second,
		BulkMaxBytes:          4 << 20,
		CaptureErrors:         true,
		TeamAdminRead:         true,
		RequestHeaders:        append([]string{}, DefaultRequestHeaders...),
		RequestHeaderPrefixes: append([]string{}, DefaultRequestHeaderPrefixes...),
		BodyScope:             BodyScopeAll,
	}
}

// LoadConfig reads the configuration from v; unset keys keep their defaults.
func LoadConfig(v *viper.Viper) Config {
	c := DefaultConfig()
	if v == nil {
		return c
	}
	c.Enabled = v.GetBool(KeyEnabled)
	c.ES.URL = strings.TrimSpace(v.GetString(KeyESURL))
	if v.IsSet(KeyESURLs) {
		c.ES.URLs = rawURLList(v.Get(KeyESURLs))
	}
	c.ES.Username = v.GetString(KeyESUsername)
	c.ES.Password = v.GetString(KeyESPassword)
	c.ES.APIKey = strings.TrimSpace(v.GetString(KeyESAPIKey))
	c.ES.TLSSkipVerify = v.GetBool(KeyESTLSSkipVerify)
	c.ES.CAFile = strings.TrimSpace(v.GetString(KeyESCAFile))
	c.ES.ProxyURL = strings.TrimSpace(v.GetString(KeyESProxyURL))
	if v.IsSet(KeyESManageTemplate) {
		c.ES.ManageTemplate = v.GetBool(KeyESManageTemplate)
	}
	c.ES.NumberOfReplicas = optionalInt(v, KeyESNumberOfReplicas)
	c.ES.NumberOfShards = optionalInt(v, KeyESNumberOfShards)
	if v.IsSet(KeyIndexPattern) {
		c.IndexPattern = strings.TrimSpace(v.GetString(KeyIndexPattern))
		if c.IndexPattern != "" {
			// The operator names the indices: no earlier default is assumed.
			c.LegacyIndexPatterns = nil
		}
	}
	c.legacyPrefix = v.IsSet(KeyLegacyIndexPrefix) && strings.TrimSpace(v.GetString(KeyLegacyIndexPrefix)) != ""
	if v.IsSet(KeyQueueSize) {
		c.QueueSize = v.GetInt(KeyQueueSize)
	}
	if v.IsSet(KeyMaxRequestBytes) {
		c.MaxRequestBytes = v.GetInt(KeyMaxRequestBytes)
	}
	if v.IsSet(KeyMaxResponseBytes) {
		c.MaxResponseBytes = v.GetInt(KeyMaxResponseBytes)
	}
	if v.IsSet(KeyInflightBudgetBytes) {
		c.InflightBudgetBytes = v.GetInt64(KeyInflightBudgetBytes)
	}
	if v.IsSet(KeyFlushInterval) {
		c.FlushInterval = v.GetDuration(KeyFlushInterval)
	}
	if v.IsSet(KeyBulkMaxBytes) {
		c.BulkMaxBytes = v.GetInt(KeyBulkMaxBytes)
	}
	if v.IsSet(KeyCaptureErrors) {
		c.CaptureErrors = v.GetBool(KeyCaptureErrors)
	}
	if v.IsSet(KeyTeamAdminRead) {
		c.TeamAdminRead = v.GetBool(KeyTeamAdminRead)
	}
	if v.IsSet(KeyRequestHeaders) {
		c.RequestHeaders = stringList(v, KeyRequestHeaders)
	}
	if v.IsSet(KeyRequestHeaderPrefixes) {
		c.RequestHeaderPrefixes = stringList(v, KeyRequestHeaderPrefixes)
	}
	if v.IsSet(KeyBodyScope) {
		c.BodyScope = strings.ToLower(strings.TrimSpace(v.GetString(KeyBodyScope)))
	}
	return c
}

// stringList reads a list key: a YAML list, or a comma separated string (the
// environment). Lower case, trimmed, without empties and duplicates.
// optionalInt reads a whole number that may be left unset. An empty value (a
// blank environment variable) is "not set"; a value that is not a whole number
// becomes -1, which validate rejects with the key's name and without the value.
func optionalInt(v *viper.Viper, key string) *int {
	if !v.IsSet(key) || strings.TrimSpace(v.GetString(key)) == "" {
		return nil
	}
	n, err := strconv.Atoi(strings.TrimSpace(v.GetString(key)))
	if err != nil {
		n = -1
	}
	return &n
}

func stringList(v *viper.Viper, key string) []string {
	var raw []string
	if s, ok := v.Get(key).(string); ok {
		raw = strings.Split(s, ",")
	} else {
		raw = v.GetStringSlice(key)
	}
	out := []string{}
	for _, r := range raw {
		r = strings.ToLower(strings.TrimSpace(r))
		if r != "" && !slices.Contains(out, r) {
			out = append(out, r)
		}
	}
	return out
}

// rawURLList extracts trimmed non-empty URL entries without lowercasing paths.
func rawURLList(raw any) []string {
	var items []string
	switch x := raw.(type) {
	case string:
		items = strings.Split(x, ",")
	case []string:
		items = x
	case []any:
		for _, v := range x {
			if s, ok := v.(string); ok {
				items = append(items, s)
			}
		}
	}
	out := []string{}
	for _, item := range items {
		for _, part := range strings.Split(item, ",") {
			if p := strings.TrimSpace(part); p != "" {
				out = append(out, p)
			}
		}
	}
	return out
}

// Limits a misconfiguration cannot exceed.
//
// maxBodyCapBytes: a document carries both bodies, JSON-escaped, and one
// document is one bulk request at least, which Elasticsearch refuses above its
// http.max_content_length (100 MB by default). Two bodies at 32 MB are 64 MB
// raw and leave a third of the limit for escaping and metadata; a document
// that still encodes larger than maxDocumentBytes has its bodies cut to fit
// (writer.go docPlan.fit).
const (
	maxBodyCapBytes  = 32 << 20
	maxQueueSize     = 1 << 16
	minBulkBytes     = 64 << 10
	maxBulkBytes     = 64 << 20
	maxInflightBytes = 4 << 30
	maxReplicas      = 10
	maxShards        = 64
	maxESURLs        = 16
)

// validate checks the configuration of an enabled feature and replaces
// non-positive sizes by their defaults. Its errors never contain credentials.
func (c *Config) validate() error {
	d := DefaultConfig()
	var rawURLs []string
	if strings.TrimSpace(c.ES.URL) != "" {
		rawURLs = append(rawURLs, strings.Split(c.ES.URL, ",")...)
	}
	for _, u := range c.ES.URLs {
		rawURLs = append(rawURLs, strings.Split(u, ",")...)
	}
	urls := make([]string, 0, len(rawURLs))
	for _, part := range rawURLs {
		part = strings.TrimSpace(part)
		if part == "" {
			continue
		}
		norm, err := validateURL("es.url", part)
		if err != nil {
			return err
		}
		if !slices.Contains(urls, norm) {
			urls = append(urls, norm)
		}
	}
	if len(urls) == 0 {
		return errors.New("es.url is empty")
	}
	if len(urls) > maxESURLs {
		return fmt.Errorf("es.url lists more than %d addresses", maxESURLs)
	}
	c.ES.URLs = urls
	c.ES.URL = urls[0]
	if strings.TrimSpace(c.ES.ProxyURL) != "" {
		proxyURL, err := validateURL("es.proxy_url", c.ES.ProxyURL)
		if err != nil {
			return err
		}
		c.ES.ProxyURL = proxyURL
	} else {
		c.ES.ProxyURL = ""
	}

	if n := c.ES.NumberOfReplicas; n != nil && (*n < 0 || *n > maxReplicas) {
		return fmt.Errorf("es.number_of_replicas must be a whole number between 0 and %d", maxReplicas)
	}
	if n := c.ES.NumberOfShards; n != nil && (*n < 1 || *n > maxShards) {
		return fmt.Errorf("es.number_of_shards must be a whole number between 1 and %d", maxShards)
	}
	if c.IndexPattern == "" {
		c.IndexPattern = d.IndexPattern
	}
	if !validIndexPattern(c.IndexPattern) {
		return fmt.Errorf("index_pattern %q must be a lowercase prefix ending in \"-\" followed by %s", c.IndexPattern, monthPlaceholder)
	}
	// The legacy patterns: valid, distinct and not the current one, so an
	// index is never read or expired twice. (Indices are matched by their
	// exact name, prefix + yyyy.mm, so overlapping prefixes do not meet.)
	legacy := make([]string, 0, len(c.LegacyIndexPatterns))
	for _, p := range c.LegacyIndexPatterns {
		p = strings.TrimSpace(p)
		if !validIndexPattern(p) {
			return fmt.Errorf("legacy index pattern %q must be a lowercase prefix ending in \"-\" followed by %s", p, monthPlaceholder)
		}
		if p != c.IndexPattern && !slices.Contains(legacy, p) {
			legacy = append(legacy, p)
		}
	}
	c.LegacyIndexPatterns = legacy
	c.QueueSize = clampInt(c.QueueSize, d.QueueSize, 1, maxQueueSize)
	c.MaxRequestBytes = clampInt(c.MaxRequestBytes, d.MaxRequestBytes, 1, maxBodyCapBytes)
	c.MaxResponseBytes = clampInt(c.MaxResponseBytes, d.MaxResponseBytes, 1, maxBodyCapBytes)
	c.BulkMaxBytes = clampInt(c.BulkMaxBytes, d.BulkMaxBytes, minBulkBytes, maxBulkBytes)
	if c.InflightBudgetBytes <= 0 {
		c.InflightBudgetBytes = d.InflightBudgetBytes
	}
	c.InflightBudgetBytes = min(c.InflightBudgetBytes, maxInflightBytes)
	if c.FlushInterval <= 0 {
		c.FlushInterval = d.FlushInterval
	}
	if c.FlushInterval < 10*time.Millisecond {
		c.FlushInterval = 10 * time.Millisecond
	}
	if c.ReadTimeout <= 0 {
		c.ReadTimeout = 5 * time.Second
	}
	return c.validateCapture()
}

// Bounds of the header allowlist.
const (
	maxAllowedHeaders = 64
	maxHeaderPrefixes = 8
)

// validateCapture checks the header allowlist and the body scope (they apply
// to the response tap's metadata too, so they are checked even while the
// request log is off).
func (c *Config) validateCapture() error {
	if c.BodyScope == "" {
		c.BodyScope = BodyScopeAll
	}
	if c.BodyScope != BodyScopeAll && c.BodyScope != BodyScopeSampled {
		return fmt.Errorf("body_scope must be %q or %q", BodyScopeAll, BodyScopeSampled)
	}
	if len(c.RequestHeaders) > maxAllowedHeaders {
		return fmt.Errorf("request_headers lists more than %d names", maxAllowedHeaders)
	}
	for _, h := range c.RequestHeaders {
		if !validHeaderToken(h) {
			return fmt.Errorf("request_headers: %q is not a header name", h)
		}
	}
	if len(c.RequestHeaderPrefixes) > maxHeaderPrefixes {
		return fmt.Errorf("request_header_prefixes lists more than %d prefixes", maxHeaderPrefixes)
	}
	for _, p := range c.RequestHeaderPrefixes {
		// A prefix names a family (x-stainless-): at least three characters,
		// so that a short one ("x") cannot keep every header.
		if len(p) < 3 || !validHeaderToken(p) {
			return fmt.Errorf("request_header_prefixes: %q must be a header name prefix of at least 3 characters", p)
		}
	}
	return nil
}

// validHeaderToken: an RFC 9110 token of at most maxHeaderNameBytes.
func validHeaderToken(s string) bool {
	if s == "" || len(s) > maxHeaderNameBytes {
		return false
	}
	for _, r := range s {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9':
		case strings.ContainsRune("!#$%&'*+-.^_`|~", r):
		default:
			return false
		}
	}
	return true
}

// validateURL accepts an http(s) URL with a host and nothing that could hold a
// secret (userinfo, query, fragment); it returns it without a trailing slash.
func validateURL(name, raw string) (string, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return "", errors.New(name + " is empty")
	}
	u, err := url.Parse(raw)
	if err != nil {
		// url.Parse errors quote their input, which may hold credentials.
		return "", errors.New(name + " is not a valid URL")
	}
	if (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return "", errors.New(name + " must be an http(s) URL with a host")
	}
	if u.User != nil {
		return "", errors.New(name + " must not contain credentials")
	}
	if u.RawQuery != "" || u.Fragment != "" {
		return "", errors.New(name + " must not contain a query or a fragment")
	}
	return strings.TrimRight(u.String(), "/"), nil
}

// clampInt replaces a non-positive v by def and bounds the result.
func clampInt(v, def, lo, hi int) int {
	if v <= 0 {
		v = def
	}
	return min(max(v, lo), hi)
}

// validIndexPattern accepts AIStack's monthly patterns:
// [a-z0-9][a-z0-9._-]*-{yyyy.mm} (the same rule as AIStack's retention).
func validIndexPattern(p string) bool {
	prefix, ok := strings.CutSuffix(p, monthPlaceholder)
	return ok && strings.HasSuffix(prefix, "-") && validIndexPrefix(prefix)
}

// validIndexPrefix accepts lowercase index name prefixes: [a-z0-9][a-z0-9._-]*.
func validIndexPrefix(p string) bool {
	if p == "" || len(p) > 100 {
		return false
	}
	for i := 0; i < len(p); i++ {
		ch := p[i]
		switch {
		case ch >= 'a' && ch <= 'z', ch >= '0' && ch <= '9':
		case i > 0 && (ch == '.' || ch == '_' || ch == '-'):
		default:
			return false
		}
	}
	return true
}
