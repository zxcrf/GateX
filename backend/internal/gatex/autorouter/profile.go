package autorouter

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"regexp"
	"sort"
	"strings"
)

// RoutingMode is how a profile picks its tier.
type RoutingMode string

const (
	RoutingModeDynamic RoutingMode = "dynamic"
	RoutingModeFixed   RoutingMode = "fixed"
)

// ParseRoutingMode parses a routing mode. It trims surrounding space and is
// case-insensitive; anything else is rejected.
func ParseRoutingMode(s string) (RoutingMode, bool) {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "dynamic":
		return RoutingModeDynamic, true
	case "fixed":
		return RoutingModeFixed, true
	default:
		return "", false
	}
}

// BiasPreset is the classifier-score threshold preset of a dynamic profile.
type BiasPreset string

const (
	BiasCost     BiasPreset = "cost"
	BiasBalanced BiasPreset = "balanced"
	BiasQuality  BiasPreset = "quality"
)

// ParseBiasPreset parses a bias preset. It trims surrounding space and is
// case-insensitive; anything else is rejected.
func ParseBiasPreset(s string) (BiasPreset, bool) {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "cost":
		return BiasCost, true
	case "balanced":
		return BiasBalanced, true
	case "quality":
		return BiasQuality, true
	default:
		return "", false
	}
}

// Profile is one externally visible routing policy ("auto" or "auto:<slug>").
type Profile struct {
	ID               string            `json:"id" mapstructure:"id"`
	ModelName        string            `json:"model_name" mapstructure:"model_name"`
	Label            string            `json:"label" mapstructure:"label"`
	Description      string            `json:"description" mapstructure:"description"`
	Builtin          bool              `json:"builtin" mapstructure:"builtin"`
	Enabled          bool              `json:"enabled" mapstructure:"enabled"`
	RoutingMode      RoutingMode       `json:"routing_mode" mapstructure:"routing_mode"`
	Bias             BiasPreset        `json:"bias" mapstructure:"bias"`
	MinTier          Tier              `json:"min_tier" mapstructure:"min_tier"`
	MaxTier          Tier              `json:"max_tier" mapstructure:"max_tier"`
	FixedTier        Tier              `json:"fixed_tier" mapstructure:"fixed_tier"`
	Sticky           bool              `json:"sticky" mapstructure:"sticky"`
	ToolErrorUpgrade bool              `json:"tool_error_upgrade" mapstructure:"tool_error_upgrade"`
	TierOverrides    map[Tier][]string `json:"tier_overrides,omitempty" mapstructure:"tier_overrides"`
	// Mode overrides the global mode for this entry only: "" follows the
	// global mode, "shadow" observes this entry, "active" serves it. "off" is
	// not allowed here (disable the entry with Enabled instead).
	Mode Mode `json:"mode,omitempty" mapstructure:"mode"`
	// ShadowFallbackModel is this entry's shadow fallback; empty reuses the
	// global ShadowFallbackModel. It must not be an auto model.
	ShadowFallbackModel string `json:"shadow_fallback_model,omitempty" mapstructure:"shadow_fallback_model"`
	// ShadowFallbackModels is this entry's multi-model shadow fallback list.
	// It is tried before the legacy singular ShadowFallbackModel. Entries must
	// not be auto models; an empty list is allowed.
	ShadowFallbackModels []string `json:"shadow_fallback_models,omitempty" mapstructure:"shadow_fallback_models"`
	// CanaryGroupIDs are the groups that skip shadow mode and take the formal
	// routing path even when this entry's effective mode is shadow.
	CanaryGroupIDs []int64 `json:"canary_group_ids,omitempty" mapstructure:"canary_group_ids"`
	// AllowedGroupIDs restricts who may call this entry. Empty means everyone.
	// The builtin auto entry must not set it.
	AllowedGroupIDs []int64 `json:"allowed_group_ids,omitempty" mapstructure:"allowed_group_ids"`
}

// EffectiveProfileMode is the mode a profile actually runs under: the global
// switch is the master gate (off wins), then the profile's own override, then
// the global mode.
func EffectiveProfileMode(cfg Config, profile Profile) Mode {
	if cfg.ForceOff || cfg.Mode == ModeOff {
		return ModeOff
	}
	if profile.Mode != "" {
		return profile.Mode
	}
	return cfg.Mode
}

