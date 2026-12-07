//go:build unit

package guard

// Internal tests for the detection engine. They live in package guard rather
// than guard_test because a snapshot cannot be built from outside: compiledRegex
// and Runtime.snap are unexported, and Runtime.buildRules needs a database. The
// helpers below call the runtime's own compileRuleSet, so every case here runs
// with no store, no Redis and no goroutine.

import (
	"context"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/stretchr/testify/require"
)

// testSnapshot builds a snapshot the engine can read without a store. The rule
// set comes from the runtime's own compileRuleSet, so a case here exercises the
// real bucketing and automaton construction instead of a copy of it.
func testSnapshot(policy Policy, rules []Rule, keys map[int64]KeyPolicy) *CompiledSnapshot {
	return &CompiledSnapshot{
		Policy:      policy,
		KeyPolicies: keys,
		Rules:       compileRuleSet(rules, policy.ActiveSnapshotVersion, nil),
		LoadedAt:    time.Now(),
	}
}

// testService wires a Service around a pre-built snapshot. The Runtime zero
// value is usable: no store, no Redis, no goroutines, ColdStartFailMode "" which
// the engine reads as fail_open.
func testService(snap *CompiledSnapshot) *Service {
	rt := &Runtime{}
	if snap != nil {
		rt.snap.Store(snap)
	}
	return &Service{rt: rt}
}

// testPolicy is an enabled policy that grades nothing on its own: the threshold
// sits at the top of the scale so only an explicit hit can make a request
// sensitive.
func testPolicy() Policy {
	return Policy{
		Enabled:                 true,
		FailMode:                FailModeOpen,
		SensitiveLevelThreshold: 7,
		SensitiveDefaultAction:  ActionAllow,
		PIIEnabled:              true,
		PolicyVersion:           1,
	}
}

// mkRule is a minimal enabled rule; a case mutates the fields it cares about.
func mkRule(id int64, rt RuleType, pattern string) Rule {
	return Rule{
		ID:        id,
		RuleType:  rt,
		Category:  "sensitive",
		Name:      pattern,
		Pattern:   pattern,
		MatchMode: MatchModeAuto,
		Action:    ActionMask,
		MaskStyle: MaskStyleReplace,
		DataLevel: 1,
		Enabled:   true,
	}
}

// builtinSnapshot is a snapshot with exactly one builtin recogniser enabled.
func builtinSnapshot(code DetectorCode) *CompiledSnapshot {
	r := mkRule(1, RuleTypeBuiltin, "")
	r.DetectorCode = code
	r.Category = "pii"
	r.DataLevel = 3
	return testSnapshot(testPolicy(), []Rule{r}, nil)
}

// ---------------------------------------------------------------------------
// 1. Normalisation and offsets
// ---------------------------------------------------------------------------

func TestNormalizeFoldsAndMapsOffsets(t *testing.T) {
	text := "Ａ\u200bB\u3000c"
	norm := Normalize(text)

	// "Ａ" is 3 bytes, the dropped ZWSP is 3 more, so "b" starts at byte 6.
	require.Equal(t, []rune("ab c"), norm.Runes)
	require.Equal(t, []uint32{0, 6, 7, 10}, norm.OrigStart)
	require.Equal(t, []uint32{3, 7, 10, 11}, norm.OrigEnd)

	// Every rune maps back to exactly the original bytes it came from, so a hit
	// can be masked in place without re-encoding the request.
	wantOrig := []string{"Ａ", "B", "\u3000", "c"}
	for i := range norm.Runes {
		require.Equal(t, wantOrig[i], text[norm.OrigStart[i]:norm.OrigEnd[i]],
			"rune %d must map back to its original bytes", i)
	}
}

func TestNormalizeDropsInvisible(t *testing.T) {
	cases := []struct {
		name string
		text string
		want string
	}{
		{"zero width space", "a\u200bb", "ab"},
		{"soft hyphen", "a\u00adb", "ab"},
		{"byte order mark", "a\ufeffb", "ab"},
		{"left to right mark", "a\u200eb", "ab"},
		{"word joiner", "a\u2060b", "ab"},
		{"full width letters", "ＳＥＣＲＥＴ", "secret"},
		{"ideographic space", "a\u3000b", "a b"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			require.Equal(t, []rune(tc.want), Normalize(tc.text).Runes)
		})
	}
}

