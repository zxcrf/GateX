//go:build unit

package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"

	"github.com/Wei-Shaw/sub2api/internal/gatex/authsvc"
	"github.com/Wei-Shaw/sub2api/internal/gatex/domain"
	"github.com/Wei-Shaw/sub2api/internal/gatex/teamsvc"
	"github.com/Wei-Shaw/sub2api/internal/gatex/usage"
	infraerrors "github.com/Wei-Shaw/sub2api/internal/pkg/errors"
	"github.com/Wei-Shaw/sub2api/internal/pkg/response"
	"github.com/Wei-Shaw/sub2api/internal/service"
)

var servicePackages = []string{"authsvc", "teamsvc", "usage", "domain", "session", "bootstrap", "catalog", "ratelimit", "providers", "grants", "routing", "qos"}

// exportedErrVars lists "pkg.ErrX" for every package-level exported Err* variable
// of a service package (non-test files).
func exportedErrVars(t *testing.T) []string {
	t.Helper()
	var out []string
	for _, pkg := range servicePackages {
		dir := filepath.Join("..", pkg)
		entries, err := os.ReadDir(dir)
		require.NoError(t, err)
		for _, ent := range entries {
			if ent.IsDir() || !strings.HasSuffix(ent.Name(), ".go") || strings.HasSuffix(ent.Name(), "_test.go") {
				continue
			}
			f, err := parser.ParseFile(token.NewFileSet(), filepath.Join(dir, ent.Name()), nil, 0)
			require.NoError(t, err)
			for _, d := range f.Decls {
				gd, ok := d.(*ast.GenDecl)
				if !ok || gd.Tok != token.VAR {
					continue
				}
				for _, s := range gd.Specs {
					vs, ok := s.(*ast.ValueSpec)
					if !ok {
						continue
					}
					for _, n := range vs.Names {
						if n.IsExported() && strings.HasPrefix(n.Name, "Err") {
							out = append(out, pkg+"."+n.Name)
						}
					}
				}
			}
		}
	}
	sort.Strings(out)
	require.NotEmpty(t, out)
	return out
}

// tableRefs lists the "pkg.ErrX" selectors that errors.go references.
func tableRefs(t *testing.T) map[string]bool {
	t.Helper()
	f, err := parser.ParseFile(token.NewFileSet(), "errors.go", nil, 0)
	require.NoError(t, err)
	refs := map[string]bool{}
	ast.Inspect(f, func(n ast.Node) bool {
		sel, ok := n.(*ast.SelectorExpr)
		if !ok {
			return true
		}
		if id, ok := sel.X.(*ast.Ident); ok && strings.HasPrefix(sel.Sel.Name, "Err") {
			refs[id.Name+"."+sel.Sel.Name] = true
		}
		return true
	})
	return refs
}

// TestErrorTableCoversEveryServiceError fails when a service package exports
// an Err* variable that errTable does not map.
func TestErrorTableCoversEveryServiceError(t *testing.T) {
	refs := tableRefs(t)
	var missing []string
	for _, v := range exportedErrVars(t) {
		if !refs[v] {
			missing = append(missing, v)
		}
	}
	require.Empty(t, missing, "exported errors missing from errTable in errors.go")
}

// TestErrorTableNoShadowing: every entry resolves to itself, i.e. no earlier,
// more general entry swallows a specific one.
func TestErrorTableNoShadowing(t *testing.T) {
	for i, e := range errTable {
		m := MapError(e.err)
		require.True(t, m.Known, "entry %d", i)
		require.Equal(t, e.status, m.Status, "entry %d (%v) is shadowed: got reason %s", i, e.err, m.Reason)
		require.Equal(t, e.reason, m.Reason, "entry %d (%v)", i, e.err)
	}
}

