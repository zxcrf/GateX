// Package jsoncanon provides deterministic, semantic-preserving JSON canonicalization
// helpers for Chat Completions tool definitions and tool call arguments.
package jsoncanon

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"sort"
	"strings"
	"unicode/utf8"

	"github.com/tidwall/gjson"
)

const (
	// DefaultMaxCanonicalBodyBytes is the independent memory-safety cap (32 MiB)
	// applied when canonicalizing Chat Completions request bodies.
	DefaultMaxCanonicalBodyBytes int64 = 32 * 1024 * 1024

	// MaxCanonicalJSONDepth bounds JSON container nesting during decoding to prevent
	// stack exhaustion or excessive CPU consumption on pathological payloads.
	MaxCanonicalJSONDepth = 64
)

// Mode controls the runtime rollout behavior for tool call canonicalization.
type Mode string

const (
	ModeOff       Mode = "off"
	ModeShadow    Mode = "shadow"
	ModeAllowlist Mode = "allowlist"
	ModeAll       Mode = "all"
)

// ParseMode normalizes a raw mode string into Mode. Unknown values fail closed to ModeOff.
func ParseMode(raw string) (Mode, bool) {
	switch Mode(strings.ToLower(strings.TrimSpace(raw))) {
	case "", ModeOff:
		return ModeOff, true
	case ModeShadow:
		return ModeShadow, true
	case ModeAllowlist:
		return ModeAllowlist, true
	case ModeAll:
		return ModeAll, true
	default:
		return ModeOff, false
	}
}

// Stats records counters and byte delta observed during one canonicalization pass.
type Stats struct {
	TotalTools            int
	RewrittenTools        int
	ReorderedTools        int
	SkippedInvalidTool    int
	TotalCalls            int
	RewrittenCalls        int
	ReorderedCalls        int
	SkippedInvalidBody    int
	SkippedTooLarge       int
	SkippedInvalidArg     int
	SkippedDuplicateKey   int
	SkippedDepth          int
	SkippedInvalidUTF8    int
	SkippedOffsetMismatch int
	MaxDepth              int
	BytesDelta            int
}

// HasKeyOrderChange reports whether any tool definition or tool_call arguments
// had at least one JSON object whose keys were not already in lexicographical order.
func (s Stats) HasKeyOrderChange() bool {
	return s.ReorderedTools > 0 || s.ReorderedCalls > 0
}

type skipReason uint8

const (
	skipNone skipReason = iota
	skipInvalidJSON
	skipDuplicateKey
	skipMaxDepth
	skipInvalidUTF8
)

var (
	errMaxDepthExceeded = errors.New("jsoncanon: max depth exceeded")
	errDuplicateKey     = errors.New("jsoncanon: duplicate object key")
	errTrailingData     = errors.New("jsoncanon: trailing data after JSON value")
	errUnexpectedDelim  = errors.New("jsoncanon: unexpected JSON delimiter")
	errInvalidKeyToken  = errors.New("jsoncanon: expected object key string")

	toolsMarker         = []byte(`"tools"`)
	toolCallsMarker     = []byte(`"tool_calls"`)
	assistantRoleMarker = []byte(`"assistant"`)
	utf8ReplBytes       = []byte("\uFFFD")
)

type spanReplacement struct {
	start       int
	end         int
	origRaw     []byte
	replacement []byte
	isTool      bool
	reordered   bool
}

// CanonicalizeJSON parses raw JSON using a streaming token decoder with numeric literal
// preservation, duplicate-key detection, depth-64熔断, and invalid-UTF-8/surrogate guards,
// then emits compact JSON with object keys sorted lexicographically and HTML escaping disabled.
func CanonicalizeJSON(raw []byte) (out []byte, changed bool, ok bool) {
	out, changed, _, _, reason := canonicalizeJSONDetailed(raw)
	if reason != skipNone {
		return nil, false, false
	}
	return out, changed, true
}

