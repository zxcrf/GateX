// Package providers onboards model providers (docs/gatex/models-catalog-design.md
// §3, slice S4): upstream API key accounts created and edited from a vendor's
// point of view, in two kinds.
//
//   - A private deployment (self_hosted) serves one model: one account, one
//     model_mapping entry {public code -> upstream model id}.
//   - A vendor credential (vendor) serves many models: one account, one entry per
//     model. Concurrency, 429s and error states are per credential, so the models
//     share the account rather than each getting their own.
//
// Accounts are created through upstream's admin service with no group: a new
// account serves nobody until catalog publication (S2) adds it to the public
// group. What upstream has no field for (kind, vendor, per-model type and
// context window, metrics address) lives in gatex_providers.
//
// GateX is greenfield: every upstream account is created here and has its row.
// An account without one is not a provider (ErrNotFound) and is never listed.
//
// The model_mapping keys GateX manages are exactly the codes in the row's
// models; an edit replaces those and keeps every other key. The mapping belongs
// to the provider record: the catalog only reads it, so a code that is
// published from the account cannot be removed or pointed at another upstream
// model here (ErrCodePublished). Such edits run in a transaction holding the
// catalog's publication lock (catalog.LockPublish), so reconciliation never
// plans from a mapping that is about to change.
package providers

import (
	"errors"
	"fmt"
	"net/url"
	"regexp"
	"sort"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/Wei-Shaw/sub2api/internal/domain"
	"github.com/Wei-Shaw/sub2api/internal/gatex/catalog"
	"github.com/Wei-Shaw/sub2api/internal/pkg/openai_compat"
	"github.com/Wei-Shaw/sub2api/internal/pkg/reasoning"
	"github.com/Wei-Shaw/sub2api/internal/service"
)

// Kinds.
const (
	KindSelfHosted = "self_hosted"
	KindVendor     = "vendor"
)

// Account modes of upstream's native CN platforms (credentials.account_mode).
const (
	ModePayG   = domain.AccountModePayG
	ModeCoding = domain.AccountModeCoding
)

// Limits.
const (
	MaxNameLen            = 100
	MaxVendorNameLen      = 64
	MaxURLLen             = 500
	MaxAPIKeyLen          = 2000
	MaxModels             = 100
	MaxConcurrency        = 10000
	MaxLoadFactor         = 10000
	MaxPriority           = 10000
	MaxTTFTP99ThresholdMs = 600000
	MaxDataLevel          = 100
)

// Provider routing attribute values.
const (
	RegionInternal = "internal"
	RegionExternal = "external"
	TierNormal     = "normal"
	TierFast       = "fast"
)

// SelfHostedPlatforms are the protocols a private deployment can speak.
var SelfHostedPlatforms = []string{domain.PlatformOpenAI, domain.PlatformAnthropic, domain.PlatformGemini}

// VendorPlatforms are the platforms a vendor credential can be on: the three
// generic protocols plus upstream's native CN platforms.
var VendorPlatforms = []string{domain.PlatformOpenAI, domain.PlatformAnthropic, domain.PlatformGemini,
	domain.PlatformKimi, domain.PlatformZhipu, domain.PlatformDeepseek, domain.PlatformMiniMax}

var (
	// ErrNotFound: no provider with this id (no account, or an account without
	// a gatex_providers row).
	ErrNotFound = errors.New("gatex providers: account not found")
	// ErrInvalidInput: a field is invalid (see InputError for which).
	ErrInvalidInput = errors.New("gatex providers: invalid input")
	// ErrCreateIncomplete: upstream created the account but its provider row
	// could not be stored and the account could not be removed again.
	ErrCreateIncomplete = errors.New("gatex providers: the account was created but not recorded")
	// ErrEditIncomplete: the account was changed upstream, its provider row
	// could not be stored and the account change could not be undone.
	ErrEditIncomplete = errors.New("gatex providers: the account was changed but its provider record was not")
	// ErrCodePublished: the edit removes a code that is published from this
	// account or sends it to another upstream model (see PublishedError).
	ErrCodePublished = errors.New("gatex providers: a published catalog code cannot be removed or changed")
	// ErrChanged: the provider was saved by someone else since it was read
	// (the version sent is not the current one).
	ErrChanged = errors.New("gatex providers: the provider was changed in the meantime")
	// ErrDisabled: recovery of a disabled account; it is enabled upstream, not
	// recovered.
	ErrDisabled = errors.New("gatex providers: the account is disabled")
)

