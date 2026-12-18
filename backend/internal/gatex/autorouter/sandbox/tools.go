package sandbox

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"time"

	"github.com/SummerTea/agentkit"

	"github.com/Wei-Shaw/sub2api/internal/gatex/autorouter"
)

// Tool names (the read-only whitelist; nothing else is registered).
const (
	ToolDryRunRoute        = "dry_run_route"
	ToolBatchDryRun        = "batch_dry_run"
	ToolInspectGroupGrants = "inspect_group_grants"
)

// ToolNames is the whitelist the ToolFilter enforces.
var ToolNames = []string{ToolDryRunRoute, ToolBatchDryRun, ToolInspectGroupGrants}

// Batch limits (v1.2 contract).
const (
	BatchMaxItems          = 20
	BatchMaxPromptBytes    = 64 << 10
	BatchPerItemTimeout    = 500 * time.Millisecond
	BatchOverallTimeout    = 5 * time.Second
	BatchMaxOutputBytes    = 16 << 10
	inspectGroupListOutput = 64
)

// DryRunner simulates one auto-router request (the gatex dry-run service).
type DryRunner interface {
	DryRun(ctx context.Context, in autorouter.DryRunInput) (autorouter.DryRunResult, error)
}

// GroupGrants is the read-only projection of one group the inspector answers.
type GroupGrants struct {
	GroupID               int64    `json:"group_id"`
	Name                  string   `json:"name"`
	Platform              string   `json:"platform"`
	PublicGroup           bool     `json:"public_group"`
	AllowMessagesDispatch bool     `json:"allow_messages_dispatch"`
	AllowlistEnabled      bool     `json:"allowlist_enabled"`
	AllowlistCount        int      `json:"allowlist_count"`
	Allowlist             []string `json:"allowlist,omitempty"`
	Truncated             bool     `json:"truncated,omitempty"`
}

// GroupInspector answers one group's grants read-only.
type GroupInspector interface {
	InspectGroup(ctx context.Context, groupID int64) (GroupGrants, error)
}

// tools builds the three read-only tools over runner and inspector.
func tools(runner DryRunner, inspector GroupInspector) []agentkit.Tool {
	return []agentkit.Tool{
		dryRunRouteTool(runner),
		batchDryRunTool(runner),
		inspectGroupGrantsTool(inspector),
	}
}

type dryRunRouteArgs struct {
	Model        string `json:"model" desc:"virtual model name, e.g. auto or auto:coding"`
	GroupID      int64  `json:"group_id" desc:"upstream group id to evaluate for"`
	Endpoint     string `json:"endpoint" desc:"gateway endpoint: chat, messages, responses, or a /v1/... route path"`
	Prompt       string `json:"prompt,omitempty" desc:"user prompt to classify"`
	SystemPrompt string `json:"system_prompt,omitempty" desc:"optional system prompt"`
	UserID       int64  `json:"user_id,omitempty" desc:"optional native user id; projects the public group's grants"`
	HasTools     bool   `json:"has_tools,omitempty" desc:"the request carries tools"`
	IsToolTurn   bool   `json:"is_tool_turn,omitempty" desc:"the request is a tool-result turn"`
	HasToolError bool   `json:"has_tool_error,omitempty" desc:"the current turn's tool result is an error"`
}

func dryRunRouteTool(runner DryRunner) agentkit.Tool {
	return agentkit.NewTypedTool(ToolDryRunRoute,
		"Simulate one auto-router decision and return the tier path, per-candidate verdicts and the landing model. Read-only; never changes configuration or session state.",
		func(ctx context.Context, in dryRunRouteArgs) (any, error) {
			if runner == nil {
				return nil, errors.New("dry run is not available")
			}
			return runner.DryRun(ctx, autorouter.DryRunInput{
				Prompt: in.Prompt, SystemPrompt: in.SystemPrompt,
				GroupID: in.GroupID, UserID: in.UserID, Endpoint: in.Endpoint, Model: in.Model,
				HasTools: in.HasTools, IsToolTurn: in.IsToolTurn, HasToolError: in.HasToolError,
			})
		})
}

type batchDryRunItem struct {
	Model    string `json:"model" desc:"virtual model name"`
	GroupID  int64  `json:"group_id" desc:"upstream group id"`
	Endpoint string `json:"endpoint" desc:"gateway endpoint"`
	Prompt   string `json:"prompt,omitempty" desc:"user prompt"`
}

type batchDryRunArgs struct {
	Items []batchDryRunItem `json:"items" desc:"at most 20 (prompt, group_id, endpoint, model) cases"`
}

type batchDryRunResult struct {
	Total       int                     `json:"total"`
	Completed   int                     `json:"completed"`
	NoCandidate int                     `json:"no_candidate"`
	Errors      int                     `json:"errors"`
	Truncated   bool                    `json:"truncated"`
	Tiers       map[string]int          `json:"tiers"`
	Results     []batchDryRunItemResult `json:"results"`
}

type batchDryRunItemResult struct {
	Index         int      `json:"index"`
	Model         string   `json:"model"`
	GroupID       int64    `json:"group_id"`
	Endpoint      string   `json:"endpoint"`
	SelectedModel string   `json:"selected_model,omitempty"`
	Tier          string   `json:"tier,omitempty"`
	Path          string   `json:"path,omitempty"`
	Rejected      []string `json:"rejected,omitempty"`
	Error         string   `json:"error,omitempty"`
	TimedOut      bool     `json:"timed_out,omitempty"`
}