func canonicalizeJSONDetailed(raw []byte) (out []byte, changed bool, reordered bool, maxDepth int, reason skipReason) {
	if len(raw) == 0 {
		return nil, false, false, 0, skipInvalidJSON
	}
	if !utf8.Valid(raw) {
		return nil, false, false, 0, skipInvalidUTF8
	}

	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()

	var keyOrderChanged bool
	val, err := decodeCanonicalValue(dec, 0, &maxDepth, &keyOrderChanged)
	if err != nil {
		switch {
		case errors.Is(err, errDuplicateKey):
			return nil, false, false, maxDepth, skipDuplicateKey
		case errors.Is(err, errMaxDepthExceeded):
			return nil, false, false, maxDepth, skipMaxDepth
		default:
			return nil, false, false, maxDepth, skipInvalidJSON
		}
	}

	if _, err := dec.Token(); err != io.EOF {
		return nil, false, false, maxDepth, skipInvalidJSON
	}

	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(val); err != nil {
		return nil, false, false, maxDepth, skipInvalidJSON
	}
	encoded := buf.Bytes()
	if len(encoded) > 0 && encoded[len(encoded)-1] == '\n' {
		encoded = encoded[:len(encoded)-1]
	}

	if introducedReplacementRune(raw, encoded) {
		return nil, false, false, maxDepth, skipInvalidUTF8
	}

	if bytes.Equal(encoded, raw) {
		return raw, false, false, maxDepth, skipNone
	}
	return encoded, true, keyOrderChanged, maxDepth, skipNone
}

func decodeCanonicalValue(dec *json.Decoder, depth int, maxObserved *int, keyOrderChanged *bool) (any, error) {
	tok, err := dec.Token()
	if err != nil {
		return nil, err
	}
	delim, isDelim := tok.(json.Delim)
	if !isDelim {
		return tok, nil
	}

	nextDepth := depth + 1
	if nextDepth > *maxObserved {
		*maxObserved = nextDepth
	}
	if nextDepth > MaxCanonicalJSONDepth {
		return nil, errMaxDepthExceeded
	}

	switch delim {
	case '{':
		obj := make(map[string]any)
		var prevKey string
		hasPrev := false
		for dec.More() {
			keyTok, err := dec.Token()
			if err != nil {
				return nil, err
			}
			key, ok := keyTok.(string)
			if !ok {
				return nil, errInvalidKeyToken
			}
			if _, exists := obj[key]; exists {
				return nil, errDuplicateKey
			}
			if hasPrev && key < prevKey {
				*keyOrderChanged = true
			}
			prevKey = key
			hasPrev = true
			val, err := decodeCanonicalValue(dec, nextDepth, maxObserved, keyOrderChanged)
			if err != nil {
				return nil, err
			}
			obj[key] = val
		}
		endTok, err := dec.Token()
		if err != nil {
			return nil, err
		}
		if endDelim, ok := endTok.(json.Delim); !ok || endDelim != '}' {
			return nil, errUnexpectedDelim
		}
		return obj, nil

	case '[':
		arr := make([]any, 0)
		for dec.More() {
			val, err := decodeCanonicalValue(dec, nextDepth, maxObserved, keyOrderChanged)
			if err != nil {
				return nil, err
			}
			arr = append(arr, val)
		}
		endTok, err := dec.Token()
		if err != nil {
			return nil, err
		}
		if endDelim, ok := endTok.(json.Delim); !ok || endDelim != ']' {
			return nil, errUnexpectedDelim
		}
		return arr, nil

	default:
		return nil, errUnexpectedDelim
	}
}

// MayNeedCanonicalization reports whether body contains `"tools"` or `"tool_calls"`
// markers and may require JSON canonicalization. Zero heap allocations.
func MayNeedCanonicalization(body []byte) bool {
	return bytes.Contains(body, toolsMarker) || bytes.Contains(body, toolCallsMarker)
}

