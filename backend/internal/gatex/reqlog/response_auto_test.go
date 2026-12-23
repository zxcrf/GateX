//go:build unit

package reqlog

// Unit tests of the auto router's attribution (gatex_0042): the columns written
// with a response row, and the copy from the request context to the record.

import (
	"context"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"

	"github.com/Wei-Shaw/sub2api/internal/gatex/autorouter"
	"github.com/Wei-Shaw/sub2api/internal/pkg/ctxkey"
	"github.com/Wei-Shaw/sub2api/internal/server/middleware"
	"github.com/Wei-Shaw/sub2api/internal/service"
)

// TestResponseStoreFlushWritesAutoColumns: the batch carries the six auto
// router columns after the existing twelve, an auto row keeps them all, and a
// row the router did not route writes NULL for auto_shadow (a nil pointer in
// the array parameter) and NULLs (via NULLIF) for the rest.
func TestResponseStoreFlushWritesAutoColumns(t *testing.T) {
	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	defer func() { _ = db.Close() }()

	mock.ExpectExec(regexp.QuoteMeta(insertResponses)).
		WithArgs(
			`{"client:auto","client:plain"}`, `{7,8}`, `{"resp-auto",""}`, `{200,0}`, `{f,f}`, sqlmock.AnyArg(),
			`{"",""}`, `{"",""}`, `{"",""}`, `{0,0}`, `{"",""}`, `{"",""}`,
			`{"auto",""}`, `{"balanced",""}`, `{"heuristic:simple",""}`,
			`{true,NULL}`, // the auto row knows its shadow flag, the other one has none
			`{"eco-2",""}`, `{"",""}`,
		).
		WillReturnResult(sqlmock.NewResult(0, 2))

	store := NewResponseStore(db, nil)
	at := time.Date(2025, 3, 4, 5, 6, 7, 0, time.UTC)
	store.flush([]ResponseRecord{
		{RequestID: "client:auto", APIKeyID: 7, ResponseID: "resp-auto", StatusCode: http.StatusOK, At: at,
			Auto: AutoDecision{Profile: "auto", Tier: string(autorouter.TierBalanced), Reason: "heuristic:simple",
				Shadow: true, ShadowKnown: true, SuggestedModel: "eco-2"}},
		{RequestID: "client:plain", APIKeyID: 8, At: at},
	})
	require.NoError(t, mock.ExpectationsWereMet())
	require.Equal(t, uint64(2), store.Stats().Written)
}

// TestResponseStoreAutoDecisionColumns: the six column names and the six
// placeholders of the batch are really in the statement (a guard against a
// silently reordered list).
func TestResponseStoreAutoDecisionColumns(t *testing.T) {
	for _, column := range []string{"auto_profile", "auto_tier", "auto_reason", "auto_shadow", "auto_suggested_model", "auto_degraded_reason"} {
		require.Contains(t, insertResponses, column)
	}
	for _, param := range []string{"$13::text[]", "$14::text[]", "$15::text[]", "$16::bool[]", "$17::text[]", "$18::text[]"} {
		require.Contains(t, insertResponses, param)
	}
}

