package handler

import (
	"github.com/Wei-Shaw/sub2api/internal/server/lifecycle"

	coderws "github.com/coder/websocket"
)

// wsShutdownDeadlineReason is the close reason of a WebSocket session still
// open when the graceful shutdown timeout expires.
const wsShutdownDeadlineReason = "gateway restarting; please reconnect"

// closeWSAtShutdownDeadline closes conn with 1012 (service restart) if the
// session is still running when the graceful shutdown timeout expires, so the
// client gets a close frame instead of a cut TCP connection. Defer the returned
// function right after Accept.
func closeWSAtShutdownDeadline(conn *coderws.Conn) (unregister func()) {
	if conn == nil {
		return func() {}
	}
	return lifecycle.Default().OnForceWebSocket(func() {
		_ = conn.Close(coderws.StatusServiceRestart, wsShutdownDeadlineReason)
	})
}
