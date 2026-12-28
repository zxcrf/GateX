//go:build unit

package httpapi

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"

	"github.com/Wei-Shaw/sub2api/internal/gatex/usage"
)

// The rankings cache holds one snapshot per scope and window: switching the
// department order, the key/application rows, the limits or the keyword answers
// from the same cached snapshot, and a key's application rename drops it with
// the rest of the "biz:" answers.
func TestBusinessRankingsCacheSharedAcrossShaping(t *testing.T) {
	gin.SetMode(gin.TestMode)
	a := &API{}
	w := usage.BusinessWindow{
		Period: "custom",
		Start:  time.Date(2026, 3, 1, 0, 0, 0, 0, time.UTC),
		End:    time.Date(2026, 4, 1, 0, 0, 0, 0, time.UTC),
	}
	key := businessCacheKey("rankings", w)
	loads := 0
	load := func(context.Context) (*usage.BusinessRankingsSnapshot, error) {
		loads++
		return &usage.BusinessRankingsSnapshot{Window: w}, nil
	}
	serve := func(q usage.BusinessRankingsQuery) *httptest.ResponseRecorder {
		t.Helper()
		require.NoError(t, q.Normalize())
		rec := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(rec)
		c.Request = httptest.NewRequest(http.MethodGet, "/x", nil)
		a.businessRankingsServe(c, key, q, load)
		return rec
	}

	first := serve(usage.BusinessRankingsQuery{})
	require.Equal(t, "miss", first.Header().Get("X-Dashboard-Cache"))
	second := serve(usage.BusinessRankingsQuery{
		DeptSort: usage.BusinessDeptSortLowPenetration, KeyMode: usage.BusinessKeyModeApp,
		DeptLimit: 1, KeyLimit: 2, UserLimit: 3, Q: "ann",
	})
	require.Equal(t, "hit", second.Header().Get("X-Dashboard-Cache"))
	require.Equal(t, 1, loads, "one snapshot answers both shapings")

	a.InvalidateKeyAppCache()
	_ = serve(usage.BusinessRankingsQuery{})
	require.Equal(t, 2, loads, "a rename drops the snapshot")
}
