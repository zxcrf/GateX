package guard

import (
	"log/slog"
	"sort"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/tidwall/gjson"
	"github.com/tidwall/sjson"
)

// Protocol names the request body shape the guard knows how to read. The value
// is stored on the audit event, so it is a stable identifier rather than a
// human label.
const (
	ProtocolOpenAIChat      = "openai_chat"
	ProtocolOpenAIResponses = "openai_responses"
	ProtocolAnthropic       = "anthropic"
	ProtocolGemini          = "gemini"
	ProtocolOpenAIMedia     = "openai_media"
)

const (
	// maxExtractedBytes caps the text one request contributes to the engine.
	//
	// A byte budget, not a field count: a count is trivially bypassed by
	// padding the body with 256 short messages and putting the secret in the
	// 257th, which would then be neither graded nor masked. The budget bounds
	// the work instead.
	//
	// GATEX-HOOK: field cache — raised from 256 KiB to 1 MiB. The field cache
	// makes a repeated field nearly free, so the budget no longer has to be
	// sized for the worst case of grading every byte; it only has to bound the
	// unpacking work. The per-field scan budget below is what bounds grading.
	maxExtractedBytes = 1 << 20
	// MaxScanBytes is the per-request scan budget. A field longer than this is
	// still extracted and still reported, but the caller grades only its first
	// MaxScanBytes bytes and marks the field Truncated.
	//
	// GATEX-HOOK: field cache
	MaxScanBytes = 256 << 10
	// systemPromptCap bounds one system prompt's share of the scan budget. The
	// system prompt is extracted first so a long chat keeps it, but without a
	// cap a single oversized prompt would eat the whole request budget and
	// starve the turn the user just sent. The cap leaves a quarter of the
	// budget for that turn, and is high enough that an ordinary prompt is never
	// cut: cutting eagerly would turn a legitimate request into a 403.
	systemPromptCap = MaxScanBytes - MaxScanBytes/4
	// maxExtractedFields is a second, generous bound: it stops a body made of
	// tens of thousands of tiny strings from turning into that many calls even
	// when the byte budget is not reached.
	maxExtractedFields = 4096
	// maxExtractedAttachments caps the attachment metadata for the same reason.
	maxExtractedAttachments = 64
)

// TextField is one extractable string in the request body.
type TextField struct {
	Path string // sjson path, e.g. "messages.0.content"
	Text string
	// Role is the message role the text belongs to ("system", "user",
	// "assistant", "tool", "model"), or "" when the protocol carries none. The
	// audit excerpt uses it to prefer what the user sent over the standing
	// instruction.
	Role string
	// Truncated reports that Text is longer than MaxScanBytes, so a caller that
	// grades only a prefix must say so rather than silently grading half a
	// field.
	//
	// GATEX-HOOK: field cache
	Truncated bool
}

// TruncateAtRune cuts s to at most max bytes without splitting a UTF-8 rune.
//
// A plain s[:max] can land inside a multi-byte rune, which turns the tail into
// U+FFFD and shifts every offset after it — and the offsets are what masking
// splices back into the document. Backing up to the nearest rune start keeps the
// prefix a valid string.
//
// GATEX-HOOK: field cache
func TruncateAtRune(s string, max int) string {
	if max <= 0 {
		return ""
	}
	if len(s) <= max {
		return s
	}
	// s[max] is the first byte left out. If it is a continuation byte the cut
	// is inside a rune, so walk back to the rune's first byte.
	for max > 0 && !utf8.RuneStart(s[max]) {
		max--
	}
	return s[:max]
}

// ExtractedRequest is what the guard needs from one gateway request body.
type ExtractedRequest struct {
	Protocol    string // openai_chat / openai_responses / anthropic / gemini / openai_media
	Fields      []TextField
	Attachments []AttachmentMeta
}

