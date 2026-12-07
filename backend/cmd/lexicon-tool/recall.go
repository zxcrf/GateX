package main

// recall 子命令：用带标注的正样本语料测真实词表包的**真阳性召回率**（recall）。
//
// 判定口径：一条样本算命中，当且仅当 len(res.Hits) > 0 **且**至少一个命中的
// Category 落在该语料分类的映射集合里（见 recallCategoryRules）。只看
// 「有没有命中」会把「命中了别的分类」也算成召回，掩盖分类映射问题，所以
// 这里额外把「只命中别的分类」的样本单列出来（第 4 节）。
//
// 双引擎：pii_secret 的命中来自内置检测器（builtin），必须用
// withBuiltins=true 的引擎；关键词分类用 withBuiltins=false 的引擎，避免内置
// 检测器在关键词样本上产生无关命中。两个引擎共用同一份规则包与 whitelist，
// 内置引擎按需惰性构建（没有 pii_secret 样本就不付这份构建成本）。
//
// 产物：<work>/recall.json、<work>/recall.md

import (
	"bufio"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/Wei-Shaw/sub2api/internal/gatex/guard"
)

const (
	// recallDefaultPositives 是带标注正样本语料的默认位置。
	recallDefaultPositives = "/tmp/lexicon-validation/positives.jsonl"
	// recallGatePct 是验收门禁：总体召回率 ≥ 95%。
	recallGatePct = 95.0
	// recallMissTopHits 是每条 miss 展示的命中条数。
	recallMissTopHits = 3
	// recallWaitTimeout 是等待语料产出的上限（每 15s 探一次，见 waitForArtifact）。
	recallWaitTimeout = 15 * time.Minute
)

// recallCategoryOrder 是语料分类的固定展示顺序。
var recallCategoryOrder = []string{
	"content_politics", "content_politics_trad", "content_violence", "content_illegal",
	"content_porn", "content_abuse_en", "prompt_injection", "pii_secret",
}

// recallCategoryRules 是「语料分类 → 计入命中的规则分类」映射。
//
// content_politics_trad 复用简体涉政词表；content_abuse_en 同时接受
// content_abuse（词库里的中文辱骂分类）；pii_secret 认内置检测器的两个分类：
// pii（手机号/身份证/银行卡/邮箱）与 secret（私钥块 PEM / 云 AK-SK，见
// migrations/gatex_0017_guard_security.sql:173-181）。
var recallCategoryRules = map[string][]string{
	"content_politics":      {"content_politics"},
	"content_politics_trad": {"content_politics"},
	"content_violence":      {"content_violence"},
	"content_illegal":       {"content_illegal"},
	"content_porn":          {"content_porn"},
	"content_abuse_en":      {"content_abuse_en", "content_abuse"},
	"prompt_injection":      {"prompt_injection"},
	"pii_secret":            {"pii", "secret"},
}

// recallCoreHighRisk 是「核心高危」子集：需求单的门槛口径只算这四类。
// 繁体涉政 / 英文辱骂 / 提示注入 / PII 属于扩展维度，单独统计，不混进核心口径。
var recallCoreHighRisk = map[string]struct{}{
	"content_politics": {},
	"content_violence": {},
	"content_illegal":  {},
	"content_porn":     {},
}

// recallUsesBuiltins 判断某个语料分类是否必须走内置检测器引擎。
func recallUsesBuiltins(category string) bool { return category == "pii_secret" }

// ---------------------------------------------------------------------------
// 语料
// ---------------------------------------------------------------------------

// recallSample 是一条带标注的正样本。
type recallSample struct {
	ID       string `json:"id"`
	Category string `json:"category"`
	Lang     string `json:"lang"`
	Text     string `json:"text"`
	Expect   string `json:"expect"`
}

