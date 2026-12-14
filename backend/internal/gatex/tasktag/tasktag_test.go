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
			`{"messages":[{"role":"user","content":"hello"}],"response_format":{"type":"json_object"}}`, "unknown:unknown"},
		{"keyword deep in a long system prompt does not count", "/v1/chat/completions", "Go-http-client/1.1",
			`{"messages":[{"role":"system","content":"You are a helpful assistant for an online store. ` + strings.Repeat("Answer politely and briefly. ", 20) +
				`When the user asks, you may summarize or extract order details."},{"role":"user","content":"hello"}]}`, "unknown:unknown"},
		{"keyword at the opening of the system prompt counts", "/v1/chat/completions", "Go-http-client/1.1",
			`{"messages":[{"role":"system","content":"Summarize the following meeting notes in three bullets."},{"role":"user","content":"notes..."}]}`,
			"information:summarization"},
		{"zcode (verified) is coding", "/v1/chat/completions", "ZCode/4.2.0 ai-sdk/provider-utils/4.0.39 runtime/node.js/24",
			`{"messages":[{"role":"user","content":"修复登录接口报错"}]}`, "software:debugging"},
		{"codex desktop (verified) is coding", "/v1/responses", "Codex Desktop/0.174.0-alpha.17 (Windows 10.0.26300; x86_64) unknown (Codex Desktop; 26.1201.41126)",
			`{"input":[{"type":"message","role":"user","content":[{"type":"input_text","text":"新增一个导出按钮"}]}]}`, "software:implementation"},
		{"traex (not verified) is not taken for coding", "/v1/chat/completions", "traex-tui/0.221.0 (Windows 10.0.26300; x86_64) WindowsTerminal (traex-tui; 0.221.0)",
			`{"messages":[{"role":"user","content":"修复登录接口报错"}]}`, "unknown:unknown"},
		{"pi (not verified) is not taken for coding", "/v1/chat/completions", "pi/1.10.0 (win32; node/v22.23.2; x64)",
			`{"messages":[{"role":"user","content":"新增一个导出按钮"}]}`, "unknown:unknown"},
		{"chatgpt desktop via codex is chat, not coding", "/v1/responses", "codex_chatgpt_desktop/1.0 (Mac OS; arm64)",
			`{"input":"hmm"}`, "assistance:unknown"},
		{"a general agent is not coding by itself", "/v1/chat/completions", "WorkBuddy/5.12.3 WorkBuddy/5.12.3 CLI/2.181.0",
			`{"messages":[{"role":"user","content":"帮我写一封请假邮件，起草一下"}]}`, "writing:drafting"},
		{"a general agent with coding tools is coding", "/v1/chat/completions", "WorkBuddy/5.12.3 WorkBuddy/5.12.3 CLI/2.181.0",
			`{"messages":[{"role":"user","content":"hmm"}],"tools":[{"type":"function","function":{"name":"read_file"}},{"type":"function","function":{"name":"edit_file"}}]}`,
			"software:unknown"},
		{"claude agent sdk is not coding by itself", "/v1/messages", "claude-cli/2.1.335 (external, claude-desktop-3p, agent-sdk/0.3.335)",
			`{"messages":[{"role":"user","content":"hmm"}]}`, "unknown:unknown"},
		{"summarise", "/v1/chat/completions", "", `{"messages":[{"role":"user","content":"请总结这篇文章"}]}`, "information:summarization"},
		{"grounded qa via tool", "/v1/responses", "", `{"input":"what is the weather","tools":[{"type":"web_search_preview"}]}`, "information:grounded_qa"},
		{"customer service", "/v1/chat/completions", "",
			`{"messages":[{"role":"system","content":"你是某电商平台的客服"},{"role":"user","content":"我的快递到哪了"}]}`, "assistance:customer_service"},
		{"gemini drafting", "/v1beta/models/gemini-2.5-pro:generateContent", "google-genai-sdk/1.0",
			`{"systemInstruction":{"parts":[{"text":"be concise"}]},"contents":[{"role":"user","parts":[{"text":"帮我写一封请假邮件，起草一下"}]}]}`, "writing:drafting"},
		{"chat ui not verified: no fallback", "/v1/chat/completions", "Mozilla/5.0 Cherry Studio", `{"messages":[{"role":"user","content":"你好"}]}`, "unknown:unknown"},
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

