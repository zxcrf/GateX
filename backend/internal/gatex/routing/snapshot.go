package routing

import (
	"strings"
	"time"
)

// Snapshot is an immutable point-in-time view of routing policies, provider
// node attributes, and published catalog model primary/fallback layouts.
type Snapshot struct {
	Policies        map[int64]*Policy
	DefaultPolicyID int64
	Providers       map[int64]ProviderAttr
	Models          map[string]*ModelRoutingView // canonical lowercase code -> view
	LoadedAt        time.Time
}

func newEmptySnapshot() *Snapshot {
	return &Snapshot{
		Policies:  make(map[int64]*Policy),
		Providers: make(map[int64]ProviderAttr),
		Models:    make(map[string]*ModelRoutingView),
	}
}

var fallbackBuiltinPolicy = &Policy{
	Code:                   "default-affinity",
	Name:                   "Default",
	SelectionMode:          ModeDefault,
	StrategyParams:         StrategyParams{}.Normalized(),
	ModelFallbackEnabled:   true,
	VIPFastTierEnabled:     false,
	TTFTP99FallbackEnabled: false,
	Enabled:                true,
	IsDefault:              true,
	IsBuiltin:              true,
}

// ResolvePolicy selects the effective routing policy: explicit policyID (when
// enabled), else the snapshot's default policy, else a safe built-in fallback.
func (s *Snapshot) ResolvePolicy(policyID int64) *Policy {
	if s != nil {
		if policyID > 0 {
			if p := s.Policies[policyID]; p != nil && p.Enabled {
				return p
			}
		}
		if s.DefaultPolicyID > 0 {
			if p := s.Policies[s.DefaultPolicyID]; p != nil && p.Enabled {
				return p
			}
		}
	}
	return fallbackBuiltinPolicy
}

// ModelView returns the published model view for a model code (normalized), or nil.
func (s *Snapshot) ModelView(modelCode string) *ModelRoutingView {
	if s == nil {
		return nil
	}
	code := strings.ToLower(strings.TrimSpace(modelCode))
	if code == "" {
		return nil
	}
	return s.Models[code]
}

// ProviderAttrOf returns the provider attributes for accountID (defaulting to
// internal / normal / unrestricted when no explicit gatex_providers row exists).
func (s *Snapshot) ProviderAttrOf(accountID int64) ProviderAttr {
	if s != nil {
		if attr, ok := s.Providers[accountID]; ok {
			if attr.Region == "" {
				attr.Region = RegionInternal
			}
			if attr.PerformanceTier == "" {
				attr.PerformanceTier = TierNormal
			}
			return attr
		}
	}
	return ProviderAttr{
		AccountID:       accountID,
		Region:          RegionInternal,
		PerformanceTier: TierNormal,
	}
}
