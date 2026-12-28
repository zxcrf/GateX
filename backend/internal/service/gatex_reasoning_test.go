//go:build unit

package service

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"

	"github.com/Wei-Shaw/sub2api/internal/pkg/reasoning"
)

func newReasoningTestContext(method, target string) (*gin.Context, *httptest.ResponseRecorder) {
	gin.SetMode(gin.TestMode)
	rec := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(rec)
	c.Request = httptest.NewRequest(method, target, nil)
	return c, rec
}

func TestGatexReasoning_Layer1AndLayer2(t *testing.T) {
	// Layer 1 normalizes "off" -> "none" and captures disabled intent.
	c, _ := newReasoningTestContext(http.MethodPost, "/v1/chat/completions")
	normalized, changed := GatexNormalizeAndCaptureOpenAIReasoning(c, []byte(`{"model":"Qwen/Qwen3-32B","reasoning_effort":"off"}`))
	require.True(t, changed)
	require.Equal(t, "none", gjson.GetBytes(normalized, "reasoning_effort").String())
	require.Equal(t, reasoning.Intent{Explicit: true, Condition: reasoning.ConditionDisabled}, GatexReasoningIntentFromContext(c))

	// Layer 1 preserves numeric float, ultra, max, unknown untouched.
	for _, raw := range []string{
		`{"model":"m","reasoning_effort":0.5}`,
		`{"model":"m","reasoning_effort":"ultra"}`,
		`{"model":"m","reasoning_effort":"max"}`,
		`{"model":"m","reasoning_effort":"custom"}`,
	} {
		c2, _ := newReasoningTestContext(http.MethodPost, "/v1/chat/completions")
		out, ch := GatexNormalizeAndCaptureOpenAIReasoning(c2, []byte(raw))
		require.False(t, ch, raw)
		require.Equal(t, raw, string(out), raw)
	}

	// Layer 2 applies even if reasoning.effort:"none" was stripped before outbound send
	// (simulating filterOpenAIResponsesNoneReasoningEffortForAccount on /v1/responses).
	acc := &Account{
		Platform: PlatformOpenAI,
		Type:     AccountTypeAPIKey,
		Extra: map[string]any{
			reasoning.ExtraKey: map[string]any{
				"Qwen/Qwen3-32B": map[string]any{
					"schema_version": 1,
					"rules": map[string]any{
						"disabled": map[string]any{
							"mode": "replace",
							"params": []any{
								map[string]any{"path": "chat_template_kwargs.enable_thinking", "type": "boolean", "value": false},
							},
						},
						"medium": map[string]any{
							"mode": "replace",
							"params": []any{
								map[string]any{"path": "chat_template_kwargs.enable_thinking", "type": "boolean", "value": true},
								map[string]any{"path": "reasoning_effort", "type": "string", "value": "medium"},
							},
						},
					},
				},
			},
		},
	}

	cResp, _ := newReasoningTestContext(http.MethodPost, "/v1/responses")
	_, _ = GatexNormalizeAndCaptureOpenAIReasoning(cResp, []byte(`{"model":"Qwen/Qwen3-32B","reasoning":{"effort":"off"}}`))
	strippedBody := []byte(`{"model":"Qwen/Qwen3-32B","messages":[{"role":"user","content":"hi"}]}`)
	out, err := gatexApplyReasoningMapping(cResp, acc, strippedBody)
	require.NoError(t, err)
	require.False(t, gjson.GetBytes(out, "chat_template_kwargs.enable_thinking").Bool())
	require.False(t, gjson.GetBytes(out, "reasoning_effort").Exists())

	// Omitted reasoning field does NOT trigger mapping, and post-policy update never promotes it.
	cOmit, _ := newReasoningTestContext(http.MethodPost, "/v1/messages")
	GatexCaptureMessagesReasoningIntent(cOmit, []byte(`{"model":"Qwen/Qwen3-32B","messages":[{"role":"user","content":"hi"}]}`))
	GatexUpdateReasoningIntentAfterPolicy(cOmit, []byte(`{"model":"Qwen/Qwen3-32B","reasoning_effort":"medium"}`), "openai")
	require.False(t, GatexReasoningIntentFromContext(cOmit).Explicit)
	out, err = gatexApplyReasoningMapping(cOmit, acc, strippedBody)
	require.NoError(t, err)
	require.Equal(t, strippedBody, out)

	// Explicit intent updates cleanly after group policy caps high -> medium.
	cCap, _ := newReasoningTestContext(http.MethodPost, "/v1/chat/completions")
	_, _ = GatexNormalizeAndCaptureOpenAIReasoning(cCap, []byte(`{"model":"Qwen/Qwen3-32B","reasoning_effort":"high"}`))
	GatexUpdateReasoningIntentAfterPolicy(cCap, []byte(`{"model":"Qwen/Qwen3-32B","reasoning_effort":"medium"}`), "openai")
	out, err = gatexApplyReasoningMapping(cCap, acc, []byte(`{"model":"Qwen/Qwen3-32B","reasoning_effort":"medium"}`))
	require.NoError(t, err)
	require.True(t, gjson.GetBytes(out, "chat_template_kwargs.enable_thinking").Bool())
	require.Equal(t, "medium", gjson.GetBytes(out, "reasoning_effort").String())
}

