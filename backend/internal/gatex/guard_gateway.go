package gatex

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"log/slog"
	"net/http"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/Wei-Shaw/sub2api/internal/gatex/guard"
	"github.com/Wei-Shaw/sub2api/internal/pkg/ctxkey"
	"github.com/Wei-Shaw/sub2api/internal/pkg/httputil"
	"github.com/Wei-Shaw/sub2api/internal/pkg/requestmodel"
	servermiddleware "github.com/Wei-Shaw/sub2api/internal/server/middleware"
	"github.com/Wei-Shaw/sub2api/internal/service"
)

// securityGuard wraps the first shared middleware of every gateway chain.
//
// The guard runs BEFORE inner, not after: inner is
// RejectConflictingRequestFields, which calls c.Next() on its way out, so any
// code placed after inner(c) would run once the handler had already answered.
// The conflict check therefore runs second; a body that declares a field twice
// is still rejected, it just costs one extra parse.
func (m *Module) securityGuard(inner gin.HandlerFunc) gin.HandlerFunc {
	return func(c *gin.Context) {
		if !m.guardAllows(c) {
			return
		}
		inner(c)
	}
}

// guardAllows runs the inbound guard and reports whether the request may
// continue. It aborts the context itself when it refuses.
func (m *Module) guardAllows(c *gin.Context) bool {
	svc := m.Guard
	if svc == nil || c.Request == nil {
		return true
	}
	// Only POSTs are inspected. GET and WebSocket upgrades pass through
	// untouched.
	if c.Request.Method != http.MethodPost {
		return true
	}
	// The Content-Type is NOT a reason to skip: the gateway parses these routes
	// as JSON whatever the header says (openai_chat_completions.go validates the
	// body with gjson and never looks at the header), so trusting it would be a
	// one-header bypass — "Content-Type: text/plain" with a JSON body would skip
	// every check while the prompt still reached the model. A body that really is
	// a file upload needs no special case either: the extractor rejects it with
	// gjson.ValidBytes and the request passes through untouched. The only thing
	// worth skipping here is a route the extractor does not know.
	if !guard.IsGuardRoute(c.Request.URL.Path) {
		return true
	}

	policy, loaded := svc.Policy()
	if !loaded {
		// No snapshot yet. Evaluate decides: fail_open lets the request through,
		// fail_closed refuses it with ErrEngineNotReady.
		if _, err := svc.Evaluate(c.Request.Context(), guard.EvalInput{}); err != nil {
			return m.refuseEngineNotReady(c, err)
		}
		return true
	}
	// The master switch is off: no body read at all.
	if !policy.Enabled {
		return true
	}

	// Every gateway chain runs apiKeyAuth before this middleware, so the branch
	// is defensive: without a key there is nothing to grade against.
	apiKey, ok := servermiddleware.GetAPIKeyFromContext(c)
	if !ok || apiKey == nil {
		return true
	}
	// A fully exempt key costs no body read either. Its default level still
	// grades the request, so the compliance context is set when it is above 1.
	if kp, ok := svc.KeyPolicy(apiKey.ID); ok && kp.ExemptMode == guard.ExemptModeFullBypass {
		if kp.DefaultDataLevel > 1 {
			m.setCompliance(c, kp.DefaultDataLevel, false)
		}
		return true
	}

	body, err := httputil.ReadRequestBodyWithPrealloc(c.Request)
	if err != nil {
		if servermiddleware.RejectRequestBodyReadError(c, "gatex.security_guard", err) {
			return false
		}
		servermiddleware.AbortWithRequestBodyReadFailure(c, "gatex.security_guard", err)
		return false
	}
	// A UTF-8 BOM is not part of the JSON document. gjson rejects a body that
	// starts with one, so without this the guard would pass the request through
	// uninspected while the gateway's own parser — which strips the BOM, see
	// request_field_conflict.go — still read the prompt. Same rule, same place.
	if doc := requestmodel.TrimUTF8BOM(body); len(doc) != len(body) && requestmodel.LooksLikeJSON(doc) {
		body = doc
	}
	// Whatever happens next, the body must be readable again by the handlers.
	// The closure is deliberate: a plain defer would capture the slice as it is
	// now, and the rewrite below would be undone on the way out.
	defer func() { requestmodel.ResetRequestBody(c.Request, body) }()

	ex, ok := guard.ExtractRequest(c.Request.URL.Path, body)
	if !ok {
		// Not JSON, or a route the extractor does not know: pass it through.
		return true
	}

	headerLevel := int16(0)
	if policy.HeaderLevelEnabled {
		headerLevel = parseHeaderLevel(c.GetHeader(policy.HeaderLevelName))
	}

	verdicts, agg, err := m.evaluateFields(c.Request.Context(), svc, ex, apiKey.ID, headerLevel)
	if err != nil {
		return m.refuseEngineNotReady(c, err)
	}
	// One Decision, built once. The request log's verdict and the audit row's
	// decision_json are both derived from it, so the ES summary and the PG
	// document cannot drift: a field added to one is added to the other by
	// construction, not by a second read of the EvalResult.
	decision := guard.NewDecision(agg, headerLevel, policy.AuditExcerptMode)
	// The request log reads this to decide whether the request must be recorded
	// even when capture_errors is off: anything that changed the request or hit a
	// rule is always worth a log line.
	c.Request = c.Request.WithContext(context.WithValue(c.Request.Context(),
		ctxkey.GuardVerdictKey, guardVerdictOf(decision)))
	if agg.FinalAction == guard.ActionBlock {
		m.recordAudit(c, apiKey, ex, verdicts, agg, body, decision)
		service.MarkOpsClientBusinessLimited(c, service.OpsClientBusinessLimitedReasonLocalPolicyDenied)
		writeGuardBlock(c, policy, ex.Protocol)
		c.Abort()
		return false
	}

	// A raw_excerpt deployment keeps the request text in its audit row, and the
	// rewrite below replaces that text in place. The defer above captures the
	// variable, not a snapshot, so it writes the masked body back; the original
	// slice has to be stashed here or the excerpt would carry the masked text.
	if decision.ExcerptMode == string(guard.ExcerptRawExcerpt) {
		c.Request = c.Request.WithContext(context.WithValue(c.Request.Context(),
			ctxkey.GuardRawBodyKey, body))
	}
	if rewritten, ok := rewriteMasked(body, verdicts); ok {
		body = rewritten
		requestmodel.ResetRequestBody(c.Request, body)
	}

	// The schedulers read this to drop accounts that cannot serve the request.
	if agg.DataLevel > 1 || agg.FinalAction == guard.ActionHardFilter {
		m.setCompliance(c, agg.DataLevel, agg.FinalAction == guard.ActionHardFilter)
	}

	m.recordAudit(c, apiKey, ex, verdicts, agg, body, decision)

	// A request that was hit or disposed of leaves a trace in the response
	// headers, so a caller can tell it was masked, downgraded or routed without
	// reading the audit table. A clean pass writes nothing: two meaningless
	// headers on every normal request would be noise.
	if agg.FinalAction != guard.ActionAllow || agg.HitCount > 0 || agg.AttachmentHit {
		c.Header("X-Gatex-Guard-Action", string(agg.FinalAction))
		c.Header("X-Gatex-Guard-Data-Level", strconv.Itoa(int(agg.DataLevel)))
	}
	return true
}

