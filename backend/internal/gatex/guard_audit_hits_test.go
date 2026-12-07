//go:build unit

package gatex

// Internal tests for the audit row's hit metadata. They live in package gatex
// because auditHits and auditFieldHits are unexported: the gateway is the only
// place that knows which field a hit came from.

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/Wei-Shaw/sub2api/internal/gatex/guard"
)

// TestAuditHitsCarryTheLocation: the console shows where a hit sat, so the row
// must carry the rule name, the field path and the role. A row written before
// these fields existed simply has none of them, which is why they are omitempty.
func TestAuditHitsCarryTheLocation(t *testing.T) {
	fieldHits := []guard.FieldHit{
		{
			Path: "messages.0.content",
			Role: "system",
			Text: "standing instruction",
			Hits: []guard.MatchHit{{
				RuleID: 7, RuleType: guard.RuleTypeBuiltin, RuleName: "手机号", Category: "pii",
				Action: guard.ActionMask, MaskStyle: guard.MaskStyleKeepLast4, DataLevel: 5,
				Offset: 3, Length: 11, Preview: "138****8000",
			}},
		},
		{
			Path: "messages.1.content",
			Role: "user",
			Text: "my number is 13800138000",
			Hits: []guard.MatchHit{
				{RuleID: 7, RuleName: "手机号", Category: "pii", Action: guard.ActionMask, Offset: 13, Length: 11},
				{RuleID: 9, RuleName: "内部代号", Category: "secret", Action: guard.ActionWarn, Offset: 0, Length: 2},
			},
		},
	}

	got := auditHits(fieldHits)
	require.Len(t, got, 3)

	require.Equal(t, "messages.0.content", got[0].FieldPath)
	require.Equal(t, "system", got[0].Role)
	require.Equal(t, "手机号", got[0].RuleName)
	require.Equal(t, "138****8000", got[0].Preview)

	// The second field's hits keep their own order and their own location.
	require.Equal(t, "messages.1.content", got[1].FieldPath)
	require.Equal(t, "user", got[1].Role)
	require.Equal(t, "手机号", got[1].RuleName)
	require.Equal(t, 13, got[1].Offset)
	require.Equal(t, "内部代号", got[2].RuleName)
	require.Equal(t, "user", got[2].Role)

	// A request with no hit produces no list at all, not an empty one.
	require.Nil(t, auditHits(nil))
	require.Nil(t, auditHits([]guard.FieldHit{{Path: "p", Role: "user", Text: "clean"}}))
}

// TestAuditFieldHitsPairEachVerdictWithItsField: the excerpt builder needs the
// text and the role beside the verdict, and the two lists are index-aligned.
func TestAuditFieldHitsPairEachVerdictWithItsField(t *testing.T) {
	ex := guard.ExtractedRequest{Fields: []guard.TextField{
		{Path: "messages.0.content", Role: "system", Text: "standing"},
		{Path: "messages.1.content", Role: "user", Text: "question"},
	}}
	verdicts := []fieldVerdict{
		{path: "messages.0.content", res: guard.EvalResult{FinalAction: guard.ActionAllow}},
		{path: "messages.1.content", res: guard.EvalResult{
			FinalAction: guard.ActionMask, HitCount: 1,
			Hits: []guard.MatchHit{{RuleName: "手机号", Offset: 0, Length: 4}},
		}},
	}

	got := auditFieldHits(ex, verdicts)
	require.Len(t, got, 2)
	require.Equal(t, "messages.0.content", got[0].Path)
	require.Equal(t, "system", got[0].Role)
	require.Equal(t, "standing", got[0].Text)
	require.Empty(t, got[0].Hits)

	require.Equal(t, "messages.1.content", got[1].Path)
	require.Equal(t, "user", got[1].Role)
	require.Equal(t, "question", got[1].Text)
	require.Len(t, got[1].Hits, 1)

	// A block short-circuits the field loop, so the verdict list may be shorter
	// than the field list; the pairing must not read past it.
	got = auditFieldHits(ex, verdicts[:1])
	require.Len(t, got, 1)
	require.Equal(t, "system", got[0].Role)
}
