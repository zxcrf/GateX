// Package catalog is the GateX model catalog (docs/gatex/models-catalog-design.md
// §2): public model codes, their versioned content (display fields, prices) and
// the upstream accounts that serve them.
//
// Slice S1 keeps everything local: drafts, versions and sources are edited, a
// model can be delisted and relisted as a status, and nothing is written
// upstream. Publication (S2) freezes a version and projects the published set
// onto the public group and channel; member grants (S3) use Model.Access.
//
// A version is edited in place until it is frozen; a write that needs a draft
// while the draft is frozen or absent first copies the newest version (copy on
// write), so a published snapshot never changes. A save that changes nothing
// writes nothing, and a draft edited back to the published content is dropped,
// so "pending" always means a real difference. Access is a property of the
// model and applies at once (SetAccess). Every write names the model's
// row_version it was based on and fails with ErrStale when another write came
// first.
package catalog

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"regexp"
	"sort"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/Wei-Shaw/sub2api/internal/domain"
	"github.com/Wei-Shaw/sub2api/internal/service"
)

// Model statuses.
const (
	StatusDraft     = "draft"
	StatusPublished = "published"
	StatusDelisted  = "delisted"
)

// Access says who may use a published model (decision 2: everybody by default;
// granted = only the members it is granted to, slice S3).
const (
	AccessAll     = "all"
	AccessGranted = "granted"
)

// Billing modes (upstream service.BillingMode values). Per-request, image and
// video billing all take per_request_price, as upstream's channel pricing does
// (service/channel_service.go checkBillingModeRequirements).
const (
	BillingToken      = "token"
	BillingPerRequest = "per_request"
	BillingImage      = "image"
	BillingVideo      = "video"
)

// Model types.
var ModelTypes = []string{"chat", "embedding", "rerank", "image", "audio", "video"}

// Source roles distinguish normal scheduling pool sources from fallback-only sources.
const (
	RolePrimary  = "primary"
	RoleFallback = "fallback"
)

// QoS rollout modes per catalog model (Stage 2 YARN concurrency queue).
const (
	QoSModeInherit = "inherit"
	QoSModeOff     = "off"
	QoSModeShadow  = "shadow"
	QoSModeEnforce = "enforce"
)

// Source health, derived from the upstream account at read time.
const (
	HealthHealthy       = "healthy"
	HealthUnschedulable = "unschedulable"
	HealthError         = "error"
	HealthDisabled      = "disabled"
	HealthMissing       = "missing"
)

// Limits.
const (
	MaxCodeLen        = 128
	MaxDisplayNameLen = 100
	MaxVendorLen      = 64
	MaxDescriptionLen = 2000
	MaxUpstreamLen    = 200
	MaxContextWindow  = 100_000_000
	MaxSources        = 50
	// MaxTokenPrice is yuan per token (1000 yuan per million tokens).
	MaxTokenPrice = 0.001
	// MaxRequestPrice is yuan per request.
	MaxRequestPrice = 1000
	// MaxTimePeriods bounds the periods of a time pricing (a day has few).
	MaxTimePeriods = 8
	// MaxTimeMultiplier bounds a period's multiplier (DeepSeek's peak is 2).
	MaxTimeMultiplier = 10
)

