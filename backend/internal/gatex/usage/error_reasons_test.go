//go:build unit

package usage

import (
	"fmt"
	"strings"
	"testing"

	"github.com/lib/pq"
	"github.com/stretchr/testify/require"
)

// The rows the gateway really writes (handler/ops_error_logger.go and the
// handlers it records for), each with the class and the reason it gets.
func TestClassifyRealRows(t *testing.T) {
	up := func(status, code int, typ, marker string) errorSignature {
		return errorSignature{Status: status, Code: code, Phase: "upstream", Type: typ, Owner: "provider", Marker: marker}
	}
	limited := func(status int, phase, typ, owner, marker string) errorSignature {
		return errorSignature{Status: status, Code: status, Phase: phase, Type: typ, Owner: owner, Limited: true, Marker: marker}
	}
	own := func(status int, phase, typ, owner, marker string) errorSignature {
		return errorSignature{Status: status, Code: status, Phase: phase, Type: typ, Owner: owner, Marker: marker}
	}
	for name, c := range map[string]struct {
		sig           errorSignature
		class, reason string
	}{
		// failover exhausted: the gateway answers 502, the upstream said 500 (mapUpstreamError)
		"upstream 500":               {up(502, 500, "upstream_error", ""), ClassUpstream, ReasonUpstreamServerError},
		"upstream 503":               {up(502, 503, "upstream_error", ""), ClassUpstream, ReasonUpstreamServerError},
		"upstream 429":               {up(429, 429, "rate_limit_error", ""), ClassUpstream429, ReasonUpstreamRateLimited},
		"upstream 529":               {up(503, 529, "overloaded_error", ""), ClassUpstream529, ReasonUpstreamOverloaded},
		"upstream overloaded 503":    {up(503, 503, "overloaded_error", ""), ClassUpstream, ReasonUpstreamOverloaded},
		"upstream overloaded words":  {up(502, 500, "upstream_error", markOverloaded), ClassUpstream, ReasonUpstreamOverloaded},
		"upstream 401":               {up(502, 401, "upstream_error", ""), ClassUpstream, ReasonUpstreamAuth},
		"upstream 403":               {up(502, 403, "upstream_error", ""), ClassUpstream, ReasonUpstreamAuth},
		"upstream out of credit 400": {up(400, 400, "invalid_request_error", markBalance), ClassUpstream, ReasonUpstreamAuth},
		"account credential failure": {errorSignature{Status: 502, Code: 502, Phase: "account_auth", Type: "upstream_error", Owner: "provider"}, ClassUpstream, ReasonUpstreamAuth},
		"upstream 504":               {up(502, 504, "upstream_error", ""), ClassUpstream, ReasonUpstreamTimeout},
		"stream interval timeout":    {up(502, 502, "upstream_error", markTimeout), ClassUpstream, ReasonUpstreamTimeout},
		"connection refused":         {up(502, 502, "upstream_error", markConnection), ClassUpstream, ReasonUpstreamTimeout},
		"upstream status 0":          {up(502, 0, "upstream_error", ""), ClassUpstream, ReasonUpstreamTimeout},
		// no upstream status: the gateway's 502 for an upstream that never answered
		"no upstream answer":         {errorSignature{Status: 502, Code: 502, Phase: "upstream", Type: "upstream_error", Owner: "provider", NoUpstreamCode: true}, ClassUpstream, ReasonUpstreamTimeout},
		"no upstream answer, 429":    {errorSignature{Status: 429, Code: 429, Phase: "upstream", Type: "rate_limit_error", Owner: "provider", NoUpstreamCode: true}, ClassUpstream429, ReasonUpstreamRateLimited},
		"no upstream answer, stream": {errorSignature{Status: 200, Code: 200, Phase: "upstream", Type: "upstream_error", Owner: "provider", NoUpstreamCode: true}, ClassStreamFailed, ReasonUpstreamTimeout},
		"upstream prompt too long":   {up(400, 400, "invalid_request_error", markTooLarge), ClassUpstream, ReasonRequestTooLarge},
		"upstream 413":               {up(413, 413, "invalid_request_error", ""), ClassUpstream, ReasonRequestTooLarge},
		"upstream 400":               {up(400, 400, "invalid_request_error", ""), ClassUpstream, ReasonUpstreamRejected},
		"upstream 404 model":         {up(404, 404, "not_found_error", markModelMissing), ClassUpstream, ReasonModelNotFound},
		"upstream 404":               {up(404, 404, "not_found_error", ""), ClassUpstream, ReasonUpstreamRejected},
		"model missing, no answer":   {errorSignature{Status: 404, Code: 404, Phase: "upstream", Type: "not_found_error", Owner: "provider", Marker: markModelMissing, NoUpstreamCode: true}, ClassUpstream, ReasonModelNotFound},
		"upstream content policy":    {up(403, 403, "permission_error", markContent), ClassUpstream, ReasonContentBlocked},
		"left after upstream failed": {up(499, 502, "upstream_error", ""), ClassUpstream, ReasonClientClosed},
		"upstream strange code":      {up(502, 302, "upstream_error", ""), ClassUpstream, ReasonOther},

		// business-limited (outside the SLA)
		"user concurrency":     {limited(429, "request", "rate_limit_error", "client", markUserLimit), ClassBusinessLimited, ReasonUserLimit},
		"queue full":           {limited(429, "request", "rate_limit_error", "client", markUserLimit), ClassBusinessLimited, ReasonUserLimit},
		"gatex rate limit":     {limited(429, "request", "api_error", "client", markUserLimit), ClassBusinessLimited, ReasonUserLimit},
		"account concurrency":  {limited(429, "request", "rate_limit_error", "client", markNoAccount), ClassBusinessLimited, ReasonNoAvailableAccount},
		"routing capacity":     {limited(503, "routing", "api_error", "platform", ""), ClassBusinessLimited, ReasonNoAvailableAccount},
		"all accounts limited": {limited(429, "routing", "rate_limit_error", "platform", markNoAccount), ClassBusinessLimited, ReasonNoAvailableAccount},
		"model not configured": {limited(404, "routing", "model_not_found", "platform", markModelMissing), ClassBusinessLimited, ReasonModelNotFound},
		"insufficient balance": {limited(403, "request", "billing_error", "client", markBalance), ClassBusinessLimited, ReasonBalance},
		"key quota exhausted":  {limited(429, "request", "subscription_error", "client", markBalance), ClassBusinessLimited, ReasonBalance},
		"query api key":        {limited(400, "request", "invalid_request_error", "client", ""), ClassBusinessLimited, ReasonInvalidRequest},
		// gateway_handler_responses.go:126, not marked: classifyOpsPhase's local
		// business limit, phase request (upstream ops_error_logger_test.go "group
		// claude code only feature gate")
		"claude code only group": {limited(403, "request", "permission_error", "client", markAccess), ClassBusinessLimited, ReasonAccessDenied},

		// What classifyOpsErrorLog writes for a rejection marked with
		// service.MarkOpsClientBusinessLimited: phase "auth" whatever the type
		// (ops_error_logger.go:2252; upstream TestClassifyOpsIPRestrictionAccessDeniedExcludedFromSLA,
		// TestClassifyOpsClientBusinessLimitedMarkerExcludesCustomPolicyDenialFromSLA),
		// owner client; the type is the body's, api_error for the middleware's {code, message}.
		"invalid api key (middleware)":   {limited(401, "auth", "api_error", "client", markAPIKey), ClassBusinessLimited, ReasonAPIKey},
		"authentication_error":           {limited(401, "auth", "authentication_error", "client", ""), ClassBusinessLimited, ReasonAPIKey},
		"group disabled":                 {limited(403, "auth", "api_error", "client", markAPIKey), ClassBusinessLimited, ReasonAPIKey},
		"key without a group":            {limited(403, "auth", "api_error", "client", markAPIKey), ClassBusinessLimited, ReasonAPIKey},
		"ip restriction":                 {limited(403, "auth", "api_error", "client", markAccess), ClassBusinessLimited, ReasonAccessDenied},
		"images api not on the platform": {limited(404, "auth", "not_found_error", "client", markAccess), ClassBusinessLimited, ReasonAccessDenied},
		"unsupported responses subpath":  {limited(404, "auth", "not_found_error", "client", ""), ClassBusinessLimited, ReasonAccessDenied},
		"beta policy, default message":   {limited(400, "auth", "invalid_request_error", "client", markAccess), ClassBusinessLimited, ReasonAccessDenied},
		"beta policy, admin's message":   {limited(400, "auth", "invalid_request_error", "client", ""), ClassBusinessLimited, ReasonAccessDenied},
		"reasoning effort policy":        {limited(403, "auth", "permission_error", "client", markAccess), ClassBusinessLimited, ReasonAccessDenied},
		"image generation off (marked)":  {limited(400, "auth", "invalid_request_error", "client", markAccess), ClassBusinessLimited, ReasonAccessDenied},
		"auth, a model not configured":   {limited(404, "auth", "not_found_error", "client", markModelMissing), ClassBusinessLimited, ReasonModelNotFound},
		// group_model_allowlist.go:84 (ingress, phase request): Anthropic and OpenAI forms
		"model not in the group's allowlist":         {limited(404, "request", "not_found_error", "client", markAccess), ClassBusinessLimited, ReasonAccessDenied},
		"model not in the group's allowlist, openai": {limited(404, "request", "invalid_request_error", "client", markAccess), ClassBusinessLimited, ReasonAccessDenied},
		// gatex_model_grants.go: the public group refusing a route or an unserved endpoint (local model
		// configuration + IngressRejectModelNotAllowed: the type's phase); Gemini's shape has no type (api_error,
		// internal). Should a path log it as routing, its words still say a refusal, not routing capacity.
		"public group refuses, gemini":        {limited(404, "internal", "api_error", "platform", markAccess), ClassBusinessLimited, ReasonAccessDenied},
		"public group refuses, phase routing": {limited(404, "routing", "api_error", "platform", markAccess), ClassBusinessLimited, ReasonAccessDenied},
		// A local model configuration refusal: phase "routing", owner platform
		// (ops_error_logger.go:2245), not routing capacity.
		"image size the group cannot serve": {limited(400, "routing", "invalid_request_error", "platform", ""), ClassBusinessLimited, ReasonInvalidRequest},
		"composite model ambiguous":         {limited(400, "routing", "invalid_request_error", "platform", ""), ClassBusinessLimited, ReasonInvalidRequest},

		"cyber non-stream":       {errorSignature{Status: 400, Code: 400, Phase: "request", Type: "cyber_policy", Owner: "provider", Limited: true}, ClassBusinessLimited, ReasonContentBlocked},
		"cyber session blocked":  {limited(403, "request", "cyber_policy_session_blocked", "platform", ""), ClassBusinessLimited, ReasonContentBlocked},
		"limited, nothing known": {limited(418, "request", "api_error", "client", ""), ClassBusinessLimited, ReasonOther},

		// the gateway's own (SLA)
		"no available accounts": {own(503, "routing", "api_error", "platform", markNoAccount), ClassPlatform, ReasonNoAvailableAccount},
		"internal error":        {own(500, "internal", "api_error", "platform", ""), ClassPlatform, ReasonPlatformInternal},
		"waiting, caller left":  {own(499, "internal", "api_error", "platform", markClientClosed), ClassPlatform, ReasonClientClosed},
		"routing, model 404":    {own(404, "routing", "model_not_found", "platform", markModelMissing), ClassPlatform, ReasonModelNotFound},

		// the request's own (SLA, as upstream counts it)
		"bad body":         {own(400, "request", "invalid_request_error", "client", ""), ClassClient, ReasonInvalidRequest},
		"not found":        {own(404, "request", "not_found_error", "client", ""), ClassClient, ReasonInvalidRequest},
		"payload too big":  {own(413, "request", "invalid_request_error", "client", markTooLarge), ClassClient, ReasonRequestTooLarge},
		"feature disabled": {own(403, "request", "permission_error", "client", markAccess), ClassClient, ReasonAccessDenied},
		"forbidden":        {own(403, "request", "api_error", "client", ""), ClassClient, ReasonAccessDenied},
		"auth, not local":  {own(401, "auth", "authentication_error", "client", ""), ClassClient, ReasonAPIKey},
		"model missing":    {own(404, "request", "model_not_found", "client", ""), ClassClient, ReasonModelNotFound},
		"billing":          {own(402, "request", "billing_error", "client", ""), ClassClient, ReasonBalance},
		"user rate limit":  {own(429, "request", "rate_limit_error", "client", ""), ClassClient, ReasonUserLimit},
		"client gone":      {own(499, "request", "api_error", "client", ""), ClassClient, ReasonClientClosed},
		// no owner, or one upstream does not write: the platform's (migration 038)
		"no owner, 500":      {own(500, "internal", "api_error", "", ""), ClassPlatform, ReasonPlatformInternal},
		"unknown owner, 400": {own(400, "request", "invalid_request_error", "sub2api", ""), ClassPlatform, ReasonPlatformInternal},
		"content, client":    {own(400, "request", "invalid_request_error", "client", markContent), ClassClient, ReasonContentBlocked},

		// status < 400: logOpsRecoveredUpstream's rows ("Recovered ...")
		"recovered failover":    {errorSignature{Status: 200, Code: 502, Phase: "upstream", Type: "upstream_error", Owner: "provider", Recovered: true}, classRecovered, ""},
		"recovered 429":         {errorSignature{Status: 200, Code: 429, Phase: "upstream", Type: "upstream_error", Owner: "provider", Recovered: true}, classRecovered, ""},
		"recovered account":     {errorSignature{Status: 200, Code: 401, Phase: "account_auth", Type: "upstream_error", Owner: "provider", Recovered: true}, classRecovered, ""},
		"cyber in a stream":     {errorSignature{Status: 200, Code: 200, Phase: "request", Type: "cyber_policy", Owner: "provider", Limited: true}, ClassStreamBlocked, ReasonContentBlocked},
		"cyber in a stream too": {errorSignature{Status: 200, Code: 200, Phase: "request", Type: "cyber_policy", Owner: "client", Limited: true}, ClassStreamBlocked, ReasonContentBlocked},
		// status < 400: logOpsStreamError's rows, a failure sent inside a started
		// stream (gateway_handler.go handleStreamingAwareErrorWithCode), with the
		// wire status 200 and the upstream status of the context
		"every account failed in a stream":  {errorSignature{Status: 200, Code: 500, Phase: "upstream", Type: "upstream_error", Owner: "provider"}, ClassStreamFailed, ReasonUpstreamServerError},
		"upstream 429 in a stream":          {errorSignature{Status: 200, Code: 429, Phase: "upstream", Type: "rate_limit_error", Owner: "provider"}, ClassStreamFailed, ReasonUpstreamRateLimited},
		"queue full in a stream":            {errorSignature{Status: 200, Code: 200, Phase: "request", Type: "rate_limit_error", Owner: "client", Limited: true, Marker: markUserLimit}, ClassStreamFailed, ReasonUserLimit},
		"no available accounts in a stream": {errorSignature{Status: 200, Code: 200, Phase: "routing", Type: "api_error", Owner: "platform", Limited: true, Marker: markNoAccount}, ClassStreamFailed, ReasonNoAvailableAccount},
		"internal error in a stream":        {errorSignature{Status: 200, Code: 200, Phase: "internal", Type: "api_error", Owner: "platform"}, ClassStreamFailed, ReasonPlatformInternal},
		"bad request in a stream":           {errorSignature{Status: 200, Code: 200, Phase: "request", Type: "invalid_request_error", Owner: "client"}, ClassStreamFailed, ReasonInvalidRequest},
		// a provider row without the prefix is not recovered, whatever its status
		"provider 200, no prefix": {errorSignature{Status: 200, Code: 502, Phase: "upstream", Type: "upstream_error", Owner: "provider"}, ClassStreamFailed, ReasonUpstreamServerError},
	} {
		class, reason := classify(c.sig)
		require.Equal(t, c.class, class, name)
		require.Equal(t, c.reason, reason, name)
	}
}

