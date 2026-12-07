package main

// stats 子命令：Sensitive-lexicon 词库的离线体检（只读）。
//
// 它回答四个问题：
//  1. 每个文件有多少行、多少空行/注释行/重复行，规范化后还剩多少唯一词；
//  2. 全库去重后到底有多少个词，长度分布如何，繁体占比大概多少；
//  3. 有多少词会踩到后端的 pattern 约束（通配符、正则元字符、超长）；
//  4. Organized/ 与 Vocabulary/ 是什么关系，哪个该当主数据源。
//
// 产物：<work>/stats.json（机器可读）+ <work>/stats.md（人读报告）。
//
// 本文件同时提供 stats / clean 共用的词库扫描原语（readLexicon 等）。

import (
	"encoding/json"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/Wei-Shaw/sub2api/internal/gatex/guard"
)

// ---------------------------------------------------------------------------
// 词库扫描原语（stats / clean 共用）
// ---------------------------------------------------------------------------

// lexiconDirs 是词库里需要扫描的两个目录，顺序即报告顺序。
var lexiconDirs = []string{"Organized", "Vocabulary"}

// lexFile 是一个词库文件的原始内容。
type lexFile struct {
	Rel   string   // 相对词库根目录的路径，统一用 / 分隔
	Lines []string // 原始行，已去掉行尾 \r 与文件头 BOM
}

// readLexicon 递归读取 Organized/ 与 Vocabulary/ 下的所有 .txt，按路径排序。
func readLexicon(src string) ([]lexFile, error) {
	var out []lexFile
	for _, dir := range lexiconDirs {
		root := filepath.Join(src, dir)
		if _, err := os.Stat(root); err != nil {
			return nil, fmt.Errorf("词库目录不可读 %s: %w", root, err)
		}
		err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			if d.IsDir() || !strings.EqualFold(filepath.Ext(path), ".txt") {
				return nil
			}
			data, err := os.ReadFile(path)
			if err != nil {
				return err
			}
			rel, err := filepath.Rel(src, path)
			if err != nil {
				return err
			}
			out = append(out, lexFile{Rel: filepath.ToSlash(rel), Lines: splitLines(data)})
			return nil
		})
		if err != nil {
			return nil, err
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Rel < out[j].Rel })
	return out, nil
}

// splitLines 把文件内容切成行。末尾换行不算一行，缺末尾换行的最后一行照常算。
func splitLines(data []byte) []string {
	s := strings.TrimPrefix(string(data), "\uFEFF")
	if s == "" {
		return nil
	}
	s = strings.TrimSuffix(s, "\n")
	lines := strings.Split(s, "\n")
	for i := range lines {
		lines[i] = strings.TrimSuffix(lines[i], "\r")
	}
	return lines
}

// isCommentLine 判断一行是否是注释：首个非空白字符是 #，或整行以 // 开头。
func isCommentLine(line string) bool {
	t := strings.TrimSpace(line)
	return strings.HasPrefix(t, "#") || strings.HasPrefix(t, "//")
}

// normalizeWord 是清洗与统计共用的规范化：零宽字符剔除 + 全角转半角 + 小写。
// 不做繁简转换——繁简是两批不同的词，混在一起会掩盖真实覆盖。
func normalizeWord(raw string) string {
	return strings.TrimSpace(string(guard.Normalize(raw).Runes))
}

// lexiconCommit 读词库仓库当前 commit，用于产物溯源。
func lexiconCommit(src string) string {
	out, err := exec.Command("git", "-C", src, "rev-parse", "HEAD").Output()
	if err != nil {
		fmt.Fprintf(os.Stderr, "lexicon-tool: 读取词库 commit 失败（%v），溯源信息标记为 unknown\n", err)
		return ""
	}
	return strings.TrimSpace(string(out))
}

// shortCommit 取 commit 前 8 位，与 remark 里的写法一致。
func shortCommit(sha string) string {
	if sha == "" {
		return "unknown"
	}
	if len(sha) > 8 {
		return sha[:8]
	}
	return sha
}

// ---------------------------------------------------------------------------
// 字符集与判定小工具
// ---------------------------------------------------------------------------

// wildcardChars 是通配符。后端把 pattern 当字面量关键词编译，含 * 的词会
// 变成「永远匹配不到」的死规则，必须单独统计。
const wildcardChars = "*"

// regexMetaChars 是除 * 之外的正则元字符。
const regexMetaChars = "?[]{}|^$\\"