func TestMaskKeepsSurroundingBytes(t *testing.T) {
	r := mkRule(1, RuleTypeKeyword, "ab")
	r.MaskReplacement = "[X]"
	snap := testSnapshot(testPolicy(), []Rule{r}, nil)

	// "Ａ\u200bB" normalises to "ab", so the hit spans the full-width letter,
	// the zero-width space and the plain letter.
	text := "前Ａ\u200bB后"
	res, err := testService(snap).Evaluate(context.Background(), EvalInput{Text: text})
	require.NoError(t, err)
	require.True(t, res.Masked)
	require.True(t, utf8.ValidString(res.MaskedText), "masking must not split a rune")
	require.True(t, strings.HasPrefix(res.MaskedText, "前"))
	require.True(t, strings.HasSuffix(res.MaskedText, "后"))
	require.Equal(t, "前[X]后", res.MaskedText)
}

// ---------------------------------------------------------------------------
// 2. Word boundaries
// ---------------------------------------------------------------------------

func TestEffectiveMode(t *testing.T) {
	cases := []struct {
		pattern string
		want    MatchMode
	}{
		{"api", MatchModeWordBoundary},
		{"project falcon", MatchModeWordBoundary},
		{"sk-secret", MatchModeWordBoundary},
		{"机密", MatchModeSubstring},
		{"a.b@example.com", MatchModeSubstring},
		{"EMP-123456", MatchModeSubstring},
	}
	for _, tc := range cases {
		t.Run(tc.pattern, func(t *testing.T) {
			r := mkRule(1, RuleTypeKeyword, tc.pattern)
			require.Equal(t, tc.want, effectiveMode(r))
		})
	}
}

func TestKeywordWordBoundary(t *testing.T) {
	cases := []struct {
		name    string
		pattern string
		mode    MatchMode
		text    string
		want    int
		offset  int
	}{
		{
			name:    "auto keeps only the standalone word",
			pattern: "api",
			mode:    MatchModeAuto,
			text:    "rapid api",
			want:    1,
			offset:  6,
		},
		{
			name:    "auto treats CJK as a substring",
			pattern: "机密",
			mode:    MatchModeAuto,
			text:    "这是机密文件",
			want:    1,
			offset:  6,
		},
		{
			name:    "explicit word boundary rejects the infix",
			pattern: "api",
			mode:    MatchModeWordBoundary,
			text:    "rapid",
			want:    0,
		},
		{
			name:    "explicit substring accepts the infix",
			pattern: "api",
			mode:    MatchModeSubstring,
			text:    "rapid",
			want:    1,
			offset:  1,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			r := mkRule(1, RuleTypeKeyword, tc.pattern)
			r.MatchMode = tc.mode
			snap := testSnapshot(testPolicy(), []Rule{r}, nil)

			res, err := testService(snap).Evaluate(context.Background(), EvalInput{Text: tc.text})
			require.NoError(t, err)
			require.Equal(t, tc.want, res.HitCount)
			if tc.want > 0 {
				require.Equal(t, tc.offset, res.Hits[0].Offset)
			}
		})
	}
}

// ---------------------------------------------------------------------------
// 3. Whitelist covering suppression
// ---------------------------------------------------------------------------

func TestWhitelistSuppressesKeyword(t *testing.T) {
	kw := mkRule(1, RuleTypeKeyword, "机密")
	wl := mkRule(2, RuleTypeWhitelist, "非机密文件")
	wl.Action = ActionAllow
	snap := testSnapshot(testPolicy(), []Rule{kw, wl}, nil)

	res, err := testService(snap).Evaluate(context.Background(), EvalInput{Text: "这是非机密文件"})
	require.NoError(t, err)
	require.Equal(t, 0, res.HitCount, "the whitelist word must cover the keyword")
	require.Empty(t, res.Hits)
}

