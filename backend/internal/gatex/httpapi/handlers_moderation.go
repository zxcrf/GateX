package httpapi

import (
	"net/http"

	"github.com/gin-gonic/gin"

	"github.com/Wei-Shaw/sub2api/internal/gatex/guard"
	"github.com/Wei-Shaw/sub2api/internal/pkg/response"
	"github.com/Wei-Shaw/sub2api/internal/server/middleware"
	"github.com/Wei-Shaw/sub2api/internal/service"
)

// Bounds of POST /api/v1/moderations. They are the contract of the endpoint: a
// caller that exceeds one of them gets ErrModerationInputTooLarge and must
// decide for itself what an input that was never scanned means.
const (
	// MaxModerationInputs bounds one batch.
	MaxModerationInputs = 32
	// MaxModerationTextBytes bounds one input's text.
	MaxModerationTextBytes = 64 << 10
	// MaxModerationTotalBytes bounds the whole batch's text. It sits below the
	// route's 512 KiB body cap so the JSON envelope cannot make the check
	// unreachable.
	MaxModerationTotalBytes = 384 << 10
	// MaxModerationAttachments bounds one input's attachment list.
	MaxModerationAttachments = 16
)

// moderationInput is one text to classify. The guard never reads attachment
// bytes: the policy matches the MIME type and the extension.
type moderationInput struct {
	Text        string                 `json:"text"`
	Attachments []guard.AttachmentMeta `json:"attachments"`
}

// moderationReq is one batch. short_circuit_on_block stops the batch at the
// first blocked input; a hard_filter never stops it, because routing a request
// to the internal model is a disposition, not a refusal.
type moderationReq struct {
	Inputs              []moderationInput `json:"inputs"`
	HeaderLevel         int16             `json:"header_level"`
	ShortCircuitOnBlock bool              `json:"short_circuit_on_block"`
}

// moderationSummary is the batch verdict: the most severe action of the inputs
// that were scanned, the highest level, and how many were scanned at all.
type moderationSummary struct {
	FinalAction      string `json:"final_action"`
	DataLevel        int16  `json:"data_level"`
	SensitiveContent bool   `json:"sensitive_content"`
	// AttachmentHit reports that at least one input carried an attachment the
	// policy recognised. The audit row needs it: an attachment-only batch has no
	// text hit, and the excerpt rule keys on that.
	AttachmentHit  bool `json:"attachment_hit"`
	TotalHits      int  `json:"total_hits"`
	Scanned        int  `json:"scanned"`
	ShortCircuited bool `json:"short_circuited"`
}

// merge folds one verdict into the batch summary.
func (s *moderationSummary) merge(res guard.EvalResult) {
	if guard.ActionSeverity(res.FinalAction) > guard.ActionSeverity(guard.Action(s.FinalAction)) {
		s.FinalAction = string(res.FinalAction)
	}
	if res.DataLevel > s.DataLevel {
		s.DataLevel = res.DataLevel
	}
	s.SensitiveContent = s.SensitiveContent || res.SensitiveContent
	s.AttachmentHit = s.AttachmentHit || res.AttachmentHit
	s.TotalHits += res.HitCount
	s.Scanned++
}

// moderationResultDTO is one verdict, tagged with the index of the input it
// belongs to so a caller can line the results up with its own list.
type moderationResultDTO struct {
	Index int `json:"index"`
	guard.EvalResult
}

// moderationDTO is the batch answer. snapshot_version and policy_version are
// the ones the engine actually evaluated against, read from the first verdict.
type moderationDTO struct {
	RequestID       string                `json:"request_id"`
	SnapshotVersion int64                 `json:"snapshot_version"`
	PolicyVersion   int64                 `json:"policy_version"`
	Summary         moderationSummary     `json:"summary"`
	Results         []moderationResultDTO `json:"results"`
}

// RegisterModeration mounts the public moderation endpoint. It is registered
// outside the /api/v1/gatex group on purpose: it authenticates with an API key,
// not with a panel session.
func (a *API) RegisterModeration(r gin.IRouter, apiKeyAuth gin.HandlerFunc) {
	if a.d.Guard == nil {
		return
	}
	g := r.Group("/api/v1")
	// apiKeyAuth must run before the limiter: the limiter reads the auth
	// subject and silently passes when there is none.
	g.POST("/moderations", NoStore(), BodyLimit(512<<10), apiKeyAuth, a.d.Heavy, a.moderate)
}

// validateModeration enforces the batch bounds. A count or size overrun is
// ErrModerationInputTooLarge (the caller must not read it as an allow); a
// header_level outside 0..7 is a plain client error, because nothing about it
// is "too large".
func validateModeration(req moderationReq) error {
	if len(req.Inputs) < 1 || len(req.Inputs) > MaxModerationInputs {
		return guard.ErrModerationInputTooLarge
	}
	total := 0
	for _, in := range req.Inputs {
		if len(in.Text) > MaxModerationTextBytes || len(in.Attachments) > MaxModerationAttachments {
			return guard.ErrModerationInputTooLarge
		}
		total += len(in.Text)
	}
	if total > MaxModerationTotalBytes {
		return guard.ErrModerationInputTooLarge
	}
	return nil
}

