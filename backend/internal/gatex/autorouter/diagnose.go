package autorouter

import "encoding/json"

// DiagnoseInput is one diagnosis request: the saved configuration (optionally
// overridden by a draft business-policy layer) applied to every built-in
// scenario.
type DiagnoseInput struct {
	DraftConfig json.RawMessage `json:"draft_config,omitempty"`
	GroupID     int64           `json:"group_id"`
	UserID      int64           `json:"user_id,omitempty"`
	Model       string          `json:"model,omitempty"` // default "auto"
	// UseClassifier asks the diagnosis to consult the decision service. It is
	// off by default: a diagnosis must be deterministic, and 36 classifier
	// calls would blow the whole request's budget (and would silently fall
	// back to the heuristic, making the matrix disagree with the gateway).
	UseClassifier *bool `json:"use_classifier,omitempty"`
}

// DiagnoseProtocols are the three text protocols every scenario is run on.
var DiagnoseProtocols = []string{"chat", "responses", "messages"}

// DiagnoseStatus values.
const (
	// DiagnoseStatusOK: the scenario routed.
	DiagnoseStatusOK = "ok"
	// DiagnoseStatusNoCandidate: every candidate was refused.
	DiagnoseStatusNoCandidate = "no_candidate"
	// DiagnoseStatusError: the simulation itself failed.
	DiagnoseStatusError = "error"
	// DiagnoseStatusSkipped: the cell was not run (reserved).
	DiagnoseStatusSkipped = "skipped"
)

// DiagnoseCell is one scenario under one protocol.
type DiagnoseCell struct {
	Protocol       string  `json:"protocol"`
	Tier           Tier    `json:"tier,omitempty"`
	SelectedModel  string  `json:"selected_model,omitempty"`
	Status         string  `json:"status"` // ok | no_candidate | error | skipped
	Error          string  `json:"error,omitempty"`
	DegradedReason string  `json:"degraded_reason,omitempty"`
	LatencyMS      float64 `json:"latency_ms"`
}

// DiagnoseScenario is one built-in scenario across every protocol.
type DiagnoseScenario struct {
	Key   string         `json:"key"`
	Label string         `json:"label"`
	Cells []DiagnoseCell `json:"cells"`
}

// DiagnoseTierCounts is how many routed calls landed in each tier; a refused
// call counts as none.
type DiagnoseTierCounts struct {
	Eco      int `json:"eco"`
	Balanced int `json:"balanced"`
	Quality  int `json:"quality"`
	None     int `json:"none"`
}

// DiagnoseCost is the price estimate over the routed calls.
type DiagnoseCost struct {
	// PriceIncomplete: at least one routed model has no catalog input/output
	// price, so the estimate is a lower bound over the priced calls only.
	PriceIncomplete bool `json:"price_incomplete"`
	PricedCalls     int  `json:"priced_calls"`
	UnpricedCalls   int  `json:"unpriced_calls"`
	// EstimatedCost and BaselineCost are in the catalog's own price unit: the
	// diagnosis never guesses whether the catalog stores per-token or
	// per-million prices, it only compares the two numbers.
	EstimatedCost float64 `json:"estimated_cost"`
	BaselineCost  float64 `json:"baseline_cost"` // every call on the quality pool's first model
	SavingRatio   float64 `json:"saving_ratio"`  // 0..1, 0 when the baseline is incomplete
	Currency      string  `json:"currency,omitempty"`
}

// DiagnoseSummary is the matrix' headline.
type DiagnoseSummary struct {
	Scenarios  int                `json:"scenarios"`
	Calls      int                `json:"calls"`
	RiskCount  int                `json:"risk_count"`
	TierCounts DiagnoseTierCounts `json:"tier_counts"`
	Cost       DiagnoseCost       `json:"cost"`
}

// DiagnoseResult is the whole diagnosis: the scenario × protocol matrix, its
// summary and the deterministic recommendations.
type DiagnoseResult struct {
	Mode            Mode               `json:"mode"`
	SimulatedMode   Mode               `json:"simulated_mode"`
	Generation      string             `json:"generation"`
	Draft           bool               `json:"draft"`
	Model           string             `json:"model"`
	Protocols       []string           `json:"protocols"`
	Matrix          []DiagnoseScenario `json:"matrix"`
	Summary         DiagnoseSummary    `json:"summary"`
	Recommendations []string           `json:"recommendations"`
	Warnings        []string           `json:"warnings,omitempty"`
}
