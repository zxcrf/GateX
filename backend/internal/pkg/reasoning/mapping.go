// Package reasoning implements Layer 1 inbound reasoning effort alias
// normalization and Layer 2 per-account, per-upstream-model reasoning
// parameter mapping.
package reasoning

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"regexp"
	"strings"

	"github.com/tidwall/gjson"
	"github.com/tidwall/sjson"
)

const (
	// ExtraKey is the accounts.extra namespace holding per-upstream-model rules.
	ExtraKey = "reasoning_mappings"

	// CurrentSchemaVersion is the supported mapping schema version.
	CurrentSchemaVersion = 1

	// ConditionDisabled and ConditionEnabled are switch-level conditions.
	ConditionDisabled = "disabled"
	ConditionEnabled  = "enabled"
	ConditionMinimal  = "minimal"
	ConditionLow      = "low"
	ConditionMedium   = "medium"
	ConditionHigh     = "high"
	ConditionXHigh    = "xhigh"
	ConditionMax      = "max"

	// ModeDefault leaves outbound reasoning parameters untouched.
	ModeDefault = "default"
	// ModeStrip removes standard thinking fields without injecting new ones.
	ModeStrip = "strip"
	// ModeReplace removes conflicting standard thinking fields and writes Params.
	ModeReplace = "replace"

	TypeString  = "string"
	TypeBoolean = "boolean"
	TypeNumber  = "number"

	MaxParamsPerRule = 16
	MaxPathLen       = 128
	MaxPathSegments  = 8
	MaxConfigBytes   = 64 * 1024
)

// ValidConditions lists all supported conditions in stable UI order.
var ValidConditions = []string{
	ConditionDisabled,
	ConditionEnabled,
	ConditionMinimal,
	ConditionLow,
	ConditionMedium,
	ConditionHigh,
	ConditionXHigh,
	ConditionMax,
}

var validConditionSet = func() map[string]bool {
	m := make(map[string]bool, len(ValidConditions))
	for _, c := range ValidConditions {
		m[c] = true
	}
	return m
}()

var (
	// ErrInvalidConfig reports a malformed or forbidden reasoning mapping config.
	ErrInvalidConfig = errors.New("reasoning mapping invalid config")
	// ErrShapeConflict reports a parameter path colliding with an existing JSON value shape.
	ErrShapeConflict = errors.New("reasoning mapping shape conflict")
)

// Parameter defines one typed dot-path field to write in ModeReplace.
type Parameter struct {
	Path  string `json:"path"`
	Type  string `json:"type"`
	Value any    `json:"value"`
}

// Rule defines how a single condition transforms the outbound request body.
type Rule struct {
	Mode   string      `json:"mode"`
	Params []Parameter `json:"params,omitempty"`
}

// Config holds the reasoning mapping rules for one upstream model.
type Config struct {
	SchemaVersion int             `json:"schema_version"`
	Rules         map[string]Rule `json:"rules,omitempty"`
}

// Intent represents the caller's explicit reasoning intent captured from the request.
type Intent struct {
	Explicit  bool
	Condition string
}

// NormalizeEffortAlias canonicalizes common non-standard string aliases for
// OpenAI reasoning effort values. Unknown values are returned untouched with
// known=false.
func NormalizeEffortAlias(raw string) (canonical string, known bool) {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "none", "off", "disabled":
		return "none", true
	case "minimal":
		return "minimal", true
	case "low":
		return "low", true
	case "medium":
		return "medium", true
	case "high":
		return "high", true
	case "xhigh", "x-high", "x_high", "extra_high", "extra-high", "extrahigh":
		return "xhigh", true
	case "ultra":
		return "ultra", true
	case "max":
		return "max", true
	default:
		return raw, false
	}
}

