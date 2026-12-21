//go:build integration

package reqlog

import (
	"database/sql"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/Wei-Shaw/sub2api/internal/gatex/internal/testharness"
)

// TestResponseAutoColumnsIntegration is the real-database half of the auto
// router attribution contract (gatex_0042): the six columns of a response
// record go in and come back, a call the auto router did not route keeps NULLs,
// and — the reason this test exists beyond the sqlmock one — a batch whose
// auto_shadow array holds no value at all ($16::bool[] of nil pointers) neither
// loses rows nor turns the whole array into SQL NULL, which would make unnest
// yield nothing and drop the batch silently.
func TestResponseAutoColumnsIntegration(t *testing.T) {
	db := testharness.New(t)
	st := NewResponseStore(db.DB, nil)
	at := time.Now()

	// One batch mixing the three shapes, so the arrays hold NULLs and values
	// side by side.
	st.flush([]ResponseRecord{
		// Auto, served by the formal path.
		{RequestID: "client:auto-active", APIKeyID: 1, StatusCode: 200, At: at,
			Auto: AutoDecision{Profile: "auto", Tier: "balanced", Reason: "heuristic:medium", ShadowKnown: true}},
		// Auto, served in shadow mode.
		{RequestID: "client:auto-shadow", APIKeyID: 1, StatusCode: 200, At: at,
			Auto: AutoDecision{Profile: "auto", Tier: "quality", Reason: "escalated", ShadowKnown: true, Shadow: true, SuggestedModel: "qual-1"}},
		// Not routed by the auto router: the zero decision.
		{RequestID: "client:not-auto", APIKeyID: 1, StatusCode: 200, At: at},
	})
	require.Zero(t, st.Stats().Dropped)
	require.EqualValues(t, 3, st.Stats().Written)

	type autoRow struct {
		profile, tier, reason, suggested, degraded sql.NullString
		shadow                                     sql.NullBool
	}
	read := func(requestID string) autoRow {
		t.Helper()
		var r autoRow
		require.NoError(t, db.QueryRow(`SELECT auto_profile, auto_tier, auto_reason, auto_shadow, auto_suggested_model, auto_degraded_reason
FROM gatex_response_ids WHERE request_id = $1`, requestID).
			Scan(&r.profile, &r.tier, &r.reason, &r.shadow, &r.suggested, &r.degraded))
		return r
	}

	active := read("client:auto-active")
	require.Equal(t, "auto", active.profile.String)
	require.Equal(t, "balanced", active.tier.String)
	require.Equal(t, "heuristic:medium", active.reason.String)
	require.True(t, active.shadow.Valid)
	require.False(t, active.shadow.Bool, "auto but not shadow: FALSE, never NULL")
	require.False(t, active.suggested.Valid, "no shadow candidate: NULL")
	require.False(t, active.degraded.Valid, "not degraded: NULL")

	shadow := read("client:auto-shadow")
	require.Equal(t, "auto", shadow.profile.String)
	require.Equal(t, "quality", shadow.tier.String)
	require.Equal(t, "escalated", shadow.reason.String)
	require.True(t, shadow.shadow.Valid)
	require.True(t, shadow.shadow.Bool)
	require.Equal(t, "qual-1", shadow.suggested.String)
	require.False(t, shadow.degraded.Valid)

	plain := read("client:not-auto")
	require.False(t, plain.profile.Valid, "not routed: NULL")
	require.False(t, plain.tier.Valid, "not routed: NULL")
	require.False(t, plain.reason.Valid, "not routed: NULL")
	require.False(t, plain.shadow.Valid, "not routed: auto_shadow is NULL, not FALSE")
	require.False(t, plain.suggested.Valid, "not routed: NULL")
	require.False(t, plain.degraded.Valid, "not routed: NULL")

	// A batch of non-auto records only: every auto_shadow element is NULL.
	st.flush([]ResponseRecord{{RequestID: "client:not-auto-batch", APIKeyID: 1, StatusCode: 200, At: at}})
	require.Zero(t, st.Stats().Dropped, "an all-NULL auto_shadow array must not drop the batch")
	require.EqualValues(t, 4, st.Stats().Written)

	var rows int
	require.NoError(t, db.QueryRow(`SELECT COUNT(*) FROM gatex_response_ids`).Scan(&rows))
	require.Equal(t, 4, rows, "one row per record, whatever the auto_shadow elements hold")
	require.False(t, read("client:not-auto-batch").shadow.Valid, "written, with auto_shadow NULL")
}
