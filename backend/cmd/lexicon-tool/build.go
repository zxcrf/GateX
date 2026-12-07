package main

// build 子命令：把多个上游词库装配成 GateX 的标准 / 严格词库包。
//
// 与 clean 的区别：clean 只处理单一数据源（Sensitive-lexicon），build 处理
// 多源、多 profile，并且多了一步「用调优语料反推规则取舍」的闭环。
//
// 产物（<out>/<profile>/）：
//
//	rules.jsonl              最终规则集（CleanedRule + source_id）
//	whitelist.txt            白名单词表（每行一个短语）
//	whitelist.jsonl          白名单规则对象
//	THIRD_PARTY_LICENSES.md  逐源许可证声明
//	MANIFEST.json            溯源清单（可提交进仓库，不含明文敏感词）
//
// 以及 <out>/gatex-lexicon-<profile>-v1.tar.gz，内含前 4 个文件。
//
// MANIFEST.json 是 tarball 的**兄弟文件**，不打进 tarball：package_sha256 记录
// tarball 自身的摘要，若把 MANIFEST 装进 tarball 就形成循环依赖。tarball 因此
// 也不含 generated_at，逐字节可复现。
//
// 红线：**绝不把真实敏感词打到 stdout**。进度行只报计数；MANIFEST 的
// tuned_out 只存 SHA-256 前缀 + 长度。

