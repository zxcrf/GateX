package main

// clean 子命令：把 Sensitive-lexicon 清洗成可直接导入的 JSONL。
//
// 准入规则按固定顺序执行，每条规则只统计「被它拦下」的行，所以各规则计数
// 之和 + 保留数 = 原始行数，可以直接对账。
//
// 产物：<work>/cleaned.jsonl（导入用）+ <work>/clean.json + <work>/clean.md。

import (
	"bufio"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"unicode/utf8"
)

// dropRule 是一条准入规则及其拦下的行数。
type dropRule struct {
	ID    int    `json:"id"`
	Name  string `json:"name"`
	Desc  string `json:"desc"`
	Count int    `json:"count"`
}

// candidate 是一条通过全部准入规则、等待跨文件去重的候选词。
type candidate struct {
	Norm    string
	Raw     string
	Rel     string
	LineIdx int
	Spec    categorySpec
}

// categoryStat 是某个分类的最终词数。
type categoryStat struct {
	Category  string `json:"category"`
	DataLevel int16  `json:"data_level"`
	Priority  int16  `json:"priority"`
	Count     int    `json:"count"`
}

// sourceStat 是某个源文件对最终结果的贡献。
type sourceStat struct {
	Rel   string `json:"rel"`
	Count int    `json:"count"`
}

type cleanReport struct {
	Src        string         `json:"src"`
	Commit     string         `json:"commit"`
	TotalLines int            `json:"total_lines"`
	Drops      []dropRule     `json:"drops"`
	Kept       int            `json:"kept"`
	Categories []categoryStat `json:"categories"`
	Sources    []sourceStat   `json:"sources"`
	LengthDist []lengthBucket `json:"length_dist"`
}

func runClean(opt *options) error {
	files, err := readLexicon(opt.src)
	if err != nil {
		return err
	}
	if len(files) == 0 {
		return fmt.Errorf("在 %s 下没找到任何 .txt", opt.src)
	}

	commit := lexiconCommit(opt.src)
	short := shortCommit(commit)

	drops := []dropRule{
		{1, "blank_line", "空行（TrimSpace 后为空）", 0},
		{2, "comment_line", "注释行（首个非空白字符是 # 或整行以 // 开头）", 0},
		{3, "empty_after_trim", "TrimSpace 后为空", 0},
		{4, "empty_after_normalize", "guard.Normalize 后为空（整行都是零宽字符）", 0},
		{5, "pure_digit", "纯数字词", 0},
		{6, "single_rune", "rune 长度恰好为 1", 0},
		{7, "regex_meta", "含通配符/正则元字符 * ? [ ] { } | ^ $ \\", 0},
		{8, "short_ascii_le2", "纯 ASCII 且 rune 长度 ≤ 2", 0},
		{9, "too_long_gt500", "rune 长度 > 500（后端 pattern 上限）", 0},
	}

	var (
		totalLines int
		cands      []candidate
	)

	for _, f := range files {
		spec := categoryOf(f.Rel)
		for idx, line := range f.Lines {
			totalLines++

			// 规则 1：空行。
			if strings.TrimSpace(line) == "" {
				drops[0].Count++
				continue
			}
			// 规则 2：注释行。
			if isCommentLine(line) {
				drops[1].Count++
				continue
			}
			// 规则 3：TrimSpace 后为空。
			raw := strings.TrimSpace(line)
			if raw == "" {
				drops[2].Count++
				continue
			}
			// 规则 4：规范化后为空。
			norm := normalizeWord(raw)
			if norm == "" {
				drops[3].Count++
				continue
			}
			// 规则 5：纯数字。
			if isPureDigit(norm) {
				drops[4].Count++
				continue
			}
			n := utf8.RuneCountInString(norm)
			// 规则 6：单字。
			if n == 1 {
				drops[5].Count++
				continue
			}
			// 规则 7：通配符 / 正则元字符。注意不含 . - _ / : @ ( )，
			// 非法网址.txt 里的域名必须活下来。
			if containsAnyRune(norm, allMetaChars) {
				drops[6].Count++
				continue
			}
			// 规则 8：极短纯 ASCII。
			if isPureASCII(norm) && n <= 2 {
				drops[7].Count++
				continue
			}
			// 规则 9：超长。
			if n > patternRuneLimit {
				drops[8].Count++
				continue
			}

			cands = append(cands, candidate{Norm: norm, Raw: raw, Rel: f.Rel, LineIdx: idx, Spec: spec})
		}
	}

	// 跨文件去重：同一个规范化词只留一条，风险等级最高者胜出。
	// 平手时按 Priority 升序，再按源文件路径字典序，最后按行号——完全确定。
	best := make(map[string]int, len(cands))
	kept := make([]candidate, 0, len(cands))
	for _, c := range cands {
		i, ok := best[c.Norm]
		if !ok {
			best[c.Norm] = len(kept)
			kept = append(kept, c)
			continue
		}
		if betterCandidate(c, kept[i]) {
			kept[i] = c
		}
	}

	// 输出顺序：源文件路径 → 行号，便于人工回溯。
	sort.Slice(kept, func(i, j int) bool {
		if kept[i].Rel != kept[j].Rel {
			return kept[i].Rel < kept[j].Rel
		}
		return kept[i].LineIdx < kept[j].LineIdx
	})

	if err := writeCleanedJSONL(cleanedPath(opt.work), kept, short); err != nil {
		return err
	}

	rep := cleanReport{
		Src:        opt.src,
		Commit:     commit,
		TotalLines: totalLines,
		Drops:      drops,
		Kept:       len(kept),
	}
	rep.Categories = categoryCounts(kept)
	rep.Sources = sourceCounts(kept)
	keptSet := make(map[string]struct{}, len(kept))
	for _, c := range kept {
		keptSet[c.Norm] = struct{}{}
	}
	rep.LengthDist = lengthDistribution(keptSet)

	if err := writeJSON(filepath.Join(opt.work, "clean.json"), rep); err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(opt.work, "clean.md"), []byte(renderCleanMD(rep)), 0o644); err != nil {
		return fmt.Errorf("写 clean.md 失败: %w", err)
	}

	fmt.Printf("clean: %d 行 → 保留 %d 词 → %s\n", totalLines, len(kept), cleanedPath(opt.work))
	return nil
}

