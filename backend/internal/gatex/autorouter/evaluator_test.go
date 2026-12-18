//go:build unit

package autorouter

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"
)

type stubEvaluator struct {
	calls  int
	denied map[string]RejectReason
}

func (s *stubEvaluator) Evaluate(_ context.Context, code string) (bool, RejectReason) {
	s.calls++
	if reason, ok := s.denied[code]; ok {
		return false, reason
	}
	return true, ReasonOK
}

func TestAllowlistFromEvaluator(t *testing.T) {
	ev := &stubEvaluator{denied: map[string]RejectReason{"eco-1": ReasonNotInAllowlist}}
	allow := AllowlistFromEvaluator(ev)
	require.True(t, allow.Allows(context.Background(), "bal-1"))
	require.False(t, allow.Allows(context.Background(), "eco-1"))
	require.Equal(t, 2, ev.calls)
}

func TestAllowlistFromEvaluatorFailClosed(t *testing.T) {
	require.NotNil(t, AllowlistFromEvaluator(nil))
	require.False(t, AllowlistFromEvaluator(nil).Allows(context.Background(), "eco-1"))
}

// TestEvaluatorDecidesSameModelAsRouter is the parity contract between the
// gateway's candidate evaluator and the router: the model the router picks is
// exactly the first candidate of the selected tier's pool that the evaluator
// accepts. The dry-run service relies on this to answer for the gateway.
func TestEvaluatorDecidesSameModelAsRouter(t *testing.T) {
	cfg := testConfig()
	ev := &stubEvaluator{denied: map[string]RejectReason{
		"eco-1": ReasonEndpointIncompatible,
	}}
	r := New(cfg, Deps{Allowlist: AllowlistFromEvaluator(ev)})
	dec, err := r.Decide(context.Background(), Input{RequestedModel: "auto", Signals: Signals{TotalChars: 10}})
	require.NoError(t, err)
	require.Equal(t, TierEco, dec.Tier)
	require.Equal(t, "eco-2", dec.SelectedModel)

	// The evaluator, asked about the same codes, accepts exactly that model
	// first among the eligible ones.
	for _, code := range []string{"eco-1", "eco-2"} {
		allowed, reason := ev.Evaluate(context.Background(), code)
		if code == "eco-2" {
			require.True(t, allowed)
			require.Equal(t, ReasonOK, reason)
			require.Equal(t, dec.SelectedModel, code)
			continue
		}
		require.False(t, allowed)
		require.Equal(t, ReasonEndpointIncompatible, reason)
	}
}

func TestRejectReasonValuesAreStable(t *testing.T) {
	// These strings are part of the dry-run API contract: renaming one breaks
	// the console.
	require.Equal(t, "ok", string(ReasonOK))
	require.Equal(t, "not_in_allowlist", string(ReasonNotInAllowlist))
	require.Equal(t, "missing_explicit_composite_route", string(ReasonMissingExplicitCompositeRoute))
	require.Equal(t, "endpoint_incompatible", string(ReasonEndpointIncompatible))
	require.Equal(t, "messages_dispatch_disabled", string(ReasonMessagesDispatchDisabled))
}