// The classes follow upstream's overview predicates exactly.
func TestClassOfMatchesUpstreamPredicates(t *testing.T) {
	for _, status := range []int{0, 200, 399, 400, 429, 499, 500, 502, 529} {
		for _, code := range []int{0, 200, 400, 429, 500, 529} {
			for _, owner := range []string{"", "client", "platform", "provider", "other"} {
				for _, limited := range []bool{false, true} {
					for _, typ := range []string{"upstream_error", "cyber_policy"} {
						for _, recovered := range []bool{false, true} {
							s := errorSignature{Status: status, Code: code, Owner: owner, Limited: limited, Type: typ, Recovered: recovered}
							class := classOf(s)
							name := fmt.Sprintf("%+v: %s", s, class)
							failed := status >= 400
							upstreamRow := owner == "provider" && !limited
							// upstream's error_total, business_limited, error_sla
							require.Equal(t, failed && limited, class == ClassBusinessLimited, name)
							sla := class == ClassUpstream || class == ClassUpstream429 || class == ClassUpstream529 || class == ClassPlatform || class == ClassClient
							require.Equal(t, failed && !limited, sla, name)
							// the others are status < 400 rows
							require.Equal(t, !failed, class == classRecovered || class == ClassStreamFailed || class == ClassStreamBlocked, name)
							// upstream's upstream_429 / 529 / excl: the failed ones in a class,
							// the others recovered or the provider part of stream_failed
							apart := class == classRecovered || (class == ClassStreamFailed && upstreamRow)
							is429 := class == ClassUpstream429 || (apart && code == 429)
							is529 := class == ClassUpstream529 || (apart && code == 529)
							excl := class == ClassUpstream || (apart && code != 429 && code != 529)
							require.Equal(t, upstreamRow && code == 429, is429, name)
							require.Equal(t, upstreamRow && code == 529, is529, name)
							require.Equal(t, upstreamRow && code != 429 && code != 529, excl, name)
						}
					}
				}
			}
		}
	}
}

