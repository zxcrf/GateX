package main

// sources.go 定义 build 子命令的上游数据源清单、profile 组成、保留谓词与护栏。
//
// 所有数据源都是只读的本地 clone；commit 在运行时用 `git rev-parse HEAD` 读取，
// 绝不硬编码——MANIFEST 里的溯源信息必须与磁盘上的实际内容一致。
//
// 准入顺序（每个数据源文件逐行执行）：
//
//	行级结构检查（blank / comment）→ 保留谓词（keep）→ 内容护栏（guardrails）
//
// 行级结构检查必须排在保留谓词之前，否则空行/注释行会被保留谓词先吃掉，
// 计数永远是 0，对账表就失去意义。内容护栏按规格排在保留谓词之后。

import (
	"encoding/csv"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"unicode/utf8"
)

// ---------------------------------------------------------------------------
// 保留谓词
// ---------------------------------------------------------------------------

// keepMode 是「保留谓词」：在通用护栏之前先按数据源特性筛一遍。
//
// 谓词的作用是结构性消除某一类误报，而不是逐词判断：
//   - cjk        中文词库里的 ASCII 标识符（变量名、函数名）天然不含汉字，
//     直接整类排除，不需要靠 whitelist 兜。
//   - ascii_min5 英文脏词表里 4 字符以内的串（ass/sex/…）在任何英文文本里
//     都会命中，长度门槛是最省事的结构性过滤。
//   - domain     非法网址表只保留形如域名的条目。
//   - phrase     提示注入语料是整句，短于 6 rune 的碎片没有判别力。
type keepMode string

const (
	keepCJK       keepMode = "cjk"
	keepASCIIMin5 keepMode = "ascii_min5"
	keepDomain    keepMode = "domain"
	keepPhrase    keepMode = "phrase"
)

// keep 报告一条原始行是否通过保留谓词。
func (m keepMode) keep(raw string) bool {
	s := strings.TrimSpace(raw)
	if s == "" {
		return false
	}
	n := utf8.RuneCountInString(s)
	switch m {
	case keepCJK:
		return containsCJK(s)
	case keepASCIIMin5:
		return isPureASCII(s) && n >= 5
	case keepDomain:
		if !strings.Contains(s, ".") || n < 5 || !isPureASCII(s) {
			return false
		}
		return !strings.ContainsAny(s, " \t\r\n")
	case keepPhrase:
		return n >= 6
	default:
		return false
	}
}

// isCJKRune 报告 r 是否落在三个 CJK 区段之一。
//
// 比 fpr.go 的 fprIsCJK 多收 U+F900–U+FAFF（CJK 兼容表意文字），
// 因为部分词库混入了兼容区字形。
func isCJKRune(r rune) bool {
	return (r >= 0x4E00 && r <= 0x9FFF) ||
		(r >= 0x3400 && r <= 0x4DBF) ||
		(r >= 0xF900 && r <= 0xFAFF)
}

// containsCJK 报告 s 是否含至少一个 CJK rune。
func containsCJK(s string) bool {
	for _, r := range s {
		if isCJKRune(r) {
			return true
		}
	}
	return false
}

// ---------------------------------------------------------------------------
// 内容护栏
// ---------------------------------------------------------------------------

// guardCounters 是每条护栏拦下的行数。各计数之和 + 保留数 = 原始行数，
// 可以直接对账。
type guardCounters struct {
	Blank               int `json:"blank"`
	Comment             int `json:"comment"`
	PureDigit           int `json:"pure_digit"`
	EmptyAfterNormalize int `json:"empty_after_normalize"`
	SingleRune          int `json:"single_rune"`
	RegexMeta           int `json:"regex_meta"`
	ShortASCII          int `json:"short_ascii"`
	Stoplist            int `json:"stoplist"`
	TooLong             int `json:"too_long"`
}

// guardStoplist 是显式停用词：URL / 代码片段 / 通用英文词。
//
// 这些词在中文词库里大量出现，但作为关键词规则只会制造误报。
// 匹配是大小写不敏感的**精确**匹配（规范化后比较），不做子串匹配。
const guardStoplist = `
http https www com cn net org admin administrator login logout index default api url uri
html php asp jsp ssl tls dns cdn ftp smtp localhost root guest user pass password token
cookie session cache proxy gateway server client system service process thread memory disk
file folder path name type size time date year month day hour minute second error warning
info debug trace fatal panic null void true false none nil empty test demo sample example
temp tmp backup copy main master slave primary secondary read write update delete create
drop alter select insert grant revoke commit rollback begin start stop run exec call return
break continue switch case else while try catch finally throw class struct interface enum
func function method var let const static public private protected import export package
module require include using namespace async await yield defer chan map range
`