func TestWhitelistDoesNotSuppressBuiltin(t *testing.T) {
	kw := mkRule(1, RuleTypeKeyword, "机密")
	wl := mkRule(2, RuleTypeWhitelist, "非机密文件")
	wl.Action = ActionAllow
	phone := mkRule(3, RuleTypeBuiltin, "")
	phone.DetectorCode = DetectorCodePhoneCN
	phone.Category = "pii"
	phone.DataLevel = 3
	snap := testSnapshot(testPolicy(), []Rule{kw, wl, phone}, nil)

	res, err := testService(snap).Evaluate(context.Background(), EvalInput{Text: "这是非机密文件 13812345678"})
	require.NoError(t, err)
	require.Equal(t, 1, res.HitCount, "the whitelist covers keywords only")
	require.Equal(t, DetectorCodePhoneCN, DetectorCode(res.Hits[0].DetectorCode))
}

// ---------------------------------------------------------------------------
// 4. The six builtin detectors
// ---------------------------------------------------------------------------

func TestBuiltinDetectors(t *testing.T) {
	cases := []struct {
		name string
		code DetectorCode
		text string
		want int
	}{
		{"phone_cn hit", DetectorCodePhoneCN, "联系 13812345678 谢谢", 1},
		{"phone_cn 13 digits", DetectorCodePhoneCN, "1381234567890", 0},

		{"id_card_cn valid", DetectorCodeIDCardCN, "110101199003071233", 1},
		{"id_card_cn bad checksum", DetectorCodeIDCardCN, "110101199003071234", 0},
		{"id_card_cn 29 february in a common year", DetectorCodeIDCardCN, "110101199002291234", 0},

		{"bank_card luhn valid", DetectorCodeBankCard, "4111111111111111", 1},
		{"bank_card luhn broken", DetectorCodeBankCard, "4111111111111112", 0},
		{"bank_card all zero placeholder", DetectorCodeBankCard, "0000000000000000", 0},
		{"bank_card timestamp shape", DetectorCodeBankCard, "20240101123045", 0},

		{"email hit", DetectorCodeEmail, "a.b@example.com", 1},
		{"email without a tld", DetectorCodeEmail, "a@b", 0},

		{"cloud_ak_sk aws key", DetectorCodeCloudAKSK, "AKIAIOSFODNN7EXAMPLE", 1},
		{"cloud_ak_sk low entropy placeholder", DetectorCodeCloudAKSK,
			"sk-xxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxx", 0},
		{"cloud_ak_sk high entropy key", DetectorCodeCloudAKSK,
			"sk-aB3dE5gH7jK9mN1pQ3sT5vW7yZ9bC1dE", 1},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			res, err := testService(builtinSnapshot(tc.code)).
				Evaluate(context.Background(), EvalInput{Text: tc.text})
			require.NoError(t, err)
			require.Equal(t, tc.want, res.HitCount)
		})
	}
}

func TestBuiltinPrivateKey(t *testing.T) {
	snap := builtinSnapshot(DetectorCodePrivateKey)

	t.Run("complete block covers the end marker", func(t *testing.T) {
		text := "-----BEGIN RSA PRIVATE KEY-----\n" +
			"MIIEowIBAAKCAQEA0123456789abcdefghijklmnopqrstuvwxyz\n" +
			"-----END RSA PRIVATE KEY-----"
		res, err := testService(snap).Evaluate(context.Background(), EvalInput{Text: text})
		require.NoError(t, err)
		require.Equal(t, 1, res.HitCount)
		require.Equal(t, 0, res.Hits[0].Offset)
		require.Equal(t, len(text), res.Hits[0].Offset+res.Hits[0].Length,
			"the span must reach the tail of the END marker")
	})

	t.Run("unterminated block covers a bounded tail", func(t *testing.T) {
		text := "-----BEGIN RSA PRIVATE KEY-----\n" + strings.Repeat("A", 100)
		res, err := testService(snap).Evaluate(context.Background(), EvalInput{Text: text})
		require.NoError(t, err)
		require.Equal(t, 1, res.HitCount)
		covered := res.Hits[0].Length
		require.True(t, covered >= 4096 || res.Hits[0].Offset+covered == len(text),
			"an unterminated block must cover 4096 bytes or the rest of the text, got %d", covered)
	})
}

