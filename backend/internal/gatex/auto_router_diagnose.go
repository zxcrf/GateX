package gatex

import (
	"context"
	"fmt"
	"math"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/Wei-Shaw/sub2api/internal/gatex/autorouter"
	"github.com/Wei-Shaw/sub2api/internal/gatex/catalog"
)

// diagnoseTimeout bounds the whole diagnosis: 12 scenarios × 3 protocols run
// one after another, each already capped by MaxDryRunTimeout.
const diagnoseTimeout = 10 * time.Second

// diagnosePriceCurrency is the catalog's own price unit. The diagnosis never
// guesses whether the catalog stores per-token or per-million prices: it only
// compares two numbers computed the same way.
const diagnosePriceCurrency = "catalog_unit"

// diagnoseScenarioDef is one built-in scenario: the input fragment every
// protocol reuses, plus the coarse input-token estimate used for pricing.
type diagnoseScenarioDef struct {
	Key                  string
	Label                string
	Input                autorouter.DryRunInput
	EstimatedInputTokens int
}

// Diagnose runs the fixed 12-scenario × 3-protocol matrix through the same
// dry-run the console exposes, then summarises the tiers, the risks and a
// catalogue-priced cost estimate. It is stateless: DryRun never touches the
// session store, the shadow store or the recorder.
func (d *autoRouterDryRun) Diagnose(ctx context.Context, in autorouter.DiagnoseInput) (autorouter.DiagnoseResult, error) {
	if d == nil || d.settings == nil {
		return autorouter.DiagnoseResult{}, autorouter.ErrDryRunUnavailable
	}
	if in.GroupID <= 0 {
		return autorouter.DiagnoseResult{}, &autorouter.InvalidError{Field: "group_id", Message: "group_id is required"}
	}
	model := strings.TrimSpace(in.Model)
	if model == "" {
		model = "auto"
	}
	if !autorouter.IsAutoNamespace(model) {
		return autorouter.DiagnoseResult{}, &autorouter.InvalidError{Field: "model", Message: "model must be in the auto namespace"}
	}
	ctx, cancel := context.WithTimeout(ctx, diagnoseTimeout)
	defer cancel()

	// The effective configuration is resolved once: the saved business policy
	// with the draft layer over it. DryRun resolves the same one per cell, so a
	// draft rejection surfaces before the matrix is built.
	//
	// The classifier is off unless the caller asks for it: 36 sequential calls
	// would not fit the request's budget, and a classifier that fails mid-way
	// silently falls back to the heuristic, which would make the matrix
	// disagree with the gateway. A diagnosis answers what the rules decide.
	useClassifier := false
	if in.UseClassifier != nil {
		useClassifier = *in.UseClassifier
	}
	template := autorouter.DryRunInput{
		DraftConfig:   in.DraftConfig,
		GroupID:       in.GroupID,
		UserID:        in.UserID,
		Model:         model,
		UseClassifier: &useClassifier,
	}
	saved := d.settings.Current()
	if saved.ForceOff {
		saved.Mode = autorouter.ModeOff
	}
	simCfg, usedDraft, err := dryRunConfig(saved, template)
	if err != nil {
		return autorouter.DiagnoseResult{}, err
	}
	protocols := append([]string{}, autorouter.DiagnoseProtocols...)
	res := autorouter.DiagnoseResult{
		Mode:            saved.Mode,
		SimulatedMode:   simCfg.Mode,
		Draft:           usedDraft,
		Model:           model,
		Protocols:       protocols,
		Matrix:          make([]autorouter.DiagnoseScenario, 0, len(diagnoseScenarios)),
		Recommendations: []string{},
		Warnings:        d.settings.WarningsFor(ctx, simCfg),
	}

	prices := d.diagnosePrices(ctx)
	baselineModel := ""
	if pool := simCfg.TierPools[autorouter.TierQuality]; len(pool) > 0 {
		baselineModel = strings.TrimSpace(pool[0])
	}
	baselinePrice, baselinePriced := prices[baselineModel]
	baselinePriced = baselinePriced && baselinePrice.priced && baselineModel != ""

	counts := autorouter.DiagnoseTierCounts{}
	risk := 0
	noCandidate := 0
	messagesRisk := 0
	for _, def := range diagnoseScenarios {
		scenario := autorouter.DiagnoseScenario{Key: def.Key, Label: def.Label, Cells: make([]autorouter.DiagnoseCell, 0, len(protocols))}
		for _, protocol := range protocols {
			cellIn := def.Input
			cellIn.Endpoint = protocol
			cellIn.DraftConfig = in.DraftConfig
			cellIn.GroupID = in.GroupID
			cellIn.UserID = in.UserID
			cellIn.Model = model
			cellIn.UseClassifier = &useClassifier
			cell := d.diagnoseCell(ctx, cellIn)
			cell.Protocol = protocol
			switch cell.Status {
			case autorouter.DiagnoseStatusOK:
				switch cell.Tier {
				case autorouter.TierEco:
					counts.Eco++
				case autorouter.TierBalanced:
					counts.Balanced++
				case autorouter.TierQuality:
					counts.Quality++
				default:
					counts.None++
				}
			case autorouter.DiagnoseStatusNoCandidate:
				risk++
				noCandidate++
				if protocol == "messages" {
					messagesRisk++
				}
			default:
				risk++
				if protocol == "messages" {
					messagesRisk++
				}
			}
			scenario.Cells = append(scenario.Cells, cell)
		}
		res.Matrix = append(res.Matrix, scenario)
	}

	cost := autorouter.DiagnoseCost{Currency: diagnosePriceCurrency}
	for i, scenario := range res.Matrix {
		tokens := diagnoseScenarios[i].EstimatedInputTokens
		outputTokens := tokens / 4
		if outputTokens < 64 {
			outputTokens = 64
		}
		if outputTokens > 4096 {
			outputTokens = 4096
		}
		for _, cell := range scenario.Cells {
			if cell.Status != autorouter.DiagnoseStatusOK {
				continue
			}
			if price, ok := prices[cell.SelectedModel]; ok && price.priced {
				cost.EstimatedCost += float64(tokens)*price.input + float64(outputTokens)*price.output
				cost.PricedCalls++
			} else {
				cost.PriceIncomplete = true
				cost.UnpricedCalls++
			}
			if !baselinePriced {
				cost.PriceIncomplete = true
				continue
			}
			cost.BaselineCost += float64(tokens)*baselinePrice.input + float64(outputTokens)*baselinePrice.output
		}
	}
	if cost.BaselineCost > 0 {
		ratio := (cost.BaselineCost - cost.EstimatedCost) / cost.BaselineCost
		if ratio < 0 {
			ratio = 0
		}
		if ratio > 1 {
			ratio = 1
		}
		cost.SavingRatio = math.Round(ratio*10000) / 10000
	}

	calls := len(res.Matrix) * len(protocols)
	res.Summary = autorouter.DiagnoseSummary{
		Scenarios:  len(res.Matrix),
		Calls:      calls,
		RiskCount:  risk,
		TierCounts: counts,
		Cost:       cost,
	}
	res.Recommendations = diagnoseRecommendations(diagnoseReport{
		calls:        calls,
		risk:         risk,
		noCandidate:  noCandidate,
		messagesRisk: messagesRisk,
		counts:       counts,
		cost:         cost,
	})
	return res, nil
}

