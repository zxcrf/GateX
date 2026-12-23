package gatex

import (
	"bytes"
	"context"
	"encoding/json"
	"log/slog"
	"sort"
	"strconv"
	"strings"
	"sync/atomic"

	"github.com/Wei-Shaw/sub2api/internal/gatex/autorouter"
	"github.com/Wei-Shaw/sub2api/internal/gatex/catalog"
	"github.com/Wei-Shaw/sub2api/internal/gatex/domain"
	servermiddleware "github.com/Wei-Shaw/sub2api/internal/server/middleware"
	"github.com/Wei-Shaw/sub2api/internal/service"
)

// autoRouterCatalog is the part of catalog.Service the dry-run needs.
type autoRouterCatalog interface {
	List(ctx context.Context, f catalog.ListFilter, pg catalog.Page) ([]catalog.ListItem, int, error)
}

// AutoRouterGroups loads a group for the dry-run (service.AdminService).
type AutoRouterGroups interface {
	GetGroup(ctx context.Context, id int64) (*service.Group, error)
}

// autoRouterDryRun simulates an auto-router decision for the console. It is
// stateless: a nil session store, a fresh circuit breaker and the saved
// classifier address only, so a simulation never touches live sticky state and
// never calls an address the operator has not saved.
type autoRouterDryRun struct {
	settings *autorouter.Settings
	catalog  autoRouterCatalog
	groups   AutoRouterGroups
	resolver atomic.Pointer[service.CompositeRouteResolver]
	log      *slog.Logger
}

func newAutoRouterDryRun(settings *autorouter.Settings, cat autoRouterCatalog, groups AutoRouterGroups, log *slog.Logger) *autoRouterDryRun {
	if log == nil {
		log = slog.Default()
	}
	return &autoRouterDryRun{settings: settings, catalog: cat, groups: groups, log: log}
}

// SetResolver gives the dry-run the gateway's composite route resolver.
func (d *autoRouterDryRun) SetResolver(r *service.CompositeRouteResolver) {
	if d == nil {
		return
	}
	d.resolver.Store(r)
}

