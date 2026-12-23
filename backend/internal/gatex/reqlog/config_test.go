//go:build unit

package reqlog

import (
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/spf13/viper"
	"github.com/stretchr/testify/require"
)

// newViper mirrors how config.Load sets up the process-wide viper.
func newViper() *viper.Viper {
	v := viper.New()
	v.AutomaticEnv()
	v.SetEnvKeyReplacer(strings.NewReplacer(".", "_"))
	return v
}

func TestLoadConfigDefaults(t *testing.T) {
	c := LoadConfig(newViper())
	require.Equal(t, DefaultConfig(), c)
	require.False(t, c.Enabled, "off by default")
	require.Equal(t, "gatex-body-log-{yyyy.mm}", c.IndexPattern, "GateX's own index name")
	require.Equal(t, []string{"sub2api-gateway-body-log-{yyyy.mm}"}, c.LegacyIndexPatterns, "the earlier default is still read and expired")
	require.Equal(t, 2048, c.QueueSize)
	require.Equal(t, 20971520, c.MaxRequestBytes, "AIStack's body_log.max_entry_mb: 20")
	require.Equal(t, 20971520, c.MaxResponseBytes)
	require.EqualValues(t, 268435456, c.InflightBudgetBytes)
	one := int64(c.MaxRequestBytes) + int64(c.MaxResponseBytes) + tailBytes
	require.GreaterOrEqual(t, c.InflightBudgetBytes/one, int64(6), "several full-size requests fit the default budget")
	require.Equal(t, time.Second, c.FlushInterval)
	require.Equal(t, 4194304, c.BulkMaxBytes)
	require.True(t, c.CaptureErrors)
	require.True(t, c.ES.ManageTemplate)
	require.Empty(t, c.ES.ProxyURL, "no proxy by default")
	require.Nil(t, c.ES.NumberOfReplicas, "no replica setting by default")
	require.Nil(t, c.ES.NumberOfShards, "no shard setting by default")
	require.Equal(t, DefaultConfig(), LoadConfig(nil))
}

func TestNumberOfShardsConfig(t *testing.T) {
	load := func(raw string) Config {
		t.Setenv("GATEX_REQUEST_LOG_ES_NUMBER_OF_SHARDS", raw)
		c := LoadConfig(newViper())
		c.ES.URL = "http://es:9200"
		return c
	}
	for raw, want := range map[string]int{"1": 1, " 6 ": 6, "64": 64} {
		c := load(raw)
		require.NotNil(t, c.ES.NumberOfShards, raw)
		require.Equal(t, want, *c.ES.NumberOfShards, raw)
		require.Nil(t, c.ES.NumberOfReplicas, "the shard setting leaves replicas alone")
		require.NoError(t, c.validate(), raw)
	}
	blank := load("")
	require.Nil(t, blank.ES.NumberOfShards, "a blank value is not set")
	require.NoError(t, blank.validate())
	for _, raw := range []string{"0", "-1", "65", "six", "1.5"} {
		c := load(raw)
		err := c.validate()
		require.ErrorContains(t, err, "es.number_of_shards", raw)
		require.NotContains(t, err.Error(), raw, "the value is not echoed")
	}
	// From a file.
	v := newViper()
	v.Set(KeyESNumberOfShards, 6)
	c := LoadConfig(v)
	require.NotNil(t, c.ES.NumberOfShards)
	require.Equal(t, 6, *c.ES.NumberOfShards)
}

func TestNumberOfReplicasConfig(t *testing.T) {
	load := func(raw string) Config {
		t.Setenv("GATEX_REQUEST_LOG_ES_NUMBER_OF_REPLICAS", raw)
		c := LoadConfig(newViper())
		c.ES.URL = "http://es:9200"
		return c
	}
	for raw, want := range map[string]int{"0": 0, " 1 ": 1, "10": 10} {
		c := load(raw)
		require.NotNil(t, c.ES.NumberOfReplicas, raw)
		require.Equal(t, want, *c.ES.NumberOfReplicas, raw)
		require.NoError(t, c.validate(), raw)
	}
	blank := load("")
	require.Nil(t, blank.ES.NumberOfReplicas, "a blank value is not set")
	require.NoError(t, blank.validate())
	for _, raw := range []string{"-1", "11", "two", "0.5"} {
		c := load(raw)
		err := c.validate()
		require.ErrorContains(t, err, "es.number_of_replicas", raw)
		require.NotContains(t, err.Error(), raw, "the value is not echoed")
	}
	// From a file.
	v := newViper()
	v.Set(KeyESNumberOfReplicas, 0)
	c := LoadConfig(v)
	require.NotNil(t, c.ES.NumberOfReplicas)
	require.Zero(t, *c.ES.NumberOfReplicas)
}

