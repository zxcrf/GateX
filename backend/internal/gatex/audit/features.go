// Package audit is the token-farming audit (用量审计, docs/gatex/audit-tokenmaxxing.md):
// it reads the request log of a window, groups the requests into traffic
// sources by a content fingerprint (not by user: one API key may carry a whole
// company), ranks the sources on cheap signals, and has a private
// OpenAI-compatible model judge sampled requests of the top ones. It never
// changes a request; it stores figures and verdicts, never a body.
package audit

import (
	"bytes"
	"compress/zlib"
	"crypto/sha1"
	"encoding/hex"
	"encoding/json"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/Wei-Shaw/sub2api/internal/gatex/reqlog"
)

// textOf is the text of a message content: a string, or the text parts of a
// list (text, input_text, output_text).
func textOf(raw json.RawMessage) string {
	if len(raw) == 0 {
		return ""
	}
	var s string
	if json.Unmarshal(raw, &s) == nil {
		return s
	}
	var parts []json.RawMessage
	if json.Unmarshal(raw, &parts) != nil {
		return ""
	}
	var out []string
	for _, p := range parts {
		var str string
		if json.Unmarshal(p, &str) == nil {
			out = append(out, str)
			continue
		}
		var part struct {
			Type string `json:"type"`
			Text string `json:"text"`
		}
		if json.Unmarshal(p, &part) == nil && (part.Type == "text" || part.Type == "input_text" || part.Type == "output_text") {
			out = append(out, part.Text)
		}
	}
	return strings.Join(out, "\n")
}

type message struct {
	Role    string          `json:"role"`
	Type    string          `json:"type"`
	Content json.RawMessage `json:"content"`
}

// request is what a request asks for: OpenAI chat, Anthropic messages and
// OpenAI responses bodies.
type request struct {
	ok        bool
	system    string
	lastUser  string
	turns     int
	agentic   bool
	maxTokens int64
}

func parseRequest(raw string) request {
	var b struct {
		Messages        []message       `json:"messages"`
		Input           json.RawMessage `json:"input"`
		System          json.RawMessage `json:"system"`
		Instructions    json.RawMessage `json:"instructions"`
		Tools           []any           `json:"tools"`
		MaxTokens       *int64          `json:"max_tokens"`
		MaxCompletion   *int64          `json:"max_completion_tokens"`
		MaxOutputTokens *int64          `json:"max_output_tokens"`
	}
	if strings.TrimSpace(raw) == "" || json.Unmarshal([]byte(raw), &b) != nil {
		return request{}
	}
	msgs := b.Messages
	if len(msgs) == 0 && len(b.Input) > 0 {
		var s string
		if json.Unmarshal(b.Input, &s) == nil {
			msgs = []message{{Role: "user", Content: b.Input}}
		} else {
			_ = json.Unmarshal(b.Input, &msgs)
		}
	}
	var sys []string
	for _, s := range []string{textOf(b.System), textOf(b.Instructions)} {
		if s != "" {
			sys = append(sys, s)
		}
	}
	r := request{ok: true}
	for _, m := range msgs {
		switch m.Role {
		case "system", "developer":
			if t := textOf(m.Content); t != "" {
				sys = append(sys, t)
			}
		case "user":
			r.turns++
			r.lastUser = textOf(m.Content)
		}
		if m.Role == "tool" || m.Type == "function_call_output" || hasToolPart(m.Content) {
			r.agentic = true
		}
	}
	r.system = strings.Join(sys, "\n")
	if len(b.Tools) > 0 && len(msgs) > 2 {
		r.agentic = true
	}
	for _, v := range []*int64{b.MaxTokens, b.MaxCompletion, b.MaxOutputTokens} {
		if v != nil && r.maxTokens == 0 {
			r.maxTokens = *v
		}
	}
	return r
}

func hasToolPart(raw json.RawMessage) bool {
	var parts []struct {
		Type string `json:"type"`
	}
	if json.Unmarshal(raw, &parts) != nil {
		return false
	}
	for _, p := range parts {
		if p.Type == "tool_result" || p.Type == "tool_use" {
			return true
		}
	}
	return false
}

// answer is the text of an answer and why it stopped, from a JSON body or an
// SSE stream (OpenAI chat and responses, Anthropic).
type answer struct {
	text string
	stop string
}