// EffectiveShadowFallbacks is the ordered shadow fallback list: the profile's
// multi-model list, its legacy singular fallback, the global multi-model list,
// then the global legacy singular fallback. Empty entries and auto models are
// skipped; duplicates are removed.
func EffectiveShadowFallbacks(cfg Config, profile Profile) []string {
	out := make([]string, 0, len(profile.ShadowFallbackModels)+len(cfg.ShadowFallbackModels)+2)
	seen := make(map[string]struct{}, cap(out))
	add := func(code string) {
		code = strings.TrimSpace(code)
		if code == "" || IsAutoNamespace(code) {
			return
		}
		if _, ok := seen[code]; ok {
			return
		}
		seen[code] = struct{}{}
		out = append(out, code)
	}
	for _, code := range profile.ShadowFallbackModels {
		add(code)
	}
	add(profile.ShadowFallbackModel)
	for _, code := range cfg.ShadowFallbackModels {
		add(code)
	}
	add(cfg.ShadowFallbackModel)
	return out
}

// EffectiveShadowFallback is the first effective shadow fallback, or "" when
// none is configured. The router resolves the full list and falls back to the
// baseline tier pools when every configured fallback is unavailable.
func EffectiveShadowFallback(cfg Config, profile Profile) string {
	if fbs := EffectiveShadowFallbacks(cfg, profile); len(fbs) > 0 {
		return fbs[0]
	}
	return ""
}

// IsCanaryGroup reports whether groupID is in the entry's canary list.
func (p Profile) IsCanaryGroup(groupID int64) bool {
	for _, id := range p.CanaryGroupIDs {
		if id == groupID {
			return true
		}
	}
	return false
}

// AllowsGroup reports whether groupID may call this entry. An empty
// AllowedGroupIDs allows every group.
func (p Profile) AllowsGroup(groupID int64) bool {
	if len(p.AllowedGroupIDs) == 0 {
		return true
	}
	for _, id := range p.AllowedGroupIDs {
		if id == groupID {
			return true
		}
	}
	return false
}

const (
	maxProfiles   = 32
	maxPoolModels = 32
)