// DryRun simulates one request. The effective mode applies as saved (an off
// mode answers passthrough); mode_override previews another mode. The whole
// simulation is bounded by MaxDryRunTimeout.
func (d *autoRouterDryRun) DryRun(ctx context.Context, in autorouter.DryRunInput) (autorouter.DryRunResult, error) {
	if d == nil || d.settings == nil {
		return autorouter.DryRunResult{}, autorouter.ErrDryRunUnavailable
	}
	ctx, cancel := context.WithTimeout(ctx, autorouter.MaxDryRunTimeout)
	defer cancel()
	routePath, err := normalizeDryRunEndpoint(in.Endpoint)
	if err != nil {
		return autorouter.DryRunResult{}, err
	}
	model := strings.TrimSpace(in.Model)
	if model == "" {
		return autorouter.DryRunResult{}, &autorouter.InvalidError{Field: "model", Message: "model is required"}
	}
	if !autorouter.IsAutoNamespace(model) {
		return autorouter.DryRunResult{}, &autorouter.InvalidError{Field: "model", Message: "model must be in the auto namespace"}
	}
	if in.GroupID <= 0 {
		return autorouter.DryRunResult{}, &autorouter.InvalidError{Field: "group_id", Message: "group_id is required"}
	}
	if len(in.Prompt) > autorouter.MaxDryRunPromptBytes {
		return autorouter.DryRunResult{}, &autorouter.InvalidError{Field: "prompt", Message: "prompt is too large"}
	}
	if len(in.SystemPrompt) > autorouter.MaxDryRunSystemPromptBytes {
		return autorouter.DryRunResult{}, &autorouter.InvalidError{Field: "system_prompt", Message: "system_prompt is too large"}
	}
	if err := validateDryRunMessages(in); err != nil {
		return autorouter.DryRunResult{}, err
	}
	if d.groups == nil {
		return autorouter.DryRunResult{}, autorouter.ErrDryRunUnavailable
	}
	group, err := d.groups.GetGroup(ctx, in.GroupID)
	if err != nil {
		return autorouter.DryRunResult{}, err
	}
	if group == nil {
		return autorouter.DryRunResult{}, domain.ErrNotFound
	}
	// A public group's allowlist is the member's projection: with a user_id the
	// dry-run answers for that member exactly as the gateway would; without one
	// it evaluates the group's raw allowlist.
	public := servermiddleware.GatexIsPublicGroup(group)
	evalGroup := group
	projected := false
	if public && in.UserID > 0 {
		evalGroup = servermiddleware.GatexProjectGroup(group, in.UserID)
		projected = true
	}
	saved := d.settings.Current()
	if saved.ForceOff {
		// force_off is the master switch: the simulation runs as off too.
		saved.Mode = autorouter.ModeOff
	}
	simCfg, usedDraft, err := dryRunConfig(saved, in)
	if err != nil {
		return autorouter.DryRunResult{}, err
	}
	if saved.ForceOff {
		simCfg.Mode = autorouter.ModeOff
	}
	useClassifier := in.UseClassifier == nil || *in.UseClassifier
	var classifier autorouter.Classifier
	if useClassifier && strings.TrimSpace(saved.DecisionServiceURL) != "" {
		// Only the saved address is ever asked, with the timeout capped.
		capped := simCfg
		capped.DecisionServiceURL = saved.DecisionServiceURL
		if capped.DecisionTimeout <= 0 || capped.DecisionTimeout > autorouter.MaxDryRunClassifierTimeout {
			capped.DecisionTimeout = autorouter.MaxDryRunClassifierTimeout
		}
		classifier = autorouter.NewHTTPClassifier(capped, nil)
		simCfg.DecisionTimeout = capped.DecisionTimeout
	}
	body := syntheticBody(routePath, in)
	signals := autorouter.ExtractSignals(routePath, nil, body)
	// The flags are restated explicitly: the body already carries most of them,
	// but the simulation must not depend on how a synthetic body is shaped.
	signals.HasTools = in.HasTools || signals.HasTools
	signals.ToolCount = max(in.ToolCount, signals.ToolCount)
	if signals.HasTools && signals.ToolCount < 1 {
		signals.ToolCount = 1
	}
	signals.IsToolTurn = in.IsToolTurn
	signals.HasToolError = in.HasToolError
	signals.HasVision = signals.HasVision || in.HasVision
	signals.HasReasoning = signals.HasReasoning || in.HasReasoning
	apiKey := &service.APIKey{Group: evalGroup, GroupID: &evalGroup.ID}
	ev := servermiddleware.NewAutoRouteCandidateEvaluator(apiKey, d.resolver.Load(), routePath, signals.EstimatedInputTokens)
	r := autorouter.New(simCfg, autorouter.Deps{
		Store:      nil, // never reads or writes live session state
		Classifier: classifier,
		Logger:     d.log,
	})
	dec, decErr := r.Decide(ctx, autorouter.Input{
		RequestedModel: model,
		GroupID:        group.ID,
		PublicGroup:    public,
		Signals:        signals,
		Allowlist:      autorouter.AllowlistFromEvaluator(ev),
	})
	res := autorouter.DryRunResult{
		Mode:                 saved.Mode,
		SimulatedMode:        simCfg.Mode,
		Generation:           r.Generation(),
		Draft:                usedDraft,
		PublicGroupProjected: projected,
		Warnings:             d.settings.WarningsFor(ctx, simCfg),
	}
	if decErr != nil {
		res.Error = decErr.Error()
	}
	step1 := autorouter.DryRunStep1{
		Path: dec.Path, Reason: dec.Reason, Tier: dec.Tier,
		Scores: dec.Scores, DegradedReason: dec.DegradedReason, LatencyMS: dec.LatencyMS,
	}
	// applyShadow sets Reason to the pre-shadow path and keeps the real reason
	// in ShadowReason: the console shows both.
	if dec.Shadow {
		step1.ShadowPath = dec.Reason
		step1.ShadowReason = dec.ShadowReason
	}
	res.Steps.Step1 = step1
	selected := dec.SelectedModel
	if dec.Shadow {
		selected = dec.ShadowCandidate
	}
	res.Steps.Step2 = d.candidates(ctx, simCfg, model, ev, selected)
	res.Steps.Step3 = autorouter.DryRunStep3{
		Profile: dec.Profile, SelectedModel: dec.SelectedModel, Tier: dec.Tier, Reason: dec.Reason,
	}
	// The shadow answer comes from the same decision the gateway runs: the
	// router already resolved the first available fallback, honouring the
	// canary groups and the baseline-pool fallback.
	if dec.Shadow {
		res.Steps.Step3.Shadow = autorouter.DryRunShadow{
			Active: true, ShadowSelected: dec.ShadowCandidate, FallbackModel: dec.SelectedModel,
			FallbackAllowed: true, FallbackReason: autorouter.ReasonOK,
		}
	}
	return res, nil
}

