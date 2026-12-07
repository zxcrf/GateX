package main

// fpr 子命令：用 800 条正常语料摸底真实词表的误报率（False Positive Rate）。
//
// 判定口径：一条样本只要 len(res.Hits) > 0 就算误报。不能用 res.FinalAction，
// 因为离线策略把 SensitiveLevelThreshold 顶到 7、SensitiveDefaultAction 设为
// allow，关键词命中时 final_action 仍然是 allow。
//
// 产物：<work>/fpr.json、<work>/fpr.md、<work>/fpr-top50.md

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
)

// fprBucketOrder 是语料的 7 个桶的固定展示顺序。
var fprBucketOrder = []string{
	"code_go", "code_ts", "code_python", "sql_log", "tech_doc", "office_qa", "cs_dialogue",
}

// fprTopN 是「Top 误命中词」的条数。
const fprTopN = 50

// ---------------------------------------------------------------------------
// 语料
// ---------------------------------------------------------------------------

type corpusSample struct {
	ID     string `json:"id"`
	Bucket string `json:"bucket"`
	Text   string `json:"text"`
}

func loadCorpus(path string) ([]corpusSample, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, fmt.Errorf("打开语料失败: %w", err)
	}
	defer f.Close()

	var out []corpusSample
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 0, 64*1024), 8*1024*1024)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" {
			continue
		}
		var s corpusSample
		if err := json.Unmarshal([]byte(line), &s); err != nil {
			return nil, fmt.Errorf("解析语料失败: %w", err)
		}
		out = append(out, s)
	}
	if err := sc.Err(); err != nil {
		return nil, err
	}
	if len(out) == 0 {
		return nil, fmt.Errorf("语料为空: %s", path)
	}
	return out, nil
}

// ---------------------------------------------------------------------------
// 报告结构
// ---------------------------------------------------------------------------

type fprBucketStat struct {
	Bucket     string  `json:"bucket"`
	Samples    int     `json:"samples"`
	HitSamples int     `json:"hit_samples"`
	FPRPct     float64 `json:"fpr_pct"`
}

type fprCategoryStat struct {
	Category   string `json:"category"`
	HitSamples int    `json:"hit_samples"`
	HitCount   int    `json:"hit_count"`
}

type fprWordStat struct {
	Rank            int      `json:"rank"`
	Word            string   `json:"word"`
	Category        string   `json:"category"`
	DataLevel       int16    `json:"data_level"`
	Priority        int16    `json:"priority"`
	HitSamples      int      `json:"hit_samples"`
	Occurrences     int      `json:"occurrences"`
	Suggestion      string   `json:"suggestion"`
	WhitelistPhrase string   `json:"whitelist_phrase,omitempty"`
	Contexts        []string `json:"contexts"`
}

type fprWhitelistRun struct {
	File             string  `json:"file"`
	WhitelistRules   int     `json:"whitelist_rules"`
	HitSamplesBefore int     `json:"hit_samples_before"`
	HitSamplesAfter  int     `json:"hit_samples_after"`
	FPRBeforePct     float64 `json:"fpr_before_pct"`
	FPRAfterPct      float64 `json:"fpr_after_pct"`
	Rescued          int     `json:"rescued_samples"`
}

// fprSampleStat 是一条样本的命中明细。hit_words 已去重并按字典序排列，
// 保证同一份语料两次运行产出完全一致，便于离线贪心分析复现。
type fprSampleStat struct {
	ID       string   `json:"id"`
	Bucket   string   `json:"bucket"`
	HitCount int      `json:"hit_count"`
	HitWords []string `json:"hit_words"`
}

// fprWordAggregate 是全量误命中词的聚合（不只 Top 50），供离线贪心分析使用。
type fprWordAggregate struct {
	Word        string `json:"word"`
	Category    string `json:"category"`
	DataLevel   int16  `json:"data_level"`
	Priority    int16  `json:"priority"`
	HitSamples  int    `json:"hit_samples"`
	Occurrences int    `json:"occurrences"`
}

