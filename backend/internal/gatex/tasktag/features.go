package tasktag

import (
	"net/http"
	"strings"
	"unicode/utf8"

	"github.com/tidwall/gjson"
)

// Endpoint kinds (Features.Endpoint), from the request path.
const (
	EndpointChat      = "chat"      // OpenAI Chat Completions
	EndpointMessages  = "messages"  // Anthropic Messages
	EndpointResponses = "responses" // OpenAI Responses
	EndpointGemini    = "gemini"    // Gemini generateContent
	EndpointEmbedding = "embedding"
	EndpointRerank    = "rerank"
	EndpointImage     = "image"
	EndpointVideo     = "video"
	EndpointAudio     = "audio"
	EndpointSearch    = "search" // standalone web / X search
	EndpointOther     = "other"
)

// Clients (Features.Client), from the User-Agent and the system prompt.
const (
	ClientClaudeCode  = "claude_code"
	ClientCodex       = "codex"
	ClientCline       = "cline" // Cline, Roo Code, Kilo Code
	ClientCursor      = "cursor"
	ClientOpenCode    = "opencode"
	ClientGeminiCLI   = "gemini_cli"
	ClientCodingOther = "coding_other" // other coding tools (Aider, Continue, Copilot, Qwen Code, ...)
	ClientRoleplay    = "roleplay_ui"  // SillyTavern, RisuAI, Agnai
	ClientChatUI      = "chat_ui"      // Open WebUI, LobeChat, Cherry Studio, ChatBox, NextChat, LibreChat
	ClientWorkflow    = "workflow"     // Dify, n8n, FastGPT, LangChain, LlamaIndex
	ClientSDK         = "sdk"          // official SDKs and plain HTTP clients
	ClientAgent       = "agent"        // general agents (WorkBuddy, Claude Agent SDK): any task
	ClientRelay       = "relay"        // relays and gateways forwarding other clients' requests
	ClientBrowser     = "browser"      // a web page calling the API
)

// The full catalog of User-Agents is clientCatalog (clients.go).

// Bounds of what is read from a body. A label needs the opening words of a
// prompt, not the prompt.
const (
	// maxParseBytes: a larger body is not parsed (the endpoint and the
	// User-Agent still label it).
	maxParseBytes = 16 << 20
	// maxTextBytes: the system prompt and the latest user text are cut to this.
	maxTextBytes = 2048
	// maxTools: tool names beyond these are ignored.
	maxTools = 64
)

// Features are what the rules look at. Texts are lower case and cut to
// maxTextBytes; nothing of them is ever stored.
type Features struct {
	Endpoint string
	// Client is the client kind the rules may use: a verified catalog entry,
	// or a coding agent recognised by its system prompt. "" when none.
	Client string
	// ClientName is the catalog's translation of the User-Agent (verified or
	// not), "" when the catalog does not know it.
	ClientName string
	// Sample: the User-Agent does not tell for sure which application sent
	// the request (an unverified or unknown entry, or a plain HTTP library),
	// so the request is offered for sampling (Tagger escalation).
	Sample bool
	// System is the opening of the system prompt (or instructions).
	System string
	// User is the opening of the latest message the user typed: tool results
	// and <system-reminder> blocks are skipped, so in an agent loop it is the
	// instruction the loop works on.
	User string
	// Tools are the lower-case tool names (and built-in tool types).
	Tools []string
	// JSONOutput: structured output was asked for (a JSON schema or JSON mode).
	JSONOutput bool
	// ImageOutput: a chat-style request asked for image output.
	ImageOutput bool
	// MaxTokens is the output cap the request set, 0 when none.
	MaxTokens int64
	// SessionKey identifies the conversation when the client sends one
	// (metadata.user_id, prompt_cache_key, a session header); stage 2 uses it
	// to classify a conversation once. Empty when none.
	SessionKey string
}

// Extract reads the features of a request: its URL path, headers and (already
// read, decoded) body. It never fails: what cannot be read is left empty.
func Extract(path string, header http.Header, body []byte) Features {
	f := Features{Endpoint: endpointOf(path)}
	ua := ""
	if header != nil {
		ua = header.Get("User-Agent")
	}
	if len(body) > 0 && len(body) <= maxParseBytes {
		readBody(&f, body)
	}
	info, known := LookupClient(ua)
	f.ClientName = info.Name
	f.Sample = !known || !info.Verified
	f.Client = clientOf(info, f.System)
	if f.SessionKey == "" && header != nil {
		for _, h := range []string{"Session_id", "X-Session-Id", "X-Claude-Code-Session-Id", "Conversation_id"} {
			if v := strings.TrimSpace(header.Get(h)); v != "" {
				f.SessionKey = cut(v, 256)
				break
			}
		}
	}
	return f
}