// markerOf is markerSQL's expression in Go (the integration tests run the SQL).
func markerOf(msg, upstreamMsg string) string {
	left := func(s string) string {
		if r := []rune(s); len(r) > markerMessageChars {
			return string(r[:markerMessageChars])
		}
		return s
	}
	text := strings.ToLower(left(msg) + " " + left(upstreamMsg))
	for _, m := range errorMarkers {
		for _, w := range m.words {
			if strings.Contains(text, w) {
				return m.key
			}
		}
	}
	return ""
}

// The messages of the rejections above, as the gateway writes them.
func TestMarkersOfRealMessages(t *testing.T) {
	for _, c := range []struct{ msg, want string }{
		{"Invalid API key", markAPIKey},
		{"API Key 所属分组已停用", markAPIKey},
		{"API Key is not assigned to any group and cannot be used.", markAPIKey},
		{"Access denied. Your IP is 203.0.113.7", markAccess},
		{"Images API is not supported for this platform", markAccess},
		{"Unsupported responses subpath", ""},
		{"beta feature interleaved-thinking-2025-05-14 is not allowed", markAccess},
		{"reasoning effort exceeds this group's limit", markAccess},
		{"Image generation is not enabled for this group", markAccess},
		{"This group is restricted to Claude Code clients (/v1/messages only)", markAccess},
		{`Model "gpt-x" is not available for this group`, markAccess},
		{"Model is not available for this group", markAccess},
		{`Model "GLM-5.3" is not available for this group`, markAccess},
		{`Model "glm-5.3" does not exist or is not available for this group`, markModelMissing},
		{`Image size "1024x1536" (large tier) is not supported by any account in this group`, ""},
		{`Model "m" is mapped on multiple provider platforms in this group; configure an explicit composite route`, ""},
		{"No available accounts", markNoAccount},
		{"Too many pending requests, please retry later", markUserLimit},
		// Go's transport errors (the upstream message of a 502 without an upstream status)
		{`Post "http://10.0.0.5:8080/v1/messages": EOF`, markConnection},
		{"read tcp 10.0.0.2:51234->10.0.0.5:443: use of closed network connection", markConnection},
		{"dial tcp 10.0.0.5:443: connect: network is down", markConnection},
		{"read tcp 10.0.0.2:51234->10.0.0.5:443: i/o timeout", markTimeout},
	} {
		require.Equal(t, c.want, markerOf(c.msg, ""), c.msg)
	}
}

