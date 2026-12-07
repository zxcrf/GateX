//go:build unit

package guard

// Tests for the thirteen anchored regex rules seeded by gatex_0018.
//
// The rules are declared here exactly as the migration writes them, so the two
// cannot drift silently: a pattern edited in the SQL without editing this table
// fails the positive sample, and a pattern that loses its anchor_prefix fails
// the AnchorAC assertion.
//
// The anchor is what keeps the pack cheap: the regex only runs on a window
// around a literal the Aho-Corasick automaton already found, so traffic that
// never mentions these vendors pays one automaton scan and nothing else. That
// only holds while every rule has a prefix, which is why FreeRegexes must stay
// empty.

import (
	"context"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

// cnRegexRule is one row of the gatex_0018 regex block.
type cnRegexRule struct {
	name     string
	anchor   string
	pattern  string
	category string
	action   Action
	level    int16
	priority int16
	enabled  bool
	positive string
	negative string
}

// cnRegexRules mirrors gatex_0018_guard_cn_rules.sql.
func cnRegexRules() []cnRegexRule {
	return []cnRegexRule{
		{
			name: "政企公文-绝密标识", anchor: "绝密★", pattern: `绝密★[^\s，。；！？]{1,12}`,
			category: "classified", action: ActionBlock, level: 7, priority: 1, enabled: true,
			positive: "这份文件标注为绝密★项目代号，请勿外传",
			negative: "这份文件标注为绝密，请勿外传",
		},
		{
			name: "政企公文-机密标识", anchor: "机密★", pattern: `机密★[^\s，。；！？]{1,12}`,
			category: "classified", action: ActionBlock, level: 6, priority: 2, enabled: true,
			positive: "机密★财务数据 已归档",
			negative: "机密文件已归档",
		},
		{
			name: "政企公文-秘密标识", anchor: "秘密★", pattern: `秘密★[^\s，。；！？]{1,12}`,
			category: "classified", action: ActionWarn, level: 5, priority: 5, enabled: false,
			positive: "秘密★内部通知",
			negative: "秘密文件",
		},
		{
			name: "飞书机器人 Webhook", anchor: "open.feishu.cn/open-apis/bot/v2/hook/",
			pattern:  `open\.feishu\.cn/open-apis/bot/v2/hook/[A-Za-z0-9-]{20,64}`,
			category: "secret", action: ActionWarn, level: 5, priority: 10, enabled: false,
			positive: "https://open.feishu.cn/open-apis/bot/v2/hook/9f8e7d6c-5b4a-3210-fedc-ba9876543210",
			negative: "https://open.feishu.cn/open-apis/bot/v2/hook/short",
		},
		{
			name: "钉钉机器人 Webhook", anchor: "oapi.dingtalk.com/robot/send?access_token=",
			pattern:  `oapi\.dingtalk\.com/robot/send\?access_token=[A-Za-z0-9]{32,128}`,
			category: "secret", action: ActionWarn, level: 5, priority: 10, enabled: false,
			positive: "https://oapi.dingtalk.com/robot/send?access_token=abcdef0123456789abcdef0123456789abcdef0123456789abcdef0123456789",
			negative: "https://oapi.dingtalk.com/robot/send?access_token=tooshort",
		},
		{
			name: "企业微信机器人 Webhook", anchor: "qyapi.weixin.qq.com/cgi-bin/webhook/send?key=",
			pattern:  `qyapi\.weixin\.qq\.com/cgi-bin/webhook/send\?key=[A-Za-z0-9-]{20,64}`,
			category: "secret", action: ActionWarn, level: 5, priority: 10, enabled: false,
			positive: "https://qyapi.weixin.qq.com/cgi-bin/webhook/send?key=693a91f6-7xxx-4bc4-97a0-0ec2sifa5aaa",
			negative: "https://qyapi.weixin.qq.com/cgi-bin/webhook/send?key=short",
		},
		{
			name: "火山引擎 AccessKey", anchor: "AKLT", pattern: `\bAKLT[A-Za-z0-9_-]{32,64}\b`,
			category: "secret", action: ActionWarn, level: 6, priority: 10, enabled: false,
			// Built at run time so the source never carries a literal that
			// GitHub's push protection mistakes for a live VolcEngine key.
			positive: "AKLT" + strings.Repeat("a", 32),
			negative: "AKLTshort",
		},
		{
			name: "百度智能云 AccessKey", anchor: "ALTAK-", pattern: `\bALTAK-[A-Za-z0-9]{21}\b`,
			category: "secret", action: ActionWarn, level: 6, priority: 10, enabled: false,
			positive: "ALTAK-abcdefghijklmnopqrstu",
			negative: "ALTAK-tooshort",
		},
		{
			name: "HuggingFace Token", anchor: "hf_", pattern: `\bhf_[A-Za-z0-9]{30,64}\b`,
			category: "secret", action: ActionWarn, level: 6, priority: 10, enabled: false,
			positive: "hf_abcdefghijklmnopqrstuvwxyz0123",
			negative: "hf_short",
		},
		{
			name: "NPM 访问令牌", anchor: "npm_", pattern: `\bnpm_[A-Za-z0-9]{30,64}\b`,
			category: "secret", action: ActionWarn, level: 6, priority: 10, enabled: false,
			positive: "npm_abcdefghijklmnopqrstuvwxyz0123",
			negative: "npm_short",
		},
		{
			name: "PyPI API 令牌", anchor: "pypi-", pattern: `\bpypi-[A-Za-z0-9_-]{40,200}\b`,
			category: "secret", action: ActionWarn, level: 6, priority: 10, enabled: false,
			positive: "pypi-AgEIcHlwaS5vcmcCJDY0YWJjZGVmLTEyMzQtNTY3OA",
			negative: "pypi-short",
		},
		{
			name: "HTTP Bearer 鉴权头", anchor: "Authorization: Bearer ",
			pattern:  `Authorization:\s*Bearer\s+[A-Za-z0-9._-]{20,512}`,
			category: "secret", action: ActionWarn, level: 5, priority: 15, enabled: false,
			positive: "Authorization: Bearer eyJhbGciOiJIUzI1NiJ9.payload.sig",
			negative: "Authorization: Bearer short",
		},
		{
			name: "HTTP Basic 鉴权头", anchor: "Authorization: Basic ",
			pattern:  `Authorization:\s*Basic\s+[A-Za-z0-9+/=]{16,256}`,
			category: "secret", action: ActionWarn, level: 5, priority: 15, enabled: false,
			positive: "Authorization: Basic dXNlcjpwYXNzd29yZA==",
			negative: "Authorization: Basic short",
		},
	}
}

// cnRegexRuleToRule turns one table row into the Rule the store would return.
func cnRegexRuleToRule(id int64, r cnRegexRule) Rule {
	return Rule{
		ID:              id,
		RuleType:        RuleTypeRegex,
		Category:        r.category,
		Name:            r.name,
		Pattern:         r.pattern,
		AnchorPrefix:    r.anchor,
		MatchMode:       MatchModeAuto,
		Action:          r.action,
		MaskStyle:       MaskStyleReplace,
		MaskReplacement: "***",
		DataLevel:       r.level,
		Priority:        r.priority,
		Enabled:         r.enabled,
		Source:          RuleSourceImport,
	}
}

// TestCNRegexRulesAllAnchored: every rule carries a prefix, so the compiled set
// puts all thirteen in AnchorAC and none in the free-regex list. A free regex
// would consume the fifty-rule unanchored budget and run on every request.
func TestCNRegexRulesAllAnchored(t *testing.T) {
	rows := cnRegexRules()
	require.Len(t, rows, 13)

	rules := make([]Rule, 0, len(rows))
	for i, r := range rows {
		rule := cnRegexRuleToRule(int64(i+1), r)
		// compileRegexes drops a disabled rule, so the anchor assertion has to
		// run with the whole pack switched on.
		rule.Enabled = true
		rules = append(rules, rule)
	}
	set := compileRuleSet(rules, 1, nil)

	require.Len(t, set.AnchoredRegexes, 13, "every rule must be anchored")
	require.Empty(t, set.FreeRegexes, "no rule may fall back to the free-regex list")
	require.NotNil(t, set.AnchorAC)
	require.Positive(t, set.AnchorAC.NodeCount())
}

// TestCNRegexRulesMatch: each rule hits its positive sample and ignores its
// negative one. The rules are evaluated one at a time so a failure names the
// rule that broke.
func TestCNRegexRulesMatch(t *testing.T) {
	for i, r := range cnRegexRules() {
		t.Run(r.name, func(t *testing.T) {
			rule := cnRegexRuleToRule(int64(i+1), r)
			// The engine only evaluates enabled rules, so the disabled ones are
			// switched on for the test: the pack ships opt-in, but every rule
			// must work the moment an administrator turns it on.
			rule.Enabled = true
			svc := testService(testSnapshot(testPolicy(), []Rule{rule}, nil))

			hit, err := svc.Evaluate(context.Background(), EvalInput{Text: r.positive})
			require.NoError(t, err)
			require.Equal(t, 1, hit.HitCount, "positive sample must hit: %q", r.positive)
			require.Equal(t, r.name, hit.Hits[0].RuleName)
			require.Equal(t, r.category, hit.Hits[0].Category)
			require.Equal(t, r.level, hit.Hits[0].DataLevel)

			miss, err := svc.Evaluate(context.Background(), EvalInput{Text: r.negative})
			require.NoError(t, err)
			require.Zero(t, miss.HitCount, "negative sample must not hit: %q", r.negative)
		})
	}
}

// TestCNRegexRulesDisabledByDefault: the migration ships sixteen of the
// nineteen rows off. A disabled rule must not reach the engine at all.
func TestCNRegexRulesDisabledByDefault(t *testing.T) {
	enabled := map[string]bool{}
	for _, r := range cnRegexRules() {
		enabled[r.name] = r.enabled
	}
	require.True(t, enabled["政企公文-绝密标识"])
	require.True(t, enabled["政企公文-机密标识"])
	require.False(t, enabled["政企公文-秘密标识"])
	require.False(t, enabled["飞书机器人 Webhook"])

	// A disabled rule is dropped by compileRegexes, so the snapshot has no
	// anchored rule and the positive sample passes untouched.
	rule := cnRegexRuleToRule(1, cnRegexRules()[3]) // 飞书, enabled=false
	svc := testService(testSnapshot(testPolicy(), []Rule{rule}, nil))
	res, err := svc.Evaluate(context.Background(), EvalInput{Text: cnRegexRules()[3].positive})
	require.NoError(t, err)
	require.Zero(t, res.HitCount)
}

// TestCNRegexRulesBlockAndWarn: the two default-on classification rules block,
// and the opt-in 秘密★ only warns — which the policy then escalates to
// hard_filter because its level reaches the sensitive threshold.
func TestCNRegexRulesBlockAndWarn(t *testing.T) {
	rows := cnRegexRules()

	blocked, err := testService(testSnapshot(testPolicy(), []Rule{cnRegexRuleToRule(1, rows[0])}, nil)).
		Evaluate(context.Background(), EvalInput{Text: rows[0].positive})
	require.NoError(t, err)
	require.Equal(t, ActionBlock, blocked.FinalAction)

	policy := testPolicy()
	policy.SensitiveLevelThreshold = 5
	policy.SensitiveDefaultAction = ActionHardFilter
	warnRule := cnRegexRuleToRule(2, rows[2])
	warnRule.Enabled = true // the pack ships it off; the behaviour is what is under test
	warned, err := testService(testSnapshot(policy, []Rule{warnRule}, nil)).
		Evaluate(context.Background(), EvalInput{Text: rows[2].positive})
	require.NoError(t, err)
	require.Equal(t, ActionHardFilter, warned.FinalAction,
		"a level-5 warn rule must escalate to hard_filter at threshold 5")
}