// NormalizeOpenAIBody applies Layer 1 alias normalization to string values of
// reasoning_effort and reasoning.effort. Numeric values (e.g. SGLang
// constrained-float 0.5), booleans, null, objects, arrays, missing fields,
// "ultra", "max", and unknown strings are preserved verbatim.
func NormalizeOpenAIBody(body []byte) ([]byte, bool) {
	if len(body) == 0 || !gjson.ValidBytes(body) {
		return body, false
	}
	out := body
	changed := false
	for _, path := range []string{"reasoning_effort", "reasoning.effort"} {
		res := gjson.GetBytes(out, path)
		if !res.Exists() || res.Type != gjson.String {
			continue
		}
		raw := res.String()
		canonical, known := NormalizeEffortAlias(raw)
		if !known || canonical == raw {
			continue
		}
		updated, err := sjson.SetBytes(out, path, canonical)
		if err != nil {
			continue
		}
		out = updated
		changed = true
	}
	return out, changed
}

func effortToCondition(effort string) (string, bool) {
	canonical, known := NormalizeEffortAlias(effort)
	if !known {
		return "", false
	}
	switch canonical {
	case "none":
		return ConditionDisabled, true
	case ConditionMinimal, ConditionLow, ConditionMedium, ConditionHigh, ConditionXHigh, ConditionMax:
		return canonical, true
	default:
		// "ultra" has no dedicated Layer 2 condition and stays untouched.
		return "", false
	}
}

// Parse extracts the caller's explicit reasoning intent without inventing a
// default depth. protocol should be "openai" (Chat Completions / Responses) or
// "messages" (Anthropic Messages).
func Parse(body []byte, protocol string) Intent {
	if len(body) == 0 {
		return Intent{}
	}
	switch protocol {
	case "openai":
		for _, path := range []string{"reasoning_effort", "reasoning.effort"} {
			v := gjson.GetBytes(body, path)
			if v.Exists() && v.Type == gjson.String && strings.TrimSpace(v.String()) != "" {
				if cond, ok := effortToCondition(v.String()); ok {
					return Intent{Explicit: true, Condition: cond}
				}
				return Intent{}
			}
		}
		return Intent{}
	case "messages":
		thinkingType := ""
		if t := gjson.GetBytes(body, "thinking.type"); t.Exists() && t.Type == gjson.String {
			thinkingType = strings.ToLower(strings.TrimSpace(t.String()))
		}
		if thinkingType == "disabled" {
			return Intent{Explicit: true, Condition: ConditionDisabled}
		}
		if effort := gjson.GetBytes(body, "output_config.effort"); effort.Exists() && effort.Type == gjson.String && strings.TrimSpace(effort.String()) != "" {
			if cond, ok := effortToCondition(effort.String()); ok {
				return Intent{Explicit: true, Condition: cond}
			}
			if thinkingType == "enabled" || thinkingType == "adaptive" {
				return Intent{Explicit: true, Condition: ConditionEnabled}
			}
			return Intent{}
		}
		if thinkingType == "enabled" || thinkingType == "adaptive" {
			return Intent{Explicit: true, Condition: ConditionEnabled}
		}
		return Intent{}
	default:
		return Intent{}
	}
}

var (
	pathSegmentRe = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)
	protectedRoot = map[string]bool{
		"model":                 true,
		"messages":              true,
		"input":                 true,
		"prompt":                true,
		"stream":                true,
		"tools":                 true,
		"tool_choice":           true,
		"functions":             true,
		"function_call":         true,
		"system":                true,
		"instructions":          true,
		"max_tokens":            true,
		"max_completion_tokens": true,
		"max_output_tokens":     true,
		"response_format":       true,
		"text":                  true,
		"previous_response_id":  true,
		"store":                 true,
		"modalities":            true,
		"audio":                 true,
		"n":                     true,
		"user":                  true,
		"metadata":              true,
		"api_key":               true,
		"authorization":         true,
		"headers":               true,
	}
)

func forbiddenSegment(seg string) bool {
	return seg == "__proto__" || seg == "prototype" || seg == "constructor"
}

func isFiniteNumber(v any) bool {
	switch n := v.(type) {
	case float64:
		return !math.IsNaN(n) && !math.IsInf(n, 0)
	case float32:
		f := float64(n)
		return !math.IsNaN(f) && !math.IsInf(f, 0)
	case int, int8, int16, int32, int64, uint, uint8, uint16, uint32, uint64:
		return true
	case json.Number:
		f, err := n.Float64()
		return err == nil && !math.IsNaN(f) && !math.IsInf(f, 0)
	default:
		return false
	}
}

