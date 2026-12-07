//go:build unit

package httpapi

import (
	"context"
	"fmt"
	"net/http"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"

	"github.com/Wei-Shaw/sub2api/internal/gatex/authsvc"
	"github.com/Wei-Shaw/sub2api/internal/gatex/guard"
	"github.com/Wei-Shaw/sub2api/internal/gatex/ratelimit"
	"github.com/Wei-Shaw/sub2api/internal/gatex/teamsvc"
	"github.com/Wei-Shaw/sub2api/internal/gatex/usage"
	"github.com/Wei-Shaw/sub2api/internal/server/middleware"
	"github.com/Wei-Shaw/sub2api/internal/service"
)

// moderationPath is the public endpoint, outside the GateX prefix.
const moderationPath = "/api/v1/moderations"

// apiKeyAuthWith seeds the API key the way upstream's apiKeyAuth does.
func apiKeyAuthWith(id int64) gin.HandlerFunc {
	return func(c *gin.Context) {
		c.Set(string(middleware.ContextKeyAPIKey), &service.APIKey{ID: id})
		c.Next()
	}
}

// moderationTestAPI mounts only the public moderation endpoint. The panel
// dependencies are the same fakes the guard tests use: the endpoint must not
// need a session, a scope or a database.
func moderationTestAPI(t *testing.T, g GuardAdmin, apiKeyAuth gin.HandlerFunc) *gin.Engine {
	t.Helper()
	gin.SetMode(gin.TestMode)
	pass := func(c *gin.Context) { c.Next() }
	api, err := New(Deps{
		Auth: &authsvc.Service{}, Team: &teamsvc.Service{}, Usage: &usage.Service{}, RateLimits: &ratelimit.Service{},
		Store: &fakeScopeStore{}, Users: fakeUsers{}, Captcha: noCaptcha{},
		Ready:     func() error { return nil },
		Preflight: func(context.Context) []WarningDTO { return nil },
		JWTAuth:   pass, LoginLimit: pass, Heavy: pass, BackendModeGuard: pass,
		AdminAuth: pass, Global: pass, AdminCompliance: pass,
		Guard: g,
	})
	require.NoError(t, err)
	r := gin.New()
	api.RegisterModeration(r, apiKeyAuth)
	return r
}

// Without the guard the endpoint is not mounted at all, and RegisterModeration
// does not panic.
func TestModerationIsAbsentWithoutTheGuard(t *testing.T) {
	r := moderationTestAPI(t, nil, apiKeyAuthWith(7))
	w := doJSON(r, http.MethodPost, moderationPath, `{"inputs":[{"text":"hi"}]}`)
	require.Equal(t, http.StatusNotFound, w.Code)
}

// The happy path: every input is evaluated, the verdicts are tagged with their
// index, and the summary folds them.
func TestModerationMasksAndSummarises(t *testing.T) {
	var gotKeyID int64
	g := &fakeGuard{evaluate: func(_ context.Context, in guard.EvalInput) (guard.EvalResult, error) {
		gotKeyID = in.APIKeyID
		return guard.EvalResult{FinalAction: guard.ActionMask, DataLevel: 3, SensitiveContent: true,
			Masked: true, MaskedText: "***", HitCount: 2, SnapshotVersion: 11, PolicyVersion: 4}, nil
	}}
	r := moderationTestAPI(t, g, apiKeyAuthWith(7))

	w := doJSON(r, http.MethodPost, moderationPath, `{"inputs":[{"text":"a"},{"text":"b"}],"header_level":2}`)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	require.EqualValues(t, 7, gotKeyID, "the authenticated key reaches the engine")

	body := w.Body.String()
	require.Contains(t, body, `"final_action":"mask"`)
	require.Contains(t, body, `"data_level":3`)
	require.Contains(t, body, `"sensitive_content":true`)
	require.Contains(t, body, `"total_hits":4`)
	require.Contains(t, body, `"scanned":2`)
	require.Contains(t, body, `"short_circuited":false`)
	require.Contains(t, body, `"snapshot_version":11`)
	require.Contains(t, body, `"policy_version":4`)
	require.Contains(t, body, `"masked_text":"***"`)
	require.Contains(t, body, `"index":0`)
	require.Contains(t, body, `"index":1`)
}

