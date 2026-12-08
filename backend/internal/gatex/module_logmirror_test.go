//go:build unit

package gatex

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"

	"github.com/Wei-Shaw/sub2api/internal/gatex/logmirror"
	"github.com/Wei-Shaw/sub2api/internal/gatex/reqlog"
	servermiddleware "github.com/Wei-Shaw/sub2api/internal/server/middleware"
)

// The log mirror's tap is installed while the mirror is off (the console can
// switch it on), composed with the request log's when both run, and Stop
// removes it.
func TestLogMirrorTapComposition(t *testing.T) {
	servermiddleware.SetGatexGatewayTap(nil)
	t.Cleanup(func() { servermiddleware.SetGatexGatewayTap(nil) })
	es := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, r.Body)
		_, _ = w.Write([]byte(`{"acknowledged":true,"errors":false,"items":[]}`))
	}))
	defer es.Close()

	// Mirror only (off).
	m := requestLogModule(reqlog.DefaultConfig(), io.Discard)
	m.logMirror = logmirror.New(logmirror.DefaultConfig(), nil, m.log)
	m.startLogMirror(context.Background())
	m.startRequestLog()
	require.True(t, servermiddleware.GatexGatewayTapInstalled())
	inner := servermiddleware.ClientRequestID()
	require.False(t, samePointer(inner, servermiddleware.GatexGatewayTap(inner)))
	m.Stop(context.Background())
	require.False(t, servermiddleware.GatexGatewayTapInstalled())

	// Both: one request through the composed chain answers as without them.
	cfg := reqlog.DefaultConfig()
	cfg.Enabled, cfg.ES.URL = true, es.URL
	m = requestLogModule(cfg, io.Discard)
	mc := logmirror.DefaultConfig()
	mc.Enabled, mc.URLs = true, []string{es.URL}
	m.logMirror = logmirror.New(mc, nil, m.log)
	m.startLogMirror(context.Background())
	m.startRequestLog()
	require.NotNil(t, m.reqlog)
	require.True(t, m.logMirror.Active())
	gin.SetMode(gin.TestMode)
	r := gin.New()
	r.Use(servermiddleware.GatexGatewayTap(servermiddleware.ClientRequestID()))
	r.GET("/x", func(c *gin.Context) { c.String(201, "body") })
	w := httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest("GET", "/x", nil))
	require.Equal(t, 201, w.Code)
	require.Equal(t, "body", w.Body.String())
	m.Stop(context.Background())
	require.False(t, servermiddleware.GatexGatewayTapInstalled())
	require.False(t, m.logMirror.Active())
}
