package service

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/server/lifecycle"
	coderws "github.com/coder/websocket"
	"github.com/stretchr/testify/require"
)

// Graceful shutdown of a WebSocket session (v2 passthrough read loop): a session
// waiting for its next turn closes at once with 1012 (service restart); a turn
// in progress finishes first and the session closes when it ends.
func TestReadOpenAIWSClientMessage_ShutdownClosesBetweenTurns(t *testing.T) {
	for _, tc := range []struct {
		name        string
		inTurn      bool
		alreadyDown bool
	}{
		{name: "waiting for the next turn"},
		{name: "shutdown already started", alreadyDown: true},
		{name: "turn in progress", inTurn: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			lc := lifecycle.New()
			t.Cleanup(lifecycle.SetDefaultForTest(lc))
			if tc.alreadyDown {
				lc.BeginShutdown()
			}
			var turnActive atomic.Bool
			turnActive.Store(tc.inTurn)
			turnEnded := make(chan struct{}, 1)
			readStarted := make(chan struct{})
			serverResult := make(chan error, 1)
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				conn, err := coderws.Accept(w, r, nil)
				if err != nil {
					serverResult <- err
					return
				}
				defer func() { _ = conn.CloseNow() }()
				close(readStarted)
				_, _, err = readOpenAIWSClientMessageWithTimeoutStart(
					context.Background(), conn, time.Hour, coderws.StatusNormalClosure, "idle",
					turnEnded, func() bool { return !turnActive.Load() },
				)
				serverResult <- err
			}))
			defer server.Close()

			dialCtx, cancelDial := context.WithTimeout(context.Background(), time.Second)
			clientConn, _, err := coderws.Dial(dialCtx, "ws"+strings.TrimPrefix(server.URL, "http"), nil)
			cancelDial()
			require.NoError(t, err)
			defer func() { _ = clientConn.CloseNow() }()
			<-readStarted

			clientRead := make(chan error, 1)
			go func() {
				readCtx, cancelRead := context.WithTimeout(context.Background(), 5*time.Second)
				defer cancelRead()
				_, _, err := clientConn.Read(readCtx)
				clientRead <- err
			}()
			if !tc.alreadyDown {
				lc.BeginShutdown()
			}
			if tc.inTurn {
				select {
				case err := <-serverResult:
					t.Fatalf("a turn in progress must not be cut: %v", err)
				case <-time.After(200 * time.Millisecond):
				}
				turnActive.Store(false)
				turnEnded <- struct{}{}
			}

			select {
			case err := <-clientRead:
				var clientClose coderws.CloseError
				require.ErrorAs(t, err, &clientClose)
				require.Equal(t, coderws.StatusServiceRestart, clientClose.Code)
				require.Equal(t, openAIWSServiceRestartReason, clientClose.Reason)
			case <-time.After(5 * time.Second):
				t.Fatal("the client did not get a close frame")
			}
			select {
			case serverErr := <-serverResult:
				var closeErr *OpenAIWSClientCloseError
				require.ErrorAs(t, serverErr, &closeErr)
				require.Equal(t, coderws.StatusServiceRestart, closeErr.StatusCode())
				require.ErrorIs(t, serverErr, lifecycle.ErrShuttingDown)
			case <-time.After(2 * time.Second):
				t.Fatal("server read did not return")
			}
		})
	}
}
