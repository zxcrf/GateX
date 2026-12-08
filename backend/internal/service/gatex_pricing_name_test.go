package service

// Pins GatexPricingNameKey (GateX-owned) to upstream's channel pricing: the
// GateX catalog refuses two public names with one key because upstream folds
// them into one price entry and refuses a channel that lists both.

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func TestGatexPricingNameKeyIsUpstreamsPricingKey(t *testing.T) {
	for in, want := range map[string]string{
		"claude-sonnet-4.5":   "claude-sonnet-4-5",
		" Claude-Sonnet-4.5 ": "claude-sonnet-4-5",
		"claude-sonnet-4-5":   "claude-sonnet-4-5",
		"GLM-5.3":             "glm-5.3",
		"gpt-5.1":             "gpt-5.1",
		"vendor/claude-x.1":   "vendor/claude-x.1",
	} {
		require.Equal(t, want, GatexPricingNameKey(in), in)
		require.Equal(t, normalizeChannelPricingModelName(in), GatexPricingNameKey(in), in)
	}

	// One key, one platform: upstream refuses the channel.
	conflict := func(a, b string) error {
		return validateNoConflictingModels([]ChannelModelPricing{
			{Platform: PlatformAnthropic, Models: []string{a}},
			{Platform: PlatformAnthropic, Models: []string{b}},
		})
	}
	require.Error(t, conflict("claude-sonnet-4.5", "claude-sonnet-4-5"))
	require.Error(t, conflict("GLM-5.3", "glm-5.3"))
	require.NoError(t, conflict("gpt-5.1", "gpt-5-1"), "only claude-* names fold '.' into '-'")
}