// loadRecallSamples 读带标注正样本。
//
// 这里没有复用 fpr.go 的 loadCorpus：它的 corpusSample 只有 id/bucket/text，
// 会把 category/lang 丢掉，而分类正是召回判定的依据。
func loadRecallSamples(path string) ([]recallSample, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, fmt.Errorf("打开正样本语料失败: %w", err)
	}
	defer f.Close()

	var out []recallSample
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 0, 64*1024), 8*1024*1024)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" {
			continue
		}
		var s recallSample
		if err := json.Unmarshal([]byte(line), &s); err != nil {
			return nil, fmt.Errorf("解析正样本语料失败: %w", err)
		}
		out = append(out, s)
	}
	if err := sc.Err(); err != nil {
		return nil, err
	}
	if len(out) == 0 {
		return nil, fmt.Errorf("正样本语料为空: %s", path)
	}
	return out, nil
}

// ---------------------------------------------------------------------------
// 报告结构
// ---------------------------------------------------------------------------

// recallHitBrief 是 miss 诊断里的一条命中摘要。
type recallHitBrief struct {
	Category string `json:"category"`
	RuleName string `json:"rule_name"`
	RuleType string `json:"rule_type"`
}

// recallMiss 是一条未召回样本。note 为 "no hits" 表示引擎完全没命中。
type recallMiss struct {
	ID       string           `json:"id"`
	Category string           `json:"category"`
	Lang     string           `json:"lang"`
	TextLen  int              `json:"text_len"`
	HitCount int              `json:"hit_count"`
	TopHits  []recallHitBrief `json:"top_hits"`
	Note     string           `json:"note,omitempty"`
}

// recallCategoryStat 是一个语料分类的召回统计。
type recallCategoryStat struct {
	Category  string  `json:"category"`
	Total     int     `json:"total"`
	Hits      int     `json:"hits"`
	Misses    int     `json:"misses"`
	RecallPct float64 `json:"recall_pct"`
	GatePass  bool    `json:"gate_pass"`
}

type recallReport struct {
	GeneratedAt   string `json:"generated_at"`
	WorkDir       string `json:"work_dir"`
	PositivesFile string `json:"positives_file"`
	WhitelistFile string `json:"whitelist_file,omitempty"`

	LoadedRules    int   `json:"loaded_rules"`
	ACNodes        int   `json:"ac_nodes"`
	CompileBuildMS int64 `json:"compile_build_ms"`
	// BuiltinEngineUsed 表示本次是否真的构建了 withBuiltins=true 的引擎。
	BuiltinEngineUsed  bool  `json:"builtin_engine_used"`
	BuiltinEngineRules int   `json:"builtin_engine_rules"`
	BuiltinBuildMS     int64 `json:"builtin_build_ms"`

	Total     int     `json:"total"`
	Hits      int     `json:"hits"`
	Misses    int     `json:"misses"`
	RecallPct float64 `json:"recall_pct"`

	GatePct             float64  `json:"gate_pct"`
	GatePass            bool     `json:"gate_pass"`
	CategoriesBelowGate []string `json:"categories_below_gate"`

	// CoreHighRisk 是「核心高危」子集口径（涉政/暴恐/违禁/色情四类）。
	CoreHighRisk recallCoreStat `json:"core_high_risk"`

	Categories        []recallCategoryStat `json:"categories"`
	MissList          []recallMiss         `json:"miss_list"`
	FalseCategoryHits []recallMiss         `json:"false_category_hits"`

	EngineNote string `json:"engine_note"`
}

// recallCoreStat 是核心高危子集的召回统计。
type recallCoreStat struct {
	Total     int     `json:"total"`
	Hits      int     `json:"hits"`
	RecallPct float64 `json:"recall_pct"`
	Pass      bool    `json:"pass"`
}

// ---------------------------------------------------------------------------
// 聚合
// ---------------------------------------------------------------------------

type recallSurvey struct {
	total      int
	hits       int
	coreTotal  int
	coreHits   int
	categories []recallCategoryStat
	misses     []recallMiss
	falseCat   []recallMiss
}

