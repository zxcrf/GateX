//go:build unit

package gatex

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"

	"github.com/Wei-Shaw/sub2api/internal/gatex/guard"
	servermiddleware "github.com/Wei-Shaw/sub2api/internal/server/middleware"
	"github.com/Wei-Shaw/sub2api/internal/service"
)

// guardTestKeyID is the API key every case authenticates as.
const guardTestKeyID int64 = 7

// guardTestContext builds the gin context the gateway middleware sees: a JSON
// POST carrying an authenticated API key.
func guardTestContext(t *testing.T, method, path, body string) (*gin.Context, *httptest.ResponseRecorder) {
	t.Helper()
	gin.SetMode(gin.TestMode)
	rec := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(rec)
	c.Request = httptest.NewRequest(method, path, strings.NewReader(body))
	c.Request.Header.Set("Content-Type", "application/json")
	c.Set(string(servermiddleware.ContextKeyAPIKey), &service.APIKey{ID: guardTestKeyID, UserID: 3})
	return c, rec
}

// guardTestModule wraps one guard service in the module the middleware hangs off.
func guardTestModule(svc *guard.Service) *Module { return &Module{Guard: svc} }

// guardTestSnapshot builds a snapshot the engine can evaluate without a
// database. Only the builtin recognisers are populated: the keyword and regex
// paths need the unexported automaton and compiled-regex types, so they stay
// nil and contribute no hits.
func guardTestSnapshot(policy guard.Policy, keys map[int64]guard.KeyPolicy, builtins map[guard.DetectorCode]guard.Rule) *guard.CompiledSnapshot {
	return &guard.CompiledSnapshot{
		Policy:      policy,
		KeyPolicies: keys,
		Rules: &guard.CompiledRuleSet{
			SnapshotVersion: 1,
			RuleCount:       len(builtins),
			Builtins:        builtins,
		},
	}
}

// guardTestService returns a real *guard.Service with snap installed. A nil
// snapshot leaves the engine in its cold-start state, which is what the
// fail_open / fail_closed cases need.
func guardTestService(t *testing.T, snap *guard.CompiledSnapshot, opts ...guard.RuntimeOptions) *guard.Service {
	t.Helper()
	svc := guard.NewService(nil, nil, nil, opts...)
	if snap != nil {
		svc.SetSnapshotForTest(snap)
	}
	return svc
}

// guardTestPolicy is the enabled policy the detection cases start from. The
// sensitive threshold sits above every rule level so a case only sees
// hard_filter when it asks for it.
func guardTestPolicy() guard.Policy {
	return guard.Policy{
		Enabled:                 true,
		FailMode:                guard.FailModeOpen,
		SensitiveLevelThreshold: 7,
		SensitiveDefaultAction:  guard.ActionHardFilter,
		PIIEnabled:              true,
		BlockHTTPStatus:         http.StatusForbidden,
		BlockMessage:            "blocked by the test policy",
		PolicyVersion:           1,
	}
}

// unreadableBody fails the test if the guard reads the request body at all.
type unreadableBody struct{ t *testing.T }

func (b unreadableBody) Read([]byte) (int, error) {
	b.t.Helper()
	b.t.Fatal("the guard read the request body when it should not have")
	return 0, io.EOF
}

func (b unreadableBody) Close() error { return nil }

// The three bodies below carry one builtin hit each: a PEM private key for the
// block cases and a mainland mobile number for the mask and grading cases.
const (
	guardTestPrivateKeyBody   = `{"model":"gpt-4o","messages":[{"role":"user","content":"here is my key\n-----BEGIN RSA PRIVATE KEY-----\nMIIEowIBAAKCAQEA\n-----END RSA PRIVATE KEY-----"}]}`
	guardTestGeminiKeyBody    = `{"contents":[{"parts":[{"text":"-----BEGIN RSA PRIVATE KEY-----\nMIIEowIBAAKCAQEA\n-----END RSA PRIVATE KEY-----"}]}]}`
	guardTestPhoneBody        = `{"model":"gpt-4o","messages":[{"role":"user","content":"call 13812345678 now"}],"temperature":0.5}`
	guardTestAnthropicKeyBody = `{"model":"claude-3","max_tokens":16,"messages":[{"role":"user","content":[{"type":"text","text":"-----BEGIN RSA PRIVATE KEY-----\nMIIEowIBAAKCAQEA\n-----END RSA PRIVATE KEY-----"}]}]}`
)

// guardTestPrivateKeyRule is the builtin rule the block cases bind.
func guardTestPrivateKeyRule() guard.Rule {
	return guard.Rule{
		ID:           11,
		RuleType:     guard.RuleTypeBuiltin,
		Category:     "secret",
		Name:         "private key",
		DetectorCode: guard.DetectorCodePrivateKey,
		Action:       guard.ActionBlock,
		DataLevel:    5,
		Enabled:      true,
	}
}

// guardTestPhoneRule is the builtin rule the mask and grading cases bind.
func guardTestPhoneRule(id int64, action guard.Action, level int16) guard.Rule {
	return guard.Rule{
		ID:           id,
		RuleType:     guard.RuleTypeBuiltin,
		Category:     "pii",
		Name:         "phone",
		DetectorCode: guard.DetectorCodePhoneCN,
		Action:       action,
		MaskStyle:    guard.MaskStyleKeep34,
		DataLevel:    level,
		Enabled:      true,
	}
}

