//go:build unit

package guard

// Internal tests for the Decision document. They live in package guard because
// NewDecision and NewAuditEvent are the production builders: the gateway is the
// only caller, and the document is the contract an incident review reads out of
// decision_json.
//
// The document repeats nine scalar columns of the event row. The two are written
// from the same EvalResult in one place — NewAuditEvent — so the property worth
// pinning is that they cannot disagree: every repeated field of the document must
// equal the column of the same name on the row that builder produced. Building
// the row by hand here would test the test instead of the production path.

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/require"
)

// decisionFixture is one verdict with every field set to a non-zero value, so a
// field NewDecision forgets to copy shows up as a mismatch rather than as two
// zeroes that happen to agree.
func decisionFixture() EvalResult {
	return EvalResult{
		FinalAction:      ActionMask,
		DataLevel:        3,
		SensitiveContent: true,
		AttachmentHit:    true,
		Masked:           true,
		HitCount:         2,
		SnapshotVersion:  5,
		PolicyVersion:    9,
		LatencyUS:        1234,
		ExemptApplied:    ExemptModeShadowOnly,
	}
}

// TestAuditEventMirrorsTheDecision is the invariant: the nine fields the document
// repeats are the nine columns of the row, value for value, on the row the
// production builder produces.
func TestAuditEventMirrorsTheDecision(t *testing.T) {
	agg := decisionFixture()
	const headerLevel int16 = 4
	mode := ExcerptRawExcerpt

	ev := NewAuditEvent(agg, NewDecision(agg, headerLevel, mode), mode)

	require.Equal(t, ev.FinalAction, ev.Decision.FinalAction)
	require.Equal(t, ev.DataLevel, ev.Decision.DataLevel)
	require.Equal(t, ev.SensitiveContent, ev.Decision.SensitiveContent)
	require.Equal(t, ev.AttachmentHit, ev.Decision.AttachmentHit)
	require.Equal(t, ev.HitCount, ev.Decision.HitCount)
	require.EqualValues(t, ev.LatencyUS, ev.Decision.LatencyUS)
	require.Equal(t, ev.SnapshotVersion, ev.Decision.SnapshotVersion)
	require.Equal(t, ev.PolicyVersion, ev.Decision.PolicyVersion)
	require.Equal(t, string(ev.ExcerptMode), ev.Decision.ExcerptMode)

	// The three fields the row has no column for.
	require.True(t, ev.Decision.Masked)
	require.Equal(t, string(ExemptModeShadowOnly), ev.Decision.ExemptApplied)
	require.Equal(t, headerLevel, ev.Decision.HeaderLevel)
	require.Equal(t, decisionSchemaVersion, ev.Decision.SchemaVersion)
}

// TestBatchInsertEventsRejectsAnEventWithoutADecision: a zero Decision serialises
// to a complete object, so chk_guard_events_decision_json (jsonb_typeof =
// 'object') cannot catch a caller that forgot to fill it. The row is refused
// before the INSERT instead, and the check runs before the transaction is opened,
// so no database is needed here.
func TestBatchInsertEventsRejectsAnEventWithoutADecision(t *testing.T) {
	ev := NewAuditEvent(decisionFixture(), Decision{}, ExcerptRawExcerpt)
	ev.RequestID = "req-1"
	ev.Source = EventSourceGateway

	err := New(nil).BatchInsertEvents(context.Background(), []AuditEvent{ev})
	require.ErrorIs(t, err, ErrInvalidInput)
	require.Contains(t, err.Error(), "no decision")
}

// TestDecisionJSONShape pins the wire contract: snake_case keys, the fixed schema
// version, and no hits — the hits live in hits_json and a second copy here would
// double the row for no reader.
func TestDecisionJSONShape(t *testing.T) {
	raw, err := json.Marshal(NewDecision(decisionFixture(), 4, ExcerptMaskedContext))
	require.NoError(t, err)

	var doc map[string]any
	require.NoError(t, json.Unmarshal(raw, &doc))

	for _, key := range []string{
		"schema_version", "final_action", "data_level", "sensitive_content",
		"attachment_hit", "masked", "exempt_applied", "header_level",
		"snapshot_version", "policy_version", "excerpt_mode", "latency_us", "hit_count",
	} {
		require.Contains(t, doc, key)
	}
	require.NotContains(t, doc, "hits")
	require.NotContains(t, doc, "key_default_level")
	require.EqualValues(t, 1, doc["schema_version"])
	require.Equal(t, "mask", doc["final_action"])
	require.Equal(t, "masked_context", doc["excerpt_mode"])
}