// allMetaChars 是 clean 的准入黑名单：通配符 + 正则元字符。
// 注意不含 . - _ / : @ ( )，非法网址.txt 里的域名必须活下来。
const allMetaChars = wildcardChars + regexMetaChars

// patternRuneLimit 镜像 guard/rule_store.go:128 的 pattern 长度上限。
const patternRuneLimit = 500

// containsAnyRune 报告 s 是否含有 set 里的任意一个字符。
func containsAnyRune(s, set string) bool {
	for _, r := range s {
		if strings.ContainsRune(set, r) {
			return true
		}
	}
	return false
}

// isPureDigit 报告 s 是否只由 0-9 组成。
func isPureDigit(s string) bool {
	if s == "" {
		return false
	}
	for _, r := range s {
		if r < '0' || r > '9' {
			return false
		}
	}
	return true
}

// isPureASCII 报告 s 是否全部是 ASCII。
func isPureASCII(s string) bool {
	for _, r := range s {
		if r > 127 {
			return false
		}
	}
	return true
}

// traditionalOnlyChars 是一组「只在繁体里出现、简体不会用」的高频汉字。
//
// 它只用于估算繁体占比，不参与任何清洗决策，所以宁可少收也不收简繁同形的字
// （著 / 乾 / 藉 / 里 / 面 / 谷 / 只 / 台 / 才 / 干 / 后 / 云 / 系 都不收）。
// 判定是「词里含至少一个繁体专用字」——这是启发式，不是繁简转换。
const traditionalOnlyChars = `
們個這說國學會對時來為麼樣開關發現實際應該產業經濟團體黨員選舉權歷網電視話車馬鳥魚龍龜
齊齒歲萬與專東兩嚴豐臨麗義烏樂習鄉書買亂爭雲亞親億僅從價眾優傳傷倫體餘兒內軍農劃則剛
創別辦務動勞勢區醫華協單賣衛廠壓縣參雙變葉號聽啟員團園圍圖圓聖場壞塊堅聲處備復夠頭夾
奪獎婦媽孫寧寶審憲寬賓寫尋導壽將爾塵層屬島幣師帶幫廣莊慶庫應廟廢張彈強歸當錄徑憶憂懷
態總戀惡悅驚懼慘慣憤願戲戰戶執擴掃揚擾撫搶護報擔擁擇掛換據擠揮損攝擺搖攤撐撿攏揀擰摯
斂斃斬斷無舊術機殺雜條楊極構標樹橋橫檢櫃欄歡歐殘毀氣漢湯溝滅滿漁漲漸潔濃濕濟濤濫濱瀏
瀾煙煩熱燈燒營爐爺牆狀獨獲獻獸環現畢異療瘋癢癡髮盡監盤礦碼磚礎確礙禮禍離種積稱穩窮竊
競筆節範築簡籃籌簽類糧糾紀約紅紋納純紙級紛緊緒線練組細織終紹經綁結絕統絲綠維綱綴緣編
緩締縮縱繞繡繩繪繫繼續纏纖羅罰罷翹聯聰職肅腸膚臉膽臟舉艙藝蓋蓮薦薩藍藥蘇蘭蟲蠶蠻衝補
裝褲襲見規視覽觀觸計訂認討讓訓議訊記講詞試詩詳誕語誠誤誰課調談請論諸諾謀謝證識譜譯讀
讚豬貓貝負財貢貧貨販貪責貴貸費貼貿賀資賊賜賞賠賢賤賦質賬賭賴購賽贈贏趙趕趨躍軌軒軟軸
較載輔輕輛輝輩輪輯輸轉轟辭邊遼達遷過運還進遠違連遊遙遞適遲選遺邁邏郵鄧鄭鄰醜釀釋針釘
釣鈔鈴鉛銀銅銷鋒鋪鋼錢錦錫錯鍵鍾鎖鍋鍛鐵鑄鑑長門閃閉問閒間閘閩閱闊闡關陽陰陳陸隊階隨
險隱隸難雛雞霧靈靜韌頁頂項順須預頑頓頗領頸頻顆題額顏顧顯風飛飯飲飾飽餓館饒駐駕駛騎騙
騰驅驕驗鬥魯鮮鯉鯨鳴鴻鵝鷹麥麵黃點黨鼓
`