func TestLoadConfigFromEnv(t *testing.T) {
	t.Setenv("GATEX_REQUEST_LOG_ENABLED", "true")
	t.Setenv("GATEX_REQUEST_LOG_ES_URL", " https://es.internal:9200/ ")
	t.Setenv("GATEX_REQUEST_LOG_ES_USERNAME", "elastic")
	t.Setenv("GATEX_REQUEST_LOG_ES_PASSWORD", "pw")
	t.Setenv("GATEX_REQUEST_LOG_ES_API_KEY", "key")
	t.Setenv("GATEX_REQUEST_LOG_ES_TLS_SKIP_VERIFY", "true")
	t.Setenv("GATEX_REQUEST_LOG_ES_CA_FILE", "/etc/ca.pem")
	t.Setenv("GATEX_REQUEST_LOG_ES_PROXY_URL", " http://proxy.internal:3128/ ")
	t.Setenv("GATEX_REQUEST_LOG_ES_MANAGE_TEMPLATE", "false")
	t.Setenv("GATEX_REQUEST_LOG_INDEX_PATTERN", " acme-{yyyy.mm} ")
	// The daily-index prefix of earlier versions is noticed (a warning) and ignored.
	t.Setenv("GATEX_REQUEST_LOG_INDEX_PREFIX", "gatex-reqlog")
	t.Setenv("GATEX_REQUEST_LOG_QUEUE_SIZE", "16")
	t.Setenv("GATEX_REQUEST_LOG_MAX_REQUEST_BYTES", "1000")
	t.Setenv("GATEX_REQUEST_LOG_MAX_RESPONSE_BYTES", "2000")
	t.Setenv("GATEX_REQUEST_LOG_INFLIGHT_BUDGET_BYTES", "3000")
	t.Setenv("GATEX_REQUEST_LOG_FLUSH_INTERVAL", "250ms")
	t.Setenv("GATEX_REQUEST_LOG_BULK_MAX_BYTES", "100000")
	t.Setenv("GATEX_REQUEST_LOG_CAPTURE_ERRORS", "false")
	t.Setenv("GATEX_REQUEST_LOG_REQUEST_HEADERS", "User-Agent, X-Trace-Id")
	t.Setenv("GATEX_REQUEST_LOG_REQUEST_HEADER_PREFIXES", "x-app-")
	t.Setenv("GATEX_REQUEST_LOG_BODY_SCOPE", "sampled")

	c := LoadConfig(newViper())
	require.Equal(t, Config{
		Enabled: true,
		ES: ESConfig{URL: "https://es.internal:9200/", Username: "elastic", Password: "pw", APIKey: "key",
			TLSSkipVerify: true, CAFile: "/etc/ca.pem", ProxyURL: "http://proxy.internal:3128/", ManageTemplate: false},
		IndexPattern: "acme-{yyyy.mm}", QueueSize: 16, MaxRequestBytes: 1000, MaxResponseBytes: 2000,
		InflightBudgetBytes: 3000, FlushInterval: 250 * time.Millisecond, BulkMaxBytes: 100000, CaptureErrors: false,
		TeamAdminRead: true, legacyPrefix: true,
		RequestHeaders: []string{"user-agent", "x-trace-id"}, RequestHeaderPrefixes: []string{"x-app-"}, BodyScope: BodyScopeSampled,
	}, c)
	require.NoError(t, c.validate())
	require.Equal(t, "https://es.internal:9200", c.ES.URL, "the trailing slash is dropped")
	require.Equal(t, "http://proxy.internal:3128", c.ES.ProxyURL)
}

