package middleware

import (
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"

	"github.com/Wei-Shaw/sub2api/internal/pkg/httputil"
	"github.com/Wei-Shaw/sub2api/internal/service"
)

func gatexCompositeModelCtx(platform string, body []byte, buffered, resolved bool) *gin.Context {
	gin.SetMode(gin.TestMode)
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest("POST", "/v1/embeddings", strings.NewReader(string(body)))
	if buffered {
		c.Request.Body = httputil.NewPrereadBody(body)
	}
	if resolved {
		c.Request = c.Request.WithContext(service.WithResolvedTargetPlatform(c.Request.Context(), service.PlatformGemini))
	}
	gid := int64(2)
	c.Set(string(ContextKeyAPIKey), &service.APIKey{ID: 3, GroupID: &gid, Group: &service.Group{ID: gid, Platform: platform}})
	return c
}

func TestGatexCompositeModelUnreadable(t *testing.T) {
	for _, tc := range []struct {
		body string
		want bool
	}{
		{``, true},
		{`not json{`, true},
		{`{"input":"x"}`, true},
		{`{"model":"","input":"x"}`, true},
		{`{"model":"  "}`, true},
		{`{"model":123}`, true},
		{`{"model":null}`, true},
		{`{"model":"e2e1206-bge-m3","input":"x"}`, false},
	} {
		c := gatexCompositeModelCtx(service.PlatformComposite, []byte(tc.body), true, false)
		require.Equal(t, tc.want, GatexCompositeModelUnreadable(c), "body %q", tc.body)
	}
}

// Only an unresolved composite call with a buffered body is let through; any
// other call keeps the gate's answer.
func TestGatexCompositeModelUnreadableOnlyForUnresolvedCompositeCalls(t *testing.T) {
	noModel := []byte(`{"input":"x"}`)
	require.False(t, GatexCompositeModelUnreadable(gatexCompositeModelCtx(service.PlatformOpenAI, noModel, true, false)), "not composite")
	require.False(t, GatexCompositeModelUnreadable(gatexCompositeModelCtx(service.PlatformAnthropic, noModel, true, false)), "not composite")
	require.False(t, GatexCompositeModelUnreadable(gatexCompositeModelCtx(service.PlatformComposite, noModel, true, true)), "resolved")
	require.False(t, GatexCompositeModelUnreadable(gatexCompositeModelCtx(service.PlatformComposite, noModel, false, false)), "body not buffered")

	gin.SetMode(gin.TestMode)
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest("POST", "/v1/embeddings", nil)
	require.False(t, GatexCompositeModelUnreadable(c), "no API key")
	require.False(t, GatexCompositeModelUnreadable(nil))
}