// fieldVerdict is one field's result, kept so the masked text can be written
// back to the path it came from.
type fieldVerdict struct {
	path string
	res  guard.EvalResult
	// truncated marks a field the engine only saw a prefix of. Its MaskedText
	// covers that prefix, so writing it back would replace the whole field with
	// a shortened copy and silently drop the tail.
	truncated bool
	// scannedLen is how many bytes of the field the engine actually graded: the
	// request-level scan budget may have cut it short, and a field the cache
	// already proved clean is graded with an empty text, so this is 0.
	scannedLen int
}

// GATEX-HOOK: field cache
// evaluateFields runs the engine over every extracted field and merges the
// verdicts. It stops at the first block: nothing after it would change the
// outcome, and no rewrite may happen once the request is refused.
//
// GATEX-HOOK: field cache
// A field a previous request already proved clean is not scanned again. It is
// still evaluated with an empty text, because the request-level grade — the
// header level, the key's default level, the attachments — is decided per
// request and must not be lost when every field comes from the cache.
func (m *Module) evaluateFields(ctx context.Context, svc *guard.Service, ex guard.ExtractedRequest, apiKeyID int64, headerLevel int16) ([]fieldVerdict, guard.EvalResult, error) {
	verdicts := make([]fieldVerdict, 0, len(ex.Fields))
	results := make([]guard.EvalResult, 0, len(ex.Fields))

	// GATEX-HOOK: field cache
	snapVer, policyVer := svc.Versions()
	fc := svc.FieldCache()
	var clean []bool
	// A zero snapshot version means the engine has not loaded a rule set yet:
	// its verdicts are the cold-start fail-open answer, not a grade. Caching
	// them would mark text clean that no rule ever saw.
	if fc != nil && len(ex.Fields) > 0 && snapVer > 0 {
		texts := make([]string, len(ex.Fields))
		for i, f := range ex.Fields {
			texts[i] = f.Text
		}
		clean = fc.CheckClean(ctx, snapVer, policyVer, texts)
	}
	// A key with an exemption grades the same text differently from a plain
	// key: category_exempt drops the hits, shadow_only downgrades them. Writing
	// its clean verdict to the shared cache would hand that exemption to every
	// other key that sends the same text, so such a key never writes back.
	cacheable := fc != nil && !guardKeyExempt(svc, apiKeyID)
	markClean := make([]string, 0, len(ex.Fields))
	scannedBytes := 0
	budgetExhausted := false
	// The warning has to survive the block short-circuit below, so it runs on
	// the way out rather than at the end of the happy path.
	defer func() {
		if !budgetExhausted {
			return
		}
		log := m.log
		if log == nil {
			log = slog.Default()
		}
		log.Warn("gatex: guard scan budget exhausted; the tail of the request was not scanned",
			"fields", len(ex.Fields), "scanned_bytes", scannedBytes)
	}()

	for i, f := range ex.Fields {
		hit := i < len(clean) && clean[i]
		text := f.Text
		truncated := f.Truncated
		switch {
		case hit:
			// The text is already known clean; only the request-level context
			// is left to grade.
			text = ""
		case scannedBytes+len(text) > guard.MaxScanBytes:
			text = guard.TruncateAtRune(text, guard.MaxScanBytes-scannedBytes)
			truncated = true
			budgetExhausted = true
		}
		if !hit {
			// Only a field that was really scanned spends the budget.
			scannedBytes += len(text)
		}

		in := guard.EvalInput{
			Text:        text,
			APIKeyID:    apiKeyID,
			HeaderLevel: headerLevel,
		}
		// The attachments ride along with the first field only, so an attachment
		// hit is counted once instead of once per field.
		if i == 0 {
			in.Attachments = ex.Attachments
		}
		res, err := svc.Evaluate(ctx, in)
		if err != nil {
			// The engine is not ready. A half-evaluated request must not be
			// forwarded, and the caller answers 503 rather than a block.
			return nil, guard.EvalResult{}, err
		}
		// The cache lookup and the grade read the snapshot separately. If it
		// moved in between, the hit was keyed on the old generation and the
		// engine just graded under the new one: re-scan rather than trust it.
		if hit && res.SnapshotVersion != snapVer {
			hit = false
			text = f.Text
			truncated = f.Truncated
			if scannedBytes+len(text) > guard.MaxScanBytes {
				text = guard.TruncateAtRune(text, guard.MaxScanBytes-scannedBytes)
				truncated = true
				budgetExhausted = true
			}
			scannedBytes += len(text)
			in.Text = text
			res, err = svc.Evaluate(ctx, in)
			if err != nil {
				return nil, guard.EvalResult{}, err
			}
		}
		// The engine wanted to mask, but it only saw a prefix. Rewriting would
		// replace the field with that prefix and drop the tail; forwarding the
		// original would leak exactly what the verdict says it masked. A guard
		// that cannot mask must refuse, not pass the text through.
		if truncated && res.Masked {
			res.FinalAction = guard.ActionBlock
			res.Masked = false
			res.MaskedText = ""
		}
		verdicts = append(verdicts, fieldVerdict{
			path:       f.Path,
			res:        res,
			truncated:  truncated,
			scannedLen: len(text),
		})
		results = append(results, res)
		if res.FinalAction == guard.ActionBlock {
			return verdicts, guard.AggregateResults(results), nil
		}
		// Only a field the engine read in full, found nothing in, and left
		// untouched may be remembered. A truncated field was not fully graded,
		// and a masked or graded one carries a verdict the cache cannot express.
		// Both versions must match the ones the lookup used: a policy edit
		// bumps policy_version without rebuilding the rule set, so checking the
		// snapshot alone would file the verdict under the wrong policy.
		if cacheable && snapVer > 0 && !hit && !truncated &&
			res.SnapshotVersion == snapVer && res.PolicyVersion == policyVer &&
			res.FinalAction == guard.ActionAllow && res.HitCount == 0 &&
			!res.Masked && !res.AttachmentHit && res.DataLevel <= 1 && !res.SensitiveContent {
			markClean = append(markClean, f.Text)
		}
	}
	if len(results) == 0 {
		// No text fields but possibly attachments: evaluate once with none.
		res, err := svc.Evaluate(ctx, guard.EvalInput{APIKeyID: apiKeyID, HeaderLevel: headerLevel, Attachments: ex.Attachments})
		if err != nil {
			return nil, guard.EvalResult{}, err
		}
		results = append(results, res)
	}
	// GATEX-HOOK: field cache
	if fc != nil && len(markClean) > 0 {
		fc.MarkClean(snapVer, policyVer, markClean)
	}
	return verdicts, guard.AggregateResults(results), nil
}

