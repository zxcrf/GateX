package guard

import (
	"context"
	"sort"
	"time"
	"unicode/utf8"
)

// Categories the engine treats specially. They are the values the migration
// seeds; naming them here keeps the two in step.
const (
	categoryPII    = "pii"
	categorySecret = "secret"
)

const (
	// maxHitsPerEval caps the hits one evaluation returns. HitCount keeps the
	// true number, so a caller can tell "100 of 4000" from "100".
	maxHitsPerEval = 100
	// maxRegexMatchesPerRule caps one rule's matches on one text: a crafted
	// repetitive input must not turn a single regex into an allocation storm.
	maxRegexMatchesPerRule = 64
	// anchorWindowBytes is how far around an anchor prefix an anchored regex
	// may look. A pattern that needs more must be stored without an anchor.
	anchorWindowBytes = 256
)

// Start loads the first snapshot and starts the refresh loops. A nil Service is
// a no-op, like the other optional components of the module.
func (s *Service) Start(ctx context.Context) {
	if s == nil || s.rt == nil {
		return
	}
	s.rt.Start(ctx)
	if s.audit != nil {
		s.audit.Start(ctx)
	}
	if s.retention != nil {
		s.retention.Start(ctx)
	}
	// GATEX-HOOK: field cache
	if s.fc != nil {
		s.fc.Start(ctx)
	}
}

// Stop ends the refresh loops. A nil Service is a no-op.
func (s *Service) Stop(ctx context.Context) {
	if s == nil || s.rt == nil {
		return
	}
	// The audit worker drains before the runtime stops: the last rows are
	// written with the snapshot that produced them still in place.
	if s.audit != nil {
		s.audit.Stop(ctx)
	}
	if s.retention != nil {
		s.retention.Stop(ctx)
	}
	// GATEX-HOOK: field cache
	if s.fc != nil {
		s.fc.Stop()
	}
	if s.ownCacheRedis != nil {
		_ = s.ownCacheRedis.Close()
	}
	s.rt.Stop(ctx)
}

// Policy returns the policy the engine is currently serving and whether a
// snapshot is loaded at all. The gateway middleware reads it to skip the body
// entirely when the guard is switched off.
func (s *Service) Policy() (Policy, bool) {
	if s == nil || s.rt == nil {
		return Policy{}, false
	}
	snap := s.rt.Snapshot()
	if snap == nil {
		return Policy{}, false
	}
	return snap.Policy, true
}

// KeyPolicy returns the override of one API key, if any.
func (s *Service) KeyPolicy(apiKeyID int64) (KeyPolicy, bool) {
	if s == nil || s.rt == nil || apiKeyID <= 0 {
		return KeyPolicy{}, false
	}
	snap := s.rt.Snapshot()
	if snap == nil {
		return KeyPolicy{}, false
	}
	kp, ok := snap.KeyPolicies[apiKeyID]
	return kp, ok
}

// RuntimeStatus reports the engine's observable state.
func (s *Service) RuntimeStatus() RuntimeStatus {
	if s == nil || s.rt == nil {
		return RuntimeStatus{}
	}
	st := s.rt.Status()
	if s.audit != nil {
		queued, dropped, flushed, failed := s.audit.Stats()
		// In flight, not accepted-since-start: the field is a gauge.
		st.AuditQueueLen = int(queued - flushed - failed)
		st.AuditDroppedTotal = dropped
		st.AuditFlushedTotal = flushed
		st.AuditErrorsTotal = failed
	}
	// GATEX-HOOK: field cache
	if s.fc != nil {
		stats := s.fc.Stats()
		st.CacheL1Hits = stats.L1Hits
		st.CacheL2Hits = stats.L2Hits
		st.CacheMisses = stats.Misses
		st.CacheRedisErrors = stats.RedisErrors
	}
	return st
}

// DryRun evaluates against the live snapshot without writing anything. It runs
// even when the policy is switched off, so an administrator can rehearse a rule
// set before enabling it.
func (s *Service) DryRun(ctx context.Context, in EvalInput) (EvalResult, error) {
	in.IgnoreEnabled = true
	return s.Evaluate(ctx, in)
}

