//go:build unit

package tasktag

import (
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/spf13/viper"
)

func hdr(ua string) http.Header {
	h := http.Header{}
	if ua != "" {
		h.Set("User-Agent", ua)
	}
	return h
}

func inTaxonomy(l Label) bool {
	for _, m := range Taxonomy {
		if m.Macro != l.Macro {
			continue
		}
		for _, s := range m.Subs {
			if s == l.Sub {
				return true
			}
		}
	}
	return false
}

func TestClassify(t *testing.T) {
	cases := []struct {
		name, path, ua, body string
		want                 string
	}{
		{"embeddings", "/v1/embeddings", "openai/python 1.0", `{"model":"m","input":"hello"}`, "retrieval:embedding"},
		{"rerank", "/v1/rerank", "", `{"model":"m","query":"q","documents":["a"]}`, "retrieval:rerank"},
		{"gemini embed", "/v1beta/models/text-embedding-004:embedContent", "", `{"content":{"parts":[{"text":"x"}]}}`, "retrieval:embedding"},
		{"image generation", "/v1/images/generations", "", `{"model":"gpt-image-1","prompt":"a cat"}`, "media:image_generation"},
		{"video", "/v1/videos/generations", "", `{"model":"seedance","prompt":"a cat"}`, "media:video_generation"},
		{"tts", "/v1/tts", "", `{"input":"hi"}`, "media:audio"},
		{"gemini image output", "/v1beta/models/gemini-image:generateContent", "",
			`{"contents":[{"role":"user","parts":[{"text":"draw a cat"}]}],"generationConfig":{"responseModalities":["TEXT","IMAGE"]}}`, "media:image_generation"},
		{"web search endpoint", "/v1/web_search", "", `{"query":"x"}`, "information:research"},

		{"claude code debugging, tool results skipped", "/v1/messages", "claude-cli/2.1.0 (external, cli)",
			`{"system":[{"type":"text","text":"You are Claude Code, Anthropic's official CLI for Claude."}],
			  "messages":[
			    {"role":"user","content":[{"type":"text","text":"<system-reminder>ignore me: implement</system-reminder>"},{"type":"text","text":"The build fails with panic: nil map"}]},
			    {"role":"assistant","content":[{"type":"tool_use","id":"t1","name":"Bash","input":{}}]},
			    {"role":"user","content":[{"type":"tool_result","tool_use_id":"t1","content":"please review the code"}]}
			  ],"tools":[{"name":"Bash"},{"name":"Edit"}]}`, "software:debugging"},
		{"claude code by system prompt only", "/v1/messages", "Anthropic/JS 0.50",
			`{"system":"You are Claude Code, Anthropic's official CLI for Claude.","messages":[{"role":"user","content":"帮我实现一个登录功能"}]}`,
			"software:implementation"},
		{"codex review", "/v1/responses", "codex_cli_rs/0.50.0 (Mac OS; arm64)",
			`{"instructions":"You are Codex.","input":[{"type":"message","role":"user","content":[{"type":"input_text","text":"Please do a code review of my branch"}]}]}`,
			"software:code_review"},
		{"coding tools without client", "/v1/chat/completions", "python-requests/2.31",
			`{"messages":[{"role":"user","content":"add unit test for parser"}],"tools":[{"type":"function","function":{"name":"read_file"}},{"type":"function","function":{"name":"write_to_file"}}]}`,
			"software:testing"},
		{"coding without keyword", "/v1/messages", "claude-cli/2.1.0", `{"messages":[{"role":"user","content":"hmm"}]}`, "software:unknown"},
		{"coding, only tool results", "/v1/messages", "claude-cli/2.1.0",
			`{"messages":[{"role":"user","content":[{"type":"tool_result","tool_use_id":"t","content":"ok"}]}]}`, "software:unknown"},

		{"roleplay card", "/v1/chat/completions", "",
			`{"messages":[{"role":"system","content":"You are {{char}}. Stay in character."},{"role":"user","content":"hi"}]}`, "creative:roleplay"},
		{"translation", "/v1/chat/completions", "openai/python 1.0",
			`{"messages":[{"role":"system","content":"You are a helpful assistant."},{"role":"user","content":"把下面这段翻译成英文：你好"}]}`, "writing:translation"},
		{"classification in system", "/v1/chat/completions", "",
			`{"messages":[{"role":"system","content":"Classify the ticket into one of: billing, bug, other."},{"role":"user","content":"I was charged twice"}],"max_tokens":5}`,
			"data:classification"},
		{"extraction with schema", "/v1/chat/completions", "",
			`{"messages":[{"role":"user","content":"Extract the invoice number"}],"response_format":{"type":"json_schema","json_schema":{}}}`, "data:extraction"},
		{"json mode, nothing else", "/v1/chat/completions", "",
			`{"messages":[{"role":"user","content":"hello"}],"response_format":{"type":"json_object"}}`, "data:unknown"},
		{"summarise", "/v1/chat/completions", "", `{"messages":[{"role":"user","content":"请总结这篇文章"}]}`, "information:summarization"},
		{"grounded qa via tool", "/v1/responses", "", `{"input":"what is the weather","tools":[{"type":"web_search_preview"}]}`, "information:grounded_qa"},
		{"customer service", "/v1/chat/completions", "",
			`{"messages":[{"role":"system","content":"你是某电商平台的客服"},{"role":"user","content":"我的快递到哪了"}]}`, "assistance:customer_service"},
		{"gemini drafting", "/v1beta/models/gemini-2.5-pro:generateContent", "google-genai-sdk/1.0",
			`{"systemInstruction":{"parts":[{"text":"be concise"}]},"contents":[{"role":"user","parts":[{"text":"帮我写一封请假邮件，起草一下"}]}]}`, "writing:drafting"},
		{"chat ui fallback", "/v1/chat/completions", "Mozilla/5.0 Cherry Studio", `{"messages":[{"role":"user","content":"你好"}]}`, "assistance:unknown"},
		{"nothing known", "/v1/chat/completions", "curl/8.0", `{"messages":[{"role":"user","content":"hello"}]}`, "unknown:unknown"},
		{"not json", "/v1/chat/completions", "", `not json`, "unknown:unknown"},
		{"empty body", "/v1/messages", "", ``, "unknown:unknown"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			l := Classify(Extract(c.path, hdr(c.ua), []byte(c.body)))
			if got := l.Tag(); got != c.want {
				t.Fatalf("tag = %q, want %q", got, c.want)
			}
			if l.Source != SourceRule {
				t.Fatalf("source = %q", l.Source)
			}
			if !inTaxonomy(l) {
				t.Fatalf("label %q is not in the taxonomy", l.Tag())
			}
		})
	}
}