// dryRunConfig builds the simulated configuration: the saved one, with the
// draft business-policy layer over it when given. A draft decision_service_url
// is never taken (the saved address stays the one asked); mode_override wins
// over both.
func dryRunConfig(saved autorouter.Config, in autorouter.DryRunInput) (autorouter.Config, bool, error) {
	sim := saved
	usedDraft := false
	if len(in.DraftConfig) > 0 && string(in.DraftConfig) != "null" {
		if len(in.DraftConfig) > autorouter.MaxDraftConfigBytes {
			return sim, false, &autorouter.InvalidError{Field: "draft_config", Message: "draft is too large"}
		}
		var draft autorouter.DBConfig
		dec := json.NewDecoder(bytes.NewReader(in.DraftConfig))
		dec.DisallowUnknownFields()
		if err := dec.Decode(&draft); err != nil {
			return sim, false, &autorouter.InvalidError{Field: "draft_config", Message: "invalid draft"}
		}
		if err := draft.Validate(saved); err != nil {
			return sim, false, &autorouter.InvalidError{Field: "draft_config", Message: err.Error()}
		}
		sim = autorouter.ApplyDBConfig(saved, draft)
		sim.DecisionServiceURL = saved.DecisionServiceURL
		usedDraft = true
	}
	if in.ModeOverride != "" {
		m, ok := autorouter.ParseMode(string(in.ModeOverride))
		if !ok {
			return sim, usedDraft, &autorouter.InvalidError{Field: "mode_override", Message: "illegal mode"}
		}
		sim.Mode = m
	}
	return sim, usedDraft, nil
}

// candidates walks every model the simulated entry could pick from, in the
// order the gateway really tries them: tier by tier (eco, balanced, quality),
// and inside a tier the entry's own override pool when it has one, else the
// deployment's global pool. Priority is that 1-based position; a code listed by
// several tiers keeps its first position and collects the extra tiers.
func (d *autoRouterDryRun) candidates(ctx context.Context, cfg autorouter.Config, model string, ev autorouter.CandidateEvaluator, selected string) []autorouter.DryRunCandidate {
	profile, hasProfile := cfg.Profile(model)
	penalized, _ := ev.(autorouter.Preferencer)
	out := make([]autorouter.DryRunCandidate, 0, 8)
	position := make(map[string]int, 8)
	for _, tier := range dryRunTiers(cfg, profile, hasProfile) {
		pool, source := dryRunPool(cfg, profile, hasProfile, tier)
		for _, code := range pool {
			if i, seen := position[code]; seen {
				out[i].Tiers = appendTier(out[i].Tiers, tier)
				continue
			}
			allowed, reason := ev.Evaluate(ctx, code)
			cand := autorouter.DryRunCandidate{
				Code: code, Tiers: []autorouter.Tier{tier}, Allowed: allowed, Reason: reason,
				Priority: len(out) + 1, Source: source, Selected: code == selected,
			}
			// A soft-rejected candidate is legal, only a last resort: the router
			// tries its tier siblings first.
			if allowed && penalized != nil && penalized.Penalized(ctx, code) {
				cand.SoftSkipped = true
			}
			position[code] = len(out)
			out = append(out, cand)
		}
	}
	return out
}

// dryRunTiers is the tier set a simulated entry can serve: its fixed tier, its
// min_tier..max_tier band, or all three when the model names no profile.
func dryRunTiers(cfg autorouter.Config, profile autorouter.Profile, hasProfile bool) []autorouter.Tier {
	all := []autorouter.Tier{autorouter.TierEco, autorouter.TierBalanced, autorouter.TierQuality}
	if !hasProfile {
		return all
	}
	switch profile.RoutingMode {
	case autorouter.RoutingModeFixed:
		rank := profile.FixedTier.Rank()
		if rank < 0 {
			return all
		}
		tier := profile.FixedTier
		if !cfg.ExplicitTierFallback {
			return []autorouter.Tier{tier}
		}
		// The router walks the fixed tier first, then its neighbours by
		// distance, cheaper before dearer (selectModel): the candidate list must
		// follow the same order, or the listed priority would disagree with the
		// model actually served.
		out := make([]autorouter.Tier, 0, 3)
		out = append(out, tier)
		for d := 1; d <= 2; d++ {
			for _, candidate := range []int{rank - d, rank + d} {
				if candidate < 0 || candidate > 2 {
					continue
				}
				if t, ok := autorouter.TierByRank(candidate); ok {
					out = append(out, t)
				}
			}
		}
		return out
	case autorouter.RoutingModeDynamic:
		minRank, maxRank := profile.MinTier.Rank(), profile.MaxTier.Rank()
		if minRank < 0 || maxRank < 0 || minRank > maxRank {
			return all
		}
		out := make([]autorouter.Tier, 0, maxRank-minRank+1)
		for rank := minRank; rank <= maxRank; rank++ {
			if tier, ok := autorouter.TierByRank(rank); ok {
				out = append(out, tier)
			}
		}
		return out
	default:
		return all
	}
}

