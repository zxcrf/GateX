package autorouter

import (
	"crypto/sha256"
	"encoding/hex"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/tidwall/gjson"
)

// Endpoint is the gateway protocol family of a request.
type Endpoint string

const (
	EndpointChat      Endpoint = "chat"
	EndpointMessages  Endpoint = "messages"
	EndpointResponses Endpoint = "responses"
	EndpointOther     Endpoint = "other"
)

const (
	// maxSignalBodyBytes: bodies above this are not parsed at all.
	maxSignalBodyBytes = 16 << 20
	// promptHeadBytes and promptTailBytes are the PromptText window.
	promptHeadBytes = 4096
	promptTailBytes = 12288
	// promptTruncationMarker joins the head and tail when truncated.
	promptTruncationMarker = "\n...\n"
)

// Signals are extracted from one gateway request.
type Signals struct {
	Endpoint      Endpoint
	HasTools      bool
	ToolCount     int
	IsToolTurn    bool
	HasToolError  bool
	MessageCount  int
	UserChars     int
	TotalChars    int
	CodeBlocks    int
	HasDiff       bool
	HasStacktrace bool
	PromptText    string // head 4KB + tail 12KB window, system-reminder stripped, non-text/base64 blocks skipped
	SessionHint   string // explicit session header value or metadata.user_id containing "_session_"
	FirstUserText string
	SystemText    string
}

// SupportedEndpoint reports whether routePath is one of the exact gateway
// routes the auto router understands. Matching is exact: no prefixes, no
// substrings.
func SupportedEndpoint(routePath string) bool {
	switch routePath {
	case "/v1/chat/completions",
		"/chat/completions",
		"/v1/messages",
		"/v1/responses",
		"/responses",
		"/backend-api/codex/responses":
		return true
	default:
		return false
	}
}

// endpointKind classifies a route path by protocol family.
func endpointKind(routePath string) Endpoint {
	switch {
	case strings.Contains(routePath, "/messages"):
		return EndpointMessages
	case strings.Contains(routePath, "/chat/completions"):
		return EndpointChat
	case strings.Contains(routePath, "/responses"):
		return EndpointResponses
	default:
		return EndpointOther
	}
}

// ExtractSignals extracts routing signals from one gateway request.
//
// Guard rails: a nil header or body is safe; bodies above 16MB are not parsed
// (zero-value Signals); malformed JSON returns zero-value Signals without
// panicking.
func ExtractSignals(routePath string, header http.Header, body []byte) Signals {
	if len(body) == 0 || len(body) > maxSignalBodyBytes {
		return Signals{}
	}
	if !gjson.ValidBytes(body) {
		return Signals{}
	}
	root := gjson.ParseBytes(body)
	if !root.IsObject() {
		return Signals{}
	}

	sig := Signals{Endpoint: endpointKind(routePath)}
	sig.SessionHint = extractSessionHint(routePath, header, root)
	sig.ToolCount = countTools(root)
	sig.HasTools = sig.ToolCount > 0

	var latestUser string
	var all strings.Builder
	switch sig.Endpoint {
	case EndpointMessages:
		latestUser = extractMessages(&sig, root, &all)
	case EndpointChat:
		latestUser = extractChat(&sig, root, &all)
	case EndpointResponses:
		latestUser = extractResponses(&sig, root, &all)
	}

	sig.PromptText = buildPromptText(sig.SystemText, latestUser)
	allText := all.String()
	sig.CodeBlocks = strings.Count(allText, "```") / 2
	sig.HasDiff = detectDiff(allText)
	sig.HasStacktrace = detectStacktrace(allText)
	return sig
}

