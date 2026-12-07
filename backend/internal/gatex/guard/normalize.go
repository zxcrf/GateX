package guard

import (
	"unicode"
	"unicode/utf8"
)

// NormalizedText is the text the AC automaton scans, plus the map back to the
// original bytes so a hit can be masked in place.
//
// The engine never re-encodes the request text: it scans Runes and translates a
// hit back through OrigStart/OrigEnd. That is what lets a masked request keep
// every byte the guard did not touch, including the original casing.
type NormalizedText struct {
	Runes     []rune
	OrigStart []uint32
	OrigEnd   []uint32
}

// normalizeCapHint bounds the pre-allocation. Rune count is at most len(text)
// (pure ASCII) and at least len(text)/4, so reserving len(text) runes would cost
// 12 bytes per input byte on a large prompt. Past the hint the slices grow
// geometrically instead, which wastes at most 2x.
const normalizeCapHint = 1024

// Normalize folds text into the form the automaton matches against.
//
// The three transforms exist for one reason: an attacker who can spell a
// sensitive word differently must not slip past a word list. Zero-width
// characters are dropped, full-width forms are folded to ASCII and everything is
// lower-cased, so "ｓｅｃｒｅｔ", "sec\u200bret" and "SECRET" all reach the
// automaton as "secret".
//
// OrigStart[i] and OrigEnd[i] are the byte range [start, end) of Runes[i] in the
// original string. A hit on the rune range [rStart, rEnd) therefore covers the
// original bytes [OrigStart[rStart], OrigEnd[rEnd-1]). Any zero-width characters
// skipped between those two ends fall inside that range and are masked along
// with the word: leaving them behind would let the masked text be re-assembled
// into the original word.
//
// The offsets are uint32, so a single text must stay below 4 GiB. The engine
// caps the input far below that (ErrModerationInputTooLarge).
func Normalize(text string) NormalizedText {
	hint := len(text)
	if hint > normalizeCapHint {
		hint = normalizeCapHint
	}
	out := NormalizedText{
		Runes:     make([]rune, 0, hint),
		OrigStart: make([]uint32, 0, hint),
		OrigEnd:   make([]uint32, 0, hint),
	}
	// One pass over the original bytes: every rune is decoded exactly once and
	// its byte range is recorded before any transform can change its width.
	for i := 0; i < len(text); {
		r, size := utf8.DecodeRuneInString(text[i:])
		start := i
		i += size
		if isInvisible(r) {
			continue
		}
		switch {
		case r >= '\uFF01' && r <= '\uFF5E':
			// Full-width ASCII variants sit exactly 0xFEE0 above their
			// half-width counterparts.
			r -= 0xFEE0
		case r == '\u3000':
			r = ' '
		}
		out.Runes = append(out.Runes, unicode.ToLower(r))
		out.OrigStart = append(out.OrigStart, uint32(start))
		out.OrigEnd = append(out.OrigEnd, uint32(i))
	}
	return out
}

// isInvisible reports whether r is a zero-width or formatting character that
// carries no meaning for matching. Attackers insert these between the letters of
// a word to defeat a plain substring search, so the normaliser drops them.
func isInvisible(r rune) bool {
	switch {
	case r >= '\u200B' && r <= '\u200F': // ZWSP, ZWNJ, ZWJ, LRM, RLM
		return true
	case r >= '\u202A' && r <= '\u202E': // bidi embedding and override
		return true
	case r >= '\u2060' && r <= '\u206F': // word joiner, invisible operators, bidi isolates
		return true
	case r == '\uFEFF': // zero-width no-break space / BOM
		return true
	case r == '\u00AD': // soft hyphen
		return true
	}
	return false
}
