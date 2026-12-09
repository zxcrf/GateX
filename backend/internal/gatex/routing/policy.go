// Package routing implements GateX's protocol-agnostic scheduling policy
// templates, account health tracking (TTFT/TPOT EWMA + TTFT P99 rolling
// window), smooth weighted credit tracking, and unified candidate ranking for
// all gateway protocols (OpenAI/CN, Anthropic, Gemini).
package routing

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"
)

// Selection modes (4 Strict-Priority templates).
const (
	ModeDefault = "default"
	ModeTTFT    = "ttft"
	ModeTPOT    = "tpot"
	ModeWeight  = "weight"
)

// Provider region values.
const (
	RegionInternal = "internal"
	RegionExternal = "external"
)

// Provider performance tiers.
const (
	TierNormal = "normal"
	TierFast   = "fast"
)

// Catalog source roles.
const (
	RolePrimary  = "primary"
	RoleFallback = "fallback"
)

// VIP fast-tier enforcement actions.
const (
	VIPActionPreferOnly = "prefer_only"
	VIPActionHardFilter = "hard_filter"
)

// Validation limits and defaults.
const (
	MaxCodeLen                        = 64
	MaxNameLen                        = 100
	MaxDescLen                        = 500
	DefaultTieEpsilonRatio            = 0.15
	DefaultAffinityTolerance          = 10
	DefaultStaleProbeSec              = 300
	MaxWeightAffinityTol              = 1000
	MaxStaleProbeSec                  = 3600
	DefaultTTFTP99WindowMs            = 900_000 // 15 minutes
	DefaultTTFTFreshnessMs            = 120_000 // 2 minutes
	DefaultHalfOpenLeaseSec           = 120     // 2 minutes
	DefaultTTFTP99MinSamples          = 10
	DefaultTTFTP99ConsecutiveBreaches = 3
	DefaultTTFTP99DynamicRatio        = 1.5
	DefaultTTFTP99DynamicBufferMs     = 500.0
	MaxTTFTWindowSamples              = 500
)

var (
	ErrPolicyNotFound       = errors.New("gatex routing: policy not found")
	ErrPolicyCodeTaken      = errors.New("gatex routing: policy code already exists")
	ErrPolicyNameTaken      = errors.New("gatex routing: policy name already exists")
	ErrPolicyInUse          = errors.New("gatex routing: policy is referenced by active queues or templates")
	ErrPolicyBuiltinLocked  = errors.New("gatex routing: built-in policy code cannot be changed or deleted")
	ErrDefaultCannotDisable = errors.New("gatex routing: the default policy cannot be disabled")
	ErrInvalidInput         = errors.New("gatex routing: invalid input")
)

// InputError identifies a single invalid request field; it wraps ErrInvalidInput.
type InputError struct {
	Field  string
	Reason string
}

func (e *InputError) Error() string {
	return fmt.Sprintf("gatex routing: invalid %s: %s", e.Field, e.Reason)
}

func (e *InputError) Unwrap() error { return ErrInvalidInput }

func invalid(field, reason string) error { return &InputError{Field: field, Reason: reason} }

// PolicyRef identifies a QoS queue or template referencing a routing policy.
type PolicyRef struct {
	Kind string `json:"kind"` // "queue" | "template"
	ID   int64  `json:"id"`
	Code string `json:"code"`
	Name string `json:"name"`
}

// InUseError explains why a routing policy cannot be deleted or disabled.
type InUseError struct {
	PolicyID int64
	Refs     []PolicyRef
}

func (e *InUseError) Error() string {
	return fmt.Sprintf("%v (policy %d, %d refs)", ErrPolicyInUse, e.PolicyID, len(e.Refs))
}

func (e *InUseError) Unwrap() error { return ErrPolicyInUse }

// ReferenceChecker lists queues/templates currently referencing policyID.
type ReferenceChecker func(ctx context.Context, policyID int64) ([]PolicyRef, error)