// TestGuardGatewaySkipsNonPost: only a JSON POST is inspected, so a GET body is
// never read.
func TestGuardGatewaySkipsNonPost(t *testing.T) {
	svc := guardTestService(t, guardTestSnapshot(guardTestPolicy(), nil, nil))
	c, _ := guardTestContext(t, http.MethodGet, "/v1/chat/completions", `{"messages":[]}`)
	body := unreadableBody{t: t}
	c.Request.Body = body

	require.True(t, guardTestModule(svc).guardAllows(c))
	require.Equal(t, body, c.Request.Body, "a GET body is never read")
}

// TestGuardGatewayInspectsBinaryContentType: a binary Content-Type is not a
// reason to skip either. The gateway parses a guard route as JSON whatever the
// header says, so "application/octet-stream" or "multipart/form-data" carrying a
// JSON body must still be graded — otherwise the header is a bypass again.
func TestGuardGatewayInspectsBinaryContentType(t *testing.T) {
	for _, ct := range []string{"application/octet-stream", "image/png", "multipart/form-data; boundary=x"} {
		t.Run(ct, func(t *testing.T) {
			svc := guardTestService(t, guardTestSnapshot(guardTestPolicy(), nil, map[guard.DetectorCode]guard.Rule{
				guard.DetectorCodePrivateKey: guardTestPrivateKeyRule(),
			}))
			c, rec := guardTestContext(t, http.MethodPost, "/v1/chat/completions", guardTestPrivateKeyBody)
			c.Request.Header.Set("Content-Type", ct)

			require.False(t, guardTestModule(svc).guardAllows(c),
				"a JSON body must be graded whatever the Content-Type says")
			require.True(t, c.IsAborted())
			require.Equal(t, http.StatusForbidden, rec.Code)
		})
	}
}

// TestGuardGatewayPassesRealMultipartThrough: a body that really is a file
// upload is not JSON, so the extractor rejects it and the request goes on to the
// handler untouched — the guard must not block it and must leave it readable.
func TestGuardGatewayPassesRealMultipartThrough(t *testing.T) {
	const multipartBody = "--x\r\nContent-Disposition: form-data; name=\"f\"; filename=\"a.bin\"\r\n\r\n\x00\x01\x02\r\n--x--\r\n"
	svc := guardTestService(t, guardTestSnapshot(guardTestPolicy(), nil, map[guard.DetectorCode]guard.Rule{
		guard.DetectorCodePrivateKey: guardTestPrivateKeyRule(),
	}))
	c, rec := guardTestContext(t, http.MethodPost, "/v1/chat/completions", multipartBody)
	c.Request.Header.Set("Content-Type", "multipart/form-data; boundary=x")

	require.True(t, guardTestModule(svc).guardAllows(c), "a non-JSON upload is not a guard decision")
	require.False(t, c.IsAborted())
	require.Equal(t, http.StatusOK, rec.Code, "nothing was written")

	// The handler must still be able to read the body the guard consumed.
	rest, err := io.ReadAll(c.Request.Body)
	require.NoError(t, err)
	require.Equal(t, multipartBody, string(rest))
}

// TestGuardGatewayInspectsUTF8BOMBody: a UTF-8 BOM in front of the JSON makes
// gjson reject the body, so without stripping it the guard would pass the
// request through while the gateway's own parser still read the prompt.
func TestGuardGatewayInspectsUTF8BOMBody(t *testing.T) {
	svc := guardTestService(t, guardTestSnapshot(guardTestPolicy(), nil, map[guard.DetectorCode]guard.Rule{
		guard.DetectorCodePrivateKey: guardTestPrivateKeyRule(),
	}))
	c, rec := guardTestContext(t, http.MethodPost, "/v1/chat/completions", "\xef\xbb\xbf"+guardTestPrivateKeyBody)

	require.False(t, guardTestModule(svc).guardAllows(c),
		"a BOM-prefixed JSON body must be graded like the same body without one")
	require.True(t, c.IsAborted())
	require.Equal(t, http.StatusForbidden, rec.Code)
}

// TestGuardGatewaySkipsUnknownRoute: a route the extractor does not know is not
// worth reading, whatever its Content-Type.
func TestGuardGatewaySkipsUnknownRoute(t *testing.T) {
	svc := guardTestService(t, guardTestSnapshot(guardTestPolicy(), nil, nil))
	c, _ := guardTestContext(t, http.MethodPost, "/v1/not-a-guard-route", `{"input":"hi"}`)
	body := unreadableBody{t: t}
	c.Request.Body = body

	require.True(t, guardTestModule(svc).guardAllows(c))
	require.Equal(t, body, c.Request.Body, "an unknown route is never read")
}