func TestGatexReasoning_SkipsUnsupportedAndAbortsOnConflict(t *testing.T) {
	extra := map[string]any{
		reasoning.ExtraKey: map[string]any{
			"Qwen/Qwen3-32B": map[string]any{
				"schema_version": 1,
				"rules": map[string]any{
					"disabled": map[string]any{
						"mode": "replace",
						"params": []any{
							map[string]any{"path": "chat_template_kwargs.enable_thinking", "type": "boolean", "value": false},
						},
					},
				},
			},
		},
	}

	c, _ := newReasoningTestContext(http.MethodPost, "/v1/chat/completions")
	_, _ = GatexNormalizeAndCaptureOpenAIReasoning(c, []byte(`{"model":"Qwen/Qwen3-32B","reasoning_effort":"none"}`))
	body := []byte(`{"model":"Qwen/Qwen3-32B","chat_template_kwargs":"scalar"}`)

	// Gemini skipped
	geminiAcc := &Account{Platform: PlatformGemini, Type: AccountTypeAPIKey, Extra: extra}
	out, err := gatexApplyReasoningMapping(c, geminiAcc, body)
	require.NoError(t, err)
	require.Equal(t, body, out)

	// OAuth skipped
	oauthAcc := &Account{Platform: PlatformOpenAI, Type: AccountTypeOAuth, Extra: extra}
	out, err = gatexApplyReasoningMapping(c, oauthAcc, body)
	require.NoError(t, err)
	require.Equal(t, body, out)

	// Passthrough-only OpenAI account skipped
	ptAcc := &Account{
		Platform:    PlatformOpenAI,
		Type:        AccountTypeAPIKey,
		Credentials: map[string]any{"base_url": "http://127.0.0.1:8000", "openai_capabilities": []string{"passthrough"}},
		Extra:       extra,
	}
	out, err = gatexApplyReasoningMapping(c, ptAcc, body)
	require.NoError(t, err)
	require.Equal(t, body, out)

	// Shape conflict returns 400 reasoning_mapping_invalid and commits response.
	cErr, rec := newReasoningTestContext(http.MethodPost, "/v1/chat/completions")
	_, _ = GatexNormalizeAndCaptureOpenAIReasoning(cErr, []byte(`{"model":"Qwen/Qwen3-32B","reasoning_effort":"none"}`))
	apiAcc := &Account{Platform: PlatformOpenAI, Type: AccountTypeAPIKey, Extra: extra}
	_, err = gatexApplyReasoningMapping(cErr, apiAcc, body)
	require.Error(t, err)
	require.Equal(t, http.StatusBadRequest, rec.Code)
	require.True(t, IsResponseCommitted(cErr))
	var payload map[string]any
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &payload))
	require.Equal(t, "reasoning_mapping_invalid", gjson.GetBytes(rec.Body.Bytes(), "error.code").String())
}