// StrategyParams holds fine-tuning knobs stored in strategy_params JSONB.
type StrategyParams struct {
	TieEpsilonRatio         float64 `json:"tie_epsilon_ratio,omitempty"`
	WeightAffinityTolerance int     `json:"weight_affinity_tolerance,omitempty"`
	StaleProbeSec           int     `json:"stale_probe_sec,omitempty"`
	VIPFastTierAction       string  `json:"vip_fast_tier_action,omitempty"`
	VIPCrossPriority        bool    `json:"vip_cross_priority,omitempty"`
}

// Normalized returns a copy with defaults filled for zero fields.
func (p StrategyParams) Normalized() StrategyParams {
	if p.TieEpsilonRatio <= 0 || p.TieEpsilonRatio >= 1 {
		p.TieEpsilonRatio = DefaultTieEpsilonRatio
	}
	if p.WeightAffinityTolerance <= 0 {
		p.WeightAffinityTolerance = DefaultAffinityTolerance
	}
	if p.StaleProbeSec <= 0 {
		p.StaleProbeSec = DefaultStaleProbeSec
	}
	if p.VIPFastTierAction == "" {
		p.VIPFastTierAction = VIPActionPreferOnly
	}
	return p
}

// Validate checks StrategyParams ranges.
func (p StrategyParams) Validate() error {
	if p.TieEpsilonRatio < 0 || p.TieEpsilonRatio >= 1 {
		return invalid("strategy_params.tie_epsilon_ratio", "must be in [0, 1)")
	}
	if p.WeightAffinityTolerance < 0 || p.WeightAffinityTolerance > MaxWeightAffinityTol {
		return invalid("strategy_params.weight_affinity_tolerance", "must be between 0 and 1000")
	}
	if p.StaleProbeSec < 0 || p.StaleProbeSec > MaxStaleProbeSec {
		return invalid("strategy_params.stale_probe_sec", "must be between 0 and 3600")
	}
	if p.VIPFastTierAction != "" && p.VIPFastTierAction != VIPActionPreferOnly && p.VIPFastTierAction != VIPActionHardFilter {
		return invalid("strategy_params.vip_fast_tier_action", "must be prefer_only or hard_filter")
	}
	return nil
}

// Policy represents one row of gatex_routing_policies.
type Policy struct {
	ID                     int64
	Code                   string
	Name                   string
	Description            string
	SelectionMode          string
	StrategyParams         StrategyParams
	TTFTP99FallbackEnabled bool
	ModelFallbackEnabled   bool
	VIPFastTierEnabled     bool
	SensitiveHardFilter    bool
	Enabled                bool
	IsDefault              bool
	IsBuiltin              bool
	CreatedByMemberID      int64
	UpdatedByMemberID      int64
	CreatedAt              time.Time
	UpdatedAt              time.Time
	Refs                   []PolicyRef // populated on read when ReferenceChecker is wired
}

// CreateInput creates a routing policy template.
type CreateInput struct {
	Code                   string
	Name                   string
	Description            string
	SelectionMode          string
	StrategyParams         StrategyParams
	TTFTP99FallbackEnabled bool
	ModelFallbackEnabled   *bool
	VIPFastTierEnabled     *bool
	SensitiveHardFilter    bool
	Enabled                *bool
	IsDefault              bool
}

// UpdateInput updates an existing routing policy template.
type UpdateInput struct {
	Code                   *string
	Name                   string
	Description            string
	SelectionMode          string
	StrategyParams         StrategyParams
	TTFTP99FallbackEnabled bool
	ModelFallbackEnabled   bool
	VIPFastTierEnabled     bool
	SensitiveHardFilter    bool
}

// ProviderAttr holds per-account routing attributes stored in gatex_providers.
type ProviderAttr struct {
	AccountID          int64
	Region             string // "internal" | "external"
	PerformanceTier    string // "normal" | "fast"
	TTFTP99ThresholdMs int    // 0 = dynamic (prev_p99 * 1.1)
	MaxDataLevel       int    // 0 = unrestricted
}