var (
	// ErrModelNotFound: no live model with this id.
	ErrModelNotFound = errors.New("gatex catalog: model not found")
	// ErrStale: the row_version the write was based on is not the current one.
	ErrStale = errors.New("gatex catalog: the model was changed in the meantime")
	// ErrCodeTaken: another live model has this code.
	ErrCodeTaken = errors.New("gatex catalog: model code already in use")
	// ErrCodeLocked: code and platform are fixed once the model was published.
	ErrCodeLocked = errors.New("gatex catalog: code and platform are fixed after publication")
	// ErrInvalidInput: a field is invalid (see InputError for which).
	ErrInvalidInput = errors.New("gatex catalog: invalid input")
	// ErrSourceExists: the draft already has a source on this account.
	ErrSourceExists = errors.New("gatex catalog: the account is already a source")
	// ErrSourceNotFound: the draft has no source on this account.
	ErrSourceNotFound = errors.New("gatex catalog: source not found")
	// ErrTooManySources: more than MaxSources sources on one version.
	ErrTooManySources = errors.New("gatex catalog: too many sources")
	// ErrAccountNotFound: a source names an account that does not exist.
	ErrAccountNotFound = errors.New("gatex catalog: account not found")
	// ErrAccountUnsupported: only API key accounts (not shadows) can be sources.
	ErrAccountUnsupported = errors.New("gatex catalog: only API key accounts can be sources")
	// ErrPlatformMismatch: a source account is on another platform than the model.
	ErrPlatformMismatch = errors.New("gatex catalog: the account's platform differs from the model's")
	// ErrAccountNotProvider: only a model provider account (one onboarded
	// through 模型供应商, with a gatex_providers row) can be a source.
	ErrAccountNotProvider = errors.New("gatex catalog: only model provider accounts can be sources")
	// ErrNotDeletable: only a model that is not served (a never-published
	// draft or a delisted model) with no publication or delist in progress
	// can be deleted.
	ErrNotDeletable = errors.New("gatex catalog: only a never-published draft or a delisted model can be deleted")
	// ErrInvalidTransition: the status change is not allowed from the current status.
	ErrInvalidTransition = errors.New("gatex catalog: invalid status change")
	// ErrVersionFrozen: the write reached a frozen version (a publication came
	// in between; the database refused it).
	ErrVersionFrozen = errors.New("gatex catalog: the version is frozen")
	// ErrFallbackTargetInvalid: a cross-model fallback target does not exist or
	// is self-referential / duplicated.
	ErrFallbackTargetInvalid = errors.New("gatex catalog: invalid fallback target")
)

// InputError names the invalid field; it wraps ErrInvalidInput.
type InputError struct {
	Field  string
	Reason string
}

func (e *InputError) Error() string {
	return fmt.Sprintf("gatex catalog: invalid %s: %s", e.Field, e.Reason)
}

func (e *InputError) Unwrap() error { return ErrInvalidInput }

func invalid(field, reason string) error { return &InputError{Field: field, Reason: reason} }

// SourceError names the source (by account) a source error is about; it wraps
// the cause (ErrAccountNotFound, ErrAccountUnsupported, ErrPlatformMismatch,
// ErrAccountNotProvider, ErrSourceExists or an InputError).
type SourceError struct {
	AccountID int64
	Err       error
}

func (e *SourceError) Error() string {
	return fmt.Sprintf("%v (account %d)", e.Err, e.AccountID)
}

func (e *SourceError) Unwrap() error { return e.Err }

func sourceErr(accountID int64, err error) error { return &SourceError{AccountID: accountID, Err: err} }

// Prices of one version. Keys and units are those of upstream's channel model
// pricing (service/channel.go:90-113, model_pricing_resolver.go: InputPrice ->
// InputPricePerToken): token prices in yuan per token, PerRequestPrice in yuan
// per request (GateX bills in CNY since 2026-12; upstream's fields carry no
// currency). Nil = not set.
type Prices struct {
	InputPrice      *float64 `json:"input_price,omitempty"`
	OutputPrice     *float64 `json:"output_price,omitempty"`
	CacheWritePrice *float64 `json:"cache_write_price,omitempty"`
	CacheReadPrice  *float64 `json:"cache_read_price,omitempty"`
	PerRequestPrice *float64 `json:"per_request_price,omitempty"`
	// TimePricing: peak / off-peak (峰谷) periods, token billing only. The
	// token prices are the off-peak ones.
	TimePricing *TimePricing `json:"time_pricing,omitempty"`
}

// TimePricing is upstream's channel time pricing (service.ChannelTimePricing,
// custom_channel_time_pricing.go): a call made within a period is billed at
// Multiplier times the prices, every token kind (billing_service.go
// resolvedChannelTimeMultiplier); outside every period at the prices. Periods
// are [start, end) in Timezone, HH:mm, end "00:00" = midnight, sorted by
// start, never overlapping. WeekdaysOnly: Monday to Friday in Timezone only.
// DeepSeek's official peak (deepseekPeakMultiplierAt) is DeepSeekPeak.
type TimePricing struct {
	Timezone     string              `json:"timezone"`
	WeekdaysOnly bool                `json:"weekdays_only,omitempty"`
	Periods      []TimePricingPeriod `json:"periods"`
}

// TimePricingPeriod is one period of a TimePricing.
type TimePricingPeriod struct {
	StartTime  string  `json:"start_time"`
	EndTime    string  `json:"end_time"`
	Multiplier float64 `json:"multiplier"`
}

