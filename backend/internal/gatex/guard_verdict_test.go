//go:build unit

package gatex

// Internal tests for the guard verdict published on the request context. They
// live in package gatex because guardVerdictOf is unexported: the gateway is the
// only place that knows the Decision the request log's summary is derived from.
//
// The property worth pinning is that the summary is a projection of the Decision
// and not a second read of the EvalResult. The ES guard object and the PG
// decision_json describe one verdict, so a field the projection forgets would
// make the two disagree for every request.

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/Wei-Shaw/sub2api/internal/gatex/guard"
)

// verdictDecision is a Decision with every field set to a non-zero value, so a
// field the projection forgets shows up as a mismatch rather than as two zeroes
// that happen to agree.
func verdictDecision() guard.Decision {
	return guard.NewDecision(guard.EvalResult{
		FinalAction:      guard.ActionMask,
		DataLevel:        3,
		SensitiveContent: true,
		AttachmentHit:    true,
		Masked:           true,
		HitCount:         2,
		SnapshotVersion:  5,
		PolicyVersion:    9,
		LatencyUS:        1234,
		ExemptApplied:    guard.ExemptModeShadowOnly,
	}, 4, guard.ExcerptRawExcerpt)
}

// TestGuardVerdictOfProjectsEveryField: all eleven fields of the summary come
// from the Decision, value for value.
func TestGuardVerdictOfProjectsEveryField(t *testing.T) {
	d := verdictDecision()
	v := guardVerdictOf(d)

	require.Equal(t, d.SchemaVersion, v.SchemaVersion)
	require.Equal(t, string(d.FinalAction), v.FinalAction)
	require.Equal(t, d.DataLevel, v.DataLevel)
	require.Equal(t, d.SensitiveContent, v.SensitiveContent)
	require.Equal(t, d.AttachmentHit, v.AttachmentHit)
	require.Equal(t, d.Masked, v.Masked)
	require.Equal(t, d.ExemptApplied, v.ExemptApplied)
	require.Equal(t, d.SnapshotVersion, v.SnapshotVersion)
	require.Equal(t, d.PolicyVersion, v.PolicyVersion)
	require.Equal(t, d.HitCount, v.HitCount)
	require.Equal(t, d.ExcerptMode, v.ExcerptMode)

	// The summary is what the request log branches on, so a masked or blocked
	// request must be recorded even with capture_errors off.
	require.True(t, v.Recorded())
}

// TestGuardVerdictOfKeepsACleanPassQuiet: a clean pass is the only verdict the
// request log may skip, and it is the only one with no action and no hit.
func TestGuardVerdictOfKeepsACleanPassQuiet(t *testing.T) {
	clean := guard.NewDecision(guard.EvalResult{FinalAction: guard.ActionAllow, DataLevel: 1},
		0, guard.ExcerptMaskedContext)
	require.False(t, guardVerdictOf(clean).Recorded())

	// A whitelist hit keeps ActionAllow but counts a hit, so it is recorded.
	whitelisted := guard.NewDecision(guard.EvalResult{FinalAction: guard.ActionAllow,
		DataLevel: 1, HitCount: 1}, 0, guard.ExcerptMaskedContext)
	require.True(t, guardVerdictOf(whitelisted).Recorded())
}