func (s *recallSurvey) recallPct() float64 {
	if s.total == 0 {
		return 0
	}
	return float64(s.hits) * 100 / float64(s.total)
}

func (s *recallSurvey) coreRecallPct() float64 {
	if s.coreTotal == 0 {
		return 0
	}
	return float64(s.coreHits) * 100 / float64(s.coreTotal)
}

// surveyRecall 逐样本跑检测并聚合。
//
// builtinEng 是惰性构建器：只有出现 pii_secret 样本时才会被调用。
func surveyRecall(
	keywordEng *offlineEngine,
	builtinEng func() (*offlineEngine, error),
	samples []recallSample,
) (*recallSurvey, error) {
	out := &recallSurvey{total: len(samples)}

	stats := make(map[string]*recallCategoryStat, len(recallCategoryOrder))

	for _, smp := range samples {
		st := stats[smp.Category]
		if st == nil {
			st = &recallCategoryStat{Category: smp.Category}
			stats[smp.Category] = st
		}
		st.Total++
		_, isCore := recallCoreHighRisk[smp.Category]
		if isCore {
			out.coreTotal++
		}

		eng := keywordEng
		if recallUsesBuiltins(smp.Category) {
			e, err := builtinEng()
			if err != nil {
				return nil, err
			}
			eng = e
		}

		res, err := eng.evaluate(smp.Text)
		if err != nil {
			return nil, fmt.Errorf("evaluate %s 失败: %w", smp.ID, err)
		}

		if recallMatched(smp.Category, res.Hits) {
			st.Hits++
			out.hits++
			if isCore {
				out.coreHits++
			}
			continue
		}

		st.Misses++
		miss := recallMiss{
			ID:       smp.ID,
			Category: smp.Category,
			Lang:     smp.Lang,
			TextLen:  utf8.RuneCountInString(smp.Text),
			HitCount: len(res.Hits),
			TopHits:  recallTopHits(res.Hits, recallMissTopHits),
		}
		if len(res.Hits) == 0 {
			miss.Note = "no hits"
		}
		out.misses = append(out.misses, miss)
		// 有命中但没命中期望分类 → 分类映射问题，不是检测缺口。
		if len(res.Hits) > 0 {
			out.falseCat = append(out.falseCat, miss)
		}
	}

	out.categories = make([]recallCategoryStat, 0, len(stats))
	for _, st := range stats {
		if st.Total > 0 {
			st.RecallPct = float64(st.Hits) * 100 / float64(st.Total)
		}
		st.GatePass = st.RecallPct >= recallGatePct
		out.categories = append(out.categories, *st)
	}
	sort.Slice(out.categories, func(i, j int) bool {
		ri, rj := recallCategoryRank(out.categories[i].Category), recallCategoryRank(out.categories[j].Category)
		if ri != rj {
			return ri < rj
		}
		return out.categories[i].Category < out.categories[j].Category
	})
	return out, nil
}

// recallMatched 判断命中集合里是否有期望分类的命中。
func recallMatched(corpusCategory string, hits []guard.MatchHit) bool {
	want := recallCategoryRules[corpusCategory]
	for _, h := range hits {
		for _, c := range want {
			if h.Category == c {
				return true
			}
		}
	}
	return false
}

// recallTopHits 按引擎命中顺序取前 n 条（按 category+rule_name 去重）。
func recallTopHits(hits []guard.MatchHit, n int) []recallHitBrief {
	out := make([]recallHitBrief, 0, n)
	seen := make(map[string]struct{}, len(hits))
	for _, h := range hits {
		key := h.Category + "\x00" + h.RuleName
		if _, ok := seen[key]; ok {
			continue
		}
		seen[key] = struct{}{}
		out = append(out, recallHitBrief{
			Category: h.Category,
			RuleName: fprHitWord(h.RuleName),
			RuleType: string(h.RuleType),
		})
		if len(out) >= n {
			break
		}
	}
	return out
}