func TestMapErrorWrappedAndSpecial(t *testing.T) {
	cases := []struct {
		name   string
		err    error
		status int
		reason string
	}{
		{"wrapped not found", fmt.Errorf("x: %w", domain.ErrNotFound), 404, ReasonNotFound},
		{"forbidden family", fmt.Errorf("%w: detail", teamsvc.ErrRootReserved), 403, "GATEX_ROOT_RESERVED"},
		{"pending", &teamsvc.ProjectionPendingError{Err: teamsvc.ErrProjectionIncomplete}, 202, ReasonPending},
		{"pending with open revocation is a failure", &teamsvc.ProjectionPendingError{Err: teamsvc.ErrRevocationOpen}, 500, ReasonRevocationOpen},
		{"idempotency before conflict", teamsvc.ErrIdempotencyConflict, 409, "GATEX_IDEMPOTENCY_CONFLICT"},
		{"challenge", authsvc.ErrChallengeRequired, 403, "GATEX_CHALLENGE_REQUIRED"}, {"totp required", authsvc.ErrTOTPRequired, 400, "TOTP_REQUIRED"},
		{"totp invalid", authsvc.ErrTOTPInvalid, 400, "TOTP_INVALID"},
		{"backend mode", authsvc.ErrBackendMode, 409, "GATEX_BACKEND_MODE"},
		{"password change", authsvc.ErrPasswordChangeRequired, 403, "PASSWORD_CHANGE_REQUIRED"},
		{"throttle", authsvc.ErrTooManyAttempts, 429, "GATEX_TOO_MANY_ATTEMPTS"},
		{"sessions", authsvc.ErrTooManySessions, 429, "GATEX_TOO_MANY_SESSIONS"},
		{"retryable", domain.ErrRetryable, 503, "GATEX_RETRY"},
		{"groups error", &domain.GroupsError{IDs: []int64{9}}, 400, "GATEX_INVALID_GROUPS"},
		{"usage range", usage.ErrRangeTooLarge, 400, "GATEX_RANGE_TOO_LARGE"},
		{"ranking sort_by", usage.ErrInvalidSortBy, 400, ReasonInvalidRequest},
		{"trend granularity", fmt.Errorf("x: %w", usage.ErrInvalidGranularity), 400, ReasonInvalidRequest},
		{"ranking limit", fmt.Errorf("x: %w", usage.ErrInvalidLimit), 400, ReasonInvalidRequest},
		{"usage query timeout", fmt.Errorf("gatex usage: records: %w", fmt.Errorf("%w (%v)", usage.ErrQueryTimeout, context.DeadlineExceeded)), 503, "GATEX_USAGE_QUERY_TIMEOUT"},
		{"usage caller timeout stays a lifecycle error", fmt.Errorf("gatex usage: records: %w", context.DeadlineExceeded), 503, ReasonUnavailable},
		{"password reset incomplete", &teamsvc.PasswordResetIncompleteError{Err: errors.New("x")}, 202, ReasonPasswordResetIncomplete},
		{"totp throttle", service.ErrTotpTooManyAttempts, 429, "TOTP_TOO_MANY_ATTEMPTS"},
		{"typed upstream 4xx passes through", fmt.Errorf("ctx: %w", infraerrors.Conflict("EMAIL_EXISTS", "email already exists")), 409, "EMAIL_EXISTS"},
		{"typed upstream 5xx stays generic", infraerrors.InternalServer("DB_DOWN", "pq: secret detail"), 500, reasonInternal},
		{"typed 4xx without reason stays generic", infraerrors.New(400, "", "x"), 500, reasonInternal},
		{"unknown", errors.New("pq: relation foo does not exist"), 500, reasonInternal},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			m := MapError(tc.err)
			require.Equal(t, tc.status, m.Status)
			require.Equal(t, tc.reason, m.Reason)
		})
	}
}

func runFail(err error, data any) *httptest.ResponseRecorder {
	gin.SetMode(gin.TestMode)
	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	c.Request = httptest.NewRequest(http.MethodGet, "/x", nil)
	fail(c, err, data)
	return w
}

func TestFailRendering(t *testing.T) {
	t.Run("unknown error never leaks", func(t *testing.T) {
		w := runFail(errors.New("pq: password authentication failed for user gateway_prod"), nil)
		require.Equal(t, 500, w.Code)
		require.NotContains(t, w.Body.String(), "gateway_prod")
		var body response.Response
		require.NoError(t, json.Unmarshal(w.Body.Bytes(), &body))
		require.Equal(t, "internal error", body.Message)
	})
	t.Run("retryable sets Retry-After", func(t *testing.T) {
		w := runFail(domain.ErrRetryable, nil)
		require.Equal(t, 503, w.Code)
		require.Equal(t, "1", w.Header().Get("Retry-After"))
	})
	t.Run("pending carries the result and is a 202", func(t *testing.T) {
		w := runFail(&teamsvc.ProjectionPendingError{Err: errors.New("boom")}, gin.H{"granted": []int64{1}})
		require.Equal(t, 202, w.Code)
		var body response.Response
		require.NoError(t, json.Unmarshal(w.Body.Bytes(), &body))
		require.Equal(t, ReasonPending, body.Reason)
		require.Equal(t, 0, body.Code)
		require.NotNil(t, body.Data)
	})
	t.Run("revocation open is a 500 with the report", func(t *testing.T) {
		w := runFail(fmt.Errorf("x: %w", teamsvc.ErrRevocationOpen), gin.H{"revoked": []int64{2}})
		require.Equal(t, 500, w.Code)
		require.Contains(t, w.Body.String(), "revoked")
		require.Contains(t, w.Body.String(), ReasonRevocationOpen)
	})
	t.Run("a report is dropped for ordinary errors", func(t *testing.T) {
		w := runFail(domain.ErrNotFound, gin.H{"temp_password": "secret-pw-123"})
		require.Equal(t, 404, w.Code)
		require.NotContains(t, w.Body.String(), "secret-pw-123")
	})
}

func TestTypedUpstreamErrorUsesOwnMessageOnly(t *testing.T) {
	err := infraerrors.Conflict("EMAIL_EXISTS", "email already exists").WithCause(errors.New("pq: leak 10.0.0.9"))
	w := runFail(fmt.Errorf("wrap: %w", err), nil)
	require.Equal(t, 409, w.Code)
	require.NotContains(t, w.Body.String(), "10.0.0.9")
	require.Contains(t, w.Body.String(), "email already exists")
}

func TestTooManyAttemptsCarriesRetryAfter(t *testing.T) {
	err := fmt.Errorf("x: %w", authsvc.ErrTooManyAttempts.WithMetadata(map[string]string{authsvc.RetryAfterMetadataKey: "42", "other": "leak"}))
	w := runFail(err, nil)
	require.Equal(t, 429, w.Code)
	require.Equal(t, "42", w.Header().Get("Retry-After"))
	var body response.Response
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &body))
	require.Equal(t, "GATEX_TOO_MANY_ATTEMPTS", body.Reason)
	require.Equal(t, map[string]string{"retry_after_seconds": "42"}, body.Metadata, "only the retry hint is exposed")
	// the bare sentinel stays a plain 429 without a hint
	w = runFail(authsvc.ErrTooManyAttempts, nil)
	require.Equal(t, 429, w.Code)
	require.Empty(t, w.Header().Get("Retry-After"))
}
