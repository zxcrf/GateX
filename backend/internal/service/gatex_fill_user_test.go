//go:build unit

package service

import (
	"bytes"
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/pkg/openai_compat"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

func TestFillMissingUserMessage(t *testing.T) {
	cases := []struct {
		name string
		in   string
		want string // "" = unchanged
	}{
		{"system only", `{"model":"m","messages":[{"role":"system","content":"s"}],"stream":true}`,
			`{"model":"m","messages":[{"role":"system","content":"s"},{"role":"user","content":""}],"stream":true}`},
		{"system and developer", `{"messages":[{"role":"system","content":"a"},{"role":"developer","content":"b"}]}`,
			`{"messages":[{"role":"system","content":"a"},{"role":"developer","content":"b"},{"role":"user","content":""}]}`},
		{"assistant prefill stays last", `{"messages":[{"role":"system","content":"s"},{"role":"assistant","content":"Sure:"}]}`,
			`{"messages":[{"role":"system","content":"s"},{"role":"user","content":""},{"role":"assistant","content":"Sure:"}]}`},
		{"tool turn after the user", `{"messages":[{"role":"system","content":"s"},{"role":"assistant","content":null,"tool_calls":[{"id":"c1","type":"function","function":{"name":"f","arguments":"{}"}}]},{"role":"tool","tool_call_id":"c1","content":"r"}]}`,
			`{"messages":[{"role":"system","content":"s"},{"role":"user","content":""},{"role":"assistant","content":null,"tool_calls":[{"id":"c1","type":"function","function":{"name":"f","arguments":"{}"}}]},{"role":"tool","tool_call_id":"c1","content":"r"}]}`},
		{"no system at all", `{"messages":[{"role":"assistant","content":"x"}]}`,
			`{"messages":[{"role":"user","content":""},{"role":"assistant","content":"x"}]}`},
		{"spacing kept", "{\n  \"messages\": [ {\"role\": \"system\", \"content\": \"s\"} ],\n  \"model\": \"m\"\n}",
			"{\n  \"messages\": [{\"role\": \"system\", \"content\": \"s\"},{\"role\":\"user\",\"content\":\"\"}],\n  \"model\": \"m\"\n}"},
		{"has a user", `{"messages":[{"role":"system","content":"s"},{"role":"user","content":"hi"}]}`, ""},
		{"user later on", `{"messages":[{"role":"system","content":"s"},{"role":"assistant","content":"a"},{"role":"user","content":"hi"}]}`, ""},
		{"empty messages", `{"messages":[]}`, ""},
		{"no messages", `{"input":"hi"}`, ""},
		{"messages not an array", `{"messages":"hi"}`, ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			in := []byte(tc.in)
			out := fillMissingUserMessage(in)
			require.Equal(t, tc.in, string(in), "the input body is never changed in place")
			if tc.want == "" {
				require.Equal(t, tc.in, string(out))
				return
			}
			require.Equal(t, tc.want, string(out))
			require.True(t, gjson.ValidBytes(out))
		})
	}
}

func TestGatexFillMissingUser_OnlyWhenTheAccountAsks(t *testing.T) {
	body := []byte(`{"messages":[{"role":"system","content":"s"}]}`)
	require.Equal(t, string(body), string(gatexFillMissingUser(nil, body)))
	require.Equal(t, string(body), string(gatexFillMissingUser(&Account{}, body)))
	require.Equal(t, string(body), string(gatexFillMissingUser(&Account{Extra: map[string]any{AccountExtraFillMissingUser: false}}, body)))
	require.Equal(t, string(body), string(gatexFillMissingUser(&Account{Extra: map[string]any{AccountExtraFillMissingUser: "true"}}, body)))
	out := gatexFillMissingUser(&Account{Extra: map[string]any{AccountExtraFillMissingUser: true}}, body)
	require.Equal(t, `{"messages":[{"role":"system","content":"s"},{"role":"user","content":""}]}`, string(out))
}