// SessionKey returns the session store key for a request:
//
//	gatex:ar:sess:[shadow:]{apiKeyID}:{sessionHash}
//
// The hash covers the profile's model name, the config generation, and
// SessionHint when present (otherwise the first user message and the system
// text). The profile and generation isolate sticky state between policies and
// invalidate it when the routing rules change. Empty input still returns a
// key; the caller may skip the store when the signals carry nothing useful.
func SessionKey(apiKeyID int64, sig Signals, shadow bool, profile, generation string) string {
	h := sha256.New()
	_, _ = h.Write([]byte(profile))
	_, _ = h.Write([]byte{0})
	_, _ = h.Write([]byte(generation))
	_, _ = h.Write([]byte{0})
	if sig.SessionHint != "" {
		_, _ = h.Write([]byte(sig.SessionHint))
	} else {
		_, _ = h.Write([]byte(sig.FirstUserText))
		_, _ = h.Write([]byte{0})
		_, _ = h.Write([]byte(sig.SystemText))
	}
	sum := h.Sum(nil)
	var b strings.Builder
	b.Grow(len("gatex:ar:sess:") + len("shadow:") + 20 + 1 + 64)
	_, _ = b.WriteString("gatex:ar:sess:")
	if shadow {
		_, _ = b.WriteString("shadow:")
	}
	_, _ = b.WriteString(strconv.FormatInt(apiKeyID, 10))
	_ = b.WriteByte(':')
	_, _ = b.WriteString(hex.EncodeToString(sum))
	return b.String()
}

// ---------------------------------------------------------------------------
// Protocol extraction
// ---------------------------------------------------------------------------

func extractMessages(sig *Signals, root gjson.Result, all *strings.Builder) string {
	system := contentText(root.Get("system"), false)
	sig.SystemText = stripSystemReminders(system)
	sig.TotalChars += utf8.RuneCountInString(sig.SystemText)
	_, _ = all.WriteString(sig.SystemText)

	messages := root.Get("messages")
	if !messages.IsArray() {
		return ""
	}
	latestUser := ""
	count := 0
	messages.ForEach(func(_, m gjson.Result) bool {
		count++
		role := m.Get("role").String()
		content := m.Get("content")
		text := contentText(content, true)
		_ = all.WriteByte('\n')
		_, _ = all.WriteString(text)
		sig.TotalChars += utf8.RuneCountInString(text)
		if role == "user" {
			userText := contentText(content, false)
			sig.UserChars += utf8.RuneCountInString(userText)
			if sig.FirstUserText == "" && userText != "" {
				sig.FirstUserText = userText
			}
			if userText != "" {
				latestUser = userText
			}
		}
		return true
	})
	sig.MessageCount = count
	sig.IsToolTurn = anthropicIsToolTurn(messages)
	sig.HasToolError = anthropicHasToolError(messages)
	return latestUser
}

func extractChat(sig *Signals, root gjson.Result, all *strings.Builder) string {
	messages := root.Get("messages")
	if !messages.IsArray() {
		return ""
	}
	latestUser := ""
	count := 0
	var system strings.Builder
	messages.ForEach(func(_, m gjson.Result) bool {
		count++
		role := m.Get("role").String()
		text := contentText(m.Get("content"), true)
		_ = all.WriteByte('\n')
		_, _ = all.WriteString(text)
		sig.TotalChars += utf8.RuneCountInString(text)
		switch role {
		case "system", "developer":
			if system.Len() > 0 {
				_ = system.WriteByte('\n')
			}
			_, _ = system.WriteString(text)
		case "user":
			sig.UserChars += utf8.RuneCountInString(text)
			if sig.FirstUserText == "" && text != "" {
				sig.FirstUserText = text
			}
			if text != "" {
				latestUser = text
			}
		}
		return true
	})
	sig.SystemText = stripSystemReminders(system.String())
	sig.MessageCount = count
	sig.IsToolTurn = chatIsToolTurn(messages)
	sig.HasToolError = chatHasToolError(messages)
	return latestUser
}