// PublishedError names the published codes an edit would remove or change; it
// wraps ErrCodePublished.
type PublishedError struct {
	Codes []string
}

func (e *PublishedError) Error() string {
	return fmt.Sprintf("%v: %s", ErrCodePublished, strings.Join(e.Codes, ", "))
}

func (e *PublishedError) Unwrap() error { return ErrCodePublished }

// OpenAI protocols of an OpenAI-compatible account: what /v1/responses requests
// are sent upstream as.
const (
	ProtocolChat      = "chat_completions"
	ProtocolResponses = "responses"
	// ProtocolPassthrough is a private-protocol small model: the account
	// serves only the passthrough entry /x/{code}/... (requests forwarded
	// unchanged, recorded at zero cost) and never a standard endpoint. It is
	// stored as the account's openai_capabilities, not in its extra, and its
	// upstream key is optional (most private deployments take none).
	ProtocolPassthrough = "passthrough"
)

// capabilitiesKey is upstream's credentials key of an OpenAI account's
// endpoint capabilities (service.Account.openAIEndpointCapabilitySet).
const capabilitiesKey = "openai_capabilities"

// isPassthroughCreds reports whether credentials mark a passthrough account.
func isPassthroughCreds(creds map[string]any) bool {
	switch caps := creds[capabilitiesKey].(type) {
	case []any:
		for _, c := range caps {
			if s, ok := c.(string); ok && strings.EqualFold(strings.TrimSpace(s), ProtocolPassthrough) {
				return true
			}
		}
	case []string:
		for _, s := range caps {
			if strings.EqualFold(strings.TrimSpace(s), ProtocolPassthrough) {
				return true
			}
		}
	}
	return false
}

// withProtocolCreds writes the capabilities the protocol implies into creds:
// passthrough only for ProtocolPassthrough. Leaving passthrough removes the key
// (upstream then allows the standard text endpoints, its default); any other
// capabilities an account was given elsewhere are left as they are.
func withProtocolCreds(creds map[string]any, protocol string) {
	if protocol == ProtocolPassthrough {
		creds[capabilitiesKey] = []string{ProtocolPassthrough}
		return
	}
	if isPassthroughCreds(creds) {
		delete(creds, capabilitiesKey)
	}
}

// InputError names the invalid field; it wraps ErrInvalidInput.
type InputError struct {
	Field  string
	Reason string
}

func (e *InputError) Error() string {
	return fmt.Sprintf("gatex providers: invalid %s: %s", e.Field, e.Reason)
}

func (e *InputError) Unwrap() error { return ErrInvalidInput }

func invalid(field, reason string) error { return &InputError{Field: field, Reason: reason} }

// ModelMeta is GateX's metadata of one model_mapping key.
type ModelMeta struct {
	Code          string `json:"code"`
	ModelType     string `json:"model_type"`
	ContextWindow int    `json:"context_window"`
}

// Row is a gatex_providers row.
type Row struct {
	AccountID          int64
	Kind               string
	Vendor             string
	VendorName         string
	Models             []ModelMeta
	MetricsURL         string
	Region             string
	PerformanceTier    string
	TTFTP99ThresholdMs int
	MaxDataLevel       int
	CreatedAt          time.Time
	UpdatedAt          time.Time
}

// Model is one model of a provider as shown: the mapping key, what it is sent
// upstream as, and GateX's metadata.
type Model struct {
	Code          string
	Upstream      string
	ModelType     string
	ContextWindow int
}

// ModelInput is one model of a create or edit.
type ModelInput struct {
	Code          string
	Upstream      string
	ModelType     string
	ContextWindow int
}

// Schedule are the scheduling fields; nil = unchanged (edit) or the default (create).
type Schedule struct {
	Priority    *int
	Concurrency *int
	// LoadFactor 0 clears it.
	LoadFactor *int
	// ProxyID is an upstream proxy; 0 clears it.
	ProxyID *int64
}