// dryRunPool is one tier's pool and where it came from: the entry's own
// override when it has one, else the deployment's global pool.
func dryRunPool(cfg autorouter.Config, profile autorouter.Profile, hasProfile bool, tier autorouter.Tier) ([]string, string) {
	if hasProfile {
		if pool := profile.TierOverrides[tier]; len(pool) > 0 {
			return pool, "override"
		}
	}
	return cfg.TierPools[tier], "global"
}

func appendTier(ts []autorouter.Tier, tier autorouter.Tier) []autorouter.Tier {
	for _, existing := range ts {
		if existing == tier {
			return ts
		}
	}
	return append(ts, tier)
}

// CatalogModels lists the published catalog models the console may put in a
// tier pool. Only canonical model codes are returned (aliases are skipped);
// SupportedProtocols is a static platform heuristic.
func (d *autoRouterDryRun) CatalogModels(ctx context.Context) ([]autorouter.CatalogModel, error) {
	if d == nil || d.catalog == nil {
		return nil, autorouter.ErrDryRunUnavailable
	}
	items, _, err := d.catalog.List(ctx, catalog.ListFilter{Status: catalog.StatusPublished}, catalog.Page{Limit: 500})
	if err != nil {
		return nil, err
	}
	out := make([]autorouter.CatalogModel, 0, len(items))
	for i := range items {
		item := &items[i]
		if item.Alias != nil {
			continue
		}
		m := &item.Model
		entry := autorouter.CatalogModel{
			Code:               m.Code,
			Platform:           m.Platform,
			SupportedProtocols: supportedProtocols(m.Platform),
		}
		if item.Version != nil {
			entry.DisplayName = item.Version.DisplayName
			p := item.Version.Prices
			entry.Price = &autorouter.Price{
				InputPrice: p.InputPrice, OutputPrice: p.OutputPrice,
				CacheReadPrice: p.CacheReadPrice, CacheWritePrice: p.CacheWritePrice,
				PerRequestPrice: p.PerRequestPrice,
			}
		}
		out = append(out, entry)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Code < out[j].Code })
	return out, nil
}

// supportedProtocols is the static platform heuristic the console labels as a
// hint: the dry-run is the final word on compatibility. Anthropic models speak
// chat and messages; every other platform speaks chat and responses.
func supportedProtocols(platform string) []string {
	if platform == service.PlatformAnthropic {
		return []string{"chat", "messages"}
	}
	return []string{"chat", "responses"}
}

// normalizeDryRunEndpoint accepts a gateway route path or a protocol family.
func normalizeDryRunEndpoint(endpoint string) (string, error) {
	e := strings.TrimSpace(endpoint)
	switch e {
	case "chat":
		return "/v1/chat/completions", nil
	case "messages":
		return "/v1/messages", nil
	case "responses":
		return "/v1/responses", nil
	}
	if !autorouter.SupportedEndpoint(e) {
		return "", &autorouter.InvalidError{Field: "endpoint", Message: "unsupported endpoint"}
	}
	return e, nil
}

// Dry-run body limits: the simulated conversation stays small and the tool
// count stays a plausible request.
const (
	maxDryRunMessages     = 32
	maxDryRunMessageBytes = 8 << 10
	maxDryRunToolCount    = 64
	// dryRunImageURL is a 1-pixel PNG: enough for the vision signal, small
	// enough to keep the synthetic body tiny.
	dryRunImageURL = "data:image/png;base64,AAAA"
)

// validateDryRunMessages validates the simulated priors and the tool count.
func validateDryRunMessages(in autorouter.DryRunInput) error {
	if len(in.Messages) > maxDryRunMessages {
		return &autorouter.InvalidError{Field: "messages", Message: "too many messages"}
	}
	for _, m := range in.Messages {
		if len(m.Content) > maxDryRunMessageBytes {
			return &autorouter.InvalidError{Field: "messages", Message: "message is too large"}
		}
		switch dryRunRole(m.Role) {
		case "user", "assistant", "system", "developer":
		default:
			return &autorouter.InvalidError{Field: "messages", Message: "illegal role"}
		}
	}
	if in.ToolCount < 0 || in.ToolCount > maxDryRunToolCount {
		return &autorouter.InvalidError{Field: "tool_count", Message: "tool_count is out of range"}
	}
	return nil
}