// ExtractRequest parses body for the protocol the route names. ok is false when
// the body is not valid JSON or the route is not a known protocol: the caller
// then passes the request through untouched.
func ExtractRequest(routePath string, body []byte) (ExtractedRequest, bool) {
	protocol, known := protocolForRoute(routePath)
	if !known {
		return ExtractedRequest{}, false
	}
	// Validate before walking: gjson would happily read a truncated document
	// and report the fields it did find, which would grade half a request.
	if !gjson.ValidBytes(body) {
		return ExtractedRequest{}, false
	}
	e := &extractor{}
	switch protocol {
	case ProtocolOpenAIChat:
		e.walkChat(body)
	case ProtocolOpenAIResponses:
		e.walkResponses(body)
	case ProtocolAnthropic:
		e.walkAnthropic(body)
	case ProtocolGemini:
		e.walkGemini(body)
	case ProtocolOpenAIMedia:
		e.walkMedia(body)
	}
	// One warning per request, not one per dropped field: a body with 100k
	// messages would otherwise flood the log on the hot path.
	if e.droppedFields > 0 || e.droppedAttachments > 0 {
		slog.Warn("guard: request extraction truncated",
			"protocol", protocol,
			"dropped_fields", e.droppedFields,
			"dropped_attachments", e.droppedAttachments,
			"max_fields", maxExtractedFields,
			"max_bytes", maxExtractedBytes,
			"max_attachments", maxExtractedAttachments,
		)
	}
	return ExtractedRequest{Protocol: protocol, Fields: e.fields, Attachments: e.attachments}, true
}

// SetField rewrites one field in body and returns the new document.
//
// sjson splices the value in place and copies the remaining bytes verbatim, so
// numbers keep their original spelling (1.0 stays 1.0, not 1), booleans and
// nulls are untouched, and the parts the guard does not understand — tools,
// cache_control, provider-specific extensions — survive byte for byte. A
// re-marshal through encoding/json would reorder keys and rewrite numbers, and
// the upstream provider would see a different request than the client sent.
func SetField(body []byte, path, value string) ([]byte, error) {
	return sjson.SetBytes(body, path, value)
}

// AggregateResults merges the per-field verdicts into one.
//
// The guard evaluates each extracted text separately (so a hit can be masked in
// place), but the request as a whole has one disposition: the most severe
// action wins, and the hits are merged into one offset-ordered list.
func AggregateResults(results []EvalResult) EvalResult {
	if len(results) == 0 {
		return EvalResult{}
	}
	var out EvalResult
	var hits []MatchHit
	for _, r := range results {
		out.FinalAction = maxAction(out.FinalAction, r.FinalAction)
		if r.DataLevel > out.DataLevel {
			out.DataLevel = r.DataLevel
		}
		out.SensitiveContent = out.SensitiveContent || r.SensitiveContent
		out.AttachmentHit = out.AttachmentHit || r.AttachmentHit
		out.Masked = out.Masked || r.Masked
		out.HitCount += r.HitCount
		hits = append(hits, r.Hits...)
		// The versions and the exemption describe the snapshot the whole
		// request ran against, so the first non-zero value is the answer.
		if out.SnapshotVersion == 0 {
			out.SnapshotVersion = r.SnapshotVersion
		}
		if out.PolicyVersion == 0 {
			out.PolicyVersion = r.PolicyVersion
		}
		out.LatencyUS += r.LatencyUS
		if out.ExemptApplied == "" {
			out.ExemptApplied = r.ExemptApplied
		}
	}
	// MaskedText stays empty on purpose: masking rewrites each field in place,
	// so there is no single text that represents the merged result.
	sort.SliceStable(hits, func(i, j int) bool { return hits[i].Offset < hits[j].Offset })
	out.Hits = capHits(hits)
	return out
}

// extractor accumulates one request's fields and attachments under the caps.
type extractor struct {
	fields             []TextField
	attachments        []AttachmentMeta
	bytes              int
	droppedFields      int
	droppedAttachments int
}

func (e *extractor) addField(path, role, text string) {
	// An empty string carries no content to grade and no offset to mask.
	if text == "" {
		return
	}
	// GATEX-HOOK: field cache — the budget is the unpacking cap, not the scan
	// cap. A field over MaxScanBytes is kept whole and flagged, so the caller
	// decides how much of it to grade.
	if len(e.fields) >= maxExtractedFields || e.bytes+len(text) > maxExtractedBytes {
		e.droppedFields++
		return
	}
	e.bytes += len(text)
	e.fields = append(e.fields, TextField{
		Path:      path,
		Role:      role,
		Text:      text,
		Truncated: len(text) > MaxScanBytes,
	})
}