func TestProxyURLIsValidatedLikeESURL(t *testing.T) {
	for name, proxy := range map[string]string{
		"bad scheme": "socks5://proxy.internal:1080",
		"no host":    "http://",
		"userinfo":   "http://user:SECRET@proxy.internal:3128",
		"query":      "http://proxy.internal:3128/?token=SECRET",
		"garbage":    "http://proxy internal/%zz?SECRET",
	} {
		t.Run(name, func(t *testing.T) {
			c := DefaultConfig()
			c.Enabled = true
			c.ES.URL = "https://es.internal:9200"
			c.ES.ProxyURL = proxy
			_, err := New(c, nil)
			require.ErrorContains(t, err, "es.proxy_url")
			require.NotContains(t, err.Error(), "SECRET")
		})
	}
	c := DefaultConfig()
	c.Enabled = true
	c.ES.URL = "https://es.internal:9200"
	c.ES.ProxyURL = "   "
	require.NoError(t, c.validate())
	require.Empty(t, c.ES.ProxyURL, "blank means no proxy")
}

func TestLoadConfigFromFile(t *testing.T) {
	v := newViper()
	v.SetConfigType("yaml")
	require.NoError(t, v.ReadConfig(strings.NewReader(`
gatex:
  request_log:
    enabled: true
    es:
      url: http://127.0.0.1:9200
    capture_errors: false
    flush_interval: 2s
`)))
	c := LoadConfig(v)
	require.True(t, c.Enabled)
	require.Equal(t, "http://127.0.0.1:9200", c.ES.URL)
	require.False(t, c.CaptureErrors)
	require.Equal(t, 2*time.Second, c.FlushInterval)
	require.Equal(t, DefaultConfig().QueueSize, c.QueueSize)
}

func TestNewRefusesUnusableConfig(t *testing.T) {
	_, err := New(DefaultConfig(), nil)
	require.ErrorContains(t, err, "disabled")

	for name, url := range map[string]string{
		"empty":       "",
		"blank":       "   ",
		"no scheme":   "es.internal:9200",
		"bad scheme":  "ftp://es.internal",
		"no host":     "http://",
		"unparseable": "http://es internal:9200/%zz?SECRET",
		"userinfo":    "https://elastic:SECRET@es.internal:9200",
		"query":       "https://es.internal:9200/?token=SECRET",
	} {
		t.Run(name, func(t *testing.T) {
			c := DefaultConfig()
			c.Enabled = true
			c.ES.URL = url
			c.ES.Password = "SECRET"
			_, err := New(c, nil)
			require.Error(t, err)
			require.NotContains(t, err.Error(), "SECRET", "the error is logged: it must not carry credentials")
		})
	}

	c := DefaultConfig()
	c.Enabled = true
	c.ES.URL = "http://127.0.0.1:9200"
	for _, bad := range []string{"Bad Prefix*", "acme", "acme-", "acme{yyyy.mm}", "acme-{yyyy.mm}-x", "-acme-{yyyy.mm}", "acme-{yyyy.mm.dd}"} {
		c.IndexPattern = bad
		_, err = New(c, nil)
		require.ErrorContains(t, err, "index_pattern", bad)
	}

	c.IndexPattern = ""
	c.ES.CAFile = filepath.Join(t.TempDir(), "missing.pem")
	_, err = New(c, nil)
	require.ErrorContains(t, err, "es.ca_file")

	notPEM := filepath.Join(t.TempDir(), "ca.pem")
	require.NoError(t, os.WriteFile(notPEM, []byte("not a certificate"), 0o600))
	c.ES.CAFile = notPEM
	_, err = New(c, nil)
	require.ErrorContains(t, err, "no PEM certificate")
}

func TestValidateClampsSizes(t *testing.T) {
	c := Config{Enabled: true, ES: ESConfig{URL: "http://127.0.0.1:9200/es/"}, QueueSize: -1, MaxRequestBytes: 0,
		MaxResponseBytes: 1 << 30, BulkMaxBytes: 10, FlushInterval: time.Microsecond}
	require.NoError(t, c.validate())
	d := DefaultConfig()
	require.Equal(t, "http://127.0.0.1:9200/es", c.ES.URL, "a path prefix is kept")
	require.Equal(t, d.IndexPattern, c.IndexPattern)
	require.Equal(t, d.QueueSize, c.QueueSize)
	require.Equal(t, d.MaxRequestBytes, c.MaxRequestBytes)
	require.Equal(t, maxBodyCapBytes, c.MaxResponseBytes)
	require.Equal(t, minBulkBytes, c.BulkMaxBytes)
	require.Equal(t, d.InflightBudgetBytes, c.InflightBudgetBytes)
	require.Equal(t, 10*time.Millisecond, c.FlushInterval)

	c.InflightBudgetBytes = 1 << 50
	require.NoError(t, c.validate())
	require.EqualValues(t, maxInflightBytes, c.InflightBudgetBytes, "an absurd budget is clamped")
}