// dryRunRole passes a simulated message role through; an empty role is a user
// turn.
func dryRunRole(role string) string {
	if role = strings.TrimSpace(role); role == "" {
		return "user"
	}
	return role
}

// syntheticBody builds a minimal request body that reuses ExtractSignals, so a
// simulation derives the same signals as a real gateway request. The priors of
// in.Messages are placed, in order, before the latest user turn (in.Prompt).
func syntheticBody(routePath string, in autorouter.DryRunInput) []byte {
	var payload map[string]any
	switch routePath {
	case "/v1/messages":
		messages := make([]map[string]any, 0, len(in.Messages)+1)
		for _, m := range in.Messages {
			messages = append(messages, map[string]any{
				"role":    dryRunRole(m.Role),
				"content": []map[string]any{{"type": "text", "text": m.Content}},
			})
		}
		blocks := []map[string]any{{"type": "text", "text": in.Prompt}}
		if in.HasVision {
			blocks = append(blocks, map[string]any{
				"type":   "image",
				"source": map[string]any{"type": "base64", "media_type": "image/png", "data": "AAAA"},
			})
		}
		if in.IsToolTurn || in.HasToolError {
			block := map[string]any{"type": "tool_result", "content": "ok"}
			if in.HasToolError {
				block["is_error"] = true
				block["content"] = "error"
			}
			blocks = append(blocks, block)
		}
		messages = append(messages, map[string]any{"role": "user", "content": blocks})
		payload = map[string]any{"messages": messages}
		if in.SystemPrompt != "" {
			payload["system"] = in.SystemPrompt
		}
	case "/v1/responses", "/responses", "/backend-api/codex/responses":
		input := make([]map[string]any, 0, len(in.Messages)+2)
		for _, m := range in.Messages {
			input = append(input, map[string]any{"role": dryRunRole(m.Role), "content": m.Content})
		}
		var content any = in.Prompt
		if in.HasVision {
			content = []map[string]any{
				{"type": "text", "text": in.Prompt},
				{"type": "input_image", "image_url": dryRunImageURL},
			}
		}
		input = append(input, map[string]any{"role": "user", "content": content})
		if in.IsToolTurn || in.HasToolError {
			output := "ok"
			if in.HasToolError {
				output = "error"
			}
			input = append(input, map[string]any{"type": "function_call_output", "output": output})
		}
		payload = map[string]any{"input": input}
		if in.SystemPrompt != "" {
			payload["instructions"] = in.SystemPrompt
		}
	default:
		messages := make([]map[string]any, 0, len(in.Messages)+2)
		if in.SystemPrompt != "" {
			messages = append(messages, map[string]any{"role": "system", "content": in.SystemPrompt})
		}
		for _, m := range in.Messages {
			messages = append(messages, map[string]any{"role": dryRunRole(m.Role), "content": m.Content})
		}
		var content any = in.Prompt
		if in.HasVision {
			content = []map[string]any{
				{"type": "text", "text": in.Prompt},
				{"type": "image_url", "image_url": map[string]any{"url": dryRunImageURL}},
			}
		}
		messages = append(messages, map[string]any{"role": "user", "content": content})
		if in.IsToolTurn || in.HasToolError {
			out := "ok"
			if in.HasToolError {
				out = "error"
			}
			messages = append(messages, map[string]any{"role": "tool", "content": out})
		}
		payload = map[string]any{"messages": messages}
	}
	if in.HasTools {
		payload["tools"] = dryRunTools(routePath, max(in.ToolCount, 1))
	}
	if in.HasReasoning {
		payload["reasoning"] = map[string]any{"effort": "medium"}
	}
	raw, _ := json.Marshal(payload)
	return raw
}

// dryRunTools builds count tool definitions in the route's own shape, so the
// tool_count signal is real.
func dryRunTools(routePath string, count int) []map[string]any {
	if count < 1 {
		count = 1
	}
	tools := make([]map[string]any, 0, count)
	for i := 1; i <= count; i++ {
		name := "dry_run_tool_" + strconv.Itoa(i)
		switch routePath {
		case "/v1/messages":
			tools = append(tools, map[string]any{"name": name})
		case "/v1/responses", "/responses", "/backend-api/codex/responses":
			tools = append(tools, map[string]any{"type": "function", "name": name})
		default:
			tools = append(tools, map[string]any{
				"type":     "function",
				"function": map[string]any{"name": name, "parameters": map[string]any{"type": "object"}},
			})
		}
	}
	return tools
}
