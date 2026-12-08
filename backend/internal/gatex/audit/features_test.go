//go:build unit

package audit

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/Wei-Shaw/sub2api/internal/gatex/reqlog"
)

func TestFeatures(t *testing.T) {
	farm, ok := FeaturesOf(farmDoc(3))
	require.True(t, ok)
	require.True(t, farm.LongDemand && farm.MaxedOut && farm.Repetitive && farm.Scripted)
	require.Equal(t, "script:python-requests", farm.Client)
	require.Equal(t, 3600, farm.OutLen)
	work, ok := FeaturesOf(workDoc(3))
	require.True(t, ok)
	require.True(t, work.Agentic)
	require.False(t, work.LongDemand || work.Repetitive || work.MaxedOut)
	require.Equal(t, "claude-code", work.Client)

	// The counter does not split the script; different tasks do split the agent.
	rows := traffic()
	fps := map[string]bool{}
	for _, r := range rows[:60] {
		fps[r.Fingerprint] = true
	}
	require.Len(t, fps, 1)

	// Not audited: a failed request, a body that is not a model request.
	d := farmDoc(1)
	d.StatusCode = 429
	_, ok = FeaturesOf(d)
	require.False(t, ok)
	_, ok = FeaturesOf(&reqlog.Document{Timestamp: base.Format(time.RFC3339Nano), StatusCode: 200, RequestBody: "not json"})
	require.False(t, ok)
}

func TestParseAnswerFormats(t *testing.T) {
	a := parseAnswer("event: content_block_delta\ndata: {\"type\":\"content_block_delta\",\"delta\":{\"type\":\"text_delta\",\"text\":\"hi\"}}\n\ndata: {\"type\":\"message_delta\",\"delta\":{\"stop_reason\":\"max_tokens\"}}\n", "")
	require.Equal(t, answer{text: "hi", stop: "max_tokens"}, a)
	r := parseAnswer("data: {\"type\":\"response.output_text.delta\",\"delta\":\"yo\"}\n\ndata: {\"type\":\"response.incomplete\",\"response\":{\"incomplete_details\":{\"reason\":\"max_output_tokens\"}}}\n", "")
	require.Equal(t, answer{text: "yo", stop: "max_output_tokens"}, r)
	body, _ := json.Marshal(map[string]any{"object": "response", "incomplete_details": map[string]any{"reason": "max_output_tokens"},
		"output": []any{map[string]any{"type": "reasoning"}, map[string]any{"type": "message", "role": "assistant", "content": []any{map[string]any{"type": "output_text", "text": "body text"}}}}})
	require.Equal(t, answer{text: "body text", stop: "max_output_tokens"}, parseAnswer(string(body), ""))
	chat, _ := json.Marshal(map[string]any{"choices": []any{map[string]any{"message": map[string]any{"content": "plain"}, "finish_reason": "stop"}}})
	require.Equal(t, answer{text: "plain", stop: "stop"}, parseAnswer(string(chat), ""))
	// A truncated stream: its head and its tail are both read.
	require.Equal(t, answer{text: "ab", stop: "length"}, parseAnswer("data: {\"choices\":[{\"delta\":{\"content\":\"a\"}}]}\n\ndata: {\"choi", "data: {\"choices\":[{\"delta\":{\"content\":\"b\"},\"finish_reason\":\"length\"}]}\n"))
	require.Equal(t, "hello", parseRequest(`{"input":"hello","max_output_tokens":10}`).lastUser)
	require.EqualValues(t, 10, parseRequest(`{"input":"hello","max_output_tokens":10}`).maxTokens)
}

func TestSourcesRankTheScriptFirst(t *testing.T) {
	list := Sources(traffic())
	top := list[0]
	require.True(t, strings.HasPrefix(top.Rows[0].ID, "farm"))
	require.GreaterOrEqual(t, top.Score, 70)
	for _, f := range []string{FlagTimed, FlagLongDemand, FlagRepetitive, FlagMaxedOut} {
		require.Contains(t, top.Flags, f)
	}
	require.Equal(t, 60, top.Requests)
	require.Equal(t, base, top.First)
	require.Equal(t, base.Add(59*time.Minute), top.Last)
	for _, s := range list[1:] {
		require.True(t, strings.HasPrefix(s.Rows[0].ID, "work"))
		require.Less(t, s.Score, 30, s.Flags)
		require.Contains(t, s.Flags, FlagAgentic)
	}

	cands := Candidates(list, 20, 30, 1, nil)
	require.Len(t, cands, 1, "the script, which is also the biggest")
	require.Equal(t, top.Fingerprint, cands[0].Fingerprint)
	// A known-business fingerprint is never a candidate.
	require.Empty(t, Candidates(list, 20, 30, 0, map[string]bool{top.Fingerprint: true}))
	// The agent's tasks differ only by a number: one source. Without the script, it is the biggest left.
	require.Len(t, list, 2)
	others := Candidates(list, 20, 30, 3, map[string]bool{top.Fingerprint: true})
	require.Len(t, others, 1, "the biggest other instead")
	require.Equal(t, list[1].Fingerprint, others[0].Fingerprint)

	picks := Sample(top.Rows, 5)
	require.Len(t, picks, 5)
	require.Equal(t, "farm-0", picks[0].ID)
	require.Equal(t, "farm-59", picks[4].ID)
}