func parseAnswer(body, tail string) answer {
	var a answer
	var text strings.Builder
	take := func(raw []byte) bool {
		var j struct {
			Type    string `json:"type"`
			Object  string `json:"object"`
			Role    string `json:"role"`
			Choices []struct {
				Delta struct {
					Content string `json:"content"`
				} `json:"delta"`
				Message struct {
					Content string `json:"content"`
				} `json:"message"`
				Text         string `json:"text"`
				FinishReason string `json:"finish_reason"`
			} `json:"choices"`
			Delta      json.RawMessage `json:"delta"`
			Content    json.RawMessage `json:"content"`
			StopReason string          `json:"stop_reason"`
			Output     []message       `json:"output"`
			Incomplete *struct {
				Reason string `json:"reason"`
			} `json:"incomplete_details"`
			Response *struct {
				Incomplete *struct {
					Reason string `json:"reason"`
				} `json:"incomplete_details"`
			} `json:"response"`
		}
		if json.Unmarshal(raw, &j) != nil {
			return false
		}
		for _, c := range j.Choices {
			switch {
			case c.Delta.Content != "":
				_, _ = text.WriteString(c.Delta.Content)
			case c.Message.Content != "":
				_, _ = text.WriteString(c.Message.Content)
			default:
				_, _ = text.WriteString(c.Text)
			}
			if c.FinishReason != "" {
				a.stop = c.FinishReason
			}
		}
		switch j.Type {
		case "content_block_delta":
			var d struct {
				Text string `json:"text"`
			}
			if json.Unmarshal(j.Delta, &d) == nil {
				_, _ = text.WriteString(d.Text)
			}
		case "message_delta":
			var d struct {
				StopReason string `json:"stop_reason"`
			}
			if json.Unmarshal(j.Delta, &d) == nil && d.StopReason != "" {
				a.stop = d.StopReason
			}
		case "response.output_text.delta":
			var d string
			if json.Unmarshal(j.Delta, &d) == nil {
				_, _ = text.WriteString(d)
			}
		case "response.completed", "response.incomplete":
			// A Responses stream cut by max_output_tokens ends with response.incomplete.
			if j.Response != nil && j.Response.Incomplete != nil && j.Response.Incomplete.Reason != "" {
				a.stop = j.Response.Incomplete.Reason
			}
		}
		if j.Role == "assistant" && len(j.Content) > 0 {
			_, _ = text.WriteString(textOf(j.Content))
		}
		if j.StopReason != "" {
			a.stop = j.StopReason
		}
		// A Responses body (not streamed): the text is in output[] message items.
		if j.Object == "response" {
			for _, item := range j.Output {
				if item.Type == "message" {
					_, _ = text.WriteString(textOf(item.Content))
				}
			}
		}
		if j.Incomplete != nil && j.Incomplete.Reason != "" {
			a.stop = j.Incomplete.Reason
		}
		return true
	}
	for _, part := range []string{body, tail} {
		s := strings.TrimSpace(part)
		if s == "" {
			continue
		}
		if strings.HasPrefix(s, "{") && take([]byte(s)) {
			continue
		}
		for _, line := range strings.Split(s, "\n") {
			d, ok := strings.CutPrefix(line, "data:")
			d = strings.TrimSpace(d)
			if !ok || d == "" || d == "[DONE]" {
				continue
			}
			take([]byte(d)) // a line cut by the size cap is skipped
		}
	}
	a.text = text.String()
	return a
}

func sha(s string) string {
	h := sha1.Sum([]byte(s))
	return hex.EncodeToString(h[:])[:12]
}

var (
	digits = regexp.MustCompile(`\d+`)
	spaces = regexp.MustCompile(`\s+`)
)

// template is a prompt with its variable parts flattened (numbers,
// whitespace, case): its first 400 characters.
func template(s string) string {
	t := strings.TrimSpace(spaces.ReplaceAllString(digits.ReplaceAllString(strings.ToLower(s), "0"), " "))
	return cutRunes(t, 400)
}

func cutRunes(s string, n int) string {
	if utf8.RuneCountInString(s) <= n {
		return s
	}
	return string([]rune(s)[:n])
}

// compressRatio is the compressed size over the size: repetitive text
// compresses far below ordinary prose (about 0.35-0.6 for Chinese or English).
// -1 for text too short to tell.
func compressRatio(s string) float64 {
	if len(s) < 200 {
		return -1
	}
	var buf bytes.Buffer
	w := zlib.NewWriter(&buf)
	_, _ = w.Write([]byte(s))
	_ = w.Close()
	return float64(buf.Len()) / float64(len(s))
}