// markerUnused is markerUnusedSQL in Go.
func markerUnused(s errorSignature) bool {
	upstreamRow := s.Owner == "provider" && !s.Limited
	return s.Status < 400 && ((upstreamRow && s.Recovered) || (s.Type == "cyber_policy" && !upstreamRow))
}

// The rows whose messages the query does not search are those of the classes
// without a reason or with a fixed one: their words change nothing.
func TestMarkerUnusedRows(t *testing.T) {
	for _, status := range []int{0, 200, 400, 502} {
		for _, owner := range []string{"", "client", "platform", "provider"} {
			for _, limited := range []bool{false, true} {
				for _, typ := range []string{"upstream_error", "cyber_policy", "rate_limit_error"} {
					for _, recovered := range []bool{false, true} {
						s := errorSignature{Status: status, Code: status, Phase: "upstream", Type: typ, Owner: owner, Limited: limited, Recovered: recovered}
						class, reason := classify(s)
						name := fmt.Sprintf("%+v", s)
						require.Equal(t, class == classRecovered || class == ClassStreamBlocked, markerUnused(s), name)
						if !markerUnused(s) {
							continue
						}
						for _, m := range errorMarkers {
							s.Marker = m.key
							c, r := classify(s)
							require.Equal(t, [2]string{class, reason}, [2]string{c, r}, name)
						}
					}
				}
			}
		}
	}
}

func TestMarkerSQL(t *testing.T) {
	from, expr, args := markerSQL([]any{"a", "b"})
	require.Len(t, args, 2+len(errorMarkers))
	require.True(t, strings.HasPrefix(from, "CROSS JOIN LATERAL ("))
	require.Contains(t, from, "OFFSET 0) mk")
	require.Contains(t, from, markerUnusedSQL)
	require.True(t, strings.HasPrefix(expr, "CASE WHEN mk.text LIKE ANY "))
	require.Contains(t, expr, "LIKE ANY ($3::text[]) THEN '"+errorMarkers[0].key+"'")
	require.Contains(t, expr, " ELSE '' END")
	// LIKE wildcards in a word are literal
	words := []string(*args[2].(*pq.StringArray))
	require.Contains(t, words, `%client\_disconnected%`)
	for _, m := range errorMarkers {
		for _, w := range m.words {
			require.Equal(t, strings.ToLower(w), w, "words are lower case: %q", w)
		}
	}
}