// betterCandidate 报告 a 是否应该顶替 b 成为该规范化词的唯一代表。
// 顺序：RiskRank 小者优先 → Priority 小者优先 → 源文件路径字典序小者优先。
func betterCandidate(a, b candidate) bool {
	if a.Spec.RiskRank != b.Spec.RiskRank {
		return a.Spec.RiskRank < b.Spec.RiskRank
	}
	if a.Spec.Priority != b.Spec.Priority {
		return a.Spec.Priority < b.Spec.Priority
	}
	if a.Rel != b.Rel {
		return a.Rel < b.Rel
	}
	return a.LineIdx < b.LineIdx
}

// writeCleanedJSONL 落盘导入用的 JSON Lines，字段顺序与 CleanedRule 声明一致。
func writeCleanedJSONL(path string, kept []candidate, short string) error {
	f, err := os.Create(path)
	if err != nil {
		return fmt.Errorf("创建 %s 失败: %w", filepath.Base(path), err)
	}

	w := bufio.NewWriterSize(f, 1<<20)
	enc := json.NewEncoder(w)
	enc.SetEscapeHTML(false)

	for _, c := range kept {
		row := CleanedRule{
			RuleType:   "keyword",
			Category:   c.Spec.Category,
			Name:       c.Norm,
			Pattern:    c.Norm,
			MatchMode:  "auto",
			Action:     "shadow",
			DataLevel:  c.Spec.DataLevel,
			Priority:   c.Spec.Priority,
			Enabled:    true,
			Remark:     fmt.Sprintf("Sensitive-lexicon %s %s", short, c.Rel),
			SourceFile: c.Rel,
			Raw:        c.Raw,
		}
		if err := enc.Encode(row); err != nil {
			f.Close()
			return fmt.Errorf("写 %s 失败: %w", filepath.Base(path), err)
		}
	}
	if err := w.Flush(); err != nil {
		f.Close()
		return fmt.Errorf("刷盘 %s 失败: %w", filepath.Base(path), err)
	}
	if err := f.Close(); err != nil {
		return fmt.Errorf("关闭 %s 失败: %w", filepath.Base(path), err)
	}
	return nil
}