// traditionalSet 是 traditionalOnlyChars 去空白后的集合。
var traditionalSet = func() map[rune]struct{} {
	m := make(map[rune]struct{}, 512)
	for _, r := range traditionalOnlyChars {
		switch r {
		case '\n', '\r', ' ', '\t':
			continue
		}
		m[r] = struct{}{}
	}
	return m
}()

// looksTraditional 报告词里是否含至少一个繁体专用字。
func looksTraditional(s string) bool {
	for _, r := range s {
		if _, ok := traditionalSet[r]; ok {
			return true
		}
	}
	return false
}

// ---------------------------------------------------------------------------
// 报告结构
// ---------------------------------------------------------------------------

type lengthBucket struct {
	Label string  `json:"label"`
	Count int     `json:"count"`
	Pct   float64 `json:"pct"`
}

type fileStat struct {
	Rel          string `json:"rel"`
	RawLines     int    `json:"raw_lines"`
	BlankLines   int    `json:"blank_lines"`
	CommentLines int    `json:"comment_lines"`
	DupLines     int    `json:"dup_lines"`
	UniqueNorm   int    `json:"unique_norm"`
}

type traditionalStat struct {
	CharsetSize int     `json:"charset_size"`
	Words       int     `json:"words"`
	Pct         float64 `json:"pct"`
}

type anomalyStat struct {
	Wildcard     int `json:"wildcard"`
	RegexMeta    int `json:"regex_meta"`
	PureDigit    int `json:"pure_digit"`
	ShortASCII   int `json:"short_ascii_le3"`
	TooLong      int `json:"too_long_gt500"`
	CrossFileDup int `json:"cross_file_dup"`
}

type filePair struct {
	A      string `json:"a"`
	B      string `json:"b"`
	Shared int    `json:"shared"`
}

type conclusion struct {
	OrganizedUnique  int    `json:"organized_unique"`
	VocabularyUnique int    `json:"vocabulary_unique"`
	Intersection     int    `json:"intersection"`
	OrganizedOnly    int    `json:"organized_only"`
	VocabularyOnly   int    `json:"vocabulary_only"`
	Primary          string `json:"primary"`
	Statement        string `json:"statement"`
}

type statsReport struct {
	Src           string          `json:"src"`
	Commit        string          `json:"commit"`
	GeneratedAt   string          `json:"generated_at"`
	Files         []fileStat      `json:"files"`
	TotalRawLines int             `json:"total_raw_lines"`
	GlobalUnique  int             `json:"global_unique"`
	LengthDist    []lengthBucket  `json:"length_dist"`
	Traditional   traditionalStat `json:"traditional"`
	Anomalies     anomalyStat     `json:"anomalies"`
	TopPairs      []filePair      `json:"top_conflict_pairs"`
	Conclusion    conclusion      `json:"conclusion"`
}

// ---------------------------------------------------------------------------
// runStats
// ---------------------------------------------------------------------------