// moderate classifies a batch of texts with the guard's engine.
//
// Three operational constraints the caller must know:
//
//  1. It reuses upstream's apiKeyAuth, so an exhausted balance or an expired
//     subscription answers 402. 401, 402, 429 and 503 all mean "the safety
//     check did not run"; the caller decides what that means for its own
//     business, and must never read a 402 as an allow.
//  2. The rate limit is the panel limiter, which follows the panel rate-limit
//     switch in the system settings; with that switch off it is best effort.
//  3. The API key must belong to a usable and allowed group, otherwise
//     apiKeyAuth answers 403 before this handler runs.
func (a *API) moderate(c *gin.Context) {
	key, ok := middleware.GetAPIKeyFromContext(c)
	if !ok || key == nil {
		failReason(c, http.StatusUnauthorized, "UNAUTHORIZED", "authorization required")
		return
	}
	var req moderationReq
	if !bindJSON(c, &req) {
		return
	}
	if err := validateModeration(req); err != nil {
		fail(c, err, nil)
		return
	}
	if req.HeaderLevel < 0 || req.HeaderLevel > 7 {
		failReason(c, http.StatusBadRequest, ReasonInvalidRequest, "header_level must be between 0 and 7")
		return
	}

	ctx := c.Request.Context()
	results := make([]moderationResultDTO, 0, len(req.Inputs))
	summary := moderationSummary{FinalAction: string(guard.ActionAllow), DataLevel: 1}
	for i, in := range req.Inputs {
		res, err := a.d.Guard.Evaluate(ctx, guard.EvalInput{
			Text: in.Text, Attachments: in.Attachments, APIKeyID: key.ID, HeaderLevel: req.HeaderLevel})
		if err != nil {
			fail(c, err, nil)
			return
		}
		if res.Hits == nil {
			res.Hits = []guard.MatchHit{}
		}
		results = append(results, moderationResultDTO{Index: i, EvalResult: res})
		summary.merge(res)
		// Only a block stops the batch, and only when inputs are left: a block
		// on the last input skipped nothing.
		if req.ShortCircuitOnBlock && res.FinalAction == guard.ActionBlock && i < len(req.Inputs)-1 {
			summary.ShortCircuited = true
			break
		}
	}

	// One audit row per call, not per input: the moderation API is a batch
	// endpoint and the console reads it as one decision.
	a.recordModerationAudit(c, key, req, results, summary)

	response.Success(c, moderationDTO{
		RequestID:       requestID(c),
		SnapshotVersion: results[0].SnapshotVersion,
		PolicyVersion:   results[0].PolicyVersion,
		Summary:         summary,
		Results:         results,
	})
}

// recordModerationAudit queues the batch's audit row. It never blocks and never
// fails the request: the answer is already computed.
//
// The row carries no dedup key, and that is deliberate rather than an omission.
// The 30-minute fold exists for the gateway's multi-turn history: the same agent
// resending the same conversation produces the same hit over and over, and one
// row per repeat buries the trail. A moderation call is a single stateless
// request with no history behind it, so two calls are two independent decisions
// and folding them would hide one of them. The store therefore writes these rows
// as clean rows, with an empty dedup key, which never touch the dedup index.
func (a *API) recordModerationAudit(c *gin.Context, key *service.APIKey, req moderationReq, results []moderationResultDTO, summary moderationSummary) {
	if a.d.Guard == nil || len(results) == 0 {
		return
	}
	agg := guard.EvalResult{
		FinalAction:      guard.Action(summary.FinalAction),
		DataLevel:        summary.DataLevel,
		SensitiveContent: summary.SensitiveContent,
		AttachmentHit:    summary.AttachmentHit,
		HitCount:         summary.TotalHits,
		SnapshotVersion:  results[0].SnapshotVersion,
		PolicyVersion:    results[0].PolicyVersion,
	}
	policy, ok := a.d.Guard.Policy()
	if !ok || !guard.ShouldAudit(policy, agg) {
		return
	}
	// The batch has no roles and no walk order: each result is one input, so the
	// excerpt is taken from the first input that hit.
	fieldHits := make([]guard.FieldHit, 0, len(results))
	for i, r := range results {
		fh := guard.FieldHit{Hits: r.Hits}
		if i < len(req.Inputs) {
			fh.Text = req.Inputs[i].Text
		}
		fieldHits = append(fieldHits, fh)
	}
	ev := guard.AuditEvent{
		RequestID:        requestID(c),
		Source:           guard.EventSourceModerationAPI,
		Endpoint:         c.FullPath(),
		FinalAction:      agg.FinalAction,
		DataLevel:        agg.DataLevel,
		SensitiveContent: agg.SensitiveContent,
		HitCount:         agg.HitCount,
		Hits:             moderationAuditHits(results),
		InputExcerpt:     guard.BuildExcerpt(policy.AuditExcerptMode, fieldHits, agg),
		ExcerptMode:      policy.AuditExcerptMode,
		SnapshotVersion:  agg.SnapshotVersion,
		PolicyVersion:    agg.PolicyVersion,
		AttachmentHit:    agg.AttachmentHit,
		// The row is built by hand, so the decision document has to be built by
		// hand too: without it decision_json lands as {} and schema_version as 0.
		Decision: guard.NewDecision(agg, req.HeaderLevel, policy.AuditExcerptMode),
	}
	if key != nil {
		id := key.ID
		ev.APIKeyID = &id
		if key.UserID > 0 {
			userID := key.UserID
			ev.UserID = &userID
		}
		if key.GroupID != nil {
			groupID := *key.GroupID
			ev.GroupID = &groupID
		}
	}
	a.d.Guard.RecordAuditEvent(ev)
}

// moderationAuditHits flattens the batch's hits into the audit shape. The
// previews are already masked by the engine.
func moderationAuditHits(results []moderationResultDTO) []guard.AuditHit {
	var out []guard.AuditHit
	for _, r := range results {
		for _, h := range r.Hits {
			out = append(out, guard.AuditHit{
				RuleID:    h.RuleID,
				RuleType:  h.RuleType,
				Category:  h.Category,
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
