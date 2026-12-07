package main

// 本文件是「离线引擎」接缝：不碰数据库、不碰 Redis，把清洗后的规则直接装进
// guard 引擎跑 Evaluate。
//
// 为什么不能直接调 guard 的编译函数：compileRuleSet 是未导出的
// （backend/internal/gatex/guard/runtime.go:396），包外无法调用。红线要求
// 不改 GateX 业务代码，所以这里按 runtime.go:396-493 的关键词/白名单/内置
// 三段逐行镜像一份，其余（AC 构建、Evaluate、命中仲裁、白名单覆盖）全部走
// 真实实现。镜像的只有「分桶 + 建表」这一步，检测逻辑零复制。

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/gatex/guard"
)

// guard 包把 acOutputKind 定义成未导出类型（ac.go:12），但 ACEntry.Kind 字段
// 是导出的，未命名常量可以赋给它。这两个常量镜像 ac.go:15-16。
const (
	acKindKeyword   = 1 // acOutKeyword
	acKindWhitelist = 2 // acOutWhitelist
)

// offlineEngine 是一次性构建好的离线引擎。
type offlineEngine struct {
	svc *guard.Service
	set *guard.CompiledRuleSet
	// BuildMS 是镜像 compileRuleSet 那一步的墙钟耗时。
	BuildMS int64
}

// newOfflineEngine 用规则集构建一个不依赖任何外部服务的引擎。
//
// rules 是关键词规则，whitelists 是白名单规则（RuleType=whitelist），
// withBuiltins 决定是否挂上迁移里种下的 6 个内置 PII/密钥识别器。
func newOfflineEngine(rules, whitelists []guard.Rule, withBuiltins bool) *offlineEngine {
	started := time.Now()

	set := &guard.CompiledRuleSet{
		SnapshotVersion: 1,
		RuleCount:       len(rules) + len(whitelists),
		Builtins:        make(map[guard.DetectorCode]guard.Rule),
	}
	set.Keywords = append(set.Keywords, rules...)
	set.Whitelists = append(set.Whitelists, whitelists...)
	if withBuiltins {
		for _, r := range builtinRules() {
			set.Builtins[r.DetectorCode] = r
		}
		set.RuleCount += len(set.Builtins)
	}

	// NormAC 同时装关键词和白名单，靠 Kind 区分；RuleIdx 是各自切片内的下标，
	// 两个下标空间互不相干（engine.go:263-277 按 Kind 分别取 Keywords/Whitelists）。
	entries := make([]guard.ACEntry, 0, len(set.Keywords)+len(set.Whitelists))
	for i := range set.Keywords {
		entries = append(entries, guard.ACEntry{
			Kind:    acKindKeyword,
			RuleIdx: uint32(i),
			Pattern: guard.NormalizePattern(set.Keywords[i].RuleType, set.Keywords[i].Pattern),
		})
	}
	for i := range set.Whitelists {
		entries = append(entries, guard.ACEntry{
			Kind:    acKindWhitelist,
			RuleIdx: uint32(i),
			Pattern: guard.NormalizePattern(set.Whitelists[i].RuleType, set.Whitelists[i].Pattern),
		})
	}
	set.NormAC = guard.BuildAC(entries)
	// 没有 regex 规则，AnchorAC 建成空自动机，保持与生产快照同形状。
	set.AnchorAC = guard.BuildAC(nil)
	set.ACNodes = set.NormAC.NodeCount() + set.AnchorAC.NodeCount()
	set.BuildMS = time.Since(started).Milliseconds()

	svc := guard.NewService(nil, nil, nil)
	svc.SetSnapshotForTest(&guard.CompiledSnapshot{
		Policy:      offlinePolicy(),
		KeyPolicies: nil,
		Rules:       set,
		LoadedAt:    time.Now(),
	})
	return &offlineEngine{svc: svc, set: set, BuildMS: set.BuildMS}
}

// offlinePolicy 是一个「只做检测、不做分级拦截」的策略：阈值顶到 7，
// 默认动作 allow，这样 final_action 只由显式命中决定，便于统计误报。
func offlinePolicy() guard.Policy {
	return guard.Policy{
		Enabled:                 true,
		FailMode:                guard.FailModeOpen,
		SensitiveLevelThreshold: 7,
		SensitiveDefaultAction:  guard.ActionAllow,
		PIIEnabled:              true,
		PolicyVersion:           1,
		ActiveSnapshotVersion:   1,
	}
}

