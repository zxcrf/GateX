package main

// en_stoplist.go 实现 build 子命令的「领域停用词表」（domain stoplist）。
//
// 原理：**GateX 自己的代码和文档写过的英文词，对 GateX 而言就不是脏词。**
// 英文脏词表（LDNOOBW data/en.txt）是抓取来的多语混排清单，混进了大量
// 普通技术词汇——进程状态、故障描述、安全术语、CSP 字段名之类——在代码、
// 日志、技术文档里必然误报。
//
// 停用词表从产品自身的文本里采集，而不是从验证集里挑词——因此可复现、
// 不构成对留出集的过拟合。只作用于 content_abuse_en 分类。

import (
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"
)

// enStoplistExts 是参与采集的文件扩展名。
var enStoplistExts = map[string]struct{}{
	".go": {}, ".ts": {}, ".vue": {}, ".js": {}, ".md": {}, ".sql": {},
	".yaml": {}, ".yml": {}, ".json": {}, ".sh": {}, ".css": {}, ".html": {},
}

// enStoplistSkipDirs 是采集时整棵跳过的目录名。
var enStoplistSkipDirs = map[string]struct{}{
	".git": {}, "node_modules": {}, "dist": {}, ".slim": {}, "vendor": {},
}

// enStoplistTokenRe 是英文词元提取正则：首字符必须是字母，总长 ≥ 3。
var enStoplistTokenRe = regexp.MustCompile(`[A-Za-z][A-Za-z'-]{2,}`)

// enStoplistSuffixes 是词干剥离用的后缀表，长后缀排在短后缀之前。
var enStoplistSuffixes = []string{
	"ings", "ing", "ers", "er", "ies", "ied", "es", "ed", "s", "ly", "ness", "ment",
}

// enStoplist 是一次采集的统计结果，直接写进 MANIFEST 的 en_stoplist 对象。
type enStoplist struct {
	Dir           string `json:"dir"`
	FilesScanned  int    `json:"files_scanned"`
	DistinctWords int    `json:"distinct_words"`
	// Dropped 是**去重后**被丢弃的规则数：同一个词在多个英文数据源里重复出现，
	// 只算一条，与 rules.jsonl 的减少量对得上。
	Dropped int `json:"dropped"`

	// vocab 是采集到的英文词集合，不参与 JSON 序列化。
	vocab map[string]struct{}
	// dropped 是已计入 Dropped 的规范化词，用于跨数据源去重计数。
	dropped map[string]struct{}
}

// harvestEnglishVocabulary 递归遍历 dir，采集英文词元。
//
// 返回词集合与扫描到的文件数。目录不可读直接报错——静默降级会让
// MANIFEST 里的统计看起来正常而实际没过滤。
func harvestEnglishVocabulary(dir string) (map[string]struct{}, int, error) {
	vocab := make(map[string]struct{}, 1<<17)
	files := 0

	err := filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			if path == dir {
				return nil
			}
			if _, skip := enStoplistSkipDirs[d.Name()]; skip {
				return fs.SkipDir
			}
			return nil
		}
		if _, ok := enStoplistExts[strings.ToLower(filepath.Ext(path))]; !ok {
			return nil
		}
		data, rerr := os.ReadFile(path)
		if rerr != nil {
			return fmt.Errorf("读取采集文件失败 %s: %w", path, rerr)
		}
		files++
		for _, tok := range enStoplistTokenRe.FindAll(data, -1) {
			vocab[strings.ToLower(string(tok))] = struct{}{}
		}
		return nil
	})
	if err != nil {
		return nil, 0, fmt.Errorf("采集英文停用词失败 %s: %w", dir, err)
	}
	return vocab, files, nil
}

// wordStems 返回 w 的全部词干候选。
//
// 规则：w 本身；剥掉 enStoplistSuffixes 中任一后缀且剩余 ≥ 3 字符时的剩余部分；
// 以 ies / ied 结尾且长度 > 4 时，额外把词尾还原成 y（running → run 由 ing 覆盖，
// walked → walk 由 ed 覆盖，stories → story 由 ies 覆盖）。
func wordStems(w string) []string {
	stems := make([]string, 0, len(enStoplistSuffixes)+2)
	stems = append(stems, w)
	for _, suf := range enStoplistSuffixes {
		if !strings.HasSuffix(w, suf) {
			continue
		}
		rest := w[:len(w)-len(suf)]
		if len(rest) >= 3 {
			stems = append(stems, rest)
		}
	}
	if len(w) > 4 && (strings.HasSuffix(w, "ies") || strings.HasSuffix(w, "ied")) {
		stems = append(stems, w[:len(w)-3]+"y")
	}
	return stems
}

// inStoplist 报告 w 的任一 stem 是否出现在采集词表里。
func (s *enStoplist) inStoplist(w string) bool {
	if s == nil || len(s.vocab) == 0 {
		return false
	}
	for _, stem := range wordStems(w) {
		if _, hit := s.vocab[stem]; hit {
			return true
		}
	}
	return false
}

// drop 记一条被停用词表丢弃的规范化词，同词只计一次。
func (s *enStoplist) drop(norm string) {
	if _, dup := s.dropped[norm]; dup {
		return
	}
	s.dropped[norm] = struct{}{}
	s.Dropped = len(s.dropped)
}

// applyEnStoplist 丢弃命中领域停用词表的 content_abuse_en 规则。
//
// 只动英文脏词分类：中文词条、非法域名、提示注入短语一律不碰。
// stop 为 nil 时原样返回（过滤关闭）。
func applyEnStoplist(rules []BuiltRule, stop *enStoplist) []BuiltRule {
	if stop == nil {
		return rules
	}
	out := make([]BuiltRule, 0, len(rules))
	for _, r := range rules {
		if r.Category == "content_abuse_en" && stop.inStoplist(r.Pattern) {
			stop.drop(r.Pattern)
			continue
		}
		out = append(out, r)
	}
	return out
}

// newEnStoplist 采集 dir 并返回停用词表。dir 为空时返回 nil（过滤关闭）。
func newEnStoplist(dir string) (*enStoplist, error) {
	if dir == "" {
		return nil, nil
	}
	vocab, files, err := harvestEnglishVocabulary(dir)
	if err != nil {
		return nil, err
	}
	return &enStoplist{
		Dir:           dir,
		FilesScanned:  files,
		DistinctWords: len(vocab),
		vocab:         vocab,
		dropped:       make(map[string]struct{}, 128),
	}, nil
}