// ModelRoutingView holds published catalog routing metadata for one canonical model code.
type ModelRoutingView struct {
	ModelID              int64
	Code                 string
	Platform             string
	PrimaryAccountIDs    map[int64]struct{}
	FallbackAccountOrder []int64
	FallbackModelCodes   []string
}

var codeRe = regexp.MustCompile(`^[a-z][a-z0-9_-]{1,63}$`)

func ValidSelectionMode(mode string) bool {
	return mode == ModeDefault || mode == ModeTTFT || mode == ModeTPOT || mode == ModeWeight
}

func ValidRegion(region string) bool {
	return region == RegionInternal || region == RegionExternal
}

func ValidPerformanceTier(tier string) bool {
	return tier == TierNormal || tier == TierFast
}

func hasControl(s string) bool {
	if !utf8.ValidString(s) {
		return true
	}
	for _, r := range s {
		if r < 0x20 || r == 0x7f {
			return true
		}
	}
	return false
}

// ValidateCreate normalizes and validates CreateInput.
func ValidateCreate(in *CreateInput) error {
	if in == nil {
		return invalid("request", "required")
	}
	in.Code = strings.ToLower(strings.TrimSpace(in.Code))
	in.Name = strings.TrimSpace(in.Name)
	in.Description = strings.TrimSpace(in.Description)
	in.SelectionMode = strings.TrimSpace(in.SelectionMode)
	if in.SelectionMode == "" {
		in.SelectionMode = ModeDefault
	}
	if !codeRe.MatchString(in.Code) {
		return invalid("code", "2 to 64 lowercase letters, digits, _ or -, starting with a letter")
	}
	if in.Name == "" || utf8.RuneCountInString(in.Name) > MaxNameLen || hasControl(in.Name) {
		return invalid("name", "required, at most 100 characters")
	}
	if utf8.RuneCountInString(in.Description) > MaxDescLen || !utf8.ValidString(in.Description) || strings.ContainsRune(in.Description, 0) {
		return invalid("description", "at most 500 characters")
	}
	if !ValidSelectionMode(in.SelectionMode) {
		return invalid("selection_mode", "must be default, ttft, tpot or weight")
	}
	if err := in.StrategyParams.Validate(); err != nil {
		return err
	}
	enabled := in.Enabled == nil || *in.Enabled
	if in.IsDefault && !enabled {
		return ErrDefaultCannotDisable
	}
	return nil
}

// ValidateUpdate normalizes and validates UpdateInput.
func ValidateUpdate(in *UpdateInput) error {
	if in == nil {
		return invalid("request", "required")
	}
	if in.Code != nil {
		c := strings.ToLower(strings.TrimSpace(*in.Code))
		if !codeRe.MatchString(c) {
			return invalid("code", "2 to 64 lowercase letters, digits, _ or -, starting with a letter")
		}
		in.Code = &c
	}
	in.Name = strings.TrimSpace(in.Name)
	in.Description = strings.TrimSpace(in.Description)
	in.SelectionMode = strings.TrimSpace(in.SelectionMode)
	if in.Name == "" || utf8.RuneCountInString(in.Name) > MaxNameLen || hasControl(in.Name) {
		return invalid("name", "required, at most 100 characters")
	}
	if utf8.RuneCountInString(in.Description) > MaxDescLen || !utf8.ValidString(in.Description) || strings.ContainsRune(in.Description, 0) {
		return invalid("description", "at most 500 characters")
	}
	if !ValidSelectionMode(in.SelectionMode) {
		return invalid("selection_mode", "must be default, ttft, tpot or weight")
	}
	return in.StrategyParams.Validate()
}

func marshalStrategyParams(p StrategyParams) (string, error) {
	b, err := json.Marshal(p)
	if err != nil {
		return "", err
	}
	return string(b), nil
}

func unmarshalStrategyParams(raw []byte) (StrategyParams, error) {
	if len(raw) == 0 {
		return StrategyParams{}, nil
	}
	var p StrategyParams
	if err := json.Unmarshal(raw, &p); err != nil {
		return StrategyParams{}, err
	}
	return p, nil
}