// ---------------------------------------------------------------------------
// 5. Regex
// ---------------------------------------------------------------------------

func TestRegexAnchored(t *testing.T) {
	r := mkRule(1, RuleTypeRegex, `EMP-\d{6}`)
	r.AnchorPrefix = "EMP-"
	r.Category = "identifier"
	r.DataLevel = 3
	snap := testSnapshot(testPolicy(), []Rule{r}, nil)

	res, err := testService(snap).Evaluate(context.Background(), EvalInput{Text: "工号 EMP-123456 结束"})
	require.NoError(t, err)
	require.Equal(t, 1, res.HitCount)
	require.Equal(t, 7, res.Hits[0].Offset)
	require.Equal(t, len("EMP-123456"), res.Hits[0].Length)
}

func TestRegexFree(t *testing.T) {
	r := mkRule(1, RuleTypeRegex, `\d{4}-\d{4}`)
	r.Category = "identifier"
	r.DataLevel = 3
	snap := testSnapshot(testPolicy(), []Rule{r}, nil)

	res, err := testService(snap).Evaluate(context.Background(), EvalInput{Text: "编号 1234-5678 结束"})
	require.NoError(t, err)
	require.Equal(t, 1, res.HitCount)
	require.Equal(t, 7, res.Hits[0].Offset)
	require.Equal(t, len("1234-5678"), res.Hits[0].Length)
}

func TestRegexAnchorWindow(t *testing.T) {
	r := mkRule(1, RuleTypeRegex, `EMP-\d{6}`)
	r.AnchorPrefix = "EMP-"
	r.Category = "identifier"
	r.DataLevel = 3
	snap := testSnapshot(testPolicy(), []Rule{r}, nil)

	// 300 bytes of padding on each side is wider than anchorWindowBytes, so the
	// window has to be clipped and the offsets translated back.
	text := strings.Repeat("x", 300) + "EMP-123456" + strings.Repeat("y", 300)
	res, err := testService(snap).Evaluate(context.Background(), EvalInput{Text: text})
	require.NoError(t, err)
	require.Equal(t, 1, res.HitCount)
	require.Equal(t, 300, res.Hits[0].Offset)
	require.Equal(t, len("EMP-123456"), res.Hits[0].Length)
}

// ---------------------------------------------------------------------------
// 6. Attachments
// ---------------------------------------------------------------------------

func TestAttachment(t *testing.T) {
	policy := testPolicy()
	policy.AttachmentEnabled = true
	policy.Attachment = AttachmentConfig{
		MIMEPrefixes: []string{"application/pdf"},
		Extensions:   []string{"pdf"},
		Action:       ActionWarn,
		DataLevel:    3,
	}
	snap := testSnapshot(policy, nil, nil)

	cases := []struct {
		name string
		meta AttachmentMeta
		want bool
	}{
		{"mime prefix", AttachmentMeta{Filename: "x.bin", MIMEType: "application/pdf"}, true},
		{"upper case extension", AttachmentMeta{Filename: "report.PDF", MIMEType: "application/octet-stream"}, true},
		{"neither", AttachmentMeta{Filename: "notes.txt", MIMEType: "text/plain"}, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			res, err := testService(snap).Evaluate(context.Background(),
				EvalInput{Text: "hello", Attachments: []AttachmentMeta{tc.meta}})
			require.NoError(t, err)
			require.Equal(t, tc.want, res.AttachmentHit)
		})
	}

	t.Run("disabled", func(t *testing.T) {
		off := testPolicy()
		off.AttachmentEnabled = false
		off.Attachment = policy.Attachment
		res, err := testService(testSnapshot(off, nil, nil)).Evaluate(context.Background(),
			EvalInput{Text: "hello", Attachments: []AttachmentMeta{
				{Filename: "report.pdf", MIMEType: "application/pdf"},
			}})
		require.NoError(t, err)
		require.False(t, res.AttachmentHit)
	})
}