// diagnoseCell simulates one scenario under one protocol. An error or a missing
// selection is reported as a cell, never as a request failure: the matrix is
// the answer.
func (d *autoRouterDryRun) diagnoseCell(ctx context.Context, in autorouter.DryRunInput) autorouter.DiagnoseCell {
	res, err := d.DryRun(ctx, in)
	cell := autorouter.DiagnoseCell{}
	if err != nil {
		cell.Status = autorouter.DiagnoseStatusError
		cell.Error = err.Error()
		return cell
	}
	cell.Tier = res.Steps.Step3.Tier
	cell.SelectedModel = res.Steps.Step3.SelectedModel
	cell.DegradedReason = res.Steps.Step1.DegradedReason
	cell.LatencyMS = res.Steps.Step1.LatencyMS
	// The diagnosis reports the tier the rules decided, so shadow mode answers
	// with the shadow hop's model instead of the fixed fallback.
	if res.Steps.Step3.Shadow.Active && res.Steps.Step3.Shadow.ShadowSelected != "" {
		cell.SelectedModel = res.Steps.Step3.Shadow.ShadowSelected
	}
	if res.Error != "" || cell.SelectedModel == "" {
		cell.Status = autorouter.DiagnoseStatusNoCandidate
		cell.Error = res.Error
		if cell.Error == "" {
			cell.Error = "no candidate selected"
		}
	} else {
		cell.Status = autorouter.DiagnoseStatusOK
	}
	return cell
}