// The catalog translates the User-Agents the DMZ gateway saw over 7 days (most
// requests first) and the common clients. verified: the kind may feed the
// rules; everything else is sampled.
func TestClientCatalog(t *testing.T) {
	const yes, no = true, false
	cases := []struct {
		ua, kind, name string
		verified       bool
	}{
		// Libraries: certain as libraries, the application unknown: sampled.
		{"Go-http-client/1.1", ClientSDK, "Go net/http", no},
		{"hertz", ClientSDK, "Hertz（字节 CloudWeGo Go 框架）", no},
		{"python-httpx/0.28.1", ClientSDK, "Python httpx", no},
		{"curl/8.14.1", ClientSDK, "curl", no},
		{"curl", ClientSDK, "curl", no},
		{"OpenAI/Python 1.55.3", ClientSDK, "OpenAI Python SDK", no},
		{"AsyncOpenAI/Python 3.22.1", ClientSDK, "OpenAI Python SDK", no},
		{"CustomAsyncOpenAI/Python 1.0", ClientSDK, "OpenAI Python SDK", no},
		{"Python-urllib/3.14", ClientSDK, "Python urllib", no},
		{"python-requests/2.34.2", ClientSDK, "Python requests", no},
		{"node", ClientSDK, "Node.js", no},
		{"Java-http-client/21", ClientSDK, "Java HttpClient", no},
		{"Java/17.0.20", ClientSDK, "Java", no},
		{"okhttp/4.12.0", ClientSDK, "OkHttp", no},
		{"undici", ClientSDK, "Node undici", no},
		{"OpenAI/JS 5.20.0", ClientSDK, "OpenAI Node SDK", no},
		{"PostmanRuntime/7.43.0", ClientSDK, "Postman", no},
		{"HoppscotchKernel/0.2.0", ClientSDK, "Hoppscotch", no},
		{"IntelliJ HTTP Client/IntelliJ IDEA 2025.3", ClientSDK, "IntelliJ HTTP Client", no},
		{"Mozilla/5.0 (Windows NT; Windows NT 10.0; zh-CN) WindowsPowerShell/5.1", ClientSDK, "PowerShell", no},
		{"Mozilla/5.0 (X11; Linux x86_64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/120.0 Safari/537.36", ClientBrowser, "浏览器", no},

		// Verified products.
		{"WorkBuddy/5.12.3 WorkBuddy/5.12.3 CLI/2.181.0", ClientAgent, "WorkBuddy（腾讯）", yes},
		{"CLI/2.181.0 WorkBuddy/2.181.0", ClientAgent, "WorkBuddy（腾讯）", yes},
		{"deepseek-harness/0.2.2-rc.5 (+https://github.com/deepseek-ai/deepseek-harness) dsh-profile/desktop", ClientAgent, "DeepSeek Harness", yes},
		{"ZCode/4.2.0 ai-sdk/provider-utils/4.0.39 runtime/node.js/24", ClientCodingOther, "ZCode（智谱）", yes},
		{"ZCode/4.2.0 ai/6.0.193 ai-sdk/provider-utils/4.0.39 runtime/node.js/24", ClientCodingOther, "ZCode（智谱）", yes},
		{"claude-cli/2.1.327 (external, cli)", ClientClaudeCode, "Claude Code", yes},
		{"claude-cli/2.1.182 (external, cli, workload/cron)", ClientClaudeCode, "Claude Code", yes},
		{"claude-cli/2.1.331 (external, sdk-cli)", ClientAgent, "Claude Agent SDK", yes},
		{"claude-cli/2.1.335 (external, claude-desktop-3p, agent-sdk/0.3.335)", ClientAgent, "Claude Agent SDK", yes},
		{"opencode/latest/2.5.1/cli", ClientOpenCode, "OpenCode", yes},
		{"opencode/latest/2.5.1/acp", ClientOpenCode, "OpenCode", yes},
		{"opencode ai-sdk/provider-utils/4.0.0 runtime/bun/1.3", ClientOpenCode, "OpenCode", yes},
		{"langchain4j-openai", ClientWorkflow, "LangChain4j", yes},
		{"CodeBuddyIDE/5.0.0 CodeBuddy/2.188.1 Agent/CBC/0.2.0-snapshot", ClientCodingOther, "CodeBuddy（腾讯）", yes},
		{"antigravity/hub/2.39.0 (aidev_client; os_type=windows; arch=amd64)", ClientCodingOther, "Antigravity（Google）", yes},
		{"orca_desktop/0.175.0 (Mac OS 26.6.2; arm64) unknown (orca_desktop; 0.0.0)", ClientCodingOther, "Orca", yes},
		{"litellm/1.106.0", ClientRelay, "LiteLLM", yes},
		{"WeKnora", ClientWorkflow, "WeKnora（腾讯）", yes},
		{"trae-cliproxyapi", ClientRelay, "CLIProxyAPI 中转", yes},
		{"Codex Desktop/0.174.0-alpha.17 (Windows 10.0.26300; x86_64) unknown (Codex Desktop; 26.1201.41126)", ClientCodex, "Codex Desktop", yes},
		{"codex_exec/0.213.1 (Windows 10.0.26200; x86_64) unknown (codex_exec; 0.213.1)", ClientCodex, "Codex Exec", yes},
		{"codex-tui/0.177.4 (Windows 10.0.26300; x86_64) WindowsTerminal (codex-tui; 0.177.4)", ClientCodex, "Codex CLI", yes},
		{"codex_cli_rs/0.213.1 (Windows 10.0.26300; x86_64) unknown", ClientCodex, "Codex CLI", yes},
		{"codex_chatgpt_desktop/1.0 (Mac OS; arm64)", ClientChatUI, "ChatGPT Desktop", yes},
		{"T3 Code/0.1 (Windows; x86_64) unknown (T3 Code; 0.1)", ClientCodingOther, "T3 Code", yes},

		// Seen on DMZ, not confirmed: translated, sampled.
		{"trae-relay/0.1 direct-channel", ClientRelay, "trae-relay（疑为中转）", no},
		{"Trae", ClientCodingOther, "Trae（疑为 Trae IDE）", no},
		{"pi/1.8.0 (win32; node/v22.23.2; x64)", ClientCodingOther, "pi（疑为 Pi Coding Agent）", no},
		{"pi (win32 10.0.26200; x64)", ClientCodingOther, "pi（疑为 Pi Coding Agent）", no},
		{"traex-tui/0.220.0 (Mac OS 27.2.1; arm64) Orca/1.4.291 (traex-tui; 0.220.0)", ClientCodingOther, "traex（疑为 Trae CLI）", no},
		{"traex-acp/0.216.0 (Mac OS 27.2.1; arm64) Apple_Terminal/488.9 (traex-acp; 0.216.0)", ClientCodingOther, "traex（疑为 Trae CLI，ACP）", no},
		{"Yunce", "", "Yunce", no},
		{"synapse", "", "synapse", no},

		// Not seen on DMZ: their User-Agents are not checked.
		{"GeminiCLI/0.9.0 (darwin; arm64)", ClientGeminiCLI, "Gemini CLI", no},
		{"Kilo-Code/4.0", ClientCline, "Kilo Code", no},
		{"Cursor/1.5", ClientCursor, "Cursor", no},
		{"Mozilla/5.0 Cherry Studio", ClientChatUI, "Cherry Studio", no},
		{"Anthropic/Python 0.60.0", ClientSDK, "Anthropic SDK", no},
	}
	for _, c := range cases {
		info, ok := LookupClient(c.ua)
		if !ok || info.Kind != c.kind || info.Name != c.name || info.Verified != c.verified {
			t.Errorf("LookupClient(%q) = %+v, %v; want %q, %q, verified %v", c.ua, info, ok, c.kind, c.name, c.verified)
		}
		if info.Evidence == "" {
			t.Errorf("LookupClient(%q): every entry says where it was checked or why not", c.ua)
		}
	}
	for _, ua := range []string{"", "some-unknown-app/1.0"} {
		if _, ok := LookupClient(ua); ok {
			t.Errorf("LookupClient(%q) should not know it", ua)
		}
	}
}