func (e *extractor) addAttachment(meta AttachmentMeta) {
	// A part with neither a name nor a type tells the policy nothing.
	if meta.Filename == "" && meta.MIMEType == "" {
		return
	}
	if len(e.attachments) >= maxExtractedAttachments {
		e.droppedAttachments++
		return
	}
	e.attachments = append(e.attachments, meta)
}

// walkChat reads /v1/chat/completions: a message content is either a plain
// string or an array of typed parts.
//
// GATEX-HOOK: field cache — the standing instruction goes first, then the
// messages newest first. The byte budget is finite, and a conversation that
// outgrows it must lose its oldest history, not the system prompt and not the
// turn the user just sent. The other three protocols already order it this way;
// without the system pass a long chat would drop its system prompt before any
// history. The Path still carries the original index, so masking splices into
// the right element.
func (e *extractor) walkChat(body []byte) {
	messages := gjson.GetBytes(body, "messages")
	if !messages.IsArray() {
		return
	}
	arr := messages.Array()
	for i, m := range arr {
		if m.Get("role").String() != "system" {
			continue
		}
		base := "messages." + strconv.Itoa(i) + ".content"
		content := m.Get("content")
		// A system prompt gets a quarter of the scan budget: without a cap one
		// oversized prompt would eat the whole request budget and starve the
		// turn the user just sent.
		if content.Type == gjson.String && len(content.Str) > systemPromptCap {
			e.addField(base, "system", TruncateAtRune(content.Str, systemPromptCap))
			if n := len(e.fields); n > 0 && e.fields[n-1].Path == base {
				e.fields[n-1].Truncated = true
			}
			continue
		}
		e.chatContent(base, "system", content)
	}
	for i := len(arr) - 1; i >= 0; i-- {
		role := arr[i].Get("role").String()
		if role == "system" {
			continue
		}
		e.chatContent("messages."+strconv.Itoa(i)+".content", role, arr[i].Get("content"))
	}
}

// chatContent adds one message's text, whether it is a plain string or an array
// of typed parts.
func (e *extractor) chatContent(base, role string, content gjson.Result) {
	switch {
	case content.Type == gjson.String:
		e.addField(base, role, content.Str)
	case content.IsArray():
		content.ForEach(func(partIndex, part gjson.Result) bool {
			e.chatPart(base+"."+partIndex.String(), role, part)
			return true
		})
	}
}

func (e *extractor) chatPart(path, role string, part gjson.Result) {
	switch part.Get("type").String() {
	case "text":
		e.addField(path+".text", role, part.Get("text").String())
	case "file":
		e.addAttachment(AttachmentMeta{Filename: part.Get("file.filename").String()})
	case "image_url":
		// Only an inline data URI names a MIME type; a remote URL does not, and
		// the guard never fetches it.
		e.addAttachment(AttachmentMeta{MIMEType: dataURIMIME(part.Get("image_url.url").String())})
	case "input_audio":
		if format := part.Get("input_audio.format").String(); format != "" {
			e.addAttachment(AttachmentMeta{MIMEType: "audio/" + format})
		}
	}
}

// walkResponses reads /v1/responses: instructions plus an input that is either
// a string or a list of items, each with a string or a typed-part content.
//
// GATEX-HOOK: field cache — instructions stay first (they are the standing
// policy of the request), the input list is walked newest first.
func (e *extractor) walkResponses(body []byte) {
	if instructions := gjson.GetBytes(body, "instructions"); instructions.Type == gjson.String {
		e.addField("instructions", "system", instructions.Str)
	}
	input := gjson.GetBytes(body, "input")
	switch {
	case input.Type == gjson.String:
		e.addField("input", "user", input.Str)
	case input.IsArray():
		arr := input.Array()
		for i := len(arr) - 1; i >= 0; i-- {
			item := arr[i]
			base := "input." + strconv.Itoa(i)
			// A bare string item carries no role; the responses API reads it as
			// the user's turn.
			role := item.Get("role").String()
			switch {
			case item.Type == gjson.String:
				e.addField(base, "user", item.Str)
			case item.IsObject():
				content := item.Get("content")
				switch {
				case content.Type == gjson.String:
					e.addField(base+".content", role, content.Str)
				case content.IsArray():
					content.ForEach(func(partIndex, part gjson.Result) bool {
						e.responsesPart(base+".content."+partIndex.String(), role, part)
						return true
					})
				}
			}
		}
	}
}