// ---------------------------------------------------------------------------
// 7. Grading and arbitration
// ---------------------------------------------------------------------------

func TestGradeTakesTheMaximumSource(t *testing.T) {
	policy := testPolicy()
	policy.HeaderLevelEnabled = true

	r := mkRule(1, RuleTypeKeyword, "机密")
	r.DataLevel = 5
	kp := KeyPolicy{APIKeyID: 42, DefaultDataLevel: 3}
	snap := testSnapshot(policy, []Rule{r}, map[int64]KeyPolicy{42: kp})

	res, err := testService(snap).Evaluate(context.Background(),
		EvalInput{Text: "这是机密文件", APIKeyID: 42, HeaderLevel: 4})
	require.NoError(t, err)
	require.Equal(t, int16(5), res.DataLevel)
}

func TestSensitiveThresholdDrivesTheAction(t *testing.T) {
	policy := testPolicy()
	policy.SensitiveLevelThreshold = 4
	policy.SensitiveDefaultAction = ActionBlock

	r := mkRule(1, RuleTypeKeyword, "机密")
	r.DataLevel = 5
	snap := testSnapshot(policy, []Rule{r}, nil)

	res, err := testService(snap).Evaluate(context.Background(), EvalInput{Text: "这是机密文件"})
	require.NoError(t, err)
	require.Equal(t, ActionBlock, res.FinalAction)
	require.True(t, res.SensitiveContent)
}

func TestRecalculateLevelAfterMask(t *testing.T) {
	r := mkRule(1, RuleTypeKeyword, "机密")
	r.DataLevel = 5
	r.MaskReplacement = "***"

	t.Run("enabled drops the level and keeps the mask", func(t *testing.T) {
		policy := testPolicy()
		policy.SensitiveLevelThreshold = 4
		policy.RecalculateLevelAfterMask = true
		snap := testSnapshot(policy, []Rule{r}, nil)

		res, err := testService(snap).Evaluate(context.Background(), EvalInput{Text: "这是机密文件"})
		require.NoError(t, err)
		require.True(t, res.Masked)
		require.Equal(t, int16(1), res.DataLevel)
		require.Equal(t, ActionMask, res.FinalAction)
	})

	t.Run("disabled keeps the original level", func(t *testing.T) {
		policy := testPolicy()
		policy.SensitiveLevelThreshold = 4
		snap := testSnapshot(policy, []Rule{r}, nil)

		res, err := testService(snap).Evaluate(context.Background(), EvalInput{Text: "这是机密文件"})
		require.NoError(t, err)
		require.Equal(t, int16(5), res.DataLevel)
	})
}

func TestExemptFullBypass(t *testing.T) {
	r := mkRule(1, RuleTypeKeyword, "机密")
	r.Action = ActionBlock
	r.DataLevel = 5
	kp := KeyPolicy{APIKeyID: 7, DefaultDataLevel: 4, ExemptMode: ExemptModeFullBypass}
	snap := testSnapshot(testPolicy(), []Rule{r}, map[int64]KeyPolicy{7: kp})

	res, err := testService(snap).Evaluate(context.Background(),
		EvalInput{Text: "这是机密文件", APIKeyID: 7})
	require.NoError(t, err)
	require.Equal(t, ActionAllow, res.FinalAction)
	require.Equal(t, ExemptModeFullBypass, res.ExemptApplied)
	require.Equal(t, kp.DefaultDataLevel, res.DataLevel)
	require.Equal(t, 0, res.HitCount)
}

