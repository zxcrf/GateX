//go:build unit

package main

import (
	"testing"

	"github.com/stretchr/testify/require"
)

// TestSourceDataLevelIsAlwaysOne: sourceFile.DataLevel() 恒为 1，与分类无关。
//
// 这条断言是 gatex_0022 迁移与 deploy/lexicon/README.md §3.5 的同一份契约：
// 内容合规词表不参与企业定密，只按 action 处置。这里遍历两个 profile 的每个
// 数据源文件，所以新增一个词表文件时不会漏掉。
func TestSourceDataLevelIsAlwaysOne(t *testing.T) {
	profiles := map[string]map[string][]sourceFile{
		"standard": standardFiles,
		"strict":   strictExtraFiles,
	}

	for profile, files := range profiles {
		for sourceID, list := range files {
			for _, f := range list {
				require.Equal(t, int16(1), f.DataLevel(),
					"%s/%s（分类 %q）是内容合规类，data_level 必须是 1", profile, sourceID, f.Category)
			}
		}
	}
}

// TestNoDataClassificationCategories: 数据定密类（pii / secret / classified /
// infra / general 及客户自定义业务分类）不经过词表工具，各自密级由规则本身决定。
// 若将来有人往 fileCategories 里加一个数据定密类，它会被当成内容合规类处理，
// 所以这里显式禁止。
func TestNoDataClassificationCategories(t *testing.T) {
	for _, category := range []string{"pii", "secret", "classified", "infra", "general"} {
		for name, spec := range fileCategories {
			require.NotEqual(t, category, spec.Category,
				"数据定密类 %q 不该出现在词表分类表里（%s）", category, name)
		}
	}
}

// TestPriorityAndRiskRankUnchanged: priority 管的是同一条词被多个源命中时谁胜出，
// RiskRank 管的是跨源去重的风险序，两者与密级无关，本次解耦不该动它们。
//
// 分类表只剩 fileCategories 这一处索引（clean 路径用），build 路径的
// categoryRiskRank 与 sourceFile.Priority 各自独立，所以两边都钉住。
// content_abuse 只作为数据源文件的分类出现（ldnoobw/zh.txt），不在
// fileCategories 里，由 TestSourceFilePriorityUnchanged 覆盖。
func TestPriorityAndRiskRankUnchanged(t *testing.T) {
	want := map[string]struct {
		priority int16
		riskRank int
	}{
		"content_politics": {10, 1},
		"content_violence": {10, 1},
		"content_illegal":  {10, 1},
		"content_porn":     {20, 2},
		"content_ad":       {30, 3},
		"content_other":    {30, 3},
	}

	seen := make(map[string]struct{}, len(want))
	for name, spec := range fileCategories {
		w, ok := want[spec.Category]
		require.True(t, ok, "分类 %q（%s）没有登记期望值", spec.Category, name)
		require.Equal(t, w.priority, spec.Priority, "分类 %q 的 priority 不该变", spec.Category)
		require.Equal(t, w.riskRank, spec.RiskRank, "分类 %q 的 RiskRank 不该变", spec.Category)
		seen[spec.Category] = struct{}{}
	}
	// 兜底分类不在 fileCategories 里，单独钉住。
	require.Equal(t, int16(30), specOther.Priority)
	require.Equal(t, 3, specOther.RiskRank)
	seen[specOther.Category] = struct{}{}

	require.Len(t, seen, len(want), "每个分类都必须被 fileCategories 覆盖到")
}

// TestSourceFilePriorityUnchanged: build 路径的跨源去重读的是 sourceFile.Priority，
// 不经过 categorySpec，所以单独钉住。
func TestSourceFilePriorityUnchanged(t *testing.T) {
	want := map[string]int16{
		"content_politics": 10,
		"content_violence": 10,
		"content_illegal":  10,
		"prompt_injection": 5,
		"content_porn":     20,
		"content_abuse_en": 30,
		"content_abuse":    30,
		"content_ad":       30,
		"content_other":    30,
	}

	profiles := map[string]map[string][]sourceFile{
		"standard": standardFiles,
		"strict":   strictExtraFiles,
	}

	seen := make(map[string]struct{}, len(want))
	for profile, files := range profiles {
		for sourceID, list := range files {
			for _, f := range list {
				p, ok := want[f.Category]
				require.True(t, ok, "%s/%s 的分类 %q 没有登记期望 priority", profile, sourceID, f.Category)
				require.Equal(t, p, f.Priority, "%s/%s 的 priority 不该变", profile, sourceID)
				seen[f.Category] = struct{}{}
			}
		}
	}
	require.Len(t, seen, len(want), "每个分类都必须被某个数据源文件覆盖到")
}

// TestCategoryOfFallsBackToOther: 未登记的词库文件按 content_other 处理。
//
// en.txt 与 prompt_injection.go 都不在 fileCategories 里，clean 路径因此回落到
// content_other——这正是它们不需要各自 spec 的原因。
func TestCategoryOfFallsBackToOther(t *testing.T) {
	require.Equal(t, specOther, categoryOf("no_such_file.txt"))
	require.Equal(t, specOther, categoryOf("data/en.txt"))
	require.Equal(t, specOther, categoryOf("prompt_injection.go"))
}