// DeepSeekPeak is DeepSeek's official peak pricing (2026-08-23 on): 2x the
// off-peak prices 09:00-12:00 and 14:00-18:00 Beijing time (01:00-04:00 and
// 06:00-10:00 UTC), weekdays only.
func DeepSeekPeak() *TimePricing {
	return &TimePricing{Timezone: "Asia/Shanghai", WeekdaysOnly: true, Periods: []TimePricingPeriod{
		{StartTime: "09:00", EndTime: "12:00", Multiplier: 2},
		{StartTime: "14:00", EndTime: "18:00", Multiplier: 2},
	}}
}

// PeakMultiplier is the highest multiplier a call can be billed at: 1 when
// every period discounts (or there is no time pricing).
func (t *TimePricing) PeakMultiplier() float64 {
	m := 1.0
	if t == nil {
		return m
	}
	for _, p := range t.Periods {
		m = math.Max(m, p.Multiplier)
	}
	return m
}

// Equal reports whether two time pricings are the same (nil = none).
func (t *TimePricing) Equal(o *TimePricing) bool {
	if t == nil || o == nil {
		return t == nil && o == nil
	}
	if t.Timezone != o.Timezone || t.WeekdaysOnly != o.WeekdaysOnly || len(t.Periods) != len(o.Periods) {
		return false
	}
	for i := range t.Periods {
		if t.Periods[i] != o.Periods[i] {
			return false
		}
	}
	return true
}

// Clone is a deep copy (nil stays nil).
func (t *TimePricing) Clone() *TimePricing {
	if t == nil {
		return nil
	}
	c := *t
	c.Periods = append([]TimePricingPeriod(nil), t.Periods...)
	return &c
}

// priceKeys are the keys Prices knows; anything else in a request is refused.
var priceKeys = map[string]bool{"input_price": true, "output_price": true, "cache_write_price": true,
	"cache_read_price": true, "per_request_price": true, "time_pricing": true}

// parseTimePricing reads the time_pricing object strictly (unknown keys are
// refused); no periods = none. Periods are sorted by start; validTimePricing
// checks the rest.
func parseTimePricing(raw json.RawMessage) (*TimePricing, error) {
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	var t TimePricing
	if err := dec.Decode(&t); err != nil || dec.More() {
		return nil, invalid("prices.time_pricing", "must be {timezone, weekdays_only, periods: [{start_time, end_time, multiplier}]}")
	}
	if len(t.Periods) == 0 {
		return nil, nil
	}
	t.Timezone = strings.TrimSpace(t.Timezone)
	sort.SliceStable(t.Periods, func(i, j int) bool { return t.Periods[i].StartTime < t.Periods[j].StartTime })
	return &t, nil
}

// ParsePrices reads a request's prices object: absent or null = none set,
// unknown keys and non-numbers are an InputError naming the key.
func ParsePrices(raw json.RawMessage) (Prices, error) {
	var p Prices
	raw = bytes.TrimSpace(raw)
	if len(raw) == 0 || bytes.Equal(raw, []byte("null")) {
		return p, nil
	}
	var m map[string]json.RawMessage
	if err := json.Unmarshal(raw, &m); err != nil {
		return p, invalid("prices", "must be an object of numbers")
	}
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		if !priceKeys[k] {
			return p, invalid("prices."+k, "unknown price")
		}
		v := bytes.TrimSpace(m[k])
		if bytes.Equal(v, []byte("null")) {
			continue
		}
		if k == "time_pricing" {
			t, err := parseTimePricing(v)
			if err != nil {
				return p, err
			}
			p.TimePricing = t
			continue
		}
		var f float64
		if err := json.Unmarshal(v, &f); err != nil {
			return p, invalid("prices."+k, "must be a number")
		}
		switch k {
		case "input_price":
			p.InputPrice = &f
		case "output_price":
			p.OutputPrice = &f
		case "cache_write_price":
			p.CacheWritePrice = &f
		case "cache_read_price":
			p.CacheReadPrice = &f
		case "per_request_price":
			p.PerRequestPrice = &f
		}
	}
	return p, nil
}

func samePrice(a, b *float64) bool {
	if a == nil || b == nil {
		return a == nil && b == nil
	}
	return *a == *b
}

