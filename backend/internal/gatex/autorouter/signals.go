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
	"unsafe"

	"github.com/tidwall/gjson"

	"github.com/Wei-Shaw/sub2api/internal/gatex/tasktag"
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
	// promptHeadBytes and promptTailBytes are the prompt window: the first and
	// the last bytes of a text are what a rule reads.
	promptHeadBytes = 4096
	promptTailBytes = 12288
	// promptTruncationMarker joins the head and tail when truncated.
	promptTruncationMarker = "\n...\n"
	// windowBytes is the size of the head+tail window.
	windowBytes = promptHeadBytes + promptTailBytes
	// maxTextWanted is how many bytes of a text are enough to cut its head on a
	// rune boundary.
	maxTextWanted = promptHeadBytes + utf8.UTFMax
	// maxToolNames / maxToolNameBytes bound the tool names kept for labelling.
	maxToolNames     = 64
	maxToolNameBytes = 128
	// maxLabelTextBytes is how much system / user text the task rules read.
	maxLabelTextBytes = 2048
	// maxCodeFenceHits: the second code block is as much as a rule needs.
	maxCodeFenceHits = 4
	// scanCarryBytes is how much of a streamed text is kept to find a pattern
	// that straddles two pieces.
	scanCarryBytes = 32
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
	HasVision     bool
	HasAudio      bool
	HasReasoning  bool
	// HasStructuredOutput: the request asked for a JSON / schema shaped answer.
	HasStructuredOutput bool
	// EstimatedInputTokens is a coarse size of the prompt: TotalChars / 4.
	EstimatedInputTokens int
	// Task is the labelled task ("software:coding"), "" when nothing applies.
	Task string
	// Client is the client kind the task rules recognised ("claude_code"), "".
	Client        string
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
//
// Allocation: the body is navigated in place (it is read only for the whole
// call) and its text is scanned as it streams past, so no copy of the whole
// body is made. Every string that survives into Signals is an independent
// copy: nothing returned here keeps the caller's body alive.
func ExtractSignals(routePath string, header http.Header, body []byte) Signals {
	if len(body) == 0 || len(body) > maxSignalBodyBytes {
		return Signals{}
	}
	if !gjson.ValidBytes(body) {
		return Signals{}
	}
	root := gjson.Parse(unsafe.String(unsafe.SliceData(body), len(body)))
	if !root.IsObject() {
		return Signals{}
	}

	sig := Signals{Endpoint: endpointKind(routePath)}
	sig.SessionHint = extractSessionHint(routePath, header, root)
	toolNames, maxTokens := collectTools(&sig, root)
	sig.HasReasoning = hasReasoning(root)
	sig.HasStructuredOutput = hasStructuredOutput(root)

	sc := textScanner{}
	var firstPieces, latestPieces []string
	userTexts := 0
	switch sig.Endpoint {
	case EndpointMessages:
		firstPieces, latestPieces, userTexts = extractMessages(&sig, root, &sc)
	case EndpointChat:
		firstPieces, latestPieces, userTexts = extractChat(&sig, root, &sc)
	case EndpointResponses:
		firstPieces, latestPieces, userTexts = extractResponses(&sig, root, &sc)
	}

	sig.CodeBlocks = sc.fenceHits / 2
	sig.HasDiff = sc.detectedDiff()
	sig.HasStacktrace = sc.stacktrace

	first, latest := "", ""
	switch userTexts {
	case 0:
	case 1:
		// One user message: the first and the latest text are the same string.
		latest = windowOf(latestPieces)
		first = latest
	default:
		first = windowOf(firstPieces)
		latest = windowOf(latestPieces)
	}
	sig.FirstUserText = first
	if sig.SystemText == "" {
		// latest is already a bounded copy, so stripping cannot grow it.
		sig.PromptText = stripSystemReminders(latest)
	} else {
		sig.PromptText = buildPromptText(sig.SystemText, latest)
	}
	sig.EstimatedInputTokens = (sig.TotalChars + 3) / 4

	labelRequest(&sig, header, toolNames, maxTokens, latest)
	return sig
}