// categoryCounts 按分类汇总最终词数，顺序固定（RiskRank → Priority → 名称）。
func categoryCounts(kept []candidate) []categoryStat {
	type agg struct {
		spec  categorySpec
		count int
	}
	m := make(map[string]*agg, 8)
	for _, c := range kept {
		a, ok := m[c.Spec.Category]
		if !ok {
			a = &agg{spec: c.Spec}
			m[c.Spec.Category] = a
		}
		a.count++
	}
	rows := make([]*agg, 0, len(m))
	for _, a := range m {
		rows = append(rows, a)
	}
	sort.Slice(rows, func(i, j int) bool {
		if rows[i].spec.RiskRank != rows[j].spec.RiskRank {
			return rows[i].spec.RiskRank < rows[j].spec.RiskRank
		}
		if rows[i].spec.Priority != rows[j].spec.Priority {
			return rows[i].spec.Priority < rows[j].spec.Priority
		}
		return rows[i].spec.Category < rows[j].spec.Category
	})
	out := make([]categoryStat, 0, len(rows))
	for _, a := range rows {
		out = append(out, categoryStat{
			Category:  a.spec.Category,
			DataLevel: a.spec.DataLevel,
			Priority:  a.spec.Priority,
			Count:     a.count,
		})
	}
	return out
}

// sourceCounts 按源文件汇总最终贡献，按词数降序、路径升序。
func sourceCounts(kept []candidate) []sourceStat {
	m := make(map[string]int, 32)
	for _, c := range kept {
		m[c.Rel]++
	}
	out := make([]sourceStat, 0, len(m))
	for rel, n := range m {
		out = append(out, sourceStat{Rel: rel, Count: n})
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Count != out[j].Count {
			return out[i].Count > out[j].Count
		}
		return out[i].Rel < out[j].Rel
	})
	return out
}

func renderCleanMD(rep cleanReport) string {
	var b strings.Builder

	b.WriteString("# Sensitive-lexicon 清洗报告\n\n")
	fmt.Fprintf(&b, "- 词库路径：`%s`\n", rep.Src)
	fmt.Fprintf(&b, "- commit：`%s`\n", rep.Commit)
	fmt.Fprintf(&b, "- 原始行数：**%d**\n", rep.TotalLines)
	fmt.Fprintf(&b, "- 最终保留：**%d** 词\n\n", rep.Kept)

	b.WriteString("## 1. 准入规则丢弃统计\n\n")
	b.WriteString("| # | 规则 | 说明 | 丢弃行数 |\n|---:|---|---|---:|\n")
	dropped := 0
	for _, d := range rep.Drops {
		fmt.Fprintf(&b, "| %d | `%s` | %s | %d |\n", d.ID, d.Name, d.Desc, d.Count)
		dropped += d.Count
	}
	fmt.Fprintf(&b, "| | **合计丢弃** | | **%d** |\n", dropped)
	fmt.Fprintf(&b, "| | **保留** | | **%d** |\n\n", rep.Kept)
	fmt.Fprintf(&b, "> 对账：%d 丢弃 + %d 保留 = %d 原始行。\n\n", dropped, rep.Kept, rep.TotalLines)

	b.WriteString("## 2. 分类最终词数\n\n")
	b.WriteString("| category | data_level | priority | 词数 |\n|---|---:|---:|---:|\n")
	for _, c := range rep.Categories {
		fmt.Fprintf(&b, "| `%s` | %d | %d | %d |\n", c.Category, c.DataLevel, c.Priority, c.Count)
	}
	b.WriteString("\n")

	b.WriteString("## 3. 源文件贡献\n\n")
	b.WriteString("| 源文件 | 贡献词数 |\n|---|---:|\n")
	for _, s := range rep.Sources {
		fmt.Fprintf(&b, "| `%s` | %d |\n", s.Rel, s.Count)
	}
	b.WriteString("\n")

	b.WriteString("## 4. 保留集长度分布\n\n")
	b.WriteString("| 长度 | 词数 | 占比 |\n|---|---:|---:|\n")
	for _, lb := range rep.LengthDist {
		fmt.Fprintf(&b, "| %s | %d | %.2f%% |\n", lb.Label, lb.Count, lb.Pct)
	}
	b.WriteString("\n")

	b.WriteString("## 5. 产物\n\n")
	b.WriteString("- `cleaned.jsonl` — 导入用，一行一条 `CleanedRule`\n")
	b.WriteString("- `clean.json` — 本报告的机器可读版本\n")
	b.WriteString("- `clean.md` — 本文件\n")

	return b.String()
}
