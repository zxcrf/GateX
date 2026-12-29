//go:build unit

package service

import (
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

// Tripwires: they fail when an upstream merge adds a way to mint or forge login
// credentials that skips the GateX member guard, or drops one of our hooks.
// Matching is by resolved import identity (aliases are resolved from each file's
// import table) and by identifier, so method values, aliased imports and direct
// persistence calls are caught, not only spelled-out calls.

type violation struct{ key, what string }

func (v violation) String() string { return v.key + ": " + v.what }

type tripRules struct {
	// jwtAllow: "file:func" sites allowed to use the jwt package ("file:" = package level).
	jwtAllow map[string]bool
	// refAllow: watched identifier -> "file:func" sites allowed to reference it.
	refAllow map[string]map[string]bool
}

var watchedIdents = []string{
	"GenerateTokenPair", "GenerateToken", "generateAccessToken", "generateRefreshToken",
	"StoreRefreshToken", "AddToFamilyTokenSet",
}

func sites(files ...string) map[string]bool {
	m := map[string]bool{}
	for _, f := range files {
		m[f] = true
	}
	return m
}

func realRules() tripRules {
	return tripRules{
		jwtAllow: sites(
			"internal/service/auth_service.go:", // package level: JWTClaims embeds jwt.RegisteredClaims
			"internal/service/auth_service.go:ValidateToken",
			"internal/service/auth_service.go:generateAccessToken",
			"internal/service/vertex_service_account.go:exchangeVertexServiceAccountToken", // Google assertion, not a login token
			"internal/handler/auth_oidc_oauth.go:",                                         // package level: claims struct
			"internal/handler/auth_oidc_oauth.go:oidcParseAndValidateIDToken",              // verifies an upstream id token
			// The sign-in shared with AIStack (gatex.shared_session, off by default; reviewed 2026-12-15): AIStack's own
			// token format, not the upstream login token. issue runs only after gatex/authsvc checked the password (and
			// TOTP) or a live refresh token, and every request still resolves the person's GateX membership
			// (authsvc.SharedMember); upstream's own refresh is closed while it is on (auth_service.go RefreshTokenPair).
			"internal/gatex/sharedsession/sharedsession.go:",       // package level: the claims struct
			"internal/gatex/sharedsession/sharedsession.go:issue",  // signs AIStack's access token
			"internal/gatex/sharedsession/sharedsession.go:Person", // verifies it
		),
		refAllow: map[string]map[string]bool{
			"GenerateToken": sites(
				"internal/service/auth_service.go:GenerateToken",
				"internal/service/auth_service.go:Login",
				"internal/service/auth_service.go:Register",
				"internal/service/auth_service.go:RegisterWithVerification",
				"internal/service/auth_service.go:LoginOrRegisterOAuth",
				"internal/service/auth_service.go:RefreshToken",
				"internal/handler/auth_handler.go:respondWithTokenPair",
				// Operator CLI (separate binary, never linked into the server, runs with direct DB access
				// and no GateX guard): issues a JWT for the first active admin for local diagnostics.
				"cmd/jwtgen/main.go:main",
			),
			"GenerateTokenPair": sites(
				"internal/service/auth_service.go:GenerateTokenPair",
				"internal/service/auth_service.go:RefreshTokenPair",
				"internal/service/auth_service.go:loginOrRegisterOAuthWithTokenPair",
				"internal/service/auth_email_oauth_auto.go:loginOrRegisterVerifiedEmailOAuth",
				"internal/service/auth_oauth_email_flow.go:RegisterOAuthEmailAccount",
				"internal/service/auth_oauth_email_flow.go:RegisterVerifiedOAuthEmailAccount", // new users only
				"internal/handler/auth_handler.go:respondWithTokenPair",
				"internal/handler/auth_oauth_pending_flow.go:bindPendingOAuthLogin",
				"internal/handler/auth_oauth_pending_flow.go:ExchangePendingOAuthCompletion",
				"internal/gatex/authsvc/selectteam.go:SelectTeam",
				"internal/gatex/authsvc/service.go:", // AuthAPI interface declaration
			),
			"generateAccessToken": sites(
				"internal/service/auth_service.go:generateAccessToken",
				"internal/service/auth_service.go:GenerateToken",
				"internal/service/auth_service.go:GenerateTokenPair",
			),
			"generateRefreshToken": sites(
				"internal/service/auth_service.go:generateRefreshToken",
				"internal/service/auth_service.go:GenerateTokenPair",
			),
			"StoreRefreshToken": sites(
				"internal/service/auth_service.go:generateRefreshToken",
				"internal/service/refresh_token_cache.go:",                     // interface declaration
				"internal/repository/refresh_token_cache.go:StoreRefreshToken", // implementation
			),
			"AddToFamilyTokenSet": sites(
				"internal/service/auth_service.go:generateRefreshToken",
				"internal/service/refresh_token_cache.go:",
				"internal/repository/refresh_token_cache.go:AddToFamilyTokenSet",
			),
		},
	}
}

var majorSuffix = regexp.MustCompile(`^v[0-9]+$`)

// importAliases maps the local names a file uses for jwt packages.
func jwtImports(f *ast.File) (aliases map[string]bool, dot bool) {
	aliases = map[string]bool{}
	for _, imp := range f.Imports {
		p := strings.Trim(imp.Path.Value, `"`)
		if !strings.HasPrefix(p, "github.com/golang-jwt/jwt") && !strings.HasPrefix(p, "github.com/dgrijalva/jwt-go") {
			continue
		}
		name := ""
		if imp.Name != nil {
			name = imp.Name.Name
		} else {
			parts := strings.Split(p, "/")
			name = parts[len(parts)-1]
			if majorSuffix.MatchString(name) && len(parts) > 1 {
				name = parts[len(parts)-2]
			}
			if name == "jwt-go" {
				name = "jwt"
			}
		}
		if name == "." {
			dot = true
		}
		aliases[name] = true
	}
	return aliases, dot
}

func declKey(rel string, d ast.Decl) string {
	if fd, ok := d.(*ast.FuncDecl); ok {
		return rel + ":" + fd.Name.Name
	}
	return rel + ":"
}

// scanFile reports every use of the jwt package and every reference to a watched
// identifier outside its allowlist.
func scanFile(f *ast.File, rel string, r tripRules) []violation {
	var out []violation
	jwtNames, dot := jwtImports(f)
	watched := map[string]bool{}
	for _, w := range watchedIdents {
		watched[w] = true
	}
	for _, d := range f.Decls {
		key := declKey(rel, d)
		if gd, ok := d.(*ast.GenDecl); ok && gd.Tok == token.IMPORT {
			continue
		}
		if dot && !r.jwtAllow[key] {
			out = append(out, violation{key, "file dot-imports the jwt package"})
		}
		ast.Inspect(d, func(n ast.Node) bool {
			switch x := n.(type) {
			case *ast.SelectorExpr:
				if id, ok := x.X.(*ast.Ident); ok && jwtNames[id.Name] && !r.jwtAllow[key] {
					out = append(out, violation{key, "uses jwt." + x.Sel.Name + " (a token signer or parser outside the allowlist)"})
				}
			case *ast.Ident:
				if watched[x.Name] && !r.refAllow[x.Name][key] {
					out = append(out, violation{key, "references " + x.Name + " (call or method value) outside its allowlist"})
				}
			}
			return true
		})
	}
	return out
}

func parseSnippet(t *testing.T, src string) *ast.File {
	t.Helper()
	f, err := parser.ParseFile(token.NewFileSet(), "snippet.go", src, parser.ParseComments)
	require.NoError(t, err)
	return f
}

func parseTree(t *testing.T, roots ...string) map[string]*ast.File {
	t.Helper()
	fset := token.NewFileSet()
	out := map[string]*ast.File{}
	for _, root := range roots {
		require.NoError(t, filepath.WalkDir(root, func(p string, d os.DirEntry, err error) error {
			if err != nil {
				return err
			}
			if d.IsDir() {
				if d.Name() == "ent" || d.Name() == "node_modules" || d.Name() == "testdata" {
					return filepath.SkipDir
				}
				return nil
			}
			if !strings.HasSuffix(p, ".go") || strings.HasSuffix(p, "_test.go") {
				return nil
			}
			f, err := parser.ParseFile(fset, p, nil, parser.ParseComments)
			if err != nil {
				return err
			}
			out[strings.TrimPrefix(filepath.ToSlash(p), "../../")] = f
			return nil
		}))
	}
	return out
}

func repoFiles(t *testing.T) map[string]*ast.File {
	t.Helper()
	return parseTree(t, "../../internal", "../../cmd")
}

// TestGatexTripwire_Identities runs the identity matchers over the real tree.
func TestGatexTripwire_Identities(t *testing.T) {
	rules := realRules()
	for rel, f := range repoFiles(t) {
		for _, v := range scanFile(f, rel, rules) {
			t.Errorf("GATEX TRIPWIRE: %s\n  Login credentials must only be minted through AuthService.GenerateToken/GenerateTokenPair "+
				"(which run the GateX member guard). A new signer, a method value of the mint functions, or a direct refresh-token "+
				"persistence call can bypass it. Route the code through the guarded functions, or add this exact function to the "+
				"allowlist in gatex_tripwire_test.go after review.", v)
		}
	}
}

// TestGatexTripwire_SelfTest proves the matchers detect the known bypasses.
func TestGatexTripwire_SelfTest(t *testing.T) {
	rules := realRules()
	scan := func(rel, src string) []violation { return scanFile(parseSnippet(t, src), rel, rules) }

	// 1. method-value mint
	v := scan("internal/service/rogue.go", `package service
func (s *AuthService) rogue(u *User) {
	mint := s.GenerateTokenPair
	_, _ = mint(nil, u, "fam")
}`)
	require.NotEmpty(t, v, "method value of GenerateTokenPair must be flagged")
	v = scan("internal/service/rogue.go", `package service
var mintFn = (*AuthService).generateAccessToken
`)
	require.NotEmpty(t, v, "method expression of generateAccessToken must be flagged")

	// 2. aliased jwt import, manual signing
	v = scan("internal/service/rogue.go", `package service
import jwtv5 "github.com/golang-jwt/jwt/v5"
func rogue(secret []byte) (string, error) {
	tok := jwtv5.NewWithClaims(jwtv5.SigningMethodHS256, jwtv5.MapClaims{})
	return tok.SigningString()
}`)
	require.NotEmpty(t, v, "aliased jwt import must be flagged")
	v = scan("internal/service/rogue.go", `package service
import . "github.com/golang-jwt/jwt/v5"
func rogue() { _ = NewNumericDate }`)
	require.NotEmpty(t, v, "dot-import of jwt must be flagged")
	v = scan("internal/service/rogue.go", `package service
import "github.com/golang-jwt/jwt/v5"
func rogue() *jwt.Token { return nil }`)
	require.NotEmpty(t, v, "even a type reference to jwt in a non-allowlisted function is flagged")

	// 3. forging a family by direct persistence
	v = scan("internal/service/rogue.go", `package service
func (s *AuthService) rogue() {
	_ = s.refreshTokenCache.StoreRefreshToken(nil, "h", nil, 0)
	_, _ = s.generateRefreshToken(nil, nil, "fam")
	_ = s.refreshTokenCache.AddToFamilyTokenSet(nil, "fam", "h", 0)
}`)
	require.Len(t, v, 3)

	// 4. allowlist is per function, not per file
	require.Empty(t, scan("internal/service/auth_service.go", `package service
import "github.com/golang-jwt/jwt/v5"
func (s *AuthService) generateAccessToken() { _ = jwt.NewWithClaims }`))
	require.NotEmpty(t, scan("internal/service/auth_service.go", `package service
import "github.com/golang-jwt/jwt/v5"
func (s *AuthService) somethingElse() { _ = jwt.NewWithClaims }`))
	require.NotEmpty(t, scan("internal/service/vertex_service_account.go", `package service
import "github.com/golang-jwt/jwt/v5"
func otherVertexHelper() { _ = jwt.NewWithClaims }`), "vertex allowlist is tied to its function")
	require.Empty(t, scan("internal/service/vertex_service_account.go", `package service
import "github.com/golang-jwt/jwt/v5"
func exchangeVertexServiceAccountToken() { _ = jwt.NewWithClaims }`))

	// 5. top-level guard detection
	guards := guardNames
	top := func(body string) bool {
		f := parseSnippet(t, "package p\nfunc f() {\n"+body+"\n}")
		fd, ok := f.Decls[0].(*ast.FuncDecl)
		require.True(t, ok)
		return topLevelGuardPos(fd.Body, guards) != 0
	}
	require.True(t, top(`if err := checkGatexTokenGuard(ctx, u, ""); err != nil { return }`))
	require.True(t, top(`if checkGatexTokenGuard(ctx, u, "") != nil { return }`))
	require.True(t, top(`h := func() { if checkGatexTokenGuard(ctx, u, "") != nil { return } }`))
	require.False(t, top(`if cond { if checkGatexTokenGuard(ctx, u, "") != nil { return } }`), "nested in a conditional")
	require.False(t, top(`for { if checkGatexTokenGuard(ctx, u, "") != nil { return } }`), "nested in a loop")
	require.False(t, top(`if cond { _ = 1 } else if checkGatexTokenGuard(ctx, u, "") != nil { return }`), "else branch can be skipped")
	require.False(t, top(`if true { return }; x := func() { if cond { checkGatexTokenGuard(ctx, u, "") } }`), "nested inside a closure's conditional")
}

var guardNames = map[string]bool{
	"checkGatexTokenGuard": true, "CheckGatexTokenGuard": true, "GatexGuardUserID": true, "GatexGuardTargetUser": true,
}

func calleeName(c *ast.CallExpr) string {
	switch fn := c.Fun.(type) {
	case *ast.SelectorExpr:
		return fn.Sel.Name
	case *ast.Ident:
		return fn.Name
	}
	return ""
}

// guardIn finds a guard call in n without descending into nested blocks or
// closures (those are the parts that can be skipped).
func guardIn(n ast.Node, guards map[string]bool) token.Pos {
	var pos token.Pos
	if n == nil {
		return 0
	}
	ast.Inspect(n, func(x ast.Node) bool {
		switch c := x.(type) {
		case *ast.FuncLit, *ast.BlockStmt:
			return false
		case *ast.CallExpr:
			if guards[calleeName(c)] && pos == 0 {
				pos = c.Pos()
			}
		}
		return true
	})
	return pos
}

// topLevelGuardPos returns the position of a guard call that executes
// unconditionally: in a top-level statement of the body (for an if statement,
// its init or condition, never its branches), or likewise inside a closure
// defined by a top-level statement.
func topLevelGuardPos(body *ast.BlockStmt, guards map[string]bool) token.Pos {
	for _, st := range body.List {
		if ifs, ok := st.(*ast.IfStmt); ok {
			if p := guardIn(ifs.Init, guards); p != 0 {
				return p
			}
			if p := guardIn(ifs.Cond, guards); p != 0 {
				return p
			}
			continue
		}
		if p := guardIn(st, guards); p != 0 {
			return p
		}
		var found token.Pos
		ast.Inspect(st, func(x ast.Node) bool {
			if lit, ok := x.(*ast.FuncLit); ok {
				if p := topLevelGuardPos(lit.Body, guards); p != 0 && found == 0 {
					found = p
				}
				return false
			}
			return found == 0
		})
		if found != 0 {
			return found
		}
	}
	return 0
}

// TestGatexTripwire_GenerateTokenPairFamilyArgument: a non-empty family argument
// bypasses the guard, so only the refresh path and select-team may pass one.
func TestGatexTripwire_GenerateTokenPairFamilyArgument(t *testing.T) {
	allowed := sites(
		"internal/service/auth_service.go:RefreshTokenPair", // upstream refresh keeps the stored family
		"internal/gatex/authsvc/selectteam.go:SelectTeam",   // GateX mints with its own family
	)
	for rel, f := range repoFiles(t) {
		for _, d := range f.Decls {
			fd, ok := d.(*ast.FuncDecl)
			if !ok || fd.Body == nil {
				continue
			}
			ast.Inspect(fd.Body, func(n ast.Node) bool {
				c, ok := n.(*ast.CallExpr)
				if !ok || calleeName(c) != "GenerateTokenPair" || len(c.Args) != 3 {
					return true
				}
				if lit, ok := c.Args[2].(*ast.BasicLit); ok && lit.Value == `""` {
					return true
				}
				if key := rel + ":" + fd.Name.Name; !allowed[key] {
					t.Errorf("GATEX TRIPWIRE: %s calls GenerateTokenPair with a non-empty family argument, which bypasses the "+
						"GateX member guard. Pass the literal \"\" for logins, or allowlist this site after review.", key)
				}
				return true
			})
		}
	}
}

// TestGatexTripwire_GuardRequiredFlagWrites: only gatex_hook.go (and the
// test-build-only helper) may write the fail-closed flag.
func TestGatexTripwire_GuardRequiredFlagWrites(t *testing.T) {
	allowed := sites("internal/service/gatex_hook.go", "internal/service/gatex_hook_testonly.go")
	for rel, f := range repoFiles(t) {
		ast.Inspect(f, func(n ast.Node) bool {
			c, ok := n.(*ast.CallExpr)
			if !ok {
				return true
			}
			sel, ok := c.Fun.(*ast.SelectorExpr)
			if !ok {
				return true
			}
			if id, ok := sel.X.(*ast.Ident); ok && id.Name == "gatexGuardRequired" && sel.Sel.Name != "Load" && !allowed[rel] {
				t.Errorf("GATEX TRIPWIRE: %s writes gatexGuardRequired; only gatex_hook.go may switch the fail-closed flag", rel)
			}
			return true
		})
	}
	src, err := os.ReadFile("gatex_hook_testonly.go")
	require.NoError(t, err)
	require.True(t, strings.HasPrefix(string(src), "//go:build unit || integration"), "the flag reset helper must only compile into test builds")
	prod, err := os.ReadFile("gatex_hook.go")
	require.NoError(t, err)
	require.NotContains(t, string(prod), "SetGatexTokenGuardRequired", "no exported way to clear the flag in production")
}

func TestGatexTripwire_HookMarkerTable(t *testing.T) {
	want := map[string]int{
		"internal/service/auth_service.go":            8, // +2 (GateX): gatex_registration.go, gatex_shared_session.go // GenerateToken, GenerateTokenPair, preparePasswordReset, LoginOrRegisterOAuth, loginOrRegisterOAuthWithTokenPair, ResetPassword
		"internal/service/setting_features.go":        1, // GateX: registration closed (gatex_registration.go)
		"internal/service/setting_public.go":          1, // GateX: registration closed (gatex_registration.go)
		"internal/service/auth_email_oauth_auto.go":   1,
		"internal/service/auth_oauth_email_flow.go":   2, // ValidatePasswordCredentials, RecordSuccessfulLogin
		"internal/service/passkey.go":                 1,
		"internal/service/api_key_service.go":         2, // Update, Delete: the key guards (admin lock), not token-issue paths
		"internal/handler/auth_handler.go":            1,
		"internal/handler/auth_oauth_pending_flow.go": 2,
		"internal/handler/auth_wechat_oauth.go":       1,
		"internal/service/gatex_settings.go":          1, // GateX-owned file: per-key settings writes for 系统设置 (refreshCachedSettings)
		// Rate-limit policies: the per-request admission (after upstream RPM), the token count after
		// billing (repo and legacy paths), the 429 rendering, an OpenAI WebSocket session's first-turn
		// close and later turns, and the ops error log's "local business limit" classification.
		"internal/service/billing_cache_service.go":            1,
		"internal/service/gateway_usage_billing.go":            5,  // + routing health telemetry + QoS usage meta sidecar hook
		"internal/service/group.go":                            1,  // QoS billing multiplier on token multiplier
		"internal/service/gateway_profit_control.go":           1,  // QoS billing multiplier in profit control threshold
		"internal/service/openai_profit_control.go":            2,  // QoS billing multiplier in profit control gate & threshold
		"internal/handler/gateway_handler.go":                  5,  // + preserve QoS error messages after classifyNoAccountErrorFromGin + QoS 429 system log skip
		"internal/handler/gateway_handler_chat_completions.go": 1,  // QoS 429 system log skip
		"internal/handler/gateway_handler_responses.go":        1,  // QoS 429 system log skip
		"internal/handler/gateway_systemone.go":                1,  // QoS 429 system log skip
		"internal/handler/no_account_error.go":                 1,  // gatexClassifyNoAccountError override for fallback/zero-capacity errors
		"internal/handler/openai_gateway_handler.go":           13, // + member model grants on WS later turns + WS exact-case allowlist + route check + image slot + cross-model fallback + QoS 429 skip + immutable QoS billing snapshot + WS requested model for QoS
		"internal/handler/openai_chat_completions.go":          1,  // cross-model fallback on ChatCompletions
		"internal/handler/ops_error_logger.go":                 6,  // + live in-flight notes + worker cap + QoS 429 folding
		// QoS concurrency bridge, execution release guard, slot acquisition order, and error rendering.
		"internal/handler/gateway_helper.go":                 4,
		"internal/handler/openai_images.go":                  1,
		"internal/handler/grok_media.go":                     1,
		"internal/handler/gemini_v1beta_handler.go":          2, // + QoS 429 system log skip
		"internal/handler/gemini_cached_contents_handler.go": 1, // + QoS 429 system log skip
		"internal/handler/concurrency_error_response.go":     1,
		// Unified routing engine & full-protocol execution telemetry across OpenAI and Gateway pipelines.
		"internal/service/openai_account_scheduler.go":    10, // + GateX engine forces the advanced scheduler; soft sticky no longer short-circuits; QoS skip/strong-sticky timeout cap
		"internal/service/gateway_scheduling.go":          8,  // + engine bypass of layer 1.5 legacy sticky, Gatex routing invocation, skip account wait (all paths), fail-open account slot acquire
		"internal/service/openai_gateway_scheduling.go":   5,  // fail-open account slot acquire + transient DB recheck snapshot fallback + QoS skip account wait (non-batch/L1/L3)
		"internal/service/openai_ws_forwarder_support.go": 1,  // QoS strong-sticky wait timeout cap
		"internal/service/ops_metrics_collector.go":       1,  // QoS live waiting total aggregated into concurrency_queue_depth
		"internal/service/openai_gateway_usage.go":        3,  // passthrough usage + routing health telemetry before simple-mode early return
		"internal/service/ops_upstream_context.go":        1,
		// Stream truth (gatex_stream_truth.go): the first token is the first output frame, and a stream
		// the upstream left silent until the client gave up is an upstream failure, not a success.
		"internal/service/openai_gateway_chat_completions_raw.go": 3,
		"internal/service/openai_stream_read_error.go":            1,
		// Gateway chains: the request-log tap and the member model grants around the group allowlist,
		// the public group's route check in the two composite route middlewares, the
		// fixed-path passthrough routes of gatex.fixed_passthrough (routes/gatex_custom_passthrough.go),
		// /v1/rerank (its text body limit, its route, and its composite route endpoint: embeddings),
		// and the OpenAI-only endpoints' platform gate, which lets a composite call without a readable
		// model reach the handler's 400 (middleware.GatexCompositeModelUnreadable).
		"internal/server/routes/gateway.go": 9,
		// Passthrough (service/gatex_custom_passthrough.go): the passthrough capability, the
		// zero-cost RecordOnly usage row (field and cost), and no balance gate on the key for a
		// call that is never charged.
		"internal/service/account.go":                1,
		"internal/server/middleware/api_key_auth.go": 1,
		// Rerank (/v1/rerank, served like embeddings): its inbound endpoint name, the handler that
		// shares the embeddings path, and in the service the endpoint switch and the token count read
		// from meta.tokens / meta.billed_units.
		"internal/handler/endpoint.go":          1,
		"internal/handler/openai_embeddings.go": 1,
		"internal/service/openai_embeddings.go": 2,
		// Chat <-> Responses usage conversion keeps image/audio input counts.
		"internal/pkg/apicompat/types.go":                            1,
		"internal/pkg/apicompat/chatcompletions_responses_bridge.go": 1,
		"internal/pkg/apicompat/responses_to_chatcompletions.go":     1,
		// Catalog aliases (映射): the user's own records list (GET /usage, not the dashboard) finds a
		// standard model's alias calls (usagestats.ModelSourceGatexAnyName; predicate in
		// repository/gatex_usage_model_filter.go),
		// and the model plaza and the 可用渠道 page list the public group's models through the
		// member's grants projection.
		"internal/handler/usage_handler.go":     1,
		"internal/repository/usage_log_repo.go": 2,
		// RPM / TPM (系统指标): TPM sums all four token kinds, cache included, like every other token total.
		"internal/repository/usage_log_repo_dashboard.go": 1,
		"internal/handler/model_plaza_handler.go":         1,
		"internal/handler/available_channel_handler.go":   1,
		// Pause probe (internal/gatex/pauseprobe): the GateX-owned per-kind clears and the note that
		// tells the 429 fallback (no reset time) from an upstream rate-limit window.
		"internal/service/gatex_pause_probe.go": 1,
		"internal/service/gatex_403_policy.go":  1,
		"internal/service/ratelimit_service.go": 27, // 1 pause probe + 2 OpenAI 403 policy + 24 automatic-pause caps (gatex_auto_pause.go)
		// Missing user message (gatex_fill_user.go): an account that asks for it gets an empty user
		// message on a Chat Completions request that has none, before any protocol routing.
		"internal/service/openai_gateway_chat_completions.go": 1,
		// Reasoning alias normalization & per-model parameter mapping (gatex_reasoning.go).
		"internal/handler/composite_platform.go":                       5,
		"internal/service/openai_gateway_messages.go":                  1,
		"internal/service/openai_gateway_messages_chat_fallback.go":    1,
		"internal/service/openai_gateway_cc_pipeline.go":               1,
		"internal/service/openai_gateway_forward.go":                   1,
		"internal/service/openai_gateway_passthrough.go":               1,
		"internal/service/openai_gateway_messages_anthropic_native.go": 1,
		"internal/service/gateway_upstream_request.go":                 1,
		"internal/service/gateway_anthropic_passthrough.go":            1,
		// Automatic pauses (gatex_auto_pause.go): every pause the system sets by itself lasts at most
		// 5 minutes; the call sites cap the deadline once so the runtime block, caches and logs agree
		// with the stored one, and the administrator threshold writes are marked exempt.
		"internal/service/gatex_auto_pause.go":                      1,
		"internal/service/account_test_service.go":                  1,
		"internal/service/antigravity_credits_overages.go":          1,
		"internal/service/antigravity_gateway_retry.go":             4,
		"internal/service/antigravity_internal500_penalty.go":       2,
		"internal/service/antigravity_token_provider.go":            1,
		"internal/service/cline_usage.go":                           2,
		"internal/service/cn_provider_balance_check_service.go":     1,
		"internal/service/gateway_upstream_transport_error.go":      1,
		"internal/service/gemini_messages_compat_service.go":        4,
		"internal/service/grok_credential_failure.go":               1,
		"internal/service/grok_model_quota_block.go":                2,
		"internal/service/grok_team_rate_limit.go":                  2,
		"internal/service/openai_account_runtime_block_fastpath.go": 2,
		"internal/service/openai_apikey_health_breaker.go":          1,
		"internal/service/openai_gateway_grok.go":                   2,
		"internal/service/openai_images_responses.go":               1,
		"internal/service/openai_proxy_stream_circuit.go":           1,
		"internal/service/openai_upstream_transport_error.go":       1,
		"internal/service/ratelimit_cline.go":                       1,
		"internal/service/ratelimit_cn_providers.go":                4,
		"internal/service/ratelimit_command_code.go":                3,
		"internal/service/ratelimit_service_ollama_429.go":          2,
		"internal/service/token_refresh_service.go":                 1,
		"internal/repository/account_repo.go":                       20, // +5 QoS account change hooks (sync/delete/bulk/auto-pause/re-enable)
		"internal/repository/openai_403_counter_cache.go":           2,  // single-key cooldown gate + dual single-key DEL (gatex_403_policy.go)
		"internal/repository/temp_unsched_cache.go":                 2,  // the third mention is inside the Lua script
		"internal/repository/gatex_auto_pause.go":                   2,
	}
	got := map[string]int{}
	for rel, f := range repoFiles(t) {
		for _, cg := range f.Comments {
			for _, c := range cg.List {
				if strings.Contains(c.Text, "GATEX-HOOK") {
					got[rel]++
				}
			}
		}
	}
	for file, n := range want {
		require.Equal(t, n, got[file], "%s: expected %d GATEX-HOOK markers (an upstream merge dropped or duplicated one)", file, n)
	}
	for file := range got {
		inAuth := strings.HasPrefix(file, "internal/service/") || strings.HasPrefix(file, "internal/handler/")
		if _, ok := want[file]; !ok && inAuth && path.Base(file) != "gatex_hook.go" {
			t.Errorf("%s carries an unexpected GATEX-HOOK marker; add it to the table deliberately", file)
		}
	}
}

// TestGatexTripwire_ModelGrantHooks: the member model grants wrap the one
// group allowlist every gateway chain shares, and the WebSocket session's
// later turns re-project it. An upstream merge that renames either line must
// fail here, not silently open granted models to every member.
func TestGatexTripwire_ModelGrantHooks(t *testing.T) {
	routes, err := os.ReadFile("../server/routes/gateway.go")
	require.NoError(t, err)
	require.Equal(t, 1, strings.Count(string(routes), "groupModelAllowlist := middleware.GatexModelGrants(middleware.GroupModelAllowlist()) // GATEX-HOOK"))
	require.Equal(t, 1, strings.Count(string(routes), "middleware.GroupModelAllowlist()"), "the allowlist is built once, wrapped")
	ws, err := os.ReadFile("../handler/openai_gateway_handler.go")
	require.NoError(t, err)
	require.Equal(t, 1, strings.Count(string(ws), "blockedModelAllowlistCandidate(middleware2.GatexProjectGroup(apiKey.Group, apiKey.UserID), candidates)"))
	require.Equal(t, 3, strings.Count(string(ws), "blockedModelAllowlistCandidate("),
		"the definition, the first frame (gin-key copy) and later turns (re-projected)")
	// The route a composite call is served through: checked in both composite
	// route middlewares and on a WebSocket session's first frame and later turns.
	require.Equal(t, 2, strings.Count(string(routes), "if middleware.GatexRefuseRoute(c, apiKey, model, decision) { // GATEX-HOOK"))
	require.Equal(t, 2, strings.Count(string(routes), "resolver.Resolve("), "every composite resolution of the routes is checked")
	refuse := strings.Index(string(routes), "if middleware.GatexRefuseRoute(c, apiKey, model, decision) { // GATEX-HOOK")
	ambiguous := strings.Index(string(routes), "if decision.OAuthAmbiguous() {")
	require.Equal(t, 1, strings.Count(string(routes), "if decision.OAuthAmbiguous() {"))
	require.True(t, refuse >= 0 && refuse < ambiguous, "the public group's refusal precedes the 400 that names the group's accounts")
	require.Equal(t, 1, strings.Count(string(ws), "gatexWSRouteRefusal(c, apiKey, reqModel, decision)"))
	require.Equal(t, 1, strings.Count(string(ws), "gatexWSRouteRefusal(c, apiKey, model, gatexWSSessionRoute(ctx))"))
	require.Equal(t, 1, strings.Count(string(ws), "h.compositeResolver.Resolve("), "the session resolves its route once")
}

// TestGatexTripwire_GuardPlacement checks, per upstream function, that the guard
// executes unconditionally (top-level control flow) and before the first write.
// This is how the OAuth, passkey, pending-flow and WeChat paths are verified
// where they cannot be driven without a browser or an authenticator.
func TestGatexTripwire_GuardPlacement(t *testing.T) {
	type rule struct {
		file, fn string
		before   func(name string) bool // callee names the guard must precede
		// nestedOK allows the guard inside a conditional block; only used where
		// the upstream function wraps its whole body in a nil check (justified).
		nestedOK bool
	}
	in := func(names ...string) func(string) bool {
		return func(n string) bool {
			for _, x := range names {
				if n == x {
					return true
				}
			}
			return false
		}
	}
	writePrefix := func(n string) bool {
		for _, p := range []string{"Update", "Create", "Set", "Apply", "Save", "Delete", "ensure"} {
			if strings.HasPrefix(n, p) {
				return true
			}
		}
		return false
	}
	rules := []rule{
		{"internal/service/auth_email_oauth_auto.go", "loginOrRegisterVerifiedEmailOAuth", in("ensureEmailOAuthIdentity", "ApplyProviderDefaultSettingsOnFirstBind", "RecordSuccessfulLogin", "Update", "GenerateTokenPair"), false},
		{"internal/service/auth_service.go", "LoginOrRegisterOAuth", in("Update", "GenerateToken"), false},
		{"internal/service/auth_service.go", "loginOrRegisterOAuthWithTokenPair", in("Update", "applyOAuthSignupPromoCode", "GenerateTokenPair"), false},
		{"internal/service/auth_service.go", "ResetPassword", in("HashPassword", "Update", "RevokeAllUserSessions"), false},
		{"internal/service/auth_service.go", "GenerateToken", in("generateAccessToken", "randomHexString"), false},
		{"internal/service/auth_service.go", "GenerateTokenPair", in("generateAccessToken", "generateRefreshToken"), false},
		{"internal/service/auth_oauth_email_flow.go", "ValidatePasswordCredentials", in("CheckPassword"), false},
		// RecordSuccessfulLogin wraps its user load in `if s != nil && s.userRepo != nil`; the guard
		// needs the loaded user, so it is necessarily inside that block. Without a repo there is no
		// user to guard and touchUserLogin has nothing to touch.
		{"internal/service/auth_oauth_email_flow.go", "RecordSuccessfulLogin", in("backfillEmailIdentityOnSuccessfulLogin", "touchUserLogin"), true},
		{"internal/service/passkey.go", "FinishLogin", in("UpdateCredential", "loadWebAuthnUser"), false},
		{"internal/handler/auth_handler.go", "respondWithTokenPair", in("GenerateTokenPair", "GenerateToken"), false},
		{"internal/handler/auth_oauth_pending_flow.go", "applyPendingOAuthBindingTx", func(n string) bool { return writePrefix(n) || n == "ensurePendingOAuthIdentityForUser" }, false},
		{"internal/handler/auth_oauth_pending_flow.go", "ExchangePendingOAuthCompletion", in("applyPendingOAuthAdoption", "upsertPendingOAuthAdoptionDecision", "ConsumeBrowserSession", "GenerateTokenPair", "RecordSuccessfulLogin"), false},
		// The guard sits in the one branch (existing identity user) that writes identity metadata,
		// directly before the write, so it is necessarily inside that branch.
		{"internal/handler/auth_wechat_oauth.go", "WeChatOAuthCallback", in("ensureWeChatRuntimeIdentityBinding", "createWeChatPendingSession"), true},
	}
	files := repoFiles(t)
	for _, r := range rules {
		f := files[r.file]
		require.NotNil(t, f, r.file)
		var fd *ast.FuncDecl
		for _, d := range f.Decls {
			if x, ok := d.(*ast.FuncDecl); ok && x.Name.Name == r.fn {
				fd = x
			}
		}
		require.NotNil(t, fd, "%s:%s not found", r.file, r.fn)

		var guard token.Pos
		if r.nestedOK {
			ast.Inspect(fd.Body, func(n ast.Node) bool {
				if c, ok := n.(*ast.CallExpr); ok && guardNames[calleeName(c)] && (guard == 0 || c.Pos() < guard) {
					guard = c.Pos()
				}
				return true
			})
		} else {
			guard = topLevelGuardPos(fd.Body, guardNames)
		}
		require.NotZero(t, guard, "%s:%s lost its GateX guard call, or it is no longer on the unconditional path", r.file, r.fn)
		ast.Inspect(fd.Body, func(n ast.Node) bool {
			c, ok := n.(*ast.CallExpr)
			if !ok || guardNames[calleeName(c)] {
				return true
			}
			if r.before(calleeName(c)) {
				require.Less(t, int(guard), int(c.Pos()), "%s:%s: guard must run before %s", r.file, r.fn, calleeName(c))
			}
			return true
		})
	}
}