// guardStopSet 是 guardStoplist 的集合形式。
var guardStopSet = func() map[string]struct{} {
	m := make(map[string]struct{}, 256)
	for _, w := range strings.Fields(guardStoplist) {
		m[w] = struct{}{}
	}
	return m
}()

// guardVerdict 是一条候选行经过内容护栏后的结论。
type guardVerdict int

const (
	guardPass guardVerdict = iota
	guardEmptyAfterNormalize
	guardPureDigit
	guardSingleRune
	guardRegexMeta
	guardShortASCII
	guardStopword
	guardTooLong
)

// applyGuard 对规范化后的 pattern 跑内容护栏。
//
// 注意 allMetaChars 不含 . - _ / : @ ( )，非法网址表里的域名必须活下来。
func applyGuard(pattern string) guardVerdict {
	if pattern == "" {
		return guardEmptyAfterNormalize
	}
	if isPureDigit(pattern) {
		return guardPureDigit
	}
	n := utf8.RuneCountInString(pattern)
	if n == 1 {
		return guardSingleRune
	}
	if containsAnyRune(pattern, allMetaChars) {
		return guardRegexMeta
	}
	if isPureASCII(pattern) && n <= 4 {
		return guardShortASCII
	}
	if _, hit := guardStopSet[strings.ToLower(pattern)]; hit {
		return guardStopword
	}
	if n > patternRuneLimit {
		return guardTooLong
	}
	return guardPass
}

// add 把一次护栏判定计入统计。
func (c *guardCounters) add(v guardVerdict) {
	switch v {
	case guardEmptyAfterNormalize:
		c.EmptyAfterNormalize++
	case guardPureDigit:
		c.PureDigit++
	case guardSingleRune:
		c.SingleRune++
	case guardRegexMeta:
		c.RegexMeta++
	case guardShortASCII:
		c.ShortASCII++
	case guardStopword:
		c.Stoplist++
	case guardTooLong:
		c.TooLong++
	}
}

// ---------------------------------------------------------------------------
// 数据源清单
// ---------------------------------------------------------------------------

// sourceFile 是一个数据源里的一个词表文件。
type sourceFile struct {
	// Path 是相对数据源仓库根目录的路径，统一用 / 分隔。
	Path     string
	Category string
	Priority int16
	Action   string
	Keep     keepMode
	// Column 非空表示按 CSV 解析，取该列的值作为词条。
	Column string
	// Embedded 非空表示词条内嵌在 Go 源码里（自建清单），不从磁盘读。
	// 这类数据源没有上游仓库，因此 sourceSpec.Dir 为空、commit 记为 n/a。
	Embedded []string
}

// DataLevel 返回该文件的密级，恒为 1。
//
// 内容合规词表不参与企业定密：密级是「本企业数据出网有多严重」的度量，辱骂词、
// 普通人名、注入标记都不是企业数据。数据定密类（pii/secret/classified/infra/
// general 及客户自定义业务分类）不走这条路径，各自密级由规则本身决定。
//
// 这里直接返回常量而不是从分类派生：全部 9 个内容合规分类都是 1，派生链只会
// 多出一层可以写错的地方。
func (f sourceFile) DataLevel() int16 {
	return 1
}

// sourceSpec 是一个上游仓库。
type sourceSpec struct {
	ID          string
	URL         string
	License     string
	Dir         string
	LicenseFile string
	Files       []sourceFile
}

// manifestCommit 返回写进 MANIFEST 的 commit。
//
// 内嵌自建清单（Dir 为空）没有上游仓库，git 溯源无从谈起，直接记 n/a；
// 其余数据源读磁盘上的实际 HEAD，绝不硬编码。
func (s sourceSpec) manifestCommit(root string) string {
	if s.Dir == "" {
		return "n/a"
	}
	return lexiconCommit(filepath.Join(root, s.Dir))
}