// Equal reports whether two price sets are the same.
func (p Prices) Equal(o Prices) bool {
	return samePrice(p.InputPrice, o.InputPrice) && samePrice(p.OutputPrice, o.OutputPrice) &&
		samePrice(p.CacheWritePrice, o.CacheWritePrice) && samePrice(p.CacheReadPrice, o.CacheReadPrice) &&
		samePrice(p.PerRequestPrice, o.PerRequestPrice) && p.TimePricing.Equal(o.TimePricing)
}

// FallbackModelRef describes one cross-model fallback target configured for a model.
type FallbackModelRef struct {
	ModelID     int64
	Code        string
	DisplayName string
	Platform    string
	Status      string
	Priority    int
}

// UpdateQoSInput updates per-model concurrency QoS settings on gatex_models.
type UpdateQoSInput struct {
	RowVersion         int64
	CappedCM           *int
	QoSMode            *string
	QoSOverrideEnabled *bool
}

// Model is one catalog entry.
type Model struct {
	ID                 int64
	Code               string
	Platform           string
	Status             string
	Access             string
	DraftVersionID     *int64
	PublishedVersionID *int64
	LastPublishError   string
	RowVersion         int64
	CreatedAt          time.Time
	UpdatedAt          time.Time
	// PendingAction is the publication intent not yet applied upstream
	// ("" none, publish, delist); PendingVersionID the version a publish names.
	PendingAction    string
	PendingVersionID *int64
	PublishedAt      *time.Time
	// GrantCount is the number of member grants kept for the model, whatever
	// its access now: they come back into force when its access is 'granted'.
	// Filled by Get and List only.
	GrantCount int
	// QoS & capacity fields (routing-qos design).
	CappedCM           int
	QoSMode            string
	QoSOverrideEnabled bool
	FallbackModels     []FallbackModelRef
	PrimaryCM          int
	Passthrough        bool
	// Aliases are the model's other public names (映射), sorted. Filled by Get
	// and List only.
	Aliases []string
}

// Version is one snapshot of a model's content.
type Version struct {
	ID            int64
	ModelID       int64
	No            int
	DisplayName   string
	Vendor        string
	ModelType     string
	ContextWindow int
	Description   string
	BillingMode   string
	Prices        Prices
	FrozenAt      *time.Time
	CreatedAt     time.Time
	UpdatedAt     time.Time
	Sources       []Source
}

// Source is one upstream account serving a version.
type Source struct {
	AccountID        int64
	UpstreamModel    string
	Enabled          bool
	SourceRole       string
	FallbackPriority int
	CreatedAt        time.Time
	// Read-time view of the account (zero when it no longer exists).
	AccountName     string
	AccountPlatform string
	AccountStatus   string
	Concurrency     int
	Health          string
}

// Detail is a model with its draft and published versions (nil when absent;
// the same pointer when the draft is the published version).
type Detail struct {
	Model
	Draft     *Version
	Published *Version
}

// ListItem is one row of the catalog list: a standard model, or (Alias set) an
// alias. For a model, Version (with its sources) is the published version when
// there is one, else the draft; PendingDraft says a draft differs from it. For
// an alias the other fields are zero.
type ListItem struct {
	Model
	Version      *Version
	PendingDraft bool
	Alias        *Alias
}

// Kinds of catalog rows (ListFilter.Kind).
const (
	KindStandard = "standard"
	KindAlias    = "alias"
)

// ListFilter narrows List. Empty fields do not filter. An alias row matches
// Platform and Status by its model's, Search by its own name or its model's
// code.
type ListFilter struct {
	Search   string
	Platform string
	Status   string
	Kind     string
}

// Page is a LIMIT / OFFSET window.
type Page struct {
	Limit, Offset int
}

// VersionInput is the editable content of a draft.
type VersionInput struct {
	DisplayName   string
	Vendor        string
	ModelType     string
	ContextWindow int
	Description   string
	BillingMode   string
	Prices        Prices
}

// SourceInput names an account and the model it is asked for upstream.
type SourceInput struct {
	AccountID        int64
	UpstreamModel    string
	Enabled          bool
	SourceRole       string
	FallbackPriority int
}

// CreateInput creates a draft model.
type CreateInput struct {
	Code     string
	Platform string
	Access   string
	Version  VersionInput
	Sources  []SourceInput
}