// PruneConfig returns a normalized copy keeping only active (strip/replace)
// rules and reports whether at least one active rule remains.
func PruneConfig(cfg Config) (Config, bool) {
	out := Config{SchemaVersion: CurrentSchemaVersion}
	if len(cfg.Rules) == 0 {
		return out, false
	}
	rules := make(map[string]Rule)
	for cond, rule := range cfg.Rules {
		mode := strings.TrimSpace(rule.Mode)
		if mode == "" || mode == ModeDefault {
			continue
		}
		copied := Rule{Mode: mode}
		if len(rule.Params) > 0 {
			params := make([]Parameter, len(rule.Params))
			for i, p := range rule.Params {
				val := p.Value
				if p.Type == TypeString {
					if s, ok := val.(string); ok {
						val = strings.TrimSpace(s)
					}
				}
				params[i] = Parameter{
					Path:  strings.TrimSpace(p.Path),
					Type:  strings.TrimSpace(p.Type),
					Value: val,
				}
			}
			copied.Params = params
		}
		rules[cond] = copied
	}
	if len(rules) == 0 {
		return out, false
	}
	out.Rules = rules
	return out, true
}

// PruneAll trims model keys and keeps only configs with at least one active rule.
// Returns nil if nothing remains.
func PruneAll(all map[string]Config) map[string]Config {
	if len(all) == 0 {
		return nil
	}
	out := make(map[string]Config)
	for model, cfg := range all {
		key := strings.TrimSpace(model)
		if key == "" {
			continue
		}
		if pruned, active := PruneConfig(cfg); active {
			out[key] = pruned
		}
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

// Validate checks a single upstream model's reasoning mapping configuration.
func Validate(cfg Config) error {
	if cfg.SchemaVersion != 0 && cfg.SchemaVersion != CurrentSchemaVersion {
		return fmt.Errorf("%w: unsupported schema_version %d", ErrInvalidConfig, cfg.SchemaVersion)
	}
	for cond, rule := range cfg.Rules {
		if !validConditionSet[cond] {
			return fmt.Errorf("%w: unknown condition %q", ErrInvalidConfig, cond)
		}
		mode := strings.TrimSpace(rule.Mode)
		switch mode {
		case "", ModeDefault, ModeStrip:
			if len(rule.Params) != 0 {
				return fmt.Errorf("%w: %s mode %q must not contain parameters", ErrInvalidConfig, cond, mode)
			}
		case ModeReplace:
			if len(rule.Params) == 0 {
				return fmt.Errorf("%w: %s mode replace requires at least 1 parameter", ErrInvalidConfig, cond)
			}
			if len(rule.Params) > MaxParamsPerRule {
				return fmt.Errorf("%w: %s allows at most %d parameters", ErrInvalidConfig, cond, MaxParamsPerRule)
			}
			seen := make([]string, 0, len(rule.Params))
			for _, p := range rule.Params {
				path := strings.TrimSpace(p.Path)
				if path == "" || len(path) > MaxPathLen {
					return fmt.Errorf("%w: %s invalid path %q", ErrInvalidConfig, cond, p.Path)
				}
				parts := strings.Split(path, ".")
				if len(parts) > MaxPathSegments {
					return fmt.Errorf("%w: %s path %q exceeds %d segments", ErrInvalidConfig, cond, path, MaxPathSegments)
				}
				if protectedRoot[strings.ToLower(parts[0])] {
					return fmt.Errorf("%w: %s path %q uses protected root %q", ErrInvalidConfig, cond, path, parts[0])
				}
				for _, seg := range parts {
					if !pathSegmentRe.MatchString(seg) || forbiddenSegment(seg) {
						return fmt.Errorf("%w: %s invalid path segment %q in %q", ErrInvalidConfig, cond, seg, path)
					}
				}
				for _, prev := range seen {
					if path == prev || strings.HasPrefix(path, prev+".") || strings.HasPrefix(prev, path+".") {
						return fmt.Errorf("%w: %s conflicting paths %q and %q", ErrInvalidConfig, cond, prev, path)
					}
				}
				seen = append(seen, path)

				switch strings.TrimSpace(p.Type) {
				case TypeString:
					s, ok := p.Value.(string)
					if !ok || strings.TrimSpace(s) == "" {
						return fmt.Errorf("%w: %s parameter %q requires a non-empty string", ErrInvalidConfig, cond, path)
					}
				case TypeBoolean:
					if _, ok := p.Value.(bool); !ok {
						return fmt.Errorf("%w: %s parameter %q requires a boolean", ErrInvalidConfig, cond, path)
					}
				case TypeNumber:
					if !isFiniteNumber(p.Value) {
						return fmt.Errorf("%w: %s parameter %q requires a finite number", ErrInvalidConfig, cond, path)
					}
				default:
					return fmt.Errorf("%w: %s parameter %q has unknown type %q", ErrInvalidConfig, cond, path, p.Type)
				}
			}
		default:
			return fmt.Errorf("%w: %s unknown mode %q", ErrInvalidConfig, cond, rule.Mode)
		}
	}
	data, err := json.Marshal(cfg)
	if err != nil {
		return fmt.Errorf("%w: %v", ErrInvalidConfig, err)
	}
	if len(data) > MaxConfigBytes {
		return fmt.Errorf("%w: configuration exceeds %d bytes", ErrInvalidConfig, MaxConfigBytes)
	}
	return nil
}

// ValidateAll validates every upstream model entry in a reasoning mapping map.
func ValidateAll(all map[string]Config) error {
	for model, cfg := range all {
		if strings.TrimSpace(model) == "" {
			return fmt.Errorf("%w: empty upstream model key", ErrInvalidConfig)
		}
		if err := Validate(cfg); err != nil {
			return fmt.Errorf("%s: %w", model, err)
		}
	}
	return nil
}

// DecodeAll reads and validates extra[ExtraKey]. Returns (nil, nil) if absent or null.
func DecodeAll(extra map[string]any) (map[string]Config, error) {
	if extra == nil || extra[ExtraKey] == nil {
		return nil, nil
	}
	data, err := json.Marshal(extra[ExtraKey])
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrInvalidConfig, err)
	}
	var all map[string]Config
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.UseNumber()
	if err := dec.Decode(&all); err != nil {
		return nil, fmt.Errorf("%w: %v", ErrInvalidConfig, err)
	}
	if len(all) == 0 {
		return nil, nil
	}
	if err := ValidateAll(all); err != nil {
		return nil, err
	}
	return all, nil
}