// diagnosePrice is one model's catalogue price pair; priced is false when the
// catalogue does not carry both numbers.
type diagnosePrice struct {
	input  float64
	output float64
	priced bool
}

// diagnosePrices indexes the published catalogue by model code. An unreadable
// catalogue leaves the map empty: every routed call then counts as unpriced.
func (d *autoRouterDryRun) diagnosePrices(ctx context.Context) map[string]diagnosePrice {
	out := map[string]diagnosePrice{}
	if d == nil || d.catalog == nil {
		return out
	}
	items, _, err := d.catalog.List(ctx, catalog.ListFilter{Status: catalog.StatusPublished}, catalog.Page{Limit: 500})
	if err != nil {
		return out
	}
	for i := range items {
		item := &items[i]
		code := strings.TrimSpace(item.Model.Code)
		if code == "" || item.Version == nil {
			continue
		}
		p := item.Version.Prices
		if p.InputPrice == nil || p.OutputPrice == nil {
			continue
		}
		out[code] = diagnosePrice{input: *p.InputPrice, output: *p.OutputPrice, priced: true}
	}
	return out
}

// diagnoseReport is the input of the deterministic recommendation rules.
type diagnoseReport struct {
	calls        int
	risk         int
	noCandidate  int
	messagesRisk int
	counts       autorouter.DiagnoseTierCounts
	cost         autorouter.DiagnoseCost
}

// diagnoseRecommendations appends the deterministic Chinese advice, each line
// at most once, in a fixed order.
func diagnoseRecommendations(r diagnoseReport) []string {
	out := []string{}
	add := func(s string) {
		for _, existing := range out {
			if existing == s {
				return
			}
		}
		out = append(out, s)
	}
	if r.risk > 0 && r.noCandidate == r.risk {
		add("存在无法路由的场景：请检查各档位候选池是否为空，或分组是否缺少对应协议模型。")
	}
	if r.messagesRisk > 0 {
		add("messages 协议存在 404 风险：请为 quality/balanced 档补充 Anthropic 协议模型，或确认分组已开启 /v1/messages 转发。")
	}
	if r.calls > 0 && float64(r.counts.Quality) > float64(r.calls)/2 {
		add("高质量档占比过高（>50%），建议下调 bias 或补充 balanced 档候选以降低成本。")
	}
	if r.counts.Eco == 0 {
		add("没有任何请求落入经济档：请确认 tool_floor 与 bias 配置是否过严。")
	}
	if r.cost.PriceIncomplete {
		add("部分候选模型缺少目录单价，成本估算不完整；请在模型中补齐价格后重试。")
	}
	if r.cost.SavingRatio > 0 {
		add(fmt.Sprintf("按目录单价估算，智能分档相较全部走高质量档可降本约 %.1f%%。", r.cost.SavingRatio*100))
	}
	if len(out) == 0 && r.risk == 0 {
		add("当前配置在 12 个典型场景 × 3 种协议下均可稳定路由。")
	}
	return out
}

// repeatToBytes builds an ASCII filler of exactly size bytes.
func repeatToBytes(unit string, size int) string {
	if size <= 0 || unit == "" {
		return ""
	}
	if size <= len(unit) {
		return unit[:size]
	}
	reps := size/len(unit) + 1
	return strings.Repeat(unit, reps)[:size]
}

// repeatToRunes builds a natural-language filler of about runes characters.
func repeatToRunes(unit string, runes int) string {
	if runes <= 0 || unit == "" {
		return ""
	}
	n := utf8.RuneCountInString(unit)
	if n == 0 {
		return ""
	}
	return strings.Repeat(unit, runes/n+1)
}

// diagnoseInputTokens is the same coarse estimate the gateway derives from a
// request body: characters / 4, messages included.
func diagnoseInputTokens(in autorouter.DryRunInput) int {
	chars := utf8.RuneCountInString(in.SystemPrompt) + utf8.RuneCountInString(in.Prompt)
	for _, m := range in.Messages {
		chars += utf8.RuneCountInString(m.Content)
	}
	return (chars + 3) / 4
}