// TestRecordResponseCopiesAutoDecision: the tap copies the router's decision
// from the request context onto the record; a request without one carries no
// attribution (ShadowKnown stays false, so auto_shadow is NULL).
func TestRecordResponseCopiesAutoDecision(t *testing.T) {
	gin.SetMode(gin.TestMode)
	decision := service.GatexAutoDecision{Profile: "auto", Tier: "balanced", Reason: "heuristic:simple",
		Shadow: true, SuggestedModel: "eco-2", DegradedReason: "no_healthy_candidate"}

	cases := []struct {
		name string
		ctx  func(context.Context) context.Context
		want AutoDecision
	}{
		{"auto request", func(ctx context.Context) context.Context {
			return service.WithGatexAutoDecision(ctx, decision)
		}, AutoDecision{Profile: "auto", Tier: "balanced", Reason: "heuristic:simple",
			Shadow: true, ShadowKnown: true, SuggestedModel: "eco-2", DegradedReason: "no_healthy_candidate"}},
		{"request without a decision", func(ctx context.Context) context.Context { return ctx }, AutoDecision{}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			sink := &fakeSink{}
			c, _ := gin.CreateTestContext(httptest.NewRecorder())
			req := httptest.NewRequest(http.MethodPost, "/v1/chat/completions", strings.NewReader(`{"model":"auto"}`))
			ctx := context.WithValue(req.Context(), ctxkey.ClientRequestID, "req-auto")
			c.Request = req.WithContext(tc.ctx(ctx))
			c.Set(string(middleware.ContextKeyAPIKey), testAPIKey())

			recordResponse(sink, nil, c, &teeWriter{ResponseWriter: c.Writer, noBody: true}, captured{responseID: "resp-auto"}, time.Now())

			recs := sink.all()
			require.Len(t, recs, 1)
			require.Equal(t, "client:req-auto", recs[0].RequestID)
			require.Equal(t, "resp-auto", recs[0].ResponseID)
			require.Equal(t, tc.want, recs[0].Auto)
			require.Equal(t, tc.want.ShadowKnown, recs[0].Auto.ShadowKnown)
		})
	}
}

func TestTruncateUTF8(t *testing.T) {
	require.Equal(t, "abc", truncateUTF8("abc", 5))
	require.Equal(t, "abc", truncateUTF8("abc", 3))
	require.Equal(t, "ab", truncateUTF8("abcde", 2))
	require.Equal(t, "", truncateUTF8("abc", 0))
	// "中" is 3 bytes in UTF-8; cutting at 5 bytes keeps only 1 rune (3 bytes).
	require.Equal(t, "中", truncateUTF8("中文测试", 5))
	require.Equal(t, "中文", truncateUTF8("中文测试", 6))
}

func TestResponseStoreFlushTruncatesAutoColumns(t *testing.T) {
	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	defer func() { _ = db.Close() }()

	longProfile := strings.Repeat("p", 80)
	longTier := strings.Repeat("t", 30)
	longReason := strings.Repeat("中", 80) // 240 bytes -> 66 runes = 198 bytes
	longSuggested := strings.Repeat("m", 250)
	longDegraded := strings.Repeat("错", 80) // 240 bytes -> 66 runes = 198 bytes

	wantProfile := strings.Repeat("p", 64)
	wantTier := strings.Repeat("t", 16)
	wantReason := strings.Repeat("中", 66)
	wantSuggested := strings.Repeat("m", 200)
	wantDegraded := strings.Repeat("错", 66)

	mock.ExpectExec(regexp.QuoteMeta(insertResponses)).
		WithArgs(
			`{"client:trunc"}`, `{7}`, `{"resp-trunc"}`, `{200}`, `{f}`, sqlmock.AnyArg(),
			`{""}`, `{""}`, `{""}`, `{0}`, `{""}`, `{""}`,
			`{"`+wantProfile+`"}`, `{"`+wantTier+`"}`, `{"`+wantReason+`"}`,
			`{false}`,
			`{"`+wantSuggested+`"}`, `{"`+wantDegraded+`"}`,
		).
		WillReturnResult(sqlmock.NewResult(0, 1))

	store := NewResponseStore(db, nil)
	store.flush([]ResponseRecord{{
		RequestID: "client:trunc", APIKeyID: 7, ResponseID: "resp-trunc",
		StatusCode: http.StatusOK, At: time.Date(2025, 3, 4, 5, 6, 7, 0, time.UTC),
		Auto: AutoDecision{
			Profile: longProfile, Tier: longTier, Reason: longReason,
			Shadow: false, ShadowKnown: true, SuggestedModel: longSuggested, DegradedReason: longDegraded,
		},
	}})
	require.NoError(t, mock.ExpectationsWereMet())
}