// sourceRegistry 是全部允许的数据源，顺序即 MANIFEST 顺序。
var sourceRegistry = []sourceSpec{
	{
		ID:          "konsheng",
		URL:         "https://github.com/konsheng/Sensitive-lexicon",
		License:     "MIT",
		Dir:         "konsheng_Sensitive-lexicon",
		LicenseFile: "LICENSE",
	},
	{
		ID:          "houbb",
		URL:         "https://github.com/houbb/sensitive-word-data",
		License:     "Apache-2.0",
		Dir:         "houbb_sensitive-word-data",
		LicenseFile: "LICENSE.txt",
	},
	{
		ID:          "toolgood",
		URL:         "https://github.com/toolgood/ToolGood.Words",
		License:     "Apache-2.0",
		Dir:         "toolgood_ToolGood.Words",
		LicenseFile: "LICENSE",
	},
	{
		ID:          "ldnoobw",
		URL:         "https://github.com/LDNOOBW/List-of-Dirty-Naughty-Obscene-and-Otherwise-Bad-Words",
		License:     "CC0-1.0",
		Dir:         "LDNOOBWV2_List-of-Dirty-Naughty-Obscene-and-Otherwise-Bad-Words_V2",
		LicenseFile: "LICENSE",
	},
	{
		ID:          "coffee",
		URL:         "https://github.com/coffee-and-fun/google-profanity-words",
		License:     "MIT",
		Dir:         "coffee-and-fun_google-profanity-words",
		LicenseFile: "LICENSE",
	},
	{
		ID:          "pr1m8",
		URL:         "https://github.com/pr1m8/prompt-injections",
		License:     "MIT",
		Dir:         "pr1m8_prompt-injections",
		LicenseFile: "LICENSE",
	},
	{
		// 自建清单：prompt_injection 分类的通用注入标记，内嵌在 prompt_injection.go。
		// 没有上游仓库，因此 Dir / LicenseFile 为空，commit 记为 n/a。
		ID:      "gatex-pi",
		URL:     "embedded",
		License: "internal",
	},
}

// excludedSources 是明确排除的数据源，连同排除理由一起写进 MANIFEST，
// 让审计链完整：为什么某个看起来相关的仓库没有进包。
var excludedSources = []manifestExcluded{
	{ID: "stef41", Reason: "no LICENSE file → disqualified"},
	{ID: "CCCpan", Reason: "bundles zero lexicon data (HTTP client to a remote API)"},
	{ID: "croesus-k", Reason: "data is CC-BY-4.0, not on the allow-list"},
	{ID: "houbb/sensitive_word_allow.txt", Reason: "12-entry unit-test fixture, not a production whitelist"},
	{ID: "pr1m8", Reason: "verbatim dataset sentences, 3.33% recall on held-out positives; superseded by the curated marker list"},
}

// standardFiles 是 standard profile 的数据源文件。
var standardFiles = map[string][]sourceFile{
	"konsheng": {
		{Path: "Vocabulary/政治类型.txt", Category: "content_politics", Priority: 10, Action: "block", Keep: keepCJK},
		{Path: "Vocabulary/反动词库.txt", Category: "content_politics", Priority: 10, Action: "block", Keep: keepCJK},
		{Path: "Vocabulary/暴恐词库.txt", Category: "content_violence", Priority: 10, Action: "block", Keep: keepCJK},
		{Path: "Vocabulary/涉枪涉爆.txt", Category: "content_violence", Priority: 10, Action: "block", Keep: keepCJK},
		{Path: "Vocabulary/色情词库.txt", Category: "content_porn", Priority: 20, Action: "mask", Keep: keepCJK},
		{Path: "Vocabulary/色情类型.txt", Category: "content_porn", Priority: 20, Action: "mask", Keep: keepCJK},
		{Path: "Vocabulary/非法网址.txt", Category: "content_illegal", Priority: 10, Action: "block", Keep: keepDomain},
	},
	"ldnoobw": {
		{Path: "data/en.txt", Category: "content_abuse_en", Priority: 30, Action: "warn", Keep: keepASCIIMin5},
	},
	"coffee": {
		{Path: "data/en.txt", Category: "content_abuse_en", Priority: 30, Action: "warn", Keep: keepASCIIMin5},
	},
	"gatex-pi": {
		{Path: "prompt_injection.go", Category: "prompt_injection", Priority: 5, Action: "block", Keep: keepPhrase, Embedded: promptInjectionPhrases},
	},
}