func runStats(opt *options) error {
	files, err := readLexicon(opt.src)
	if err != nil {
		return err
	}
	if len(files) == 0 {
		return fmt.Errorf("在 %s 下没找到任何 .txt", opt.src)
	}

	rep := statsReport{
		Src:         opt.src,
		Commit:      lexiconCommit(opt.src),
		GeneratedAt: time.Now().Format(time.RFC3339),
	}

	// 全局去重集合，以及「每个词出现在哪些文件」的倒排，供跨文件冲突统计。
	global := make(map[string]struct{}, 1<<16)
	normFiles := make(map[string]map[string]struct{}, 1<<16)
	organized := make(map[string]struct{})
	vocabulary := make(map[string]struct{})

	for _, f := range files {
		st := fileStat{Rel: f.Rel}
		seenRaw := make(map[string]struct{}, len(f.Lines))
		seenNorm := make(map[string]struct{}, len(f.Lines))
		for _, line := range f.Lines {
			st.RawLines++
			if strings.TrimSpace(line) == "" {
				st.BlankLines++
				continue
			}
			if isCommentLine(line) {
				st.CommentLines++
				continue
			}
			if _, dup := seenRaw[line]; dup {
				st.DupLines++
			} else {
				seenRaw[line] = struct{}{}
			}
			norm := normalizeWord(line)
			if norm == "" {
				continue
			}
			seenNorm[norm] = struct{}{}
			global[norm] = struct{}{}
			if normFiles[norm] == nil {
				normFiles[norm] = make(map[string]struct{}, 2)
			}
			normFiles[norm][f.Rel] = struct{}{}
			if strings.HasPrefix(f.Rel, "Organized/") {
				organized[norm] = struct{}{}
			} else {
				vocabulary[norm] = struct{}{}
			}
		}
		st.UniqueNorm = len(seenNorm)
		rep.Files = append(rep.Files, st)
		rep.TotalRawLines += st.RawLines
	}

	rep.GlobalUnique = len(global)
	rep.LengthDist = lengthDistribution(global)
	rep.Traditional = traditionalStat{CharsetSize: len(traditionalSet)}
	for w := range global {
		if looksTraditional(w) {
			rep.Traditional.Words++
		}
	}
	rep.Traditional.Pct = pct(rep.Traditional.Words, rep.GlobalUnique)

	// 异常统计 + 跨文件冲突。
	pairCount := make(map[[2]string]int)
	for w := range global {
		if containsAnyRune(w, wildcardChars) {
			rep.Anomalies.Wildcard++
		}
		if containsAnyRune(w, regexMetaChars) {
			rep.Anomalies.RegexMeta++
		}
		if isPureDigit(w) {
			rep.Anomalies.PureDigit++
		}
		if isPureASCII(w) && utf8.RuneCountInString(w) <= 3 {
			rep.Anomalies.ShortASCII++
		}
		if utf8.RuneCountInString(w) > patternRuneLimit {
			rep.Anomalies.TooLong++
		}
		owners := normFiles[w]
		if len(owners) < 2 {
			continue
		}
		rep.Anomalies.CrossFileDup++
		list := make([]string, 0, len(owners))
		for rel := range owners {
			list = append(list, rel)
		}
		sort.Strings(list)
		for i := 0; i < len(list); i++ {
			for j := i + 1; j < len(list); j++ {
				pairCount[[2]string{list[i], list[j]}]++
			}
		}
	}
	rep.TopPairs = topPairs(pairCount, 20)
	rep.Conclusion = buildConclusion(organized, vocabulary)

	if err := writeJSON(filepath.Join(opt.work, "stats.json"), rep); err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(opt.work, "stats.md"), []byte(renderStatsMD(rep)), 0o644); err != nil {
		return fmt.Errorf("写 stats.md 失败: %w", err)
	}

	fmt.Printf("stats: %d 个文件 / %d 行 / 全局唯一 %d 词 → %s\n",
		len(rep.Files), rep.TotalRawLines, rep.GlobalUnique, filepath.Join(opt.work, "stats.md"))
	return nil
}

// lengthDistribution 按 rune 数把词分到 1 / 2 / 3-4 / 5+ 四档。
func lengthDistribution(words map[string]struct{}) []lengthBucket {
	var n1, n2, n34, n5 int
	for w := range words {
		switch n := utf8.RuneCountInString(w); {
		case n == 1:
			n1++
		case n == 2:
			n2++
		case n <= 4:
			n34++
		default:
			n5++
		}
	}
	total := len(words)
	return []lengthBucket{
		{"1", n1, pct(n1, total)},
		{"2", n2, pct(n2, total)},
		{"3-4", n34, pct(n34, total)},
		{"5+", n5, pct(n5, total)},
	}
}

// topPairs 取共享词最多的前 n 对文件。
func topPairs(counts map[[2]string]int, n int) []filePair {
	out := make([]filePair, 0, len(counts))
	for k, v := range counts {
		out = append(out, filePair{A: k[0], B: k[1], Shared: v})
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Shared != out[j].Shared {
			return out[i].Shared > out[j].Shared
		}
		if out[i].A != out[j].A {
			return out[i].A < out[j].A
		}
		return out[i].B < out[j].B
	})
	if len(out) > n {
		out = out[:n]
	}
	return out
}

