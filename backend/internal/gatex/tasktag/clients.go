package tasktag

import "strings"

// The client catalog: the User-Agent of a request translated to the client
// that sent it. Each entry is a key (fragments of the lower-case User-Agent)
// and a value: the product name a person reads, the client kind the rules use,
// and whether the translation is verified.
//
// Verified means both halves are confirmed by a source written next to the
// entry: the User-Agent really is that product's (its source code, a capture,
// or the product's own name as the first token), and what the product is for
// (its official page or repository). Only a verified entry's kind feeds the
// rules. Everything else is translated for people to read but marked for
// sampling (Features.Sample): like OpenRouter's app attribution, a sample of
// those requests is looked at to learn what they are, instead of guessing from
// the User-Agent. A plain HTTP library (Go-http-client, hertz, python-httpx,
// curl...) is verified as a library but says nothing of the application
// behind it, so it is sampled too.
//
// The first entry whose key matches answers, so a specific key comes before a
// general one. The entries cover the User-Agents the DMZ gateway saw over the 7
// days to 2026-12-14 (348 distinct values, checked one by one) and the common
// clients. A new client is one line here plus one case in TestClientCatalog.

// ClientInfo is the translation of one User-Agent.
type ClientInfo struct {
	// Kind is the client kind (ClientClaudeCode...), "" when unknown.
	Kind string
	// Name is the product (or library) name.
	Name string
	// Verified: the kind may be used to label the task.
	Verified bool
	// Evidence is where the translation was checked, or why it is not
	// verified.
	Evidence string
}

type clientEntry struct {
	prefix string   // the User-Agent starts with it ("" for none)
	all    []string // the User-Agent contains every one of them
	ClientInfo
}

func (e clientEntry) match(ua string) bool {
	if e.prefix == "" && len(e.all) == 0 {
		return false
	}
	if e.prefix != "" && !strings.HasPrefix(ua, e.prefix) {
		return false
	}
	for _, s := range e.all {
		if !strings.Contains(ua, s) {
			return false
		}
	}
	return true
}

func has(s ...string) clientEntry { return clientEntry{all: s} }
func starts(p string) clientEntry { return clientEntry{prefix: p} }

// ok is a verified entry; evidence names the source.
func (e clientEntry) ok(kind, name, evidence string) clientEntry {
	e.ClientInfo = ClientInfo{Kind: kind, Name: name, Verified: true, Evidence: evidence}
	return e
}

// guess is an entry translated for reading only: sampled, never used by the
// rules. why says what is not confirmed.
func (e clientEntry) guess(kind, name, why string) clientEntry {
	e.ClientInfo = ClientInfo{Kind: kind, Name: name, Evidence: why}
	return e
}

const (
	evClaudeCode = "sub2api 抓包与校验：service/header_util.go、service/claude_code_validator.go（claude-cli/x.y.z）"
	evCodex      = "codex-rs originator 官方列表，本仓库 pkg/openai/request.go 照录"
	evLibrary    = "HTTP 库，不代表具体应用，需抽样"
	evUnseen     = "DMZ 未出现，UA 写法未核实"
)

