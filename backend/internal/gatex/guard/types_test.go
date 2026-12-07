//go:build unit

package guard_test

import (
	"encoding/json"
	"errors"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/Wei-Shaw/sub2api/internal/gatex/domain"
	"github.com/Wei-Shaw/sub2api/internal/gatex/guard"
)

func TestActionSeverityIsATotalOrder(t *testing.T) {
	ordered := []guard.Action{
		guard.ActionAllow,
		guard.ActionShadow,
		guard.ActionWarn,
		guard.ActionMask,
		guard.ActionHardFilter,
		guard.ActionBlock,
	}

	previous := -1
	for want, action := range ordered {
		severity := guard.ActionSeverity(action)
		require.Equal(t, want, severity, "action %q", action)
		require.Greater(t, severity, previous, "action %q must outrank the previous one", action)
		previous = severity
	}
}

func TestActionSeverityRejectsUnknownActions(t *testing.T) {
	for _, action := range []guard.Action{"", "Hard_Filter", "Block", "allow "} {
		require.Equal(t, -1, guard.ActionSeverity(action), "action %q", action)
	}
}

// TestEnumValuesMatchSQLChecks pins the wire contract: every enum string is
// spelled exactly as the CHECK constraints in gatex_0017_guard_security.sql.
func TestEnumValuesMatchSQLChecks(t *testing.T) {
	t.Run("action", func(t *testing.T) {
		cases := []struct {
			got  guard.Action
			want string
		}{
			{guard.ActionAllow, "allow"},
			{guard.ActionShadow, "shadow"},
			{guard.ActionWarn, "warn"},
			{guard.ActionMask, "mask"},
			{guard.ActionHardFilter, "hard_filter"},
			{guard.ActionBlock, "block"},
		}
		for _, c := range cases {
			require.Equal(t, c.want, string(c.got))
		}
	})

	t.Run("rule_type", func(t *testing.T) {
		cases := []struct {
			got  guard.RuleType
			want string
		}{
			{guard.RuleTypeKeyword, "keyword"},
			{guard.RuleTypeWhitelist, "whitelist"},
			{guard.RuleTypeBuiltin, "builtin"},
			{guard.RuleTypeRegex, "regex"},
		}
		for _, c := range cases {
			require.Equal(t, c.want, string(c.got))
		}
	})

	t.Run("mask_style", func(t *testing.T) {
		cases := []struct {
			got  guard.MaskStyle
			want string
		}{
			{guard.MaskStyleReplace, "replace"},
			{guard.MaskStyleKeep34, "keep_3_4"},
			{guard.MaskStyleKeepLast4, "keep_last_4"},
			{guard.MaskStyleKeepDomain, "keep_domain"},
		}
		for _, c := range cases {
			require.Equal(t, c.want, string(c.got))
		}
	})

	t.Run("match_mode", func(t *testing.T) {
		cases := []struct {
			got  guard.MatchMode
			want string
		}{
			{guard.MatchModeAuto, "auto"},
			{guard.MatchModeWordBoundary, "word_boundary"},
			{guard.MatchModeSubstring, "substring"},
		}
		for _, c := range cases {
			require.Equal(t, c.want, string(c.got))
		}
	})

	t.Run("fail_mode", func(t *testing.T) {
		cases := []struct {
			got  guard.FailMode
			want string
		}{
			{guard.FailModeOpen, "fail_open"},
			{guard.FailModeClosed, "fail_closed"},
		}
		for _, c := range cases {
			require.Equal(t, c.want, string(c.got))
		}
	})

	t.Run("exempt_mode", func(t *testing.T) {
		cases := []struct {
			got  guard.ExemptMode
			want string
		}{
			{guard.ExemptModeNone, "none"},
			{guard.ExemptModeFullBypass, "full_bypass"},
			{guard.ExemptModeShadowOnly, "shadow_only"},
			{guard.ExemptModeCategoryExempt, "category_exempt"},
		}
		for _, c := range cases {
			require.Equal(t, c.want, string(c.got))
		}
	})

	t.Run("detector_code", func(t *testing.T) {
		cases := []struct {
			got  guard.DetectorCode
			want string
		}{
			{guard.DetectorCodePhoneCN, "phone_cn"},
			{guard.DetectorCodeIDCardCN, "id_card_cn"},
			{guard.DetectorCodeBankCard, "bank_card"},
			{guard.DetectorCodeEmail, "email"},
			{guard.DetectorCodePrivateKey, "private_key"},
			{guard.DetectorCodeCloudAKSK, "cloud_ak_sk"},
		}
		for _, c := range cases {
			require.Equal(t, c.want, string(c.got))
		}
	})

	t.Run("rule_source", func(t *testing.T) {
		cases := []struct {
			got  guard.RuleSource
			want string
		}{
			{guard.RuleSourceManual, "manual"},
			{guard.RuleSourceImport, "import"},
			{guard.RuleSourceBuiltin, "builtin"},
		}
		for _, c := range cases {
			require.Equal(t, c.want, string(c.got))
		}
	})

	t.Run("event_source", func(t *testing.T) {
		cases := []struct {
			got  guard.EventSource
			want string
		}{
			{guard.EventSourceGateway, "gateway"},
			{guard.EventSourceModerationAPI, "moderation_api"},
		}
		for _, c := range cases {
			require.Equal(t, c.want, string(c.got))
		}
	})

	t.Run("snapshot_status", func(t *testing.T) {
		cases := []struct {
			got  guard.SnapshotStatus
			want string
		}{
			{guard.SnapshotStatusPublished, "published"},
			{guard.SnapshotStatusRolledBack, "rolled_back"},
		}
		for _, c := range cases {
			require.Equal(t, c.want, string(c.got))
		}
	})
}

