//go:build unit

package guard

// Internal tests for the reveal builder. They live in package guard because
// BuildRevealFields is the only join between an event row's hits and the request
// body the request log stored, and the property that matters — the segments
// concatenate back to the field text byte for byte — is asserted here rather
// than through the API.

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/stretchr/testify/require"
)

// revealChatBody is an OpenAI chat body with one message per text, in order.
func revealChatBody(t *testing.T, roles []string, texts []string) []byte {
	t.Helper()
	msgs := make([]map[string]any, len(texts))
	for i := range texts {
		msgs[i] = map[string]any{"role": roles[i], "content": texts[i]}
	}
	body, err := json.Marshal(map[string]any{"model": "gpt-4o", "messages": msgs})
	require.NoError(t, err)
	return body
}

// revealHitAt is one AuditHit at a byte offset of the field text. The path is
// what ties the hit to its field: a hit whose path matches no field is never
// rendered.
func revealHitAt(path string, ruleID int64, offset, length int, level int16) AuditHit {
	return AuditHit{RuleID: ruleID, RuleName: "rule", Category: "pii",
		FieldPath: path, Action: ActionMask, DataLevel: level, Offset: offset, Length: length}
}

// revealJoined concatenates the segments of one field, which is what the console
// renders as the field's text.
func revealJoined(f RevealField) string {
	var b strings.Builder
	for _, seg := range f.Segments {
		b.WriteString(seg.Text)
	}
	return b.String()
}

// TestBuildRevealFieldsRebuildsTheFieldByteForByte: the segments are a partition
// of the field text, so joining them gives the text back exactly. The case mixes
// Chinese, an emoji and overlapping hits, which is where a rune-boundary or
// offset bug would show.
func TestBuildRevealFieldsRebuildsTheFieldByteForByte(t *testing.T) {
	text := "系统提示😀" + strings.Repeat("敏感内容", 10) + "尾部"
	body := revealChatBody(t, []string{"user"}, []string{text})
	// Two overlapping hits in the middle and one at the tail. Every offset is on
	// a rune boundary, so the expected slices are the offsets themselves.
	hits := []AuditHit{
		revealHitAt("messages.0.content", 1, 16, 12, 3),
		revealHitAt("messages.0.content", 2, 22, 12, 4),
		revealHitAt("messages.0.content", 3, len(text)-12, 12, 2),
	}

	got := BuildRevealFields("/v1/chat/completions", body, false, hits)
	require.Len(t, got, 1)
	require.Equal(t, "messages.0.content", got[0].FieldPath)
	require.Equal(t, "user", got[0].Role)
	require.False(t, got[0].Expired)
	require.Equal(t, len(text), got[0].ByteSize)
	require.Equal(t, 3, got[0].HitCount)
	require.NotEmpty(t, got[0].Segments)
	require.Equal(t, text, revealJoined(got[0]), "the segments are the field, byte for byte")
	require.True(t, utf8.ValidString(revealJoined(got[0])))

	// The overlapping pair merged into one highlight, so the field is
	// plain + hit + plain + hit.
	require.Len(t, got[0].Segments, 4)
	require.Nil(t, got[0].Segments[0].Hit)
	require.NotNil(t, got[0].Segments[1].Hit)
	require.Nil(t, got[0].Segments[2].Hit)
	require.NotNil(t, got[0].Segments[3].Hit)
	require.Equal(t, text[0:16], got[0].Segments[0].Text)
	require.Equal(t, text[16:34], got[0].Segments[1].Text)
	require.Equal(t, text[34:len(text)-12], got[0].Segments[2].Text)
	require.Equal(t, text[len(text)-12:], got[0].Segments[3].Text)
}

// TestBuildRevealFieldsSnapsToRuneBoundaries: the offsets are byte offsets, so a
// rule that matched a partial rune would cut one in half. Both bounds are snapped
// outwards, which keeps every segment valid UTF-8 and the join byte-identical.
func TestBuildRevealFieldsSnapsToRuneBoundaries(t *testing.T) {
	body := revealChatBody(t, []string{"user"}, []string{"敏感内容"})
	// One byte into the first rune, one byte short of the second.
	got := BuildRevealFields("/v1/chat/completions", body, false,
		[]AuditHit{revealHitAt("messages.0.content", 1, 1, 4, 3)})

	require.Len(t, got, 1)
	require.Equal(t, "敏感内容", revealJoined(got[0]))
	require.Len(t, got[0].Segments, 2)
	require.Equal(t, "敏感", got[0].Segments[0].Text, "both bounds snapped outwards")
	require.Equal(t, "内容", got[0].Segments[1].Text)
	require.True(t, utf8.ValidString(revealJoined(got[0])))
}