// TestGuardGatewayInspectsNonJSONContentType: the gateway parses a guard route
// as JSON whatever the Content-Type says, so a non-JSON header must not skip
// inspection. Before this was fixed, "Content-Type: text/plain" carried a
// blocked prompt straight through to the model.
func TestGuardGatewayInspectsNonJSONContentType(t *testing.T) {
	for _, ct := range []string{"text/plain", "application/x-www-form-urlencoded", ""} {
		t.Run("ct="+ct, func(t *testing.T) {
			svc := guardTestService(t, guardTestSnapshot(guardTestPolicy(), nil, map[guard.DetectorCode]guard.Rule{
				guard.DetectorCodePrivateKey: guardTestPrivateKeyRule(),
			}))
			c, rec := guardTestContext(t, http.MethodPost, "/v1/chat/completions", guardTestPrivateKeyBody)
			c.Request.Header.Set("Content-Type", ct)

			require.False(t, guardTestModule(svc).guardAllows(c),
				"a JSON body must be inspected whatever the Content-Type says")
			require.True(t, c.IsAborted())
			require.Equal(t, http.StatusForbidden, rec.Code)
		})
	}
}

// TestGuardGatewayFailOpenWithoutSnapshot: the default cold-start mode lets the
// request through.
func TestGuardGatewayFailOpenWithoutSnapshot(t *testing.T) {
	svc := guardTestService(t, nil)
	c, rec := guardTestContext(t, http.MethodPost, "/v1/chat/completions", `{"messages":[]}`)

	require.True(t, guardTestModule(svc).guardAllows(c))
	require.False(t, c.IsAborted())
	require.Equal(t, http.StatusOK, rec.Code, "nothing was written")
}

// TestGuardGatewayFailClosedWithoutSnapshot: fail_closed refuses the request
// with 503 and the OpenAI error envelope.
func TestGuardGatewayFailClosedWithoutSnapshot(t *testing.T) {
	svc := guardTestService(t, nil, guard.RuntimeOptions{ColdStartFailMode: guard.FailModeClosed})
	c, rec := guardTestContext(t, http.MethodPost, "/v1/chat/completions", `{"messages":[]}`)

	require.False(t, guardTestModule(svc).guardAllows(c))
	require.True(t, c.IsAborted())
	require.Equal(t, http.StatusServiceUnavailable, rec.Code)

	var payload struct {
		Error struct {
			Type    string `json:"type"`
			Code    string `json:"code"`
			Message string `json:"message"`
		} `json:"error"`
	}
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &payload))
	require.Equal(t, "permission_error", payload.Error.Type)
	require.Equal(t, "guard_blocked", payload.Error.Code)
}

// TestGuardGatewaySkipsBodyWhenDisabled: the master switch is off, so the body
// is not read at all.
func TestGuardGatewaySkipsBodyWhenDisabled(t *testing.T) {
	policy := guardTestPolicy()
	policy.Enabled = false
	svc := guardTestService(t, guardTestSnapshot(policy, nil, nil))
	c, _ := guardTestContext(t, http.MethodPost, "/v1/chat/completions", `{"messages":[]}`)
	body := unreadableBody{t: t}
	c.Request.Body = body

	require.True(t, guardTestModule(svc).guardAllows(c))
	require.Equal(t, body, c.Request.Body, "the master switch is off: no body read")
}

// TestGuardGatewayFullBypassKeySetsCompliance: a fully exempt key costs no body
// read, but its default level still grades the request.
func TestGuardGatewayFullBypassKeySetsCompliance(t *testing.T) {
	keys := map[int64]guard.KeyPolicy{
		guardTestKeyID: {
			APIKeyID:         guardTestKeyID,
			DefaultDataLevel: 5,
			ExemptMode:       guard.ExemptModeFullBypass,
		},
	}
	svc := guardTestService(t, guardTestSnapshot(guardTestPolicy(), keys, nil))
	c, _ := guardTestContext(t, http.MethodPost, "/v1/chat/completions", `{"messages":[]}`)
	body := unreadableBody{t: t}
	c.Request.Body = body

	require.True(t, guardTestModule(svc).guardAllows(c))
	require.Equal(t, body, c.Request.Body, "a fully exempt key costs no body read")

	req, ok := service.GatexComplianceRequirementFromContext(c.Request.Context())
	require.True(t, ok)
	require.EqualValues(t, 5, req.DataLevel)
	require.False(t, req.RequireInternal)
}

// TestGuardGatewayBlocksOnBuiltinHit: a block rule answers 403 in the OpenAI
// envelope and aborts the context.
func TestGuardGatewayBlocksOnBuiltinHit(t *testing.T) {
	svc := guardTestService(t, guardTestSnapshot(guardTestPolicy(), nil, map[guard.DetectorCode]guard.Rule{
		guard.DetectorCodePrivateKey: guardTestPrivateKeyRule(),
	}))
	c, rec := guardTestContext(t, http.MethodPost, "/v1/chat/completions", guardTestPrivateKeyBody)

	require.False(t, guardTestModule(svc).guardAllows(c))
	require.True(t, c.IsAborted())
	require.Equal(t, http.StatusForbidden, rec.Code)

	var payload struct {
		Error struct {
			Type    string `json:"type"`
			Code    string `json:"code"`
			Message string `json:"message"`
		} `json:"error"`
	}
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &payload))
	// permission_error is a type the OpenAI SDK knows; the stable code is what
	// a caller branches on.
	require.Equal(t, "permission_error", payload.Error.Type)
	require.Equal(t, "guard_blocked", payload.Error.Code)
	require.Equal(t, "blocked by the test policy", payload.Error.Message)
}