// longDemand: a request that asks for length or repetition rather than for a
// result.
var longDemand = regexp.MustCompile(`(?i)(越长越好|尽量长|尽可能长|至少\s*\d+\s*(字|词|个字|tokens?)|不少于\s*\d+|重复\s*\d*\s*(遍|次)|一直写|继续写|不要停|as long as possible|at least \d+ (words|tokens)|repeat (this|the following|it)\b|keep (going|writing)|never stop|maximum length)`)

var scriptedUA = regexp.MustCompile(`(?i)(python-requests|python-httpx|aiohttp|curl/|wget|go-http-client|node-fetch|axios|okhttp|java/|libwww|httpclient|^openai/python|^openai/js|^anthropic/python)`)

var (
	cliUA  = regexp.MustCompile(`(?i)claude-cli|claude-code`)
	ideUA  = regexp.MustCompile(`(?i)cursor|vscode|jetbrains|cline|continue|copilot`)
	chatUA = regexp.MustCompile(`(?i)mozilla|chrome|safari|cherry|chatbox|lobe|open-?webui`)
)

// clientOf is the kind of client a request came from: an SDK (x-stainless-*
// headers), a coding agent, an IDE, a chat app, a script, other or none.
func clientOf(h reqlog.HeaderMap) string {
	ua := h["user-agent"]
	if lang := h["x-stainless-lang"]; lang != "" {
		return "sdk:" + lang
	}
	switch {
	case cliUA.MatchString(ua):
		return "claude-code"
	case strings.Contains(strings.ToLower(ua), "codex"):
		return "codex"
	case ideUA.MatchString(ua):
		return "ide"
	case chatUA.MatchString(ua):
		return "chat-app"
	}
	if m := scriptedUA.FindString(ua); m != "" {
		return "script:" + strings.TrimSuffix(strings.ToLower(m), "/")
	}
	if ua != "" {
		return "other"
	}
	return "none"
}

// Features are what one request contributes to its source. No body is kept.
type Features struct {
	ID          string
	At          time.Time
	Model       string
	Client      string
	Agentic     bool
	PromptHash  string
	Fingerprint string
	LongDemand  bool
	Scripted    bool
	OutLen      int
	Repetitive  bool
	MaxedOut    bool
}

var maxedOut = map[string]bool{"length": true, "max_tokens": true, "max_output_tokens": true}

// FeaturesOf reads one stored document. ok is false for a request that is not
// audited: a failed one (status >= 400) or one whose body is not a model
// request.
func FeaturesOf(d *reqlog.Document) (Features, bool) {
	if d.StatusCode >= 400 {
		return Features{}, false
	}
	req := parseRequest(d.RequestBody)
	if !req.ok {
		return Features{}, false
	}
	at, err := time.Parse(time.RFC3339Nano, d.Timestamp)
	if err != nil {
		return Features{}, false
	}
	ans := parseAnswer(d.ResponseBody, d.ResponseBodyTail)
	client := clientOf(d.RequestHeader)
	outLen := utf8.RuneCountInString(ans.text)
	maxTok := ""
	if req.maxTokens > 0 {
		maxTok = strconv.FormatInt(req.maxTokens, 10)
	}
	return Features{
		ID:          d.ClientRequestID,
		At:          at,
		Model:       d.Model,
		Client:      client,
		Agentic:     req.agentic,
		PromptHash:  sha(req.lastUser),
		Fingerprint: sha(strings.Join([]string{sha(cutRunes(template(req.system), 300)), sha(template(req.lastUser)), d.Model, client, maxTok}, "|")),
		LongDemand:  longDemand.MatchString(req.lastUser) || longDemand.MatchString(req.system),
		Scripted:    strings.HasPrefix(client, "script:") || strings.HasPrefix(client, "sdk:"),
		OutLen:      outLen,
		Repetitive:  outLen >= 2000 && func() bool { r := compressRatio(ans.text); return r >= 0 && r < 0.2 }(),
		MaxedOut:    maxedOut[ans.stop],
	}, true
}

// Excerpt is what the model is shown of one request: the system prompt, the
// last user input and the answer, clipped.
type Excerpt struct {
	At     time.Time
	System string
	Prompt string
	Answer string
}

// ExcerptOf reads a fetched document for review.
func ExcerptOf(d *reqlog.Document) Excerpt {
	req := parseRequest(d.RequestBody)
	ans := parseAnswer(d.ResponseBody, d.ResponseBodyTail)
	at, _ := time.Parse(time.RFC3339Nano, d.Timestamp)
	return Excerpt{At: at, System: req.system, Prompt: req.lastUser, Answer: ans.text}
}
