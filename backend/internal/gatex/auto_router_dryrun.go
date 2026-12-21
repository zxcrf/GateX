package gatex

import (
	"bytes"
	"context"
	"encoding/json"
	"log/slog"
	"sort"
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
	body := syntheticBody(routePath, in.SystemPrompt, in.Prompt, in.HasTools, in.IsToolTurn, in.HasToolError)
	signals := autorouter.ExtractSignals(routePath, nil, body)
	signals.HasTools = in.HasTools
	signals.IsToolTurn = in.IsToolTurn
	signals.HasToolError = in.HasToolError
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
	res.Steps.Step1 = autorouter.DryRunStep1{
		Path: dec.Path, Reason: dec.Reason, Tier: dec.Tier,
		Scores: dec.Scores, DegradedReason: dec.DegradedReason, LatencyMS: dec.LatencyMS,
	}
	res.Steps.Step2 = d.candidates(ctx, simCfg, model, ev)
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

// candidates evaluates every model the simulated config could pick from: the
// global tier pools plus the requested profile's tier overrides.
func (d *autoRouterDryRun) candidates(ctx context.Context, cfg autorouter.Config, model string, ev autorouter.CandidateEvaluator) []autorouter.DryRunCandidate {
	tiers := map[string][]autorouter.Tier{}
	for _, tier := range []autorouter.Tier{autorouter.TierEco, autorouter.TierBalanced, autorouter.TierQuality} {
		for _, code := range cfg.TierPools[tier] {
			tiers[code] = appendTier(tiers[code], tier)
		}
	}
	if profile, ok := cfg.Profile(model); ok {
		for tier, pool := range profile.TierOverrides {
			for _, code := range pool {
				tiers[code] = appendTier(tiers[code], tier)
			}
		}
	}
	out := make([]autorouter.DryRunCandidate, 0, len(tiers))
	for code, ts := range tiers {
		allowed, reason := ev.Evaluate(ctx, code)
		sort.Slice(ts, func(i, j int) bool { return ts[i].Rank() < ts[j].Rank() })
		out = append(out, autorouter.DryRunCandidate{Code: code, Tiers: ts, Allowed: allowed, Reason: reason})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Code < out[j].Code })
	return out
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

// syntheticBody builds a minimal request body that reuses ExtractSignals, so a
// simulation derives the same signals as a real gateway request.
func syntheticBody(routePath, systemPrompt, prompt string, hasTools, isToolTurn, hasToolError bool) []byte {
	var payload map[string]any
	switch routePath {
	case "/v1/messages":
		blocks := []map[string]any{{"type": "text", "text": prompt}}
		if isToolTurn || hasToolError {
			block := map[string]any{"type": "tool_result", "content": "ok"}
			if hasToolError {
				block["is_error"] = true
				block["content"] = "error"
			}
			blocks = append(blocks, block)
		}
		payload = map[string]any{"messages": []map[string]any{{"role": "user", "content": blocks}}}
		if systemPrompt != "" {
			payload["system"] = systemPrompt
		}
	case "/v1/responses", "/responses", "/backend-api/codex/responses":
		input := []map[string]any{{"role": "user", "content": prompt}}
		if isToolTurn || hasToolError {
			output := "ok"
			if hasToolError {
				output = "error"
			}
			input = append(input, map[string]any{"type": "function_call_output", "output": output})
		}
		payload = map[string]any{"input": input}
		if systemPrompt != "" {
			payload["instructions"] = systemPrompt
		}
	default:
		messages := make([]map[string]any, 0, 2)
		if systemPrompt != "" {
			messages = append(messages, map[string]any{"role": "system", "content": systemPrompt})
		}
		messages = append(messages, map[string]any{"role": "user", "content": prompt})
		if isToolTurn || hasToolError {
			content := "error"
			if !hasToolError {
				content = "ok"
			}
			messages = append(messages, map[string]any{"role": "tool", "content": content})
		}
		payload = map[string]any{"messages": messages}
	}
	if hasTools {
		payload["tools"] = []map[string]any{{"type": "function", "function": map[string]any{"name": "dry_run_tool", "parameters": map[string]any{"type": "object"}}}}
	}
	raw, _ := json.Marshal(payload)
	return raw
}