// UpdateInput replaces the draft. Sources nil keeps the draft's sources.
// Access is not part of it: it is the model's, set by SetAccess.
type UpdateInput struct {
	RowVersion int64
	Code       string
	Platform   string
	Version    VersionInput
	Sources    *[]SourceInput
}

// sameContent reports whether a version already holds this content and these
// sources (sources compared as a set by account).
func sameContent(v *Version, in VersionInput, srcs []SourceInput) bool {
	if v == nil || v.DisplayName != in.DisplayName || v.Vendor != in.Vendor || v.ModelType != in.ModelType ||
		v.ContextWindow != in.ContextWindow || v.Description != in.Description || v.BillingMode != in.BillingMode ||
		!v.Prices.Equal(in.Prices) {
		return false
	}
	return sameSources(v.Sources, srcs)
}

func normalizeSourceRole(role string) string {
	r := strings.ToLower(strings.TrimSpace(role))
	if r == "" {
		return RolePrimary
	}
	return r
}

func validQoSMode(mode string) bool {
	switch mode {
	case QoSModeInherit, QoSModeOff, QoSModeShadow, QoSModeEnforce:
		return true
	default:
		return false
	}
}

func sameSources(have []Source, want []SourceInput) bool {
	if len(have) != len(want) {
		return false
	}
	by := make(map[int64]Source, len(have))
	for _, s := range have {
		by[s.AccountID] = s
	}
	for _, w := range want {
		h, ok := by[w.AccountID]
		if !ok || h.UpstreamModel != w.UpstreamModel || h.Enabled != w.Enabled ||
			normalizeSourceRole(h.SourceRole) != normalizeSourceRole(w.SourceRole) ||
			h.FallbackPriority != w.FallbackPriority {
			return false
		}
	}
	return true
}

// inputOf is a version's content as an input (the shape sameContent compares).
func inputOf(v *Version) (VersionInput, []SourceInput) {
	in := VersionInput{DisplayName: v.DisplayName, Vendor: v.Vendor, ModelType: v.ModelType, ContextWindow: v.ContextWindow,
		Description: v.Description, BillingMode: v.BillingMode, Prices: v.Prices}
	srcs := make([]SourceInput, 0, len(v.Sources))
	for _, s := range v.Sources {
		srcs = append(srcs, SourceInput{
			AccountID:        s.AccountID,
			UpstreamModel:    s.UpstreamModel,
			Enabled:          s.Enabled,
			SourceRole:       normalizeSourceRole(s.SourceRole),
			FallbackPriority: s.FallbackPriority,
		})
	}
	return in, srcs
}

// Candidate is an API key account that can serve catalog models: its model
// mapping keys (Name) and what each is sent upstream as (Upstream).
type Candidate struct {
	AccountID   int64
	Name        string
	Platform    string
	Status      string
	Schedulable bool
	Health      string
	Models      []CandidateModel
}

// CandidateModel is one concrete key of an account's model mapping.
type CandidateModel struct {
	Name     string
	Upstream string
}

// codeRe: no ':' (Gemini paths use it to separate the model from the method,
// models/{model}:generateContent).
var codeRe = regexp.MustCompile(`^[a-z0-9][a-z0-9._/-]{0,127}$`)

// NormalizeCode lower-cases and trims a model code.
func NormalizeCode(s string) string { return strings.ToLower(strings.TrimSpace(s)) }

// validCode checks a code for its platform: '/' is allowed (vendor-style codes
// such as qwen/qwen3) except on gemini, whose v1beta/models/{model} paths would
// not route it.
func validCode(code, platform string) error {
	if !codeRe.MatchString(code) {
		return invalid("code", "lower-case letters, digits and . _ / - only, at most 128 characters")
	}
	if platform == domain.PlatformGemini && strings.Contains(code, "/") {
		return invalid("code", "no / on gemini")
	}
	return nil
}

// validPlatform accepts upstream's concrete platforms (domain.platformList);
// composite is a routing construct, not a platform a model is served on.
func validPlatform(p string) error {
	if !domain.IsConcretePlatform(p) {
		return invalid("platform", "unknown platform")
	}
	return nil
}

func validAccess(a string) error {
	if a != AccessAll && a != AccessGranted {
		return invalid("access", "must be all or granted")
	}
	return nil
}

func validStatus(s string) bool {
	return s == StatusDraft || s == StatusPublished || s == StatusDelisted
}