func extractResponses(sig *Signals, root gjson.Result, all *strings.Builder) string {
	instructions := root.Get("instructions").String()
	sig.SystemText = stripSystemReminders(instructions)
	sig.TotalChars += utf8.RuneCountInString(sig.SystemText)
	_, _ = all.WriteString(sig.SystemText)

	input := root.Get("input")
	latestUser := ""
	if input.Type == gjson.String {
		text := input.String()
		sig.MessageCount = 1
		sig.TotalChars += utf8.RuneCountInString(text)
		sig.UserChars += utf8.RuneCountInString(text)
		sig.FirstUserText = text
		latestUser = text
		_ = all.WriteByte('\n')
		_, _ = all.WriteString(text)
	} else if input.IsArray() {
		count := 0
		var system strings.Builder
		_, _ = system.WriteString(sig.SystemText)
		input.ForEach(func(_, item gjson.Result) bool {
			count++
			typ := item.Get("type").String()
			role := item.Get("role").String()
			var text string
			switch typ {
			case "function_call_output", "custom_tool_call_output":
				text = contentText(item.Get("output"), true)
			default:
				text = contentText(item.Get("content"), true)
			}
			_ = all.WriteByte('\n')
			_, _ = all.WriteString(text)
			sig.TotalChars += utf8.RuneCountInString(text)
			switch role {
			case "system", "developer":
				if system.Len() > 0 {
					_ = system.WriteByte('\n')
				}
				_, _ = system.WriteString(text)
			case "user":
				sig.UserChars += utf8.RuneCountInString(text)
				if sig.FirstUserText == "" && text != "" {
					sig.FirstUserText = text
				}
				if text != "" {
					latestUser = text
				}
			}
			return true
		})
		sig.SystemText = stripSystemReminders(system.String())
		sig.MessageCount = count
	}
	sig.IsToolTurn = responsesIsToolTurn(input)
	sig.HasToolError = responsesHasToolError(input)
	return latestUser
}

// ---------------------------------------------------------------------------
// Tool detection
// ---------------------------------------------------------------------------

// countTools counts tools[] entries that look like real tools: a Chat-style
// function.name, a top-level name (Anthropic / Responses), or a built-in type
// other than "function" and "custom".
func countTools(root gjson.Result) int {
	tools := root.Get("tools")
	if !tools.IsArray() {
		return 0
	}
	n := 0
	tools.ForEach(func(_, tool gjson.Result) bool {
		if !tool.IsObject() {
			return true
		}
		if tool.Get("function.name").String() != "" {
			n++
			return true
		}
		if tool.Get("name").String() != "" {
			n++
			return true
		}
		typ := tool.Get("type").String()
		if typ != "" && typ != "function" && typ != "custom" {
			n++
		}
		return true
	})
	return n
}

func anthropicIsToolTurn(messages gjson.Result) bool {
	if !messages.IsArray() {
		return false
	}
	var last gjson.Result
	messages.ForEach(func(_, m gjson.Result) bool {
		last = m
		return true
	})
	if !last.Exists() || last.Get("role").String() != "user" {
		return false
	}
	content := last.Get("content")
	if !content.IsArray() {
		return false
	}
	found := false
	content.ForEach(func(_, block gjson.Result) bool {
		if block.Get("type").String() == "tool_result" {
			found = true
			return false
		}
		return true
	})
	return found
}

func chatIsToolTurn(messages gjson.Result) bool {
	if !messages.IsArray() {
		return false
	}
	var last gjson.Result
	messages.ForEach(func(_, m gjson.Result) bool {
		last = m
		return true
	})
	return last.Exists() && last.Get("role").String() == "tool"
}

func responsesIsToolTurn(input gjson.Result) bool {
	if !input.IsArray() {
		return false
	}
	var last gjson.Result
	input.ForEach(func(_, item gjson.Result) bool {
		last = item
		return true
	})
	if !last.Exists() {
		return false
	}
	switch last.Get("type").String() {
	case "function_call_output", "custom_tool_call_output":
		return true
	}
	return false
}

// ---------------------------------------------------------------------------
// Tool error detection
// ---------------------------------------------------------------------------

// toolErrorPatterns is the small, documented list of case-insensitive
// substrings that mark a tool output as an error.
var toolErrorPatterns = []string{
	"error",
	"traceback",
	"panic:",
	"exit code",
	"exit status",
	"command not found",
	"permission denied",
	"fatal:",
	"exception",
	"no such file",
	"stack trace",
}

// nonZeroExitRe matches the leading non-zero exit-code form ("exit code: 3",
// "exited with code 3").
var nonZeroExitRe = regexp.MustCompile(`(?i)\bexit(?:ed with)? code:?\s*[1-9][0-9]*\b`)