// ClientOf is the client kind the rules use for a request with the given
// User-Agent translation and system prompt.
func ClientOf(info ClientInfo, system string) string { return clientOf(info, system) }

func endpointOf(path string) string {
	p := strings.ToLower(path)
	switch {
	case strings.Contains(p, "/embeddings"), strings.Contains(p, ":embedcontent"), strings.Contains(p, ":batchembedcontents"):
		return EndpointEmbedding
	case strings.Contains(p, "/rerank"):
		return EndpointRerank
	case strings.Contains(p, "/images/"), strings.HasSuffix(p, ":predict"), strings.Contains(p, ":predictlongrunning"):
		if strings.Contains(p, "veo") {
			return EndpointVideo
		}
		return EndpointImage
	case strings.Contains(p, "/videos"):
		return EndpointVideo
	case strings.Contains(p, "/tts"), strings.Contains(p, "/stt"), strings.Contains(p, "/audio/"), strings.Contains(p, "/custom-voices"),
		strings.Contains(p, "/live"), strings.Contains(p, "/realtime"):
		return EndpointAudio
	case strings.Contains(p, "/web_search"), strings.Contains(p, "/x_search"), strings.Contains(p, "/alpha/search"):
		return EndpointSearch
	case strings.Contains(p, "/chat/completions"):
		return EndpointChat
	case strings.Contains(p, "/messages"):
		return EndpointMessages
	case strings.Contains(p, "/responses"):
		return EndpointResponses
	case strings.Contains(p, "generatecontent"):
		return EndpointGemini
	}
	return EndpointOther
}

// readBody fills the body features. It walks the top-level keys once and reads
// the shapes of the three protocol families; a field absent in one is simply
// not found.
func readBody(f *Features, body []byte) {
	root := gjson.ParseBytes(body)
	if !root.IsObject() {
		return
	}
	var system, user, session string
	seen := map[string]bool{}
	addTool := func(n string) {
		n = strings.ToLower(strings.TrimSpace(n))
		if n != "" && !seen[n] && len(f.Tools) < maxTools {
			seen[n] = true
			f.Tools = append(f.Tools, cut(n, 128))
		}
	}
	// Chat Completions / Messages messages[], Responses input[] and Gemini
	// contents[]: the system / developer entries add to the system prompt;
	// the latest user entry with typed text is the user's.
	readTurns := func(list gjson.Result, content string) {
		list.ForEach(func(_, m gjson.Result) bool {
			switch r := m.Get("role").Str; {
			case r == "system" || r == "developer":
				if len(system) < maxTextBytes {
					system = joinText(system, textOf(m.Get(content)))
				}
			case r == "user" || (r == "" && content == "parts"):
				if t := userText(m.Get(content)); t != "" {
					user = t
				}
			}
			return true
		})
	}
	root.ForEach(func(k, v gjson.Result) bool {
		switch k.Str {
		case "system": // Anthropic: a string or text blocks
			system = joinText(textOf(v), system)
		case "instructions": // Responses
			if v.Type == gjson.String {
				system = joinText(v.Str, system)
			}
		case "systemInstruction", "system_instruction": // Gemini
			system = joinText(textOf(v.Get("parts")), system)
		case "messages":
			readTurns(v, "content")
		case "input":
			if v.Type == gjson.String {
				user = v.Str
			} else if v.IsArray() {
				readTurns(v, "content")
			}
		case "contents":
			readTurns(v, "parts")
		case "tools":
			// Anthropic and Responses name a tool at name, Chat Completions at
			// function.name, Gemini at functionDeclarations[].name; built-in
			// tools have only a type.
			v.ForEach(func(_, t gjson.Result) bool {
				if n := t.Get("name"); n.Type == gjson.String {
					addTool(n.Str)
				} else if n := t.Get("function.name"); n.Type == gjson.String {
					addTool(n.Str)
				} else if ty := t.Get("type"); ty.Type == gjson.String && ty.Str != "function" && ty.Str != "custom" {
					addTool(ty.Str)
				}
				t.Get("functionDeclarations").ForEach(func(_, d gjson.Result) bool {
					addTool(d.Get("name").Str)
					return true
				})
				if t.Get("googleSearch").Exists() || t.Get("google_search").Exists() || t.Get("googleSearchRetrieval").Exists() {
					addTool("google_search")
				}
				return len(f.Tools) < maxTools
			})
		case "response_format", "output_format":
			f.JSONOutput = f.JSONOutput || isJSONFormat(v.Get("type").Str)
		case "text": // Responses: text.format
			f.JSONOutput = f.JSONOutput || isJSONFormat(v.Get("format.type").Str)
		case "output_config":
			f.JSONOutput = f.JSONOutput || isJSONFormat(v.Get("format.type").Str)
		case "generationConfig", "generation_config":
			if strings.EqualFold(v.Get("responseMimeType").Str, "application/json") {
				f.JSONOutput = true
			}
			f.ImageOutput = f.ImageOutput || hasImage(v.Get("responseModalities"))
			if n := v.Get("maxOutputTokens"); n.Type == gjson.Number && f.MaxTokens == 0 {
				f.MaxTokens = n.Int()
			}
		case "modalities":
			f.ImageOutput = f.ImageOutput || hasImage(v)
		case "max_tokens", "max_completion_tokens", "max_output_tokens":
			if v.Type == gjson.Number && v.Int() > 0 && f.MaxTokens == 0 {
				f.MaxTokens = v.Int()
			}
		case "metadata":
			if s := v.Get("user_id"); s.Type == gjson.String && session == "" {
				session = s.Str
			}
		case "prompt_cache_key", "conversation", "previous_response_id":
			if v.Type == gjson.String && session == "" {
				session = v.Str
			}
		}
		return true
	})
	f.System = strings.ToLower(cut(system, maxTextBytes))
	f.User = strings.ToLower(cut(user, maxTextBytes))
	if s := strings.TrimSpace(session); s != "" {
		f.SessionKey = cut(s, 256)
	}
}