type fprReport struct {
	GeneratedAt      string             `json:"generated_at"`
	WorkDir          string             `json:"work_dir"`
	CorpusFile       string             `json:"corpus_file"`
	WithBuiltins     bool               `json:"with_builtins"`
	LoadedRules      int                `json:"loaded_rules"`
	ACNodes          int                `json:"ac_nodes"`
	CompileBuildMS   int64              `json:"compile_build_ms"`
	TotalSamples     int                `json:"total_samples"`
	HitSamples       int                `json:"hit_samples"`
	FPRPct           float64            `json:"fpr_pct"`
	Buckets          []fprBucketStat    `json:"buckets"`
	Categories       []fprCategoryStat  `json:"categories"`
	Top50            []fprWordStat      `json:"top50"`
	Samples          []fprSampleStat    `json:"samples"`
	WordAggregate    []fprWordAggregate `json:"word_aggregate"`
	Whitelist        *fprWhitelistRun   `json:"whitelist,omitempty"`
	WhitelistCommand string             `json:"whitelist_command"`
}

// ---------------------------------------------------------------------------
// 聚合
// ---------------------------------------------------------------------------

type fprWordAcc struct {
	word        string
	category    string
	dataLevel   int16
	priority    int16
	samples     map[string]struct{}
	occurrences int
	contexts    []string
	phrases     map[string]int
	// asciiCtx 统计「上下文以 ASCII 为主」的命中次数，用来判断一个纯 ASCII 词
	// 是不是只在代码/英文散文里误命中。
	asciiCtx int
}

type fprSurvey struct {
	total         int
	hitSamples    int
	buckets       []fprBucketStat
	categories    []fprCategoryStat
	words         []fprWordStat
	samples       []fprSampleStat
	wordAggregate []fprWordAggregate
}

func (s *fprSurvey) fprPct() float64 {
	if s.total == 0 {
		return 0
	}
	return float64(s.hitSamples) * 100 / float64(s.total)
}