// HasAssistantHistory reports whether body contains at least one message with
// role == "assistant". Used to identify active multi-turn sessions during a
// canonicalization transition window without scanning unrelated payloads.
func HasAssistantHistory(body []byte) bool {
	if len(body) == 0 || !bytes.Contains(body, assistantRoleMarker) {
		return false
	}
	msgsRes := gjson.GetBytes(body, "messages")
	if !msgsRes.Exists() || !msgsRes.IsArray() {
		return false
	}
	found := false
	msgsRes.ForEach(func(_, msgRes gjson.Result) bool {
		if msgRes.Get("role").String() == "assistant" {
			found = true
			return false
		}
		return true
	})
	return found
}

// CanonicalizeChatCompletionsBody canonicalizes tools[*] definitions and
// messages[*].tool_calls[*].function.arguments in a Chat Completions JSON body.
// When no changes are needed or any fail-open condition triggers, the original
// body slice is returned without copying.
func CanonicalizeChatCompletionsBody(body []byte, maxBodyBytes int64) ([]byte, Stats) {
	limit := maxBodyBytes
	if limit <= 0 {
		limit = DefaultMaxCanonicalBodyBytes
	}
	if int64(len(body)) > limit {
		return body, Stats{SkippedTooLarge: 1}
	}

	if !MayNeedCanonicalization(body) {
		return body, Stats{}
	}

	if !gjson.ValidBytes(body) {
		return body, Stats{SkippedInvalidBody: 1}
	}

	var stats Stats
	var replacements []spanReplacement

	if toolsRes := gjson.GetBytes(body, "tools"); toolsRes.Exists() && toolsRes.IsArray() {
		toolsRes.ForEach(func(_, toolRes gjson.Result) bool {
			if !toolRes.IsObject() {
				return true
			}
			stats.TotalTools++
			origRaw := []byte(toolRes.Raw)
			canonBytes, _, reordered, maxDepth, reason := canonicalizeJSONDetailed(origRaw)
			if maxDepth > stats.MaxDepth {
				stats.MaxDepth = maxDepth
			}
			if reason != skipNone {
				recordFieldSkip(&stats, reason, true)
				return true
			}
			if !bytes.Equal(canonBytes, origRaw) {
				replacements = append(replacements, spanReplacement{
					start:       toolRes.Index,
					end:         toolRes.Index + len(toolRes.Raw),
					origRaw:     origRaw,
					replacement: canonBytes,
					isTool:      true,
					reordered:   reordered,
				})
			}
			return true
		})
	}

	if msgsRes := gjson.GetBytes(body, "messages"); msgsRes.Exists() && msgsRes.IsArray() {
		msgsRes.ForEach(func(_, msgRes gjson.Result) bool {
			if msgRes.Get("role").String() != "assistant" {
				return true
			}
			tcsRes := msgRes.Get("tool_calls")
			if !tcsRes.Exists() || !tcsRes.IsArray() {
				return true
			}
			tcsRes.ForEach(func(_, tcRes gjson.Result) bool {
				argRes := tcRes.Get("function").Get("arguments")
				if !argRes.Exists() || argRes.Type != gjson.String {
					return true
				}
				stats.TotalCalls++
				origRaw := []byte(argRes.Raw)
				if !utf8.Valid(origRaw) {
					stats.SkippedInvalidUTF8++
					return true
				}
				argStr := argRes.String()
				if introducedReplacementRune(origRaw, []byte(argStr)) {
					stats.SkippedInvalidUTF8++
					return true
				}
				canonBytes, _, reordered, maxDepth, reason := canonicalizeJSONDetailed([]byte(argStr))
				if maxDepth > stats.MaxDepth {
					stats.MaxDepth = maxDepth
				}
				if reason != skipNone {
					recordFieldSkip(&stats, reason, false)
					return true
				}
				quotedCanon := encodeJSONStringNoHTML(string(canonBytes))
				if !bytes.Equal(quotedCanon, origRaw) {
					replacements = append(replacements, spanReplacement{
						start:       argRes.Index,
						end:         argRes.Index + len(argRes.Raw),
						origRaw:     origRaw,
						replacement: quotedCanon,
						isTool:      false,
						reordered:   reordered,
					})
				}
				return true
			})
			return true
		})
	}

	if len(replacements) == 0 {
		return body, stats
	}

	sort.Slice(replacements, func(i, j int) bool {
		return replacements[i].start < replacements[j].start
	})

	prevEnd := 0
	delta := 0
	rewrittenTools := 0
	reorderedTools := 0
	rewrittenCalls := 0
	reorderedCalls := 0
	for _, rep := range replacements {
		if rep.start <= 0 || rep.end > len(body) || rep.start < prevEnd || rep.end < rep.start {
			stats.SkippedOffsetMismatch = 1
			return body, stats
		}
		if !bytes.Equal(body[rep.start:rep.end], rep.origRaw) {
			stats.SkippedOffsetMismatch = 1
			return body, stats
		}
		prevEnd = rep.end
		delta += len(rep.replacement) - (rep.end - rep.start)
		if rep.isTool {
			rewrittenTools++
			if rep.reordered {
				reorderedTools++
			}
		} else {
			rewrittenCalls++
			if rep.reordered {
				reorderedCalls++
			}
		}
	}

	outCap := len(body) + delta
	if outCap < 0 {
		outCap = len(body)
	}
	var out bytes.Buffer
	out.Grow(outCap)

	cursor := 0
	for _, rep := range replacements {
		out.Write(body[cursor:rep.start])
		out.Write(rep.replacement)
		cursor = rep.end
	}
	out.Write(body[cursor:])

	stats.RewrittenTools = rewrittenTools
	stats.ReorderedTools = reorderedTools
	stats.RewrittenCalls = rewrittenCalls
	stats.ReorderedCalls = reorderedCalls
	stats.BytesDelta = out.Len() - len(body)
	return out.Bytes(), stats
}

