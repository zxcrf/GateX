package audit

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"
)

// Verdicts of a review.
const (
	VerdictFarming    = "farming"
	VerdictSuspicious = "suspicious"
	VerdictLegit      = "legit"
	VerdictError      = "error"
)

// Verdict is the model's judgement of a source.
type Verdict struct {
	Verdict    string   `json:"verdict"`
	Confidence float64  `json:"confidence"`
	Reasons    []string `json:"reasons"`
}

// Message is one chat message sent to the model.
type Message struct {
	Role    string `json:"role"`
	Content string `json:"content"`
}

const reviewSystem = "你是企业内部 AI 平台的用量审计员。有员工为了刷高 Token 用量（TokenMaxxing）编写程序反复调用大模型。你要判断一组来自同一来源的请求是在完成真实工作，还是在无意义地消耗 Token。\n" +
	"真实工作的特征：有具体任务和上下文（写代码、改文档、分析数据、翻译真实材料、工具调用循环），输入随任务变化，回答被后续请求使用。\n" +
	"刷量的特征：没有实际任务或任务空洞；要求“越长越好”“重复”“继续写”“数到很大”；大量相同或模板化的输入；回答冗长重复、凑字数；随机或无意义文本；与业务无关的内容批量生成。\n" +
	"批量处理（如批量翻译、标注、评测）如果内容有实际业务意义，不算刷量。只依据给出的材料判断，不要臆测。\n" +
	`只输出一个 JSON 对象：{"verdict":"farming|suspicious|legit","confidence":0到1的小数,"reasons":["不超过3条，每条不超过40字"]}`

// clip keeps the head and the tail of s (in characters).
func clip(s string, head, tail int) string {
	n := utf8.RuneCountInString(s)
	if n <= head+tail {
		return s
	}
	r := []rune(s)
	out := string(r[:head]) + fmt.Sprintf("\n…（省略 %d 字）…\n", n-head-tail)
	if tail > 0 {
		out += string(r[n-tail:])
	}
	return out
}

func orNone(s string) string {
	if strings.TrimSpace(s) == "" {
		return "（无）"
	}
	return s
}

// ReviewMessages is what the model is asked about a source: its figures and
// the sampled requests, clipped (system 600, input head 2000 + tail 500,
// answer head 800 + tail 300 characters).
func ReviewMessages(s *Source, picks []Excerpt) []Message {
	cv := "样本不足"
	if s.Stats.GapCV != nil {
		cv = fmt.Sprintf("%.2f", *s.Stats.GapCV)
	}
	facts := strings.Join([]string{
		fmt.Sprintf("请求数 %d，模型 %s，客户端 %s", s.Requests, s.Model, s.Client),
		fmt.Sprintf("平均回答 %d 字，占窗口内输出 %.1f%%", s.AvgOut, s.OutShare*100),
		fmt.Sprintf("发送间隔变异系数 %s，覆盖 %d 个小时，夜间占比 %.0f%%", cv, s.Stats.Hours, s.Stats.Night*100),
		fmt.Sprintf("重复提问 %.0f%%，回答重复 %.0f%%，输出顶格 %.0f%%，工具调用循环 %.0f%%", s.Stats.Dup*100, s.Stats.Repetitive*100, s.Stats.MaxedOut*100, s.Stats.Agentic*100),
	}, "\n")
	var items []string
	for i, p := range picks {
		items = append(items, fmt.Sprintf("### 样本 %d（%s）\n[系统提示]\n%s\n[用户输入]\n%s\n[模型回答]\n%s",
			i+1, p.At.UTC().Format(time.RFC3339), orNone(clip(p.System, 600, 0)), orNone(clip(p.Prompt, 2000, 500)), orNone(clip(p.Answer, 800, 300))))
	}
	return []Message{
		{Role: "system", Content: reviewSystem},
		{Role: "user", Content: "来源统计：\n" + facts + "\n\n抽样请求：\n" + strings.Join(items, "\n\n")},
	}
}

// thinkBlock is a reasoning model's thinking, written before its answer.
var thinkBlock = regexp.MustCompile(`(?is)<think>.*?</think>`)

// verdictObject is the last JSON object of text (thinking left out) that
// carries a verdict: a reasoning model may quote braces, or a draft, before
// its answer.
func verdictObject(text string) (obj string, braces bool) {
	text = thinkBlock.ReplaceAllString(text, "")
	for i := 0; i < len(text); i++ {
		if text[i] != '{' {
			continue
		}
		braces = true
		dec := json.NewDecoder(strings.NewReader(text[i:]))
		var m map[string]json.RawMessage
		if dec.Decode(&m) != nil {
			continue
		}
		if _, ok := m["verdict"]; ok {
			end := i + int(dec.InputOffset())
			obj = text[i:end]
			i = end - 1
		}
	}
	return obj, braces
}

