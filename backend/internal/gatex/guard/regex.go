package guard

import (
	"fmt"
	"regexp"
)

// compiledRegex is one enabled regex rule, compiled once per snapshot.
type compiledRegex struct {
	rule Rule
	re   *regexp.Regexp
}

// compileRegexes compiles the enabled regex rules. A rule whose pattern does
// not compile is reported and skipped: one bad row must not block the snapshot.
//
// The rules are split by anchor prefix because the two groups cost very
// different amounts. An anchored rule only ever runs over the window that
// follows its prefix, while a free rule forces a scan of the whole text; the
// engine budgets the second group separately (see MaxUnanchoredRegex).
//
// The anchor window itself is the caller's job: this file only compiles and
// matches, and findAll always runs over the text it is handed. Slicing the
// window here would hide the offset arithmetic that the engine has to undo
// anyway to report byte offsets into the original text.
func compileRegexes(rules []Rule) (anchored, free []compiledRegex, errs []error) {
	for _, r := range rules {
		if r.RuleType != RuleTypeRegex || !r.Enabled {
			continue
		}
		re, err := regexp.Compile(r.Pattern)
		if err != nil {
			// The pattern is kept in the message: an operator has to be able to
			// find the offending row from the snapshot build log alone.
			errs = append(errs, fmt.Errorf("guard: rule %d (%s): %w: %v", r.ID, r.Name, ErrInvalidRegex, err))
			continue
		}
		c := compiledRegex{rule: r, re: re}
		if r.AnchorPrefix != "" {
			anchored = append(anchored, c)
		} else {
			free = append(free, c)
		}
	}
	return anchored, free, errs
}

// findAll returns byte ranges in text, capped at limit.
//
// A non-positive limit means no cap, which is regexp's own convention. The
// ranges are byte offsets into text, so a caller that matched a window must add
// the window's start to get offsets into the original request.
func (c compiledRegex) findAll(text string, limit int) [][2]int {
	if c.re == nil || text == "" {
		return nil
	}
	idx := c.re.FindAllStringIndex(text, limit)
	if len(idx) == 0 {
		return nil
	}
	out := make([][2]int, len(idx))
	for i, m := range idx {
		out[i] = [2]int{m[0], m[1]}
	}
	return out
}
