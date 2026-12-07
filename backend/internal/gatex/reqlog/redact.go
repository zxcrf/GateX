package reqlog

import (
	"mime"
	"net/http"
	"sort"
	"strings"
	"unicode/utf8"

	servermiddleware "github.com/Wei-Shaw/sub2api/internal/server/middleware"
)

// Header allowlists. Only these names are ever written; everything else,
// credentials included, is dropped.
var (
	requestHeaderAllow = map[string]struct{}{
		"content-type":      {},
		"accept":            {},
		"user-agent":        {},
		"anthropic-version": {},
		"anthropic-beta":    {},
		"openai-beta":       {},
	}
	responseHeaderAllow = map[string]struct{}{
		"content-type":        {},
		"request-id":          {},
		"x-request-id":        {},
		"x-client-request-id": {},
	}
)

// Bounds of the stored metadata. Whatever a client sends, a document carries at
// most these bytes of path and headers, and they are charged to the in-flight
// budget like the bodies.
const (
	requestHeaderAllowPrefix = "x-stainless-"
	maxPrefixHeaders         = 16  // x-stainless-* headers kept per request
	maxHeaderNameBytes       = 64  // longer names are dropped
	maxHeaderValueBytes      = 256 // longer values are cut
	maxPathBytes             = 2 << 10
)

// bodyDeniedRoutes are the route templates whose bodies are never stored,
// whatever their type: only metadata, with body_omitted_reason=route. The Live
// (WebRTC) call setup exchanges SDP, and SDP carries ICE credentials. The
// fixed-path passthrough routes (gatex.fixed_passthrough) carry base64 images
// and audio that are only forwarded, never read: their calls are recorded,
// their bodies are not.
var bodyDeniedRoutes = map[string]struct{}{
	"/v1/live":                          {},
	"/live":                             {},
	"/backend-api/codex/realtime/calls": {},
}

func bodyDeniedRoute(fullPath string) bool {
	_, ok := bodyDeniedRoutes[fullPath]
	return ok || servermiddleware.IsGatexFixedPassthroughPath(fullPath)
}

// cutText bounds s to n bytes without splitting a rune.
func cutText(s string, n int) (string, bool) {
	if len(s) <= n {
		return s, false
	}
	return strings.ToValidUTF8(s[:n], ""), true
}

// sensitiveHeaderName reports names that are never written even when an
// allowlist entry or prefix matches them.
func sensitiveHeaderName(lower string) bool {
	for _, s := range [...]string{"key", "token", "secret", "auth", "cookie", "password", "credential", "session"} {
		if strings.Contains(lower, s) {
			return true
		}
	}
	return false
}

func requestHeaderAllowed(lower string) bool {
	if sensitiveHeaderName(lower) {
		return false
	}
	if _, ok := requestHeaderAllow[lower]; ok {
		return true
	}
	return strings.HasPrefix(lower, requestHeaderAllowPrefix)
}

func responseHeaderAllowed(lower string) bool {
	if sensitiveHeaderName(lower) {
		return false
	}
	_, ok := responseHeaderAllow[lower]
	return ok
}

// redactHeaders returns the allowlisted headers of h with lower-case names and
// the bytes they hold. The result is bounded: fixed names plus at most
// maxPrefixHeaders x-stainless-* headers (the first in name order), each value
// cut to maxHeaderValueBytes.
func redactHeaders(h http.Header, allowed func(lower string) bool) (out map[string]string, size int) {
	var prefixed []string
	for name, values := range h {
		if len(values) == 0 || len(name) > maxHeaderNameBytes {
			continue
		}
		lower := strings.ToLower(name)
		if !allowed(lower) {
			continue
		}
		if strings.HasPrefix(lower, requestHeaderAllowPrefix) {
			prefixed = append(prefixed, name)
			continue
		}
		if out == nil {
			out = make(map[string]string, 8)
		}
		out[lower] = headerValue(values)
		size += len(lower) + len(out[lower])
	}
	if len(prefixed) > maxPrefixHeaders {
		sort.Strings(prefixed)
		prefixed = prefixed[:maxPrefixHeaders]
	}
	for _, name := range prefixed {
		if out == nil {
			out = make(map[string]string, len(prefixed))
		}
		lower := strings.ToLower(name)
		out[lower] = headerValue(h[name])
		size += len(lower) + len(out[lower])
	}
	return out, size
}