// EncodeAll prunes and validates all configs and returns a JSON-normalized
// map[string]any matching Postgres JSONB round-trip representation.
func EncodeAll(all map[string]Config) (map[string]any, error) {
	pruned := PruneAll(all)
	if len(pruned) == 0 {
		return nil, nil
	}
	if err := ValidateAll(pruned); err != nil {
		return nil, err
	}
	data, err := json.Marshal(pruned)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrInvalidConfig, err)
	}
	var out map[string]any
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.UseNumber()
	if err := dec.Decode(&out); err != nil {
		return nil, fmt.Errorf("%w: %v", ErrInvalidConfig, err)
	}
	return out, nil
}

// Read looks up and validates the reasoning mapping config for model in extra.
func Read(extra map[string]any, model string) (Config, bool, error) {
	if extra == nil || extra[ExtraKey] == nil || model == "" {
		return Config{}, false, nil
	}
	allMap, ok := extra[ExtraKey].(map[string]any)
	if !ok {
		return Config{}, false, fmt.Errorf("%w: %s must be an object", ErrInvalidConfig, ExtraKey)
	}
	raw, exists := allMap[model]
	if !exists || raw == nil {
		return Config{}, false, nil
	}
	data, err := json.Marshal(raw)
	if err != nil {
		return Config{}, false, fmt.Errorf("%w: %v", ErrInvalidConfig, err)
	}
	var cfg Config
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.UseNumber()
	if err := dec.Decode(&cfg); err != nil {
		return Config{}, false, fmt.Errorf("%w: %v", ErrInvalidConfig, err)
	}
	if err := Validate(cfg); err != nil {
		return Config{}, false, err
	}
	return cfg, true, nil
}

