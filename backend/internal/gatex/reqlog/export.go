package reqlog

import (
	"net/http"
	"strings"
)

// What another process needs to read the request log with the same settings
// as the gateway (cmd/gatex-logsink): the validated connection, its client,
// its authentication and the indices to read.

// ValidateForRead checks the connection and the index patterns of a reader.
// Unlike the gateway it does not need the feature to be enabled. Its errors
// never contain credentials.
func (c *Config) ValidateForRead() error { return c.validate() }

// ReadIndices is the comma-separated list of index wildcards to search: the
// current pattern's indices, then those of the legacy patterns.
func (c *Config) ReadIndices() string {
	prefixes := c.readPrefixes()
	out := make([]string, 0, len(prefixes))
	for _, p := range prefixes {
		out = append(out, p+"*")
	}
	return strings.Join(out, ",")
}

// NewESClient builds the Elasticsearch client the gateway uses: plain
// net/http, the configured TLS and proxy rules, no redirects.
func NewESClient(es ESConfig) (*http.Client, error) { return newHTTPClient(es) }

// Authorize sets the configured credentials on req (API key over basic auth).
func (es ESConfig) Authorize(req *http.Request) {
	switch {
	case es.APIKey != "":
		req.Header.Set("Authorization", "ApiKey "+es.APIKey)
	case es.Username != "" || es.Password != "":
		req.SetBasicAuth(es.Username, es.Password)
	}
}
