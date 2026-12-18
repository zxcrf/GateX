// Package autorouter implements the GateX "auto" virtual model router.
//
// It parses the four legal virtual model names ("auto", "auto:eco",
// "auto:balanced", "auto:quality"), extracts routing signals from a gateway
// request body, asks the Python decision service for prompt-complexity scores
// (falling back to a local heuristic), and keeps a small per-session state
// machine (sticky model, tool-error escalation, monotonic tier upgrade).
//
// The package is pure Go and depends only on the standard library plus gjson,
// viper, go-redis and (in tests) miniredis/testify.
package autorouter

import "strings"

// Mode is the auto-router operating mode.
type Mode string

const (
	ModeOff    Mode = "off"
	ModeShadow Mode = "shadow"
	ModeActive Mode = "active"
)

// ParseMode parses a mode name. It trims surrounding space and is
// case-insensitive; anything else is rejected.
func ParseMode(s string) (Mode, bool) {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "off":
		return ModeOff, true
	case "shadow":
		return ModeShadow, true
	case "active":
		return ModeActive, true
	default:
		return "", false
	}
}

// Tier is a routing quality tier.
type Tier string

const (
	TierEco      Tier = "eco"
	TierBalanced Tier = "balanced"
	TierQuality  Tier = "quality"
)

// ParseTier parses a tier name. It trims surrounding space and is
// case-insensitive; anything else is rejected.
func ParseTier(s string) (Tier, bool) {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "eco":
		return TierEco, true
	case "balanced":
		return TierBalanced, true
	case "quality":
		return TierQuality, true
	default:
		return "", false
	}
}

// Rank returns the tier's position: eco=0, balanced=1, quality=2. An unknown
// tier returns -1.
func (t Tier) Rank() int {
	switch t {
	case TierEco:
		return 0
	case TierBalanced:
		return 1
	case TierQuality:
		return 2
	default:
		return -1
	}
}

// TierByRank is the inverse of Rank.
func TierByRank(r int) (Tier, bool) {
	switch r {
	case 0:
		return TierEco, true
	case 1:
		return TierBalanced, true
	case 2:
		return TierQuality, true
	default:
		return "", false
	}
}

// RequestKind classifies a requested model name.
type RequestKind int

const (
	KindPassthrough  RequestKind = iota // not an auto* model
	KindAuto                            // "auto": dynamic routing
	KindExplicitTier                    // "auto:eco" / "auto:balanced" / "auto:quality"
	KindProfile                         // any other "auto:<slug>" in the auto namespace
)

// Request is the parsed form of a requested model name.
type Request struct {
	Model string
	Kind  RequestKind
	Tier  Tier
}

// ParseRequest parses a requested model name. It trims surrounding space.
// "auto" and the three Phase 1 names keep their legacy kinds; every other
// "auto:*" name is KindProfile (the router then looks the profile up and
// rejects unknown or disabled ones). Anything outside the auto namespace is a
// passthrough request.
func ParseRequest(model string) Request {
	m := strings.TrimSpace(model)
	switch m {
	case "auto":
		return Request{Model: m, Kind: KindAuto}
	case "auto:eco":
		return Request{Model: m, Kind: KindExplicitTier, Tier: TierEco}
	case "auto:balanced":
		return Request{Model: m, Kind: KindExplicitTier, Tier: TierBalanced}
	case "auto:quality":
		return Request{Model: m, Kind: KindExplicitTier, Tier: TierQuality}
	default:
		if IsAutoNamespace(m) {
			return Request{Model: m, Kind: KindProfile}
		}
		return Request{Model: m, Kind: KindPassthrough}
	}
}

// IsVirtualModel reports whether model is one of the four legal auto names.
// The match is exact and case-sensitive.
func IsVirtualModel(model string) bool {
	switch model {
	case "auto", "auto:eco", "auto:balanced", "auto:quality":
		return true
	default:
		return false
	}
}

// IsAutoNamespace reports whether model is in the reserved auto namespace:
// "auto" or any string starting with "auto:". The whole namespace is reserved,
// including "auto:", "auto:FOO", "auto:a/b" and unknown or disabled profiles;
// callers must check HasEnabledProfile before admitting a request.
func IsAutoNamespace(model string) bool {
	return model == "auto" || strings.HasPrefix(model, "auto:")
}

// IsAutoRequest is an alias of IsVirtualModel.
func IsAutoRequest(model string) bool { return IsVirtualModel(model) }
