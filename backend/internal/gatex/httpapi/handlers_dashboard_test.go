//go:build unit

package httpapi

import (
	"context"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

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

// A load that began before invalidatePrefix must not store what it read: the
// rows changed while it ran, and the answer would stay stale for its whole TTL.
func TestDashboardCacheDropsAnAnswerInvalidatedWhileLoading(t *testing.T) {
	var c dashboardCache
	loads := 0
	v, hit, err := c.get("biz:summary", func() (any, error) {
		loads++
		c.invalidatePrefix("biz:")
		return loads, nil
	})
	require.NoError(t, err)
	require.False(t, hit)
	require.Equal(t, 1, v)

	// Nothing was kept: the next read loads (and this one is stored).
	v, hit, err = c.get("biz:summary", func() (any, error) { loads++; return loads, nil })
	require.NoError(t, err)
	require.False(t, hit)
	require.Equal(t, 2, v)
	_, hit, err = c.get("biz:summary", func() (any, error) { loads++; return loads, nil })
	require.NoError(t, err)
	require.True(t, hit)
	require.Equal(t, 2, loads)
}

// invalidatePrefix drops the entries under its prefix and no others.
func TestDashboardCacheInvalidatePrefixOnlyDropsItsPrefix(t *testing.T) {
	var c dashboardCache
	answer := func(v int) func() (any, error) { return func() (any, error) { return v, nil } }
	_, _, err := c.get("biz:a", answer(1))
	require.NoError(t, err)
	_, _, err = c.get("other:b", answer(2))
	require.NoError(t, err)

	c.invalidatePrefix("biz:")

	_, hit, err := c.get("biz:a", answer(3))
	require.NoError(t, err)
	require.False(t, hit, "the invalidated entry is read again")
	v, hit, err := c.get("other:b", answer(4))
	require.NoError(t, err)
	require.True(t, hit, "other prefixes keep their answers")
	require.Equal(t, 2, v)
}

// A caller that arrives after invalidatePrefix must not join a load that began
// before it: that load read the rows as they were, so the newcomer would be
// handed the very answer the invalidation was meant to drop.
func TestDashboardCacheInvalidateWhileLoadingDoesNotShareTheFlight(t *testing.T) {
	var c dashboardCache
	loads := 0
	type loadResult struct {
		v   any
		hit bool
		err error
	}
	started, blocked := make(chan struct{}), make(chan struct{})
	var once sync.Once
	release := func() { once.Do(func() { close(blocked) }) }
	defer release() // a failed case must not leave the first load blocked

	first := make(chan loadResult, 1)
	go func() {
		v, hit, err := c.get("biz:a", func() (any, error) {
			loads++
			close(started)
			<-blocked
			return "before", nil
		})
		first <- loadResult{v, hit, err}
	}()
	<-started

	// The rows change while the first load is still running.
	c.invalidatePrefix("biz:")

	second := make(chan loadResult, 1)
	go func() {
		v, hit, err := c.get("biz:a", func() (any, error) {
			loads++
			return "after", nil
		})
		second <- loadResult{v, hit, err}
	}()
	var got loadResult
	select {
	case got = <-second:
	case <-time.After(5 * time.Second):
		release()
		<-second
		t.Fatal("the second caller joined the load that began before the invalidation")
	}
	require.NoError(t, got.err)
	require.False(t, got.hit)
	require.Equal(t, "after", got.v, "the second caller reads the new rows")

	release()
	firstGot := <-first
	require.NoError(t, firstGot.err)
	require.Equal(t, "before", firstGot.v)
	require.Equal(t, 2, loads, "the second caller loaded its own answer")

	// The answer of the load that began after the invalidation is the one kept:
	// the first must not write its stale rows back over it.
	v, hit, err := c.get("biz:a", func() (any, error) { loads++; return "third", nil })
	require.NoError(t, err)
	require.True(t, hit)
	require.Equal(t, "after", v)
}