import (
	"archive/tar"
	"bufio"
	"compress/gzip"
	"crypto/sha256"
	"encoding/hex"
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

// buildToolVersion 是 MANIFEST 的 tool_version，产物格式变更时递增。
const buildToolVersion = "1"

// whitelistTopN 是白名单最多导出的短语数。
const whitelistTopN = 200

// tuneMaxRounds 是调优循环的硬上限。规则只会被删除，命中数单调不增，
// 正常情况下 1 轮就收敛；上限只是防御。
const tuneMaxRounds = 8

// ---------------------------------------------------------------------------
// 规则与候选
// ---------------------------------------------------------------------------

// BuiltRule 是 rules.jsonl 的一行：CleanedRule 的全部字段 + 溯源用的 source_id。
// 匿名嵌入让 JSON 字段与 cleaned.jsonl 完全一致，只多一个 source_id。
type BuiltRule struct {
	CleanedRule
	SourceID string `json:"source_id"`
}

// buildCandidate 是一条通过保留谓词与内容护栏、等待跨源去重的候选词。
type buildCandidate struct {
	Norm       string
	Raw        string
	SourceID   string
	SourceFile string
	File       sourceFile
	LineIdx    int
}

// categoryRiskRank 是跨源去重时的风险优先级：数字越小风险越高。
//
// 与 main.go 的 categorySpec.RiskRank 同一思路，但按 build 的分类表重新标定：
// content_other 在这里是 4（最低），而 categorySpec 里是 3。
func categoryRiskRank(category string) int {
	switch category {
	case "content_politics", "content_violence", "content_illegal", "prompt_injection":
		return 1
	case "content_porn":
		return 2
	case "content_abuse", "content_abuse_en", "content_ad":
		return 3
	default:
		return 4
	}
}

// betterBuildCandidate 报告 a 是否应该顶替 b 成为该规范化词的唯一代表。
// 顺序：RiskRank 小者优先 → Priority 小者优先 → source id 字典序小者优先。
func betterBuildCandidate(a, b buildCandidate) bool {
	ra, rb := categoryRiskRank(a.File.Category), categoryRiskRank(b.File.Category)
	if ra != rb {
		return ra < rb
	}
	if a.File.Priority != b.File.Priority {
		return a.File.Priority < b.File.Priority
	}
	if a.SourceID != b.SourceID {
		return a.SourceID < b.SourceID
	}
	if a.SourceFile != b.SourceFile {
		return a.SourceFile < b.SourceFile
	}
	return a.LineIdx < b.LineIdx
}

// ---------------------------------------------------------------------------
// MANIFEST
// ---------------------------------------------------------------------------

type manifestFile struct {
	Path     string `json:"path"`
	RawLines int    `json:"raw_lines"`
	Kept     int    `json:"kept"`
}

type manifestSource struct {
	ID          string         `json:"id"`
	URL         string         `json:"url"`
	License     string         `json:"license"`
	Commit      string         `json:"commit"`
	Files       []manifestFile `json:"files"`
	EntriesKept int            `json:"entries_kept"`
	SHA256      string         `json:"sha256"`
}

type manifestExcluded struct {
	ID     string `json:"id"`
	Reason string `json:"reason"`
}

type manifestGuardrails struct {
	DroppedByRule guardCounters `json:"dropped_by_rule"`
}

// manifestEnStoplist 记录领域停用词表的采集统计。未启用时整个对象为 null。
type manifestEnStoplist struct {
	Dir           string `json:"dir"`
	FilesScanned  int    `json:"files_scanned"`
	DistinctWords int    `json:"distinct_words"`
	Dropped       int    `json:"dropped"`
}

// manifestTunedOut 记录一条被调优剔除的规则。word 只存 SHA-256 前缀，
// 因为 MANIFEST 是要提交进仓库的。
type manifestTunedOut struct {
	Word         string `json:"word"`
	WordLen      int    `json:"word_len"`
	FiredSamples int    `json:"fired_samples"`
}

type manifestCategory struct {
	Category  string `json:"category"`
	Count     int    `json:"count"`
	DataLevel int16  `json:"data_level"`
	Priority  int16  `json:"priority"`
	Action    string `json:"action"`
}

type manifestTotals struct {
	Rules      int            `json:"rules"`
	Whitelist  int            `json:"whitelist"`
	ByLanguage map[string]int `json:"by_language"`
}

type manifest struct {
	Profile       string              `json:"profile"`
	GeneratedAt   string              `json:"generated_at"`
	ToolVersion   string              `json:"tool_version"`
	Sources       []manifestSource    `json:"sources"`
	Excluded      []manifestExcluded  `json:"excluded"`
	Guardrails    manifestGuardrails  `json:"guardrails"`
	EnStoplist    *manifestEnStoplist `json:"en_stoplist"`
	TunedOut      []manifestTunedOut  `json:"tuned_out"`
	Categories    []manifestCategory  `json:"categories"`
	Totals        manifestTotals      `json:"totals"`
	// PackageSHA256 是**成品 tarball** 的 SHA-256，不是 rules.jsonl 的。
	PackageSHA256 string `json:"package_sha256"`
	// RulesSHA256 是 rules.jsonl 的 SHA-256，保留 package_sha256 原先承载的信息。
	RulesSHA256 string `json:"rules_sha256"`
	// TarballMembers 是 tarball 内的成员列表，按写入顺序。
	TarballMembers []string `json:"tarball_members"`
}

// ---------------------------------------------------------------------------
// 装配
// ---------------------------------------------------------------------------

// buildAssembly 是一次装配的中间结果。
type buildAssembly struct {
	rules      []BuiltRule
	sources    []manifestSource
	guardrails guardCounters
	rawLines   int
}

// assemble 读全部数据源、跑保留谓词与护栏、做跨源去重。
func assemble(profile, root string) (*buildAssembly, error) {
	specs, err := profileSources(profile)
	if err != nil {
		return nil, err
	}

	out := &buildAssembly{}
	var cands []buildCandidate

	for _, spec := range specs {
		dir := filepath.Join(root, spec.Dir)
		if _, err := os.Stat(dir); err != nil {
			return nil, fmt.Errorf("数据源目录不可读 %s: %w", dir, err)
		}
		ms := manifestSource{
			ID:      spec.ID,
			URL:     spec.URL,
			License: spec.License,
			Commit:  spec.manifestCommit(root),
		}

		for _, f := range spec.Files {
			lines, err := readSourceLines(dir, f)
			if err != nil {
				return nil, err
			}
			mf := manifestFile{Path: f.Path, RawLines: len(lines)}
			out.rawLines += len(lines)

			for idx, line := range lines {
				// 行级结构检查：必须在保留谓词之前，否则计数永远是 0。
				if strings.TrimSpace(line) == "" {
					out.guardrails.Blank++
					continue
				}
				if isCommentLine(line) {
					out.guardrails.Comment++
					continue
				}
				// 保留谓词：按数据源特性做结构性过滤。
				if !f.Keep.keep(line) {
					continue
				}
				// 内容护栏：按规格排在保留谓词之后。
				norm := normalizeWord(line)
				if v := applyGuard(norm); v != guardPass {
					out.guardrails.add(v)
					continue
				}
				mf.Kept++
				cands = append(cands, buildCandidate{
					Norm:       norm,
					Raw:        strings.TrimSpace(line),
					SourceID:   spec.ID,
					SourceFile: f.Path,
					File:       f,
					LineIdx:    idx,
				})
			}
			ms.Files = append(ms.Files, mf)
		}
		out.sources = append(out.sources, ms)
	}

	// 跨源去重：同一个规范化词只留一条，风险等级最高者胜出。
	best := make(map[string]int, len(cands))
	kept := make([]buildCandidate, 0, len(cands))
	for _, c := range cands {
		i, ok := best[c.Norm]
		if !ok {
			best[c.Norm] = len(kept)
			kept = append(kept, c)
			continue
		}
		if betterBuildCandidate(c, kept[i]) {
			kept[i] = c
		}
	}

	// 输出顺序：风险等级 → priority → 分类 → 词，完全确定。
	sort.Slice(kept, func(i, j int) bool {
		ri, rj := categoryRiskRank(kept[i].File.Category), categoryRiskRank(kept[j].File.Category)
		if ri != rj {
			return ri < rj
		}
		if kept[i].File.Priority != kept[j].File.Priority {
			return kept[i].File.Priority < kept[j].File.Priority
		}
		if kept[i].File.Category != kept[j].File.Category {
			return kept[i].File.Category < kept[j].File.Category
		}
		return kept[i].Norm < kept[j].Norm
	})

	out.rules = make([]BuiltRule, 0, len(kept))
	for _, c := range kept {
		out.rules = append(out.rules, BuiltRule{
			CleanedRule: CleanedRule{
				RuleType:   "keyword",
				Category:   c.File.Category,
				Name:       c.Norm,
				Pattern:    c.Norm,
				MatchMode:  "auto",
				Action:     c.File.Action,
				DataLevel:  c.File.DataLevel(),
				Priority:   c.File.Priority,
				Enabled:    true,
				Remark:     fmt.Sprintf("%s %s", c.SourceID, c.SourceFile),
				SourceFile: c.SourceFile,
				Raw:        c.Raw,
			},
			SourceID: c.SourceID,
		})
	}

	// 逐源回填 entries_kept 与 sha256（拼接排序后的保留词）。
	fillSourceStats(out.sources, out.rules)
	return out, nil
}

// fillSourceStats 按最终规则集回填每个数据源的 entries_kept 与 sha256。
//
// 停用词表在调优之后才生效，因此 runBuild 会再调一次，让 MANIFEST 的
// 逐源计数与 rules.jsonl 保持一致。
func fillSourceStats(sources []manifestSource, rules []BuiltRule) {
	bySource := make(map[string][]string, len(sources))
	for _, r := range rules {
		bySource[r.SourceID] = append(bySource[r.SourceID], r.Pattern)
	}
	for i := range sources {
		pats := bySource[sources[i].ID]
		sort.Strings(pats)
		sources[i].EntriesKept = len(pats)
		sources[i].SHA256 = sha256Hex(strings.Join(pats, "\n"))
	}
}

// builtToGuardRules 把 BuiltRule 转成引擎规则，保留真实 action。
func builtToGuardRules(rows []BuiltRule) []guard.Rule {
	out := make([]guard.Rule, 0, len(rows))
	for i, r := range rows {
		out = append(out, guard.Rule{
			ID:        int64(i + 1),
			RuleType:  guard.RuleTypeKeyword,
			Category:  r.Category,
			Name:      r.Name,
			Pattern:   r.Pattern,
			MatchMode: guard.MatchModeAuto,
			Action:    guard.Action(r.Action),
			MaskStyle: guard.MaskStyleReplace,
			DataLevel: r.DataLevel,
			Priority:  r.Priority,
			Enabled:   true,
			Source:    guard.RuleSourceImport,
		})
	}
	return out
}

// ---------------------------------------------------------------------------
// 调优
// ---------------------------------------------------------------------------

// tuneFPR 是一次调优测量的结果。
type tuneFPR struct {
	Samples int
	Hits    int
	Pct     float64
}

// tuneRules 用调优语料反推规则取舍：凡是命中正常样本的规则一律删除，
// 直到调优 FPR 归零或没有规则再命中。
//
// 这里只读调优语料。留出验证集不参与任何决策，否则调优就变成了过拟合。
func tuneRules(rules []BuiltRule, samples []corpusSample) (kept []BuiltRule, removed []manifestTunedOut, before, after tuneFPR, err error) {
	cur := rules
	removed = make([]manifestTunedOut, 0, 64)

	for round := 0; round < tuneMaxRounds; round++ {
		eng := newOfflineEngine(builtToGuardRules(cur), nil, false)
		sv, serr := surveyFPR(eng, samples)
		if serr != nil {
			return nil, nil, before, after, serr
		}
		cur2 := tuneFPR{Samples: sv.total, Hits: sv.hitSamples, Pct: sv.fprPct()}
		if round == 0 {
			before = cur2
		}
		after = cur2
		if sv.hitSamples == 0 {
			break
		}

		// 本轮命中的词 → 触发样本数。
		hit := make(map[string]int, len(sv.wordAggregate))
		for _, w := range sv.wordAggregate {
			if w.HitSamples > 0 {
				hit[w.Word] = w.HitSamples
			}
		}
		if len(hit) == 0 {
			break
		}

		next := make([]BuiltRule, 0, len(cur))
		for _, r := range cur {
			if n, ok := hit[r.Pattern]; ok {
				removed = append(removed, manifestTunedOut{
					Word:         redactWord(r.Pattern),
					WordLen:      utf8.RuneCountInString(r.Pattern),
					FiredSamples: n,
				})
				continue
			}
			next = append(next, r)
		}
		if len(next) == len(cur) {
			break
		}
		cur = next
	}
	return cur, removed, before, after, nil
}

// redactWord 把敏感词替换成 SHA-256 前缀，MANIFEST 因此可以安全提交。
func redactWord(word string) string {
	sum := sha256.Sum256([]byte(word))
	return "sha256:" + hex.EncodeToString(sum[:8])
}

// ---------------------------------------------------------------------------
// 白名单
// ---------------------------------------------------------------------------

// whitelistRule 是 whitelist.jsonl 的一行。
type whitelistRule struct {
	RuleType  string `json:"rule_type"`
	Category  string `json:"category"`
	Name      string `json:"name"`
	Pattern   string `json:"pattern"`
	MatchMode string `json:"match_mode"`
	Action    string `json:"action"`
	DataLevel int16  `json:"data_level"`
	Priority  int16  `json:"priority"`
	Enabled   bool   `json:"enabled"`
	Remark    string `json:"remark"`
}

// collectWhitelist 从调优语料里挖白名单短语。
//
// 口径：对每条命中，取命中位置所在的**最大 CJK 连续片段**；该片段比规则词更长、
// 且 rune 长度落在 [4,20] 时计一次。取频次最高的前 200 条。
//
// 这些短语是「合法长词里恰好包含敏感词」的情形，加进白名单后引擎会整体放行，
// 比删规则更精细——但调优阶段已经删掉了纯误报规则，白名单只兜剩下的长词包裹。
func collectWhitelist(rules []BuiltRule, samples []corpusSample, limit int) ([]whitelistRule, error) {
	eng := newOfflineEngine(builtToGuardRules(rules), nil, false)

	counts := make(map[string]int, 512)
	for _, smp := range samples {
		res, err := eng.evaluate(smp.Text)
		if err != nil {
			return nil, fmt.Errorf("evaluate %s 失败: %w", smp.ID, err)
		}
		seen := make(map[string]struct{}, len(res.Hits))
		for _, h := range res.Hits {
			run := maxCJKRun(smp.Text, h.Offset, h.Length)
			if run == "" {
				continue
			}
			n := utf8.RuneCountInString(run)
			if n <= utf8.RuneCountInString(h.RuleName) || n < 4 || n > 20 {
				continue
			}
			if _, dup := seen[run]; dup {
				continue
			}
			seen[run] = struct{}{}
			counts[run]++
		}
	}

	type phraseCount struct {
		phrase string
		count  int
	}
	rows := make([]phraseCount, 0, len(counts))
	for p, c := range counts {
		rows = append(rows, phraseCount{phrase: p, count: c})
	}
	sort.Slice(rows, func(i, j int) bool {
		if rows[i].count != rows[j].count {
			return rows[i].count > rows[j].count
		}
		return rows[i].phrase < rows[j].phrase
	})
	if len(rows) > limit {
		rows = rows[:limit]
	}

	out := make([]whitelistRule, 0, len(rows))
	for _, r := range rows {
		out = append(out, whitelistRule{
			RuleType:  "whitelist",
			Category:  "whitelist",
			Name:      r.phrase,
			Pattern:   r.phrase,
			MatchMode: "auto",
			Action:    "allow",
			DataLevel: 1,
			Priority:  1,
			Enabled:   true,
			Remark:    fmt.Sprintf("tuning corpus, %d hits", r.count),
		})
	}
	return out, nil
}

// maxCJKRun 返回命中位置所在的最大 CJK 连续片段。
// 命中本身不是纯 CJK、或片段不比命中更长时返回空串。
func maxCJKRun(text string, offset, length int) string {
	start, end := fprSnapSpan(text, offset, length)
	if start >= end {
		return ""
	}
	for _, r := range text[start:end] {
		if !isCJKRune(r) {
			return ""
		}
	}
	lo := start
	for lo > 0 {
		r, size := utf8.DecodeLastRuneInString(text[:lo])
		if !isCJKRune(r) {
			break
		}
		lo -= size
	}
	hi := end
	for hi < len(text) {
		r, size := utf8.DecodeRuneInString(text[hi:])
		if !isCJKRune(r) {
			break
		}
		hi += size
	}
	return text[lo:hi]
}

// ---------------------------------------------------------------------------
// 落盘
// ---------------------------------------------------------------------------

// writeRulesJSONL 落盘最终规则集。
func writeRulesJSONL(path string, rows []BuiltRule) error {
	f, err := os.Create(path)
	if err != nil {
		return fmt.Errorf("创建 %s 失败: %w", filepath.Base(path), err)
	}
	w := bufio.NewWriterSize(f, 1<<20)
	enc := json.NewEncoder(w)
	enc.SetEscapeHTML(false)
	for _, r := range rows {
		if err := enc.Encode(r); err != nil {
			f.Close()
			return fmt.Errorf("写 %s 失败: %w", filepath.Base(path), err)
		}
	}
	if err := w.Flush(); err != nil {
		f.Close()
		return fmt.Errorf("刷盘 %s 失败: %w", filepath.Base(path), err)
	}
	return f.Close()
}

// writeWhitelist 落盘白名单的纯文本与 JSONL 两种形态。
func writeWhitelist(txtPath, jsonlPath string, rows []whitelistRule) error {
	var b strings.Builder
	b.WriteString("# GateX lexicon whitelist — 每行一个短语，# 开头为注释\n")
	b.WriteString("# 由 lexicon-tool build 从调优语料生成，勿手工编辑\n")
	for _, r := range rows {
		b.WriteString(r.Pattern)
		b.WriteString("\n")
	}
	if err := os.WriteFile(txtPath, []byte(b.String()), 0o644); err != nil {
		return fmt.Errorf("写 %s 失败: %w", filepath.Base(txtPath), err)
	}

	f, err := os.Create(jsonlPath)
	if err != nil {
		return fmt.Errorf("创建 %s 失败: %w", filepath.Base(jsonlPath), err)
	}
	w := bufio.NewWriterSize(f, 1<<16)
	enc := json.NewEncoder(w)
	enc.SetEscapeHTML(false)
	for _, r := range rows {
		if err := enc.Encode(r); err != nil {
			f.Close()
			return fmt.Errorf("写 %s 失败: %w", filepath.Base(jsonlPath), err)
		}
	}
	if err := w.Flush(); err != nil {
		f.Close()
		return fmt.Errorf("刷盘 %s 失败: %w", filepath.Base(jsonlPath), err)
	}
	return f.Close()
}

// renderLicenses 生成 THIRD_PARTY_LICENSES.md。
func renderLicenses(profile, root string, sources []manifestSource) string {
	var b strings.Builder
	b.WriteString("# Third-Party Licenses — GateX lexicon package `" + profile + "`\n\n")
	b.WriteString("本词库包由以下上游数据源装配而成。每个数据源的许可证原文见其仓库根目录。\n\n")

	for _, s := range sources {
		spec := sourceByID(s.ID)
		b.WriteString("## " + s.ID + "\n\n")
		fmt.Fprintf(&b, "- Name: `%s`\n", s.ID)
		fmt.Fprintf(&b, "- URL: %s\n", s.URL)
		fmt.Fprintf(&b, "- SPDX license: `%s`\n", s.License)
		fmt.Fprintf(&b, "- Commit: `%s`\n", s.Commit)
		fmt.Fprintf(&b, "- Entries contributed: %d\n", s.EntriesKept)
		b.WriteString("- License header (verbatim, first 2 lines):\n\n")
		// 内嵌自建清单没有上游仓库，也就没有 LICENSE 文件可引用。
		if spec.LicenseFile == "" {
			b.WriteString("```\n(no upstream license file — internal curated list)\n```\n\n")
			continue
		}
		head := licenseHead(filepath.Join(root, spec.Dir, spec.LicenseFile), 2)
		if len(head) == 0 {
			b.WriteString("```\n(license file not readable)\n```\n\n")
			continue
		}
		b.WriteString("```\n")
		for _, line := range head {
			b.WriteString(line)
			b.WriteString("\n")
		}
		b.WriteString("```\n\n")
	}
	return b.String()
}

// sourceByID 按 id 取数据源定义。
func sourceByID(id string) sourceSpec {
	for _, s := range sourceRegistry {
		if s.ID == id {
			return s
		}
	}
	return sourceSpec{ID: id}
}

// writeTarball 把产物打成 tar.gz（stdlib archive/tar + compress/gzip）。
//
// 输出必须**逐字节可复现**：同样的输入两次构建得到同一个 SHA-256。因此
// 成员顺序由调用方固定，tar 头的 ModTime/Uid/Gid/Uname/Gname/Mode 全部写死，
// gzip 头的 ModTime 归零、OS 固定 255（未知）。
func writeTarball(path, dir string, members []string) error {
	f, err := os.Create(path)
	if err != nil {
		return fmt.Errorf("创建 %s 失败: %w", filepath.Base(path), err)
	}
	gz := gzip.NewWriter(f)
	gz.Header.ModTime = time.Time{}
	gz.Header.OS = 255
	tw := tar.NewWriter(gz)

	for _, name := range members {
		full := filepath.Join(dir, name)
		data, err := os.ReadFile(full)
		if err != nil {
			tw.Close()
			gz.Close()
			f.Close()
			return fmt.Errorf("读取 %s 失败: %w", name, err)
		}
		hdr := &tar.Header{
			Name:     name,
			Mode:     0o644,
			Uid:      0,
			Gid:      0,
			Uname:    "",
			Gname:    "",
			Size:     int64(len(data)),
			ModTime:  time.Unix(0, 0),
			Typeflag: tar.TypeReg,
			Format:   tar.FormatPAX,
		}
		if err := tw.WriteHeader(hdr); err != nil {
			tw.Close()
			gz.Close()
			f.Close()
			return fmt.Errorf("写 tar 头 %s 失败: %w", name, err)
		}
		if _, err := tw.Write(data); err != nil {
			tw.Close()
			gz.Close()
			f.Close()
			return fmt.Errorf("写 tar 内容 %s 失败: %w", name, err)
		}
	}
	if err := tw.Close(); err != nil {
		gz.Close()
		f.Close()
		return fmt.Errorf("关闭 tar 失败: %w", err)
	}
	if err := gz.Close(); err != nil {
		f.Close()
		return fmt.Errorf("关闭 gzip 失败: %w", err)
	}
	return f.Close()
}

// sha256Hex 返回 s 的 SHA-256 十六进制摘要。
func sha256Hex(s string) string {
	sum := sha256.Sum256([]byte(s))
	return hex.EncodeToString(sum[:])
}

// sha256File 返回文件内容的 SHA-256 十六进制摘要。
func sha256File(path string) (string, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return "", err
	}
	return sha256Hex(string(data)), nil
}