func TestNormalizePattern(t *testing.T) {
	cases := []struct {
		name    string
		rule    guard.RuleType
		pattern string
		want    string
	}{
		{"keyword is trimmed and lower-cased", guard.RuleTypeKeyword, "  FooBar  ", "foobar"},
		{"whitelist is trimmed and lower-cased", guard.RuleTypeWhitelist, "  FooBar  ", "foobar"},
		{"regex is only trimmed", guard.RuleTypeRegex, "  FooBar  ", "FooBar"},
		{"builtin is only trimmed", guard.RuleTypeBuiltin, "  FooBar  ", "FooBar"},
		{"keyword keeps inner spacing", guard.RuleTypeKeyword, " Foo Bar ", "foo bar"},
		{"empty stays empty", guard.RuleTypeKeyword, "   ", ""},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			require.Equal(t, c.want, guard.NormalizePattern(c.rule, c.pattern))
		})
	}
}

func TestAttachmentConfigJSONRoundTrip(t *testing.T) {
	original := guard.AttachmentConfig{
		MIMEPrefixes: []string{"image/", "application/pdf"},
		Extensions:   []string{".pdf", ".png"},
		Action:       guard.ActionBlock,
		DataLevel:    5,
	}

	encoded, err := json.Marshal(original)
	require.NoError(t, err)

	// The column names are the JSON contract of the attachment_config column.
	require.Contains(t, string(encoded), `"mime_prefixes"`)
	require.Contains(t, string(encoded), `"extensions"`)
	require.Contains(t, string(encoded), `"action"`)
	require.Contains(t, string(encoded), `"data_level"`)
	require.Contains(t, string(encoded), `"block"`)

	var decoded guard.AttachmentConfig
	require.NoError(t, json.Unmarshal(encoded, &decoded))
	require.Equal(t, original, decoded)
}

func TestAuditHitJSONRoundTrip(t *testing.T) {
	original := guard.AuditHit{
		RuleID:    42,
		RuleType:  guard.RuleTypeBuiltin,
		Category:  "pii",
		Action:    guard.ActionMask,
		MaskStyle: guard.MaskStyleKeepLast4,
		DataLevel: 5,
		Offset:    12,
		Length:    16,
		Preview:   "**** **** **** 1234",
	}

	encoded, err := json.Marshal(original)
	require.NoError(t, err)

	// hits_json is read by the console, so the field names are a contract.
	for _, key := range []string{
		`"rule_id"`,
		`"rule_type"`,
		`"category"`,
		`"action"`,
		`"mask_style"`,
		`"data_level"`,
		`"offset"`,
		`"length"`,
		`"preview"`,
	} {
		require.Contains(t, string(encoded), key)
	}

	var decoded guard.AuditHit
	require.NoError(t, json.Unmarshal(encoded, &decoded))
	require.Equal(t, original, decoded)
}

func TestErrorsWrapDomainErrors(t *testing.T) {
	require.True(t, errors.Is(guard.ErrNotFound, domain.ErrNotFound))
	require.True(t, errors.Is(guard.ErrDuplicateRule, domain.ErrConflict))
	require.True(t, errors.Is(guard.ErrVersionConflict, domain.ErrConflict))

	// These two are guard-local and must not be mistaken for a conflict.
	require.False(t, errors.Is(guard.ErrBuiltinRuleProtected, domain.ErrConflict))
	require.False(t, errors.Is(guard.ErrInvalidInput, domain.ErrConflict))
}

func TestConstantsMatchTheSQLContract(t *testing.T) {
	require.Equal(t, "guard_max_data_level", guard.ExtraKeyGuardMaxDataLevel)
	require.Equal(t, "guard_is_internal", guard.ExtraKeyGuardIsInternal)
	require.Equal(t, 50, guard.DefaultPageSize)
	require.Equal(t, 500, guard.MaxPageSize)
}

// TestIsContentModerationCategory pins the two shapes the guard treats as a
// content-moderation word list. The predicate decides whether a rule's
// data_level is forced to 1, so a false positive would silently drop a real
// business classification and a false negative would put a slur back on L5.
func TestIsContentModerationCategory(t *testing.T) {
	for _, category := range []string{
		"content_illegal",
		"content_porn",
		"content_abuse_en",
		"content_other",
		"prompt_injection",
	} {
		require.True(t, guard.IsContentModerationCategory(category), "category %q", category)
	}

	for _, category := range []string{
		"pii",
		"secret",
		"classified",
		"infra",
		"general",
		// No underscore: the prefix is "content_", not "content".
		"content",
		// The prefix is matched verbatim, so a capitalised category is a
		// different category. Categories are stored as the caller wrote them.
		"Content_Politics",
		"",
	} {
		require.False(t, guard.IsContentModerationCategory(category), "category %q", category)
	}
}