func surveyFPR(eng *offlineEngine, samples []corpusSample) (*fprSurvey, error) {
	out := &fprSurvey{total: len(samples)}

	buckets := make(map[string]*fprBucketStat, len(fprBucketOrder))
	cats := make(map[string]*fprCategoryStat)
	words := make(map[string]*fprWordAcc)

	for _, smp := range samples {
		res, err := eng.evaluate(smp.Text)
		if err != nil {
			return nil, fmt.Errorf("evaluate %s 失败: %w", smp.ID, err)
		}

		b := buckets[smp.Bucket]
		if b == nil {
			b = &fprBucketStat{Bucket: smp.Bucket}
			buckets[smp.Bucket] = b
		}
		b.Samples++

		// 逐样本明细：hit_words 去重后按字典序，保证可复现。
		hitWords := make([]string, 0, len(res.Hits))
		seenWord := make(map[string]struct{}, len(res.Hits))
		for _, h := range res.Hits {
			word := fprHitWord(h.RuleName)
			if _, ok := seenWord[word]; ok {
				continue
			}
			seenWord[word] = struct{}{}
			hitWords = append(hitWords, word)
		}
		sort.Strings(hitWords)
		out.samples = append(out.samples, fprSampleStat{
			ID:       smp.ID,
			Bucket:   smp.Bucket,
			HitCount: len(res.Hits),
			HitWords: hitWords,
		})

		if len(res.Hits) == 0 {
			continue
		}
		out.hitSamples++
		b.HitSamples++

		seenCat := make(map[string]struct{}, len(res.Hits))
		for _, h := range res.Hits {
			c := cats[h.Category]
			if c == nil {
				c = &fprCategoryStat{Category: h.Category}
				cats[h.Category] = c
			}
			c.HitCount++
			seenCat[h.Category] = struct{}{}

			word := fprHitWord(h.RuleName)
			w := words[word]
			if w == nil {
				w = &fprWordAcc{
					word:      word,
					category:  h.Category,
					dataLevel: h.DataLevel,
					priority:  h.Priority,
					samples:   make(map[string]struct{}),
					phrases:   make(map[string]int),
				}
				words[word] = w
			}
			w.samples[smp.ID] = struct{}{}
			w.occurrences++
			ctx := fprContextAround(smp.Text, h.Offset, h.Length)
			if fprIsASCIIDominant(ctx) {
				w.asciiCtx++
			}
			if len(w.contexts) < 3 && !fprHasString(w.contexts, ctx) {
				w.contexts = append(w.contexts, ctx)
			}
			if ph := fprCJKRun(smp.Text, h.Offset, h.Length); ph != "" {
				w.phrases[ph]++
			}
		}
		for cat := range seenCat {
			cats[cat].HitSamples++
		}
	}

	// 分桶：按固定顺序，未登记的桶排在后面按名字排。
	out.buckets = make([]fprBucketStat, 0, len(buckets))
	for _, b := range buckets {
		if b.Samples > 0 {
			b.FPRPct = float64(b.HitSamples) * 100 / float64(b.Samples)
		}
		out.buckets = append(out.buckets, *b)
	}
	sort.Slice(out.buckets, func(i, j int) bool {
		ri, rj := fprBucketRank(out.buckets[i].Bucket), fprBucketRank(out.buckets[j].Bucket)
		if ri != rj {
			return ri < rj
		}
		return out.buckets[i].Bucket < out.buckets[j].Bucket
	})

	// 分类：按命中次数降序。
	out.categories = make([]fprCategoryStat, 0, len(cats))
	for _, c := range cats {
		out.categories = append(out.categories, *c)
	}
	sort.Slice(out.categories, func(i, j int) bool {
		if out.categories[i].HitCount != out.categories[j].HitCount {
			return out.categories[i].HitCount > out.categories[j].HitCount
		}
		return out.categories[i].Category < out.categories[j].Category
	})

	// 词：按命中样本数降序，其次出现次数降序，最后字典序。
	accs := make([]*fprWordAcc, 0, len(words))
	for _, w := range words {
		accs = append(accs, w)
	}
	sort.Slice(accs, func(i, j int) bool {
		si, sj := len(accs[i].samples), len(accs[j].samples)
		if si != sj {
			return si > sj
		}
		if accs[i].occurrences != accs[j].occurrences {
			return accs[i].occurrences > accs[j].occurrences
		}
		return accs[i].word < accs[j].word
	})

	out.words = make([]fprWordStat, 0, len(accs))
	for i, w := range accs {
		suggestion, phrase := fprSuggest(w)
		out.words = append(out.words, fprWordStat{
			Rank:            i + 1,
			Word:            w.word,
			Category:        w.category,
			DataLevel:       w.dataLevel,
			Priority:        w.priority,
			HitSamples:      len(w.samples),
			Occurrences:     w.occurrences,
			Suggestion:      suggestion,
			WhitelistPhrase: phrase,
			Contexts:        w.contexts,
		})
	}

	// 全量词聚合：按命中样本数降序，同频按字典序。
	out.wordAggregate = make([]fprWordAggregate, 0, len(accs))
	for _, w := range accs {
		out.wordAggregate = append(out.wordAggregate, fprWordAggregate{
			Word:        w.word,
			Category:    w.category,
			DataLevel:   w.dataLevel,
			Priority:    w.priority,
			HitSamples:  len(w.samples),
			Occurrences: w.occurrences,
		})
	}
	sort.Slice(out.wordAggregate, func(i, j int) bool {
		if out.wordAggregate[i].HitSamples != out.wordAggregate[j].HitSamples {
			return out.wordAggregate[i].HitSamples > out.wordAggregate[j].HitSamples
		}
		return out.wordAggregate[i].Word < out.wordAggregate[j].Word
	})
	return out, nil
}

// fprHitWord 取命中词。工具里 Name == Pattern，所以这就是被命中的词本身。
func fprHitWord(name string) string {
	if name == "" {
		return "(unnamed)"
	}
	return name
}

func fprBucketRank(bucket string) int {
	for i, b := range fprBucketOrder {
		if b == bucket {
			return i
		}
	}
	return len(fprBucketOrder)
}

// ---------------------------------------------------------------------------
// 建议启发式
// ---------------------------------------------------------------------------

