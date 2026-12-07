package guard

import (
	"slices"
	"strings"
)

// maskSpan is one byte range of the original text to rewrite.
//
// Severity and Priority are copied from the hit that produced the span. They are
// the tie-breakers ResolveSpans needs when two rules cover the same bytes, and
// carrying them here keeps the resolver independent of the rule set.
type maskSpan struct {
	Start, End  int
	Severity    int
	Priority    int
	Style       MaskStyle
	Replacement string
}

// maskText rewrites the spans in one pass. Spans must already be sorted and
// non-overlapping (see ResolveSpans).
//
// Every offset is a byte offset into text and is expected to sit on a rune
// boundary — the engine derives them from OrigStart/OrigEnd, which are recorded
// per rune. Slicing on those offsets therefore never splits a multi-byte rune,
// and the bytes outside the spans are copied through untouched.
func maskText(text string, spans []maskSpan) string {
	if len(spans) == 0 {
		return text
	}
	var b strings.Builder
	b.Grow(len(text))
	prev := 0
	for _, s := range spans {
		start, end := s.Start, s.End
		if start < prev {
			start = prev
		}
		if end > len(text) {
			end = len(text)
		}
		if start >= end {
			continue
		}
		_, _ = b.WriteString(text[prev:start])
		_, _ = b.WriteString(maskOne(text[start:end], s.Style, s.Replacement))
		prev = end
	}
	_, _ = b.WriteString(text[prev:])
	return b.String()
}

// ResolveSpans sorts by (Start ASC, severity DESC, priority ASC, Length DESC)
// and drops any span that overlaps one already accepted.
//
// The order is the arbitration rule: at the same offset the most severe action
// wins, then the lower priority number, then the longer match — so a whitelist
// word that covers a keyword is the one that survives, and a masked secret is
// never replaced by a weaker shadow span that happens to start at the same byte.
//
// The slice is sorted in place; the caller built it for one request and has no
// use for the original order.
func ResolveSpans(spans []maskSpan) []maskSpan {
	if len(spans) == 0 {
		return nil
	}
	slices.SortFunc(spans, func(a, b maskSpan) int {
		if a.Start != b.Start {
			return a.Start - b.Start
		}
		if a.Severity != b.Severity {
			return b.Severity - a.Severity
		}
		if a.Priority != b.Priority {
			return a.Priority - b.Priority
		}
		return (b.End - b.Start) - (a.End - a.Start)
	})
	out := spans[:0]
	last := 0
	for _, s := range spans {
		if s.Start < 0 || s.Start >= s.End {
			continue
		}
		if s.Start < last {
			continue // overlaps a span already accepted
		}
		out = append(out, s)
		last = s.End
	}
	return out
}

// previewOf renders a masked preview of text[start:end]. The preview is what
// reaches the audit log, so it goes through the same masking as the request
// text: no plaintext secret, key or word leaves the guard.
func previewOf(text string, start, end int, style MaskStyle, replacement string) string {
	if start < 0 {
		start = 0
	}
	if end > len(text) {
		end = len(text)
	}
	if start >= end {
		return ""
	}
	return maskOne(text[start:end], style, replacement)
}

// maskOne applies one style to one span. Lengths are counted in runes, not
// bytes: a Chinese name or a full-width digit must not be cut in half, and
// "keep the last 4" has to mean four characters to a human.
func maskOne(s string, style MaskStyle, replacement string) string {
	switch style {
	case MaskStyleKeep34:
		// Below 9 runes, keeping 3 + 4 would leave at most one character
		// hidden, which is no masking at all.
		if r := []rune(s); len(r) >= 9 {
			return string(r[:3]) + "****" + string(r[len(r)-4:])
		}
	case MaskStyleKeepLast4:
		// Four runes or fewer are entirely the secret, so nothing is kept.
		if r := []rune(s); len(r) > 4 {
			return "****" + string(r[len(r)-4:])
		}
	case MaskStyleKeepDomain:
		// The domain is what makes an address recognisable in an audit log; the
		// local part is the part that identifies a person.
		if at := strings.LastIndexByte(s, '@'); at >= 0 {
			if domain := s[at+1:]; domain != "" {
				if local := []rune(s[:at]); len(local) > 0 {
					return string(local[0]) + "***@" + domain
				}
			}
		}
	}
	return replaceOf(replacement)
}

// replaceOf is the fallback every style degrades to. The default is spelled out
// here rather than left empty so a rule with no replacement still produces a
// visible marker instead of silently deleting the text.
func replaceOf(replacement string) string {
	if replacement == "" {
		return "[REDACTED]"
	}
	return replacement
}