// TestBuildRevealFieldsMergesOverlappingHits: two overlapping hits become one
// highlight carrying the more severe rule, so the console never paints the same
// bytes twice.
func TestBuildRevealFieldsMergesOverlappingHits(t *testing.T) {
	body := revealChatBody(t, []string{"user"}, []string{"abcdefghij"})
	hits := []AuditHit{
		revealHitAt("messages.0.content", 7, 2, 4, 2), // bcde, level 2
		revealHitAt("messages.0.content", 9, 4, 4, 5), // efgh, level 5
	}

	got := BuildRevealFields("/v1/chat/completions", body, false, hits)
	require.Len(t, got, 1)
	require.Len(t, got[0].Segments, 3, "plain + one merged highlight + plain")
	require.Equal(t, "ab", got[0].Segments[0].Text)
	require.Equal(t, "cdefgh", got[0].Segments[1].Text, "the merged span covers the union")
	require.Equal(t, "ij", got[0].Segments[2].Text)
	require.NotNil(t, got[0].Segments[1].Hit)
	require.EqualValues(t, 9, got[0].Segments[1].Hit.RuleID, "the higher data level wins")
	require.EqualValues(t, 5, got[0].Segments[1].Hit.DataLevel)
	require.Equal(t, 2, got[0].HitCount, "both hits still count")
}

// TestBuildRevealFieldsBreaksATieOnTheRuleID: two rules at the same level must
// still produce one deterministic highlight, or the same row would render
// differently on two instances.
func TestBuildRevealFieldsBreaksATieOnTheRuleID(t *testing.T) {
	body := revealChatBody(t, []string{"user"}, []string{"abcdef"})
	hits := []AuditHit{
		revealHitAt("messages.0.content", 42, 1, 3, 3),
		revealHitAt("messages.0.content", 11, 2, 3, 3),
	}

	got := BuildRevealFields("/v1/chat/completions", body, false, hits)
	require.Len(t, got[0].Segments, 3)
	require.EqualValues(t, 11, got[0].Segments[1].Hit.RuleID, "the lower rule id wins the tie")
}

// TestBuildRevealFieldsDropsHitsOutsideTheField: a hit that does not fit the
// field text describes bytes the body does not carry, so it is dropped rather
// than clamped — a clamped highlight would claim the rule matched a fragment it
// never saw.
func TestBuildRevealFieldsDropsHitsOutsideTheField(t *testing.T) {
	body := revealChatBody(t, []string{"user"}, []string{"0123456789"})
	hits := []AuditHit{
		revealHitAt("messages.0.content", 1, -5, 3, 3),  // starts before the field
		revealHitAt("messages.0.content", 2, 5, 3, 3),   // inside: "567"
		revealHitAt("messages.0.content", 3, 8, 5, 3),   // runs past the end
		revealHitAt("messages.0.content", 4, 4, 0, 3),   // zero length
		revealHitAt("messages.0.content", 5, 100, 2, 3), // entirely past the end
	}

	got := BuildRevealFields("/v1/chat/completions", body, false, hits)
	require.Len(t, got, 1)
	var highlighted []string
	for _, seg := range got[0].Segments {
		if seg.Hit != nil {
			highlighted = append(highlighted, seg.Text)
		}
	}
	require.Equal(t, []string{"567"}, highlighted, "only the hit that fits is highlighted")
	require.Equal(t, "0123456789", revealJoined(got[0]))
}

// TestBuildRevealFieldsSkipsFieldsTheBodyDoesNotCarry: a hit whose path names no
// field of the body is skipped — the body no longer carries the text the rule
// matched, and rendering the hit against another field would be a lie.
func TestBuildRevealFieldsSkipsFieldsTheBodyDoesNotCarry(t *testing.T) {
	body := revealChatBody(t, []string{"user"}, []string{"hello"})
	hits := []AuditHit{
		revealHitAt("messages.9.content", 1, 0, 3, 3), // no such message
		revealHitAt("", 2, 0, 3, 3),                   // a pathless hit (moderation)
		revealHitAt("messages.0.content", 3, 0, 3, 3), // the one that fits
	}

	got := BuildRevealFields("/v1/chat/completions", body, false, hits)
	require.Len(t, got, 1)
	require.Equal(t, "messages.0.content", got[0].FieldPath)
	require.Equal(t, 1, got[0].HitCount, "the skipped hits are not counted on this field")
}