// Evaluate runs the engine over one input.
//
// The order below is the contract, not an implementation detail: the master
// switch, then the key exemption, then detection, then the category filter,
// then grading, then arbitration, then masking, then the shadow downgrade.
func (s *Service) Evaluate(ctx context.Context, in EvalInput) (EvalResult, error) {
	if s == nil || s.rt == nil {
		return EvalResult{}, ErrEngineNotReady
	}
	started := time.Now()
	snap := s.rt.Snapshot()
	if snap == nil {
		// No snapshot has ever loaded. The cold-start mode decides: open lets
		// the request through (and the status endpoint reports not-ready),
		// closed refuses it.
		if s.rt.opt.ColdStartFailMode == FailModeClosed {
			return EvalResult{}, ErrEngineNotReady
		}
		return EvalResult{FinalAction: ActionAllow, DataLevel: 1,
			LatencyUS: time.Since(started).Microseconds()}, nil
	}

	res := EvalResult{
		FinalAction:     ActionAllow,
		DataLevel:       1,
		SnapshotVersion: snap.Rules.SnapshotVersion,
		PolicyVersion:   snap.Policy.PolicyVersion,
	}

	// 1. Master switch.
	if !snap.Policy.Enabled && !in.IgnoreEnabled {
		res.LatencyUS = time.Since(started).Microseconds()
		return res, nil
	}

	// 2. Key exemption.
	kp, hasKP := snap.KeyPolicies[in.APIKeyID]
	if hasKP && kp.ExemptMode == ExemptModeFullBypass {
		res.DataLevel = kp.DefaultDataLevel
		if res.DataLevel < 1 {
			res.DataLevel = 1
		}
		res.ExemptApplied = ExemptModeFullBypass
		res.LatencyUS = time.Since(started).Microseconds()
		return res, nil
	}

	// 3. Detection. A cancelled caller gets the hits collected so far rather
	// than a full scan it will discard.
	if err := ctx.Err(); err != nil {
		return EvalResult{}, err
	}
	hits := detectAll(snap, in.Text)

	// 4. Category exemption. It drops text hits only: the key's own default
	// level, the header level and an attachment still grade the request.
	if hasKP && kp.ExemptMode == ExemptModeCategoryExempt && len(kp.ExemptCategories) > 0 {
		hits = dropCategories(hits, kp.ExemptCategories)
	}

	// 5. Grading: the maximum of every source.
	attachmentHit := attachmentMatched(snap, in)
	level := gradeLevel(snap, hits, hasKP, kp, in, attachmentHit)

	// 6. Arbitration: the most severe action wins.
	final := ActionAllow
	for _, h := range hits {
		final = maxAction(final, h.Action)
	}
	if attachmentHit {
		final = maxAction(final, snap.Policy.Attachment.Action)
	}
	sensitive := level >= snap.Policy.SensitiveLevelThreshold || attachmentHit
	if sensitive {
		final = maxAction(final, snap.Policy.SensitiveDefaultAction)
	}

	// 7. Masking. A blocked request is not rewritten, and a shadow-only key
	// must not see its text changed.
	masked, maskedText := false, ""
	if final != ActionBlock && (!hasKP || kp.ExemptMode != ExemptModeShadowOnly) {
		if resolved := ResolveSpans(maskSpansFor(in.Text, hits)); len(resolved) > 0 {
			// ResolveSpans drops the empty spans a zero-width regex match
			// produces, so Masked only ever means "the text really changed".
			maskedText = maskText(in.Text, resolved)
			masked = true
		}
	}
	if masked && snap.Policy.RecalculateLevelAfterMask {
		level, sensitive, final = regradeAfterMask(snap, hits, hasKP, kp, in, attachmentHit, final)
	}

	// 8. Shadow downgrade: keep the evidence, change nothing.
	if hasKP && kp.ExemptMode == ExemptModeShadowOnly && final != ActionAllow {
		final = ActionShadow
		masked, maskedText = false, ""
		res.ExemptApplied = ExemptModeShadowOnly
	}

	res.FinalAction = final
	res.DataLevel = level
	res.SensitiveContent = sensitive
	res.AttachmentHit = attachmentHit
	res.Masked = masked
	res.MaskedText = maskedText
	res.HitCount = len(hits)
	res.Hits = capHits(hits)
	res.LatencyUS = time.Since(started).Microseconds()
	return res, nil
}

// detectAll runs the four recognisers and returns the hits ordered by offset.
func detectAll(snap *CompiledSnapshot, text string) []MatchHit {
	if text == "" {
		return nil
	}
	var hits []MatchHit
	hits = append(hits, keywordHits(snap, text)...)
	hits = append(hits, builtinHits(snap, text)...)
	hits = append(hits, regexHits(snap, text)...)
	sort.SliceStable(hits, func(i, j int) bool {
		if hits[i].Offset != hits[j].Offset {
			return hits[i].Offset < hits[j].Offset
		}
		return hits[i].RuleID < hits[j].RuleID
	})
	return hits
}

