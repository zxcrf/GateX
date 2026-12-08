package service

// GatexPricingNameKey (GateX-owned) is the key upstream's channel pricing gives
// a model name (normalizeChannelPricingModelName: trimmed, lower case, and for
// claude-* names '.' read as '-'). Two names with one key are one price entry:
// a channel listing both on one platform is refused (MODEL_PATTERN_CONFLICT,
// validateNoConflictingModels), and a name without an entry of its own is
// priced by the other's. The GateX catalog compares its public names (codes
// and aliases) with it; gatex_name_key() in migration gatex_0024 is the same
// rule in SQL.
func GatexPricingNameKey(name string) string { return normalizeChannelPricingModelName(name) }