// TestBuildRevealFieldsAnswersNothingForAnUnparseableBody: a body the extractor
// cannot read yields no fields at all, so the caller falls back to the stored
// excerpt instead of rendering a guess.
func TestBuildRevealFieldsAnswersNothingForAnUnparseableBody(t *testing.T) {
	hits := []AuditHit{revealHitAt("messages.0.content", 1, 0, 3, 3)}
	for _, tc := range []struct {
		name string
		path string
		body []byte
	}{
		{"not json", "/v1/chat/completions", []byte("not json at all")},
		{"truncated json", "/v1/chat/completions", []byte(`{"messages":[{"role":"user","content":"hi"`)},
		{"unknown route", "/v1/unknown", revealChatBody(t, []string{"user"}, []string{"hello"})},
		{"empty body", "/v1/chat/completions", nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := BuildRevealFields(tc.path, tc.body, false, hits)
			require.NotNil(t, got, "an empty slice, never nil")
			require.Empty(t, got)
		})
	}
}

// TestBuildRevealFieldsPutsTheSystemPromptLast: the standing instruction is the
// least useful field in an incident review and the one a chat client resends on
// every turn, so it goes last while every other field keeps the order it was
// first hit in.
func TestBuildRevealFieldsPutsTheSystemPromptLast(t *testing.T) {
	body := revealChatBody(t,
		[]string{"system", "user", "assistant", "system", "tool"},
		[]string{"S0", "U1", "A2", "S3", "T4"})
	// The hits arrive in the order the fields were first hit in, which is what
	// the builder preserves.
	hits := []AuditHit{
		revealHitAt("messages.0.content", 1, 0, 1, 3),
		revealHitAt("messages.1.content", 2, 0, 1, 3),
		revealHitAt("messages.2.content", 3, 0, 1, 3),
		revealHitAt("messages.3.content", 4, 0, 1, 3),
		revealHitAt("messages.4.content", 5, 0, 1, 3),
	}

	got := BuildRevealFields("/v1/chat/completions", body, false, hits)
	paths := make([]string, 0, len(got))
	for _, f := range got {
		paths = append(paths, f.FieldPath)
	}
	require.Equal(t, []string{
		"messages.1.content",
		"messages.2.content",
		"messages.4.content",
		"messages.0.content",
		"messages.3.content",
	}, paths)
}

// TestBuildRevealFieldsCapsTheFieldCount: the audit row kept at most
// maxRevealFields hit fields, so the builder never renders more than that even
// when the body carries more.
func TestBuildRevealFieldsCapsTheFieldCount(t *testing.T) {
	const n = maxRevealFields + 5
	roles := make([]string, n)
	texts := make([]string, n)
	hits := make([]AuditHit, n)
	for i := range n {
		roles[i] = "user"
		texts[i] = fmt.Sprintf("text-%d", i)
		hits[i] = revealHitAt(fmt.Sprintf("messages.%d.content", i), int64(i+1), 0, 4, 3)
	}
	body := revealChatBody(t, roles, texts)

	got := BuildRevealFields("/v1/chat/completions", body, false, hits)
	require.Len(t, got, maxRevealFields)
	require.Equal(t, "messages.0.content", got[0].FieldPath, "the first hit fields are kept")
	require.Equal(t, fmt.Sprintf("messages.%d.content", maxRevealFields-1), got[maxRevealFields-1].FieldPath)
}

// TestBuildRevealFieldsPropagatesTruncation: a field is truncated when the body
// was cut by the request log or when the extractor capped the field itself, and
// the console must say so rather than present a prefix as the whole text.
func TestBuildRevealFieldsPropagatesTruncation(t *testing.T) {
	body := revealChatBody(t, []string{"user"}, []string{"hello"})
	hits := []AuditHit{revealHitAt("messages.0.content", 1, 0, 3, 3)}

	got := BuildRevealFields("/v1/chat/completions", body, false, hits)
	require.False(t, got[0].Truncated)

	got = BuildRevealFields("/v1/chat/completions", body, true, hits)
	require.True(t, got[0].Truncated, "a truncated body truncates every field it carries")
}

// TestBuildRevealFieldsReturnsEmptySegmentsForAnEmptyField: the console iterates
// Segments without a guard, so a field with no hits must carry an empty slice
// and not nil.
func TestBuildRevealFieldsReturnsEmptySegmentsForAnEmptyField(t *testing.T) {
	body := revealChatBody(t, []string{"user"}, []string{"hello"})
	// A hit that is dropped leaves the field with no spans at all.
	got := BuildRevealFields("/v1/chat/completions", body, false,
		[]AuditHit{revealHitAt("messages.0.content", 1, 100, 3, 3)})
	require.Len(t, got, 1)
	require.NotNil(t, got[0].Segments)
	require.Len(t, got[0].Segments, 1, "the whole field is one plain segment")
	require.Nil(t, got[0].Segments[0].Hit)
	require.Equal(t, "hello", got[0].Segments[0].Text)
}
