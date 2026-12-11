package service

import (
	"net/textproto"
	"sync/atomic"

	"github.com/gin-gonic/gin"
)

// GATEX-HOOK: the client session headers GateX reads after upstream's own.
//
// usage_logs.session_id is the conversation identifier the client sent
// (ExtractClientSessionID: session_id, X-Session-Id, X-Conversation-ID,
// X-Claude-Code-Session-Id, ...). GateX's call lists (调用明细) find a
// conversation's turns by it. Clients outside upstream's list name their
// conversation, or themselves, with other headers: these are read when none of
// upstream's is present, in order, and the first valid value wins (the same
// sanitizing as upstream's). Like upstream's, the value feeds only the persisted
// session_id: never routing, sticky sessions or prompt caching.
//
// The list is configuration (gatex.session_headers, internal/gatex/wire.go);
// until it is set, or after SetGatexSessionHeaders(nil), the defaults apply.

// DefaultGatexSessionHeaders are read when the configuration names none:
// Open WebUI's chat id (sent with its forwarded user-info headers) and the
// generic client id headers.
var DefaultGatexSessionHeaders = []string{"X-OpenWebUI-Chat-Id", "X-Client-Id", "Client-Id"}

var gatexSessionHeaders atomic.Pointer[[]string]

// SetGatexSessionHeaders replaces the headers read after upstream's; nil
// restores DefaultGatexSessionHeaders, an empty slice reads none. The names are
// expected valid (internal/gatex validates the configuration).
func SetGatexSessionHeaders(names []string) {
	if names == nil {
		gatexSessionHeaders.Store(nil)
		return
	}
	out := make([]string, 0, len(names))
	for _, n := range names {
		out = append(out, textproto.CanonicalMIMEHeaderKey(n))
	}
	gatexSessionHeaders.Store(&out)
}

// GatexSessionHeaders returns the headers in use, in the order they are read.
func GatexSessionHeaders() []string {
	if p := gatexSessionHeaders.Load(); p != nil {
		return append([]string(nil), (*p)...)
	}
	return append([]string(nil), DefaultGatexSessionHeaders...)
}

// gatexClientSessionID is the session identifier of the first GateX header
// that carries a valid one; "" when none does.
func gatexClientSessionID(c *gin.Context) string {
	names := DefaultGatexSessionHeaders
	if p := gatexSessionHeaders.Load(); p != nil {
		names = *p
	}
	for _, name := range names {
		if v := sanitizeSessionID(c.GetHeader(name)); v != "" {
			return v
		}
	}
	return ""
}