func containsToolError(s string) bool {
	if s == "" {
		return false
	}
	lower := strings.ToLower(s)
	for _, p := range toolErrorPatterns {
		if strings.Contains(lower, p) {
			return true
		}
	}
	return nonZeroExitRe.MatchString(lower)
}

func anthropicHasToolError(messages gjson.Result) bool {
	if !messages.IsArray() {
		return false
	}
	// Only the current turn counts: the last message must be the user's
	// tool_result message, so an old error cannot keep the streak alive.
	arr := messages.Array()
	if len(arr) == 0 {
		return false
	}
	last := arr[len(arr)-1]
	if last.Get("role").String() != "user" {
		return false
	}
	content := last.Get("content")
	if !content.IsArray() {
		return false
	}
	found := false
	content.ForEach(func(_, block gjson.Result) bool {
		if block.Get("type").String() != "tool_result" {
			return true
		}
		if block.Get("is_error").Bool() {
			found = true
			return false
		}
		if containsToolError(contentText(block.Get("content"), true)) {
			found = true
			return false
		}
		return true
	})
	return found
}

func chatHasToolError(messages gjson.Result) bool {
	if !messages.IsArray() {
		return false
	}
	// Parallel tool results are consecutive trailing role:"tool" messages;
	// an earlier turn's error is not part of this turn.
	arr := messages.Array()
	found := false
	for i := len(arr) - 1; i >= 0; i-- {
		m := arr[i]
		if m.Get("role").String() != "tool" {
			break
		}
		if containsToolError(contentText(m.Get("content"), true)) {
			found = true
		}
	}
	return found
}

func responsesHasToolError(input gjson.Result) bool {
	if !input.IsArray() {
		return false
	}
	// Only the trailing run of tool outputs is this turn.
	arr := input.Array()
	found := false
	for i := len(arr) - 1; i >= 0; i-- {
		item := arr[i]
		switch item.Get("type").String() {
		case "function_call_output", "custom_tool_call_output":
			if containsToolError(contentText(item.Get("output"), true)) {
				found = true
			}
		default:
			return found
		}
	}
	return found
}

// ---------------------------------------------------------------------------
// Text extraction
// ---------------------------------------------------------------------------

// contentText extracts text from a content value: a string, or an array of
// content blocks. Non-text blocks (image/audio/file) and base64 data URLs are
// skipped. tool_result blocks are included only when includeToolResults is
// true.
func contentText(v gjson.Result, includeToolResults bool) string {
	if !v.Exists() {
		return ""
	}
	switch v.Type {
	case gjson.String:
		s := v.String()
		if isBase64DataURL(s) {
			return ""
		}
		return s
	case gjson.JSON:
		if !v.IsArray() {
			return ""
		}
		var b strings.Builder
		first := true
		write := func(s string) {
			if s == "" {
				return
			}
			if !first {
				_ = b.WriteByte('\n')
			}
			first = false
			_, _ = b.WriteString(s)
		}
		v.ForEach(func(_, part gjson.Result) bool {
			if part.Type == gjson.String {
				s := part.String()
				if !isBase64DataURL(s) {
					write(s)
				}
				return true
			}
			if !part.IsObject() {
				return true
			}
			typ := part.Get("type").String()
			if typ == "tool_result" {
				if includeToolResults {
					write(contentText(part.Get("content"), true))
				}
				return true
			}
			if skipBlockType(typ) {
				return true
			}
			txt := part.Get("text").String()
			if txt == "" || isBase64DataURL(txt) {
				return true
			}
			write(txt)
			return true
		})
		return b.String()
	default:
		return ""
	}
}

func skipBlockType(typ string) bool {
	switch typ {
	case "image", "image_url", "input_image",
		"audio", "input_audio",
		"file", "input_file", "document":
		return true
	}
	return false
}

func isBase64DataURL(s string) bool {
	return strings.HasPrefix(s, "data:") && strings.Contains(s, ";base64,")
}