// TestBodyCeilingFitsElasticsearch: two bodies at the ceiling, plus the tail,
// stay under Elasticsearch's default http.max_content_length (100 MB) with a
// third of it left for escaping, and the encoded-document bound is below it.
func TestBodyCeilingFitsElasticsearch(t *testing.T) {
	const esMaxContentLength = 100 << 20
	raw := 2*maxBodyCapBytes + tailBytes
	require.Less(t, raw, esMaxContentLength*2/3)
	require.Less(t, maxDocumentBytes, esMaxContentLength)
	require.Less(t, DefaultBodyCapBytes, maxBodyCapBytes)
	require.LessOrEqual(t, maxBulkBytes, maxDocumentBytes, "a full batch is never larger than one document may be")
}

func TestRedactHeaders(t *testing.T) {
	h := http.Header{}
	for k, v := range map[string]string{
		"Content-Type": "application/json", "Accept": "text/event-stream", "User-Agent": "ua",
		"Anthropic-Version": "2023-06-01", "Anthropic-Beta": "b1", "OpenAI-Beta": "assistants=v2",
		"X-Stainless-Os": "Linux", "X-Stainless-Retry-Count": "0",
		"Authorization": "Bearer x", "Proxy-Authorization": "Basic x", "X-Api-Key": "x", "X-Goog-Api-Key": "x",
		"Cookie": "a=b", "Set-Cookie": "a=b", "X-My-Token": "x", "X-Client-Secret": "x", "X-Stainless-Auth-Token": "x",
		"X-Forwarded-For": "1.2.3.4", "X-Request-Id": "r", "Openai-Organization": "org",
	} {
		h.Set(k, v)
	}
	h.Add("Anthropic-Beta", "b2")
	want := map[string]string{
		"content-type": "application/json", "accept": "text/event-stream", "user-agent": "ua",
		"anthropic-version": "2023-06-01", "anthropic-beta": "b1, b2", "openai-beta": "assistants=v2",
		"x-stainless-os": "Linux", "x-stainless-retry-count": "0",
	}
	wantSize := 0
	for k, v := range want {
		wantSize += len(k) + len(v)
	}
	got, size := redactHeaders(h, defaultRequestPolicy.allowed)
	require.Equal(t, want, got)
	require.Equal(t, wantSize, size, "the reported size is what the budget is charged")
	got, _ = redactHeaders(h, responseHeaderAllowed)
	require.Equal(t, map[string]string{"content-type": "application/json", "x-request-id": "r"}, got)
	got, size = redactHeaders(http.Header{"Authorization": {"x"}}, defaultRequestPolicy.allowed)
	require.Nil(t, got)
	require.Zero(t, size)

	// Bounds: value length, repeated values, name length, x-stainless-* count.
	long := http.Header{
		"User-Agent":                             {strings.Repeat("u", 5000)},
		"Anthropic-Beta":                         {strings.Repeat("a", 200), strings.Repeat("b", 5000), "c"},
		"X-Stainless-" + strings.Repeat("N", 80): {"dropped"},
	}
	for i := 0; i < 100; i++ {
		long[fmt.Sprintf("X-Stainless-K%03d", i)] = []string{strings.Repeat("v", 5000)}
	}
	got, size = redactHeaders(long, defaultRequestPolicy.allowed)
	require.Len(t, got, 2+maxPrefixHeaders)
	require.Len(t, got["user-agent"], maxHeaderValueBytes)
	require.Len(t, got["anthropic-beta"], maxHeaderValueBytes)
	require.Contains(t, got, "x-stainless-k000")
	require.Contains(t, got, "x-stainless-k015")
	require.NotContains(t, got, "x-stainless-k016")
	require.LessOrEqual(t, size, (2+maxPrefixHeaders)*(maxHeaderNameBytes+maxHeaderValueBytes))
}