// ParseVerdict reads the model's answer; anything else is VerdictError.
func ParseVerdict(text string) Verdict {
	m, braces := verdictObject(text)
	if m == "" {
		if braces {
			return Verdict{Verdict: VerdictError, Reasons: []string{"模型返回的 JSON 无法解析"}}
		}
		return Verdict{Verdict: VerdictError, Reasons: []string{"模型未返回 JSON"}}
	}
	var j struct {
		Verdict    string `json:"verdict"`
		Confidence any    `json:"confidence"`
		Reasons    []any  `json:"reasons"`
	}
	if json.Unmarshal([]byte(m), &j) != nil {
		return Verdict{Verdict: VerdictError, Reasons: []string{"模型返回的 JSON 无法解析"}}
	}
	v := Verdict{Verdict: j.Verdict, Reasons: []string{}}
	switch j.Verdict {
	case VerdictFarming, VerdictSuspicious, VerdictLegit:
	default:
		v.Verdict = VerdictError
	}
	if c, ok := j.Confidence.(float64); ok {
		v.Confidence = math01(c)
	}
	for _, r := range j.Reasons {
		if len(v.Reasons) == 3 {
			break
		}
		v.Reasons = append(v.Reasons, cutRunes(strings.TrimSpace(fmt.Sprint(r)), 80))
	}
	return v
}

func math01(c float64) float64 {
	return max(0, min(1, c))
}

// LLM is the private OpenAI-compatible model: its base URL (…/v1), model name
// and key.
type LLM struct {
	BaseURL string
	Model   string
	APIKey  string
}

// ErrLLM: the model did not answer usefully. Its message names the cause
// (status, timeout), never the key or a body.
var ErrLLM = errors.New("audit: the model call failed")

// llmClient talks to the model directly: no environment proxy (prompts must
// not leave through an egress proxy by accident), no redirects.
var llmClient = &http.Client{
	Transport: &http.Transport{
		Proxy:                 nil,
		DialContext:           (&net.Dialer{Timeout: 10 * time.Second}).DialContext,
		TLSHandshakeTimeout:   10 * time.Second,
		ResponseHeaderTimeout: 120 * time.Second,
		MaxIdleConns:          4,
	},
	CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
}

// llmTimeout bounds one model call.
var llmTimeout = 150 * time.Second

// Chat sends messages and returns the model's text.
func (l LLM) Chat(ctx context.Context, msgs []Message, maxTokens int) (string, error) {
	body, err := json.Marshal(map[string]any{"model": l.Model, "temperature": 0, "max_tokens": maxTokens, "messages": msgs})
	if err != nil {
		return "", err
	}
	ctx, cancel := context.WithTimeout(ctx, llmTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, strings.TrimRight(l.BaseURL, "/")+"/chat/completions", bytes.NewReader(body))
	if err != nil {
		return "", fmt.Errorf("%w: bad address", ErrLLM)
	}
	req.Header.Set("Content-Type", "application/json")
	if l.APIKey != "" {
		req.Header.Set("Authorization", "Bearer "+l.APIKey)
	}
	resp, err := llmClient.Do(req)
	if err != nil {
		if ctx.Err() != nil {
			return "", fmt.Errorf("%w: timeout", ErrLLM)
		}
		return "", fmt.Errorf("%w: unreachable", ErrLLM)
	}
	defer func() { _ = resp.Body.Close() }()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return "", fmt.Errorf("%w: http %d", ErrLLM, resp.StatusCode)
	}
	var out struct {
		Choices []struct {
			Message struct {
				Content string `json:"content"`
			} `json:"message"`
		} `json:"choices"`
	}
	if json.Unmarshal(raw, &out) != nil || len(out.Choices) == 0 {
		return "", fmt.Errorf("%w: not an OpenAI-compatible answer", ErrLLM)
	}
	return out.Choices[0].Message.Content, nil
}

// reviewMaxTokens bounds the review answer.
const reviewMaxTokens = 2048

// Review asks the model about a source.
func (l LLM) Review(ctx context.Context, s *Source, picks []Excerpt) (Verdict, error) {
	// Room for a reasoning model's thinking before the JSON.
	text, err := l.Chat(ctx, ReviewMessages(s, picks), reviewMaxTokens)
	if err != nil {
		return Verdict{}, err
	}
	return ParseVerdict(text), nil
}

// Ping checks that the model answers (a short chat).
func (l LLM) Ping(ctx context.Context) error {
	_, err := l.Chat(ctx, []Message{{Role: "system", Content: "只回复 OK"}, {Role: "user", Content: "ping"}}, 8)
	return err
}