// labelRequest fills Task and Client from the task rules. It reuses the signals
// already extracted instead of calling tasktag.Extract, which would parse the
// body a second time.
func labelRequest(sig *Signals, header http.Header, toolNames []string, maxTokens int64, latestUser string) {
	info, known := tasktag.LookupClient(headerValue(header, "User-Agent"))
	f := tasktag.Features{
		Endpoint:   tasktagEndpoint(sig.Endpoint),
		ClientName: info.Name,
		Sample:     !known || !info.Verified,
		System:     strings.ToLower(cutBytes(sig.SystemText, maxLabelTextBytes)),
		User:       strings.ToLower(cutBytes(latestUser, maxLabelTextBytes)),
		Tools:      toolNames,
		JSONOutput: sig.HasStructuredOutput,
		MaxTokens:  maxTokens,
		SessionKey: sig.SessionHint,
	}
	f.Client = tasktag.ClientOf(info, f.System)
	label := tasktag.Classify(f)
	sig.Task = label.Tag()
	sig.Client = label.Client
}

func tasktagEndpoint(e Endpoint) string {
	switch e {
	case EndpointChat:
		return tasktag.EndpointChat
	case EndpointMessages:
		return tasktag.EndpointMessages
	case EndpointResponses:
		return tasktag.EndpointResponses
	default:
		return tasktag.EndpointOther
	}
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

// extractMessages reads the Anthropic Messages protocol. It returns the text of
// the first and of the last user message that carries text (as pieces) and how
// many such messages it saw.
func extractMessages(sig *Signals, root gjson.Result, sc *textScanner) (first, latest []string, userTexts int) {
	sig.SystemText = boundedSystemText(collectSystemText(root.Get("system"), &sig.TotalChars, sc, sig))

	messages := root.Get("messages")
	if !messages.IsArray() {
		return nil, nil, 0
	}
	var last gjson.Result
	count := 0
	messages.ForEach(func(_, m gjson.Result) bool {
		count++
		last = m
		sc.feed("\n")
		text := m.Get("content")
		collectText(text, true, &sig.TotalChars, sc, sig)
		if m.Get("role").Str != "user" {
			return true
		}
		// The user's own words: tool results are not the user typing.
		pieces := collectText(text, false, &sig.UserChars, nil, sig)
		if len(pieces) == 0 {
			return true
		}
		userTexts++
		if first == nil {
			first = pieces
		}
		latest = pieces
		return true
	})
	sig.MessageCount = count

	// Only the current turn counts: the last message must be the user's
	// tool_result message, and only its is_error flag marks an error.
	if last.Exists() && last.Get("role").Str == "user" {
		content := last.Get("content")
		if !content.IsArray() {
			return first, latest, userTexts
		}
		content.ForEach(func(_, block gjson.Result) bool {
			if block.Get("type").Str != "tool_result" {
				return true
			}
			sig.IsToolTurn = true
			if block.Get("is_error").Type == gjson.True {
				sig.HasToolError = true
			}
			return true
		})
	}
	return first, latest, userTexts
}

// extractChat reads the OpenAI Chat Completions protocol.
func extractChat(sig *Signals, root gjson.Result, sc *textScanner) (first, latest []string, userTexts int) {
	messages := root.Get("messages")
	if !messages.IsArray() {
		return nil, nil, 0
	}
	var systemPieces []string
	systemHasText := false
	var trailingTools []gjson.Result
	count := 0
	messages.ForEach(func(_, m gjson.Result) bool {
		count++
		sc.feed("\n")
		role := m.Get("role").Str
		if role == "tool" {
			trailingTools = append(trailingTools, m)
		} else {
			// Parallel tool results are consecutive trailing messages; an
			// earlier turn's result is not part of this turn.
			trailingTools = trailingTools[:0]
		}
		var pieces []string
		ts := newTextStream(func(p string) {
			sig.TotalChars += utf8.RuneCountInString(p)
			sc.feed(p)
			pieces = append(pieces, p)
		})
		walkContentText(m.Get("content"), true, ts, sig)
		switch role {
		case "system", "developer":
			if systemHasText {
				systemPieces = append(systemPieces, "\n")
			}
			systemPieces = append(systemPieces, pieces...)
			if len(pieces) > 0 {
				systemHasText = true
			}
		case "user":
			if len(pieces) == 0 {
				return true
			}
			for _, p := range pieces {
				sig.UserChars += utf8.RuneCountInString(p)
			}
			userTexts++
			if first == nil {
				first = pieces
			}
			latest = pieces
		}
		return true
	})
	sig.SystemText = boundedSystemText(systemPieces)
	sig.MessageCount = count
	sig.IsToolTurn = len(trailingTools) > 0
	sig.HasToolError = toolOutputsHaveError(trailingTools, "content")
	return first, latest, userTexts
}

// extractResponses reads the OpenAI Responses protocol.
func extractResponses(sig *Signals, root gjson.Result, sc *textScanner) (first, latest []string, userTexts int) {
	// The system prompt is instructions plus any system / developer item.
	var systemPieces []string
	systemHasText := false
	defer func() { sig.SystemText = boundedSystemText(systemPieces) }()
	if instructions := root.Get("instructions"); instructions.Exists() {
		pieces := collectSystemText(instructions, &sig.TotalChars, sc, sig)
		if len(pieces) > 0 {
			systemPieces = append(systemPieces, pieces...)
			systemHasText = true
		}
	}

	input := root.Get("input")
	if input.Type == gjson.String {
		sig.MessageCount = 1
		text := input.Str
		sig.TotalChars += utf8.RuneCountInString(text)
		sig.UserChars += utf8.RuneCountInString(text)
		sc.feed("\n")
		sc.feed(text)
		if text == "" {
			return nil, nil, 0
		}
		return []string{text}, []string{text}, 1
	}
	if !input.IsArray() {
		return nil, nil, 0
	}

	var trailingTools []gjson.Result
	count := 0
	input.ForEach(func(_, item gjson.Result) bool {
		count++
		sc.feed("\n")
		typ := item.Get("type").Str
		if isToolOutputType(typ) {
			// Only the trailing run of tool outputs is this turn.
			trailingTools = append(trailingTools, item)
			collectText(item.Get("output"), true, &sig.TotalChars, sc, sig)
			return true
		}
		trailingTools = trailingTools[:0]
		role := item.Get("role").Str
		if role == "system" || role == "developer" {
			var pieces []string
			ts := newTextStream(func(p string) {
				sig.TotalChars += utf8.RuneCountInString(p)
				sc.feed(p)
				pieces = append(pieces, p)
			})
			walkContentText(item.Get("content"), true, ts, sig)
			if systemHasText {
				systemPieces = append(systemPieces, "\n")
			}
			systemPieces = append(systemPieces, pieces...)
			if len(pieces) > 0 {
				systemHasText = true
			}
			return true
		}
		var pieces []string
		ts := newTextStream(func(p string) {
			sig.TotalChars += utf8.RuneCountInString(p)
			sc.feed(p)
			pieces = append(pieces, p)
		})
		walkContentText(item.Get("content"), true, ts, sig)
		if role != "user" || len(pieces) == 0 {
			return true
		}
		for _, p := range pieces {
			sig.UserChars += utf8.RuneCountInString(p)
		}
		userTexts++
		if first == nil {
			first = pieces
		}
		latest = pieces
		return true
	})
	sig.MessageCount = count
	sig.IsToolTurn = len(trailingTools) > 0
	sig.HasToolError = toolOutputsHaveError(trailingTools, "output")
	return first, latest, userTexts
}

func isToolOutputType(typ string) bool {
	switch typ {
	case "function_call_output", "custom_tool_call_output":
		return true
	}
	return false
}

// ---------------------------------------------------------------------------
// Tool detection
// ---------------------------------------------------------------------------

// collectTools counts the tools of a request, keeps their names for the task
// rules, and reads the output cap. A tool is a Chat-style function.name, a
// top-level name (Anthropic / Responses), or a built-in type other than
// "function" and "custom".
func collectTools(sig *Signals, root gjson.Result) (names []string, maxTokens int64) {
	if tools := root.Get("tools"); tools.IsArray() {
		seen := make(map[string]bool)
		tools.ForEach(func(_, tool gjson.Result) bool {
			if !tool.IsObject() {
				return true
			}
			name := tool.Get("function.name").String()
			if name == "" {
				name = tool.Get("name").String()
			}
			if name == "" {
				if typ := tool.Get("type").String(); typ != "" && typ != "function" && typ != "custom" {
					name = typ
				}
			}
			if name == "" {
				return true
			}
			sig.ToolCount++
			name = cutBytes(strings.ToLower(strings.TrimSpace(name)), maxToolNameBytes)
			if name != "" && !seen[name] && len(names) < maxToolNames {
				seen[name] = true
				names = append(names, name)
			}
			return true
		})
	}
	sig.HasTools = sig.ToolCount > 0
	for _, key := range []string{"max_tokens", "max_completion_tokens", "max_output_tokens"} {
		if v := root.Get(key); v.Type == gjson.Number && v.Int() > 0 {
			maxTokens = v.Int()
			break
		}
	}
	return names, maxTokens
}

// ---------------------------------------------------------------------------
// Output shape
// ---------------------------------------------------------------------------

func present(v gjson.Result) bool { return v.Type != gjson.Null && v.Raw != "" }

// hasReasoning reports whether the request asked the model to reason.
func hasReasoning(root gjson.Result) bool {
	if root.Get("reasoning_effort").String() != "" {
		return true
	}
	if present(root.Get("reasoning")) || present(root.Get("thinking")) {
		return true
	}
	found := false
	include := root.Get("include")
	if !include.IsArray() {
		return false
	}
	include.ForEach(func(_, v gjson.Result) bool {
		if v.Type != gjson.String {
			return true
		}
		if v.Str == "reasoning" || strings.HasPrefix(v.Str, "reasoning.") {
			found = true
			return false
		}
		return true
	})
	return found
}

// hasStructuredOutput reports whether the request asked for a JSON / schema
// shaped answer.
func hasStructuredOutput(root gjson.Result) bool {
	for _, path := range []string{"response_format", "text.format", "output_format", "output_config.format"} {
		if present(root.Get(path)) {
			return true
		}
	}
	return strings.EqualFold(root.Get("generationConfig.responseMimeType").Str, "application/json") ||
		strings.EqualFold(root.Get("generation_config.responseMimeType").Str, "application/json")
}

// ---------------------------------------------------------------------------
// Tool error detection
// ---------------------------------------------------------------------------

// nonZeroExitRe matches a non-zero exit code: "exit code: 3", "exited with code
// 3", "exit status 1".
var nonZeroExitRe = regexp.MustCompile(`(?i)\bexit(?:ed with)?\s+(?:code|status):?\s*[1-9][0-9]*\b`)

// toolErrorMarkers are the unambiguous exception markers of a tool output. A
// bare "error" is deliberately not one: `if err != nil` in Go source is not a
// failure, and a successful run may print the word.
var toolErrorMarkers = []string{
	"traceback",
	"panic:",
	"fatal:",
	"command not found",
	"permission denied",
	"no such file",
	"exception in thread",
	"stack trace",
}

// toolOutputsHaveError inspects the trailing tool outputs of a turn. field is
// the key holding the output text ("content", "output").
func toolOutputsHaveError(items []gjson.Result, field string) bool {
	for _, item := range items {
		if toolOutputResultIsError(item.Get(field)) {
			return true
		}
	}
	return false
}

// toolOutputResultIsError judges one tool output value: a JSON object is read
// as it is, a string is read as JSON when it looks like one, and anything else
// is joined to text first.
func toolOutputResultIsError(v gjson.Result) bool {
	if v.IsObject() {
		return jsonObjectIsError(v)
	}
	if v.Type == gjson.String {
		return toolOutputIsError(v.Str)
	}
	return toolOutputIsError(contentText(v, true))
}

// toolOutputIsError reports whether one tool output is a failure.
//
// A JSON object output is judged by its flags only: is_error == true, or a
// non-empty error value. Any other output is judged by the unambiguous failure
// markers of its text.
func toolOutputIsError(out string) bool {
	t := strings.TrimSpace(out)
	if t == "" {
		return false
	}
	if t[0] == '{' && gjson.Valid(t) {
		if obj := gjson.Parse(t); obj.IsObject() {
			return jsonObjectIsError(obj)
		}
	}
	// A doubly encoded object ("{\"error\": ...}").
	if t[0] == '"' && gjson.Valid(t) {
		if inner := strings.TrimSpace(gjson.Parse(t).Str); len(inner) > 0 && inner[0] == '{' && gjson.Valid(inner) {
			if obj := gjson.Parse(inner); obj.IsObject() {
				return jsonObjectIsError(obj)
			}
		}
	}
	return textToolError(t)
}

// jsonObjectIsError judges one decoded tool output object.
func jsonObjectIsError(obj gjson.Result) bool {
	if obj.Get("is_error").Type == gjson.True {
		return true
	}
	errValue := obj.Get("error")
	if !present(errValue) {
		return false
	}
	switch errValue.Type {
	case gjson.False, gjson.Null:
		return false
	case gjson.String:
		return errValue.Str != ""
	case gjson.JSON:
		if errValue.IsArray() {
			return len(errValue.Array()) > 0
		}
		return len(errValue.Map()) > 0
	}
	return true
}

// textToolError reports whether a plain text tool output carries a non-zero
// exit code or an unambiguous exception marker.
func textToolError(t string) bool {
	if nonZeroExitRe.MatchString(t) {
		return true
	}
	for _, marker := range toolErrorMarkers {
		if containsFoldASCII(t, marker) {
			return true
		}
	}
	return false
}

// ---------------------------------------------------------------------------
// Text extraction
// ---------------------------------------------------------------------------

// textStream collects the text pieces of a content value: non-empty pieces in
// order, with a "\n" piece between them, exactly as joining them would read.
type textStream struct {
	emit  func(string)
	empty bool
}

func newTextStream(emit func(string)) *textStream { return &textStream{emit: emit, empty: true} }

func (s *textStream) put(p string) {
	if p == "" {
		return
	}
	if !s.empty {
		s.emit("\n")
	}
	s.empty = false
	s.emit(p)
}

// collectText streams the text of a content value: its rune count is added to
// chars, its pieces are fed to the scanner when sc is not nil, and they are
// returned (each one a piece of the body, no copy).
func collectText(v gjson.Result, includeToolResults bool, chars *int, sc *textScanner, sig *Signals) []string {
	var pieces []string
	ts := newTextStream(func(p string) {
		*chars += utf8.RuneCountInString(p)
		if sc != nil {
			sc.feed(p)
		}
		pieces = append(pieces, p)
	})
	walkContentText(v, includeToolResults, ts, sig)
	return pieces
}

// collectSystemText streams a system prompt. A small prompt is stripped of
// system-reminder blocks before it is counted and scanned, as the rules always
// did; a large one is counted as it streams and only its window is stripped.
func collectSystemText(v gjson.Result, chars *int, sc *textScanner, sig *Signals) []string {
	var pieces []string
	walkContentText(v, false, newTextStream(func(p string) {
		pieces = append(pieces, p)
	}), sig)
	total := 0
	for _, p := range pieces {
		total += len(p)
	}
	if total <= windowBytes {
		stripped := stripSystemReminders(joinPieces(pieces))
		*chars += utf8.RuneCountInString(stripped)
		if sc != nil {
			sc.feed(stripped)
		}
		if stripped == "" {
			return nil
		}
		return []string{stripped}
	}
	for _, p := range pieces {
		*chars += utf8.RuneCountInString(p)
		if sc != nil {
			sc.feed(p)
		}
	}
	return pieces
}

// joinPieces concatenates pieces into one string.
func joinPieces(pieces []string) string {
	switch len(pieces) {
	case 0:
		return ""
	case 1:
		return pieces[0]
	}
	total := 0
	for _, p := range pieces {
		total += len(p)
	}
	var b strings.Builder
	b.Grow(total)
	for _, p := range pieces {
		_, _ = b.WriteString(p)
	}
	return b.String()
}

// walkContentText streams text from a content value: a string, or an array of
// content blocks. Non-text blocks (image/audio/file) and base64 data URLs are
// skipped and mark the modality; tool_result blocks are included only when
// includeToolResults is true.
func walkContentText(v gjson.Result, includeToolResults bool, ts *textStream, sig *Signals) {
	switch v.Type {
	case gjson.String:
		if !isBase64DataURL(v.Str) {
			ts.put(v.Str)
		}
	case gjson.JSON:
		if !v.IsArray() {
			return
		}
		v.ForEach(func(_, part gjson.Result) bool {
			if part.Type == gjson.String {
				if !isBase64DataURL(part.Str) {
					ts.put(part.Str)
				}
				return true
			}
			if !part.IsObject() {
				return true
			}
			typ := part.Get("type").Str
			switch typ {
			case "image", "image_url", "input_image":
				if sig != nil {
					sig.HasVision = true
				}
				return true
			case "audio", "input_audio":
				if sig != nil {
					sig.HasAudio = true
				}
				return true
			case "tool_result":
				if includeToolResults {
					walkContentText(part.Get("content"), true, ts, sig)
				}
				return true
			}
			if skipBlockType(typ) {
				return true
			}
			txt := part.Get("text").Str
			if txt == "" || isBase64DataURL(txt) {
				return true
			}
			ts.put(txt)
			return true
		})
	}
}

// contentText extracts text from a content value as one joined string. It
// allocates, so it is used for tool outputs only; the prompt text is streamed.
func contentText(v gjson.Result, includeToolResults bool) string {
	var b strings.Builder
	walkContentText(v, includeToolResults, newTextStream(func(p string) {
		_, _ = b.WriteString(p)
	}), nil)
	return b.String()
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

// boundedText returns an independent copy of the head+tail window of s.
func boundedText(s string) string {
	if s == "" {
		return ""
	}
	if len(s) <= windowBytes {
		return strings.Clone(s)
	}
	var b strings.Builder
	b.Grow(windowBytes + len(promptTruncationMarker))
	_, _ = b.WriteString(headBytes(s, promptHeadBytes))
	_, _ = b.WriteString(promptTruncationMarker)
	_, _ = b.WriteString(tailBytes(s, promptTailBytes))
	return b.String()
}

// windowOf returns the head+tail window of the concatenation of pieces, as an
// independent copy. A text longer than the window is never materialized.
func windowOf(pieces []string) string {
	switch len(pieces) {
	case 0:
		return ""
	case 1:
		return boundedText(pieces[0])
	}
	total := 0
	for _, p := range pieces {
		total += len(p)
	}
	if total == 0 {
		return ""
	}
	if total <= windowBytes {
		var b strings.Builder
		b.Grow(total)
		for _, p := range pieces {
			_, _ = b.WriteString(p)
		}
		return b.String()
	}
	head := headBytes(takeHead(pieces, maxTextWanted), promptHeadBytes)
	tail := tailStart(takeTail(pieces, promptTailBytes))
	var b strings.Builder
	b.Grow(len(head) + len(promptTruncationMarker) + len(tail))
	_, _ = b.WriteString(head)
	_, _ = b.WriteString(promptTruncationMarker)
	_, _ = b.WriteString(tail)
	return b.String()
}

// boundedSystemText is the system prompt window: reminder blocks are dropped
// before the window is taken.
func boundedSystemText(pieces []string) string {
	if len(pieces) == 0 {
		return ""
	}
	for i, p := range pieces {
		pieces[i] = stripSystemReminders(p)
	}
	return stripSystemReminders(windowOf(pieces))
}

// takeHead returns the first n bytes of the concatenation.
func takeHead(pieces []string, n int) string {
	var b strings.Builder
	b.Grow(n)
	for _, p := range pieces {
		if b.Len() >= n {
			break
		}
		room := n - b.Len()
		if len(p) > room {
			p = p[:room]
		}
		_, _ = b.WriteString(p)
	}
	return b.String()
}

// takeTail returns the last n bytes of the concatenation.
func takeTail(pieces []string, n int) string {
	total := 0
	for _, p := range pieces {
		total += len(p)
	}
	skip := total - n
	if skip < 0 {
		skip = 0
	}
	var b strings.Builder
	b.Grow(n)
	for _, p := range pieces {
		if skip >= len(p) {
			skip -= len(p)
			continue
		}
		if skip > 0 {
			p = p[skip:]
			skip = 0
		}
		_, _ = b.WriteString(p)
	}
	return b.String()
}

// tailStart drops the leading continuation bytes of a tail cut.
func tailStart(s string) string {
	i := 0
	for i < len(s) && !utf8.RuneStart(s[i]) {
		i++
	}
	return s[i:]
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

// cutBytes returns at most n bytes of s, on a rune boundary.
func cutBytes(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return headBytes(s, n)
}

// containsFoldASCII reports whether s contains sub, comparing ASCII letters
// case-insensitively. It never allocates.
func containsFoldASCII(s, sub string) bool {
	n := len(sub)
	if n == 0 {
		return true
	}
	if n > len(s) {
		return false
	}
	first := lowerASCII(sub[0])
	for i := 0; i+n <= len(s); i++ {
		if lowerASCII(s[i]) != first {
			continue
		}
		j := 1
		for ; j < n; j++ {
			if lowerASCII(s[i+j]) != lowerASCII(sub[j]) {
				break
			}
		}
		if j == n {
			return true
		}
	}
	return false
}

func lowerASCII(c byte) byte {
	if c >= 'A' && c <= 'Z' {
		return c + 'a' - 'A'
	}
	return c
}

// ---------------------------------------------------------------------------
// Pattern scanner
// ---------------------------------------------------------------------------

// stacktracePatterns are the lower-case markers of a stack trace; they match
// case-insensitively and never allocate.
var stacktracePatterns = []string{
	"traceback (most recent call last)",
	"panic:",
	"stack trace",
	"\n    at ",
	"exception in thread",
}

// textScanner scans a text as it streams past, piece by piece. It counts code
// fences only up to the second code block and stops once every answer is known.
type textScanner struct {
	fenceHits  int
	diffGit    bool
	diffMinus  bool
	diffPlus   bool
	diffHunk   bool
	stacktrace bool
	carry      string // the tail of the text already scanned
	buf        [scanCarryBytes * 2]byte
}

func (s *textScanner) detectedDiff() bool {
	return s.diffGit || (s.diffMinus && s.diffPlus && s.diffHunk)
}

func (s *textScanner) settled() bool {
	return s.fenceHits >= maxCodeFenceHits && s.detectedDiff() && s.stacktrace
}

// feed scans the next piece of the stream. A pattern that straddles two pieces
// is found in the small window made of the carry and the head of the piece.
func (s *textScanner) feed(t string) {
	if t == "" || s.settled() {
		return
	}
	if s.carry != "" {
		n := len(s.carry)
		if n > len(t) {
			n = len(t)
		}
		copy(s.buf[:], s.carry)
		copy(s.buf[len(s.carry):], t[:n])
		w := unsafe.String(unsafe.SliceData(s.buf[:]), len(s.carry)+n)
		s.scan(w, len(s.carry), true)
	}
	s.scan(t, 0, false)
	s.remember(t)
}

func (s *textScanner) remember(t string) {
	if len(t) >= scanCarryBytes {
		s.carry = t[len(t)-scanCarryBytes:]
		return
	}
	joint := s.carry + t
	if len(joint) > scanCarryBytes {
		joint = joint[len(joint)-scanCarryBytes:]
	}
	s.carry = joint
}

// scan looks for every pattern in w. In a boundary window only a fence that
// starts before newFrom is new; the rest of the window repeats the piece.
func (s *textScanner) scan(w string, newFrom int, boundary bool) {
	if w == "" {
		return
	}
	if s.fenceHits < maxCodeFenceHits {
		for i := 0; i+3 <= len(w) && s.fenceHits < maxCodeFenceHits; {
			j := strings.Index(w[i:], "```")
			if j < 0 {
				break
			}
			start := i + j
			if !boundary || (start < newFrom && start+3 > newFrom) {
				s.fenceHits++
			}
			i = start + 3
		}
	}
	if !s.detectedDiff() {
		if !s.diffGit && strings.Contains(w, "diff --git ") {
			s.diffGit = true
		}
		if !s.diffMinus && strings.Contains(w, "--- ") {
			s.diffMinus = true
		}
		if !s.diffPlus && strings.Contains(w, "+++ ") {
			s.diffPlus = true
		}
		if !s.diffHunk && strings.Contains(w, "@@") {
			s.diffHunk = true
		}
	}
	if !s.stacktrace {
		for _, p := range stacktracePatterns {
			if containsFoldASCII(w, p) {
				s.stacktrace = true
				break
			}
		}
	}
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
			return strings.Clone(v)
		}
	}
	if v := queryValue(routePath, "prompt_cache_key"); v != "" {
		return strings.Clone(v)
	}
	if v := strings.TrimSpace(headerValue(header, "prompt_cache_key")); v != "" {
		return strings.Clone(v)
	}
	if v := strings.TrimSpace(root.Get("prompt_cache_key").String()); v != "" {
		return strings.Clone(v)
	}
	if v := strings.TrimSpace(root.Get("metadata.user_id").String()); v != "" && strings.Contains(v, "_session_") {
		return strings.Clone(v)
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