// TestGuardGatewayBlocksInAnthropicEnvelope: /v1/messages must answer with the
// Anthropic error shape, whose type is one the SDK recognises.
func TestGuardGatewayBlocksInAnthropicEnvelope(t *testing.T) {
	svc := guardTestService(t, guardTestSnapshot(guardTestPolicy(), nil, map[guard.DetectorCode]guard.Rule{
		guard.DetectorCodePrivateKey: guardTestPrivateKeyRule(),
	}))
	c, rec := guardTestContext(t, http.MethodPost, "/v1/messages", guardTestAnthropicKeyBody)

	require.False(t, guardTestModule(svc).guardAllows(c))
	require.True(t, c.IsAborted())
	require.Equal(t, http.StatusForbidden, rec.Code)

	var payload struct {
		Type  string `json:"type"`
		Error struct {
			Type    string `json:"type"`
			Message string `json:"message"`
		} `json:"error"`
	}
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &payload))
	require.Equal(t, "error", payload.Type)
	require.Equal(t, "permission_error", payload.Error.Type)
	require.Equal(t, "blocked by the test policy", payload.Error.Message)
}

// TestGuardGatewayGeminiNotReadyIs503: a 503 must not claim PERMISSION_DENIED.
func TestGuardGatewayGeminiNotReadyIs503(t *testing.T) {
	svc := guardTestService(t, nil)
	m := guardTestModule(svc)
	m.Guard = guardTestService(t, nil, guard.RuntimeOptions{ColdStartFailMode: guard.FailModeClosed})
	c, rec := guardTestContext(t, http.MethodPost, "/v1beta/models/gemini-pro:generateContent", guardTestGeminiKeyBody)

	require.False(t, m.guardAllows(c))
	require.Equal(t, http.StatusServiceUnavailable, rec.Code)

	var payload struct {
		Error struct {
			Code   int    `json:"code"`
			Status string `json:"status"`
		} `json:"error"`
	}
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &payload))
	require.Equal(t, http.StatusServiceUnavailable, payload.Error.Code)
	// The repository maps every 5xx to INTERNAL; the point of the assertion is
	// that the status follows the code instead of claiming PERMISSION_DENIED.
	require.Equal(t, "INTERNAL", payload.Error.Status)
}

// TestGuardGatewayBlocksInGeminiEnvelope: the same refusal on a Gemini route
// uses the Gemini error shape.
func TestGuardGatewayBlocksInGeminiEnvelope(t *testing.T) {
	svc := guardTestService(t, guardTestSnapshot(guardTestPolicy(), nil, map[guard.DetectorCode]guard.Rule{
		guard.DetectorCodePrivateKey: guardTestPrivateKeyRule(),
	}))
	c, rec := guardTestContext(t, http.MethodPost, "/v1beta/models/gemini-pro:generateContent", guardTestGeminiKeyBody)

	require.False(t, guardTestModule(svc).guardAllows(c))
	require.True(t, c.IsAborted())
	require.Equal(t, http.StatusForbidden, rec.Code)

	var payload struct {
		Error struct {
			Code    int    `json:"code"`
			Message string `json:"message"`
			Status  string `json:"status"`
		} `json:"error"`
	}
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &payload))
	require.Equal(t, http.StatusForbidden, payload.Error.Code)
	require.Equal(t, "PERMISSION_DENIED", payload.Error.Status)
	require.Equal(t, "blocked by the test policy", payload.Error.Message)
}

// TestGuardGatewayMasksBuiltinHit covers the mask path end to end: the handler
// must read the masked document, not the original.
//
// The deferred ResetRequestBody is a closure on purpose. A plain defer would
// evaluate its argument at the defer statement, capture the pre-rewrite slice,
// and undo the rewrite on the way out — which is exactly the bug this test
// caught.
func TestGuardGatewayMasksBuiltinHit(t *testing.T) {
	svc := guardTestService(t, guardTestSnapshot(guardTestPolicy(), nil, map[guard.DetectorCode]guard.Rule{
		guard.DetectorCodePhoneCN: guardTestPhoneRule(12, guard.ActionMask, 1),
	}))
	m := guardTestModule(svc)

	// The engine masks the phone number and rewriteMasked splices it back into
	// the document without touching the other fields.
	ex, ok := guard.ExtractRequest("/v1/chat/completions", []byte(guardTestPhoneBody))
	require.True(t, ok)
	verdicts, agg, err := m.evaluateFields(context.Background(), svc, ex, guardTestKeyID, 0)
	require.NoError(t, err)
	require.Equal(t, guard.ActionMask, agg.FinalAction)

	rewritten, changed := rewriteMasked([]byte(guardTestPhoneBody), verdicts)
	require.True(t, changed)
	var masked struct {
		Model       string  `json:"model"`
		Temperature float64 `json:"temperature"`
		Messages    []struct {
			Content string `json:"content"`
		} `json:"messages"`
	}
	require.NoError(t, json.Unmarshal(rewritten, &masked))
	require.Len(t, masked.Messages, 1)
	require.Equal(t, "call 138****5678 now", masked.Messages[0].Content)
	require.Equal(t, "gpt-4o", masked.Model, "the untouched fields survive byte for byte")
	require.Equal(t, 0.5, masked.Temperature)

	// End to end: the closure form of the deferred reset is what makes the
	// rewrite survive, so the handler reads the masked document.
	c, _ := guardTestContext(t, http.MethodPost, "/v1/chat/completions", guardTestPhoneBody)
	require.True(t, m.guardAllows(c))

	raw, err := io.ReadAll(c.Request.Body)
	require.NoError(t, err)
	require.Contains(t, string(raw), "138****5678", "the handler must read the masked text")
	require.NotContains(t, string(raw), "13812345678", "the plaintext must not reach the handler")
}