var profileSlug = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]{0,31}$`)

// DefaultProfiles returns the four preset profiles generated when a config
// carries no profiles: the builtin dynamic "auto" plus the three fixed
// Phase 1 names. The slice is fresh on every call.
func DefaultProfiles() []Profile {
	return []Profile{
		{
			ID:               "auto",
			ModelName:        "auto",
			Label:            "自动",
			Description:      "按请求复杂度在 eco / balanced / quality 之间动态选择",
			Builtin:          true,
			Enabled:          true,
			RoutingMode:      RoutingModeDynamic,
			// Empty inherits cfg.Bias (default balanced) so the top-level
			// bias switch controls the main auto entry out of the box.
			Bias:             "",
			MinTier:          TierEco,
			MaxTier:          TierQuality,
			Sticky:           true,
			ToolErrorUpgrade: true,
		},
		{
			ID:          "eco",
			ModelName:   "auto:eco",
			Label:       "经济",
			Description: "固定使用 eco 档位",
			Enabled:     true,
			RoutingMode: RoutingModeFixed,
			FixedTier:   TierEco,
		},
		{
			ID:          "balanced",
			ModelName:   "auto:balanced",
			Label:       "均衡",
			Description: "固定使用 balanced 档位",
			Enabled:     true,
			RoutingMode: RoutingModeFixed,
			FixedTier:   TierBalanced,
		},
		{
			ID:          "quality",
			ModelName:   "auto:quality",
			Label:       "高质量",
			Description: "固定使用 quality 档位",
			Enabled:     true,
			RoutingMode: RoutingModeFixed,
			FixedTier:   TierQuality,
		},
	}
}

// effectiveProfiles returns profiles, or the presets when none are configured.
func effectiveProfiles(profiles []Profile) []Profile {
	if len(profiles) == 0 {
		return DefaultProfiles()
	}
	return profiles
}

// validateProfiles checks the profile invariants: unique ids and model names,
// the builtin "auto" profile, the auto:<slug> namespace, the id/model_name
// pairing, tier bounds, group restrictions and the per-pool model cap.
func validateProfiles(profiles []Profile) error {
	profiles = effectiveProfiles(profiles)
	if len(profiles) > maxProfiles {
		return fmt.Errorf("autorouter: %d profiles exceeds %d", len(profiles), maxProfiles)
	}
	ids := make(map[string]struct{}, len(profiles))
	names := make(map[string]struct{}, len(profiles))
	autoFound := false
	for i := range profiles {
		p := profiles[i]
		id := strings.TrimSpace(p.ID)
		if id == "" {
			return fmt.Errorf("autorouter: profile[%d]: id is required", i)
		}
		if _, ok := ids[id]; ok {
			return fmt.Errorf("autorouter: duplicate profile id %q", id)
		}
		ids[id] = struct{}{}
		name := strings.TrimSpace(p.ModelName)
		if name == "" {
			return fmt.Errorf("autorouter: profile %q: model_name is required", id)
		}
		if _, ok := names[name]; ok {
			return fmt.Errorf("autorouter: duplicate profile model_name %q", name)
		}
		names[name] = struct{}{}
		if name == "auto" {
			autoFound = true
			if id != "auto" {
				return fmt.Errorf("autorouter: profile %q: auto profile id must be auto", id)
			}
			if !p.Builtin {
				return fmt.Errorf("autorouter: profile %q: auto must be builtin", id)
			}
			if !p.Enabled {
				return fmt.Errorf("autorouter: profile %q: auto must be enabled", id)
			}
			if p.RoutingMode != RoutingModeDynamic {
				return fmt.Errorf("autorouter: profile %q: auto must be dynamic", id)
			}
			if len(p.AllowedGroupIDs) > 0 {
				return fmt.Errorf("autorouter: profile %q: auto must not set allowed_group_ids", id)
			}
		} else {
			if p.Builtin {
				return fmt.Errorf("autorouter: profile %q: only auto may be builtin", id)
			}
			if !strings.HasPrefix(name, "auto:") {
				return fmt.Errorf("autorouter: profile %q: model_name %q must be auto or auto:<slug>", id, name)
			}
			slug := strings.TrimPrefix(name, "auto:")
			if !profileSlug.MatchString(slug) {
				return fmt.Errorf("autorouter: profile %q: illegal slug %q", id, slug)
			}
			if name != "auto:"+id {
				return fmt.Errorf("autorouter: profile %q: model_name %q must be auto:%s", id, name, id)
			}
		}
		switch p.RoutingMode {
		case RoutingModeDynamic:
			if _, ok := ParseTier(string(p.MinTier)); !ok {
				return fmt.Errorf("autorouter: profile %q: illegal min_tier %q", id, p.MinTier)
			}
			if _, ok := ParseTier(string(p.MaxTier)); !ok {
				return fmt.Errorf("autorouter: profile %q: illegal max_tier %q", id, p.MaxTier)
			}
			if p.MinTier.Rank() > p.MaxTier.Rank() {
				return fmt.Errorf("autorouter: profile %q: min_tier %q > max_tier %q", id, p.MinTier, p.MaxTier)
			}
		case RoutingModeFixed:
			if _, ok := ParseTier(string(p.FixedTier)); !ok {
				return fmt.Errorf("autorouter: profile %q: illegal fixed_tier %q", id, p.FixedTier)
			}
		default:
			return fmt.Errorf("autorouter: profile %q: illegal routing_mode %q", id, p.RoutingMode)
		}
		if p.Bias != "" {
			if _, ok := ParseBiasPreset(string(p.Bias)); !ok {
				return fmt.Errorf("autorouter: profile %q: illegal bias %q", id, p.Bias)
			}
		}
		if p.Mode != "" && p.Mode != ModeShadow && p.Mode != ModeActive {
			return fmt.Errorf("autorouter: profile %q: illegal mode %q (must be empty, shadow or active)", id, p.Mode)
		}
		if fb := strings.TrimSpace(p.ShadowFallbackModel); fb != "" && IsAutoNamespace(fb) {
			return fmt.Errorf("autorouter: profile %q: shadow_fallback_model %q must not be an auto model", id, fb)
		}
		for _, fb := range p.ShadowFallbackModels {
			if IsAutoNamespace(fb) {
				return fmt.Errorf("autorouter: profile %q: shadow_fallback_models %q must not be an auto model", id, fb)
			}
		}
		for _, gid := range p.CanaryGroupIDs {
			if gid <= 0 {
				return fmt.Errorf("autorouter: profile %q: illegal canary_group_ids entry %d", id, gid)
			}
		}
		for _, gid := range p.AllowedGroupIDs {
			if gid <= 0 {
				return fmt.Errorf("autorouter: profile %q: illegal allowed_group_ids entry %d", id, gid)
			}
		}
		for tier, pool := range p.TierOverrides {
			if _, ok := ParseTier(string(tier)); !ok {
				return fmt.Errorf("autorouter: profile %q: illegal tier_overrides key %q", id, tier)
			}
			if len(pool) > maxPoolModels {
				return fmt.Errorf("autorouter: profile %q: tier_overrides[%s] has %d models (max %d)", id, tier, len(pool), maxPoolModels)
			}
			for _, code := range pool {
				if strings.TrimSpace(code) == "" {
					return fmt.Errorf("autorouter: profile %q: tier_overrides[%s] has an empty model code", id, tier)
				}
			}
		}
	}
	if !autoFound {
		return fmt.Errorf("autorouter: profiles must contain the builtin auto profile")
	}
	return nil
}

// validateTierPools checks the global tier pools: known tier keys, at most
// maxPoolModels models per pool, and no empty model codes.
func validateTierPools(pools map[Tier][]string) error {
	for tier, pool := range pools {
		if _, ok := ParseTier(string(tier)); !ok {
			return fmt.Errorf("autorouter: illegal tier pool key %q", tier)
		}
		if len(pool) > maxPoolModels {
			return fmt.Errorf("autorouter: tier pool %q has %d models (max %d)", tier, len(pool), maxPoolModels)
		}
		for _, code := range pool {
			if strings.TrimSpace(code) == "" {
				return fmt.Errorf("autorouter: tier pool %q has an empty model code", tier)
			}
		}
	}
	return nil
}

func cloneTierPools(pools map[Tier][]string) map[Tier][]string {
	if pools == nil {
		return map[Tier][]string{}
	}
	out := make(map[Tier][]string, len(pools))
	for tier, pool := range pools {
		out[tier] = append([]string(nil), pool...)
	}
	return out
}

func cloneProfiles(profiles []Profile) []Profile {
	if profiles == nil {
		return nil
	}
	out := make([]Profile, len(profiles))
	for i, p := range profiles {
		out[i] = p
		if p.TierOverrides != nil {
			out[i].TierOverrides = make(map[Tier][]string, len(p.TierOverrides))
			for tier, pool := range p.TierOverrides {
				out[i].TierOverrides[tier] = append([]string(nil), pool...)
			}
		}
		out[i].ShadowFallbackModels = cloneStrings(p.ShadowFallbackModels)
		out[i].CanaryGroupIDs = cloneInt64s(p.CanaryGroupIDs)
		out[i].AllowedGroupIDs = cloneInt64s(p.AllowedGroupIDs)
	}
	return out
}

func cloneStrings(in []string) []string {
	if in == nil {
		return nil
	}
	return append([]string(nil), in...)
}

func cloneInt64s(in []int64) []int64 {
	if in == nil {
		return nil
	}
	return append([]int64(nil), in...)
}

// canonicalizeConfig lowercases the enum-like values that ParseTier and
// ParseBiasPreset accept case-insensitively, so the router's case-sensitive
// switches see the canonical spelling. Invalid values are left untouched for
// Validate to reject.
func canonicalizeConfig(c Config) Config {
	if m, ok := ParseMode(string(c.Mode)); ok {
		c.Mode = m
	}
	c.ShadowFallbackModel = strings.TrimSpace(c.ShadowFallbackModel)
	c.ShadowFallbackModels = trimAndDropEmpty(c.ShadowFallbackModels)
	c.DecisionServiceAllowedHosts = trimAndDropEmpty(c.DecisionServiceAllowedHosts)
	c.DecisionServiceURL = strings.TrimSpace(c.DecisionServiceURL)
	if b, ok := ParseBiasPreset(string(c.Bias)); ok {
		c.Bias = b
	}
	if t, ok := ParseTier(string(c.ToolFloor)); ok {
		c.ToolFloor = t
	}
	if c.TierPools != nil {
		pools := make(map[Tier][]string, len(c.TierPools))
		for tier, pool := range c.TierPools {
			key := tier
			if t, ok := ParseTier(string(tier)); ok {
				key = t
			}
			pools[key] = trimCodes(pool)
		}
		c.TierPools = pools
	}
	if len(c.Profiles) > 0 {
		profiles := make([]Profile, len(c.Profiles))
		for i, p := range c.Profiles {
			p.ID = strings.TrimSpace(p.ID)
			p.ModelName = strings.TrimSpace(p.ModelName)
			if m, ok := ParseRoutingMode(string(p.RoutingMode)); ok {
				p.RoutingMode = m
			}
			if t, ok := ParseTier(string(p.MinTier)); ok {
				p.MinTier = t
			}
			if t, ok := ParseTier(string(p.MaxTier)); ok {
				p.MaxTier = t
			}
			if t, ok := ParseTier(string(p.FixedTier)); ok {
				p.FixedTier = t
			}
			if b, ok := ParseBiasPreset(string(p.Bias)); ok {
				p.Bias = b
			}
			if m, ok := ParseMode(string(p.Mode)); ok {
				p.Mode = m
			}
			p.ShadowFallbackModel = strings.TrimSpace(p.ShadowFallbackModel)
			p.ShadowFallbackModels = trimAndDropEmpty(p.ShadowFallbackModels)
			p.CanaryGroupIDs = cloneInt64s(p.CanaryGroupIDs)
			p.AllowedGroupIDs = cloneInt64s(p.AllowedGroupIDs)
			if p.TierOverrides != nil {
				overrides := make(map[Tier][]string, len(p.TierOverrides))
				for tier, pool := range p.TierOverrides {
					key := tier
					if t, ok := ParseTier(string(tier)); ok {
						key = t
					}
					overrides[key] = trimCodes(pool)
				}
				p.TierOverrides = overrides
			}
			profiles[i] = p
		}
		c.Profiles = profiles
	}
	return c
}

// trimCodes trims each model code. It keeps empty entries so validation can
// refuse them instead of silently shrinking a pool.
func trimCodes(codes []string) []string {
	if codes == nil {
		return nil
	}
	out := make([]string, len(codes))
	for i, code := range codes {
		out[i] = strings.TrimSpace(code)
	}
	return out
}

// trimAndDropEmpty trims each entry and drops empty ones. It is used for the
// optional shadow fallback and allowed-host lists, where an empty entry means
// "not set".
func trimAndDropEmpty(codes []string) []string {
	if codes == nil {
		return nil
	}
	out := make([]string, 0, len(codes))
	for _, code := range codes {
		code = strings.TrimSpace(code)
		if code == "" {
			continue
		}
		out = append(out, code)
	}
	return out
}

// Profile returns the profile whose model_name is model.
func (c Config) Profile(model string) (Profile, bool) {
	m := strings.TrimSpace(model)
	for _, p := range effectiveProfiles(c.Profiles) {
		if p.ModelName == m {
			return p, true
		}
	}
	return Profile{}, false
}

// HasEnabledProfile reports whether model names an existing, enabled profile.
func (c Config) HasEnabledProfile(model string) bool {
	p, ok := c.Profile(model)
	return ok && p.Enabled
}

// effectiveBias returns the profile's bias, else the global bias, else
// balanced.
func effectiveBias(profile Profile, cfg Config) BiasPreset {
	if b, ok := ParseBiasPreset(string(profile.Bias)); ok {
		return b
	}
	if b, ok := ParseBiasPreset(string(cfg.Bias)); ok {
		return b
	}
	return BiasBalanced
}

// clampTier clamps tier into [minTier, maxTier]. Invalid bounds leave tier
// unchanged.
func clampTier(tier, minTier, maxTier Tier) Tier {
	minRank, maxRank := minTier.Rank(), maxTier.Rank()
	if minRank < 0 || maxRank < 0 || minRank > maxRank {
		return tier
	}
	if tier.Rank() < minRank {
		return minTier
	}
	if tier.Rank() > maxRank {
		return maxTier
	}
	return tier
}

// profileTierRange returns the profile's [min, max] ranks, or the full range
// when the bounds are invalid.
func profileTierRange(profile Profile) (minRank, maxRank int) {
	minRank, maxRank = profile.MinTier.Rank(), profile.MaxTier.Rank()
	if minRank < 0 || maxRank < 0 || minRank > maxRank {
		return 0, 2
	}
	return minRank, maxRank
}

// generationProfile is the routing-relevant part of a Profile hashed into the
// config generation. Labels and descriptions are cosmetic and excluded.
type generationProfile struct {
	ID               string            `json:"id"`
	ModelName        string            `json:"model_name"`
	Enabled          bool              `json:"enabled"`
	RoutingMode      RoutingMode       `json:"routing_mode"`
	Bias             BiasPreset        `json:"bias"`
	MinTier          Tier              `json:"min_tier"`
	MaxTier          Tier              `json:"max_tier"`
	FixedTier        Tier              `json:"fixed_tier"`
	Sticky           bool              `json:"sticky"`
	ToolErrorUpgrade bool              `json:"tool_error_upgrade"`
	TierOverrides    map[Tier][]string `json:"tier_overrides,omitempty"`
	CanaryGroupIDs   []int64           `json:"canary_group_ids,omitempty"`
}

type generationConfig struct {
	AllowTierFallback    bool                `json:"allow_tier_fallback"`
	ExplicitTierFallback bool                `json:"explicit_tier_fallback"`
	Bias                 BiasPreset          `json:"bias"`
	ToolFloor            Tier                `json:"tool_floor"`
	ToolErrorUpgrade     bool                `json:"tool_error_upgrade"`
	TierPools            map[Tier][]string   `json:"tier_pools"`
	Profiles             []generationProfile `json:"profiles"`
}

// Generation returns the first 12 hex characters of the SHA-256 of the
// canonical JSON of the effective routing rules. It changes whenever a rule
// that picks a tier or a model changes, so sticky state from an older config
// is not reused.
//
// Only routing rules are hashed. The serving mode and the shadow fallback are
// excluded (they do not change how a session is routed, and shadow sessions
// already have their own key namespace), and so is the whole infrastructure
// layer — decision service address and timeout, circuit breaker, session TTL
// and dwell, escalation threshold — whose changes must not throw away live
// sessions.
func (c Config) Generation() string {
	profiles := effectiveProfiles(c.Profiles)
	genProfiles := make([]generationProfile, 0, len(profiles))
	for _, p := range profiles {
		genProfiles = append(genProfiles, generationProfile{
			ID:               p.ID,
			ModelName:        p.ModelName,
			Enabled:          p.Enabled,
			RoutingMode:      p.RoutingMode,
			Bias:             p.Bias,
			MinTier:          p.MinTier,
			MaxTier:          p.MaxTier,
			FixedTier:        p.FixedTier,
			Sticky:           p.Sticky,
			ToolErrorUpgrade: p.ToolErrorUpgrade,
			TierOverrides:    p.TierOverrides,
			CanaryGroupIDs:   p.CanaryGroupIDs,
		})
	}
	sort.Slice(genProfiles, func(i, j int) bool { return genProfiles[i].ModelName < genProfiles[j].ModelName })
	g := generationConfig{
		AllowTierFallback:    c.AllowTierFallback,
		ExplicitTierFallback: c.ExplicitTierFallback,
		Bias:                 c.Bias,
		ToolFloor:            c.ToolFloor,
		ToolErrorUpgrade:     c.ToolErrorUpgrade,
		TierPools:            c.TierPools,
		Profiles:             genProfiles,
	}
	raw, err := json.Marshal(g)
	if err != nil {
		return ""
	}
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:])[:12]
}