// moderationInputs builds a batch of n one-word inputs.
func moderationInputs(n int) string {
	var sb strings.Builder
	sb.WriteString(`{"inputs":[`)
	for i := 0; i < n; i++ {
		if i > 0 {
			sb.WriteString(",")
		}
		fmt.Fprintf(&sb, `{"text":"t%d"}`, i)
	}
	sb.WriteString(`]}`)
	return sb.String()
}

// An over-limit batch is refused before anything is evaluated, and the reason
// says the input was too large: a caller must not read it as an allow.
func TestModerationRejectsOversizedInput(t *testing.T) {
	called := false
	g := &fakeGuard{evaluate: func(context.Context, guard.EvalInput) (guard.EvalResult, error) {
		called = true
		return guard.EvalResult{FinalAction: guard.ActionAllow, DataLevel: 1}, nil
	}}
	r := moderationTestAPI(t, g, apiKeyAuthWith(7))

	for _, tc := range []struct {
		name string
		body string
	}{
		{"too many inputs", moderationInputs(MaxModerationInputs + 1)},
		{"one input too long", `{"inputs":[{"text":"` + strings.Repeat("a", MaxModerationTextBytes+1) + `"}]}`},
		{"no inputs", `{"inputs":[]}`},
		{"too many attachments", `{"inputs":[{"text":"a","attachments":[` +
			strings.Repeat(`{"filename":"f","mime_type":"text/plain"},`, MaxModerationAttachments) +
			`{"filename":"f","mime_type":"text/plain"}]}]}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w := doJSON(r, http.MethodPost, moderationPath, tc.body)
			require.Equal(t, http.StatusBadRequest, w.Code, w.Body.String())
			require.Contains(t, w.Body.String(), "GATEX_GUARD_INPUT_TOO_LARGE")
		})
	}
	require.False(t, called, "an over-limit batch must not reach the engine")
}

// short_circuit_on_block stops the batch at the first block.
func TestModerationShortCircuitsOnBlock(t *testing.T) {
	var calls int
	g := &fakeGuard{evaluate: func(_ context.Context, in guard.EvalInput) (guard.EvalResult, error) {
		calls++
		if in.Text == "bad" {
			return guard.EvalResult{FinalAction: guard.ActionBlock, DataLevel: 5, HitCount: 1}, nil
		}
		return guard.EvalResult{FinalAction: guard.ActionAllow, DataLevel: 1}, nil
	}}
	r := moderationTestAPI(t, g, apiKeyAuthWith(7))

	w := doJSON(r, http.MethodPost, moderationPath,
		`{"inputs":[{"text":"bad"},{"text":"fine"}],"short_circuit_on_block":true}`)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	require.Equal(t, 1, calls, "the second input must not be evaluated")
	require.Contains(t, w.Body.String(), `"short_circuited":true`)
	require.Contains(t, w.Body.String(), `"scanned":1`)
	require.NotContains(t, w.Body.String(), `"index":1`)
}

// A hard_filter is a disposition, not a refusal: it never stops the batch.
func TestModerationHardFilterDoesNotShortCircuit(t *testing.T) {
	var calls int
	g := &fakeGuard{evaluate: func(_ context.Context, in guard.EvalInput) (guard.EvalResult, error) {
		calls++
		if in.Text == "internal" {
			return guard.EvalResult{FinalAction: guard.ActionHardFilter, DataLevel: 4}, nil
		}
		return guard.EvalResult{FinalAction: guard.ActionAllow, DataLevel: 1}, nil
	}}
	r := moderationTestAPI(t, g, apiKeyAuthWith(7))

	w := doJSON(r, http.MethodPost, moderationPath,
		`{"inputs":[{"text":"internal"},{"text":"fine"}],"short_circuit_on_block":true}`)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	require.Equal(t, 2, calls, "a hard_filter must not stop the batch")
	require.Contains(t, w.Body.String(), `"final_action":"hard_filter"`)
	require.Contains(t, w.Body.String(), `"short_circuited":false`)
	require.Contains(t, w.Body.String(), `"scanned":2`)
}

// A cold engine is a 503, never a silent allow.
func TestModerationEngineNotReady(t *testing.T) {
	g := &fakeGuard{evaluate: func(context.Context, guard.EvalInput) (guard.EvalResult, error) {
		return guard.EvalResult{}, guard.ErrEngineNotReady
	}}
	r := moderationTestAPI(t, g, apiKeyAuthWith(7))

	w := doJSON(r, http.MethodPost, moderationPath, `{"inputs":[{"text":"a"}]}`)
	require.Equal(t, http.StatusServiceUnavailable, w.Code, w.Body.String())
	require.Contains(t, w.Body.String(), "GATEX_GUARD_ENGINE_NOT_READY")
}

// Without an authenticated key the handler never runs.
func TestModerationRequiresAnAPIKey(t *testing.T) {
	called := false
	g := &fakeGuard{evaluate: func(context.Context, guard.EvalInput) (guard.EvalResult, error) {
		called = true
		return guard.EvalResult{FinalAction: guard.ActionAllow, DataLevel: 1}, nil
	}}
	r := moderationTestAPI(t, g, func(c *gin.Context) { c.Next() })

	w := doJSON(r, http.MethodPost, moderationPath, `{"inputs":[{"text":"a"}]}`)
	require.Equal(t, http.StatusUnauthorized, w.Code, w.Body.String())
	require.False(t, called)
}

// TestModerationAuditKeepsAnAttachmentOnlyHit: an attachment hit is a hit even
// when no text rule matched, so the batch summary has to carry it. Without it
// the audit row says "clean pass" and, under strict_redacted, stores an empty
// excerpt instead of the redaction marker.
func TestModerationAuditKeepsAnAttachmentOnlyHit(t *testing.T) {
	var got guard.AuditEvent
	g := &fakeGuard{
		evaluate: func(context.Context, guard.EvalInput) (guard.EvalResult, error) {
			return guard.EvalResult{FinalAction: guard.ActionHardFilter, DataLevel: 5,
				AttachmentHit: true, SnapshotVersion: 11, PolicyVersion: 4}, nil
		},
		policy: func() (guard.Policy, bool) {
			return guard.Policy{AuditSampleRate: 100, AuditExcerptMode: guard.ExcerptStrictRedacted}, true
		},
		recordAuditEvent: func(ev guard.AuditEvent) { got = ev },
	}
	r := moderationTestAPI(t, g, apiKeyAuthWith(7))

	w := doJSON(r, http.MethodPost, moderationPath,
		`{"inputs":[{"text":"describe this","attachments":[{"mime_type":"image/png"}]}]}`)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())

	require.True(t, got.AttachmentHit, "the attachment hit must reach the audit row")
	require.Equal(t, guard.ExcerptStrictRedacted, got.ExcerptMode)
	require.Equal(t, "[REDACTED]", got.InputExcerpt,
		"an attachment-only hit under strict_redacted keeps the marker, not an empty excerpt")
	require.Zero(t, got.HitCount)
	// The moderation API is a single stateless call with no multi-turn history
	// behind it, so its rows are never folded: no dedup key. This is the
	// invariant dedupKeyOf relies on when it leaves the source out of the key —
	// if moderation ever gets a key, the source has to be added there first.
	require.Empty(t, got.DedupKey)
	// The row is built by hand, so the decision document has to be built by hand
	// too: without it decision_json lands as {} and schema_version as 0.
	require.Equal(t, 1, got.Decision.SchemaVersion)
	require.Equal(t, guard.ActionHardFilter, got.Decision.FinalAction)
	require.EqualValues(t, 5, got.Decision.DataLevel)
	require.True(t, got.Decision.AttachmentHit)
	require.Equal(t, string(guard.ExcerptStrictRedacted), got.Decision.ExcerptMode)
	require.EqualValues(t, 11, got.Decision.SnapshotVersion)
	require.EqualValues(t, 4, got.Decision.PolicyVersion)
}