func TestClassifyContentType(t *testing.T) {
	for ct, want := range map[string]int{
		"":                                   bodyUnknown,
		"application/json":                   bodyText,
		"application/json; charset=utf-8":    bodyText,
		"Application/JSON":                   bodyText,
		"text/event-stream":                  bodyText,
		"text/plain":                         bodyText,
		"application/vnd.api+json":           bodyText,
		"application/x-ndjson":               bodyText,
		"application/x-www-form-urlencoded":  bodyText,
		"multipart/form-data; boundary=x":    bodyMultipart,
		"multipart/form-data":                bodyMultipart,
		"image/png":                          bodyBinary,
		"audio/mpeg":                         bodyBinary,
		"application/octet-stream":           bodyBinary,
		"application/x-something-else":       bodyUnknown,
		"application/json; charset=\"broken": bodyText,
	} {
		require.Equal(t, want, classifyContentType(ct), ct)
	}
	require.True(t, isEventStream("text/event-stream; charset=utf-8"))
	require.True(t, isEventStream("Text/Event-Stream"))
	require.False(t, isEventStream("application/json"))
}

func TestTextHeadAndTail(t *testing.T) {
	whole := "héllo, 世界"
	for cut := 0; cut <= len(whole); cut++ {
		got, ok := textHead([]byte(whole[:cut]), true)
		require.True(t, ok, cut)
		require.True(t, strings.HasPrefix(whole, string(got)), cut)
		require.LessOrEqual(t, cut-len(got), 3, cut)

		tail, ok := textTail([]byte(whole[cut:]))
		require.True(t, ok, cut)
		require.True(t, strings.HasSuffix(whole, string(tail)), cut)
		require.LessOrEqual(t, len(whole)-cut-len(tail), 3, cut)
	}
	_, ok := textHead([]byte("h\xc3"), false)
	require.False(t, ok, "an uncut body with a broken rune is not text")
	_, ok = textHead([]byte{0xff, 0xfe, 0x00, 0x80}, true)
	require.False(t, ok)
}

func TestLegacyIndexPatterns(t *testing.T) {
	// A blank value is "not set": the earlier default is still read and expired.
	t.Setenv("GATEX_REQUEST_LOG_INDEX_PATTERN", " ")
	c := LoadConfig(newViper())
	require.Equal(t, []string{PreviousDefaultIndexPattern}, c.LegacyIndexPatterns)

	// An explicit pattern, even the earlier default, is the operator's naming: no legacy pattern.
	t.Setenv("GATEX_REQUEST_LOG_INDEX_PATTERN", PreviousDefaultIndexPattern)
	c = LoadConfig(newViper())
	require.Equal(t, PreviousDefaultIndexPattern, c.IndexPattern)
	require.Empty(t, c.LegacyIndexPatterns)

	// validate keeps each legacy pattern once and never the current one.
	c = DefaultConfig()
	c.ES.URL = "http://127.0.0.1:9200"
	c.LegacyIndexPatterns = []string{PreviousDefaultIndexPattern, " " + PreviousDefaultIndexPattern + " ", DefaultIndexPattern, "old-{yyyy.mm}"}
	require.NoError(t, c.validate())
	require.Equal(t, []string{PreviousDefaultIndexPattern, "old-{yyyy.mm}"}, c.LegacyIndexPatterns)
	require.Equal(t, []string{"gatex-body-log-", "sub2api-gateway-body-log-", "old-"}, c.readPrefixes())

	c.LegacyIndexPatterns = []string{"Bad*"}
	require.ErrorContains(t, c.validate(), "legacy index pattern")
}

func TestTemplateName(t *testing.T) {
	for pattern, want := range map[string]string{
		DefaultIndexPattern:         "gatex-body-log",
		PreviousDefaultIndexPattern: "gatex-sub2api-gateway-body-log",
		"acme-reqlog-{yyyy.mm}":     "gatex-acme-reqlog",
		// An explicit gatex- pattern keeps the template earlier versions installed:
		// a second one over the same indices at the same priority would be refused.
		"gatex-reqlog-{yyyy.mm}": "gatex-gatex-reqlog",
	} {
		s := &Service{cfg: Config{IndexPattern: pattern}}
		require.Equal(t, want, s.templateName(), pattern)
	}
}