// languageOf 把 pattern 归到 zh / en / other 三档。
func languageOf(pattern string) string {
	hasCJK, ascii := false, true
	for _, r := range pattern {
		if isCJKRune(r) {
			hasCJK = true
		}
		if r > 0x7F {
			ascii = false
		}
	}
	switch {
	case hasCJK:
		return "zh"
	case ascii:
		return "en"
	default:
		return "other"
	}
}

// categoryBreakdown 按分类汇总最终词数，顺序固定（RiskRank → Priority → 名称）。
func categoryBreakdown(rules []BuiltRule) []manifestCategory {
	type agg struct {
		row   manifestCategory
		rank  int
		count int
	}
	m := make(map[string]*agg, 8)
	for _, r := range rules {
		a, ok := m[r.Category]
		if !ok {
			a = &agg{
				row: manifestCategory{
					Category:  r.Category,
					DataLevel: r.DataLevel,
					Priority:  r.Priority,
					Action:    r.Action,
				},
				rank: categoryRiskRank(r.Category),
			}
			m[r.Category] = a
		}
		a.count++
	}
	rows := make([]*agg, 0, len(m))
	for _, a := range m {
		rows = append(rows, a)
	}
	sort.Slice(rows, func(i, j int) bool {
		if rows[i].rank != rows[j].rank {
			return rows[i].rank < rows[j].rank
		}
		if rows[i].row.Priority != rows[j].row.Priority {
			return rows[i].row.Priority < rows[j].row.Priority
		}
		return rows[i].row.Category < rows[j].row.Category
	})
	out := make([]manifestCategory, 0, len(rows))
	for _, a := range rows {
		row := a.row
		row.Count = a.count
		out = append(out, row)
	}
	return out
}

