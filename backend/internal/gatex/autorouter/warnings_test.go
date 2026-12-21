//go:build unit

package autorouter

import (
	"context"
	"errors"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestWarnings(t *testing.T) {
	c := DefaultConfig()
	require.Equal(t, []string{
		"pool_empty:eco",
		"pool_empty:balanced",
		"pool_empty:quality",
	}, c.Warnings())

	// A mixed pool with an Anthropic model is quiet for that tier.
	c.TierPools = map[Tier][]string{
		TierEco:      {"claude-haiku-4-5"},
		TierBalanced: {"gpt-4o-mini", "claude-sonnet-4-5"},
		TierQuality:  {"gpt-4o"},
	}
	require.Equal(t, []string{"pool_missing_anthropic:quality"}, c.Warnings())

	// Prefix matching is case-insensitive and trims space.
	c.TierPools[TierQuality] = []string{" Claude-Opus-4-1 "}
	require.Empty(t, c.Warnings())

	// Warnings never block a save.
	c.TierPools = map[Tier][]string{}
	require.NoError(t, c.Validate())
	require.Len(t, c.Warnings(), 3)
}

func TestWarningsDeterministic(t *testing.T) {
	c := DefaultConfig()
	c.TierPools = map[Tier][]string{TierEco: {"gpt-4o"}, TierQuality: {"claude-sonnet-4-5"}}
	first := c.Warnings()
	for i := 0; i < 10; i++ {
		require.Equal(t, first, c.Warnings())
	}
	require.Equal(t, []string{
		"pool_missing_anthropic:eco",
		"pool_empty:balanced",
	}, first)
}

func TestWarningsWithPlatforms(t *testing.T) {
	c := DefaultConfig()
	c.TierPools = map[Tier][]string{
		TierEco:      {"my-eco-model"},
		TierBalanced: {"claude-sonnet-4-5"},
		TierQuality:  {"gpt-4o"},
	}
	lookup := func(_ context.Context, codes []string) (map[string]string, error) {
		out := map[string]string{}
		for _, code := range codes {
			switch code {
			case "my-eco-model":
				out[code] = "anthropic"
			case "claude-sonnet-4-5":
				out[code] = "openai"
			case "gpt-4o":
				out[code] = "openai"
			}
		}
		return out, nil
	}
	require.Equal(t, []string{
		"pool_missing_anthropic:balanced",
		"pool_missing_anthropic:quality",
	}, c.WarningsWithPlatforms(context.Background(), lookup))

	// A lookup error falls back to the static heuristic.
	require.Equal(t, c.Warnings(), c.WarningsWithPlatforms(context.Background(), func(context.Context, []string) (map[string]string, error) {
		return nil, errors.New("db down")
	}))
	// A nil lookup is the static heuristic.
	require.Equal(t, c.Warnings(), c.WarningsWithPlatforms(context.Background(), nil))
}

func TestWarningsWithCatalogSuppressesWhenNoAnthropic(t *testing.T) {
	c := DefaultConfig()
	c.TierPools = map[Tier][]string{
		TierEco:      {"gpt-4o"},
		TierBalanced: {"gpt-4o-mini"},
		TierQuality:  {"gpt-4o"},
	}
	lookup := func(_ context.Context, codes []string) (map[string]string, error) {
		out := map[string]string{}
		for _, code := range codes {
			out[code] = "openai"
		}
		return out, nil
	}
	missing := []string{
		"pool_missing_anthropic:eco",
		"pool_missing_anthropic:balanced",
		"pool_missing_anthropic:quality",
	}
	presence := func(has bool, err error) PlatformPresence {
		return func(context.Context, string) (bool, error) { return has, err }
	}

	// No Anthropic model in the catalog: the warning is noise and is suppressed.
	require.Empty(t, c.WarningsWithCatalog(context.Background(), lookup, presence(false, nil)))
	// The catalog has an Anthropic model: the warning stands.
	require.Equal(t, missing, c.WarningsWithCatalog(context.Background(), lookup, presence(true, nil)))
	// A presence error is unknown catalog truth: nothing is suppressed.
	require.Equal(t, missing, c.WarningsWithCatalog(context.Background(), lookup, presence(false, errors.New("db down"))))

	// Empty pools still report pool_empty even when the catalog has no Anthropic model.
	empty := DefaultConfig()
	require.Equal(t, []string{
		"pool_empty:eco",
		"pool_empty:balanced",
		"pool_empty:quality",
	}, empty.WarningsWithCatalog(context.Background(), lookup, presence(false, nil)))

	// A lookup error falls back to the static heuristic.
	require.Equal(t, c.Warnings(), c.WarningsWithCatalog(context.Background(), func(context.Context, []string) (map[string]string, error) {
		return nil, errors.New("db down")
	}, presence(false, nil)))
	// A nil lookup is the static heuristic.
	require.Equal(t, c.Warnings(), c.WarningsWithCatalog(context.Background(), nil, presence(false, nil)))
}