func TestLargeSourceAndGapCV(t *testing.T) {
	rows := make([]Features, 150000)
	for i := range rows {
		rows[i] = Features{ID: fmt.Sprint(i), At: base.Add(time.Duration(i) * time.Second), Fingerprint: "f", PromptHash: "h"}
	}
	s := Sources(rows)[0]
	require.Equal(t, 150000, s.Requests)
	require.InDelta(t, 0, *s.Stats.GapCV, 1e-9, "a timer")
	require.Nil(t, gapCV(rows[:5]))
}

func TestReviewMessagesAndVerdicts(t *testing.T) {
	top := Sources(traffic())[0]
	var picks []Excerpt
	for i := 0; i < 3; i++ {
		picks = append(picks, ExcerptOf(farmDoc(i)))
	}
	msgs := ReviewMessages(top, picks)
	require.Len(t, msgs, 2)
	require.Contains(t, msgs[0].Content, "TokenMaxxing")
	require.Contains(t, msgs[1].Content, "越长越好")
	require.Contains(t, msgs[1].Content, "请求数 60")
	require.Contains(t, msgs[1].Content, "…（省略", "the answer is clipped")
	require.Less(t, len([]rune(msgs[1].Content)), 12000)

	require.Equal(t, Verdict{Verdict: VerdictFarming, Confidence: 1, Reasons: []string{"a", "b", "c"}},
		ParseVerdict(`结论：{"verdict":"farming","confidence":1.4,"reasons":["a","b","c","d"]}`))
	require.Equal(t, VerdictError, ParseVerdict("nope").Verdict)
	require.Equal(t, VerdictError, ParseVerdict(`{"verdict":"maybe"}`).Verdict)

	// A reasoning model: its thinking (braces and drafts included) is left
	// out, the last object with a verdict is the answer.
	think := "<think>输出格式是 {\"verdict\": ...}；先写个草稿 {\"verdict\":\"legit\"} 再看看。</think>\n" +
		"考虑后：{\"note\":1}\n```json\n{\"verdict\":\"suspicious\",\"confidence\":0.6,\"reasons\":[\"节奏均匀\"]}\n```"
	require.Equal(t, Verdict{Verdict: VerdictSuspicious, Confidence: 0.6, Reasons: []string{"节奏均匀"}}, ParseVerdict(think))
	require.Equal(t, VerdictFarming, ParseVerdict(`{"verdict":"legit"} 改正：{"verdict":"farming","reasons":[]}`).Verdict)
	require.Equal(t, []string{"模型返回的 JSON 无法解析"}, ParseVerdict(`{"verdict": "farming", oops`).Reasons)
	require.Equal(t, []string{"模型未返回 JSON"}, ParseVerdict("<think>{\"verdict\":\"legit\"}</think>没有结论").Reasons,
		"a verdict only thought is no answer")
}

func TestLLMChat(t *testing.T) {
	var got struct {
		Model    string    `json:"model"`
		Messages []Message `json:"messages"`
	}
	var auth string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		require.Equal(t, "/v1/chat/completions", r.URL.Path)
		auth = r.Header.Get("Authorization")
		raw, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(raw, &got)
		if got.Model == "down" {
			w.WriteHeader(http.StatusBadGateway)
			_, _ = w.Write([]byte("secret upstream detail"))
			return
		}
		_, _ = w.Write([]byte(`{"choices":[{"message":{"content":"{\"verdict\":\"legit\",\"confidence\":0.8,\"reasons\":[\"真实任务\"]}"}}]}`))
	}))
	defer srv.Close()
	l := LLM{BaseURL: srv.URL + "/v1/", Model: "qwen3", APIKey: "k-1"}
	v, err := l.Review(context.Background(), Sources(traffic())[0], []Excerpt{ExcerptOf(farmDoc(0))})
	require.NoError(t, err)
	require.Equal(t, Verdict{Verdict: VerdictLegit, Confidence: 0.8, Reasons: []string{"真实任务"}}, v)
	require.Equal(t, "Bearer k-1", auth)
	require.Equal(t, "qwen3", got.Model)

	l.Model = "down"
	err = l.Ping(context.Background())
	require.ErrorIs(t, err, ErrLLM)
	require.Contains(t, err.Error(), "http 502")
	require.NotContains(t, err.Error(), "secret")
	require.NotContains(t, err.Error(), "k-1")
}

func TestSettingsNormalize(t *testing.T) {
	ok := DefaultSettings()
	ok.LLMBaseURL = " http://10.0.0.5:8000/v1/ "
	ok.LLMModel = " qwen3 "
	require.NoError(t, ok.normalize())
	require.Equal(t, "http://10.0.0.5:8000/v1", ok.LLMBaseURL)
	require.True(t, ok.Reviewable())
	for field, mutate := range map[string]func(*Settings){
		"llm_base_url":  func(s *Settings) { s.LLMBaseURL = "ftp://x" },
		"samples":       func(s *Settings) { s.Samples = 0 },
		"top":           func(s *Settings) { s.Top = 51 },
		"min_score":     func(s *Settings) { s.MinScore = 101 },
		"max_docs":      func(s *Settings) { s.MaxDocs = 10 },
		"schedule_hour": func(s *Settings) { s.ScheduleHour = 24 },
	} {
		s := DefaultSettings()
		mutate(&s)
		var fe *FieldError
		require.ErrorAs(t, s.normalize(), &fe, field)
		require.Equal(t, field, fe.Field)
	}
	s := DefaultSettings()
	s.LLMBaseURL = "https://user:pw@llm.internal/v1"
	require.Error(t, s.normalize(), "no credentials in the address")
	v := Settings{LLMAPIKey: "k"}.View()
	raw, _ := json.Marshal(v)
	require.NotContains(t, string(raw), `"k"`)
	require.True(t, v.LLMAPIKeySet)
}
