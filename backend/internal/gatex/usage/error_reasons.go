package usage

import (
	"strconv"
	"strings"

	"github.com/lib/pq"
)

// Classes and reasons of the error summary (error_summary.go).
//
// A CLASS is who the failure is put on and whether it counts against the SLA.
// The classes are those of upstream's ops overview
// (repository/ops_repo_dashboard.go queryErrorCounts), split so that every row
// has exactly one:
//
//	business_limited = status >= 400 AND is_business_limited
//	SLA errors (status >= 400 AND NOT is_business_limited) are, by error_owner:
//	  provider -> upstream_429 / upstream_529 by COALESCE(upstream_status_code, status_code, 0), else upstream
//	  client   -> client
//	  anything else (platform, empty, unknown) -> platform, as upstream's
//	              migration 038 normalised an empty owner
//	recovered        = status < 400 AND error_owner = 'provider' AND NOT is_business_limited
//	                   AND error_message LIKE 'Recovered %': an upstream failure
//	                   the request survived (a retry succeeded, on another
//	                   account or the same one; handler/ops_error_logger.go
//	                   logOpsRecoveredUpstream, the only writer of that prefix).
//	                   Not an error of the request, but upstream's "upstream
//	                   errors" (upstream_excl / 429 / 529) count it, so it is
//	                   kept apart with its own 429 / 529 split.
//	stream_blocked   = any other status < 400 row with error_type = 'cyber_policy':
//	                   a stream the upstream's content policy cut after it had
//	                   started (handler/openai_gateway_handler.go
//	                   buildCyberPolicyOpsErrorEntry). Upstream's error lists
//	                   show it, its overview counts it nowhere.
//	stream_failed    = any other status < 400 row: a request that failed after
//	                   its answer had started. A streaming request whose stream
//	                   is open (a ping while it queued, or the first bytes) can
//	                   only send its error inside the stream
//	                   (handler/gateway_handler.go handleStreamingAwareErrorWithCode):
//	                   every account failed, the queue was full, no account was
//	                   free. Upstream calls it "a visible request failure"
//	                   (ops_error_logger.go logOpsStreamError) and records it with
//	                   the wire status, 200, unless the handler marked it to count
//	                   (MarkOpsStreamFailure: then the row has its intended status
//	                   >= 400 and is in the classes above). So, as upstream, it is
//	                   outside the SLA and outside overview.error_total; its
//	                   provider-owned, not business-limited part is in upstream's
//	                   upstream error counts, kept apart with its own 429 / 529
//	                   split like recovered.
//
// So, for one window and filter: overview.business_limited = business_limited;
// overview.error_sla = upstream + upstream_429 + upstream_529 + platform + client;
// overview.error_total = that + business_limited; overview.upstream_excl =
// upstream + recovered.upstream + the provider part of stream_failed's upstream,
// and likewise for 429 and 529.
//
// A REASON is what happened, in words a reader without the technical background
// understands (the page names and explains each key). It is decided per class
// from the row's status, upstream status, phase, type and a few words of its
// messages (errorMarkers), after what writes the rows: handler/ops_error_logger.go
// (classifyOpsErrorLog and its helpers), handler/concurrency_error_response.go,
// handler/no_account_error.go, handler/gateway_handler.go mapUpstreamError, the
// API key middleware (server/middleware/api_key_auth.go) and GateX's rate limits
// (service.GatexRateLimitMessagePrefix).

// Classes.
const (
	ClassUpstream        = "upstream"
	ClassUpstream429     = "upstream_429"
	ClassUpstream529     = "upstream_529"
	ClassPlatform        = "platform"
	ClassClient          = "client"
	ClassBusinessLimited = "business_limited"
	ClassStreamFailed    = "stream_failed"
	ClassStreamBlocked   = "stream_blocked"
	// classRecovered is a row of RecoveredCounts, never of ErrorClassCounts.
	classRecovered = "recovered"
)

// Reasons.
const (
	ReasonUpstreamRateLimited = "upstream_rate_limited"
	ReasonUpstreamOverloaded  = "upstream_overloaded"
	ReasonUpstreamServerError = "upstream_server_error"
	ReasonUpstreamTimeout     = "upstream_timeout"
	ReasonUpstreamAuth        = "upstream_auth"
	ReasonUpstreamRejected    = "upstream_rejected"
	ReasonContentBlocked      = "content_blocked"
	ReasonNoAvailableAccount  = "no_available_account"
	ReasonPlatformInternal    = "platform_internal"
	ReasonClientClosed        = "client_closed"
	ReasonInvalidRequest      = "invalid_request"
	ReasonAPIKey              = "api_key"
	ReasonAccessDenied        = "access_denied"
	ReasonModelNotFound       = "model_not_found"
	ReasonRequestTooLarge     = "request_too_large"
	ReasonUserLimit           = "user_limit"
	ReasonBalance             = "balance"
	ReasonOther               = "other"
)