// TestGuardGatewayHardFilterRequiresInternal: a hit above the sensitive
// threshold routes the request to an internal account.
func TestGuardGatewayHardFilterRequiresInternal(t *testing.T) {
	policy := guardTestPolicy()
	policy.SensitiveLevelThreshold = 4
	policy.SensitiveDefaultAction = guard.ActionHardFilter
	svc := guardTestService(t, guardTestSnapshot(policy, nil, map[guard.DetectorCode]guard.Rule{
		guard.DetectorCodePhoneCN: guardTestPhoneRule(13, guard.ActionWarn, 5),
	}))
	c, _ := guardTestContext(t, http.MethodPost, "/v1/chat/completions", guardTestPhoneBody)

	require.True(t, guardTestModule(svc).guardAllows(c))

	req, ok := service.GatexComplianceRequirementFromContext(c.Request.Context())
	require.True(t, ok)
	require.EqualValues(t, 5, req.DataLevel)
	require.True(t, req.RequireInternal)
}

// TestGuardGatewayLowLevelHitSetsNoCompliance: a level-1 hit that is not a
// hard_filter asks nothing of the account.
func TestGuardGatewayLowLevelHitSetsNoCompliance(t *testing.T) {
	svc := guardTestService(t, guardTestSnapshot(guardTestPolicy(), nil, map[guard.DetectorCode]guard.Rule{
		guard.DetectorCodePhoneCN: guardTestPhoneRule(14, guard.ActionWarn, 1),
	}))
	c, _ := guardTestContext(t, http.MethodPost, "/v1/chat/completions", guardTestPhoneBody)

	require.True(t, guardTestModule(svc).guardAllows(c))

	_, ok := service.GatexComplianceRequirementFromContext(c.Request.Context())
	require.False(t, ok, "a level-1 warn needs nothing from the account")
}

// TestGuardGatewayPassesInvalidJSONThrough: a body the extractor cannot parse is
// forwarded unchanged, even when a block rule is loaded.
func TestGuardGatewayPassesInvalidJSONThrough(t *testing.T) {
	svc := guardTestService(t, guardTestSnapshot(guardTestPolicy(), nil, map[guard.DetectorCode]guard.Rule{
		guard.DetectorCodePrivateKey: guardTestPrivateKeyRule(),
	}))
	const broken = `{"messages":[{"content":"-----BEGIN RSA PRIVATE KEY-----`
	c, _ := guardTestContext(t, http.MethodPost, "/v1/chat/completions", broken)

	require.True(t, guardTestModule(svc).guardAllows(c))

	raw, err := io.ReadAll(c.Request.Body)
	require.NoError(t, err)
	require.Equal(t, broken, string(raw))
}

// TestParseHeaderLevel: anything outside 1..7 is ignored, so a client cannot
// lower its own grade with a malformed header.
func TestParseHeaderLevel(t *testing.T) {
	for _, tc := range []struct {
		name string
		in   string
		want int16
	}{
		{"one", "1", 1},
		{"seven", "7", 7},
		{"zero", "0", 0},
		{"eight", "8", 0},
		{"empty", "", 0},
		{"two digits", "12", 0},
		{"not a digit", "x", 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			require.Equal(t, tc.want, parseHeaderLevel(tc.in))
		})
	}
}

// TestGuardGatewayWritesVerdictHeaders: a request that was hit or disposed of
// carries its verdict in the response headers, so a caller can tell it was
// masked, downgraded or routed without reading the audit table. A clean pass
// writes nothing at all.
func TestGuardGatewayWritesVerdictHeaders(t *testing.T) {
	t.Run("warn", func(t *testing.T) {
		svc := guardTestService(t, guardTestSnapshot(guardTestPolicy(), nil, map[guard.DetectorCode]guard.Rule{
			guard.DetectorCodePhoneCN: guardTestPhoneRule(21, guard.ActionWarn, 3),
		}))
		c, rec := guardTestContext(t, http.MethodPost, "/v1/chat/completions", guardTestPhoneBody)

		require.True(t, guardTestModule(svc).guardAllows(c))
		require.Equal(t, "warn", rec.Header().Get("X-Gatex-Guard-Action"))
		require.Equal(t, "3", rec.Header().Get("X-Gatex-Guard-Data-Level"))
	})

	t.Run("mask", func(t *testing.T) {
		svc := guardTestService(t, guardTestSnapshot(guardTestPolicy(), nil, map[guard.DetectorCode]guard.Rule{
			guard.DetectorCodePhoneCN: guardTestPhoneRule(22, guard.ActionMask, 2),
		}))
		c, rec := guardTestContext(t, http.MethodPost, "/v1/chat/completions", guardTestPhoneBody)

		require.True(t, guardTestModule(svc).guardAllows(c))
		require.Equal(t, "mask", rec.Header().Get("X-Gatex-Guard-Action"))
		require.Equal(t, "2", rec.Header().Get("X-Gatex-Guard-Data-Level"))
	})

	t.Run("hard_filter", func(t *testing.T) {
		// The rule itself only warns; the level above the sensitive threshold
		// is what escalates the verdict to hard_filter.
		policy := guardTestPolicy()
		policy.SensitiveLevelThreshold = 4
		policy.SensitiveDefaultAction = guard.ActionHardFilter
		svc := guardTestService(t, guardTestSnapshot(policy, nil, map[guard.DetectorCode]guard.Rule{
			guard.DetectorCodePhoneCN: guardTestPhoneRule(23, guard.ActionWarn, 5),
		}))
		c, rec := guardTestContext(t, http.MethodPost, "/v1/chat/completions", guardTestPhoneBody)

		require.True(t, guardTestModule(svc).guardAllows(c))
		require.Equal(t, "hard_filter", rec.Header().Get("X-Gatex-Guard-Action"))
		require.Equal(t, "5", rec.Header().Get("X-Gatex-Guard-Data-Level"))
	})

	t.Run("clean allow", func(t *testing.T) {
		svc := guardTestService(t, guardTestSnapshot(guardTestPolicy(), nil, nil))
		c, rec := guardTestContext(t, http.MethodPost, "/v1/chat/completions",
			`{"model":"gpt-4o","messages":[{"role":"user","content":"hello"}]}`)

		require.True(t, guardTestModule(svc).guardAllows(c))
		require.False(t, c.IsAborted())
		require.Empty(t, rec.Header().Get("X-Gatex-Guard-Action"),
			"a clean pass must not add a header to every normal request")
		require.Empty(t, rec.Header().Get("X-Gatex-Guard-Data-Level"))
	})
}