// GATEX-HOOK: field cache
// guardKeyExempt reports whether the key grades text differently from a plain
// key, which makes its verdicts unfit for the shared cache.
func guardKeyExempt(svc *guard.Service, apiKeyID int64) bool {
	kp, ok := svc.KeyPolicy(apiKeyID)
	if !ok {
		return false
	}
	if kp.ExemptMode != "" && kp.ExemptMode != guard.ExemptModeNone {
		return true
	}
	return len(kp.ExemptCategories) > 0
}

// rewriteMasked writes the masked text of every field the engine rewrote. ok is
// false when nothing changed, so the caller keeps the original body slice.
func rewriteMasked(body []byte, verdicts []fieldVerdict) ([]byte, bool) {
	changed := false
	for _, v := range verdicts {
		if !v.res.Masked || v.res.MaskedText == "" {
			continue
		}
		// A truncated field was only scanned up to the budget, so its
		// MaskedText covers a prefix. Writing it back would replace the whole
		// field with that prefix and drop the tail the engine never saw.
		if v.truncated {
			continue
		}
		next, err := guard.SetField(body, v.path, v.res.MaskedText)
		if err != nil {
			// A path sjson cannot write is left as it was: a partial rewrite is
			// worse than none, and the audit row already records the hit.
			continue
		}
		body = next
		changed = true
	}
	return body, changed
}