// Message markers: words of a row's messages that say more than its status.
const (
	markClientClosed = "client_closed"
	markNoAccount    = "no_account"
	markUserLimit    = "user_limit"
	markBalance      = "balance"
	markAPIKey       = "api_key"
	markModelMissing = "model_missing"
	markAccess       = "access"
	markTooLarge     = "too_large"
	markContent      = "content"
	markOverloaded   = "overloaded"
	markTimeout      = "timeout"
	markConnection   = "connection"
)

// errorMarkers are matched in this order against the lower-cased start of the
// row's error_message and upstream_error_message; the first that has one of its
// words wins. The words are lower case.
var errorMarkers = []struct {
	key   string
	words []string
}{
	// "context canceled" is concurrency_error_response.go's 499; the others are the
	// gateway's own words for a client that went away mid-stream.
	{markClientClosed, []string{"context canceled", "client disconnected", "client_disconnected", "client gone", "client closed"}},
	// Before user_limit: "Concurrency limit exceeded for account" is the accounts
	// being full, not the caller's limit.
	{markNoAccount, []string{"no available", "available accounts", "accounts exhausted", "no eligible", "concurrency limit exceeded for account"}},
	{markUserLimit, []string{"rate limit policy exceeded", "concurrency limit exceeded", "too many pending requests", "requests-per-minute limit exceeded",
		"too many open websocket connections", "live concurrency limit reached"}},
	{markBalance, []string{"insufficient balance", "insufficient account balance", "insufficient_quota", "额度已用完", "限额已用完", "usage limit exceeded",
		"quota exhausted", "no active subscription", "subscription is invalid or expired", "credit balance"}},
	{markAPIKey, []string{"invalid api key", "api key is required", "api key is disabled", "api key 已过期", "user associated with api key not found",
		"user account is not active", "api key 所属", "api key is not assigned", "api key group is required", "too many invalid authentication attempts"}},
	// Before access: "Model "x" is not supported by any configured account" is a
	// model nobody serves, not a refusal.
	{markModelMissing, []string{"model not found", "model_not_found", "is not supported by any configured account", "model is not supported", "unknown model",
		"does not exist"}},
	// "is not available for this group": the group's model allowlist
	// (server/middleware/group_model_allowlist.go), whose OpenAI form is an
	// invalid_request_error.
	{markAccess, []string{"not in whitelist", "not allowed", "not enabled", "restricted to", "exceeds this group's limit", "access denied", "only allows",
		"only available for", "is not supported for this platform", "is not available for this group", "do not have access", "does not have access"}},
	{markTooLarge, []string{"too large", "too long", "context_length_exceeded", "maximum context length", "context length"}},
	{markContent, []string{"cyber_policy", "content_policy", "content policy", "content_filter", "moderation"}},
	{markOverloaded, []string{"overloaded"}},
	{markTimeout, []string{"timeout", "timed out", "deadline exceeded"}},
	// `Post "http://…": EOF`, `read tcp …`: Go's transport errors, the upstream
	// message of a request that got no answer.
	{markConnection, []string{"connection refused", "connection reset", "no such host", "unexpected eof", "stream disconnected", "upstream disconnected",
		"broken pipe", "network is unreachable", "tls handshake", "server closed", `": eof`, "read tcp", "dial tcp", "i/o timeout"}},
}

// markerMessageChars is how much of each message is searched.
const markerMessageChars = 300