// fprSuggest 给出一个词的处置建议。这是**启发式**，不是人工判定：
//
//  1. 词长 ≤ 2 rune → 直接剔除。两字以内的中文词在任何正常文本里都会命中，
//     靠 whitelist 收敛不现实。
//  2. 纯 ASCII 且 ≤ 4 rune → 直接剔除。词边界模式下仍会命中代码标识符。
//  3. 纯 ASCII 且过半命中落在 ASCII 为主的上下文里 → 直接剔除。这类词只在
//     代码 / 英文散文里误命中，不是中文敏感词。
//  4. 命中稳定地嵌在更长的中文片段里（同一包裹短语覆盖 ≥ 一半命中样本）→
//     添加 whitelist 覆盖词，并给出该短语。
//  5. 词长 ≤ 3 rune 且没有稳定包裹 → 直接剔除（常见词片段）。
//  6. 其余 → 保留观察：长词且没有稳定包裹，多半是真实敏感词正常命中。
func fprSuggest(w *fprWordAcc) (suggestion, phrase string) {
	runeLen := utf8.RuneCountInString(w.word)
	ascii := fprIsASCII(w.word)

	topPhrase, topCount := "", 0
	for p, c := range w.phrases {
		if c > topCount || (c == topCount && utf8.RuneCountInString(p) > utf8.RuneCountInString(topPhrase)) {
			topPhrase, topCount = p, c
		}
	}
	hitSamples := len(w.samples)

	switch {
	case runeLen <= 2:
		return "直接剔除", ""
	case ascii && runeLen <= 4:
		return "直接剔除", ""
	case ascii && w.asciiCtx*2 >= w.occurrences:
		return "直接剔除", ""
	case topPhrase != "" && utf8.RuneCountInString(topPhrase) >= 3 && topCount*2 >= hitSamples:
		return "添加 whitelist 覆盖词", topPhrase
	case runeLen <= 3:
		return "直接剔除", ""
	default:
		return "保留观察", ""
	}
}

// fprIsASCIIDominant 判断一段文本是否以 ASCII 为主（非 ASCII 字节不足一半）。
func fprIsASCIIDominant(s string) bool {
	if s == "" {
		return false
	}
	nonASCII := 0
	for i := 0; i < len(s); i++ {
		if s[i] > 0x7F {
			nonASCII++
		}
	}
	return nonASCII*2 < len(s)
}

// ---------------------------------------------------------------------------
// 上下文抽取（Offset/Length 是原始文本的字节偏移）
// ---------------------------------------------------------------------------

// fprSnapSpan 把字节区间夹到文本范围内并对齐到 rune 边界。
func fprSnapSpan(text string, offset, length int) (int, int) {
	if offset < 0 {
		offset = 0
	}
	if offset > len(text) {
		offset = len(text)
	}
	end := offset + length
	if end > len(text) {
		end = len(text)
	}
	if end < offset {
		end = offset
	}
	for offset > 0 && offset < len(text) && !utf8.RuneStart(text[offset]) {
		offset--
	}
	for end < len(text) && !utf8.RuneStart(text[end]) {
		end++
	}
	return offset, end
}

// fprContextAround 取命中位置前后各 20 个 rune 的上下文，压成单行。
func fprContextAround(text string, offset, length int) string {
	start, end := fprSnapSpan(text, offset, length)
	const window = 20

	lo := start
	for i := 0; i < window && lo > 0; i++ {
		_, size := utf8.DecodeLastRuneInString(text[:lo])
		lo -= size
	}
	hi := end
	for i := 0; i < window && hi < len(text); i++ {
		_, size := utf8.DecodeRuneInString(text[hi:])
		hi += size
	}

	out := text[lo:hi]
	out = strings.NewReplacer("\n", " ", "\r", " ", "\t", " ").Replace(out)
	return strings.TrimSpace(out)
}

// fprCJKRun 返回命中位置所在的最大 CJK 连续片段；命中本身不是纯中文、或该片段
// 不比命中更长时返回空串（说明命中没有嵌在更长的中文词里）。
func fprCJKRun(text string, offset, length int) string {
	start, end := fprSnapSpan(text, offset, length)
	if start >= end {
		return ""
	}
	hit := text[start:end]
	for _, r := range hit {
		if !fprIsCJK(r) {
			return ""
		}
	}

	lo := start
	for lo > 0 {
		r, size := utf8.DecodeLastRuneInString(text[:lo])
		if !fprIsCJK(r) {
			break
		}
		lo -= size
	}
	hi := end
	for hi < len(text) {
		r, size := utf8.DecodeRuneInString(text[hi:])
		if !fprIsCJK(r) {
			break
		}
		hi += size
	}

	run := text[lo:hi]
	if utf8.RuneCountInString(run) <= utf8.RuneCountInString(hit) {
		return ""
	}
	// 过长的整句对 whitelist 没有操作性，收紧到命中词左右各 6 个 rune。
	const maxPhraseRunes = 16
	if utf8.RuneCountInString(run) > maxPhraseRunes {
		run = fprExpandRunes(text, start, end, 6)
	}
	return run
}

