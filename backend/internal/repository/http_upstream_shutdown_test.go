package repository

import (
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/server/lifecycle"
	"github.com/stretchr/testify/require"
)

// doUpstreamRequest hands the body to the shutdown coordinator: at the shutdown
// deadline a streaming body blocked on the network fails its read with
// lifecycle.ErrShuttingDown (not context.Canceled, which the streaming loops
// take for a client that went away), and new attempts are refused.
func TestDoUpstreamRequest_ShutdownDeadlineEndsStreamingBody(t *testing.T) {
	lc := lifecycle.New()
	t.Cleanup(lifecycle.SetDefaultForTest(lc))

	release := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = io.WriteString(w, "data: first\n\n")
		if f, ok := w.(http.Flusher); ok {
			f.Flush()
		}
		select {
		case <-r.Context().Done():
		case <-release:
		}
	}))
	t.Cleanup(srv.Close)
	t.Cleanup(func() { close(release) })

	req, err := http.NewRequest(http.MethodPost, srv.URL, strings.NewReader("{}"))
	require.NoError(t, err)
	resp, err := doUpstreamRequest(srv.Client(), req)
	require.NoError(t, err)
	require.Equal(t, int64(1), lc.Stats().UpstreamStreams)

	buf := make([]byte, 64)
	n, err := resp.Body.Read(buf)
	require.NoError(t, err)
	require.Equal(t, "data: first\n\n", string(buf[:n]))

	readErr := make(chan error, 1)
	go func() {
		_, err := resp.Body.Read(buf) // blocks: the upstream sends nothing more
		readErr <- err
	}()
	time.Sleep(50 * time.Millisecond)
	res := lc.Force()
	require.Equal(t, 1, res.UpstreamStreams)
	select {
	case err := <-readErr:
		require.True(t, errors.Is(err, lifecycle.ErrShuttingDown), "got %v", err)
	case <-time.After(5 * time.Second):
		t.Fatal("the blocked read was not ended by the shutdown deadline")
	}
	require.NoError(t, resp.Body.Close())
	require.Zero(t, lc.Stats().UpstreamStreams)

	// Past the deadline new upstream attempts are refused.
	req2, err := http.NewRequest(http.MethodPost, srv.URL, strings.NewReader("{}"))
	require.NoError(t, err)
	resp2, err := doUpstreamRequest(srv.Client(), req2)
	require.Nil(t, resp2)
	require.ErrorIs(t, err, lifecycle.ErrShuttingDown)
}

// Before the deadline the wrapper is transparent and bodies are counted until
// closed.
func TestDoUpstreamRequest_BodyCountedUntilClosed(t *testing.T) {
	lc := lifecycle.New()
	t.Cleanup(lifecycle.SetDefaultForTest(lc))
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, `{"ok":true}`)
	}))
	t.Cleanup(srv.Close)

	req, err := http.NewRequest(http.MethodGet, srv.URL, nil)
	require.NoError(t, err)
	resp, err := doUpstreamRequest(srv.Client(), req)
	require.NoError(t, err)
	require.Equal(t, int64(1), lc.Stats().UpstreamStreams)
	body, err := io.ReadAll(resp.Body)
	require.NoError(t, err)
	require.JSONEq(t, `{"ok":true}`, string(body))
	require.NoError(t, resp.Body.Close())
	require.NoError(t, resp.Body.Close(), "double close is harmless")
	require.Zero(t, lc.Stats().UpstreamStreams)
	require.Zero(t, lc.Force().UpstreamStreams, "a closed body is not forced")
}