// CreateInput onboards an account.
type CreateInput struct {
	Kind        string
	Name        string
	Platform    string
	AccountMode string
	// OpenAIProtocol (openai only): ProtocolChat or ProtocolResponses; ""
	// picks Responses for OpenAI's own API and Chat Completions otherwise.
	OpenAIProtocol string
	// FillMissingUser (openai only): a Chat Completions request without a user
	// message is sent with an empty one (service.AccountExtraFillMissingUser),
	// for upstreams whose chat template refuses a system-only conversation
	// (Qwen 3.5 and later). A passthrough account never takes it.
	FillMissingUser bool
	// ReasoningMappings maps upstream chat model IDs to per-condition outbound
	// reasoning parameter rewrite rules (accounts.extra["reasoning_mappings"]).
	ReasoningMappings  map[string]reasoning.Config
	Vendor             string
	VendorName         string
	BaseURL            string
	APIKey             string
	MetricsURL         string
	Region             string
	PerformanceTier    string
	TTFTP99ThresholdMs int
	MaxDataLevel       int
	Models             []ModelInput
	Schedule           Schedule
	// CreateDrafts also creates one catalog draft per model code, with the new
	// account as its source.
	CreateDrafts bool
}

// UpdateInput edits a provider. APIKey empty keeps the stored key,
// AccountMode and OpenAIProtocol empty keep the stored ones, FillMissingUser
// nil keeps the stored switch, ReasoningMappings nil keeps the stored rules
// (non-nil empty map clears all rules).
type UpdateInput struct {
	// Credentials says the body carries the credential and model fields below
	// (false: a scheduling/routing-attribute-only edit).
	Credentials bool
	// Version is the provider's version as read (Provider.Version); a full edit
	// needs it and fails with ErrChanged when it is not the current one.
	Version            string
	Name               string
	AccountMode        string
	OpenAIProtocol     string
	FillMissingUser    *bool
	ReasoningMappings  *map[string]reasoning.Config
	Vendor             string
	VendorName         string
	BaseURL            string
	APIKey             string
	MetricsURL         string
	Region             *string
	PerformanceTier    *string
	TTFTP99ThresholdMs *int
	MaxDataLevel       *int
	Models             []ModelInput
	Schedule           Schedule
}

// DraftResult is the outcome of one catalog draft (CreateDrafts).
type DraftResult struct {
	Code    string
	ModelID int64
	Err     error
}

// codeRe mirrors the catalog's code rule (catalog.go codeRe): a mapping key
// GateX writes is a catalog code candidate.
var codeRe = regexp.MustCompile(`^[a-z0-9][a-z0-9._/-]{0,127}$`)

var vendorRe = regexp.MustCompile(`^[a-z0-9-]{1,32}$`)

func contains(list []string, s string) bool {
	for _, x := range list {
		if x == s {
			return true
		}
	}
	return false
}

func hasControl(s string) bool {
	if !utf8.ValidString(s) {
		return true
	}
	for _, r := range s {
		if r < 0x20 || r == 0x7f {
			return true
		}
	}
	return false
}

func validName(s string) error {
	if s == "" {
		return invalid("name", "required")
	}
	if utf8.RuneCountInString(s) > MaxNameLen || hasControl(s) {
		return invalid("name", "at most 100 characters")
	}
	return nil
}

// validURL accepts an absolute http(s) URL without spaces or credentials.
func validURL(field, s string, required bool) error {
	if s == "" {
		if required {
			return invalid(field, "required")
		}
		return nil
	}
	if len(s) > MaxURLLen || hasControl(s) || strings.ContainsAny(s, " \t") {
		return invalid(field, "an http(s) URL of at most 500 characters")
	}
	u, err := url.Parse(s)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" || u.User != nil {
		return invalid(field, "an http(s) URL")
	}
	return nil
}

func validAPIKey(s string, required bool) error {
	if s == "" {
		if required {
			return invalid("api_key", "required")
		}
		return nil
	}
	if len(s) > MaxAPIKeyLen || hasControl(s) || strings.ContainsAny(s, " \t") {
		return invalid("api_key", "no spaces, at most 2000 characters")
	}
	return nil
}