// builtinRules 镜像 migrations/gatex_0017_guard_security.sql:173-181 种下的 6 行。
func builtinRules() []guard.Rule {
	type seed struct {
		category string
		name     string
		code     guard.DetectorCode
		action   guard.Action
		mask     guard.MaskStyle
		level    int16
		priority int16
	}
	seeds := []seed{
		{"pii", "中国大陆手机号", guard.DetectorCodePhoneCN, guard.ActionMask, guard.MaskStyleKeep34, 4, 10},
		{"pii", "18位身份证号", guard.DetectorCodeIDCardCN, guard.ActionMask, guard.MaskStyleReplace, 5, 10},
		{"pii", "银行卡号", guard.DetectorCodeBankCard, guard.ActionMask, guard.MaskStyleKeepLast4, 5, 10},
		{"pii", "电子邮箱", guard.DetectorCodeEmail, guard.ActionWarn, guard.MaskStyleKeepDomain, 3, 20},
		{"secret", "私钥块(PEM)", guard.DetectorCodePrivateKey, guard.ActionBlock, guard.MaskStyleReplace, 7, 1},
		{"secret", "云/AI平台AK-SK", guard.DetectorCodeCloudAKSK, guard.ActionBlock, guard.MaskStyleReplace, 7, 1},
	}
	out := make([]guard.Rule, 0, len(seeds))
	for i, s := range seeds {
		out = append(out, guard.Rule{
			ID:           int64(i + 1),
			RuleType:     guard.RuleTypeBuiltin,
			Category:     s.category,
			Name:         s.name,
			DetectorCode: s.code,
			MatchMode:    guard.MatchModeAuto,
			Action:       s.action,
			MaskStyle:    s.mask,
			DataLevel:    s.level,
			Priority:     s.priority,
			Enabled:      true,
			Source:       guard.RuleSourceBuiltin,
		})
	}
	return out
}

// evaluate 跑一次检测。
func (e *offlineEngine) evaluate(text string) (guard.EvalResult, error) {
	return e.svc.Evaluate(context.Background(), guard.EvalInput{Text: text})
}

// ---------------------------------------------------------------------------
// 清洗产物读写
// ---------------------------------------------------------------------------

// cleanedPath 是清洗产物的固定位置。
func cleanedPath(work string) string { return filepath.Join(work, "cleaned.jsonl") }

// loadCleaned 读回清洗产物。
func loadCleaned(work string) ([]CleanedRule, error) {
	f, err := os.Open(cleanedPath(work))
	if err != nil {
		return nil, fmt.Errorf("打开清洗产物失败（先跑 clean）: %w", err)
	}
	defer f.Close()

	var out []CleanedRule
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 0, 64*1024), 4*1024*1024)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" {
			continue
		}
		var r CleanedRule
		if err := json.Unmarshal([]byte(line), &r); err != nil {
			return nil, fmt.Errorf("解析清洗产物失败: %w", err)
		}
		out = append(out, r)
	}
	if err := sc.Err(); err != nil {
		return nil, err
	}
	if len(out) == 0 {
		return nil, fmt.Errorf("清洗产物为空: %s", cleanedPath(work))
	}
	return out, nil
}

// toGuardRules 把清洗产物转成引擎规则。
func toGuardRules(rows []CleanedRule) []guard.Rule {
	out := make([]guard.Rule, 0, len(rows))
	for i, r := range rows {
		out = append(out, guard.Rule{
			ID:        int64(i + 1),
			RuleType:  guard.RuleTypeKeyword,
			Category:  r.Category,
			Name:      r.Name,
			Pattern:   r.Pattern,
			MatchMode: guard.MatchModeAuto,
			Action:    guard.ActionShadow,
			MaskStyle: guard.MaskStyleReplace,
			DataLevel: r.DataLevel,
			Priority:  r.Priority,
			Enabled:   true,
			Source:    guard.RuleSourceImport,
		})
	}
	return out
}

// loadWhitelist 读白名单词表（每行一个词，# 开头为注释）。
func loadWhitelist(path string) ([]guard.Rule, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()

	var out []guard.Rule
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 0, 64*1024), 1024*1024)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		out = append(out, guard.Rule{
			ID:        int64(len(out) + 1),
			RuleType:  guard.RuleTypeWhitelist,
			Category:  "whitelist",
			Name:      line,
			Pattern:   line,
			MatchMode: guard.MatchModeAuto,
			Action:    guard.ActionAllow,
			MaskStyle: guard.MaskStyleReplace,
			DataLevel: 1,
			Priority:  1,
			Enabled:   true,
			Source:    guard.RuleSourceManual,
		})
	}
	return out, sc.Err()
}
