package guard

// The reveal builder turns one audit row's hits plus the request body the
// request log stored into renderable text.
//
// The event row carries no text: it carries the hits, each with a byte offset
// into the field the guard scanned. The full body lives in Elasticsearch, and
// this file is the only place that joins the two. It is deliberately a pure
// function over already-loaded data: the caller decides when to pay for the
// document read, and a body the extractor cannot parse yields no fields at all
// rather than a guess.

import "sort"

// RevealField is one hit field as the console renders it: the field text split
// into plain and highlighted segments.
type RevealField struct {
	FieldPath string `json:"field_path"`
	Role      string `json:"role"`
	// ContentHash is the content address of the stored window the field used to
	// point at. Pass 2 reads the body from the request log instead, so it is
	// always empty; the field stays on the wire because the console's type has it.
	ContentHash string `json:"content_hash"`
	ByteSize    int    `json:"byte_size"`
	Truncated   bool   `json:"truncated"`
	// HitCount is how many hits the field carried when the event was written.
	HitCount int `json:"hit_count"`
	// Expired reports that retention already removed the text. It is always
	// false here: a field is only built from a document Elasticsearch answered
	// with, and a document that is gone is the caller's fallback, not an expired
	// field.
	Expired  bool            `json:"expired"`
	Segments []RevealSegment `json:"segments"`
}

// RevealSegment is a run of text, highlighted when Hit is set.
type RevealSegment struct {
	Text string     `json:"text"`
	Hit  *RevealHit `json:"hit,omitempty"`
}

// RevealHit is the rule behind one highlight.
type RevealHit struct {
	RuleID    int64  `json:"rule_id"`
	RuleName  string `json:"rule_name"`
	Category  string `json:"category"`
	Action    Action `json:"action"`
	DataLevel int16  `json:"data_level"`
}

// maxRevealFields caps how many hit fields one reveal renders. It is the cap the
// audit row was written under (the gateway kept at most this many hit fields per
// event), so a row can never ask for more; the bound is repeated here because
// this builder is the last place that could allocate an unbounded list.
const maxRevealFields = 10

// BuildRevealFields turns the stored hits plus the request body into the
// highlightable field list the console renders.
//
// body is the request body as the request log stored it — the inbound body, not
// the one the guard masked in place — and hits are the event's audit hits, whose
// Offset and Length are byte offsets into the field text the guard scanned. The
// concatenation of one field's segments is that field's text, byte for byte:
// every cut is an offset into it, so nothing is dropped, duplicated or
// re-encoded.
//
// A body the extractor cannot parse (not JSON, or a route that names no known
// protocol) yields an empty list: the caller then falls back to the PostgreSQL
// excerpt instead of rendering a guess. A hit whose FieldPath names no field of
// the body is skipped for the same reason — the body no longer carries the text
// the rule matched.
func BuildRevealFields(routePath string, body []byte, bodyTruncated bool, hits []AuditHit) []RevealField {
	ex, ok := ExtractRequest(routePath, body)
	if !ok {
		return []RevealField{}
	}
	byPath := make(map[string]TextField, len(ex.Fields))
	for _, f := range ex.Fields {
		if _, seen := byPath[f.Path]; !seen {
			byPath[f.Path] = f
		}
	}
	// Group the hits by field, keeping the order the fields were first hit in:
	// that is the order the console renders them, newest turn first.
	order := make([]string, 0, len(hits))
	grouped := make(map[string][]AuditHit, len(hits))
	for _, h := range hits {
		if _, ok := byPath[h.FieldPath]; !ok {
			continue
		}
		if _, seen := grouped[h.FieldPath]; !seen {
			order = append(order, h.FieldPath)
		}
		grouped[h.FieldPath] = append(grouped[h.FieldPath], h)
	}
	out := make([]RevealField, 0, len(order))
	for _, path := range revealFieldOrder(order, byPath) {
		f := byPath[path]
		role := f.Role
		if role == "" {
			// A protocol that carries no role on the field still names one on the
			// hit; the console groups by it.
			role = grouped[path][0].Role
		}
		out = append(out, RevealField{
			FieldPath: path,
			Role:      role,
			ByteSize:  len(f.Text),
			Truncated: bodyTruncated || f.Truncated,
			HitCount:  len(grouped[path]),
			Segments:  revealSegments(f.Text, grouped[path]),
		})
		if len(out) >= maxRevealFields {
			break
		}
	}
	return out
}