func validVendor(kind, vendor, name string) error {
	if kind == KindSelfHosted {
		if vendor != "" || name != "" {
			return invalid("vendor", "a private deployment has no vendor")
		}
		return nil
	}
	if !vendorRe.MatchString(vendor) {
		return invalid("vendor", "required: lower-case letters, digits and - only")
	}
	if utf8.RuneCountInString(name) > MaxVendorNameLen || hasControl(name) {
		return invalid("vendor_name", "at most 64 characters")
	}
	return nil
}

// validMode checks the account mode against the platform: the native CN
// platforms take payg (default) or coding; DeepSeek has pay-as-you-go only.
func validMode(platform, mode string) (string, error) {
	if !domain.IsCNProviderPlatform(platform) {
		if mode != "" {
			return "", invalid("account_mode", "only for kimi, zhipu, deepseek and minimax")
		}
		return "", nil
	}
	switch mode {
	case "":
		return ModePayG, nil
	case ModePayG:
		return mode, nil
	case ModeCoding:
		if platform == domain.PlatformDeepseek {
			return "", invalid("account_mode", "deepseek has pay-as-you-go only")
		}
		return mode, nil
	}
	return "", invalid("account_mode", "payg or coding")
}

func validSchedule(s Schedule) error {
	switch {
	case s.Priority != nil && (*s.Priority < 0 || *s.Priority > MaxPriority):
		return invalid("priority", "0 to 10000")
	case s.Concurrency != nil && (*s.Concurrency < 1 || *s.Concurrency > MaxConcurrency):
		return invalid("concurrency", "1 to 10000")
	case s.LoadFactor != nil && (*s.LoadFactor < 0 || *s.LoadFactor > MaxLoadFactor):
		return invalid("load_factor", "0 (none) to 10000")
	case s.ProxyID != nil && *s.ProxyID < 0:
		return invalid("proxy_id", "a proxy id, or 0 for none")
	}
	return nil
}

func validRoutingAttrs(region, tier string, ttftMs, dataLevel int) error {
	if region != RegionInternal && region != RegionExternal {
		return invalid("region", "internal or external")
	}
	if tier != TierNormal && tier != TierFast {
		return invalid("performance_tier", "normal or fast")
	}
	if ttftMs < 0 || ttftMs > MaxTTFTP99ThresholdMs {
		return invalid("ttft_p99_threshold_ms", "0 to 600000")
	}
	if dataLevel < 0 || dataLevel > MaxDataLevel {
		return invalid("max_data_level", "0 to 100")
	}
	return nil
}

// validProtocol checks the OpenAI protocol against the platform ("" = the
// default, or on an edit the stored one).
func validProtocol(platform, p string) error {
	switch {
	case p == "":
		return nil
	case platform != domain.PlatformOpenAI:
		return invalid("openai_protocol", "only for openai")
	case p != ProtocolChat && p != ProtocolResponses && p != ProtocolPassthrough:
		return invalid("openai_protocol", "chat_completions, responses or passthrough")
	}
	return nil
}

// validFillMissingUser: the switch is an OpenAI account's.
func validFillMissingUser(platform string, on bool) error {
	if on && platform != domain.PlatformOpenAI {
		return invalid("fill_missing_user", "only for openai")
	}
	return nil
}

func supportsReasoningMapping(platform, protocol string) bool {
	return service.GatexSupportsReasoningMapping(platform) && !(platform == domain.PlatformOpenAI && protocol == ProtocolPassthrough)
}

func validReasoningMappings(platform, protocol string, models []ModelInput, raw map[string]reasoning.Config) (map[string]reasoning.Config, error) {
	pruned := reasoning.PruneAll(raw)
	if len(pruned) == 0 {
		return nil, nil
	}
	if !supportsReasoningMapping(platform, protocol) {
		return nil, invalid("reasoning_mappings", "only for non-passthrough openai, anthropic, kimi, zhipu, deepseek and minimax")
	}
	chatUpstreams := make(map[string]bool, len(models))
	for _, m := range models {
		if m.ModelType == "chat" {
			chatUpstreams[m.Upstream] = true
		}
	}
	for modelKey, cfg := range pruned {
		if !chatUpstreams[modelKey] {
			return nil, invalid("reasoning_mappings", fmt.Sprintf("unknown or non-chat upstream model %q", modelKey))
		}
		if err := reasoning.Validate(cfg); err != nil {
			return nil, invalid("reasoning_mappings", fmt.Sprintf("%s: %v", modelKey, err))
		}
	}
	return pruned, nil
}