func TestExemptShadowOnly(t *testing.T) {
	r := mkRule(1, RuleTypeKeyword, "机密")
	r.Action = ActionBlock
	r.DataLevel = 5
	kp := KeyPolicy{APIKeyID: 7, ExemptMode: ExemptModeShadowOnly}
	snap := testSnapshot(testPolicy(), []Rule{r}, map[int64]KeyPolicy{7: kp})

	res, err := testService(snap).Evaluate(context.Background(),
		EvalInput{Text: "这是机密文件", APIKeyID: 7})
	require.NoError(t, err)
	require.Equal(t, ActionShadow, res.FinalAction)
	require.False(t, res.Masked)
	require.Empty(t, res.MaskedText)
	require.NotEmpty(t, res.Hits, "the evidence is kept")
	require.Equal(t, ExemptModeShadowOnly, res.ExemptApplied)
}

func TestExemptCategoryExempt(t *testing.T) {
	phone := mkRule(1, RuleTypeBuiltin, "")
	phone.DetectorCode = DetectorCodePhoneCN
	phone.Category = "pii"
	phone.DataLevel = 5
	kp := KeyPolicy{
		APIKeyID:         7,
		DefaultDataLevel: 4,
		ExemptMode:       ExemptModeCategoryExempt,
		ExemptCategories: []string{"pii"},
	}
	snap := testSnapshot(testPolicy(), []Rule{phone}, map[int64]KeyPolicy{7: kp})

	res, err := testService(snap).Evaluate(context.Background(),
		EvalInput{Text: "联系 13812345678 谢谢", APIKeyID: 7})
	require.NoError(t, err)
	require.Equal(t, 0, res.HitCount, "the exempt category is dropped")
	require.Equal(t, int16(4), res.DataLevel, "the key default still grades the request")
}

// ---------------------------------------------------------------------------
// 8. Masking
// ---------------------------------------------------------------------------

func TestMaskStyles(t *testing.T) {
	cases := []struct {
		name        string
		style       MaskStyle
		replacement string
		pattern     string
		text        string
		want        string
	}{
		{
			name:        "replace",
			style:       MaskStyleReplace,
			replacement: "***",
			pattern:     "机密",
			text:        "机密内容",
			want:        "***内容",
		},
		{
			name:    "keep_3_4",
			style:   MaskStyleKeep34,
			pattern: "13812345678",
			text:    "13812345678",
			want:    "138****5678",
		},
		{
			name:    "keep_last_4",
			style:   MaskStyleKeepLast4,
			pattern: "13812345678",
			text:    "13812345678",
			want:    "****5678",
		},
		{
			name:    "keep_domain",
			style:   MaskStyleKeepDomain,
			pattern: "a.b@example.com",
			text:    "a.b@example.com",
			want:    "a***@example.com",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			r := mkRule(1, RuleTypeKeyword, tc.pattern)
			r.MaskStyle = tc.style
			r.MaskReplacement = tc.replacement
			snap := testSnapshot(testPolicy(), []Rule{r}, nil)

			res, err := testService(snap).Evaluate(context.Background(), EvalInput{Text: tc.text})
			require.NoError(t, err)
			require.True(t, res.Masked)
			require.Equal(t, tc.want, res.MaskedText)
		})
	}
}

func TestOverlappingMaskSpans(t *testing.T) {
	t.Run("resolver keeps one span", func(t *testing.T) {
		spans := []maskSpan{
			{Start: 0, End: 10, Severity: ActionSeverity(ActionMask), Priority: 20, Style: MaskStyleReplace},
			{Start: 5, End: 15, Severity: ActionSeverity(ActionMask), Priority: 10, Style: MaskStyleReplace},
		}
		got := ResolveSpans(spans)
		require.Len(t, got, 1)
		require.Equal(t, 0, got[0].Start)
		require.Equal(t, 10, got[0].End)
		require.NotPanics(t, func() { _ = maskText("0123456789abcdef", got) })
	})

	t.Run("engine masks the winning rule only", func(t *testing.T) {
		short := mkRule(1, RuleTypeKeyword, "机密")
		short.Priority = 10
		short.MaskReplacement = "***"
		long := mkRule(2, RuleTypeKeyword, "机密文件")
		long.Priority = 20
		long.MaskReplacement = "###"
		snap := testSnapshot(testPolicy(), []Rule{short, long}, nil)

		res, err := testService(snap).Evaluate(context.Background(), EvalInput{Text: "这是机密文件"})
		require.NoError(t, err)
		require.Equal(t, 2, res.HitCount, "both rules hit")
		require.True(t, res.Masked)
		require.Equal(t, "这是***文件", res.MaskedText)
	})
}

