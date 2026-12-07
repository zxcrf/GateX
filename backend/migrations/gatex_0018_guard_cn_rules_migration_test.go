//go:build unit

package migrations

import (
	"regexp"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

// readGuardCNRulesMigration loads the mainland-China rule pack once per test.
func readGuardCNRulesMigration(t *testing.T) string {
	t.Helper()

	content, err := FS.ReadFile("gatex_0018_guard_cn_rules.sql")
	require.NoError(t, err)

	return string(content)
}

// guardCNQuotedLiteral matches one single-quoted SQL literal. The seeded
// patterns and anchors contain no single quote, so the literals of a VALUES row
// map one-to-one onto its quoted columns.
var guardCNQuotedLiteral = regexp.MustCompile(`'([^']*)'`)

// guardCNRegexRow is one row of the regex block, as written in the SQL.
type guardCNRegexRow struct {
	name    string
	pattern string
	anchor  string
	enabled bool
}

// parseGuardCNRegexRows extracts the regex rows from the VALUES block. Column
// order: rule_type, category, name, pattern, anchor_prefix, match_mode, action,
// mask_style, mask_replacement, data_level, priority, enabled, source.
func parseGuardCNRegexRows(t *testing.T, sql string) []guardCNRegexRow {
	t.Helper()

	var rows []guardCNRegexRow
	for _, line := range strings.Split(sql, "\n") {
		trimmed := strings.TrimSpace(line)
		if !strings.HasPrefix(trimmed, "('regex',") {
			continue
		}

		literals := guardCNQuotedLiteral.FindAllStringSubmatch(trimmed, -1)
		require.Len(t, literals, 10, "unexpected column count in row %s", trimmed)

		rows = append(rows, guardCNRegexRow{
			name:    literals[2][1],
			pattern: literals[3][1],
			anchor:  literals[4][1],
			enabled: strings.Contains(trimmed, " TRUE,"),
		})
	}

	return rows
}

// parseGuardCNBuiltinRows maps detector_code to the seeded enabled flag. Column
// order: rule_type, category, name, detector_code, action, mask_style,
// data_level, priority, enabled, source.
func parseGuardCNBuiltinRows(t *testing.T, sql string) map[string]bool {
	t.Helper()

	rows := make(map[string]bool)
	for _, line := range strings.Split(sql, "\n") {
		trimmed := strings.TrimSpace(line)
		if !strings.HasPrefix(trimmed, "('builtin',") {
			continue
		}

		literals := guardCNQuotedLiteral.FindAllStringSubmatch(trimmed, -1)
		require.Len(t, literals, 7, "unexpected column count in row %s", trimmed)
		require.Equal(t, "builtin", literals[0][1], "row %s", trimmed)

		rows[literals[3][1]] = strings.Contains(trimmed, " TRUE,")
	}

	return rows
}

func TestMigration0018SeedsAllNineteenRules(t *testing.T) {
	sql := readGuardCNRulesMigration(t)

	names := []string{
		// Six builtin recognisers.
		"统一社会信用代码",
		"JWT 令牌",
		"数据库/中间件连接串",
		"内网 IPv4 地址",
		"中国大陆车牌号",
		"中国护照/港澳台通行证",
		// Thirteen anchored regex rules.
		"政企公文-绝密标识",
		"政企公文-机密标识",
		"政企公文-秘密标识",
		"飞书机器人 Webhook",
		"钉钉机器人 Webhook",
		"企业微信机器人 Webhook",
		"火山引擎 AccessKey",
		"百度智能云 AccessKey",
		"HuggingFace Token",
		"NPM 访问令牌",
		"PyPI API 令牌",
		"HTTP Bearer 鉴权头",
		"HTTP Basic 鉴权头",
	}
	require.Len(t, names, 19)

	for _, name := range names {
		require.Equal(t, 1, strings.Count(sql, name), "rule %s must be seeded exactly once", name)
	}

	require.Len(t, parseGuardCNBuiltinRows(t, sql), 6)
	require.Len(t, parseGuardCNRegexRows(t, sql), 13)
}

func TestMigration0018SeedsBuiltinDetectors(t *testing.T) {
	sql := readGuardCNRulesMigration(t)

	rows := parseGuardCNBuiltinRows(t, sql)
	require.Len(t, rows, 6)

	// Only the checksummed credit code is safe to enable by default.
	require.True(t, rows["uscc_cn"])
	for _, code := range []string{"jwt_token", "db_conn_uri", "internal_ip", "cn_plate", "cn_travel_id"} {
		enabled, ok := rows[code]
		require.True(t, ok, "detector %s must be seeded", code)
		require.False(t, enabled, "detector %s must be opt-in", code)
	}

	// A builtin row carries no pattern and must declare source = 'builtin'.
	require.Contains(t, sql, "ON CONFLICT (detector_code) WHERE rule_type = 'builtin' DO NOTHING")
}

func TestMigration0018EnablesOnlyTheSafeRegexRules(t *testing.T) {
	sql := readGuardCNRulesMigration(t)

	rows := parseGuardCNRegexRows(t, sql)
	require.Len(t, rows, 13)

	enabled := make(map[string]bool, len(rows))
	for _, row := range rows {
		enabled[row.name] = row.enabled
	}

	// The two explicit classification markers are the only regex rules that
	// ship enabled; 秘密★ is the weaker marker and stays opt-in.
	require.True(t, enabled["政企公文-绝密标识"])
	require.True(t, enabled["政企公文-机密标识"])
	require.False(t, enabled["政企公文-秘密标识"])

	var enabledCount int
	for _, row := range rows {
		if row.enabled {
			enabledCount++
		}
	}
	require.Equal(t, 2, enabledCount, "only 绝密★ and 机密★ ship enabled")

	// Three of the nineteen rows are enabled in total: uscc_cn plus the two
	// classification markers.
	builtin := parseGuardCNBuiltinRows(t, sql)
	var totalEnabled int
	for _, on := range builtin {
		if on {
			totalEnabled++
		}
	}
	require.Equal(t, 3, totalEnabled+enabledCount)
}

func TestMigration0018UsesBothConflictTargets(t *testing.T) {
	sql := readGuardCNRulesMigration(t)

	// Builtin rows are unique per detector_code, everything else per
	// (rule_type, pattern): the two partial unique indexes of gatex_0017.
	require.Contains(t, sql, "ON CONFLICT (detector_code) WHERE rule_type = 'builtin' DO NOTHING")
	require.Contains(t, sql, "ON CONFLICT (rule_type, pattern) WHERE rule_type <> 'builtin' DO NOTHING")
	require.Equal(t, 2, strings.Count(sql, "ON CONFLICT"))
}

func TestMigration0018IsIdempotent(t *testing.T) {
	sql := readGuardCNRulesMigration(t)

	// A re-run must never overwrite an administrator's later edits, so the file
	// only inserts: no DDL, no destructive statement, no update of a seeded row.
	require.NotContains(t, sql, "DROP")
	require.NotContains(t, sql, "TRUNCATE")
	require.NotContains(t, sql, "UPDATE gatex_guard_rules")
	require.NotContains(t, sql, "ALTER TABLE")
	require.NotContains(t, sql, "CREATE TABLE")

	// Every insert is guarded by a conflict target.
	blocks := strings.Split(sql, "INSERT INTO gatex_guard_rules")
	require.Len(t, blocks, 3, "the file seeds exactly two blocks")
	for _, block := range blocks[1:] {
		require.Contains(t, block, "ON CONFLICT")
	}

	// Standard-conforming strings: a doubled backslash would reach the engine as
	// a literal backslash and silently break every pattern.
	require.NotContains(t, sql, `\\`)
}

func TestMigration0018KeepsTheAnchorPrefixesVerbatim(t *testing.T) {
	sql := readGuardCNRulesMigration(t)

	// The trailing space of the two Authorization anchors is part of the
	// pre-filter and must survive.
	anchors := []string{
		"绝密★",
		"机密★",
		"秘密★",
		"open.feishu.cn/open-apis/bot/v2/hook/",
		"oapi.dingtalk.com/robot/send?access_token=",
		"qyapi.weixin.qq.com/cgi-bin/webhook/send?key=",
		"AKLT",
		"ALTAK-",
		"hf_",
		"npm_",
		"pypi-",
		"Authorization: Bearer ",
		"Authorization: Basic ",
	}
	require.Len(t, anchors, 13)

	for _, anchor := range anchors {
		require.Contains(t, sql, "'"+anchor+"'", "anchor %q", anchor)
	}

	rows := parseGuardCNRegexRows(t, sql)
	require.Len(t, rows, 13)
	for i, row := range rows {
		require.Equal(t, anchors[i], row.anchor, "anchor of row %s", row.name)
	}
}

func TestMigration0018PatternsCompile(t *testing.T) {
	sql := readGuardCNRulesMigration(t)

	rows := parseGuardCNRegexRows(t, sql)
	require.Len(t, rows, 13)

	// The engine compiles every regex rule with Go's regexp package and skips a
	// rule that fails, so a broken escape would silently disable the rule. This
	// is the assertion that catches it.
	for _, row := range rows {
		require.NotEmpty(t, row.pattern, "rule %s has no pattern", row.name)
		compiled, err := regexp.Compile(row.pattern)
		require.NoError(t, err, "rule %s pattern %q must compile", row.name, row.pattern)
		require.NotNil(t, compiled)
	}
}