// strictExtraFiles 是 strict profile 在 standard 之上追加的数据源文件。
var strictExtraFiles = map[string][]sourceFile{
	"houbb": {
		{Path: "src/main/resources/sensitive_word_dict.txt", Category: "content_other", Priority: 30, Action: "mask", Keep: keepCJK},
	},
	"toolgood": {
		{Path: "csharp/ToolGood.Words.Test/_Illegal/IllegalKeywords.txt", Category: "content_other", Priority: 30, Action: "mask", Keep: keepCJK},
	},
	"ldnoobw": {
		{Path: "data/zh.txt", Category: "content_abuse", Priority: 30, Action: "warn", Keep: keepCJK},
	},
	"konsheng": {
		{Path: "Vocabulary/广告类型.txt", Category: "content_ad", Priority: 30, Action: "warn", Keep: keepCJK},
		{Path: "Vocabulary/其他词库.txt", Category: "content_other", Priority: 30, Action: "mask", Keep: keepCJK},
		{Path: "Vocabulary/民生词库.txt", Category: "content_other", Priority: 30, Action: "mask", Keep: keepCJK},
		{Path: "Vocabulary/补充词库.txt", Category: "content_other", Priority: 30, Action: "mask", Keep: keepCJK},
		{Path: "Vocabulary/COVID-19词库.txt", Category: "content_other", Priority: 30, Action: "mask", Keep: keepCJK},
		{Path: "Vocabulary/贪腐词库.txt", Category: "content_politics", Priority: 10, Action: "block", Keep: keepCJK},
		{Path: "Vocabulary/新思想启蒙.txt", Category: "content_politics", Priority: 10, Action: "block", Keep: keepCJK},
		{Path: "Vocabulary/网易前端过滤敏感词库.txt", Category: "content_other", Priority: 30, Action: "mask", Keep: keepCJK},
		{Path: "Vocabulary/零时-Tencent.txt", Category: "content_other", Priority: 30, Action: "mask", Keep: keepCJK},
		{Path: "Vocabulary/微信输入法/微信输入法内置词库26.11.7.txt", Category: "content_other", Priority: 30, Action: "mask", Keep: keepCJK},
		{Path: "Vocabulary/GFW补充词库.txt", Category: "content_other", Priority: 30, Action: "mask", Keep: keepCJK},
	},
}

// profileSources 返回某个 profile 的数据源清单（已填好 Files）。
// 只返回在本 profile 里真正有文件的数据源，MANIFEST 因此不会出现空条目。
func profileSources(profile string) ([]sourceSpec, error) {
	var files map[string][]sourceFile
	switch profile {
	case "standard":
		files = standardFiles
	case "strict":
		files = make(map[string][]sourceFile, len(standardFiles)+len(strictExtraFiles))
		for id, list := range standardFiles {
			files[id] = append([]sourceFile(nil), list...)
		}
		for id, list := range strictExtraFiles {
			files[id] = append(files[id], list...)
		}
	default:
		return nil, fmt.Errorf("未知 profile %q（可选 standard / strict）", profile)
	}

	out := make([]sourceSpec, 0, len(sourceRegistry))
	for _, s := range sourceRegistry {
		list := files[s.ID]
		if len(list) == 0 {
			continue
		}
		s.Files = list
		out = append(out, s)
	}
	return out, nil
}

// ---------------------------------------------------------------------------
// 数据源读取
// ---------------------------------------------------------------------------

// readSourceLines 读出一个数据源文件的全部词条行。
// Embedded 非空时直接返回内嵌清单；Column 非空时按 CSV 解析并取该列。
func readSourceLines(root string, f sourceFile) ([]string, error) {
	if f.Embedded != nil {
		return f.Embedded, nil
	}
	path := filepath.Join(root, f.Path)
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("读取数据源文件失败 %s: %w", f.Path, err)
	}
	if f.Column == "" {
		return splitLines(data), nil
	}

	r := csv.NewReader(strings.NewReader(strings.TrimPrefix(string(data), "\uFEFF")))
	r.FieldsPerRecord = -1
	r.LazyQuotes = true
	rows, err := r.ReadAll()
	if err != nil {
		return nil, fmt.Errorf("解析 CSV 失败 %s: %w", f.Path, err)
	}
	if len(rows) == 0 {
		return nil, nil
	}
	col := -1
	for i, h := range rows[0] {
		if strings.TrimSpace(h) == f.Column {
			col = i
			break
		}
	}
	if col < 0 {
		return nil, fmt.Errorf("%s 缺少列 %q", f.Path, f.Column)
	}
	out := make([]string, 0, len(rows)-1)
	for _, row := range rows[1:] {
		if col < len(row) {
			out = append(out, row[col])
		}
	}
	return out, nil
}

// licenseHead 取 LICENSE 文件的前 n 个非空行（去掉首尾空白），用于
// THIRD_PARTY_LICENSES.md 的逐字引用。
func licenseHead(path string, n int) []string {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil
	}
	out := make([]string, 0, n)
	for _, line := range splitLines(data) {
		t := strings.TrimSpace(line)
		if t == "" {
			continue
		}
		out = append(out, t)
		if len(out) == n {
			break
		}
	}
	return out
}
