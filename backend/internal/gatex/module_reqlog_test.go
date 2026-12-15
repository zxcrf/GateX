//go:build unit

package gatex

import (
	"context"
	"database/sql"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"

	"github.com/Wei-Shaw/sub2api/internal/gatex/reqlog"
	servermiddleware "github.com/Wei-Shaw/sub2api/internal/server/middleware"
)

type syncWriter struct {
	mu sync.Mutex
	sb strings.Builder
}

func (w *syncWriter) Write(p []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.sb.Write(p)
}

func (w *syncWriter) String() string {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.sb.String()
}

func samePointer(a, b gin.HandlerFunc) bool {
	return reflect.ValueOf(a).Pointer() == reflect.ValueOf(b).Pointer()
}

// requestLogModule is a module with only what startRequestLog needs.
func requestLogModule(cfg reqlog.Config, logs io.Writer) *Module {
	done := make(chan struct{})
	close(done)
	log := slog.New(slog.NewTextHandler(logs, nil))
	return &Module{opt: Options{RequestLog: cfg}, log: log, done: done}
}

func TestRequestLogOffInstallsNothing(t *testing.T) {
	servermiddleware.SetGatexGatewayTap(nil)
	inner := servermiddleware.ClientRequestID()

	// Disabled (the default): no tap, the chain gets the very same middleware.
	logs := &syncWriter{}
	m := requestLogModule(reqlog.DefaultConfig(), logs)
	m.startRequestLog()
	require.Nil(t, m.reqlog)
	require.False(t, servermiddleware.GatexGatewayTapInstalled())
	require.True(t, samePointer(inner, servermiddleware.GatexGatewayTap(inner)))
	_, ok := m.RequestLogStats()
	require.False(t, ok)
	require.Empty(t, logs.String())
	m.Stop(context.Background())

	// Enabled but unusable: an error is logged and the feature stays off.
	for _, url := range []string{"", "not a url", "https://user:SECRET@es.internal:9200"} {
		logs := &syncWriter{}
		cfg := reqlog.DefaultConfig()
		cfg.Enabled = true
		cfg.ES.URL = url
		cfg.ES.Password = "SECRET"
		m := requestLogModule(cfg, logs)
		m.startRequestLog()
		require.Nil(t, m.reqlog, url)
		require.False(t, servermiddleware.GatexGatewayTapInstalled(), url)
		require.True(t, samePointer(inner, servermiddleware.GatexGatewayTap(inner)), url)
		require.Contains(t, logs.String(), "level=ERROR", url)
		require.Contains(t, logs.String(), "stays off", url)
		require.NotContains(t, logs.String(), "SECRET", url)
		m.Stop(context.Background())
	}
}

func TestRequestLogOnInstallsTapAndStopRemovesIt(t *testing.T) {
	servermiddleware.SetGatexGatewayTap(nil)
	es := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, r.Body)
		_, _ = w.Write([]byte(`{"acknowledged":true,"errors":false,"items":[]}`))
	}))
	defer es.Close()

	cfg := reqlog.DefaultConfig()
	cfg.Enabled = true
	cfg.ES.URL = es.URL
	m := requestLogModule(cfg, io.Discard)
	m.startRequestLog()
	t.Cleanup(func() { servermiddleware.SetGatexGatewayTap(nil) })
	require.NotNil(t, m.reqlog)
	require.True(t, servermiddleware.GatexGatewayTapInstalled())
	inner := servermiddleware.ClientRequestID()
	require.False(t, samePointer(inner, servermiddleware.GatexGatewayTap(inner)))
	_, ok := m.RequestLogStats()
	require.True(t, ok)

	start := time.Now()
	ctx, cancel := context.WithTimeout(context.Background(), closeTimeout)
	defer cancel()
	m.Stop(ctx)
	require.Less(t, time.Since(start), 5*time.Second)
	require.False(t, servermiddleware.GatexGatewayTapInstalled())
	require.True(t, samePointer(inner, servermiddleware.GatexGatewayTap(inner)))
	m.Stop(ctx) // idempotent
}

// TestResponseTapRunsWithoutRequestLog: with a database, the call lists' rows
// (response id, status, client aborted) are recorded whatever the request log
// does: the bodiless tap is installed while it is off, and Stop removes it.
func TestResponseTapRunsWithoutRequestLog(t *testing.T) {
	servermiddleware.SetGatexGatewayTap(nil)
	t.Cleanup(func() { servermiddleware.SetGatexGatewayTap(nil) })
	// Never connected: nothing goes through the gateway in this test.
	db, err := sql.Open("postgres", "postgres://nobody@127.0.0.1:1/none?sslmode=disable")
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })

	m := requestLogModule(reqlog.DefaultConfig(), io.Discard)
	m.deps.DB = db
	m.startResponses(context.Background())
	m.startRequestLog()
	require.Nil(t, m.reqlog)
	require.NotNil(t, m.responses)
	require.True(t, servermiddleware.GatexGatewayTapInstalled())
	inner := servermiddleware.ClientRequestID()
	require.False(t, samePointer(inner, servermiddleware.GatexGatewayTap(inner)))
	_, ok := m.RequestLogStats()
	require.False(t, ok, "the request log itself stays off")

	ctx, cancel := context.WithTimeout(context.Background(), closeTimeout)
	defer cancel()
	m.Stop(ctx)
	require.False(t, servermiddleware.GatexGatewayTapInstalled())
	require.True(t, samePointer(inner, servermiddleware.GatexGatewayTap(inner)))
	m.Stop(ctx) // idempotent
}
