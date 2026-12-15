package tasktag

import (
	"net"
	"net/http"
	"net/url"
	"strings"
	"unicode"
)

// Bounds of the declared application (gatex_response_ids.app_title,
// app_referer), in bytes.
const (
	MaxAppTitleBytes   = 128
	MaxAppRefererBytes = 256
)

// Attribution is what a request declares about the application that sent it
// (app attribution, docs/gatex/design/task-sampling-attribution.md 6.3): its
// display name and its address (scheme://host only). Empty when not declared.
type Attribution struct {
	Title   string
	Referer string
}

// ReadAttribution reads the declared application of a request: the first
// non-empty header of titleHeaders, and of refererHeaders the scheme and host
// only (path and query dropped). A referer naming the gateway itself (the
// request's own host: clients that send their request URL as the referer)
// declares nothing, and so does a referer that is an API address (its path
// under /v1/ or /v1beta/: the request URL again, behind a proxy that rewrote
// the Host). Control characters are removed and the values cut.
func ReadAttribution(header http.Header, requestHost string, titleHeaders, refererHeaders []string) Attribution {
	var a Attribution
	if header == nil {
		return a
	}
	for _, h := range titleHeaders {
		if v := clean(header.Get(h)); v != "" {
			a.Title = cut(v, MaxAppTitleBytes)
			break
		}
	}
	for _, h := range refererHeaders {
		v := clean(header.Get(h))
		if v == "" {
			continue
		}
		if r, ok := refererOrigin(v); ok {
			if !r.api && !sameHost(r.host, requestHost) && !sameHost(r.host, header.Get("X-Forwarded-Host")) {
				a.Referer = cut(r.origin, MaxAppRefererBytes)
			}
			break
		}
	}
	return a
}

type origin struct {
	origin, host string
	// api: the path is an API address (/v1/..., /v1beta/...).
	api bool
}

// refererOrigin is scheme://host[:port] of a URL; ok false when v is not a
// URL with a host.
func refererOrigin(v string) (origin, bool) {
	u, err := url.Parse(v)
	if err != nil || u.Scheme == "" || u.Host == "" {
		return origin{}, false
	}
	host := strings.ToLower(u.Host)
	p := strings.ToLower(u.Path)
	api := p == "/v1" || strings.HasPrefix(p, "/v1/") || strings.HasPrefix(p, "/v1beta/") || strings.HasPrefix(p, "/v1alpha/")
	return origin{origin: strings.ToLower(u.Scheme) + "://" + host, host: host, api: api}, true
}

// sameHost compares two hosts, with or without a port: a referer naming the
// gateway's address on any port is the gateway.
func sameHost(a, b string) bool {
	b = strings.ToLower(strings.TrimSpace(strings.Split(b, ",")[0]))
	if a == "" || b == "" {
		return false
	}
	if a == b {
		return true
	}
	return hostOnly(a) == hostOnly(b)
}

func hostOnly(h string) string {
	if host, _, err := net.SplitHostPort(h); err == nil {
		return strings.Trim(host, "[]")
	}
	return strings.Trim(h, "[]")
}

// clean removes control characters and trims.
func clean(s string) string {
	if strings.IndexFunc(s, unicode.IsControl) >= 0 {
		s = strings.Map(func(r rune) rune {
			if unicode.IsControl(r) {
				return -1
			}
			return r
		}, s)
	}
	return strings.TrimSpace(s)
}

// RefererHost is the host of a stored referer (scheme://host), "" when none.
func RefererHost(referer string) string {
	if i := strings.Index(referer, "://"); i >= 0 {
		return hostOnly(referer[i+3:])
	}
	return ""
}
