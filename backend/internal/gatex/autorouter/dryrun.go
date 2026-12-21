package autorouter

import (
	"encoding/json"
	"errors"
	"time"
)

// ErrDryRunUnavailable: the dry-run service is not configured on this server.
var ErrDryRunUnavailable = errors.New("autorouter: dry-run is not available")

// Dry-run limits (Slice 2b contract). The whole request stays within the
// gateway's 64 KiB body limit.
const (
	// MaxDraftConfigBytes caps the draft business-policy layer.
	MaxDraftConfigBytes = 24 << 10
	// MaxDryRunPromptBytes caps prompt.
	MaxDryRunPromptBytes = 12 << 10
	// MaxDryRunSystemPromptBytes caps system_prompt.
	MaxDryRunSystemPromptBytes = 8 << 10
)

// MaxDryRunClassifierTimeout caps the classifier call: a simulation never
// holds a console request longer than this.
const MaxDryRunClassifierTimeout = 500 * time.Millisecond

// MaxDryRunTimeout caps the whole simulation.
const MaxDryRunTimeout = 2 * time.Second

// DryRunInput is one simulated auto-router request. DraftConfig, when present,
// replaces the saved business-policy layer for this simulation only; a draft
// decision_service_url is ignored (the saved address is the one tested).
// UserID, when > 0 and the group is a public group, projects the member's
// allowlist exactly as the gateway does.
type DryRunInput struct {
	DraftConfig  json.RawMessage `json:"draft_config,omitempty"`
	Prompt       string          `json:"prompt"`
	SystemPrompt string          `json:"system_prompt,omitempty"`
	// Messages are the priors of a multi-turn conversation, oldest first. When
	// present they are placed before the prompt (which stays the latest user
	// turn); they let the simulation see a real conversation shape.
	Messages []DryRunMessage `json:"messages,omitempty"`
	GroupID  int64           `json:"group_id"`
	UserID   int64           `json:"user_id,omitempty"`
	Endpoint string          `json:"endpoint"`
	Model    string          `json:"model"`
	HasTools bool            `json:"has_tools,omitempty"`
	// ToolCount is how many tool definitions the simulated request carries
	// (0 with has_tools: true means one).
	ToolCount     int   `json:"tool_count,omitempty"`
	IsToolTurn    bool  `json:"is_tool_turn,omitempty"`
	HasToolError  bool  `json:"has_tool_error,omitempty"`
	HasVision     bool  `json:"has_vision,omitempty"`
	HasReasoning  bool  `json:"has_reasoning,omitempty"`
	UseClassifier *bool `json:"use_classifier,omitempty"`
	ModeOverride  Mode  `json:"mode_override,omitempty"`
}

// DryRunMessage is one prior message of a simulated conversation.
type DryRunMessage struct {
	Role    string `json:"role"`
	Content string `json:"content"`
}

// DryRunStep1 is the tier decision: the path, the classifier scores and the
// latency of the simulated decision.
type DryRunStep1 struct {
	Path   string `json:"path"`
	Reason string `json:"reason"`
	// ShadowPath and ShadowReason keep the pre-shadow routing answer when the
	// entry served shadow mode: Path/Reason then describe the shadow hop
	// ("shadow"), and these keep what the rules really decided.
	ShadowPath     string             `json:"shadow_path,omitempty"`
	ShadowReason   string             `json:"shadow_reason,omitempty"`
	Tier           Tier               `json:"tier,omitempty"`
	Scores         map[string]float64 `json:"scores,omitempty"`
	DegradedReason string             `json:"degraded_reason,omitempty"`
	LatencyMS      float64            `json:"latency_ms"`
}

// DryRunCandidate is one candidate's evaluation by the shared
// CandidateEvaluator. Reason is one of ok | not_in_allowlist |
// missing_explicit_composite_route | endpoint_incompatible |
// messages_dispatch_disabled | model_type_mismatch | context_window_exceeded |
// upstream_unhealthy.
//
// The list is ordered by the entry's effective pools: Priority is the
// 1-based position, Source says where the code came from (override = the
// entry's tier_overrides, global = the deployment's tier pool), Selected marks
// the model the decision finally served and SoftSkipped marks a legal
// candidate only skipped because its upstream looked unhealthy.
type DryRunCandidate struct {
	Code        string       `json:"code"`
	Tiers       []Tier       `json:"tiers,omitempty"`
	Allowed     bool         `json:"allowed"`
	Reason      RejectReason `json:"reason"`
	Priority    int          `json:"priority,omitempty"`
	Source      string       `json:"source,omitempty"`
	Selected    bool         `json:"selected,omitempty"`
	SoftSkipped bool         `json:"soft_skipped,omitempty"`
}

// DryRunShadow is the shadow-mode answer: the candidate the rules would have
// picked (shadow_selected), the fallback actually served
// (shadow_fallback_model), and whether the fallback is allowed.
type DryRunShadow struct {
	Active          bool         `json:"active"`
	ShadowSelected  string       `json:"shadow_selected,omitempty"`
	FallbackModel   string       `json:"shadow_fallback_model,omitempty"`
	FallbackAllowed bool         `json:"fallback_allowed"`
	FallbackReason  RejectReason `json:"fallback_reason,omitempty"`
}

// DryRunStep3 is the landing model.
type DryRunStep3 struct {
	Profile       string       `json:"profile,omitempty"`
	SelectedModel string       `json:"selected_model,omitempty"`
	Tier          Tier         `json:"tier,omitempty"`
	Reason        string       `json:"reason"`
	Shadow        DryRunShadow `json:"shadow"`
}

// DryRunResult is the three-step simulation. Mode is the effective mode;
// SimulatedMode is the mode the decision ran under (mode_override or the
// draft's mode may differ from the saved one). Draft says the request's
// draft_config was used; PublicGroupProjected says the member's allowlist
// projection was applied.
type DryRunResult struct {
	Mode                 Mode        `json:"mode"`
	SimulatedMode        Mode        `json:"simulated_mode"`
	Generation           string      `json:"generation"`
	Draft                bool        `json:"draft"`
	PublicGroupProjected bool        `json:"public_group_projected"`
	Steps                DryRunSteps `json:"steps"`
	Warnings             []string    `json:"warnings,omitempty"`
	Error                string      `json:"error,omitempty"`
}

// DryRunSteps groups the three answer sections.
type DryRunSteps struct {
	Step1 DryRunStep1       `json:"step1"`
	Step2 []DryRunCandidate `json:"step2"`
	Step3 DryRunStep3       `json:"step3"`
}

// CatalogModel is one published catalog model the console may put in a tier
// pool. SupportedProtocols is a static platform heuristic: the final word on
// compatibility is the dry-run.
type CatalogModel struct {
	Code               string   `json:"code"`
	Platform           string   `json:"platform"`
	DisplayName        string   `json:"display_name,omitempty"`
	SupportedProtocols []string `json:"supported_protocols"`
	Price              *Price   `json:"price,omitempty"`
}

// Price is the catalog's reference price of one model.
type Price struct {
	InputPrice      *float64 `json:"input_price,omitempty"`
	OutputPrice     *float64 `json:"output_price,omitempty"`
	CacheReadPrice  *float64 `json:"cache_read_price,omitempty"`
	CacheWritePrice *float64 `json:"cache_write_price,omitempty"`
	PerRequestPrice *float64 `json:"per_request_price,omitempty"`
}
