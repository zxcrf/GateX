//go:build unit

package service

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func TestGatexSessionHeaders_DefaultsAfterUpstream(t *testing.T) {
	t.Cleanup(func() { SetGatexSessionHeaders(nil) })
	SetGatexSessionHeaders(nil)

	// Upstream's explicit session headers win over every GateX header.
	c := newSessionHeaderContext(t, map[string]string{"X-Session-Id": "sess-1", "X-Client-Id": "client-1", "X-OpenWebUI-Chat-Id": "chat-1"})
	require.Equal(t, "sess-1", ExtractClientSessionID(c))

	// Without them the GateX defaults are read, in order.
	c = newSessionHeaderContext(t, map[string]string{"X-Client-Id": "client-1", "X-OpenWebUI-Chat-Id": "chat-1"})
	require.Equal(t, "chat-1", ExtractClientSessionID(c))
	c = newSessionHeaderContext(t, map[string]string{"x-client-id": " client-1 ", "Client-Id": "client-2"})
	require.Equal(t, "client-1", ExtractClientSessionID(c))
	c = newSessionHeaderContext(t, map[string]string{"client-id": "client-2"})
	require.Equal(t, "client-2", ExtractClientSessionID(c))

	// An invalid value is skipped like upstream's: the next header is read.
	c = newSessionHeaderContext(t, map[string]string{"X-Client-Id": "bad\x00id", "Client-Id": "client-2"})
	require.Equal(t, "client-2", ExtractClientSessionID(c))

	c = newSessionHeaderContext(t, map[string]string{"X-Unrelated": "x"})
	require.Equal(t, "", ExtractClientSessionID(c))
}

func TestGatexSessionHeaders_Configured(t *testing.T) {
	t.Cleanup(func() { SetGatexSessionHeaders(nil) })

	SetGatexSessionHeaders([]string{"x-thread-id", "X-Client-Id"})
	require.Equal(t, []string{"X-Thread-Id", "X-Client-Id"}, GatexSessionHeaders())
	c := newSessionHeaderContext(t, map[string]string{"X-Thread-Id": "thread-1", "X-Client-Id": "client-1"})
	require.Equal(t, "thread-1", ExtractClientSessionID(c))
	// The defaults are replaced, not extended.
	c = newSessionHeaderContext(t, map[string]string{"X-OpenWebUI-Chat-Id": "chat-1"})
	require.Equal(t, "", ExtractClientSessionID(c))

	// An empty list reads none of GateX's; upstream's still work.
	SetGatexSessionHeaders([]string{})
	c = newSessionHeaderContext(t, map[string]string{"X-Client-Id": "client-1"})
	require.Equal(t, "", ExtractClientSessionID(c))
	c = newSessionHeaderContext(t, map[string]string{"session_id": "s-1"})
	require.Equal(t, "s-1", ExtractClientSessionID(c))

	SetGatexSessionHeaders(nil)
	require.Equal(t, DefaultGatexSessionHeaders, GatexSessionHeaders())
}