func TestPreviewIsAlwaysMasked(t *testing.T) {
	secret := mkRule(1, RuleTypeKeyword, "sk-secret")
	secret.Category = "secret"
	secret.MaskStyle = MaskStyleKeep34

	blocked := mkRule(2, RuleTypeKeyword, "机密")
	blocked.Action = ActionBlock

	masked := mkRule(3, RuleTypeKeyword, "13812345678")
	masked.Category = "pii"
	masked.MaskStyle = MaskStyleKeep34

	snap := testSnapshot(testPolicy(), []Rule{secret, blocked, masked}, nil)
	res, err := testService(snap).Evaluate(context.Background(),
		EvalInput{Text: "sk-secret 机密 13812345678"})
	require.NoError(t, err)

	byRule := make(map[int64]MatchHit, len(res.Hits))
	for _, h := range res.Hits {
		byRule[h.RuleID] = h
	}
	require.Equal(t, "[REDACTED]", byRule[1].Preview, "a secret never previews plaintext")
	require.Equal(t, "[REDACTED]", byRule[2].Preview, "a non-mask action never previews plaintext")
	require.Equal(t, "138****5678", byRule[3].Preview, "only a mask action uses the mask style")
}

// ---------------------------------------------------------------------------
// 9. Cold start
// ---------------------------------------------------------------------------

func TestColdStart(t *testing.T) {
	t.Run("fail open", func(t *testing.T) {
		s := &Service{rt: NewRuntime(nil, RuntimeOptions{})}
		res, err := s.Evaluate(context.Background(), EvalInput{Text: "这是机密文件"})
		require.NoError(t, err)
		require.Equal(t, ActionAllow, res.FinalAction)
		require.Equal(t, int16(1), res.DataLevel)
	})

	t.Run("fail closed", func(t *testing.T) {
		s := &Service{rt: NewRuntime(nil, RuntimeOptions{ColdStartFailMode: FailModeClosed})}
		_, err := s.Evaluate(context.Background(), EvalInput{Text: "这是机密文件"})
		require.ErrorIs(t, err, ErrEngineNotReady)
	})
}

// ---------------------------------------------------------------------------
// 10. Gate regressions
// ---------------------------------------------------------------------------

// TestPIIEnabledGate pins pii_enabled as the master switch of the PII
// recognisers. testPolicy hard-codes it to true, so without this case a gate
// that is inverted, missing, or keyed on a category literal that no longer
// matches the seed ('pii') would go unnoticed.
func TestPIIEnabledGate(t *testing.T) {
	phone := mkRule(1, RuleTypeBuiltin, "")
	phone.DetectorCode = DetectorCodePhoneCN
	phone.Category = "pii"
	phone.DataLevel = 3

	key := mkRule(2, RuleTypeBuiltin, "")
	key.DetectorCode = DetectorCodePrivateKey
	key.Category = "secret"
	key.DataLevel = 5

	// One phone number and one complete PEM block: the two recognisers answer to
	// different switches, so the same text exercises both.
	text := "联系 13812345678 谢谢\n" +
		"-----BEGIN RSA PRIVATE KEY-----\n" +
		"MIIEowIBAAKCAQEA0123456789abcdefghijklmnopqrstuvwxyz\n" +
		"-----END RSA PRIVATE KEY-----"

	cases := []struct {
		name       string
		piiEnabled bool
		wantHits   int
		wantCodes  []DetectorCode
	}{
		{
			name:       "enabled detects both",
			piiEnabled: true,
			wantHits:   2,
			wantCodes:  []DetectorCode{DetectorCodePhoneCN, DetectorCodePrivateKey},
		},
		{
			name:       "disabled silences the pii recogniser only",
			piiEnabled: false,
			wantHits:   1,
			wantCodes:  []DetectorCode{DetectorCodePrivateKey},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			policy := testPolicy()
			policy.PIIEnabled = tc.piiEnabled
			snap := testSnapshot(policy, []Rule{phone, key}, nil)

			res, err := testService(snap).Evaluate(context.Background(), EvalInput{Text: text})
			require.NoError(t, err)
			require.Equal(t, tc.wantHits, res.HitCount)

			byCode := make(map[string]int, len(res.Hits))
			for _, h := range res.Hits {
				byCode[h.DetectorCode]++
			}
			for _, code := range tc.wantCodes {
				require.Equal(t, 1, byCode[string(code)],
					"detector %s must hit exactly once", code)
			}
			if !tc.piiEnabled {
				require.NotContains(t, byCode, string(DetectorCodePhoneCN),
					"pii_enabled=false must silence phone_cn")
			}
		})
	}
}