// setCompliance records what the request needs from its account.
func (m *Module) setCompliance(c *gin.Context, level int16, requireInternal bool) {
	c.Request = c.Request.WithContext(service.WithGatexComplianceRequirement(
		c.Request.Context(),
		service.GatexComplianceRequirement{DataLevel: level, RequireInternal: requireInternal},
	))
}

// guardVerdictOf projects the Decision onto the request-log summary. It is a
// projection, not a second read of the EvalResult: the ES guard object and the PG
// decision_json describe the same verdict, so they are filled from the same value.
func guardVerdictOf(d guard.Decision) ctxkey.GuardVerdict {
	return ctxkey.GuardVerdict{
		SchemaVersion:    d.SchemaVersion,
		FinalAction:      string(d.FinalAction),
		DataLevel:        d.DataLevel,
		SensitiveContent: d.SensitiveContent,
		AttachmentHit:    d.AttachmentHit,
		Masked:           d.Masked,
		ExemptApplied:    d.ExemptApplied,
		SnapshotVersion:  d.SnapshotVersion,
		PolicyVersion:    d.PolicyVersion,
		HitCount:         d.HitCount,
		ExcerptMode:      d.ExcerptMode,
	}
}

// recordAudit queues one bypass-audit row. It never blocks.
//
// decision is the value the request log already published, so the row's
// decision_json and the ES summary are the same verdict. The excerpt mode is read
// from it rather than from the policy for the same reason.
func (m *Module) recordAudit(c *gin.Context, apiKey *service.APIKey, ex guard.ExtractedRequest, verdicts []fieldVerdict, agg guard.EvalResult, body []byte, decision guard.Decision) {
	policy, ok := m.Guard.Policy()
	if !ok || !guard.ShouldAudit(policy, agg) {
		return
	}
	mode := guard.ExcerptMode(decision.ExcerptMode)
	fieldHits := auditFieldHits(ex, verdicts)
	var apiKeyID int64
	if apiKey != nil {
		apiKeyID = apiKey.ID
	}
	ev := guard.NewAuditEvent(agg, decision, mode)
	ev.RequestID = requestIDOf(c)
	ev.Source = guard.EventSourceGateway
	ev.Protocol = ex.Protocol
	ev.Endpoint = c.FullPath()
	ev.Model = requestmodel.FromBodyForRoute(c.FullPath(), c.GetHeader("Content-Type"), body)
	ev.Hits = auditHits(fieldHits)
	ev.InputExcerpt = guard.BuildExcerpt(mode, fieldHits, agg)
	if apiKey != nil {
		id := apiKey.ID
		ev.APIKeyID = &id
		if apiKey.UserID > 0 {
			userID := apiKey.UserID
			ev.UserID = &userID
		}
		if apiKey.GroupID != nil {
			groupID := *apiKey.GroupID
			ev.GroupID = &groupID
		}
	}
	// The instant is fixed here rather than at flush time: it is the row's
	// created_at, and the console's window is read from it.
	if ev.CreatedAt.IsZero() {
		ev.CreatedAt = time.Now().UTC()
	}
	ev.DedupKey = dedupKeyOf(apiKeyID, agg, fieldHits, c.FullPath(), ev.Model, ev.Protocol)
	m.Guard.RecordAuditEvent(ev)
}

