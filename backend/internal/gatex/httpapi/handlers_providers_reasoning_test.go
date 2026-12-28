//go:build unit

package httpapi

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/Wei-Shaw/sub2api/internal/gatex/providers"
	"github.com/Wei-Shaw/sub2api/internal/pkg/reasoning"
	"github.com/Wei-Shaw/sub2api/internal/service"
)

func TestProviderReasoningMappingsDTOAndUpdateInput(t *testing.T) {
	// providerUpdateReq treats reasoning_mappings alone as a credential edit (including empty map to clear).
	var clearReq providerUpdateReq
	require.NoError(t, json.Unmarshal([]byte(`{"version":"2026-12-01T00:00:00Z","reasoning_mappings":{}}`), &clearReq))
	in := clearReq.input()
	require.True(t, in.Credentials)
	require.NotNil(t, in.ReasoningMappings)
	require.Empty(t, *in.ReasoningMappings)

	// Schedule-only request leaves ReasoningMappings nil and Credentials false.
	var schedReq providerUpdateReq
	require.NoError(t, json.Unmarshal([]byte(`{"concurrency":16}`), &schedReq))
	schedIn := schedReq.input()
	require.False(t, schedIn.Credentials)
	require.Nil(t, schedIn.ReasoningMappings)

	// toProvider exposes reasoning_mappings cleanly and omits when empty.
	rm := map[string]reasoning.Config{
		"Qwen/Qwen3-32B": {
			SchemaVersion: 1,
			Rules: map[string]reasoning.Rule{
				reasoning.ConditionDisabled: {Mode: reasoning.ModeStrip},
			},
		},
	}
	dtoWith := toProvider(&providers.Provider{
		Account:           &service.Account{ID: 1, Platform: service.PlatformOpenAI},
		Row:               &providers.Row{},
		ReasoningMappings: rm,
	}, nil)
	rawWith, err := json.Marshal(dtoWith.Provider)
	require.NoError(t, err)
	require.Contains(t, string(rawWith), `"reasoning_mappings"`)
	require.Contains(t, string(rawWith), `"Qwen/Qwen3-32B"`)

	dtoEmpty := toProvider(&providers.Provider{
		Account: &service.Account{ID: 2, Platform: service.PlatformGemini},
		Row:     &providers.Row{},
	}, nil)
	rawEmpty, err := json.Marshal(dtoEmpty.Provider)
	require.NoError(t, err)
	require.NotContains(t, string(rawEmpty), `"reasoning_mappings"`)
}