// normalize trims the text fields and fills the defaults (model type chat,
// billing mode token).
func (v *VersionInput) normalize() {
	v.DisplayName = strings.TrimSpace(v.DisplayName)
	v.Vendor = strings.TrimSpace(v.Vendor)
	v.Description = strings.TrimSpace(v.Description)
	if v.ModelType == "" {
		v.ModelType = ModelTypes[0]
	}
	if v.BillingMode == "" {
		v.BillingMode = BillingToken
	}
}

func (v *VersionInput) validate() error {
	switch {
	case utf8.RuneCountInString(v.DisplayName) > MaxDisplayNameLen || hasControl(v.DisplayName):
		return invalid("display_name", "at most 100 characters")
	case utf8.RuneCountInString(v.Vendor) > MaxVendorLen || hasControl(v.Vendor):
		return invalid("vendor", "at most 64 characters")
	case utf8.RuneCountInString(v.Description) > MaxDescriptionLen || !utf8.ValidString(v.Description) || strings.ContainsRune(v.Description, 0):
		return invalid("description", "at most 2000 characters")
	case v.ContextWindow < 0 || v.ContextWindow > MaxContextWindow:
		return invalid("context_window", "out of range")
	}
	if !contains(ModelTypes, v.ModelType) {
		return invalid("model_type", "unknown model type")
	}
	return validPrices(v.BillingMode, v.Prices)
}

// validPrices checks the prices against the billing mode: token mode takes the
// four token prices, per_request, image and video take the per-request price
// only. Drafts may leave prices unset; completeness is checked at publication.
func validPrices(mode string, p Prices) error {
	token := []struct {
		key string
		v   *float64
	}{{"input_price", p.InputPrice}, {"output_price", p.OutputPrice},
		{"cache_write_price", p.CacheWritePrice}, {"cache_read_price", p.CacheReadPrice}}
	switch mode {
	case BillingToken:
		if p.PerRequestPrice != nil {
			return invalid("prices.per_request_price", "not used in token billing")
		}
		for _, t := range token {
			if err := validPrice("prices."+t.key, t.v, MaxTokenPrice); err != nil {
				return err
			}
		}
		return validTimePricing(p.TimePricing)
	case BillingPerRequest, BillingImage, BillingVideo:
		for _, t := range token {
			if t.v != nil {
				return invalid("prices."+t.key, "not used in per-request billing")
			}
		}
		if p.TimePricing != nil {
			// Upstream refuses it (TIME_PRICING_UNSUPPORTED_MODE).
			return invalid("prices.time_pricing", "token billing only")
		}
		return validPrice("prices.per_request_price", p.PerRequestPrice, MaxRequestPrice)
	default:
		return invalid("billing_mode", "must be token, per_request, image or video")
	}
}

// hhmmRe: a time of day, HH:mm (upstream also reads HH:mm:ss; the catalog
// writes minutes only).
var hhmmRe = regexp.MustCompile(`^([01][0-9]|2[0-3]):[0-5][0-9]$`)

// minuteOf is an HH:mm time in minutes; an end of "00:00" is midnight (1440).
func minuteOf(s string, end bool) int {
	if end && s == "00:00" {
		return 24 * 60
	}
	return int(s[0]-'0')*600 + int(s[1]-'0')*60 + int(s[3]-'0')*10 + int(s[4]-'0')
}