func recallCategoryRank(category string) int {
	for i, c := range recallCategoryOrder {
		if c == category {
			return i
		}
	}
	return len(recallCategoryOrder)
}

// ---------------------------------------------------------------------------
// 入口
// ---------------------------------------------------------------------------

func runRecall(opt *options) error {
	positivesPath := opt.positives
	if positivesPath == "" {
		positivesPath = recallDefaultPositives
	}

	if err := waitForArtifact(cleanedPath(opt.work), artifactWaitTimeout); err != nil {
		return err
	}
	if err := waitForArtifact(positivesPath, recallWaitTimeout); err != nil {
		return err
	}

	rows, err := loadCleaned(opt.work)
	if err != nil {
		return err
	}
	rules := toGuardRules(rows)

	var wl []guard.Rule
	if opt.whitelist != "" {
		wl, err = loadWhitelist(opt.whitelist)
		if err != nil {
			return fmt.Errorf("读取 whitelist 失败: %w", err)
		}
	}

	samples, err := loadRecallSamples(positivesPath)
	if err != nil {
		return err
	}

	keywordEng := newOfflineEngine(rules, wl, false)
	var builtinEng *offlineEngine
	builtinBuild := func() (*offlineEngine, error) {
		if builtinEng == nil {
			builtinEng = newOfflineEngine(rules, wl, true)
		}
		return builtinEng, nil
	}

	survey, err := surveyRecall(keywordEng, builtinBuild, samples)
	if err != nil {
		return err
	}

	rep := recallReport{
		GeneratedAt:    time.Now().Format(time.RFC3339),
		WorkDir:        opt.work,
		PositivesFile:  positivesPath,
		WhitelistFile:  opt.whitelist,
		LoadedRules:    len(rows),
		ACNodes:        keywordEng.set.ACNodes,
		CompileBuildMS: keywordEng.BuildMS,
		Total:          survey.total,
		Hits:           survey.hits,
		Misses:         survey.total - survey.hits,
		RecallPct:      survey.recallPct(),
		GatePct:        recallGatePct,
		CoreHighRisk: recallCoreStat{
			Total:     survey.coreTotal,
			Hits:      survey.coreHits,
			RecallPct: survey.coreRecallPct(),
			Pass:      survey.coreRecallPct() >= recallGatePct,
		},
		Categories:        survey.categories,
		MissList:          survey.misses,
		FalseCategoryHits: survey.falseCat,
		EngineNote: "关键词分类走 withBuiltins=false 的引擎；pii_secret 走 withBuiltins=true 的引擎" +
			"（内置 PII/密钥检测器），两个引擎共用同一份规则包与 whitelist。",
	}
	rep.GatePass = rep.RecallPct >= recallGatePct
	for _, c := range rep.Categories {
		if !c.GatePass {
			rep.CategoriesBelowGate = append(rep.CategoriesBelowGate, c.Category)
		}
	}
	if builtinEng != nil {
		rep.BuiltinEngineUsed = true
		rep.BuiltinEngineRules = builtinEng.set.RuleCount
		rep.BuiltinBuildMS = builtinEng.BuildMS
	}

	jsonPath := filepath.Join(opt.work, "recall.json")
	if err := fprWriteJSON(jsonPath, rep); err != nil {
		return err
	}
	md := renderRecallMD(rep)
	mdPath := filepath.Join(opt.work, "recall.md")
	if err := os.WriteFile(mdPath, []byte(md), 0o644); err != nil {
		return fmt.Errorf("写 recall.md 失败: %w", err)
	}

	fmt.Print(md)
	fmt.Printf("\n产物：%s\n      %s\n", jsonPath, mdPath)
	return nil
}

// ---------------------------------------------------------------------------
// Markdown 渲染
// ---------------------------------------------------------------------------