// HasActive reports whether cfg has at least one strip or replace rule.
func HasActive(cfg Config) bool {
	for _, r := range cfg.Rules {
		mode := strings.TrimSpace(r.Mode)
		if mode == ModeStrip || mode == ModeReplace {
			return true
		}
	}
	return false
}

// Apply transforms body according to intent and cfg. Returns (body, false, nil)
// when no active rule matches.
func Apply(body []byte, intent Intent, cfg Config) ([]byte, bool, error) {
	if !intent.Explicit || intent.Condition == "" {
		return body, false, nil
	}
	rule, ok := cfg.Rules[intent.Condition]
	if !ok {
		return body, false, nil
	}
	mode := strings.TrimSpace(rule.Mode)
	if mode == "" || mode == ModeDefault {
		return body, false, nil
	}
	if err := Validate(cfg); err != nil {
		return nil, false, err
	}

	var obj map[string]any
	dec := json.NewDecoder(bytes.NewReader(body))
	dec.UseNumber()
	if err := dec.Decode(&obj); err != nil {
		return nil, false, fmt.Errorf("%w: invalid json body: %v", ErrShapeConflict, err)
	}
	if obj == nil {
		return nil, false, fmt.Errorf("%w: upstream body must be a JSON object", ErrShapeConflict)
	}

	switch mode {
	case ModeStrip:
		changed := false
		for _, path := range [][]string{
			{"reasoning_effort"},
			{"reasoning", "effort"},
			{"output_config", "effort"},
			{"thinking", "type"},
			{"thinking", "budget_tokens"},
		} {
			if deleteLeafAndPruneEmptyParents(obj, path...) {
				changed = true
			}
		}
		if !changed {
			return body, false, nil
		}
		out, err := json.Marshal(obj)
		return out, err == nil, err

	case ModeReplace:
		for _, path := range [][]string{
			{"reasoning_effort"},
			{"reasoning", "effort"},
			{"output_config", "effort"},
			{"thinking", "type"},
		} {
			deleteLeafAndPruneEmptyParents(obj, path...)
		}
		if intent.Condition == ConditionDisabled {
			deleteLeafAndPruneEmptyParents(obj, "thinking", "budget_tokens")
		}
		for _, p := range rule.Params {
			parts := strings.Split(strings.TrimSpace(p.Path), ".")
			val := p.Value
			if p.Type == TypeString {
				if s, ok := val.(string); ok {
					val = strings.TrimSpace(s)
				}
			}
			if err := setLeaf(obj, parts, val); err != nil {
				return nil, false, err
			}
		}
		out, err := json.Marshal(obj)
		return out, err == nil, err

	default:
		return nil, false, fmt.Errorf("%w: unknown mode %q", ErrInvalidConfig, mode)
	}
}

func deleteLeafAndPruneEmptyParents(obj map[string]any, path ...string) bool {
	if len(path) == 0 {
		return false
	}
	if len(path) == 1 {
		if _, exists := obj[path[0]]; !exists {
			return false
		}
		delete(obj, path[0])
		return true
	}
	childRaw, exists := obj[path[0]]
	if !exists {
		return false
	}
	child, ok := childRaw.(map[string]any)
	if !ok {
		return false
	}
	deleted := deleteLeafAndPruneEmptyParents(child, path[1:]...)
	if deleted && len(child) == 0 {
		delete(obj, path[0])
	}
	return deleted
}

func setLeaf(obj map[string]any, path []string, value any) error {
	if len(path) == 1 {
		switch obj[path[0]].(type) {
		case map[string]any, []any:
			return fmt.Errorf("%w: %s", ErrShapeConflict, path[0])
		}
		obj[path[0]] = value
		return nil
	}
	childRaw, exists := obj[path[0]]
	if !exists {
		child := map[string]any{}
		obj[path[0]] = child
		return setLeaf(child, path[1:], value)
	}
	child, ok := childRaw.(map[string]any)
	if !ok {
		return fmt.Errorf("%w: %s", ErrShapeConflict, strings.Join(path, "."))
	}
	return setLeaf(child, path[1:], value)
}