// diagnoseScenarios are the twelve built-in scenarios. The long-context one
// stays inside the dry-run input caps (12 KiB prompt, 8 KiB system prompt,
// 8 KiB per message) and still pushes TotalChars far past the heuristic's
// long-prompt threshold.
var diagnoseScenarios = buildDiagnoseScenarios()

func buildDiagnoseScenarios() []diagnoseScenarioDef {
	codePrompt := "用 Go 实现一个带超时控制的并发 HTTP 客户端，要求：\n" +
		"1. 支持 context 取消；\n2. 限制最大并发数；\n3. 失败重试带指数退避。\n\n" +
		"示例骨架：\n```go\nfunc Get(ctx context.Context, url string) ([]byte, error) {\n\t// TODO\n}\n```\n" +
		"请补全实现并说明并发控制方式。"
	stackPrompt := "下面是一次运行失败的日志，请定位根因并给出修复补丁：\n\n" +
		"Traceback (most recent call last):\n" +
		"  File \"worker.py\", line 42, in run\n    handle(payload)\n" +
		"  File \"worker.py\", line 28, in handle\n    return payload[\"items\"][0]\n" +
		"KeyError: 'items'\n\n" +
		"goroutine 1 [running]:\nmain.handle(...)\n\t/app/main.go:88\n" +
		"panic: runtime error: nil pointer dereference"
	jsonPrompt := "从下面的用户信息中抽取字段：\n{\"name\":\"张三\",\"age\":30,\"city\":\"上海\"}"

	defs := []diagnoseScenarioDef{
		{Key: "greeting", Label: "简单问候", Input: autorouter.DryRunInput{Prompt: "你好"}},
		{Key: "tools_greeting", Label: "20 工具简单问候", Input: autorouter.DryRunInput{
			Prompt: "你好", HasTools: true, ToolCount: 20,
		}},
		{Key: "translation", Label: "翻译", Input: autorouter.DryRunInput{
			Prompt: "把下面这句话翻译成英文：今天天气很好。",
		}},
		{Key: "summary", Label: "摘要", Input: autorouter.DryRunInput{
			Prompt:       repeatToRunes("这是一段需要被提炼要点的中文段落，包含背景、问题、方案与结论四个部分。", 800),
			SystemPrompt: "你是一个摘要助手，请提炼要点。",
		}},
		{Key: "json_extract", Label: "JSON 抽取", Input: autorouter.DryRunInput{
			Prompt:       jsonPrompt,
			SystemPrompt: "你是信息抽取助手，请以 JSON 输出，只输出 JSON，不要解释。",
		}},
		{Key: "grounded_qa", Label: "知识问答", Input: autorouter.DryRunInput{
			Prompt: "什么是 HTTP/2 多路复用？请根据上下文回答。", HasTools: true, ToolCount: 2,
		}},
		{Key: "code_impl", Label: "代码实现", Input: autorouter.DryRunInput{
			Prompt: codePrompt, HasTools: true, ToolCount: 3,
		}},
		{Key: "stack_debug", Label: "堆栈调试", Input: autorouter.DryRunInput{
			Prompt: stackPrompt, HasTools: true, ToolCount: 2, HasToolError: true, IsToolTurn: true,
		}},
		{Key: "architecture", Label: "架构设计", Input: autorouter.DryRunInput{
			Prompt: "设计一个支持多租户的 API 网关路由架构，说明分片、限流与故障隔离。",
		}},
		{Key: "long_context_32k", Label: "32K 长上下文", Input: autorouter.DryRunInput{
			SystemPrompt: repeatToBytes("policy line: answer with the shortest correct answer. ", 8000),
			Prompt:       repeatToBytes("context line: the deployment serves many tenants behind one gateway. ", 12000),
			Messages: []autorouter.DryRunMessage{
				{Role: "user", Content: repeatToBytes("prior turn question: summarise the routing policy. ", 8000)},
				{Role: "assistant", Content: repeatToBytes("prior turn answer: the routing policy is described above. ", 8000)},
			},
		}},
		{Key: "vision", Label: "视觉图片", Input: autorouter.DryRunInput{
			Prompt: "这张图里有什么？", HasVision: true,
		}},
		{Key: "reasoning_explicit", Label: "显式 reasoning", Input: autorouter.DryRunInput{
			Prompt: "证明根号 2 是无理数。", HasReasoning: true,
		}},
	}
	for i := range defs {
		defs[i].EstimatedInputTokens = diagnoseInputTokens(defs[i].Input)
	}
	return defs
}