// TestGuardGatewayFailClosedEnvelopePerProtocol: with ColdStartFailMode
// fail_closed and no snapshot (the state a cold start with an unreachable
// database leaves behind), every protocol must answer 503 in its own envelope
// and say why. The message is what an operator greps for; the envelope is what
// the SDK parses.
func TestGuardGatewayFailClosedEnvelopePerProtocol(t *testing.T) {
	cases := []struct {
		name string
		path string
		body string
	}{
		{"openai_chat", "/v1/chat/completions", `{"model":"gpt-4o","messages":[{"role":"user","content":"hi"}]}`},
		{"anthropic", "/v1/messages", `{"model":"claude-3","max_tokens":8,"messages":[{"role":"user","content":"hi"}]}`},
		{"gemini", "/v1beta/models/gemini-pro:generateContent", `{"contents":[{"parts":[{"text":"hi"}]}]}`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			svc := guardTestService(t, nil, guard.RuntimeOptions{ColdStartFailMode: guard.FailModeClosed})
			c, rec := guardTestContext(t, http.MethodPost, tc.path, tc.body)

			require.False(t, guardTestModule(svc).guardAllows(c))
			require.True(t, c.IsAborted())
			require.Equal(t, http.StatusServiceUnavailable, rec.Code)
			require.Contains(t, rec.Body.String(), "security guard is not ready",
				"the refusal must name the guard, not look like an upstream failure")
		})
	}
}

// GATEX-HOOK: field cache
// guardTestLongText is a field large enough to be worth caching: the cache
// ignores anything below its 512-byte floor, and a real conversation turn is
// far larger than that.
func guardTestLongText() string { return strings.Repeat("hello world ", 700) }

// guardTestLongBody wraps guardTestLongText in a chat body.
func guardTestLongBody() string {
	return `{"model":"gpt-4o","messages":[{"role":"user","content":"` + guardTestLongText() + `"}]}`
}

// guardTestExtract extracts a body the way the middleware does, failing the test
// when the route or the body is not one the extractor knows.
func guardTestExtract(t *testing.T, path, body string) guard.ExtractedRequest {
	t.Helper()
	ex, ok := guard.ExtractRequest(path, []byte(body))
	require.True(t, ok)
	return ex
}

// TestGuardGatewayFieldCacheHit: the same long field sent twice is graded once.
// The second request is served from the in-process tier, and the verdict is the
// same one the engine produced.
func TestGuardGatewayFieldCacheHit(t *testing.T) {
	svc := guardTestService(t, guardTestSnapshot(guardTestPolicy(), nil, nil))
	m := guardTestModule(svc)
	ex := guardTestExtract(t, "/v1/chat/completions", guardTestLongBody())

	_, first, err := m.evaluateFields(context.Background(), svc, ex, guardTestKeyID, 0)
	require.NoError(t, err)
	require.Equal(t, guard.ActionAllow, first.FinalAction)
	require.Zero(t, svc.RuntimeStatus().CacheL1Hits, "the first request is a miss")
	require.EqualValues(t, 1, svc.RuntimeStatus().CacheMisses)

	_, second, err := m.evaluateFields(context.Background(), svc, ex, guardTestKeyID, 0)
	require.NoError(t, err)
	require.Equal(t, first.FinalAction, second.FinalAction)
	require.Equal(t, first.DataLevel, second.DataLevel)
	require.Equal(t, first.HitCount, second.HitCount)
	require.EqualValues(t, 1, svc.RuntimeStatus().CacheL1Hits, "the second request is served from L1")
}