func batchDryRunTool(runner DryRunner) agentkit.Tool {
	return agentkit.NewTypedTool(ToolBatchDryRun,
		"Run several auto-router simulations in one call (at most 20 cases) and summarise the landing tiers and the 404 risks. Read-only.",
		func(ctx context.Context, in batchDryRunArgs) (any, error) {
			if runner == nil {
				return nil, errors.New("dry run is not available")
			}
			return runBatch(ctx, runner, in.Items)
		})
}

func runBatch(ctx context.Context, runner DryRunner, items []batchDryRunItem) (batchDryRunResult, error) {
	if len(items) == 0 {
		return batchDryRunResult{}, errors.New("items must not be empty")
	}
	if len(items) > BatchMaxItems {
		return batchDryRunResult{}, fmt.Errorf("items must not exceed %d", BatchMaxItems)
	}
	totalPrompt := 0
	for _, it := range items {
		totalPrompt += len(it.Prompt)
	}
	if totalPrompt > BatchMaxPromptBytes {
		return batchDryRunResult{}, fmt.Errorf("total prompt must not exceed %d bytes", BatchMaxPromptBytes)
	}
	ctx, cancel := context.WithTimeout(ctx, BatchOverallTimeout)
	defer cancel()
	out := batchDryRunResult{Total: len(items), Tiers: map[string]int{}}
	for i, it := range items {
		itemCtx, itemCancel := context.WithTimeout(ctx, BatchPerItemTimeout)
		res, err := runner.DryRun(itemCtx, autorouter.DryRunInput{
			Prompt: it.Prompt, GroupID: it.GroupID, Endpoint: it.Endpoint, Model: it.Model,
		})
		timedOut := errors.Is(itemCtx.Err(), context.DeadlineExceeded)
		itemCancel()
		row := batchDryRunItemResult{Index: i, Model: it.Model, GroupID: it.GroupID, Endpoint: it.Endpoint}
		switch {
		case timedOut:
			row.TimedOut = true
			out.Errors++
		case err != nil:
			row.Error = err.Error()
			out.Errors++
		default:
			out.Completed++
			row.SelectedModel = res.Steps.Step3.SelectedModel
			row.Tier = string(res.Steps.Step3.Tier)
			row.Path = res.Steps.Step1.Path
			if res.Steps.Step3.SelectedModel == "" {
				out.NoCandidate++
			}
			if row.Tier != "" {
				out.Tiers[row.Tier]++
			}
			for _, c := range res.Steps.Step2 {
				if !c.Allowed {
					row.Rejected = append(row.Rejected, c.Code+":"+string(c.Reason))
				}
			}
		}
		out.Results = append(out.Results, row)
	}
	sort.SliceStable(out.Results, func(i, j int) bool { return out.Results[i].Index < out.Results[j].Index })
	trimBatchOutput(&out)
	return out, nil
}

// trimBatchOutput keeps the encoded answer within BatchMaxOutputBytes by
// dropping the per-item rejection detail first, then the rows themselves.
func trimBatchOutput(out *batchDryRunResult) {
	encoded, err := json.Marshal(out)
	if err != nil || len(encoded) <= BatchMaxOutputBytes {
		return
	}
	for i := range out.Results {
		out.Results[i].Rejected = nil
	}
	out.Truncated = true
	encoded, err = json.Marshal(out)
	if err != nil || len(encoded) <= BatchMaxOutputBytes {
		return
	}
	for len(out.Results) > 0 {
		out.Results = out.Results[:len(out.Results)-1]
		encoded, err = json.Marshal(out)
		if err == nil && len(encoded) <= BatchMaxOutputBytes {
			return
		}
	}
}

type inspectGroupArgs struct {
	GroupID int64 `json:"group_id" desc:"upstream group id to inspect"`
}

func inspectGroupGrantsTool(inspector GroupInspector) agentkit.Tool {
	return agentkit.NewTypedTool(ToolInspectGroupGrants,
		"Read a group's model allowlist, whether it is the GateX public group and whether it may dispatch /v1/messages to OpenAI models. Read-only.",
		func(ctx context.Context, in inspectGroupArgs) (any, error) {
			if inspector == nil {
				return nil, errors.New("group inspection is not available")
			}
			if in.GroupID <= 0 {
				return nil, errors.New("group_id is required")
			}
			g, err := inspector.InspectGroup(ctx, in.GroupID)
			if err != nil {
				return nil, err
			}
			if len(g.Allowlist) > inspectGroupListOutput {
				g.Allowlist = g.Allowlist[:inspectGroupListOutput]
				g.Truncated = true
			}
			return g, nil
		})
}

// requireReadOnlyTool keeps exactly the whitelisted read-only tools visible to
// platform administrators. Anything else is filtered out even if registered.
func requireReadOnlyTool(_ context.Context, actor agentkit.Actor, t agentkit.Tool) bool {
	if t == nil || !actorHasRole(actor, RolePlatformAdmin) {
		return false
	}
	for _, name := range ToolNames {
		if t.Name() == name {
			return t.ReadOnly()
		}
	}
	return false
}

// allowPlatformAdminOverride lets only platform administrators change the
// approval mode of their own session.
func allowPlatformAdminOverride() func(context.Context, agentkit.Actor) bool {
	return func(_ context.Context, actor agentkit.Actor) bool {
		return actorHasRole(actor, RolePlatformAdmin)
	}
}