func (e *extractor) responsesPart(path, role string, part gjson.Result) {
	switch part.Get("type").String() {
	case "input_text", "text", "output_text":
		e.addField(path+".text", role, part.Get("text").String())
	case "input_file", "input_audio":
		e.addAttachment(AttachmentMeta{
			Filename: part.Get("filename").String(),
			MIMEType: dataURIMIME(part.Get("file_data").String()),
		})
	case "input_image":
		e.addAttachment(AttachmentMeta{MIMEType: dataURIMIME(part.Get("image_url").String())})
	}
}

// walkAnthropic reads /v1/messages: system is a string or a block list, and a
// message content is a string or a block list.
//
// GATEX-HOOK: field cache — system stays first, the message list is walked
// newest first.
func (e *extractor) walkAnthropic(body []byte) {
	system := gjson.GetBytes(body, "system")
	switch {
	case system.Type == gjson.String:
		e.addField("system", "system", system.Str)
	case system.IsArray():
		system.ForEach(func(index, block gjson.Result) bool {
			e.addField("system."+index.String()+".text", "system", block.Get("text").String())
			return true
		})
	}
	messages := gjson.GetBytes(body, "messages")
	if !messages.IsArray() {
		return
	}
	arr := messages.Array()
	for i := len(arr) - 1; i >= 0; i-- {
		base := "messages." + strconv.Itoa(i) + ".content"
		role := arr[i].Get("role").String()
		content := arr[i].Get("content")
		switch {
		case content.Type == gjson.String:
			e.addField(base, role, content.Str)
		case content.IsArray():
			content.ForEach(func(partIndex, part gjson.Result) bool {
				e.anthropicPart(base+"."+partIndex.String(), role, part)
				return true
			})
		}
	}
}

func (e *extractor) anthropicPart(path, role string, part gjson.Result) {
	switch part.Get("type").String() {
	case "text":
		e.addField(path+".text", role, part.Get("text").String())
	case "document", "image":
		e.addAttachment(AttachmentMeta{
			Filename: part.Get("title").String(),
			MIMEType: part.Get("source.media_type").String(),
		})
	}
}

// walkGemini reads the generateContent shape. Both the camelCase and the
// snake_case spellings are accepted because the gateway forwards whichever the
// client sent.
//
// GATEX-HOOK: field cache — the system instruction stays first, the contents
// list is walked newest first.
func (e *extractor) walkGemini(body []byte) {
	e.geminiParts("systemInstruction.parts", "system", gjson.GetBytes(body, "systemInstruction.parts"))
	e.geminiParts("system_instruction.parts", "system", gjson.GetBytes(body, "system_instruction.parts"))
	contents := gjson.GetBytes(body, "contents")
	if !contents.IsArray() {
		return
	}
	arr := contents.Array()
	for i := len(arr) - 1; i >= 0; i-- {
		e.geminiParts("contents."+strconv.Itoa(i)+".parts", arr[i].Get("role").String(), arr[i].Get("parts"))
	}
}

func (e *extractor) geminiParts(base, role string, parts gjson.Result) {
	if !parts.IsArray() {
		return
	}
	parts.ForEach(func(index, part gjson.Result) bool {
		path := base + "." + index.String()
		e.addField(path+".text", role, part.Get("text").String())
		mime := part.Get("inlineData.mimeType").String()
		if mime == "" {
			mime = part.Get("inline_data.mime_type").String()
		}
		if mime == "" {
			mime = part.Get("fileData.mimeType").String()
		}
		if mime == "" {
			mime = part.Get("file_data.mime_type").String()
		}
		if mime != "" {
			e.addAttachment(AttachmentMeta{MIMEType: mime})
		}
		return true
	})
}