// What is not vouched for is marked for sampling; a verified client is not.
func TestSampleMarking(t *testing.T) {
	for ua, want := range map[string]bool{
		"":                                      true,
		"hertz":                                 true,
		"Go-http-client/1.1":                    true,
		"pi/1.10.0 (win32; node/v22.23.2; x64)": true,
		"some-unknown-app/1.0":                  true,
		"claude-cli/2.1.327 (external, cli)":    false,
		"WorkBuddy/5.12.3 WorkBuddy/5.12.3 CLI/2.181.0": false,
	} {
		if got := Extract("/v1/chat/completions", hdr(ua), []byte(`{"messages":[{"role":"user","content":"hi"}]}`)).Sample; got != want {
			t.Errorf("Sample(%q) = %v, want %v", ua, got, want)
		}
	}
}

// A User-Agent that names no particular client leaves the system prompt to
// recognise a coding agent.
func TestClientFromSystemPrompt(t *testing.T) {
	f := Extract("/v1/messages", hdr("Go-http-client/1.1"), []byte(`{"system":"You are Claude Code, Anthropic's official CLI.","messages":[{"role":"user","content":"hmm"}]}`))
	if f.Client != ClientClaudeCode {
		t.Fatalf("client = %q", f.Client)
	}
	f = Extract("/v1/messages", hdr("WorkBuddy/5.12.3"), []byte(`{"system":"You are a helpful assistant.","messages":[]}`))
	if f.Client != ClientAgent {
		t.Fatalf("client = %q", f.Client)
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

// Offered to stage 2: unknown labels and requests marked for sampling; a known
// label from a verified client is not.
func TestTaggerEscalation(t *testing.T) {
	if New(Config{Enabled: false}, nil).Tag("/v1/embeddings", nil, nil, "", 0, time.Now()) != (Label{}) {
		t.Fatal("a disabled tagger must not label")
	}
	o := &offers{}
	tg := New(DefaultConfig(), o)
	codex := hdr("codex_cli_rs/0.213.1 (Mac OS; arm64)")
	tg.Tag("/v1/embeddings", codex, nil, "client:known-verified", 1, time.Now())
	tg.Tag("/v1/chat/completions", hdr("curl/8"), []byte(`{"messages":[{"role":"user","content":"hello"}]}`), "client:unknown", 1, time.Now())
	tg.Tag("/v1/chat/completions", hdr("hertz"), []byte(`{"messages":[{"role":"user","content":"请总结这篇文章"}]}`), "client:known-sampled", 1, time.Now())
	var got []string
	for _, c := range o.got {
		got = append(got, c.RequestID)
	}
	if strings.Join(got, ",") != "client:unknown,client:known-sampled" {
		t.Fatalf("offers = %v", got)
	}
	if !o.got[1].Features.Sample || o.got[1].Features.ClientName != "Hertz（字节 CloudWeGo Go 框架）" {
		t.Fatalf("candidate features = %+v", o.got[1].Features)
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