// dedupFieldHashPrefix is the domain separation of dedupFieldHash.
//
// The prefix separates this digest from every other sha256 in the codebase, so a
// value hashed here can never collide with one hashed elsewhere. It is NOT a
// defence against brute force: the prefix is a public constant, so anyone who can
// read the table can still enumerate a short field text. What actually keeps the
// text out of reach is that dedup_key is a digest of the whole payload and is
// never exposed through the API.
const dedupFieldHashPrefix = "gatex:guard:dedup:v1|"

// dedupFieldHash is the domain-separated digest of one hit field's text.
func dedupFieldHash(text string) [32]byte {
	return sha256.Sum256([]byte(dedupFieldHashPrefix + text))
}

// dedupKeyOf builds the deterministic key that groups the repeats of one hit.
//
// It binds the key, the rule set, the policy, the endpoint, the model and the
// protocol, so a rule or policy update starts a new group instead of inflating an
// old one, and two endpoints, two models or two protocols never collapse into
// one. Every input is a fact the request already carries, so the key is identical
// on every instance without shared state and costs no network round trip on the
// request path.
//
// The model is in the key for the same reason the endpoint is: it is a first-class
// column of the audit table and the console shows it. A chat UI that switches
// model mid-conversation resends the whole history, so the same sensitive turn
// reaches model A and then model B; grouping the two would keep only the first
// model on the representative row and answer "was this PII sent to model B?" with
// a false negative. One extra group per model change is the correct trade.
//
// The source is deliberately NOT in the key. Only the gateway builds a key — the
// moderation API never sets one (see handlers_moderation.go), so every keyed row
// is a gateway row and the source cannot differ between two rows that group. If
// moderation ever gets a key, the source has to be added here first, or a
// moderation row and a gateway row could group into each other.
//
// A clean pass gets no key: it is never grouped, and an empty key is what keeps
// it out of the partial index the grouped view reads.
func dedupKeyOf(apiKeyID int64, agg guard.EvalResult, fieldHits []guard.FieldHit, endpoint, model, protocol string) string {
	if agg.FinalAction == guard.ActionAllow && agg.HitCount == 0 && !agg.AttachmentHit {
		return ""
	}
	fields := make([]string, 0, len(fieldHits))
	rules := make([]int64, 0, len(fieldHits))
	for _, f := range fieldHits {
		if len(f.Hits) == 0 {
			continue
		}
		sum := dedupFieldHash(f.Text)
		fields = append(fields, hex.EncodeToString(sum[:]))
		for _, h := range f.Hits {
			rules = append(rules, h.RuleID)
		}
	}
	// Sorted and deduplicated: the same set of hits must produce the same key
	// whatever order the engine walked the fields in.
	sort.Strings(fields)
	fields = slices.Compact(fields)
	sort.Slice(rules, func(i, j int) bool { return rules[i] < rules[j] })
	ruleIDs := make([]string, 0, len(rules))
	for i, id := range rules {
		if i > 0 && id == rules[i-1] {
			continue
		}
		ruleIDs = append(ruleIDs, strconv.FormatInt(id, 10))
	}
	// HitCount is deliberately absent: it is the real hit count before capHits,
	// and the hits themselves are decided by the field texts and the rule set,
	// both of which are already in the payload. Adding it would only split a row
	// for a difference the key can already derive.
	//
	// AttachmentHit IS in the payload. It is a column of the audit row and a field
	// of the API DTO, and it is not derivable from the text: the same prompt with
	// a PDF attached and without one can produce the same action and the same data
	// level, and folding the two would keep only the first row's attachment_hit —
	// silently swallowing the multimodal hit of the second.
	payload := strings.Join([]string{
		"v1",
		strconv.FormatInt(apiKeyID, 10),
		strconv.FormatInt(agg.SnapshotVersion, 10),
		strconv.FormatInt(agg.PolicyVersion, 10),
		string(agg.FinalAction),
		strconv.Itoa(int(agg.DataLevel)),
		strings.Join(fields, ","),
		strings.Join(ruleIDs, ","),
		endpoint,
		model,
		protocol,
		strconv.FormatBool(agg.AttachmentHit),
	}, "|")
	sum := sha256.Sum256([]byte(payload))
	return hex.EncodeToString(sum[:])
}