// The request header allowlist is configuration; the declared application
// headers join it; a sensitive name is never kept, whatever is configured.
func TestConfiguredRequestHeaders(t *testing.T) {
	v := viper.New()
	v.Set(KeyRequestHeaders, "User-Agent, X-Trace-Id, X-Api-Key, Authorization, X-Session-Id, user-agent")
	v.Set(KeyRequestHeaderPrefixes, []string{"x-app-", "x-auth-"})
	v.Set(KeyBodyScope, "Sampled")
	c := LoadConfig(v)
	require.Equal(t, []string{"user-agent", "x-trace-id", "x-api-key", "authorization", "x-session-id"}, c.RequestHeaders)
	require.Equal(t, BodyScopeSampled, c.BodyScope)
	require.NoError(t, c.validateCapture())

	p := newHeaderPolicy(c.RequestHeaders, c.RequestHeaderPrefixes)
	p.declared = func() []string { return []string{"X-AIStack-Title", "Referer"} }
	h := http.Header{}
	for k, val := range map[string]string{
		"User-Agent": "ua", "X-Trace-Id": "t", "X-Api-Key": "secret", "Authorization": "Bearer x", "X-Session-Id": "s",
		"X-App-Name": "a", "X-Auth-Token": "x", "X-App-Cookie": "c", "Content-Type": "application/json",
		"X-Aistack-Title": "工单助手", "Referer": "https://tickets.example.com/a", "X-Stainless-Os": "Linux",
	} {
		h.Set(k, val)
	}
	got, _ := redactHeaders(h, p.allowed)
	require.Equal(t, map[string]string{
		"user-agent": "ua", "x-trace-id": "t", "x-app-name": "a",
		"x-aistack-title": "工单助手", "referer": "https://tickets.example.com/a",
	}, got, "configured names and prefixes, the declared headers; never a sensitive name; the defaults replaced")

	for _, bad := range []Config{
		{BodyScope: "some"},
		{RequestHeaders: []string{"bad name"}},
		{RequestHeaderPrefixes: []string{"x"}},
	} {
		require.Error(t, bad.validateCapture(), "%+v", bad)
	}
	d := DefaultConfig()
	require.NoError(t, d.validateCapture())
	require.Equal(t, BodyScopeAll, d.BodyScope)
}

func TestMultipleESURLsConfig(t *testing.T) {
	t.Run("comma-separated ES_URL deduplicates and trims", func(t *testing.T) {
		t.Setenv("GATEX_REQUEST_LOG_ENABLED", "true")
		t.Setenv("GATEX_REQUEST_LOG_ES_URL", " http://es1:9201 , http://es2:9201/, http://es1:9201 ")
		c := LoadConfig(newViper())
		require.NoError(t, c.validate())
		require.Equal(t, []string{"http://es1:9201", "http://es2:9201"}, c.ES.URLs)
		require.Equal(t, "http://es1:9201", c.ES.URL)
	})

	t.Run("ES_URLS env", func(t *testing.T) {
		t.Setenv("GATEX_REQUEST_LOG_ENABLED", "true")
		t.Setenv("GATEX_REQUEST_LOG_ES_URL", "")
		t.Setenv("GATEX_REQUEST_LOG_ES_URLS", "http://es-a:9201/ES, https://es-b:9201/")
		c := LoadConfig(newViper())
		require.NoError(t, c.validate())
		require.Equal(t, []string{"http://es-a:9201/ES", "https://es-b:9201"}, c.ES.URLs)
		require.Equal(t, "http://es-a:9201/ES", c.ES.URL)
	})

	t.Run("yaml urls list", func(t *testing.T) {
		v := newViper()
		v.SetConfigType("yaml")
		require.NoError(t, v.ReadConfig(strings.NewReader(`
gatex:
  request_log:
    enabled: true
    es:
      urls:
        - http://node1:9201
        - http://node2:9201/
`)))
		yc := LoadConfig(v)
		require.NoError(t, yc.validate())
		require.Equal(t, []string{"http://node1:9201", "http://node2:9201"}, yc.ES.URLs)
	})

	t.Run("rejects invalid, empty, or too many URLs without leaking credentials", func(t *testing.T) {
		c := DefaultConfig()
		c.Enabled = true
		c.ES.URL = "http://es1:9201, https://elastic:SECRET@es2:9201"
		_, err := New(c, nil)
		require.Error(t, err)
		require.NotContains(t, err.Error(), "SECRET")

		c.ES.URL = " , , "
		c.ES.URLs = nil
		require.ErrorContains(t, c.validate(), "es.url is empty")

		tooMany := make([]string, maxESURLs+1)
		for i := range tooMany {
			tooMany[i] = fmt.Sprintf("http://es-%d:9201", i)
		}
		c.ES.URL = ""
		c.ES.URLs = tooMany
		require.ErrorContains(t, c.validate(), "more than")
	})
}
