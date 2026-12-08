package web

import (
	"log"
	"net/http"
	"regexp"
	"strings"
	"sync"

	"github.com/spf13/viper"
)

// ContextPathKey is the URL prefix the GateX app is served under (config.yaml gatex.context_path,
// env GATEX_CONTEXT_PATH). Default "/gatex"; "/" serves it at the root as before. Only the app's
// pages and files move: the LLM API (/v1, /v1beta, ...), /api/v1, /health and /console stay where
// they are. Read once from the process-wide viper that config.Load populates.
const ContextPathKey = "gatex.context_path"

// DefaultContextPath is used when gatex.context_path is empty or invalid.
const DefaultContextPath = "/gatex"

// ContextPathPlaceholder is the base the GateX app is built with (gatex-web vite.config.ts); the
// server replaces it with the context path (plus "/") in the app's files when it starts.
const ContextPathPlaceholder = "/__GATEX_BASE__/"

var contextPathSegment = regexp.MustCompile(`^[A-Za-z0-9._~-]+$`)

// reservedContextRoots are first segments the server already answers itself.
var reservedContextRoots = map[string]bool{
	"api": true, "v1": true, "v1beta": true, "backend-api": true, "antigravity": true, "setup": true,
	"health": true, "models": true, "responses": true, "chat": true, "embeddings": true, "messages": true,
	"alpha": true, "web_search": true, "x_search": true, "tts": true, "stt": true, "realtime": true,
	"custom-voices": true, "console": true, ".well-known": true, "assets": true,
}

// NormalizeContextPath turns a configured value into "/" or "/a/b" (leading slash, no trailing
// slash). Empty means the default. Segments are limited to unreserved URL characters, "." and ".."
// are refused, and the first segment must not be a path the server already answers.
func NormalizeContextPath(raw string) (string, bool) {
	v := strings.TrimSpace(raw)
	if v == "" {
		return DefaultContextPath, true
	}
	v = "/" + strings.Trim(v, "/")
	if v == "/" {
		return "/", true
	}
	segs := strings.Split(strings.TrimPrefix(v, "/"), "/")
	for _, s := range segs {
		if s == "." || s == ".." || !contextPathSegment.MatchString(s) {
			return "", false
		}
	}
	if reservedContextRoots[strings.ToLower(segs[0])] {
		return "", false
	}
	return v, true
}

var (
	contextPathOnce sync.Once
	contextPath     string
)

// ContextPath is the configured app prefix ("/" or "/gatex"), read and checked once. An invalid
// value is logged and the default is used.
func ContextPath() string {
	contextPathOnce.Do(func() {
		raw := viper.GetString(ContextPathKey)
		cp, ok := NormalizeContextPath(raw)
		if !ok {
			log.Printf("Warning: %s=%q is not a usable path; serving the GateX app under %s", ContextPathKey, raw, DefaultContextPath)
			cp = DefaultContextPath
		}
		contextPath = cp
	})
	return contextPath
}

// WithContextPathAPI lets the app's API calls also arrive under the context path:
// "<context path>/api/..." is handled as "/api/...", so a reverse proxy can forward only the
// context path (and /v1 for the LLM API). "/api/..." keeps working.
func WithContextPathAPI(next http.Handler) http.Handler {
	return withContextPathAPI(ContextPath(), next)
}

func withContextPathAPI(cp string, next http.Handler) http.Handler {
	if cp == "/" {
		return next
	}
	prefix := cp + "/api/"
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !strings.HasPrefix(r.URL.Path, prefix) {
			next.ServeHTTP(w, r)
			return
		}
		r2 := r.Clone(r.Context())
		r2.URL.Path = strings.TrimPrefix(r.URL.Path, cp)
		if r.URL.RawPath != "" {
			r2.URL.RawPath = strings.TrimPrefix(r.URL.RawPath, cp)
		}
		r2.RequestURI = r2.URL.RequestURI()
		next.ServeHTTP(w, r2)
	})
}
