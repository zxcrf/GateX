package gatex

import (
	"fmt"
	"net/textproto"
	"strings"

	"github.com/spf13/viper"
)

// SessionHeadersKey lists the request headers GateX reads as the client's
// session identifier when none of upstream's session headers is present
// (gatex.session_headers, env GATEX_SESSION_HEADERS as a comma-separated list):
// the value is recorded as usage_logs.session_id, which 调用明细 finds a
// conversation's turns by (service/gatex_session_headers.go). Unset: the
// defaults (service.DefaultGatexSessionHeaders). An empty list reads none. A
// set list replaces the defaults; it does not extend them. Read once at
// startup; an invalid name stops the process with the name in the error.
const SessionHeadersKey = "gatex.session_headers"

// MaxSessionHeaders bounds the configured list: every gateway request reads it.
const MaxSessionHeaders = 16

// maxSessionHeaderName bounds one header name.
const maxSessionHeaderName = 64

// LoadSessionHeaders reads SessionHeadersKey. It returns nil when the key is
// not set (the defaults apply), and the names canonicalized and de-duplicated
// otherwise.
func LoadSessionHeaders(v *viper.Viper) ([]string, error) {
	if v == nil || !v.IsSet(SessionHeadersKey) {
		return nil, nil
	}
	var raw []string
	switch val := v.Get(SessionHeadersKey).(type) {
	case nil:
		return []string{}, nil
	case string:
		// The environment variable: a comma-separated list.
		raw = strings.Split(val, ",")
	case []string:
		raw = val
	case []any:
		for _, x := range val {
			s, ok := x.(string)
			if !ok {
				return nil, fmt.Errorf("%s: every entry must be a header name, got %v", SessionHeadersKey, x)
			}
			raw = append(raw, s)
		}
	default:
		return nil, fmt.Errorf("%s: expected a list of header names", SessionHeadersKey)
	}
	return NormalizeSessionHeaders(raw)
}

// NormalizeSessionHeaders trims, checks and canonicalizes header names; blank
// entries are dropped and a name given twice (in any case) is kept once.
func NormalizeSessionHeaders(names []string) ([]string, error) {
	out := []string{}
	seen := map[string]bool{}
	for _, n := range names {
		n = strings.TrimSpace(n)
		if n == "" {
			continue
		}
		if len(n) > maxSessionHeaderName || !validHeaderName(n) {
			return nil, fmt.Errorf("%s: %q is not a valid header name", SessionHeadersKey, n)
		}
		key := textproto.CanonicalMIMEHeaderKey(n)
		if seen[key] {
			continue
		}
		seen[key] = true
		out = append(out, key)
	}
	if len(out) > MaxSessionHeaders {
		return nil, fmt.Errorf("%s: at most %d header names", SessionHeadersKey, MaxSessionHeaders)
	}
	return out, nil
}

// validHeaderName reports whether n is an RFC 7230 token.
func validHeaderName(n string) bool {
	for i := 0; i < len(n); i++ {
		c := n[i]
		switch {
		case c >= 'a' && c <= 'z', c >= 'A' && c <= 'Z', c >= '0' && c <= '9':
		case strings.IndexByte("!#$%&'*+-.^_`|~", c) >= 0:
		default:
			return false
		}
	}
	return true
}