// keywordHits scans the normalised text with the keyword/whitelist automaton,
// applies the word-boundary rule and then the whitelist covering suppression.
func keywordHits(snap *CompiledSnapshot, text string) []MatchHit {
	rs := snap.Rules
	if rs.NormAC == nil || len(rs.Keywords) == 0 {
		return nil
	}
	norm := Normalize(text)
	if len(norm.Runes) == 0 {
		return nil
	}

	type rawHit struct {
		rule       Rule
		start, end int // rune indices into norm.Runes
	}
	var (
		raw       []rawHit
		whitelist [][2]int // byte ranges in the original text
	)
	rs.NormAC.Scan(norm.Runes, func(kind acOutputKind, idx uint32, start, end int) {
		switch kind {
		case acOutWhitelist:
			if int(idx) >= len(rs.Whitelists) {
				return
			}
			// The whitelist answers to the same boundary rule as the keyword it
			// suppresses: a word-boundary whitelist must not silently cover a
			// substring hit, or it would suppress more than it was asked to.
			if effectiveMode(rs.Whitelists[idx]) == MatchModeWordBoundary &&
				!boundaryOK(norm.Runes, start, end) {
				return
			}
			whitelist = append(whitelist, [2]int{
				int(norm.OrigStart[start]),
				int(norm.OrigEnd[end-1]),
			})
		case acOutKeyword:
			if int(idx) >= len(rs.Keywords) {
				return
			}
			raw = append(raw, rawHit{rule: rs.Keywords[idx], start: start, end: end})
		}
	})
	if len(raw) == 0 {
		return nil
	}

	out := make([]MatchHit, 0, len(raw))
	for _, h := range raw {
		switch effectiveMode(h.rule) {
		case MatchModeWordBoundary:
			if !boundaryOK(norm.Runes, h.start, h.end) {
				continue
			}
		}
		start := int(norm.OrigStart[h.start])
		end := int(norm.OrigEnd[h.end-1])
		if coveredByWhitelist(whitelist, start, end) {
			continue
		}
		out = append(out, hitFromRule(h.rule, text, start, end))
	}
	return out
}

// builtinHits runs the recognisers over the original text. The codes are
// visited in a fixed order so two runs over the same input agree.
func builtinHits(snap *CompiledSnapshot, text string) []MatchHit {
	rs := snap.Rules
	if len(rs.Builtins) == 0 {
		return nil
	}
	codes := make([]string, 0, len(rs.Builtins))
	for code := range rs.Builtins {
		codes = append(codes, string(code))
	}
	sort.Strings(codes)

	var out []MatchHit
	for _, raw := range codes {
		code := DetectorCode(raw)
		rule := rs.Builtins[code]
		if !rule.Enabled {
			continue
		}
		// pii_enabled is the master switch for the PII recognisers; the secret
		// ones answer to their own rule only.
		if !snap.Policy.PIIEnabled && rule.Category == categoryPII {
			continue
		}
		for _, sp := range detectBuiltin(code, text) {
			out = append(out, hitFromRule(rule, text, sp.Start, sp.End))
		}
	}
	return out
}

// regexHits runs the anchored rules over a window around each anchor and the
// free rules over the whole text.
func regexHits(snap *CompiledSnapshot, text string) []MatchHit {
	rs := snap.Rules
	var out []MatchHit

	if rs.AnchorAC != nil && len(rs.AnchoredRegexes) > 0 {
		runes := []rune(text)
		offsets := runeByteOffsets(text)
		// One quota per rule for the whole text, not per window: an anchor that
		// repeats must not multiply the cap by the number of occurrences.
		used := make([]int, len(rs.AnchoredRegexes))
		rs.AnchorAC.Scan(runes, func(kind acOutputKind, idx uint32, start, end int) {
			if kind != acOutRegexAnchor || int(idx) >= len(rs.AnchoredRegexes) {
				return
			}
			remaining := maxRegexMatchesPerRule - used[idx]
			if remaining <= 0 {
				return
			}
			c := rs.AnchoredRegexes[idx]
			aStart, aEnd := int(offsets[start]), int(offsets[end])
			lo := snapDown(text, aStart-anchorWindowBytes)
			hi := snapUp(text, aEnd+anchorWindowBytes)
			found := c.findAll(text[lo:hi], remaining)
			used[idx] += len(found)
			for _, m := range found {
				out = append(out, hitFromRule(c.rule, text, lo+m[0], lo+m[1]))
			}
		})
	}

	for _, c := range rs.FreeRegexes {
		for _, m := range c.findAll(text, maxRegexMatchesPerRule) {
			out = append(out, hitFromRule(c.rule, text, m[0], m[1]))
		}
	}
	return dedupeHits(out)
}