// auditFieldHits pairs each scanned field with its verdict, which is what the
// excerpt builder and the hit list both need. verdicts is index-aligned with
// ex.Fields: evaluateFields appends one verdict per field and stops early only
// at the end of the list.
func auditFieldHits(ex guard.ExtractedRequest, verdicts []fieldVerdict) []guard.FieldHit {
	out := make([]guard.FieldHit, 0, len(verdicts))
	for i, v := range verdicts {
		fh := guard.FieldHit{Path: v.path, Hits: v.res.Hits, ScannedLen: v.scannedLen}
		if i < len(ex.Fields) {
			fh.Role = ex.Fields[i].Role
			fh.Text = ex.Fields[i].Text
		}
		out = append(out, fh)
	}
	return out
}

// auditHits copies the already-masked hits into the audit shape, tagged with the
// field and role they were found in.
func auditHits(fieldHits []guard.FieldHit) []guard.AuditHit {
	var out []guard.AuditHit
	for _, f := range fieldHits {
		for _, h := range f.Hits {
			out = append(out, guard.AuditHit{
				RuleID:    h.RuleID,
				RuleType:  h.RuleType,
				RuleName:  h.RuleName,
				Category:  h.Category,
				FieldPath: f.Path,
				Role:      f.Role,
				Action:    h.Action,
				MaskStyle: h.MaskStyle,
				DataLevel: h.DataLevel,
				Offset:    h.Offset,
				Length:    h.Length,
				Preview:   h.Preview,
			})
		}
	}
	return out
}