var systemReminderRe = regexp.MustCompile(`(?s)<system-reminder>.*?</system-reminder>`)

func stripSystemReminders(s string) string {
	if !strings.Contains(s, "<system-reminder>") {
		return s
	}
	return systemReminderRe.ReplaceAllString(s, "")
}

// buildPromptText joins the system text and the latest user instruction,
// strips system-reminder blocks, and truncates to the head+tail window.
func buildPromptText(system, latestUser string) string {
	var b strings.Builder
	if system != "" {
		_, _ = b.WriteString(system)
	}
	if latestUser != "" {
		if b.Len() > 0 {
			_ = b.WriteByte('\n')
		}
		_, _ = b.WriteString(latestUser)
	}
	text := stripSystemReminders(b.String())
	return truncateHeadTail(text, promptHeadBytes, promptTailBytes)
}

// truncateHeadTail keeps the first head bytes and the last tail bytes, joined
// by promptTruncationMarker. Both cuts land on UTF-8 rune boundaries; invalid
// UTF-8 is cut at a non-continuation byte.
func truncateHeadTail(s string, head, tail int) string {
	if len(s) <= head+tail {
		return s
	}
	return headBytes(s, head) + promptTruncationMarker + tailBytes(s, tail)
}

func headBytes(s string, n int) string {
	if len(s) <= n {
		return s
	}
	i := n
	for i > 0 && !utf8.RuneStart(s[i]) {
		i--
	}
	return s[:i]
}

func tailBytes(s string, n int) string {
	if len(s) <= n {
		return s
	}
	i := len(s) - n
	for i < len(s) && !utf8.RuneStart(s[i]) {
		i++
	}
	return s[i:]
}

func detectDiff(s string) bool {
	if strings.Contains(s, "diff --git ") {
		return true
	}
	return strings.Contains(s, "--- ") && strings.Contains(s, "+++ ") && strings.Contains(s, "@@")
}

func detectStacktrace(s string) bool {
	lower := strings.ToLower(s)
	for _, p := range []string{
		"traceback (most recent call last)",
		"panic:",
		"stack trace",
		"\n    at ",
		"exception in thread",
	} {
		if strings.Contains(lower, p) {
			return true
		}
	}
	return false
}

// ---------------------------------------------------------------------------
// Session hint
// ---------------------------------------------------------------------------

// extractSessionHint resolves the explicit session identifier. Precedence:
// X-Session-Id, X-Claude-Code-Session-Id, Conversation_id, prompt_cache_key
// (query parameter, header, or body field), then metadata.user_id only when it
// contains "_session_". Responses previous_response_id is never used.
func extractSessionHint(routePath string, header http.Header, root gjson.Result) string {
	for _, name := range []string{"X-Session-Id", "X-Claude-Code-Session-Id", "Conversation_id"} {
		if v := strings.TrimSpace(headerValue(header, name)); v != "" {
			return v
		}
	}
	if v := queryValue(routePath, "prompt_cache_key"); v != "" {
		return v
	}
	if v := strings.TrimSpace(headerValue(header, "prompt_cache_key")); v != "" {
		return v
	}
	if v := strings.TrimSpace(root.Get("prompt_cache_key").String()); v != "" {
		return v
	}
	if v := strings.TrimSpace(root.Get("metadata.user_id").String()); v != "" && strings.Contains(v, "_session_") {
		return v
	}
	return ""
}

// headerValue reads a header case-insensitively, even from a map that was not
// built with canonical keys.
func headerValue(h http.Header, name string) string {
	if h == nil {
		return ""
	}
	if v := h.Get(name); v != "" {
		return v
	}
	for k, vs := range h {
		if strings.EqualFold(k, name) && len(vs) > 0 {
			return vs[0]
		}
	}
	return ""
}

// queryValue reads a query parameter from a route path that carries one.
func queryValue(routePath, key string) string {
	i := strings.IndexByte(routePath, '?')
	if i < 0 {
		return ""
	}
	q, err := url.ParseQuery(routePath[i+1:])
	if err != nil {
		return ""
	}
	return strings.TrimSpace(q.Get(key))
}