// normalizeModels trims, lower-cases the codes and checks the list: at least
// one model (exactly one for a private deployment), unique codes, valid fields.
func normalizeModels(kind, platform string, in []ModelInput) ([]ModelInput, error) {
	if len(in) == 0 {
		return nil, invalid("models", "at least one model")
	}
	if kind == KindSelfHosted && len(in) != 1 {
		return nil, invalid("models", "a private deployment serves exactly one model")
	}
	if len(in) > MaxModels {
		return nil, invalid("models", "at most 100 models")
	}
	out := make([]ModelInput, 0, len(in))
	seen := make(map[string]bool, len(in))
	for i, m := range in {
		m.Code = catalog.NormalizeCode(m.Code)
		m.Upstream = strings.TrimSpace(m.Upstream)
		m.ModelType = strings.TrimSpace(m.ModelType)
		field := fmt.Sprintf("models.%d", i)
		if m.ModelType == "" {
			m.ModelType = catalog.ModelTypes[0]
		}
		switch {
		case !codeRe.MatchString(m.Code):
			return nil, invalid(field+".code", "lower-case letters, digits and . _ / - only, at most 128 characters")
		case platform == domain.PlatformGemini && strings.Contains(m.Code, "/"):
			return nil, invalid(field+".code", "no / on gemini")
		case m.Upstream == "" || utf8.RuneCountInString(m.Upstream) > catalog.MaxUpstreamLen || hasControl(m.Upstream) || strings.ContainsAny(m.Upstream, " \t*"):
			return nil, invalid(field+".upstream", "required, at most 200 characters, no spaces or *")
		case !contains(catalog.ModelTypes, m.ModelType):
			return nil, invalid(field+".model_type", "unknown model type")
		case m.ContextWindow < 0 || m.ContextWindow > catalog.MaxContextWindow:
			return nil, invalid(field+".context_window", "out of range")
		case seen[m.Code]:
			return nil, invalid(field+".code", "used twice")
		}
		seen[m.Code] = true
		out = append(out, m)
	}
	return out, nil
}

// normalizeCreate trims and checks a create; it returns the account mode to store.
func (in *CreateInput) normalize() (string, error) {
	in.Kind = strings.TrimSpace(in.Kind)
	in.Name = strings.TrimSpace(in.Name)
	in.Platform = strings.TrimSpace(in.Platform)
	in.Vendor = strings.TrimSpace(in.Vendor)
	in.VendorName = strings.TrimSpace(in.VendorName)
	in.BaseURL = strings.TrimSpace(in.BaseURL)
	in.APIKey = strings.TrimSpace(in.APIKey)
	in.MetricsURL = strings.TrimSpace(in.MetricsURL)
	in.OpenAIProtocol = strings.TrimSpace(in.OpenAIProtocol)
	in.Region = strings.TrimSpace(in.Region)
	if in.Region == "" {
		in.Region = RegionInternal
	}
	in.PerformanceTier = strings.TrimSpace(in.PerformanceTier)
	if in.PerformanceTier == "" {
		in.PerformanceTier = TierNormal
	}
	switch in.Kind {
	case KindSelfHosted:
		if !contains(SelfHostedPlatforms, in.Platform) {
			return "", invalid("platform", "openai, anthropic or gemini")
		}
	case KindVendor:
		if !contains(VendorPlatforms, in.Platform) {
			return "", invalid("platform", "unsupported platform")
		}
	default:
		return "", invalid("kind", "self_hosted or vendor")
	}
	mode, err := validMode(in.Platform, strings.TrimSpace(in.AccountMode))
	if err != nil {
		return "", err
	}
	if err := firstErr(validProtocol(in.Platform, in.OpenAIProtocol), validFillMissingUser(in.Platform, in.FillMissingUser), validName(in.Name), validVendor(in.Kind, in.Vendor, in.VendorName),
		validURL("base_url", in.BaseURL, true), validAPIKey(in.APIKey, in.OpenAIProtocol != ProtocolPassthrough), validURL("metrics_url", in.MetricsURL, false),
		validSchedule(in.Schedule), validRoutingAttrs(in.Region, in.PerformanceTier, in.TTFTP99ThresholdMs, in.MaxDataLevel)); err != nil {
		return "", err
	}
	models, err := normalizeModels(in.Kind, in.Platform, in.Models)
	if err != nil {
		return "", err
	}
	in.Models = models
	effectiveProto := in.OpenAIProtocol
	if in.Platform == domain.PlatformOpenAI && effectiveProto == "" {
		effectiveProto = defaultProtocol(in.BaseURL)
	}
	prunedMappings, err := validReasoningMappings(in.Platform, effectiveProto, in.Models, in.ReasoningMappings)
	if err != nil {
		return "", err
	}
	in.ReasoningMappings = prunedMappings
	return mode, nil
}

