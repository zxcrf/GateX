package autorouter

import (
	"fmt"
	"strings"
)

// Warning codes returned by Config.Warnings. They never block a save: the
// platform administrator sees them in the console and decides.
const (
	// WarningPoolEmpty: a tier pool has no model, so a profile that lands on
	// that tier has no candidate.
	WarningPoolEmpty = "pool_empty"
	// WarningPoolMissingAnthropic: a tier pool has no Anthropic-platform model,
	// so /v1/messages traffic may find no compatible candidate in it.
	WarningPoolMissingAnthropic = "pool_missing_anthropic"
)

// anthropicCodePrefixes is the static model-family heuristic behind
// WarningPoolMissingAnthropic. It is not an authority on platform: the catalog
// is. The warning is a nudge, and dry-run is the final word.
var anthropicCodePrefixes = []string{"claude", "anthropic"}

// Warnings reports configuration smells that do not block a save. The result
// is deterministic and sorted by tier, so the console can diff two versions.
func (c Config) Warnings() []string {
	out := make([]string, 0, 6)
	for _, tier := range []Tier{TierEco, TierBalanced, TierQuality} {
		out = append(out, poolWarnings(c.TierPools[tier], tier)...)
	}
	return out
}

// poolWarnings reports an empty pool, or a pool without an Anthropic-looking
// model, for one tier.
func poolWarnings(pool []string, tier Tier) []string {
	if len(pool) == 0 {
		return []string{fmt.Sprintf("%s:%s", WarningPoolEmpty, tier)}
	}
	for _, code := range pool {
		if isStaticAnthropicCode(code) {
			return nil
		}
	}
	return []string{fmt.Sprintf("%s:%s", WarningPoolMissingAnthropic, tier)}
}

// isStaticAnthropicCode reports whether code looks like an Anthropic model by
// its name alone.
func isStaticAnthropicCode(code string) bool {
	lower := strings.ToLower(strings.TrimSpace(code))
	for _, prefix := range anthropicCodePrefixes {
		if strings.HasPrefix(lower, prefix) {
			return true
		}
	}
	return false
}