// fprExpandRunes 把 [start,end) 左右各扩 n 个 rune。
func fprExpandRunes(text string, start, end, n int) string {
	lo := start
	for i := 0; i < n && lo > 0; i++ {
		_, size := utf8.DecodeLastRuneInString(text[:lo])
		lo -= size
	}
	hi := end
	for i := 0; i < n && hi < len(text); i++ {
		_, size := utf8.DecodeRuneInString(text[hi:])
		hi += size
	}
	return text[lo:hi]
}

func fprHasString(list []string, s string) bool {
	for _, v := range list {
		if v == s {
			return true
		}
	}
	return false
}

func fprIsCJK(r rune) bool {
	return (r >= 0x4E00 && r <= 0x9FFF) || (r >= 0x3400 && r <= 0x4DBF)
}

func fprIsASCII(s string) bool {
	for _, r := range s {
		if r > 0x7F {
			return false
		}
	}
	return true
}

// ---------------------------------------------------------------------------
// 入口
// ---------------------------------------------------------------------------

func runFPR(opt *options) error {
	corpusPath := opt.corpus
	if corpusPath == "" {
		corpusPath = filepath.Join(opt.work, "corpus.jsonl")
	}

	if err := waitForArtifact(cleanedPath(opt.work), artifactWaitTimeout); err != nil {
		return err
	}
	if err := waitForArtifact(corpusPath, artifactWaitTimeout); err != nil {
		return err
	}

	rows, err := loadCleaned(opt.work)
	if err != nil {
		return err
	}
	rules := toGuardRules(rows)

	samples, err := loadCorpus(corpusPath)
	if err != nil {
		return err
	}

	eng := newOfflineEngine(rules, nil, opt.withBuiltins)
	before, err := surveyFPR(eng, samples)
	if err != nil {
		return err
	}

	rep := fprReport{
		GeneratedAt:    time.Now().Format(time.RFC3339),
		WorkDir:        opt.work,
		CorpusFile:     corpusPath,
		WithBuiltins:   opt.withBuiltins,
		LoadedRules:    len(rows),
		ACNodes:        eng.set.ACNodes,
		CompileBuildMS: eng.BuildMS,
		TotalSamples:   before.total,
		HitSamples:     before.hitSamples,
		FPRPct:         before.fprPct(),
		Buckets:        before.buckets,
		Categories:     before.categories,
		Top50:          fprTop(before.words, fprTopN),
		Samples:        before.samples,
		WordAggregate:  before.wordAggregate,
		WhitelistCommand: fmt.Sprintf(
			"cd backend && GOTOOLCHAIN=go1.27.4 go run ./cmd/lexicon-tool fpr -work %s -whitelist %s",
			opt.work, filepath.Join(opt.work, "whitelist.txt")),
	}

	if opt.whitelist != "" {
		wl, err := loadWhitelist(opt.whitelist)
		if err != nil {
			return fmt.Errorf("读取 whitelist 失败: %w", err)
		}
		engWL := newOfflineEngine(rules, wl, opt.withBuiltins)
		after, err := surveyFPR(engWL, samples)
		if err != nil {
			return err
		}
		// top50 / word_aggregate 改由收敛后的结果填充：迭代收敛时看的是
		// 「加了 whitelist 之后还剩哪些误命中」，而不是基线那一份。
		// 顶层 hit_samples / fpr_pct / buckets / categories / samples 仍是基线，
		// before/after 对比在 whitelist 子对象里。
		rep.Top50 = fprTop(after.words, fprTopN)
		rep.WordAggregate = after.wordAggregate
		rep.Whitelist = &fprWhitelistRun{
			File:             opt.whitelist,
			WhitelistRules:   len(wl),
			HitSamplesBefore: before.hitSamples,
			HitSamplesAfter:  after.hitSamples,
			FPRBeforePct:     before.fprPct(),
			FPRAfterPct:      after.fprPct(),
			// whitelist 只会抑制命中，after 的命中样本集是 before 的子集。
			Rescued: before.hitSamples - after.hitSamples,
		}
	}

	jsonPath := filepath.Join(opt.work, "fpr.json")
	if err := fprWriteJSON(jsonPath, rep); err != nil {
		return err
	}
	mdPath := filepath.Join(opt.work, "fpr.md")
	if err := os.WriteFile(mdPath, []byte(renderFPRMD(rep)), 0o644); err != nil {
		return fmt.Errorf("写 fpr.md 失败: %w", err)
	}
	topPath := filepath.Join(opt.work, "fpr-top50.md")
	if err := os.WriteFile(topPath, []byte(renderFPRTop50MD(rep)), 0o644); err != nil {
		return fmt.Errorf("写 fpr-top50.md 失败: %w", err)
	}

	fmt.Print(renderFPRMD(rep))
	fmt.Printf("\n产物：%s\n      %s\n      %s\n", jsonPath, mdPath, topPath)
	return nil
}