func firstErr(errs ...error) error {
	for _, e := range errs {
		if e != nil {
			return e
		}
	}
	return nil
}

/* ---------------- credentials and mapping ---------------- */

// mappingOf reads credentials.model_mapping as strings (non-string values are
// dropped).
func mappingOf(creds map[string]any) map[string]string {
	raw, _ := creds["model_mapping"].(map[string]any)
	out := make(map[string]string, len(raw))
	for k, v := range raw {
		if s, ok := v.(string); ok {
			out[k] = s
		}
	}
	return out
}

// mergeMapping replaces the keys GateX manages: the previously managed codes
// are removed, the new models are written, every other key is kept.
func mergeMapping(current map[string]any, previous []ModelMeta, models []ModelInput) map[string]any {
	out := make(map[string]any, len(current)+len(models))
	for k, v := range current {
		out[k] = v
	}
	for _, m := range previous {
		delete(out, m.Code)
	}
	for _, m := range models {
		out[m.Code] = m.Upstream
	}
	return out
}

func metasOf(models []ModelInput) []ModelMeta {
	out := make([]ModelMeta, 0, len(models))
	for _, m := range models {
		out = append(out, ModelMeta{Code: m.Code, ModelType: m.ModelType, ContextWindow: m.ContextWindow})
	}
	return out
}

// modelsOf is what a provider serves: its managed codes with their current
// upstream model ("" when the key was removed upstream).
func modelsOf(row *Row, creds map[string]any) []Model {
	mapping := mappingOf(creds)
	out := make([]Model, 0, len(row.Models))
	for _, m := range row.Models {
		out = append(out, Model{Code: m.Code, Upstream: mapping[m.Code], ModelType: m.ModelType, ContextWindow: m.ContextWindow})
	}
	return out
}

// publishedConflicts lists the published codes an edit would take away from
// the account: a managed code that is no longer in the models, or any code
// whose upstream model the edit changes (current is the mapping as stored).
func publishedConflicts(published, current map[string]string, previous []ModelMeta, models []ModelInput) []string {
	next := make(map[string]string, len(models))
	for _, m := range models {
		next[m.Code] = m.Upstream
	}
	managed := make(map[string]bool, len(previous))
	for _, m := range previous {
		managed[m.Code] = true
	}
	var out []string
	for code, up := range published {
		if cur, ok := current[code]; ok {
			up = cur
		}
		if nu, ok := next[code]; ok {
			if nu != up {
				out = append(out, code)
			}
		} else if managed[code] {
			out = append(out, code)
		}
	}
	sort.Strings(out)
	return out
}

// isOfficialOpenAI reports whether a base URL is OpenAI's own API host.
func isOfficialOpenAI(baseURL string) bool {
	u, err := url.Parse(strings.TrimSpace(baseURL))
	return err == nil && strings.EqualFold(u.Hostname(), "api.openai.com")
}

// OpenAI API key extras (upstream service/account.go,
// pkg/openai_compat/upstream_capability.go, openai_ws_protocol_resolver.go,
// openai_account_scheduler.go isOpenAIAccountTransportCompatible).
const (
	extraResponsesMode = "openai_responses_mode"
	extraWSv2          = "openai_apikey_responses_websockets_v2_enabled"
	extraWSv2Mode      = "openai_apikey_responses_websockets_v2_mode"
	extraWSForceHTTP   = "openai_ws_force_http"
	modeChatOnly       = "force_chat_completions"
	modeResponses      = "force_responses"
	wsModeOff          = "off"
)