// TestGuardGatewayFieldCacheNotPoisonedByExemptKey: a category_exempt key drops
// the pii hit, so the text looks clean to it. That verdict must never reach the
// shared cache: the next plain key sending the same text would skip detection
// and the phone number would reach the model in the clear.
func TestGuardGatewayFieldCacheNotPoisonedByExemptKey(t *testing.T) {
	const exemptKeyID int64 = 9
	keys := map[int64]guard.KeyPolicy{
		exemptKeyID: {
			APIKeyID:         exemptKeyID,
			ExemptMode:       guard.ExemptModeCategoryExempt,
			ExemptCategories: []string{"pii"},
		},
	}
	svc := guardTestService(t, guardTestSnapshot(guardTestPolicy(), keys, map[guard.DetectorCode]guard.Rule{
		guard.DetectorCodePhoneCN: guardTestPhoneRule(31, guard.ActionMask, 1),
	}))
	m := guardTestModule(svc)
	body := `{"model":"gpt-4o","messages":[{"role":"user","content":"call 13812345678 now ` +
		strings.Repeat("filler ", 1000) + `"}]}`
	ex := guardTestExtract(t, "/v1/chat/completions", body)

	// The exempt key sees a clean request: the hit was dropped by its category
	// exemption, not by the engine finding nothing.
	_, exempt, err := m.evaluateFields(context.Background(), svc, ex, exemptKeyID, 0)
	require.NoError(t, err)
	require.Equal(t, guard.ActionAllow, exempt.FinalAction)
	require.Zero(t, exempt.HitCount)

	// The plain key must still see the phone number.
	verdicts, plain, err := m.evaluateFields(context.Background(), svc, ex, guardTestKeyID, 0)
	require.NoError(t, err)
	require.Equal(t, guard.ActionMask, plain.FinalAction)
	require.Equal(t, 1, plain.HitCount)
	require.True(t, plain.Masked)

	rewritten, changed := rewriteMasked([]byte(body), verdicts)
	require.True(t, changed)
	require.Contains(t, string(rewritten), "138****5678")
	require.NotContains(t, string(rewritten), "13812345678",
		"an exempt key must not hand its exemption to every other key")
}

// TestGuardGatewayFieldCacheSkipsSensitiveHits: a field the engine found
// something in is never remembered as clean, so the second request is graded
// again and reaches the same verdict.
func TestGuardGatewayFieldCacheSkipsSensitiveHits(t *testing.T) {
	t.Run("mask", func(t *testing.T) {
		svc := guardTestService(t, guardTestSnapshot(guardTestPolicy(), nil, map[guard.DetectorCode]guard.Rule{
			guard.DetectorCodePhoneCN: guardTestPhoneRule(32, guard.ActionMask, 1),
		}))
		m := guardTestModule(svc)
		ex := guardTestExtract(t, "/v1/chat/completions",
			`{"model":"gpt-4o","messages":[{"role":"user","content":"call 13812345678 now `+
				strings.Repeat("filler ", 1000)+`"}]}`)

		for i := 0; i < 2; i++ {
			_, agg, err := m.evaluateFields(context.Background(), svc, ex, guardTestKeyID, 0)
			require.NoError(t, err)
			require.Equal(t, guard.ActionMask, agg.FinalAction, "run %d", i)
			require.Equal(t, 1, agg.HitCount, "a hit is never cached, run %d", i)
		}
		st := svc.RuntimeStatus()
		require.Zero(t, st.CacheL1Hits)
		require.Zero(t, st.CacheL2Hits)
		require.EqualValues(t, 2, st.CacheMisses, "both runs reached the engine")
	})

	t.Run("block", func(t *testing.T) {
		svc := guardTestService(t, guardTestSnapshot(guardTestPolicy(), nil, map[guard.DetectorCode]guard.Rule{
			guard.DetectorCodePrivateKey: guardTestPrivateKeyRule(),
		}))
		m := guardTestModule(svc)
		ex := guardTestExtract(t, "/v1/chat/completions",
			`{"model":"gpt-4o","messages":[{"role":"user","content":"-----BEGIN RSA PRIVATE KEY-----\nMIIEowIBAAKCAQEA\n-----END RSA PRIVATE KEY----- `+
				strings.Repeat("filler ", 1000)+`"}]}`)

		for i := 0; i < 2; i++ {
			_, agg, err := m.evaluateFields(context.Background(), svc, ex, guardTestKeyID, 0)
			require.NoError(t, err)
			require.Equal(t, guard.ActionBlock, agg.FinalAction, "run %d", i)
		}
		require.Zero(t, svc.RuntimeStatus().CacheL1Hits)
	})
}

// TestGuardGatewayFieldCacheKeepsRequestLevel: when every field comes from the
// cache the request still has to be graded as a request. The trusted level
// header is what routes it, and a cache hit must not drop it.
func TestGuardGatewayFieldCacheKeepsRequestLevel(t *testing.T) {
	policy := guardTestPolicy()
	policy.HeaderLevelEnabled = true
	policy.HeaderLevelName = "X-Route-Data-Level"
	policy.SensitiveLevelThreshold = 4
	policy.SensitiveDefaultAction = guard.ActionHardFilter
	svc := guardTestService(t, guardTestSnapshot(policy, nil, nil))
	m := guardTestModule(svc)
	body := guardTestLongBody()

	// Warm the cache with a request that carries no level header.
	warm, _ := guardTestContext(t, http.MethodPost, "/v1/chat/completions", body)
	require.True(t, m.guardAllows(warm))
	require.Zero(t, svc.RuntimeStatus().CacheL1Hits)

	// The same text now comes from the cache, but the header still grades it.
	c, _ := guardTestContext(t, http.MethodPost, "/v1/chat/completions", body)
	c.Request.Header.Set("X-Route-Data-Level", "5")
	require.True(t, m.guardAllows(c))
	require.EqualValues(t, 1, svc.RuntimeStatus().CacheL1Hits, "the field came from the cache")

	req, ok := service.GatexComplianceRequirementFromContext(c.Request.Context())
	require.True(t, ok, "a cached field must not lose the request-level grade")
	require.EqualValues(t, 5, req.DataLevel)
	require.True(t, req.RequireInternal)
}