var clientCatalog = []clientEntry{
	// Claude. The Agent SDK and Claude Desktop's third-party mode also send
	// claude-cli: they are agents of any kind, not coding work by themselves.
	has("claude-cli", "agent-sdk").ok(ClientAgent, "Claude Agent SDK", evClaudeCode+"；agent-sdk 标记见 service/identity_service.go"),
	has("claude-cli", "sdk-cli").ok(ClientAgent, "Claude Agent SDK", evClaudeCode+"；sdk-cli 为 SDK 启动的入口"),
	has("claude-cli", "claude-desktop").ok(ClientAgent, "Claude Desktop", evClaudeCode+"；claude-desktop-3p 见 service/identity_service.go"),
	starts("claude-cli/").ok(ClientClaudeCode, "Claude Code", evClaudeCode),

	// OpenAI Codex: the originator names the client (codex-rs default_client.rs).
	starts("codex_chatgpt_desktop/").ok(ClientChatUI, "ChatGPT Desktop", evCodex+"（is_first_party_chat_originator）"),
	starts("codex_atlas/").ok(ClientChatUI, "ChatGPT Atlas", evCodex+"（is_first_party_chat_originator）"),
	starts("codex_sdk_ts/").ok(ClientAgent, "Codex SDK", evCodex),
	starts("codex_exec/").ok(ClientCodex, "Codex Exec", evCodex),
	starts("codex-tui/").ok(ClientCodex, "Codex CLI", evCodex),
	starts("codex_cli_rs/").ok(ClientCodex, "Codex CLI", evCodex),
	starts("codex_vscode_copilot/").ok(ClientCodex, "Codex（Copilot 集成）", evCodex),
	starts("codex_vscode/").ok(ClientCodex, "Codex VS Code 扩展", evCodex),
	starts("codex_app/").ok(ClientCodex, "Codex", evCodex),
	starts("codex desktop/").ok(ClientCodex, "Codex Desktop", evCodex+"（\"Codex \" 前缀家族；service/openai_quota_service.go）"),

	// Products whose User-Agent is their own name, the product a coding tool.
	starts("antigravity/").ok(ClientCodingOther, "Antigravity（Google）", "本仓库 pkg/antigravity/oauth.go 按此格式模拟 Antigravity；产品为 Google 的智能体开发平台"),
	starts("zcode/").ok(ClientCodingOther, "ZCode（智谱）", "Z.ai 的智能体开发环境（VentureBeat、Pandaily 报道）"),
	has("codebuddy").ok(ClientCodingOther, "CodeBuddy（腾讯）", "腾讯云文档：CodeBuddy 的 IDE / 插件 / CLI 三种编程形态"),
	starts("opencode").ok(ClientOpenCode, "OpenCode", "开源编程智能体 OpenCode，UA 首段即产品名"),
	starts("orca_desktop/").ok(ClientCodingOther, "Orca", "github.com/stablyai/orca：并行运行编程智能体的桌面应用（内嵌 Codex 等）"),
	starts("t3 code/").ok(ClientCodingOther, "T3 Code", "github.com/pingdotgg/t3code：编程智能体（Codex、Claude 等）的前端"),

	// General agents: verified, but their task is anything (tools and keywords
	// decide).
	has("workbuddy/").ok(ClientAgent, "WorkBuddy（腾讯）", "腾讯云：WorkBuddy 为办公智能体（写材料、调研、数据分析）"),
	starts("deepseek-harness/").ok(ClientAgent, "DeepSeek Harness", "github.com/deepseek-ai/deepseek-harness：插件化通用智能体框架"),

	// Frameworks and relays: verified as such; the task is the application's.
	starts("weknora").ok(ClientWorkflow, "WeKnora（腾讯）", "github.com/Tencent/WeKnora：RAG 知识库框架"),
	has("cliproxyapi").ok(ClientRelay, "CLIProxyAPI 中转", "github.com/router-for-me/CLIProxyAPI：把 CLI 账号转成 API 的中转"),
	starts("langchain4j").ok(ClientWorkflow, "LangChain4j", "LangChain 的 Java 版，UA 首段即框架名"),
	starts("litellm/").ok(ClientRelay, "LiteLLM", "LiteLLM 代理 / SDK，UA 首段即项目名；背后应用需抽样"),

	// Seen on DMZ, not confirmed: translated for reading, sampled.
	has("traex-acp").guess(ClientCodingOther, "traex（疑为 Trae CLI，ACP）", "UA 与 Codex 同格式，查不到 traex 的公开资料"),
	has("traex-tui").guess(ClientCodingOther, "traex（疑为 Trae CLI）", "UA 与 Codex 同格式，查不到 traex 的公开资料"),
	has("trae-relay").guess(ClientRelay, "trae-relay（疑为中转）", "查不到公开资料"),
	has("trae-cpa").guess(ClientRelay, "trae-cpa（疑为中转评测）", "查不到公开资料"),
	starts("trae").guess(ClientCodingOther, "Trae（疑为 Trae IDE）", "UA 只有 Trae 一词，无法区分 IDE、SOLO 与其他"),
	starts("pi/").guess(ClientCodingOther, "pi（疑为 Pi Coding Agent）", "pi 名字过泛，查不到其 UA 写法"),
	starts("pi (").guess(ClientCodingOther, "pi（疑为 Pi Coding Agent）", "pi 名字过泛，查不到其 UA 写法"),
	starts("yunce").guess("", "Yunce", "查不到公开资料"),
	starts("synapse").guess("", "synapse", "查不到公开资料"),
	starts("magpie").guess("", "magpie", "查不到公开资料"),
	starts("mirasim").guess("", "mirasim", "查不到公开资料"),

	// Common clients not seen on DMZ: the product is known but its
	// User-Agent string is not checked, so they are sampled like the rest.
	has("kilo-code").guess(ClientCline, "Kilo Code", evUnseen),
	has("kilocode").guess(ClientCline, "Kilo Code", evUnseen),
	has("roo-code").guess(ClientCline, "Roo Code", evUnseen),
	has("roocode").guess(ClientCline, "Roo Code", evUnseen),
	has("cline").guess(ClientCline, "Cline", evUnseen),
	has("cursor").guess(ClientCursor, "Cursor", evUnseen),
	has("geminicli").guess(ClientGeminiCLI, "Gemini CLI", evUnseen),
	has("gemini-cli").guess(ClientGeminiCLI, "Gemini CLI", evUnseen),
	has("qwen-code").guess(ClientCodingOther, "Qwen Code", evUnseen),
	has("iflow").guess(ClientCodingOther, "iFlow CLI", evUnseen),
	has("aider").guess(ClientCodingOther, "Aider", evUnseen),
	has("copilot").guess(ClientCodingOther, "GitHub Copilot", evUnseen),
	has("windsurf").guess(ClientCodingOther, "Windsurf", evUnseen),
	has("kiro").guess(ClientCodingOther, "Kiro", evUnseen),
	has("sillytavern").guess(ClientRoleplay, "SillyTavern", evUnseen),
	has("risu").guess(ClientRoleplay, "RisuAI", evUnseen),
	has("open-webui").guess(ClientChatUI, "Open WebUI", evUnseen),
	has("lobe").guess(ClientChatUI, "LobeChat", evUnseen),
	has("cherry").guess(ClientChatUI, "Cherry Studio", evUnseen),
	has("chatbox").guess(ClientChatUI, "Chatbox", evUnseen),
	has("nextchat").guess(ClientChatUI, "NextChat", evUnseen),
	has("dify").guess(ClientWorkflow, "Dify", evUnseen),
	has("n8n").guess(ClientWorkflow, "n8n", evUnseen),
	has("fastgpt").guess(ClientWorkflow, "FastGPT", evUnseen),
	has("langchain").guess(ClientWorkflow, "LangChain", evUnseen),
	has("llamaindex").guess(ClientWorkflow, "LlamaIndex", evUnseen),
	has("coze").guess(ClientWorkflow, "Coze", evUnseen),

	// HTTP libraries and API tools: the library is certain from the first
	// token; the application is not, so every one is sampled.
	has("asyncopenai/python").guess(ClientSDK, "OpenAI Python SDK", evLibrary),
	has("openai/python").guess(ClientSDK, "OpenAI Python SDK", evLibrary),
	starts("openai/js").guess(ClientSDK, "OpenAI Node SDK", evLibrary),
	starts("anthropic/").guess(ClientSDK, "Anthropic SDK", evLibrary),
	starts("google-genai").guess(ClientSDK, "Google GenAI SDK", evLibrary),
	starts("python-httpx/").guess(ClientSDK, "Python httpx", evLibrary),
	starts("python-requests/").guess(ClientSDK, "Python requests", evLibrary),
	starts("python-urllib/").guess(ClientSDK, "Python urllib", evLibrary),
	starts("go-http-client/").guess(ClientSDK, "Go net/http", evLibrary),
	starts("hertz").guess(ClientSDK, "Hertz（字节 CloudWeGo Go 框架）", evLibrary+"；hertz 客户端默认 UA 即 hertz（CloudWeGo 文档），具体应用（如豆包类产品）未确认"),
	starts("java-http-client/").guess(ClientSDK, "Java HttpClient", evLibrary),
	starts("java/").guess(ClientSDK, "Java", evLibrary),
	starts("okhttp/").guess(ClientSDK, "OkHttp", evLibrary),
	starts("undici").guess(ClientSDK, "Node undici", evLibrary),
	starts("axios/").guess(ClientSDK, "axios", evLibrary),
	starts("bun/").guess(ClientSDK, "Bun", evLibrary),
	starts("ai-sdk/").guess(ClientSDK, "Vercel AI SDK", evLibrary),
	starts("node").guess(ClientSDK, "Node.js", evLibrary),
	starts("curl").guess(ClientSDK, "curl", evLibrary),
	has("powershell").guess(ClientSDK, "PowerShell", evLibrary),
	starts("postmanruntime/").guess(ClientSDK, "Postman", "接口调试工具，需抽样"),
	starts("hoppscotchkernel").guess(ClientSDK, "Hoppscotch", "接口调试工具，需抽样"),
	starts("apifox/").guess(ClientSDK, "Apifox", "接口调试工具，需抽样"),
	starts("intellij http client").guess(ClientSDK, "IntelliJ HTTP Client", "接口调试工具，需抽样"),
	starts("mozilla/").guess(ClientBrowser, "浏览器", "网页直接调用，背后应用需抽样"),
}

// LookupClient translates a User-Agent. ok is false when the catalog does not
// know it.
func LookupClient(userAgent string) (info ClientInfo, ok bool) {
	ua := strings.ToLower(strings.TrimSpace(userAgent))
	if ua == "" {
		return ClientInfo{}, false
	}
	for _, e := range clientCatalog {
		if e.match(ua) {
			return e.ClientInfo, true
		}
	}
	return ClientInfo{}, false
}