// defaultProtocol: OpenAI's own API speaks Responses; other OpenAI-compatible
// servers (vLLM, SGLang, Qwen, Doubao, ...) all serve Chat Completions.
func defaultProtocol(baseURL string) string {
	if isOfficialOpenAI(baseURL) {
		return ProtocolResponses
	}
	return ProtocolChat
}

// protocolOf reads an account's OpenAI protocol back: passthrough from its
// capabilities, otherwise from its extra the way upstream routes it (the mode,
// else the probe's verdict; "" off openai).
func protocolOf(platform string, creds, extra map[string]any) string {
	if platform != domain.PlatformOpenAI {
		return ""
	}
	if isPassthroughCreds(creds) {
		return ProtocolPassthrough
	}
	if !openai_compat.ShouldUseResponsesAPI(extra) {
		return ProtocolChat
	}
	return ProtocolResponses
}

// openAIExtra sets the protocol and WebSocket handling of an OpenAI API key
// account (upstream probes it only when an account is created through its own
// handler). The provider record owns these extras; the catalog writes none.
//
//   - The protocol: Chat Completions (/v1/responses requests are converted) or
//     Responses (sent as they are).
//   - WebSocket: only OpenAI's own API on Responses has the Responses
//     WebSocket (S0: required for WS through the public group), and gets the
//     WS v2 flag. Every other account is kept out of WS both ways upstream
//     decides it, since its WS account selection does not look at the
//     protocol: openai_ws_force_http (the legacy resolver) and the WS v2 mode
//     off (mode router v2).
func openAIExtra(extra map[string]any, protocol, baseURL string) map[string]any {
	out := make(map[string]any, len(extra)+3)
	for k, v := range extra {
		out[k] = v
	}
	out[extraResponsesMode] = modeResponses
	if protocol == ProtocolChat || protocol == ProtocolPassthrough {
		out[extraResponsesMode] = modeChatOnly
	}
	if protocol == ProtocolResponses && isOfficialOpenAI(baseURL) {
		out[extraWSv2] = true
		delete(out, extraWSForceHTTP)
		delete(out, extraWSv2Mode)
		return out
	}
	delete(out, extraWSv2)
	out[extraWSForceHTTP] = true
	out[extraWSv2Mode] = wsModeOff
	return out
}

// withFillMissingUser writes the missing-user switch into an OpenAI account's
// extra: true when on (never for passthrough, which has no Chat Completions
// path), the key removed otherwise.
func withFillMissingUser(extra map[string]any, protocol string, on bool) {
	if on && protocol != ProtocolPassthrough {
		extra[service.AccountExtraFillMissingUser] = true
		return
	}
	delete(extra, service.AccountExtraFillMissingUser)
}

// fillMissingUserOf reads the switch back.
func fillMissingUserOf(extra map[string]any) bool {
	on, _ := extra[service.AccountExtraFillMissingUser].(bool)
	return on
}

func withReasoningMappings(extra map[string]any, platform, protocol string, mappings map[string]reasoning.Config) error {
	if !supportsReasoningMapping(platform, protocol) || len(mappings) == 0 {
		delete(extra, reasoning.ExtraKey)
		return nil
	}
	encoded, err := reasoning.EncodeAll(mappings)
	if err != nil {
		return err
	}
	if len(encoded) == 0 {
		delete(extra, reasoning.ExtraKey)
		return nil
	}
	extra[reasoning.ExtraKey] = encoded
	return nil
}

func reasoningMappingsOf(extra map[string]any) map[string]reasoning.Config {
	all, err := reasoning.DecodeAll(extra)
	if err != nil || len(all) == 0 {
		return nil
	}
	return all
}

func filterReasoningMappingsToChatModels(raw map[string]reasoning.Config, models []ModelInput) map[string]reasoning.Config {
	if len(raw) == 0 {
		return nil
	}
	chatUpstreams := make(map[string]bool, len(models))
	for _, m := range models {
		t := strings.TrimSpace(m.ModelType)
		if t == "" {
			t = catalog.ModelTypes[0]
		}
		if t == "chat" {
			chatUpstreams[strings.TrimSpace(m.Upstream)] = true
		}
	}
	out := make(map[string]reasoning.Config)
	for k, v := range raw {
		if chatUpstreams[k] {
			out[k] = v
		}
	}
	if len(out) == 0 {
		return nil
	}
	return out
}