// walkMedia reads the prompt-only endpoints (embeddings, images, videos, tts,
// search). They carry no attachments: the payload is text or a remote URL. They
// also carry no roles, so every field is added with an empty one.
func (e *extractor) walkMedia(body []byte) {
	if prompt := gjson.GetBytes(body, "prompt"); prompt.Type == gjson.String {
		e.addField("prompt", "", prompt.Str)
	}
	if query := gjson.GetBytes(body, "query"); query.Type == gjson.String {
		e.addField("query", "", query.Str)
	}
	input := gjson.GetBytes(body, "input")
	switch {
	case input.Type == gjson.String:
		e.addField("input", "", input.Str)
	case input.IsArray():
		input.ForEach(func(index, item gjson.Result) bool {
			if item.Type == gjson.String {
				e.addField("input."+index.String(), "", item.Str)
			}
			return true
		})
	}
}

// protocolForRoute maps a gateway route to the protocol whose body shape it
// carries. ok is false for a route the guard does not know: the caller then
// passes the request through untouched rather than guessing a shape and
// grading the wrong fields.
// IsGuardRoute reports whether path is a route the extractor understands.
//
// The gateway middleware uses it to decide whether a body is worth reading: a
// route the extractor does not know is passed through untouched.
func IsGuardRoute(routePath string) bool {
	_, ok := protocolForRoute(routePath)
	return ok
}

func protocolForRoute(routePath string) (string, bool) {
	path := routePath
	if index := strings.IndexAny(path, "?#"); index >= 0 {
		path = path[:index]
	}
	if path == "" {
		return "", false
	}
	// A route may be registered with or without the version prefix, so both
	// spellings are tried against the same table.
	for _, candidate := range []string{path, "/v1" + path} {
		if protocol, ok := matchRoute(candidate); ok {
			return protocol, true
		}
	}
	return "", false
}

func matchRoute(path string) (string, bool) {
	switch {
	case hasPathPrefix(path, "/v1/chat/completions"):
		return ProtocolOpenAIChat, true
	case hasPathPrefix(path, "/v1/responses"),
		hasPathPrefix(path, "/backend-api/codex/responses"):
		return ProtocolOpenAIResponses, true
	case hasPathPrefix(path, "/v1/messages"),
		hasPathPrefix(path, "/antigravity/v1/messages"):
		return ProtocolAnthropic, true
	case hasPathPrefix(path, "/v1beta/models"),
		hasPathPrefix(path, "/antigravity/v1beta/models"),
		hasPathPrefix(path, "/v1beta/cachedContents"):
		return ProtocolGemini, true
	case hasPathPrefix(path, "/v1/embeddings"),
		hasPathPrefix(path, "/v1/images/generations"),
		hasPathPrefix(path, "/v1/videos"),
		hasPathPrefix(path, "/v1/tts"),
		hasPathPrefix(path, "/v1/alpha/search"):
		return ProtocolOpenAIMedia, true
	}
	return "", false
}

// hasPathPrefix reports whether path is prefix or continues it at a segment
// boundary. A bare strings.HasPrefix would let "/v1/responsesXYZ" match
// "/v1/responses", which is a different endpoint with a different body shape.
func hasPathPrefix(path, prefix string) bool {
	if !strings.HasPrefix(path, prefix) {
		return false
	}
	rest := path[len(prefix):]
	return rest == "" || rest[0] == '/'
}

// dataURIMIME returns the media type of a "data:<mime>;base64,<payload>" URI,
// or "" for anything else. The guard never decodes the payload: the policy
// matches the MIME type only.
func dataURIMIME(uri string) string {
	const prefix = "data:"
	if len(uri) <= len(prefix) || !strings.EqualFold(uri[:len(prefix)], prefix) {
		return ""
	}
	rest := uri[len(prefix):]
	end := strings.IndexAny(rest, ";,")
	if end <= 0 {
		return ""
	}
	return strings.TrimSpace(rest[:end])
}