// ---------------------------------------------------------------------------
// 入口
// ---------------------------------------------------------------------------

func runBuild(opt *options) error {
	profile := opt.profile
	if profile == "" {
		profile = "standard"
	}

	outDir := filepath.Join(opt.out, profile)
	if err := os.MkdirAll(outDir, 0o755); err != nil {
		return fmt.Errorf("创建输出目录失败: %w", err)
	}

	stop, err := newEnStoplist(opt.enStoplist)
	if err != nil {
		return err
	}

	asm, err := assemble(profile, opt.sources)
	if err != nil {
		return err
	}
	fmt.Printf("build: profile=%s sources=%d raw_lines=%d rules=%d\n",
		profile, len(asm.sources), asm.rawLines, len(asm.rules))

	samples, err := loadCorpus(opt.tune)
	if err != nil {
		return fmt.Errorf("读取调优语料失败: %w", err)
	}

	// 白名单从**调优前**的规则集挖：调优会把误报规则整条删掉，
	// 删完就没有命中可供提取包裹短语了。
	wl, err := collectWhitelist(asm.rules, samples, whitelistTopN)
	if err != nil {
		return err
	}

	rules := asm.rules
	tunedOut := make([]manifestTunedOut, 0)
	var before, after tuneFPR
	if opt.noTune {
		fmt.Printf("build: tuning skipped (-no-tune), baseline rules=%d\n", len(rules))
	} else {
		rules, tunedOut, before, after, err = tuneRules(asm.rules, samples)
		if err != nil {
			return err
		}
		fmt.Printf("build: tuning fpr %.2f%% (%d/%d) → %.2f%% (%d/%d), removed=%d, rules=%d\n",
			before.Pct, before.Hits, before.Samples, after.Pct, after.Hits, after.Samples,
			len(tunedOut), len(rules))
	}

	// 领域停用词表：排在调优之后，只删 content_abuse_en 规则。
	// 放在这里而不是装配阶段，是为了让 MANIFEST 的 dropped 与 rules.jsonl
	// 的实际减少量严格对得上。
	if stop != nil {
		before := len(rules)
		rules = applyEnStoplist(rules, stop)
		fillSourceStats(asm.sources, rules)
		fmt.Printf("build: en_stoplist dir=%s files=%d words=%d dropped=%d rules %d→%d\n",
			stop.Dir, stop.FilesScanned, stop.DistinctWords, stop.Dropped, before, len(rules))
	}

	// 1. rules.jsonl
	rulesPath := filepath.Join(outDir, "rules.jsonl")
	if err := writeRulesJSONL(rulesPath, rules); err != nil {
		return err
	}

	// 2. whitelist.txt / whitelist.jsonl
	wlTxt := filepath.Join(outDir, "whitelist.txt")
	wlJSONL := filepath.Join(outDir, "whitelist.jsonl")
	if err := writeWhitelist(wlTxt, wlJSONL, wl); err != nil {
		return err
	}
	if opt.whitelistOut != "" && filepath.Clean(opt.whitelistOut) != filepath.Clean(wlTxt) {
		if err := os.MkdirAll(filepath.Dir(opt.whitelistOut), 0o755); err != nil {
			return fmt.Errorf("创建 whitelist 输出目录失败: %w", err)
		}
		data, err := os.ReadFile(wlTxt)
		if err != nil {
			return fmt.Errorf("读取 %s 失败: %w", wlTxt, err)
		}
		if err := os.WriteFile(opt.whitelistOut, data, 0o644); err != nil {
			return fmt.Errorf("写 %s 失败: %w", opt.whitelistOut, err)
		}
	}

	// 3. THIRD_PARTY_LICENSES.md
	licPath := filepath.Join(outDir, "THIRD_PARTY_LICENSES.md")
	if err := os.WriteFile(licPath, []byte(renderLicenses(profile, opt.sources, asm.sources)), 0o644); err != nil {
		return fmt.Errorf("写 THIRD_PARTY_LICENSES.md 失败: %w", err)
	}

	// 4. tar.gz —— 只装 4 个文件，MANIFEST 不进包（否则 package_sha256 自指）。
	tarPath := filepath.Join(opt.out, fmt.Sprintf("gatex-lexicon-%s-v1.tar.gz", profile))
	members := []string{"rules.jsonl", "whitelist.txt", "whitelist.jsonl", "THIRD_PARTY_LICENSES.md"}
	if err := writeTarball(tarPath, outDir, members); err != nil {
		return err
	}

	// 5. MANIFEST.json —— 必须在打包之后写，package_sha256 取成品 tarball 的摘要。
	pkgSHA, err := sha256File(tarPath)
	if err != nil {
		return fmt.Errorf("计算 tarball 摘要失败: %w", err)
	}
	rulesSHA, err := sha256File(rulesPath)
	if err != nil {
		return fmt.Errorf("计算 rules.jsonl 摘要失败: %w", err)
	}
	byLang := map[string]int{"zh": 0, "en": 0, "other": 0}
	for _, r := range rules {
		byLang[languageOf(r.Pattern)]++
	}
	var enStop *manifestEnStoplist
	if stop != nil {
		enStop = &manifestEnStoplist{
			Dir:           stop.Dir,
			FilesScanned:  stop.FilesScanned,
			DistinctWords: stop.DistinctWords,
			Dropped:       stop.Dropped,
		}
	}
	man := manifest{
		Profile:     profile,
		GeneratedAt: time.Now().Format(time.RFC3339),
		ToolVersion: buildToolVersion,
		Sources:     asm.sources,
		Excluded:    excludedSources,
		Guardrails:  manifestGuardrails{DroppedByRule: asm.guardrails},
		EnStoplist:  enStop,
		TunedOut:    tunedOut,
		Categories:  categoryBreakdown(rules),
		Totals: manifestTotals{
			Rules:      len(rules),
			Whitelist:  len(wl),
			ByLanguage: byLang,
		},
		PackageSHA256:  pkgSHA,
		RulesSHA256:    rulesSHA,
		TarballMembers: members,
	}
	manPath := filepath.Join(outDir, "MANIFEST.json")
	if err := writeJSON(manPath, man); err != nil {
		return err
	}

	fmt.Printf("build: whitelist=%d package_sha256=%s rules_sha256=%s\n", len(wl), pkgSHA[:16], rulesSHA[:16])
	fmt.Printf("build: 产物 %s\n", outDir)
	fmt.Printf("build: 打包 %s\n", tarPath)
	return nil
}