func isJSONFormat(t string) bool { return t == "json_schema" || t == "json_object" }

func hasImage(list gjson.Result) bool {
	found := false
	list.ForEach(func(_, m gjson.Result) bool {
		found = strings.EqualFold(m.Str, "image")
		return !found
	})
	return found
}

// textOf is the text of a content value: a string, or the text of its parts
// (text, input_text, output_text, Gemini parts), joined.
func textOf(r gjson.Result) string {
	if r.Type == gjson.String {
		return r.Str
	}
	var out string
	r.ForEach(func(_, p gjson.Result) bool {
		if p.Type == gjson.String {
			out = joinText(out, p.Str)
		} else {
			switch p.Get("type").Str {
			case "", "text", "input_text", "output_text":
				if t := p.Get("text"); t.Type == gjson.String {
					out = joinText(out, t.Str)
				}
			}
		}
		return len(out) < maxTextBytes
	})
	return out
}

// userText is the text a user typed in a content value: textOf without the
// <system-reminder> blocks agents add; tool results have no text part.
func userText(r gjson.Result) string {
	return strings.TrimSpace(stripReminders(textOf(r)))
}

const (
	reminderOpen  = "<system-reminder>"
	reminderClose = "</system-reminder>"
)

func stripReminders(s string) string {
	for {
		i := strings.Index(s, reminderOpen)
		if i < 0 {
			return s
		}
		j := strings.Index(s[i:], reminderClose)
		if j < 0 {
			return s[:i]
		}
		s = s[:i] + s[i+j+len(reminderClose):]
	}
}

func joinText(a, b string) string {
	b = strings.TrimSpace(b)
	switch {
	case b == "":
		return a
	case a == "":
		return b
	}
	return a + "\n" + b
}

// cut returns at most n bytes of s, on a rune boundary.
func cut(s string, n int) string {
	if len(s) <= n {
		return s
	}
	s = s[:n]
	for len(s) > 0 && !utf8.ValidString(s) {
		s = s[:len(s)-1]
	}
	return s
}

// clientOf is the client kind the rules use: a verified catalog entry naming a
// particular client, else a coding agent recognised by the opening of its
// system prompt (agents behind a library User-Agent or a relay), else the
// verified kind (agent, relay...) or nothing.
func clientOf(info ClientInfo, system string) string {
	kind := ""
	if info.Verified {
		kind = info.Kind
	}
	switch kind {
	case "", ClientSDK, ClientRelay, ClientBrowser, ClientAgent, ClientWorkflow:
	default:
		return kind
	}
	line := firstLine(system)
	switch {
	case strings.HasPrefix(system, "you are claude code"), strings.Contains(line, "claude code"):
		return ClientClaudeCode
	case strings.Contains(line, "codex"):
		return ClientCodex
	case containsAny(line, "you are cline", "you are roo", "you are kilo code"):
		return ClientCline
	case containsAny(line, "you are opencode", "you are an interactive cli tool"):
		return ClientOpenCode
	}
	return kind
}

func firstLine(s string) string {
	if i := strings.IndexByte(s, '\n'); i >= 0 {
		return s[:i]
	}
	return s
}

func containsAny(s string, subs ...string) bool {
	for _, x := range subs {
		if strings.Contains(s, x) {
			return true
		}
	}
	return false
}