// TestGuardGatewayFieldCacheSkipsTruncatedField: a field past the scan budget is
// cut before it is graded, so the verdict only covers its head. Remembering it
// as clean would let the tail of the next request through unscanned.
func TestGuardGatewayFieldCacheSkipsTruncatedField(t *testing.T) {
	svc := guardTestService(t, guardTestSnapshot(guardTestPolicy(), nil, nil))
	m := guardTestModule(svc)
	// One field over the 256 KiB scan budget: the extractor keeps it whole and
	// flags it, and evaluateFields is what cuts it.
	body := `{"model":"gpt-4o","messages":[{"role":"user","content":"` +
		strings.Repeat("a", guard.MaxScanBytes+1024) + `"}]}`
	ex := guardTestExtract(t, "/v1/chat/completions", body)
	require.Len(t, ex.Fields, 1)
	require.True(t, ex.Fields[0].Truncated, "the extractor flags the oversized field")

	for i := 0; i < 2; i++ {
		_, agg, err := m.evaluateFields(context.Background(), svc, ex, guardTestKeyID, 0)
		require.NoError(t, err)
		require.Equal(t, guard.ActionAllow, agg.FinalAction, "run %d", i)
	}
	require.Zero(t, svc.RuntimeStatus().CacheL1Hits, "a truncated field is never cached")
	require.EqualValues(t, 2, svc.RuntimeStatus().CacheMisses)
}

// TestGuardGatewayFieldCacheShortCircuitsOnBlock: nothing after the first block
// is evaluated, so a blocked request costs one field, not the whole body.
func TestGuardGatewayFieldCacheShortCircuitsOnBlock(t *testing.T) {
	svc := guardTestService(t, guardTestSnapshot(guardTestPolicy(), nil, map[guard.DetectorCode]guard.Rule{
		guard.DetectorCodePrivateKey: guardTestPrivateKeyRule(),
	}))
	m := guardTestModule(svc)
	ex := guard.ExtractedRequest{
		Protocol: guard.ProtocolOpenAIChat,
		Fields: []guard.TextField{
			{Path: "messages.0.content", Text: "-----BEGIN RSA PRIVATE KEY-----\nMIIEowIBAAKCAQEA\n-----END RSA PRIVATE KEY-----"},
			{Path: "messages.1.content", Text: guardTestLongText()},
		},
	}

	verdicts, agg, err := m.evaluateFields(context.Background(), svc, ex, guardTestKeyID, 0)
	require.NoError(t, err)
	require.Equal(t, guard.ActionBlock, agg.FinalAction)
	require.Len(t, verdicts, 1, "nothing after the block is evaluated")
	require.Equal(t, "messages.0.content", verdicts[0].path)

	// The field behind the block was never graded, so it must not have been
	// remembered as clean either.
	snapVer, policyVer := svc.Versions()
	clean := svc.FieldCache().CheckClean(context.Background(), snapVer, policyVer,
		[]string{ex.Fields[1].Text})
	require.False(t, clean[0], "an unevaluated field is never cached as clean")
}

// TestGuardGatewayFieldCacheTruncatedFieldNotRewritten: a field past the scan
// budget is graded on its prefix only, so its MaskedText covers that prefix.
// Writing it back would replace the whole field with a shortened copy and drop
// the tail the engine never saw.
func TestGuardGatewayFieldCacheTruncatedFieldNotRewritten(t *testing.T) {
	svc := guardTestService(t, guardTestSnapshot(guardTestPolicy(), nil, map[guard.DetectorCode]guard.Rule{
		guard.DetectorCodePhoneCN: guardTestPhoneRule(21, guard.ActionMask, 3),
	}))
	m := guardTestModule(svc)
	// The phone number sits in the prefix the engine scans; the filler pushes
	// the field past the scan budget.
	body := `{"model":"gpt-4o","messages":[{"role":"user","content":"13812345678 ` +
		strings.Repeat("filler ", guard.MaxScanBytes/7+1024) + `"}]}`
	ex := guardTestExtract(t, "/v1/chat/completions", body)
	require.Len(t, ex.Fields, 1)
	require.True(t, ex.Fields[0].Truncated)

	verdicts, agg, err := m.evaluateFields(context.Background(), svc, ex, guardTestKeyID, 0)
	require.NoError(t, err)
	// The engine wanted to mask, but it only saw a prefix. Rewriting would drop
	// the tail and forwarding the original would leak the phone number, so the
	// field is refused instead.
	require.Equal(t, guard.ActionBlock, agg.FinalAction)

	rewritten, changed := rewriteMasked([]byte(body), verdicts)
	require.False(t, changed, "a truncated field must not be rewritten")
	require.Equal(t, body, string(rewritten))
}
