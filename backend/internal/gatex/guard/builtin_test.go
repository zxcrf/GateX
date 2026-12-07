//go:build unit

package guard

// Tests for the six Chinese enterprise market recognisers added by
// gatex_0018. Each one is exercised through Evaluate, not through the
// unexported detect function, so the test also covers the dispatch in
// detectBuiltin and the grading that turns a span into a hit.
//
// The negative cases are the point of the file: a recogniser that only matches
// its positive sample is a false-positive generator in production, and every
// rule here ships to a customer environment.

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"
)

// cnBuiltinSnapshot is a snapshot with exactly one builtin recogniser enabled,
// carrying the mask style and level the migration seeds for it.
func cnBuiltinSnapshot(code DetectorCode, style MaskStyle, level int16) *CompiledSnapshot {
	r := mkRule(1, RuleTypeBuiltin, "")
	r.DetectorCode = code
	r.Category = "pii"
	r.DataLevel = level
	r.MaskStyle = style
	return testSnapshot(testPolicy(), []Rule{r}, nil)
}

// evalBuiltin runs one recogniser over text and returns the result.
func evalBuiltin(t *testing.T, code DetectorCode, style MaskStyle, level int16, text string) EvalResult {
	t.Helper()
	res, err := testService(cnBuiltinSnapshot(code, style, level)).
		Evaluate(context.Background(), EvalInput{Text: text})
	require.NoError(t, err)
	return res
}

// TestBuiltinUSCCCN covers the GB 32100 unified social credit code.
func TestBuiltinUSCCCN(t *testing.T) {
	cases := []struct {
		name string
		text string
		want int
	}{
		{"valid code", "统一社会信用代码 91350100M000100Y43", 1},
		{"valid code in prose", "供应商：91110108551385082Q（百度）", 1},
		{"valid code with punctuation", "（914403001921912532）", 1},
		{"bad check character", "91350100M000100Y44", 0},
		{"bad check character 2", "91110108551385082R", 0},
		{"excluded letter I", "91350100M000100YI3", 0},
		{"excluded letter O", "91350100M000100YO3", 0},
		{"excluded letter S", "91350100M000100YS3", 0},
		{"excluded letter V", "91350100M000100YV3", 0},
		{"excluded letter Z", "91350100M000100YZ3", 0},
		{"unknown department code", "21350100M000100Y43", 0},
		{"glued to a longer token", "X91350100M000100Y43", 0},
		{"glued on the right", "91350100M000100Y43X", 0},
		{"seventeen characters", "91350100M000100Y4", 0},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			res := evalBuiltin(t, DetectorCodeUSCCCN, MaskStyleKeep34, 3, tc.text)
			require.Equal(t, tc.want, res.HitCount)
		})
	}

	// keep_3_4 on an 18-character value keeps the first three and the last four.
	res := evalBuiltin(t, DetectorCodeUSCCCN, MaskStyleKeep34, 3, "代码 91350100M000100Y43 已登记")
	require.True(t, res.Masked)
	require.Equal(t, "代码 913****0Y43 已登记", res.MaskedText)
}

// TestBuiltinJWTToken covers the three-segment token shape.
func TestBuiltinJWTToken(t *testing.T) {
	// A real-shaped token: header {"alg":"HS256","typ":"JWT"}, a JSON payload
	// and a high-entropy signature.
	const valid = "eyJhbGciOiJIUzI1NiIsInR5cCI6IkpXVCJ9." +
		"eyJzdWIiOiIxMjM0NTY3ODkwIiwibmFtZSI6IkpvaG4gRG9lIiwiaWF0IjoxNTE2MjM5MDIyfQ." +
		"SflKxwRJSMeKKF2QT4fwpMeJf36POk6yJV_adQssw5c"

	cases := []struct {
		name string
		text string
		want int
	}{
		{"valid token", "Authorization: Bearer " + valid, 1},
		{"valid token in prose", "token=" + valid + " 请查收", 1},
		{"header without alg", "eyJ0eXAiOiJKV1QifQ." +
			"eyJzdWIiOiIxMjM0NTY3ODkwIn0." +
			"SflKxwRJSMeKKF2QT4fwpMeJf36POk6yJV_adQssw5c", 0},
		{"low entropy signature", "eyJhbGciOiJIUzI1NiIsInR5cCI6IkpXVCJ9." +
			"eyJzdWIiOiIxMjM0NTY3ODkwIn0." +
			"aaaaaaaaaaaaaaaaaaaaaaaa", 0},
		{"signature too short", "eyJhbGciOiJIUzI1NiIsInR5cCI6IkpXVCJ9." +
			"eyJzdWIiOiIxMjM0NTY3ODkwIn0.abc", 0},
		{"two segments only", "eyJhbGciOiJIUzI1NiIsInR5cCI6IkpXVCJ9.eyJzdWIiOiIxMjM0NTY3ODkwIn0", 0},
		{"glued to a longer token", "x" + valid, 0},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			res := evalBuiltin(t, DetectorCodeJWTToken, MaskStyleReplace, 6, tc.text)
			require.Equal(t, tc.want, res.HitCount)
		})
	}

	res := evalBuiltin(t, DetectorCodeJWTToken, MaskStyleReplace, 6, "token "+valid)
	require.True(t, res.Masked)
	require.NotContains(t, res.MaskedText, "SflKxwRJSMeKKF2QT4fwpMeJf36POk6yJV_adQssw5c")
}