func fillUserChatUpstream() *httpUpstreamRecorder {
	return &httpUpstreamRecorder{resp: &http.Response{
		StatusCode: http.StatusOK,
		Header:     http.Header{"Content-Type": []string{"application/json"}},
		Body: io.NopCloser(strings.NewReader(`{"id":"c1","object":"chat.completion","model":"qwen","choices":[{"index":0,"message":{"role":"assistant","content":"hi"},"finish_reason":"stop"}],` +
			`"usage":{"prompt_tokens":5,"completion_tokens":1,"total_tokens":6}}`)),
	}}
}

// The raw Chat Completions relay (the protocol of a private deployment) sends
// the empty user message when the account asks, and the body unchanged when
// it does not; the caller's body is never changed.
func TestForwardAsChatCompletions_FillsMissingUserOnRawChat(t *testing.T) {
	gin.SetMode(gin.TestMode)
	for _, on := range []bool{true, false} {
		body := []byte(`{"model":"qwen","messages":[{"role":"system","content":"introduce yourself"}],"stream":false,"max_tokens":8}`)
		original := bytes.Clone(body)
		upstream := fillUserChatUpstream()
		svc := &OpenAIGatewayService{cfg: rawChatCompletionsTestConfig(), httpUpstream: upstream}
		account := rawChatCompletionsTestAccount()
		account.Extra = map[string]any{openai_compat.ExtraKeyResponsesSupported: false}
		if on {
			account.Extra[AccountExtraFillMissingUser] = true
		}
		rec := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(rec)
		c.Request = httptest.NewRequest(http.MethodPost, "/v1/chat/completions", bytes.NewReader(body))

		result, err := svc.ForwardAsChatCompletions(context.Background(), c, account, body, "", "")
		require.NoError(t, err)
		require.NotNil(t, result)
		require.Equal(t, http.StatusOK, rec.Code)
		require.Equal(t, "http://upstream.example/v1/chat/completions", upstream.lastReq.URL.String())
		require.Equal(t, original, body)
		msgs := gjson.GetBytes(upstream.lastBody, "messages").Array()
		if !on {
			require.Len(t, msgs, 1)
			continue
		}
		require.Len(t, msgs, 2)
		require.Equal(t, "system", msgs[0].Get("role").String())
		require.Equal(t, "introduce yourself", msgs[0].Get("content").String())
		require.Equal(t, "user", msgs[1].Get("role").String())
		require.Equal(t, gjson.String, msgs[1].Get("content").Type)
		require.Equal(t, "", msgs[1].Get("content").String())
		require.Equal(t, int64(8), gjson.GetBytes(upstream.lastBody, "max_tokens").Int())
	}
}

// An account on the Responses protocol gets the empty user turn in the
// converted input as well.
func TestForwardAsChatCompletions_FillsMissingUserOnResponses(t *testing.T) {
	gin.SetMode(gin.TestMode)
	body := []byte(`{"model":"qwen","messages":[{"role":"system","content":"introduce yourself"}],"stream":false}`)
	upstream := &httpUpstreamRecorder{resp: &http.Response{
		StatusCode: http.StatusBadRequest,
		Header:     http.Header{"Content-Type": []string{"application/json"}},
		Body:       io.NopCloser(strings.NewReader(`{"error":{"type":"invalid_request_error","message":"stop here"}}`)),
	}}
	svc := &OpenAIGatewayService{cfg: rawChatCompletionsTestConfig(), httpUpstream: upstream}
	account := &Account{ID: 2, Name: "qwen-responses", Platform: PlatformOpenAI, Type: AccountTypeAPIKey, Concurrency: 1,
		Credentials: map[string]any{"api_key": "sk-x", "base_url": "http://upstream.example"},
		Extra:       map[string]any{openai_compat.ExtraKeyResponsesSupported: true, AccountExtraFillMissingUser: true}}
	rec := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(rec)
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/chat/completions", bytes.NewReader(body))

	_, _ = svc.ForwardAsChatCompletions(context.Background(), c, account, body, "", "")
	require.NotNil(t, upstream.lastReq)
	require.Equal(t, "http://upstream.example/v1/responses", upstream.lastReq.URL.String())
	var roles []string
	for _, item := range gjson.GetBytes(upstream.lastBody, "input").Array() {
		roles = append(roles, item.Get("role").String())
	}
	require.Equal(t, []string{"system", "user"}, roles, string(upstream.lastBody))
}
