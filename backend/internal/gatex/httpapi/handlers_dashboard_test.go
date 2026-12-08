//go:build unit

package httpapi

import (
	"context"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

// The granularity of every trend read: day by default, hour or minute; anything
// else is a 400 before any read.
func TestQueryGranularity(t *testing.T) {
	gin.SetMode(gin.TestMode)
	for raw, want := range map[string]string{"": "day", "day": "day", "hour": "hour", "minute": "minute"} {
		c, _ := gin.CreateTestContext(httptest.NewRecorder())
		c.Request = httptest.NewRequest(http.MethodGet, "/x?granularity="+raw, nil)
		got, ok := queryGranularity(c)
		require.True(t, ok, raw)
		require.Equal(t, want, got, raw)
	}
	for _, raw := range []string{"week", "Minute", "second"} {
		w := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(w)
		c.Request = httptest.NewRequest(http.MethodGet, "/x?granularity="+raw, nil)
		_, ok := queryGranularity(c)
		require.False(t, ok, raw)
		require.Equal(t, http.StatusBadRequest, w.Code, raw)
	}
}

// The load of a cached dashboard answer is shared by concurrent callers, so it
// must not die with the first caller's request.
func TestDashboardServeLoadSurvivesCallerCancel(t *testing.T) {
	gin.SetMode(gin.TestMode)
	a := &API{}

	type ctxKey struct{}
	reqCtx, cancel := context.WithCancel(context.WithValue(context.Background(), ctxKey{}, "kept"))
	cancel() // the first caller is already gone

	started, release := make(chan struct{}), make(chan struct{})
	var seen struct {
		err   error
		value any
	}
	var wg sync.WaitGroup
	serve := func(ctx context.Context, load func(context.Context) (any, error)) *httptest.ResponseRecorder {
		w := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(w)
		c.Request = httptest.NewRequest(http.MethodGet, "/x", nil).WithContext(ctx)
		a.dashboardServe(c, "k", load)
		return w
	}

	var first, second *httptest.ResponseRecorder
	wg.Add(2)
	go func() {
		defer wg.Done()
		first = serve(reqCtx, func(ctx context.Context) (any, error) {
			seen.err, seen.value = ctx.Err(), ctx.Value(ctxKey{})
			close(started)
			<-release
			return gin.H{"ok": true}, nil
		})
	}()
	<-started
	go func() {
		defer wg.Done()
		// A live caller joins the same flight and gets its result.
		second = serve(context.Background(), func(context.Context) (any, error) {
			t.Error("the second caller must share the first load")
			return nil, nil
		})
	}()
	close(release)
	wg.Wait()

	require.NoError(t, seen.err, "the load context is not cancelled with the caller")
	require.Equal(t, "kept", seen.value, "context values are kept")
	require.Equal(t, 200, first.Code)
	require.Equal(t, 200, second.Code, second.Body.String())
}