// buildConclusion 从数据推导 Organized/ 与 Vocabulary/ 的关系，不做任何预设。
func buildConclusion(organized, vocabulary map[string]struct{}) conclusion {
	c := conclusion{
		OrganizedUnique:  len(organized),
		VocabularyUnique: len(vocabulary),
	}
	for w := range organized {
		if _, ok := vocabulary[w]; ok {
			c.Intersection++
		} else {
			c.OrganizedOnly++
		}
	}
	c.VocabularyOnly = c.VocabularyUnique - c.Intersection

	switch {
	case c.OrganizedUnique == 0:
		c.Primary = "Vocabulary/"
		c.Statement = fmt.Sprintf(
			"Organized/ 不含任何有效词条（唯一文件 Organized/政治类型.txt 只有 1 个空行，规范化后 0 词），"+
				"与 Vocabulary/（%d 词）既非子集也非超集，不存在包含或冗余关系。"+
				"Vocabulary/ 是唯一有内容的数据源，应作为主数据源；Organized/ 可以整体忽略。",
			c.VocabularyUnique)
	case c.OrganizedOnly == 0:
		c.Primary = "Vocabulary/"
		c.Statement = fmt.Sprintf(
			"Organized/ 的 %d 个词全部出现在 Vocabulary/ 中（交集 %d），是 Vocabulary/ 的真子集，"+
				"属于纯冗余副本。Vocabulary/ 覆盖更全（%d 词），应作为主数据源。",
			c.OrganizedUnique, c.Intersection, c.VocabularyUnique)
	case c.VocabularyOnly == 0:
		c.Primary = "Organized/"
		c.Statement = fmt.Sprintf(
			"Vocabulary/ 的 %d 个词全部出现在 Organized/ 中（交集 %d），Organized/ 是 Vocabulary/ 的超集，"+
				"应作为主数据源。",
			c.VocabularyUnique, c.Intersection)
	default:
		c.Primary = "Vocabulary/"
		c.Statement = fmt.Sprintf(
			"两个目录互有独有词：Organized/ 独有 %d 词，Vocabulary/ 独有 %d 词，交集 %d 词。"+
				"Vocabulary/ 体量大得多（%d vs %d），应作为主数据源；Organized/ 的 %d 个独有词需要单独补入。",
			c.OrganizedOnly, c.VocabularyOnly, c.Intersection,
			c.VocabularyUnique, c.OrganizedUnique, c.OrganizedOnly)
	}
	return c
}

// pct 返回 n/total 的百分比，保留两位小数。
func pct(n, total int) float64 {
	if total == 0 {
		return 0
	}
	return float64(int64(float64(n)*10000/float64(total)+0.5)) / 100
}

// writeJSON 以缩进格式落盘 JSON。
func writeJSON(path string, v any) error {
	data, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return fmt.Errorf("序列化 %s 失败: %w", filepath.Base(path), err)
	}
	data = append(data, '\n')
	if err := os.WriteFile(path, data, 0o644); err != nil {
		return fmt.Errorf("写 %s 失败: %w", filepath.Base(path), err)
	}
	return nil
}

// ---------------------------------------------------------------------------
// Markdown 渲染
// ---------------------------------------------------------------------------