// dedupeHits drops the repeats an overlapping anchor window can produce.
func dedupeHits(hits []MatchHit) []MatchHit {
	if len(hits) < 2 {
		return hits
	}
	seen := make(map[[3]int64]struct{}, len(hits))
	out := hits[:0]
	for _, h := range hits {
		k := [3]int64{h.RuleID, int64(h.Offset), int64(h.Length)}
		if _, ok := seen[k]; ok {
			continue
		}
		seen[k] = struct{}{}
		out = append(out, h)
	}
	return out
}

// hitFromRule builds one hit. The preview is always masked.
func hitFromRule(r Rule, text string, start, end int) MatchHit {
	return MatchHit{
		RuleID:          r.ID,
		RuleType:        r.RuleType,
		RuleName:        r.Name,
		Category:        r.Category,
		DetectorCode:    string(r.DetectorCode),
		Action:          r.Action,
		MaskStyle:       r.MaskStyle,
		MaskReplacement: r.MaskReplacement,
		DataLevel:       r.DataLevel,
		Priority:        r.Priority,
		Offset:          start,
		Length:          end - start,
		Preview:         previewFor(r, text, start, end),
	}
}

// previewFor never returns plaintext for a secret or for a rule that does not
// mask: the console and the audit trail both show this string.
func previewFor(r Rule, text string, start, end int) string {
	if r.Category == categorySecret || r.Action != ActionMask {
		return "[REDACTED]"
	}
	return previewOf(text, start, end, r.MaskStyle, r.MaskReplacement)
}

// attachmentMatched reports whether the policy recognises any attachment.
func attachmentMatched(snap *CompiledSnapshot, in EvalInput) bool {
	if !snap.Policy.AttachmentEnabled || len(in.Attachments) == 0 {
		return false
	}
	return matchAttachment(snap.Policy.Attachment, in.Attachments)
}

// gradeLevel merges every grading source into one 1..7 level.
func gradeLevel(snap *CompiledSnapshot, hits []MatchHit, hasKP bool, kp KeyPolicy, in EvalInput, attachmentHit bool) int16 {
	level := int16(1)
	if hasKP && kp.DefaultDataLevel > level {
		level = kp.DefaultDataLevel
	}
	if snap.Policy.HeaderLevelEnabled && in.HeaderLevel >= 1 && in.HeaderLevel <= 7 && in.HeaderLevel > level {
		level = in.HeaderLevel
	}
	for _, h := range hits {
		if h.DataLevel > level {
			level = h.DataLevel
		}
	}
	if attachmentHit && snap.Policy.Attachment.DataLevel > level {
		level = snap.Policy.Attachment.DataLevel
	}
	return level
}

// regradeAfterMask recomputes the verdict from what is still visible.
//
// Only a full replacement stops a hit from leaking. keep_3_4, keep_last_4 and
// keep_domain leave part of the value in place — a phone number masked as
// 138****5678 still carries seven of its eleven digits — so those hits keep
// grading the request. Dropping them would downgrade a routing decision to
// level 1 and send the readable remainder to the public model.
//
// Masking itself stays as the floor, because the text was already rewritten.
func regradeAfterMask(snap *CompiledSnapshot, hits []MatchHit, hasKP bool, kp KeyPolicy, in EvalInput, attachmentHit bool, current Action) (int16, bool, Action) {
	level := int16(1)
	if hasKP && kp.DefaultDataLevel > level {
		level = kp.DefaultDataLevel
	}
	if snap.Policy.HeaderLevelEnabled && in.HeaderLevel >= 1 && in.HeaderLevel <= 7 && in.HeaderLevel > level {
		level = in.HeaderLevel
	}
	final := ActionAllow
	for _, h := range hits {
		if h.Action == ActionMask && h.MaskStyle == MaskStyleReplace {
			continue
		}
		if h.DataLevel > level {
			level = h.DataLevel
		}
		final = maxAction(final, h.Action)
	}
	if attachmentHit {
		if snap.Policy.Attachment.DataLevel > level {
			level = snap.Policy.Attachment.DataLevel
		}
		final = maxAction(final, snap.Policy.Attachment.Action)
	}
	sensitive := level >= snap.Policy.SensitiveLevelThreshold || attachmentHit
	if sensitive {
		final = maxAction(final, snap.Policy.SensitiveDefaultAction)
	}
	return level, sensitive, maxAction(final, ActionMask)
}