func fprTop(words []fprWordStat, n int) []fprWordStat {
	if len(words) <= n {
		return words
	}
	return words[:n]
}

func fprWriteJSON(path string, v any) error {
	buf, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return fmt.Errorf("序列化 %s 失败: %w", filepath.Base(path), err)
	}
	buf = append(buf, '\n')
	if err := os.WriteFile(path, buf, 0o644); err != nil {
		return fmt.Errorf("写 %s 失败: %w", filepath.Base(path), err)
	}
	return nil
}

// ---------------------------------------------------------------------------
// Markdown 渲染
// ---------------------------------------------------------------------------

func fprMDCell(s string) string {
	s = strings.NewReplacer("|", "\\|", "\n", " ", "\r", " ", "\t", " ").Replace(s)
	return strings.TrimSpace(s)
}

func fprMDWord(w string) string {
	if w == "" {
		return "(空)"
	}
	if strings.Contains(w, "`") {
		return fprMDCell(w)
	}
	return "`" + fprMDCell(w) + "`"
}

func fprSuggestionCell(w fprWordStat) string {
	if w.WhitelistPhrase != "" {
		return w.Suggestion + "：" + fprMDWord(w.WhitelistPhrase)
	}
	return w.Suggestion
}

func renderFPRMD(r fprReport) string {
	var b strings.Builder

	b.WriteString("# lexicon-tool fpr — 真实词表误报率摸底\n\n")
	fmt.Fprintf(&b, "- 生成时间：%s\n", r.GeneratedAt)
	fmt.Fprintf(&b, "- 语料：`%s`（%d 条）\n", r.CorpusFile, r.TotalSamples)
	fmt.Fprintf(&b, "- 规则：%d 条关键词（ac_nodes=%d，构建 %d ms）\n", r.LoadedRules, r.ACNodes, r.CompileBuildMS)
	fmt.Fprintf(&b, "- 内置 PII 检测器：%s\n", fprBoolWord(r.WithBuiltins))
	b.WriteString("- 误报判定：`len(res.Hits) > 0`（不看 `final_action`——离线策略阈值 7 + 默认 allow，命中时 final_action 仍是 allow）\n\n")

	b.WriteString("## 1. 总体误报率\n\n")
	fmt.Fprintf(&b, "**FPR = %d / %d = %.2f%%**\n\n", r.HitSamples, r.TotalSamples, r.FPRPct)

	b.WriteString("## 2. 分桶误报率\n\n")
	b.WriteString("| 桶 | 样本数 | 命中样本 | FPR |\n|---|---|---|---|\n")
	for _, bk := range r.Buckets {
		fmt.Fprintf(&b, "| %s | %d | %d | %.2f%% |\n", bk.Bucket, bk.Samples, bk.HitSamples, bk.FPRPct)
	}
	b.WriteString("\n")

	b.WriteString("## 3. 分类命中分布\n\n")
	b.WriteString("| 分类 | 命中样本数 | 命中总次数 |\n|---|---|---|\n")
	for _, c := range r.Categories {
		fmt.Fprintf(&b, "| %s | %d | %d |\n", c.Category, c.HitSamples, c.HitCount)
	}
	b.WriteString("\n")

	b.WriteString("## 4. Top 50 误命中词\n\n")
	if r.Whitelist != nil {
		b.WriteString("> 本节与 `fpr.json` 的 `top50` / `word_aggregate` 反映的是**加了 whitelist 之后**的剩余误命中；基线数字见第 5 节。\n\n")
	}
	b.WriteString("建议列是**启发式**判定，不是人工结论：\n\n")
	b.WriteString("- `直接剔除`：词长 ≤ 2 rune；或纯 ASCII 且 ≤ 4 rune；或纯 ASCII 且过半命中落在 ASCII 为主的上下文里（只在代码/英文散文里误命中）；或 ≤ 3 rune 且无稳定长词包裹。这类词在任何正常文本里都会命中，whitelist 收敛不现实。\n")
	b.WriteString("- `添加 whitelist 覆盖词`：长词只因是某个合法长短语的子串才命中，且该短语覆盖 ≥ 一半命中样本；表里同时给出建议加入的短语。\n")
	b.WriteString("- `保留观察`：长词且无稳定包裹，多半是真实敏感词正常命中。\n\n")

	b.WriteString("| # | 词 | 分类 | level | prio | 命中样本 | 出现次数 | 建议 |\n|---|---|---|---|---|---|---|---|\n")
	for _, w := range r.Top50 {
		fmt.Fprintf(&b, "| %d | %s | %s | %d | %d | %d | %d | %s |\n",
			w.Rank, fprMDWord(w.Word), w.Category, w.DataLevel, w.Priority,
			w.HitSamples, w.Occurrences, fprSuggestionCell(w))
	}
	b.WriteString("\n")

	b.WriteString("### 典型触发上下文\n\n")
	for _, w := range r.Top50 {
		fmt.Fprintf(&b, "**%d. %s** — %s / level %d / priority %d / 命中 %d 样本 / 出现 %d 次\n\n",
			w.Rank, fprMDWord(w.Word), w.Category, w.DataLevel, w.Priority, w.HitSamples, w.Occurrences)
		fmt.Fprintf(&b, "- 建议：%s\n", fprSuggestionCell(w))
		if len(w.Contexts) == 0 {
			b.WriteString("- 上下文：（无）\n\n")
			continue
		}
		b.WriteString("- 典型触发正常短语：\n")
		for _, c := range w.Contexts {
			fmt.Fprintf(&b, "  - `%s`\n", fprMDCell(c))
		}
		b.WriteString("\n")
	}

	b.WriteString("## 5. Whitelist 收敛验证\n\n")
	if r.Whitelist == nil {
		b.WriteString("本次未指定 `-whitelist`，跳过收敛验证。要跑的话执行：\n\n")
		fmt.Fprintf(&b, "```bash\n%s\n```\n", r.WhitelistCommand)
		b.WriteString("\n（`whitelist.txt` 每行一个词，`#` 开头为注释。）\n")
	} else {
		wl := r.Whitelist
		fmt.Fprintf(&b, "- whitelist 文件：`%s`（%d 条）\n", wl.File, wl.WhitelistRules)
		b.WriteString("\n| 指标 | 收敛前 | 收敛后 |\n|---|---|---|\n")
		fmt.Fprintf(&b, "| 命中样本数 | %d | %d |\n", wl.HitSamplesBefore, wl.HitSamplesAfter)
		fmt.Fprintf(&b, "| FPR | %.2f%% | %.2f%% |\n\n", wl.FPRBeforePct, wl.FPRAfterPct)
		fmt.Fprintf(&b, "**被救回的样本：%d 条**（FPR 下降 %.2f 个百分点）\n",
			wl.Rescued, wl.FPRBeforePct-wl.FPRAfterPct)
		b.WriteString("\n第 4 节的 Top 50 与 `fpr.json` 的 `word_aggregate` 已按收敛后的结果重算；" +
			"顶层 `hit_samples` / `fpr_pct` / `buckets` / `categories` / `samples` 仍是基线。\n")
	}
	return b.String()
}