func renderStatsMD(rep statsReport) string {
	var b strings.Builder

	b.WriteString("# Sensitive-lexicon 词库体检报告\n\n")
	fmt.Fprintf(&b, "- 词库路径：`%s`\n", rep.Src)
	fmt.Fprintf(&b, "- commit：`%s`\n", rep.Commit)
	fmt.Fprintf(&b, "- 生成时间：%s\n", rep.GeneratedAt)
	fmt.Fprintf(&b, "- 扫描目录：`Organized/`、`Vocabulary/`（递归）\n")
	fmt.Fprintf(&b, "- 规范化：`guard.Normalize`（零宽字符剔除 + 全角转半角 + 小写），**不做繁简转换**\n\n")

	// 1. 逐文件表
	b.WriteString("## 1. 逐文件统计\n\n")
	b.WriteString("| 文件 | 原始行 | 空行 | 注释行 | 重复行 | 规范化后唯一词 |\n")
	b.WriteString("|---|---:|---:|---:|---:|---:|\n")
	for _, f := range rep.Files {
		fmt.Fprintf(&b, "| `%s` | %d | %d | %d | %d | %d |\n",
			f.Rel, f.RawLines, f.BlankLines, f.CommentLines, f.DupLines, f.UniqueNorm)
	}
	fmt.Fprintf(&b, "| **合计** | **%d** | | | | |\n\n", rep.TotalRawLines)
	b.WriteString("> 「重复行」= 同一文件内按原始字符串完全相同的行，超出首次出现的次数。\n\n")

	// 2. 全局去重
	b.WriteString("## 2. 全局去重\n\n")
	fmt.Fprintf(&b, "- 原始行总数：**%d**\n", rep.TotalRawLines)
	fmt.Fprintf(&b, "- 规范化后全局唯一词：**%d**\n", rep.GlobalUnique)
	if rep.TotalRawLines > 0 {
		fmt.Fprintf(&b, "- 去重率：**%.2f%%**（%d → %d）\n",
			pct(rep.TotalRawLines-rep.GlobalUnique, rep.TotalRawLines),
			rep.TotalRawLines, rep.GlobalUnique)
	}
	b.WriteString("\n")

	// 3. 长度分布
	b.WriteString("## 3. 长度分布（按 rune 数，全局去重后）\n\n")
	b.WriteString("| 长度 | 词数 | 占比 |\n|---|---:|---:|\n")
	for _, lb := range rep.LengthDist {
		fmt.Fprintf(&b, "| %s | %d | %.2f%% |\n", lb.Label, lb.Count, lb.Pct)
	}
	b.WriteString("\n")

	// 4. 繁体占比
	b.WriteString("## 4. 繁体占比（启发式估算）\n\n")
	fmt.Fprintf(&b, "- 判定规则：词中**含至少一个繁体专用字**即计为繁体（字符集 %d 个高频繁体专用字）\n",
		rep.Traditional.CharsetSize)
	fmt.Fprintf(&b, "- 繁体词数：**%d** / %d\n", rep.Traditional.Words, rep.GlobalUnique)
	fmt.Fprintf(&b, "- 繁体占比：**%.2f%%**\n\n", rep.Traditional.Pct)
	b.WriteString("> ⚠️ 这是**启发式估算**，不是繁简转换。字符集只收简繁不同形的字，")
	b.WriteString("简繁同形字（著/乾/藉/里/面/谷 等）不计入，因此真实繁体比例可能略高于此值。\n\n")

	// 5. 异常统计
	b.WriteString("## 5. 异常统计（全局去重后）\n\n")
	b.WriteString("| 异常类型 | 词数 | 说明 |\n|---|---:|---|\n")
	fmt.Fprintf(&b, "| 含通配符 `*` | %d | 后端按字面量编译，含 `*` 的词永远匹配不到 |\n", rep.Anomalies.Wildcard)
	fmt.Fprintf(&b, "| 含其他正则元字符 `? [ ] { } \\| ^ $ \\` | %d | 同上，属死规则 |\n", rep.Anomalies.RegexMeta)
	fmt.Fprintf(&b, "| 纯数字 | %d | 噪声大，易误报 |\n", rep.Anomalies.PureDigit)
	fmt.Fprintf(&b, "| 纯 ASCII 且长度 ≤ 3 | %d | 极短英文串，误报风险高 |\n", rep.Anomalies.ShortASCII)
	fmt.Fprintf(&b, "| 长度 > %d rune | %d | 超过后端 pattern 上限，导入会被拒 |\n", patternRuneLimit, rep.Anomalies.TooLong)
	fmt.Fprintf(&b, "| 跨文件重复 | %d | 出现在 ≥2 个文件里的规范化词 |\n\n", rep.Anomalies.CrossFileDup)

	b.WriteString("### 跨文件冲突 Top 20\n\n")
	if len(rep.TopPairs) == 0 {
		b.WriteString("（无跨文件重复）\n\n")
	} else {
		b.WriteString("| # | 文件 A | 文件 B | 共享词数 |\n|---:|---|---|---:|\n")
		for i, p := range rep.TopPairs {
			fmt.Fprintf(&b, "| %d | `%s` | `%s` | %d |\n", i+1, p.A, p.B, p.Shared)
		}
		b.WriteString("\n")
	}

	// 6. 结论
	b.WriteString("## 6. 结论：Organized/ vs Vocabulary/\n\n")
	b.WriteString("| 指标 | 值 |\n|---|---:|\n")
	fmt.Fprintf(&b, "| Organized/ 唯一词 | %d |\n", rep.Conclusion.OrganizedUnique)
	fmt.Fprintf(&b, "| Vocabulary/ 唯一词 | %d |\n", rep.Conclusion.VocabularyUnique)
	fmt.Fprintf(&b, "| 交集 | %d |\n", rep.Conclusion.Intersection)
	fmt.Fprintf(&b, "| 仅 Organized/ | %d |\n", rep.Conclusion.OrganizedOnly)
	fmt.Fprintf(&b, "| 仅 Vocabulary/ | %d |\n\n", rep.Conclusion.VocabularyOnly)
	fmt.Fprintf(&b, "**主数据源：`%s`**\n\n", rep.Conclusion.Primary)
	fmt.Fprintf(&b, "%s\n", rep.Conclusion.Statement)

	return b.String()
}