func TestExtractBounds(t *testing.T) {
	long := strings.Repeat("字", 5000)
	f := Extract("/v1/chat/completions", hdr(""), []byte(`{"messages":[{"role":"system","content":"`+long+`"},{"role":"user","content":"`+long+`"}],"metadata":{"user_id":"sess-1"}}`))
	if len(f.System) > maxTextBytes || len(f.User) > maxTextBytes || f.User == "" {
		t.Fatalf("texts not cut: %d %d", len(f.System), len(f.User))
	}
	if !strings.HasPrefix(long, f.User) {
		t.Fatal("cut text is not a prefix on a rune boundary")
	}
	if f.SessionKey != "sess-1" {
		t.Fatalf("session = %q", f.SessionKey)
	}
	h := hdr("")
	h.Set("Session_id", "abc")
	if f := Extract("/v1/responses", h, []byte(`{"input":"x"}`)); f.SessionKey != "abc" {
		t.Fatalf("header session = %q", f.SessionKey)
	}
}

func TestStripReminders(t *testing.T) {
	got := stripReminders("a<system-reminder>x</system-reminder>b<system-reminder>y")
	if got != "ab" {
		t.Fatalf("got %q", got)
	}
}

type offers struct{ got []Candidate }

func (o *offers) Offer(c Candidate) { o.got = append(o.got, c) }

func TestTaggerEscalatesUnknownOnly(t *testing.T) {
	if New(Config{Enabled: false}, nil).Tag("/v1/embeddings", nil, nil, "", 0, time.Now()) != (Label{}) {
		t.Fatal("a disabled tagger must not label")
	}
	o := &offers{}
	tg := New(DefaultConfig(), o)
	tg.Tag("/v1/embeddings", nil, nil, "client:1", 1, time.Now())
	tg.Tag("/v1/chat/completions", hdr("curl/8"), []byte(`{"messages":[{"role":"user","content":"hello"}]}`), "client:2", 1, time.Now())
	if len(o.got) != 1 || o.got[0].RequestID != "client:2" {
		t.Fatalf("offers = %+v", o.got)
	}
}

func TestLoadConfig(t *testing.T) {
	c := LoadConfig(viper.New())
	if !c.Enabled || c.LLM.Enabled || c.Validate() != nil {
		t.Fatalf("defaults = %+v", c)
	}
	v := viper.New()
	v.Set(KeyEnabled, false)
	v.Set(KeyLLMEnabled, true)
	v.Set(KeyLLMSampleRate, 1.5)
	c = LoadConfig(v)
	if c.Enabled || !c.LLM.Enabled {
		t.Fatalf("read = %+v", c)
	}
	if c.Validate() == nil {
		t.Fatal("a sample rate above 1 must be refused")
	}
}

func BenchmarkTagClaudeCode(b *testing.B) {
	var sb strings.Builder
	sb.WriteString(`{"system":[{"type":"text","text":"You are Claude Code"}],"messages":[`)
	for i := 0; i < 200; i++ {
		sb.WriteString(`{"role":"user","content":[{"type":"tool_result","tool_use_id":"t","content":"` + strings.Repeat("x", 2000) + `"}]},`)
		sb.WriteString(`{"role":"assistant","content":[{"type":"text","text":"ok"}]},`)
	}
	sb.WriteString(`{"role":"user","content":"fix the failing build"}],"tools":[{"name":"Bash"},{"name":"Edit"}]}`)
	body := []byte(sb.String())
	tg := New(DefaultConfig(), nil)
	h := hdr("claude-cli/2.1.0")
	b.SetBytes(int64(len(body)))
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		tg.Tag("/v1/messages", h, body, "", 0, time.Time{})
	}
}