// FilterStoredHeaders applies the write-side allowlist and bounds to headers
// read back from a stored document (response selects the response allowlist).
// A document written by this package already satisfies them; this keeps a
// document that reached the index any other way from leaking a credential.
// The result is never nil.
func FilterStoredHeaders(stored map[string]string, response bool) map[string]string {
	allowed := requestHeaderAllowed
	if response {
		allowed = responseHeaderAllowed
	}
	h := make(http.Header, len(stored))
	for name, value := range stored {
		h[name] = []string{value}
	}
	out, _ := redactHeaders(h, allowed)
	if out == nil {
		out = map[string]string{}
	}
	return out
}

func headerValue(values []string) string {
	v, _ := cutText(values[0], maxHeaderValueBytes)
	for _, more := range values[1:] {
		if len(v) >= maxHeaderValueBytes {
			break
		}
		more, _ = cutText(more, maxHeaderValueBytes)
		v, _ = cutText(v+", "+more, maxHeaderValueBytes)
	}
	return v
}

// Body classes by declared content type.
const (
	bodyUnknown   = iota // no or unrecognised type: captured, kept only if valid UTF-8
	bodyText             // captured
	bodyBinary           // omitted
	bodyMultipart        // omitted
)

// Reasons a body is absent from a document.
const (
	omitBinary    = "binary"
	omitMultipart = "multipart"
	omitBudget    = "budget"
	omitRoute     = "route"
	// omitTooLarge: the document could not be made to fit maxDocumentBytes
	// (only its metadata would be larger).
	omitTooLarge = "too_large"
	// omitGuardStrictRedacted: the policy's retention mode is strict_redacted,
	// which promises the audit trail holds no input text at all, so the request
	// body is not read (captureRequestBody).
	omitGuardStrictRedacted = "guard_strict_redacted"
)

// classifyContentType maps a Content-Type value to a body class.
func classifyContentType(contentType string) int {
	contentType = strings.TrimSpace(contentType)
	if contentType == "" {
		return bodyUnknown
	}
	mediaType, _, err := mime.ParseMediaType(contentType)
	if err != nil {
		mediaType, _, _ = strings.Cut(contentType, ";")
	}
	mediaType = strings.ToLower(strings.TrimSpace(mediaType))
	switch {
	case strings.HasPrefix(mediaType, "multipart/"):
		return bodyMultipart
	case strings.HasPrefix(mediaType, "text/"),
		mediaType == "application/json",
		mediaType == "application/x-ndjson",
		mediaType == "application/xml",
		mediaType == "application/x-www-form-urlencoded",
		strings.HasSuffix(mediaType, "+json"),
		strings.HasSuffix(mediaType, "+xml"):
		return bodyText
	case strings.HasPrefix(mediaType, "image/"),
		strings.HasPrefix(mediaType, "audio/"),
		strings.HasPrefix(mediaType, "video/"),
		strings.HasPrefix(mediaType, "font/"),
		mediaType == "application/octet-stream",
		mediaType == "application/pdf",
		mediaType == "application/zip",
		mediaType == "application/gzip",
		mediaType == "application/protobuf",
		mediaType == "application/x-protobuf",
		strings.HasPrefix(mediaType, "application/grpc"):
		return bodyBinary
	}
	return bodyUnknown
}

// isEventStream reports a server-sent-events content type.
func isEventStream(contentType string) bool {
	mediaType, _, _ := strings.Cut(contentType, ";")
	return strings.EqualFold(strings.TrimSpace(mediaType), "text/event-stream")
}

// textHead returns the part of b that is text (a slice of b, not a copy). A cut
// may have split the last rune: when cut is set the incomplete tail is
// trimmed. ok is false when b is not UTF-8 text.
func textHead(b []byte, cut bool) ([]byte, bool) {
	if cut {
		for i := 0; i < utf8.UTFMax-1 && len(b) > 0; i++ {
			r, size := utf8.DecodeLastRune(b)
			if r != utf8.RuneError || size != 1 {
				break
			}
			b = b[:len(b)-1]
		}
	}
	if !utf8.Valid(b) {
		return nil, false
	}
	return b, true
}

// textTail is textHead for a window that may start inside a rune.
func textTail(b []byte) ([]byte, bool) {
	for i := 0; i < utf8.UTFMax-1 && len(b) > 0 && !utf8.RuneStart(b[0]); i++ {
		b = b[1:]
	}
	return textHead(b, true)
}