// maskSpansFor turns the masking hits into spans.
//
// The bounds are snapped outwards to rune boundaries: keyword and builtin hits
// already sit on one (they come from OrigStart/OrigEnd), but a user expression
// can match a partial rune, and cutting there would leave invalid UTF-8.
func maskSpansFor(text string, hits []MatchHit) []maskSpan {
	var spans []maskSpan
	for _, h := range hits {
		if h.Action != ActionMask {
			continue
		}
		spans = append(spans, maskSpan{
			Start:       snapDown(text, h.Offset),
			End:         snapUp(text, h.Offset+h.Length),
			Severity:    ActionSeverity(h.Action),
			Priority:    int(h.Priority),
			Style:       h.MaskStyle,
			Replacement: h.MaskReplacement,
		})
	}
	return spans
}

// capHits keeps the first maxHitsPerEval hits, already ordered by offset.
func capHits(hits []MatchHit) []MatchHit {
	if len(hits) > maxHitsPerEval {
		return hits[:maxHitsPerEval]
	}
	return hits
}

// dropCategories removes the hits whose category the key is exempt from.
func dropCategories(hits []MatchHit, exempt []string) []MatchHit {
	if len(hits) == 0 {
		return hits
	}
	set := make(map[string]struct{}, len(exempt))
	for _, c := range exempt {
		set[c] = struct{}{}
	}
	out := hits[:0]
	for _, h := range hits {
		if _, ok := set[h.Category]; ok {
			continue
		}
		out = append(out, h)
	}
	return out
}

// maxAction returns the more severe of two actions.
func maxAction(a, b Action) Action {
	if ActionSeverity(b) > ActionSeverity(a) {
		return b
	}
	return a
}

// effectiveMode resolves MatchModeAuto: a pattern made only of ASCII word
// characters, spaces and hyphens is matched on word boundaries (so "api" does
// not fire inside "rapid"); anything with CJK or punctuation is a substring.
func effectiveMode(r Rule) MatchMode {
	if r.MatchMode != MatchModeAuto {
		return r.MatchMode
	}
	return autoMode(r.Pattern)
}

func autoMode(pattern string) MatchMode {
	for _, r := range pattern {
		if r > 0x7F {
			return MatchModeSubstring
		}
		switch {
		case r >= 'a' && r <= 'z', r >= '0' && r <= '9', r == '_', r == ' ', r == '-':
		default:
			return MatchModeSubstring
		}
	}
	return MatchModeWordBoundary
}

// boundaryOK reports whether neither neighbour of the match is an ASCII word
// character.
func boundaryOK(runes []rune, start, end int) bool {
	if start > 0 && isASCIIWord(runes[start-1]) {
		return false
	}
	if end < len(runes) && isASCIIWord(runes[end]) {
		return false
	}
	return true
}

func isASCIIWord(r rune) bool {
	return r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '_'
}

// coveredByWhitelist reports whether a keyword hit sits inside a whitelist hit.
func coveredByWhitelist(whitelist [][2]int, start, end int) bool {
	for _, w := range whitelist {
		if w[0] <= start && end <= w[1] {
			return true
		}
	}
	return false
}

// runeByteOffsets maps rune index to byte offset; the last entry is len(text).
// uint32 halves the table: the engine caps a single text far below 4 GiB.
func runeByteOffsets(text string) []uint32 {
	out := make([]uint32, 0, len(text)+1)
	for i := range text {
		out = append(out, uint32(i))
	}
	return append(out, uint32(len(text)))
}

// snapDown moves i back to the nearest rune start.
func snapDown(text string, i int) int {
	if i <= 0 {
		return 0
	}
	if i >= len(text) {
		return len(text)
	}
	for i > 0 && !utf8.RuneStart(text[i]) {
		i--
	}
	return i
}

// snapUp moves i forward to the nearest rune start.
func snapUp(text string, i int) int {
	if i <= 0 {
		return 0
	}
	if i >= len(text) {
		return len(text)
	}
	for i < len(text) && !utf8.RuneStart(text[i]) {
		i++
	}
	return i
}

// SetSnapshotForTest installs a snapshot without a database.
//
// It is exported because the gateway middleware lives in package gatex and its
// tests need a loaded engine; a test-only file cannot export across packages.
// Production code never calls it.
func (s *Service) SetSnapshotForTest(snap *CompiledSnapshot) {
	if s == nil || s.rt == nil {
		return
	}
	s.rt.snap.Store(snap)
}
