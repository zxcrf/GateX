//go:build unit

package gatex

import (
	"context"
	"io"
	"net/http/httptest"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"

	"github.com/Wei-Shaw/sub2api/internal/gatex/live"
	"github.com/Wei-Shaw/sub2api/internal/gatex/reqlog"
	servermiddleware "github.com/Wei-Shaw/sub2api/internal/server/middleware"
	"github.com/Wei-Shaw/sub2api/internal/service"
)

// The live tracker's tap is installed with no other feature on, sees the
// request while the chain runs (with what the handler noted), and lets the
// answer through unchanged.
func TestLiveTapTracksTheChain(t *testing.T) {
	servermiddleware.SetGatexGatewayTap(nil)
	t.Cleanup(func() { servermiddleware.SetGatexGatewayTap(nil) })
	m := requestLogModule(reqlog.DefaultConfig(), io.Discard)
	m.live = live.NewTracker()
	m.liveCluster = live.NewCluster(m.live, nil, m.log)
	m.startLive()
	m.startRequestLog()
	require.True(t, servermiddleware.GatexGatewayTapInstalled())

	gin.SetMode(gin.TestMode)
	r := gin.New()
	r.Use(servermiddleware.GatexGatewayTap(servermiddleware.ClientRequestID()))
	var during []live.Request
	r.POST("/v1/chat/completions", func(c *gin.Context) {
		service.NoteGatexLiveRequest(c, "deepseek-v4", true)
		service.NoteGatexLiveAccount(c, 7)
		during = m.liveCluster.Collect(context.Background()).Requests
		c.String(200, "ok")
	})
	w := httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest("POST", "/v1/chat/completions", nil))
	require.Equal(t, 200, w.Code)
	require.Equal(t, "ok", w.Body.String())

	require.Len(t, during, 1)
	got := during[0]
	require.Equal(t, "deepseek-v4", got.Model)
	require.True(t, got.Stream)
	require.EqualValues(t, 7, got.AccountID)
	require.Equal(t, "/v1/chat/completions", got.Path)
	require.Equal(t, m.liveCluster.Instance(), got.Instance)
	require.Zero(t, m.live.Len(), "the request leaves the tracker when the chain returns")

	m.Stop(context.Background())
}