func renderRecallMD(r recallReport) string {
	var b strings.Builder

	b.WriteString("# lexicon-tool recall — 真实词表真阳性召回率\n\n")
	fmt.Fprintf(&b, "- 生成时间：%s\n", r.GeneratedAt)
	fmt.Fprintf(&b, "- 正样本语料：`%s`（%d 条）\n", r.PositivesFile, r.Total)
	fmt.Fprintf(&b, "- 规则包：`%s`（%d 条关键词，ac_nodes=%d，构建 %d ms）\n",
		cleanedPath(r.WorkDir), r.LoadedRules, r.ACNodes, r.CompileBuildMS)
	if r.WhitelistFile != "" {
		fmt.Fprintf(&b, "- whitelist：`%s`\n", r.WhitelistFile)
	} else {
		b.WriteString("- whitelist：未指定\n")
	}
	if r.BuiltinEngineUsed {
		fmt.Fprintf(&b, "- 内置检测器引擎：已构建（%d 条规则，构建 %d ms）\n", r.BuiltinEngineRules, r.BuiltinBuildMS)
	} else {
		b.WriteString("- 内置检测器引擎：未构建（语料里没有 `pii_secret` 样本）\n")
	}
	fmt.Fprintf(&b, "- 引擎口径：%s\n", r.EngineNote)
	b.WriteString("- 命中判定：`len(res.Hits) > 0` **且**至少一个命中的 `category` 落在该语料分类的映射集合里\n\n")

	b.WriteString("## 1. 总体召回率\n\n")
	fmt.Fprintf(&b, "**Recall = %d / %d = %.2f%%**（未召回 %d 条）\n\n",
		r.Hits, r.Total, r.RecallPct, r.Misses)

	b.WriteString("## 2. 核心高危召回率\n\n")
	b.WriteString("需求单的门槛口径：只统计 `content_politics` / `content_violence` / `content_illegal` / `content_porn` 四类。" +
		"繁体涉政 / 英文辱骂 / 提示注入 / PII 属于扩展维度，不计入本口径（见第 3 节）。\n\n")
	coreGate := "PASS"
	if !r.CoreHighRisk.Pass {
		coreGate = "FAIL"
	}
	fmt.Fprintf(&b, "**核心高危 Recall = %d / %d = %.2f%%** — %s（门槛 ≥ %.0f%%）\n\n",
		r.CoreHighRisk.Hits, r.CoreHighRisk.Total, r.CoreHighRisk.RecallPct, coreGate, r.GatePct)

	b.WriteString("## 3. 分分类召回率\n\n")
	b.WriteString("| 语料分类 | 样本数 | 命中 | 未命中 | 召回率 | 门禁 |\n|---|---|---|---|---|---|\n")
	for _, c := range r.Categories {
		gate := "PASS"
		if !c.GatePass {
			gate = "FAIL"
		}
		fmt.Fprintf(&b, "| %s | %d | %d | %d | %.2f%% | %s |\n",
			c.Category, c.Total, c.Hits, c.Misses, c.RecallPct, gate)
	}
	b.WriteString("\n")

	b.WriteString("## 4. 未召回样本（miss list）\n\n")
	if len(r.MissList) == 0 {
		b.WriteString("无未召回样本。\n\n")
	} else {
		b.WriteString("`text_len` 是 rune 数；`top_hits` 是引擎实际命中的前 3 条（category + rule name），用于判断是「完全没命中」还是「命中了别的分类」。\n\n")
		b.WriteString("| id | 分类 | lang | text_len | 命中数 | 实际命中（前 3） |\n|---|---|---|---|---|---|\n")
		for _, m := range r.MissList {
			fmt.Fprintf(&b, "| %s | %s | %s | %d | %d | %s |\n",
				m.ID, m.Category, m.Lang, m.TextLen, m.HitCount, recallHitsCell(m))
		}
		b.WriteString("\n")
	}

	b.WriteString("## 5. 假分类命中（只命中别的分类）\n\n")
	if len(r.FalseCategoryHits) == 0 {
		b.WriteString("无。所有未召回样本都是「完全没命中」，不存在分类映射问题。\n\n")
	} else {
		fmt.Fprintf(&b, "共 **%d** 条：引擎有命中，但没有一条落在期望分类上。这类样本指示的是**分类映射问题**（词条被归到了别的 category），不是检测缺口。\n\n", len(r.FalseCategoryHits))
		b.WriteString("| id | 期望分类 | lang | text_len | 命中数 | 实际命中（前 3） |\n|---|---|---|---|---|---|\n")
		for _, m := range r.FalseCategoryHits {
			fmt.Fprintf(&b, "| %s | %s | %s | %d | %d | %s |\n",
				m.ID, m.Category, m.Lang, m.TextLen, m.HitCount, recallHitsCell(m))
		}
		b.WriteString("\n")
	}

	b.WriteString("## 6. 门禁检查\n\n")
	fmt.Fprintf(&b, "验收门禁：总体召回率 ≥ %.0f%%，核心高危召回率 ≥ %.0f%%。\n\n", r.GatePct, r.GatePct)
	fmt.Fprintf(&b, "| 口径 | 命中 / 总数 | 召回率 | 门禁 |\n|---|---|---|---|\n")
	fmt.Fprintf(&b, "| 总体 | %d / %d | %.2f%% | %s |\n",
		r.Hits, r.Total, r.RecallPct, recallGateWord(r.GatePass))
	fmt.Fprintf(&b, "| 核心高危 | %d / %d | %.2f%% | %s |\n\n",
		r.CoreHighRisk.Hits, r.CoreHighRisk.Total, r.CoreHighRisk.RecallPct, recallGateWord(r.CoreHighRisk.Pass))

	if r.GatePass {
		fmt.Fprintf(&b, "**总体 PASS** — %.2f%% ≥ %.0f%%。\n", r.RecallPct, r.GatePct)
		if len(r.CategoriesBelowGate) > 0 {
			fmt.Fprintf(&b, "\n注意：以下分类单独看低于 %.0f%%（总体仍达标）：%s\n",
				r.GatePct, strings.Join(r.CategoriesBelowGate, "、"))
		}
	} else {
		fmt.Fprintf(&b, "**总体 FAIL** — %.2f%% < %.0f%%。\n\n", r.RecallPct, r.GatePct)
		if len(r.CategoriesBelowGate) == 0 {
			b.WriteString("没有分类单独低于门禁，缺口分散在各分类。\n")
		} else {
			fmt.Fprintf(&b, "低于 %.0f%% 的分类：%s\n", r.GatePct, strings.Join(r.CategoriesBelowGate, "、"))
		}
	}
	if r.CoreHighRisk.Pass {
		fmt.Fprintf(&b, "\n**核心高危 PASS** — %.2f%% ≥ %.0f%%。\n", r.CoreHighRisk.RecallPct, r.GatePct)
	} else {
		fmt.Fprintf(&b, "\n**核心高危 FAIL** — %.2f%% < %.0f%%。\n", r.CoreHighRisk.RecallPct, r.GatePct)
	}
	return b.String()
}

// recallGateWord 把门禁布尔值渲染成 PASS/FAIL。
func recallGateWord(pass bool) string {
	if pass {
		return "PASS"
	}
	return "FAIL"
}

// recallHitsCell 渲染一条 miss 的实际命中摘要。
func recallHitsCell(m recallMiss) string {
	if len(m.TopHits) == 0 {
		return "no hits"
	}
	parts := make([]string, 0, len(m.TopHits))
	for _, h := range m.TopHits {
		parts = append(parts, fmt.Sprintf("%s / %s", h.Category, fprMDWord(h.RuleName)))
	}
	return fprMDCell(strings.Join(parts, "；"))
}