func renderFPRTop50MD(r fprReport) string {
	var b strings.Builder

	b.WriteString("# Top 50 误命中词\n\n")
	fmt.Fprintf(&b, "语料 %d 条，命中 %d 条，总体 FPR %.2f%%。规则 %d 条关键词。\n\n",
		r.TotalSamples, r.HitSamples, r.FPRPct, r.LoadedRules)
	b.WriteString("建议列是启发式判定（见 `fpr.md` 第 4 节的口径说明），不是人工结论。\n\n")

	b.WriteString("| # | 词 | 分类 | level | prio | 命中样本 | 出现次数 | 建议 | 示例上下文 |\n")
	b.WriteString("|---|---|---|---|---|---|---|---|---|\n")
	for _, w := range r.Top50 {
		example := ""
		if len(w.Contexts) > 0 {
			example = fprMDCell(w.Contexts[0])
		}
		fmt.Fprintf(&b, "| %d | %s | %s | %d | %d | %d | %d | %s | %s |\n",
			w.Rank, fprMDWord(w.Word), w.Category, w.DataLevel, w.Priority,
			w.HitSamples, w.Occurrences, fprSuggestionCell(w), example)
	}
	return b.String()
}

func fprBoolWord(v bool) string {
	if v {
		return "已启用"
	}
	return "未启用（只测关键词规则）"
}