// refuseEngineNotReady answers a request the engine could not evaluate.
func (m *Module) refuseEngineNotReady(c *gin.Context, err error) bool {
	log := m.log
	if log == nil {
		log = slog.Default()
	}
	log.Warn("gatex: guard refused a request, the engine is not ready",
		"error", err, "request_id", requestIDOf(c), "path", c.Request.URL.Path)
	service.MarkOpsClientBusinessLimited(c, service.OpsClientBusinessLimitedReasonLocalPolicyDenied)
	writeGuardBlock(c, guard.Policy{BlockHTTPStatus: http.StatusServiceUnavailable, BlockMessage: "security guard is not ready"}, "")
	c.Abort()
	return false
}

// writeGuardBlock answers a refused request in the protocol's own envelope.
//
// The Anthropic and Google envelopes come from the shared writers, so the
// error type and the canonical status stay the ones each SDK expects: a made-up
// type would send an Anthropic client down the wrong branch, and a hard-coded
// PERMISSION_DENIED would contradict a 503.
func writeGuardBlock(c *gin.Context, policy guard.Policy, protocol string) {
	status := policy.BlockHTTPStatus
	if status < 400 || status > 599 {
		status = http.StatusForbidden
	}
	msg := policy.BlockMessage
	if msg == "" {
		msg = "request blocked by the enterprise security policy"
	}
	path := ""
	if c.Request != nil && c.Request.URL != nil {
		path = c.Request.URL.Path
	}
	switch {
	case protocol == "gemini" || strings.HasPrefix(path, "/v1beta") || strings.HasPrefix(path, "/antigravity/v1beta"):
		servermiddleware.GoogleErrorWriter(c, status, msg)
	case strings.Contains(path, "/messages"):
		servermiddleware.AnthropicErrorWriter(c, status, msg)
	default:
		// permission_error is a type the OpenAI SDK knows; the stable code is
		// what a caller branches on.
		c.JSON(status, gin.H{"error": gin.H{
			"message": msg,
			"type":    "permission_error",
			"code":    "guard_blocked",
		}})
	}
}

// parseHeaderLevel reads the trusted level header. Anything outside 1..7 is
// ignored: a client must not be able to lower its own grade.
func parseHeaderLevel(raw string) int16 {
	raw = strings.TrimSpace(raw)
	if raw == "" || len(raw) > 1 {
		return 0
	}
	if raw[0] < '1' || raw[0] > '7' {
		return 0
	}
	return int16(raw[0] - '0')
}

// requestIDOf reads the request id the logger middleware put in the context.
func requestIDOf(c *gin.Context) string {
	if c == nil || c.Request == nil {
		return ""
	}
	id, _ := c.Request.Context().Value(ctxkey.RequestID).(string)
	return id
}