// TestBuiltinDBConnURI covers connection strings that carry a real password.
func TestBuiltinDBConnURI(t *testing.T) {
	cases := []struct {
		name string
		text string
		want int
	}{
		{"mysql with password", "mysql://admin:Xk9mQ2pL7v@db.internal:3306/app", 1},
		{"postgres with password", "postgresql://svc:Tz4Wq8Rn2K@10.0.0.5:5432/prod", 1},
		{"redis with password", "redis://cache:Yh7Bn3Vc9L@redis.internal:6379/0", 1},
		{"mongodb srv", "mongodb+srv://app:Mq5Zr1Xw8N@cluster.example.net/db", 1},
		{"jdbc mysql", "jdbc:mysql://root:Pa9Kd2Ls4F@127.0.0.1:3306/app", 1},
		{"amqp", "amqp://mq:Vb6Nc2Xz5J@rabbit.internal:5672/", 1},
		{"no userinfo", "postgres://db.internal:5432/app", 0},
		{"user without password", "postgres://svc@db.internal:5432/app", 0},
		// Java/Spring carry the credential as query parameters, with no "@".
		{"jdbc query password", "jdbc:mysql://10.0.0.1:3306/app?user=root&password=RealSecret99", 1},
		{"query password only", "postgres://db.internal:5432/app?password=Tz4Wq8Rn2K", 1},
		{"query password after other params", "jdbc:postgresql://10.0.0.1:5432/app?ssl=true&user=svc&password=Mq5Zr1Xw8N", 1},
		{"query placeholder password", "jdbc:mysql://10.0.0.1:3306/app?user=root&password=<password>", 0},
		{"query changeme password", "jdbc:mysql://10.0.0.1:3306/app?user=root&password=changeme", 0},
		{"query empty password", "jdbc:mysql://10.0.0.1:3306/app?user=root&password=", 0},
		{"query without a password param", "jdbc:mysql://10.0.0.1:3306/app?user=root&ssl=true", 0},
		{"placeholder password", "mysql://root:<password>@db.internal:3306/app", 0},
		{"placeholder stars", "mysql://root:****@db.internal:3306/app", 0},
		{"placeholder changeme", "mysql://root:changeme@db.internal:3306/app", 0},
		{"placeholder example", "postgres://user:example@db.internal:5432/app", 0},
		{"placeholder your_password", "postgres://user:your_password@db.internal:5432/app", 0},
		{"placeholder 123456", "mysql://root:123456@db.internal:3306/app", 0},
		{"repeated character", "mysql://root:xxxxxxxx@db.internal:3306/app", 0},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			res := evalBuiltin(t, DetectorCodeDBConnURI, MaskStyleReplace, 6, tc.text)
			require.Equal(t, tc.want, res.HitCount)
		})
	}

	res := evalBuiltin(t, DetectorCodeDBConnURI, MaskStyleReplace, 6,
		"连接串 mysql://admin:Xk9mQ2pL7v@db.internal:3306/app 请勿外传")
	require.True(t, res.Masked)
	require.NotContains(t, res.MaskedText, "Xk9mQ2pL7v")
}

