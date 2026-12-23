package autorouter

import (
	"encoding/json"
	"fmt"
	"time"
)

// maxDBConfigBytes caps the persisted business-policy JSON.
const maxDBConfigBytes = 32 * 1024

// DBConfig is the business-policy layer the platform administrator may change
// in the settings table. Infrastructure fields (force_off, decision path,
// session internals, escalation threshold, circuit breaker, response headers)
// stay in YAML and are not part of this struct.
//
// Pointer fields distinguish "omitted" from an explicit zero value; omitted
// fields take the documented default.
type DBConfig struct {
	Mode                 Mode              `json:"mode,omitempty"`
	ShadowFallbackModel  *string           `json:"shadow_fallback_model,omitempty"`
	ShadowFallbackModels *[]string         `json:"shadow_fallback_models,omitempty"`
	ExposeInModelsList   *bool             `json:"expose_in_models_list,omitempty"`
	AllowTierFallback    *bool             `json:"allow_tier_fallback,omitempty"`
	ExplicitTierFallback *bool             `json:"explicit_tier_fallback,omitempty"`
	Bias                 BiasPreset        `json:"bias,omitempty"`
	ToolFloor            Tier              `json:"tool_floor,omitempty"`
	ToolErrorUpgrade     *bool             `json:"tool_error_upgrade,omitempty"`
	SessionTTLSec        *int              `json:"session_ttl_sec,omitempty"`
	DecisionServiceURL   *string           `json:"decision_service_url,omitempty"`
	DecisionTimeoutMS    *int              `json:"decision_timeout_ms,omitempty"`
	TierPools            map[Tier][]string `json:"tier_pools,omitempty"`
	Profiles             []Profile         `json:"profiles,omitempty"`
}

// StoredConfig is the JSON persisted in the settings table under the
// auto-router key: { "version": int, "config": DBConfig }.
type StoredConfig struct {
	Version int      `json:"version"`
	Config  DBConfig `json:"config"`
}

// ApplyDBConfig lays the business-policy layer over the YAML base. YAML-only
// fields are kept. A nil pointer, an empty string, a nil map or an empty
// profile list means "not set": the base value applies (or the documented
// default where the field has one). A non-nil pointer to an empty string
// clears the base value.
func ApplyDBConfig(base Config, db DBConfig) Config {
	c := base
	if db.Mode != "" {
		c.Mode = db.Mode
	}
	if db.ShadowFallbackModel != nil {
		c.ShadowFallbackModel = *db.ShadowFallbackModel
	}
	if db.ShadowFallbackModels != nil {
		c.ShadowFallbackModels = cloneStrings(*db.ShadowFallbackModels)
		// An explicit multi-model list (including empty []) supersedes the
		// legacy singular fallback inherited from YAML unless the caller also
		// passed shadow_fallback_model.
		if db.ShadowFallbackModel == nil {
			c.ShadowFallbackModel = ""
		}
	}
	if db.ExposeInModelsList != nil {
		c.ExposeInModelsList = *db.ExposeInModelsList
	} else {
		c.ExposeInModelsList = true
	}
	if db.AllowTierFallback != nil {
		c.AllowTierFallback = *db.AllowTierFallback
	} else {
		c.AllowTierFallback = true
	}
	if db.ExplicitTierFallback != nil {
		c.ExplicitTierFallback = *db.ExplicitTierFallback
	} else {
		c.ExplicitTierFallback = false
	}
	if db.Bias != "" {
		c.Bias = db.Bias
	} else {
		c.Bias = BiasBalanced
	}
	if db.ToolFloor != "" {
		c.ToolFloor = db.ToolFloor
	} else {
		c.ToolFloor = TierBalanced
	}
	if db.ToolErrorUpgrade != nil {
		c.ToolErrorUpgrade = *db.ToolErrorUpgrade
	} else {
		c.ToolErrorUpgrade = true
	}
	if db.SessionTTLSec != nil {
		c.Session.TTL = time.Duration(*db.SessionTTLSec) * time.Second
	} else {
		c.Session.TTL = 30 * time.Minute
	}
	if db.DecisionServiceURL != nil {
		c.DecisionServiceURL = *db.DecisionServiceURL
	}
	if db.DecisionTimeoutMS != nil {
		c.DecisionTimeout = time.Duration(*db.DecisionTimeoutMS) * time.Millisecond
	} else {
		c.DecisionTimeout = 250 * time.Millisecond
	}
	if db.TierPools != nil {
		c.TierPools = cloneTierPools(db.TierPools)
	}
	if len(db.Profiles) > 0 {
		c.Profiles = cloneProfiles(db.Profiles)
	} else {
		c.Profiles = DefaultProfiles()
	}
	// Deliberately not normalized: Validate must see what the operator wrote,
	// not a value repaired into legality. Router.New normalizes what it serves.
	return canonicalizeConfig(c)
}

// Validate checks the DB config: JSON size, profile invariants, tier bounds
// and the shadow fallback rule, over base. Callers must pass the YAML
// configuration that applies on this instance: a config that is valid over the
// defaults may still be invalid over the deployment's (a shadow mode with the
// fallback only in YAML, a decision timeout the router refuses).
func (db DBConfig) Validate(base Config) error {
	raw, err := json.Marshal(db)
	if err != nil {
		return err
	}
	if len(raw) > maxDBConfigBytes {
		return fmt.Errorf("autorouter: db config JSON is %d bytes (max %d)", len(raw), maxDBConfigBytes)
	}
	return ApplyDBConfig(base, db).Validate()
}