// validTimePricing checks a time pricing (periods sorted, parseTimePricing)
// as upstream will (service.GatexValidateTimePricing), and the catalog's own
// bounds: HH:mm only, at most MaxTimePeriods, multipliers 0.01-MaxTimeMultiplier
// with at most two decimals.
func validTimePricing(t *TimePricing) error {
	if t == nil {
		return nil
	}
	const field = "prices.time_pricing"
	if t.Timezone == "" || t.Timezone == "Local" || len(t.Timezone) > 64 || hasControl(t.Timezone) {
		return invalid(field+".timezone", "an IANA time zone such as Asia/Shanghai")
	}
	if _, err := time.LoadLocation(t.Timezone); err != nil {
		return invalid(field+".timezone", "an IANA time zone such as Asia/Shanghai")
	}
	if len(t.Periods) == 0 || len(t.Periods) > MaxTimePeriods {
		return invalid(field+".periods", fmt.Sprintf("1 to %d periods", MaxTimePeriods))
	}
	prevEnd := 0
	for _, p := range t.Periods {
		if !hhmmRe.MatchString(p.StartTime) || !hhmmRe.MatchString(p.EndTime) {
			return invalid(field+".periods", "times are HH:mm")
		}
		start, end := minuteOf(p.StartTime, false), minuteOf(p.EndTime, true)
		if start >= end {
			return invalid(field+".periods", "a period starts before it ends (end 00:00 = midnight)")
		}
		if start < prevEnd {
			return invalid(field+".periods", "periods overlap")
		}
		prevEnd = end
		m := p.Multiplier
		if math.IsNaN(m) || math.IsInf(m, 0) || m < 0.01 || m > MaxTimeMultiplier || math.Abs(m*100-math.Round(m*100)) > 1e-9 {
			return invalid(field+".periods", fmt.Sprintf("a multiplier is 0.01 to %d, at most two decimals", MaxTimeMultiplier))
		}
	}
	if err := service.GatexValidateTimePricing(t.channel()); err != nil {
		return invalid(field, err.Error())
	}
	return nil
}

// channel is the time pricing as upstream's channel pricing holds it.
func (t *TimePricing) channel() *service.ChannelTimePricing {
	if t == nil {
		return nil
	}
	out := &service.ChannelTimePricing{Timezone: t.Timezone, WeekdaysOnly: t.WeekdaysOnly,
		Periods: make([]service.ChannelTimePricingPeriod, 0, len(t.Periods))}
	for _, p := range t.Periods {
		out.Periods = append(out.Periods, service.ChannelTimePricingPeriod{StartTime: p.StartTime, EndTime: p.EndTime, Multiplier: p.Multiplier})
	}
	return out
}

// timePricingOf reads a channel pricing's time pricing back (no periods = none).
func timePricingOf(c *service.ChannelTimePricing) *TimePricing {
	if c == nil || len(c.Periods) == 0 {
		return nil
	}
	out := &TimePricing{Timezone: c.Timezone, WeekdaysOnly: c.WeekdaysOnly, Periods: make([]TimePricingPeriod, 0, len(c.Periods))}
	for _, p := range c.Periods {
		out.Periods = append(out.Periods, TimePricingPeriod{StartTime: p.StartTime, EndTime: p.EndTime, Multiplier: p.Multiplier})
	}
	return out
}

func validPrice(field string, v *float64, max float64) error {
	if v == nil {
		return nil
	}
	if math.IsNaN(*v) || math.IsInf(*v, 0) || *v < 0 || *v > max {
		return invalid(field, "out of range")
	}
	return nil
}

// normalizeSources trims and checks the source list: unique accounts, a
// non-empty upstream model, at most MaxSources.
func normalizeSources(in []SourceInput) ([]SourceInput, error) {
	if len(in) > MaxSources {
		return nil, ErrTooManySources
	}
	out := make([]SourceInput, 0, len(in))
	seen := make(map[int64]bool, len(in))
	for _, s := range in {
		s.UpstreamModel = strings.TrimSpace(s.UpstreamModel)
		s.SourceRole = normalizeSourceRole(s.SourceRole)
		if err := validSource(s); err != nil {
			if s.AccountID > 0 {
				return nil, sourceErr(s.AccountID, err)
			}
			return nil, err
		}
		if seen[s.AccountID] {
			return nil, sourceErr(s.AccountID, ErrSourceExists)
		}
		seen[s.AccountID] = true
		out = append(out, s)
	}
	return out, nil
}

func validSource(s SourceInput) error {
	if s.AccountID <= 0 {
		return invalid("sources.account_id", "required")
	}
	if s.UpstreamModel == "" || utf8.RuneCountInString(s.UpstreamModel) > MaxUpstreamLen || hasControl(s.UpstreamModel) || strings.ContainsAny(s.UpstreamModel, " \t") {
		return invalid("sources.upstream_model", "required, at most 200 characters, no spaces")
	}
	role := normalizeSourceRole(s.SourceRole)
	if role != RolePrimary && role != RoleFallback {
		return invalid("sources.source_role", "primary or fallback")
	}
	if s.FallbackPriority < 0 {
		return invalid("sources.fallback_priority", "must be non-negative")
	}
	return nil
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

func contains(list []string, s string) bool {
	for _, x := range list {
		if x == s {
			return true
		}
	}
	return false
}