var likeEscaper = strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`)

// markerUnusedSQL holds for a row whose class has no reason (recovered) or a
// fixed one (stream_blocked): classOf's first two status < 400 cases. Its
// messages are not searched.
const markerUnusedSQL = `COALESCE(e.status_code, 0) < 400 AND (
    (COALESCE(e.error_owner, '') = 'provider' AND NOT e.is_business_limited AND ` + recoveredSQL + `)
    OR (e.error_type = 'cyber_policy' AND NOT (COALESCE(e.error_owner, '') = 'provider' AND NOT e.is_business_limited)))`

// markerSQL is the SQL of a row's marker (ops_error_logs e): a FROM item to
// follow the table, and the marker's expression; the word lists are
// parameters numbered from after args. The FROM item lower-cases the start of
// the messages once a row (OFFSET 0 keeps the planner from copying that
// expression into every WHEN), null for a row of markerUnusedSQL.
func markerSQL(args []any) (from, expr string, _ []any) {
	n := strconv.Itoa(markerMessageChars)
	from = `CROSS JOIN LATERAL (SELECT CASE WHEN ` + markerUnusedSQL + ` THEN NULL
    ELSE LOWER(LEFT(COALESCE(e.error_message, ''), ` + n + `) || ' ' || LEFT(COALESCE(e.upstream_error_message, ''), ` + n + `)) END AS text OFFSET 0) mk`
	var b strings.Builder
	_, _ = b.WriteString("CASE")
	for _, m := range errorMarkers {
		patterns := make([]string, len(m.words))
		for i, w := range m.words {
			patterns[i] = "%" + likeEscaper.Replace(w) + "%"
		}
		args = append(args, pq.Array(patterns))
		_, _ = b.WriteString(" WHEN mk.text LIKE ANY ($" + strconv.Itoa(len(args)) + "::text[]) THEN '" + m.key + "'")
	}
	_, _ = b.WriteString(" ELSE '' END")
	return from, b.String(), args
}

// errorSignature is what the summary query groups the rows by.
type errorSignature struct {
	// Status is status_code (0 when null); Code is COALESCE(upstream_status_code,
	// status_code, 0), the code upstream's lists and 429 / 529 split go by.
	Status  int
	Code    int
	Phase   string
	Type    string
	Owner   string
	Limited bool
	// Marker is the errorMarkers key of the messages, "" for none.
	Marker string
	// Recovered: error_message starts with "Recovered " (logOpsRecoveredUpstream).
	Recovered bool
	// NoUpstreamCode: upstream_status_code is null, the upstream never answered.
	NoUpstreamCode bool
}

// recoveredSQL and noUpstreamCodeSQL are the SQL of errorSignature.Recovered
// and NoUpstreamCode (ops_error_logs e).
const (
	recoveredSQL      = `COALESCE(e.error_message, '') LIKE 'Recovered %'`
	noUpstreamCodeSQL = `e.upstream_status_code IS NULL`
)

// classOf is the row's class: every row the summary reads has one.
func classOf(s errorSignature) string {
	provider := s.Owner == "provider"
	switch {
	case s.Status < 400:
		switch {
		case provider && !s.Limited && s.Recovered:
			return classRecovered
		case s.Type == "cyber_policy" && (!provider || s.Limited):
			// (a provider-owned cyber row that is not business-limited is not
			// written; were it, upstream's upstream counts would hold it)
			return ClassStreamBlocked
		default:
			return ClassStreamFailed
		}
	case s.Limited:
		return ClassBusinessLimited
	case provider && s.Code == 429:
		return ClassUpstream429
	case provider && s.Code == 529:
		return ClassUpstream529
	case provider:
		return ClassUpstream
	case s.Owner == "client":
		return ClassClient
	default:
		return ClassPlatform
	}
}

// classify is the row's class and reason; a recovered row has no reason.
func classify(s errorSignature) (class, reason string) {
	class = classOf(s)
	switch class {
	case classRecovered:
		return class, ""
	case ClassStreamBlocked:
		return class, ReasonContentBlocked
	case ClassStreamFailed:
		// The reason is the failure's own, as if it had been answered with its
		// status: who it is on and what it says.
		switch {
		case s.Limited:
			return class, limitedReason(s)
		case s.Owner == "provider":
			return class, providerReason(s)
		case s.Owner == "client":
			return class, clientReason(s)
		default:
			return class, platformReason(s)
		}
	case ClassUpstream, ClassUpstream429, ClassUpstream529:
		return class, providerReason(s)
	case ClassBusinessLimited:
		return class, limitedReason(s)
	case ClassPlatform:
		return class, platformReason(s)
	default:
		return class, clientReason(s)
	}
}

func isCyber(s errorSignature) bool {
	return s.Type == "cyber_policy" || s.Type == "cyber_policy_session_blocked" || s.Marker == markContent
}

func isClientClosed(s errorSignature) bool {
	return s.Status == 499 || s.Marker == markClientClosed
}

// providerReason: a failure put on the upstream (it counts against the SLA).
// The upstream's own status decides first; the gateway maps 401/403 to 502 and
// 5xx to 502 (gateway_handler.go mapUpstreamError), the code keeps the original.
func providerReason(s errorSignature) string {
	switch {
	case isClientClosed(s):
		// The upstream failed and the caller left before another account answered.
		return ReasonClientClosed
	case s.Code == 429:
		return ReasonUpstreamRateLimited
	case s.Code == 529 || s.Type == "overloaded_error" || s.Marker == markOverloaded:
		return ReasonUpstreamOverloaded
	case isCyber(s):
		return ReasonContentBlocked
	case s.Phase == "account_auth" || s.Code == 401 || s.Code == 402 || s.Code == 403 || s.Marker == markBalance:
		// The credential of the platform's upstream account: invalid, refused, or out of credit.
		return ReasonUpstreamAuth
	case s.Marker == markModelMissing:
		// "Model x is not supported by any configured account in this group", the
		// upstream's "model not found": the model, not the upstream, is missing.
		return ReasonModelNotFound
	case s.Code == 408 || s.Code == 504 || s.Code == 524 || s.Marker == markTimeout || s.Marker == markConnection || s.Code == 0 || s.NoUpstreamCode:
		// No upstream status: the upstream never answered (the gateway's 502 for
		// a refused, reset or closed connection is not the upstream's error).
		return ReasonUpstreamTimeout
	case s.Code == 413 || s.Marker == markTooLarge:
		return ReasonRequestTooLarge
	case s.Code >= 400 && s.Code < 500:
		return ReasonUpstreamRejected
	case s.Code >= 500:
		return ReasonUpstreamServerError
	default:
		return ReasonOther
	}
}

// isAPIKey: the caller's key itself (missing, invalid, disabled, expired, its
// user or group gone).
func isAPIKey(s errorSignature) bool {
	return s.Marker == markAPIKey || s.Type == "authentication_error"
}

// limitedReason: a request the platform's business rules stopped (quota,
// balance, concurrency, policy, a model the group does not serve); outside the SLA.
//
// The phase alone says little here: upstream's classifyOpsErrorLog
// (handler/ops_error_logger.go) writes phase "auth" for every rejection marked
// with service.MarkOpsClientBusinessLimited (feature gates such as "Images API
// is not supported for this platform", "Unsupported responses subpath", Beta
// and reasoning policies, IP restrictions, disabled groups), and "routing" for
// every local model configuration refusal (an image size or a composite model
// the group cannot serve, an invalid_request_error) besides routing capacity.
func limitedReason(s errorSignature) string {
	switch {
	case isCyber(s):
		return ReasonContentBlocked
	case isClientClosed(s):
		return ReasonClientClosed
	case s.Type == "model_not_found" || s.Marker == markModelMissing:
		// handler/no_account_error.go: no account of the group is configured for the model.
		return ReasonModelNotFound
	case s.Marker == markNoAccount:
		return ReasonNoAvailableAccount
	case s.Marker == markBalance || s.Type == "billing_error" || s.Type == "subscription_error":
		return ReasonBalance
	case isAPIKey(s):
		return ReasonAPIKey
	case s.Marker == markAccess || s.Type == "permission_error" || s.Type == "forbidden_error" || s.Type == "not_found_error":
		// A feature, path, model or client the key or group may not use (a 404
		// not_found_error is a feature gate or a path; a missing model is above).
		return ReasonAccessDenied
	case s.Phase == "auth":
		// The other marked rejections at the door: a policy with an
		// administrator's own message.
		return ReasonAccessDenied
	case s.Phase == "routing" && s.Type != "invalid_request_error":
		// Routing capacity: every account that could serve it is cooling down,
		// rate-limited or full.
		return ReasonNoAvailableAccount
	case s.Marker == markUserLimit || s.Type == "rate_limit_error":
		return ReasonUserLimit
	case s.Marker == markTooLarge || s.Status == 413:
		return ReasonRequestTooLarge
	case s.Type == "invalid_request_error":
		return ReasonInvalidRequest
	default:
		return ReasonOther
	}
}

// platformReason: the gateway's own failure (it counts against the SLA).
func platformReason(s errorSignature) string {
	switch {
	case isClientClosed(s):
		// concurrency_error_response.go: the caller left while waiting for a slot
		// (an api_error the phase rules put on the platform).
		return ReasonClientClosed
	case s.Type == "model_not_found" || s.Marker == markModelMissing:
		return ReasonModelNotFound
	case s.Phase == "routing" || s.Marker == markNoAccount:
		return ReasonNoAvailableAccount
	default:
		return ReasonPlatformInternal
	}
}

// clientReason: the request itself (it counts against the SLA, as upstream counts it).
func clientReason(s errorSignature) string {
	switch {
	case isClientClosed(s):
		return ReasonClientClosed
	case isCyber(s):
		return ReasonContentBlocked
	case isAPIKey(s):
		return ReasonAPIKey
	case s.Marker == markBalance || s.Type == "billing_error" || s.Type == "subscription_error":
		return ReasonBalance
	case s.Marker == markUserLimit || s.Type == "rate_limit_error":
		return ReasonUserLimit
	case s.Type == "model_not_found" || s.Marker == markModelMissing:
		return ReasonModelNotFound
	case s.Marker == markAccess || s.Type == "permission_error" || s.Type == "forbidden_error" || s.Status == 403 || s.Phase == "auth":
		// (phase "auth" without a key marker: as in limitedReason)
		return ReasonAccessDenied
	case s.Marker == markTooLarge || s.Status == 413:
		return ReasonRequestTooLarge
	case s.Type == "invalid_request_error" || s.Type == "not_found_error" || (s.Status >= 400 && s.Status < 500):
		return ReasonInvalidRequest
	default:
		return ReasonOther
	}
}
