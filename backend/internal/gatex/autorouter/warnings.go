package autorouter

import (
	"context"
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

// platformAnthropic is the catalog platform of Anthropic models.
const platformAnthropic = "anthropic"

// anthropicCodePrefixes is the static model-family heuristic behind
// WarningPoolMissingAnthropic when no catalog lookup is available. It is not
// an authority on platform: the catalog is. The warning is a nudge, and
// dry-run is the final word.
var anthropicCodePrefixes = []string{"claude", "anthropic"}

// PlatformLookup resolves model codes (or aliases) to their catalog platform.
// Unknown codes are absent from the map.
type PlatformLookup func(ctx context.Context, codes []string) (map[string]string, error)

// PlatformPresence reports whether the catalog contains any model of the
// given platform.
type PlatformPresence func(ctx context.Context, platform string) (bool, error)

// Warnings reports configuration smells that do not block a save. The result
// is deterministic and sorted by tier, so the console can diff two versions.
// It uses the static model-name heuristic; use WarningsWithPlatforms when the
// catalog is available.
func (c Config) Warnings() []string {
	out := make([]string, 0, 6)
	for _, tier := range []Tier{TierEco, TierBalanced, TierQuality} {
		out = append(out, poolWarnings(c.TierPools[tier], tier, nil)...)
	}
	return out
}

// WarningsWithPlatforms reports configuration smells using the catalog's
// platform truth. A code the catalog does not know is treated as non-Anthropic.
// A lookup error falls back to the static name heuristic so a database outage
// does not produce false warnings.
func (c Config) WarningsWithPlatforms(ctx context.Context, lookup PlatformLookup) []string {
	return c.WarningsWithCatalog(ctx, lookup, nil)
}

// WarningsWithCatalog reports configuration smells using the catalog's platform
// truth. A nil lookup or a lookup error falls back to the static name
// heuristic. When presence is non-nil and the catalog holds no Anthropic model
// at all, the missing-Anthropic warning is suppressed: nothing the
// administrator could pick would satisfy it. A presence error is unknown
// catalog truth and suppresses nothing.
func (c Config) WarningsWithCatalog(ctx context.Context, lookup PlatformLookup, presence PlatformPresence) []string {
	if lookup == nil {
		return c.Warnings()
	}
	codes := make([]string, 0, 8)
	for _, tier := range []Tier{TierEco, TierBalanced, TierQuality} {
		codes = append(codes, c.TierPools[tier]...)
	}
	platforms := map[string]string{}
	if len(codes) > 0 {
		got, err := lookup(ctx, codes)
		if err != nil {
			return c.Warnings()
		}
		platforms = got
	}
	out := make([]string, 0, 6)
	for _, tier := range []Tier{TierEco, TierBalanced, TierQuality} {
		out = append(out, poolWarnings(c.TierPools[tier], tier, platforms)...)
	}
	if presence != nil {
		has, err := presence(ctx, platformAnthropic)
		if err == nil && !has {
			filtered := out[:0]
			for _, w := range out {
				if !strings.HasPrefix(w, WarningPoolMissingAnthropic+":") {
					filtered = append(filtered, w)
				}
			}
			out = filtered
		}
	}
	return out
}

// poolWarnings reports an empty pool, or a pool without an Anthropic-platform
// model, for one tier. platforms nil selects the static name heuristic.
func poolWarnings(pool []string, tier Tier, platforms map[string]string) []string {
	if len(pool) == 0 {
		return []string{fmt.Sprintf("%s:%s", WarningPoolEmpty, tier)}
	}
	for _, code := range pool {
		if platforms == nil {
			if isStaticAnthropicCode(code) {
				return nil
			}
			continue
		}
		if platforms[code] == platformAnthropic {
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