// TestCategoryExemptStillGradesAttachments covers the second half of the
// promise in Evaluate: a category-exempt key drops text hits, but an attachment
// still grades the request and still takes part in arbitration.
func TestCategoryExemptStillGradesAttachments(t *testing.T) {
	phone := mkRule(1, RuleTypeBuiltin, "")
	phone.DetectorCode = DetectorCodePhoneCN
	phone.Category = "pii"
	phone.DataLevel = 5

	policy := testPolicy()
	policy.AttachmentEnabled = true
	policy.Attachment = AttachmentConfig{
		Action:       ActionHardFilter,
		DataLevel:    5,
		MIMEPrefixes: []string{"application/pdf"},
	}

	kp := KeyPolicy{
		APIKeyID:         7,
		ExemptMode:       ExemptModeCategoryExempt,
		ExemptCategories: []string{"pii"},
	}
	snap := testSnapshot(policy, []Rule{phone}, map[int64]KeyPolicy{7: kp})

	res, err := testService(snap).Evaluate(context.Background(), EvalInput{
		Text:        "联系 13812345678 谢谢",
		APIKeyID:    7,
		Attachments: []AttachmentMeta{{Filename: "q3.pdf", MIMEType: "application/pdf"}},
	})
	require.NoError(t, err)
	require.Equal(t, 0, res.HitCount, "the exempt category is dropped")
	require.True(t, res.AttachmentHit)
	require.Equal(t, int16(5), res.DataLevel, "the attachment level still grades the request")
	require.GreaterOrEqual(t, ActionSeverity(res.FinalAction), ActionSeverity(ActionHardFilter),
		"the attachment action still takes part in arbitration")
}

// TestMaskedOnlyWhenTheTextChanges guards the invariant the gateway relies on:
// Masked=true means the text really changed. A rule that can match the empty
// string produces zero-width spans, ResolveSpans drops them, and maskText
// returns the input unchanged — reporting that as masked is a false signal.
func TestMaskedOnlyWhenTheTextChanges(t *testing.T) {
	t.Run("zero width match does not report a mask", func(t *testing.T) {
		r := mkRule(1, RuleTypeRegex, "a*")
		snap := testSnapshot(testPolicy(), []Rule{r}, nil)

		// "hello" has no 'a', so a* matches the empty string at every position.
		res, err := testService(snap).Evaluate(context.Background(), EvalInput{Text: "hello"})
		require.NoError(t, err)
		require.False(t, res.Masked && res.MaskedText == "hello",
			"a zero-width match must not report the text as masked")
		require.False(t, res.Masked)
		require.Empty(t, res.MaskedText)
	})

	t.Run("a real match masks", func(t *testing.T) {
		r := mkRule(1, RuleTypeRegex, "l+")
		snap := testSnapshot(testPolicy(), []Rule{r}, nil)

		res, err := testService(snap).Evaluate(context.Background(), EvalInput{Text: "hello"})
		require.NoError(t, err)
		require.True(t, res.Masked)
		require.NotEqual(t, "hello", res.MaskedText)
	})
}