// revealFieldOrder puts the system prompt last and keeps every other field in
// the order it was first hit in. The standing instruction is the least useful
// thing to read first in an incident review, and it is the field a chat client
// resends on every turn.
func revealFieldOrder(order []string, fields map[string]TextField) []string {
	out := make([]string, 0, len(order))
	for _, path := range order {
		if fields[path].Role != "system" {
			out = append(out, path)
		}
	}
	for _, path := range order {
		if fields[path].Role == "system" {
			out = append(out, path)
		}
	}
	return out
}

// revealSpan is one highlighted interval of the field text.
type revealSpan struct {
	start int
	end   int
	hit   RevealHit
}

// revealSegments splits text into plain and highlighted runs.
//
// The result is always non-nil, so the console can iterate it without a guard
// and a JSON null never reaches it, and the concatenation of the segments is the
// text itself.
func revealSegments(text string, hits []AuditHit) []RevealSegment {
	spans := revealSpans(text, hits)
	segments := make([]RevealSegment, 0, 2*len(spans)+1)
	last := 0
	for _, sp := range spans {
		if sp.start > last {
			segments = append(segments, RevealSegment{Text: text[last:sp.start]})
		}
		hit := sp.hit
		segments = append(segments, RevealSegment{Text: text[sp.start:sp.end], Hit: &hit})
		last = sp.end
	}
	if last < len(text) {
		segments = append(segments, RevealSegment{Text: text[last:]})
	}
	return segments
}

// revealSpans drops the hits that do not fit the field text, snaps the rest to
// rune boundaries, and merges the overlapping ones.
//
// A hit is dropped rather than clamped when it does not fit: the text is what
// the guard scanned, so a hit that starts before it or ends after it describes
// bytes this field does not carry, and highlighting a truncated piece of it
// would claim the rule matched something it did not. A zero-length hit is
// dropped too: a highlight over no bytes renders nothing.
func revealSpans(text string, hits []AuditHit) []revealSpan {
	spans := make([]revealSpan, 0, len(hits))
	for _, h := range hits {
		start, end := h.Offset, h.Offset+h.Length
		if start < 0 || end > len(text) || end <= start {
			continue
		}
		// The offsets are byte offsets, so a rule that matched a partial rune
		// would cut one in half; both bounds are snapped to a rune boundary
		// before the slice is taken.
		start = snapDown(text, start)
		end = snapUp(text, end)
		if end <= start {
			continue
		}
		spans = append(spans, revealSpan{
			start: start,
			end:   end,
			hit: RevealHit{
				RuleID:    h.RuleID,
				RuleName:  h.RuleName,
				Category:  h.Category,
				Action:    h.Action,
				DataLevel: h.DataLevel,
			},
		})
	}
	sort.SliceStable(spans, func(i, j int) bool {
		if spans[i].start != spans[j].start {
			return spans[i].start < spans[j].start
		}
		return spans[i].end < spans[j].end
	})
	return mergeRevealSpans(spans)
}

// mergeRevealSpans folds overlapping and touching spans into one each, so the
// console never renders two highlights over the same bytes.
//
// The merged span covers the union of the intervals and carries the most severe
// hit of the group: the highest DataLevel wins, and the lowest RuleID breaks a
// tie, which makes the choice deterministic for two rules at the same level. The
// merge is transitive — a chain of overlapping hits becomes one span — because
// the walk compares against the span it is growing, not against the previous
// input.
func mergeRevealSpans(spans []revealSpan) []revealSpan {
	out := make([]revealSpan, 0, len(spans))
	for _, sp := range spans {
		if n := len(out); n > 0 && sp.start <= out[n-1].end {
			last := &out[n-1]
			if sp.end > last.end {
				last.end = sp.end
			}
			if revealHitWins(sp.hit, last.hit) {
				last.hit = sp.hit
			}
			continue
		}
		out = append(out, sp)
	}
	return out
}

// revealHitWins reports whether a should represent the merged span instead of b:
// the higher data level wins, and the lower rule id breaks the tie.
func revealHitWins(a, b RevealHit) bool {
	if a.DataLevel != b.DataLevel {
		return a.DataLevel > b.DataLevel
	}
	return a.RuleID < b.RuleID
}