// TestBuiltinInternalIP covers the RFC 1918 ranges and the version-number
// exclusion.
func TestBuiltinInternalIP(t *testing.T) {
	cases := []struct {
		name string
		text string
		want int
	}{
		{"10 slash 8", "内网地址 10.1.2.3 已开通", 1},
		{"172.16 slash 12 lower bound", "172.16.0.1", 1},
		{"172.31 slash 12 upper bound", "172.31.255.254", 1},
		{"192.168 slash 16", "192.168.1.100", 1},
		{"public address", "8.8.8.8", 0},
		{"172.15 is public", "172.15.0.1", 0},
		{"172.32 is public", "172.32.0.1", 0},
		{"octet out of range", "10.1.2.300", 0},
		{"octet out of range 2", "192.168.1.999", 0},
		{"version prefix v", "v10.1.2.3", 0},
		{"version word", "version 10.1.2.3", 0},
		{"chinese version word", "版本 10.1.2.3", 0},
		{"glued to a longer address", "110.1.2.3", 0},
		{"glued on the right", "10.1.2.34.5", 0},
		{"loopback is not RFC 1918", "127.0.0.1", 0},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			res := evalBuiltin(t, DetectorCodeInternalIP, MaskStyleReplace, 4, tc.text)
			require.Equal(t, tc.want, res.HitCount)
		})
	}

	res := evalBuiltin(t, DetectorCodeInternalIP, MaskStyleReplace, 4, "地址 10.1.2.3")
	require.True(t, res.Masked)
	require.Equal(t, "地址 [REDACTED]", res.MaskedText)
}

// TestBuiltinCNPlate covers the mainland plate shapes, including the
// new-energy rule.
func TestBuiltinCNPlate(t *testing.T) {
	cases := []struct {
		name string
		text string
		want int
	}{
		{"ordinary plate", "车牌 京A12345 已登记", 1},
		{"ordinary plate with separator", "粤B·12345", 1},
		{"new energy small vehicle", "沪AD12345", 1},
		{"new energy large vehicle", "粤B12345D", 1},
		{"new energy F suffix", "京A12345F", 1},
		{"letter I is never issued", "京I12345", 0},
		{"letter O is never issued", "京O12345", 0},
		{"four characters", "京A1234", 0},
		{"six characters without D or F", "京A123456", 0},
		{"unknown province", "甲A12345", 0},
		{"glued to a longer token", "X京A12345", 0},
		{"glued on the right", "京A12345X", 0},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			res := evalBuiltin(t, DetectorCodeCNPlate, MaskStyleKeep34, 3, tc.text)
			require.Equal(t, tc.want, res.HitCount)
		})
	}

	// A plate is shorter than the nine runes keep_3_4 needs, so the style
	// degrades to the replacement. That is the engine's documented fallback and
	// it still hides the value, which is what matters.
	res := evalBuiltin(t, DetectorCodeCNPlate, MaskStyleKeep34, 3, "车牌 京A12345")
	require.True(t, res.Masked)
	require.Equal(t, "车牌 [REDACTED]", res.MaskedText)
}

// TestBuiltinCNTravelID covers the three travel-document shapes and the context
// gate that keeps the eight-digit Taiwan permit from matching every number.
func TestBuiltinCNTravelID(t *testing.T) {
	cases := []struct {
		name string
		text string
		want int
	}{
		{"passport with context", "护照号 E12345678", 1},
		{"passport with 证件号", "证件号：G87654321", 1},
		{"home return permit", "往来港澳通行证 H12345678", 1},
		{"home return permit long", "回乡证 M1234567890", 1},
		{"taiwan permit", "台胞证 12345678", 1},
		{"passport without context", "编号 E12345678", 0},
		{"taiwan shape without context", "订单号 12345678", 0},
		{"passport too short", "护照号 E1234567", 0},
		{"passport glued to digits", "护照号 E123456789", 0},
		{"context word too far away", "护照号" +
			"一二三四五六七八九十一二三四五六七八九十" + " E12345678", 0},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			res := evalBuiltin(t, DetectorCodeCNTravelID, MaskStyleReplace, 4, tc.text)
			require.Equal(t, tc.want, res.HitCount)
		})
	}

	res := evalBuiltin(t, DetectorCodeCNTravelID, MaskStyleReplace, 4, "护照号 E12345678")
	require.True(t, res.Masked)
	require.Equal(t, "护照号 [REDACTED]", res.MaskedText)
}

// TestBuiltinCNCodesAreRegistered: a builtin rule bound to a code the engine
// does not implement is dropped at compile time, so the six new codes must be
// accepted by DetectorCode.valid and reach the dispatch.
func TestBuiltinCNCodesAreRegistered(t *testing.T) {
	for _, code := range []DetectorCode{
		DetectorCodeUSCCCN, DetectorCodeJWTToken, DetectorCodeDBConnURI,
		DetectorCodeInternalIP, DetectorCodeCNPlate, DetectorCodeCNTravelID,
	} {
		require.True(t, code.valid(), "%s must be a known detector code", code)
	}
}