func recordFieldSkip(stats *Stats, reason skipReason, isTool bool) {
	switch reason {
	case skipDuplicateKey:
		stats.SkippedDuplicateKey++
	case skipMaxDepth:
		stats.SkippedDepth++
	case skipInvalidUTF8:
		stats.SkippedInvalidUTF8++
	default:
		if isTool {
			stats.SkippedInvalidTool++
		} else {
			stats.SkippedInvalidArg++
		}
	}
}

func encodeJSONStringNoHTML(s string) []byte {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	_ = enc.Encode(s)
	b := buf.Bytes()
	if len(b) > 0 && b[len(b)-1] == '\n' {
		b = b[:len(b)-1]
	}
	return b
}

// introducedReplacementRune reports whether decoded output contains more U+FFFD
// replacement characters than were legitimately present in raw (either verbatim
// UTF-8 or escaped as \ufffd), indicating silent replacement of invalid UTF-8 or
// lone UTF-16 surrogates.
func introducedReplacementRune(raw, out []byte) bool {
	outCount := bytes.Count(out, utf8ReplBytes)
	if outCount == 0 {
		return false
	}
	return outCount > countOriginalFFFD(raw)
}

func countOriginalFFFD(raw []byte) int {
	count := bytes.Count(raw, utf8ReplBytes)
	for i := 0; i < len(raw); i++ {
		if raw[i] != '\\' {
			continue
		}
		if i+1 >= len(raw) {
			break
		}
		if raw[i+1] == '\\' {
			i++
			continue
		}
		if raw[i+1] == 'u' && i+5 < len(raw) {
			if (raw[i+2] == 'f' || raw[i+2] == 'F') &&
				(raw[i+3] == 'f' || raw[i+3] == 'F') &&
				(raw[i+4] == 'f' || raw[i+4] == 'F') &&
				(raw[i+5] == 'd' || raw[i+5] == 'D') {
				count++
			}
			i += 5
		}
	}
	return count
}
