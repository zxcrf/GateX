package qos

import (
	"bytes"
	"encoding/json"
	"sort"
	"strings"
	"time"
)

// APIKeyBindingSnapshot captures an API key's QoS and routing overrides in memory.
type APIKeyBindingSnapshot struct {
	QueueID           *int64
	IsVIP             bool
	PerKeyMaxOverride *int
	RoutingPolicyID   *int64
}

// OverrideQuota stores per-model percentages and optional nullable wait depth overrides for one queue.
type OverrideQuota struct {
	MinPct         int
	MaxPct         int
	WaitDepthMode  *string
	WaitDepthValue *int
}

// RoutingPolicySummary captures the minimal routing policy flags needed for
// mixed hard-isolation risk checks on models.
type RoutingPolicySummary struct {
	ID                  int64
	Code                string
	Name                string
	SensitiveHardFilter bool
	VIPFastTierEnabled  bool
	VIPFastTierAction   string
	IsDefault           bool
}

// ModelPrimarySourceState stores a primary source's concurrency & health columns
// for continuous $C_m$ recalculation and provider risk checks.
type ModelPrimarySourceState struct {
	AccountID              int64
	AccountName            string
	UpstreamModel          string
	Status                 string
	Schedulable            bool
	Concurrency            int
	Region                 string
	PerformanceTier        string
	RateLimitResetAt       *time.Time
	OverloadUntil          *time.Time
	TempUnschedulableUntil *time.Time
	ModelRateLimits        map[string]time.Time
}

// parseModelRateLimits parses accounts.extra["model_rate_limits"] JSON into a
// canonical lowercased scope -> resetAt map, silently skipping malformed entries.
func parseModelRateLimits(raw []byte) map[string]time.Time {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) || bytes.Equal(trimmed, []byte("{}")) {
		return nil
	}
	var entries map[string]json.RawMessage
	if err := json.Unmarshal(trimmed, &entries); err != nil || len(entries) == 0 {
		return nil
	}
	var out map[string]time.Time
	for scope, val := range entries {
		k := strings.ToLower(strings.TrimSpace(scope))
		if k == "" {
			continue
		}
		var obj struct {
			ResetAt string `json:"rate_limit_reset_at"`
		}
		var ts string
		if err := json.Unmarshal(val, &obj); err == nil && strings.TrimSpace(obj.ResetAt) != "" {
			ts = strings.TrimSpace(obj.ResetAt)
		} else {
			var bare string
			if err := json.Unmarshal(val, &bare); err == nil {
				ts = strings.TrimSpace(bare)
			}
		}
		if ts == "" {
			continue
		}
		parsed, err := time.Parse(time.RFC3339, ts)
		if err != nil {
			parsed, err = time.Parse(time.RFC3339Nano, ts)
		}
		if err != nil {
			continue
		}
		if out == nil {
			out = make(map[string]time.Time, len(entries))
		}
		out[k] = parsed
	}
	return out
}

func normalizeModelRateScope(model string) string {
	normalized := strings.ToLower(strings.TrimSpace(model))
	if idx := strings.LastIndex(normalized, "/publishers/google/models/"); idx != -1 {
		normalized = normalized[idx+len("/publishers/google/models/"):]
	} else if idx := strings.LastIndex(normalized, "/publishers/anthropic/models/"); idx != -1 {
		normalized = normalized[idx+len("/publishers/anthropic/models/"):]
	} else if idx := strings.LastIndex(normalized, "/models/"); idx != -1 {
		normalized = normalized[idx+len("/models/"):]
	} else {
		normalized = strings.TrimPrefix(normalized, "publishers/google/models/")
		normalized = strings.TrimPrefix(normalized, "publishers/anthropic/models/")
		normalized = strings.TrimPrefix(normalized, "models/")
	}
	return normalized
}

// IsHealthy reports whether the upstream account is currently schedulable at the account level.
func (s ModelPrimarySourceState) IsHealthy(now time.Time) bool {
	if s.Status != "active" || !s.Schedulable {
		return false
	}
	if s.RateLimitResetAt != nil && now.Before(*s.RateLimitResetAt) {
		return false
	}
	if s.OverloadUntil != nil && now.Before(*s.OverloadUntil) {
		return false
	}
	if s.TempUnschedulableUntil != nil && now.Before(*s.TempUnschedulableUntil) {
		return false
	}
	return true
}

// IsHealthyForModel reports whether the upstream source is currently schedulable
// for modelCode, checking both account-level pauses and model-scoped rate limits.
func (s ModelPrimarySourceState) IsHealthyForModel(modelCode string, now time.Time) bool {
	if !s.IsHealthy(now) {
		return false
	}
	if len(s.ModelRateLimits) == 0 {
		return true
	}
	u := strings.ToLower(strings.TrimSpace(s.UpstreamModel))
	c := strings.ToLower(strings.TrimSpace(modelCode))

	isLimited := func(key string) bool {
		if key == "" {
			return false
		}
		resetAt, ok := s.ModelRateLimits[key]
		return ok && now.Before(resetAt)
	}

	if isLimited(u) || isLimited(c) || isLimited("aicredits") {
		return false
	}
	if (strings.Contains(u, "fable") || strings.Contains(c, "fable")) && isLimited("claude-fable-5") {
		return false
	}
	for _, m := range [2]string{u, c} {
		if m == "" {
			continue
		}
		norm := normalizeModelRateScope(m)
		if norm != m && isLimited(norm) {
			return false
		}
		if strings.HasPrefix(norm, "gemini-") && !strings.Contains(norm, "-image") && isLimited("antigravity:gemini") {
			return false
		}
		if (norm == "gemini-4-argon" || strings.HasPrefix(norm, "gemini-4-argon-")) && isLimited("antigravity:gemini:argon") {
			return false
		}
	}
	return true
}

// ModelSnapshot represents one catalog model in the immutable QoS snapshot.
type ModelSnapshot struct {
	ID                 int64
	Code               string
	Status             string
	CappedCM           int
	QoSMode            string
	QoSOverrideEnabled bool
	RowVersion         int64
	PrimarySources     []ModelPrimarySourceState
	Overrides          map[int64]OverrideQuota
}

// isPublished reports whether the model is currently published for live runtime traffic.
// Empty Status (synthetic unit-test literals) is treated as published; explicit draft/delisted are excluded.
func (m *ModelSnapshot) isPublished() bool {
	return m != nil && (m.Status == "" || m.Status == "published")
}

// ComputeRawCapacity evaluates the three-tier raw model concurrency $C_m$ and
// whether the model is currently in unlimited-source passthrough mode.
// If no healthy primary source exists, capacity is 0 (never passthrough, even when CappedCM > 0).
// Otherwise CappedCM > 0 caps effective capacity at min(CappedCM, healthySum) (or CappedCM when an
// unlimited healthy primary source is present), and passthrough applies only when CappedCM == 0
// with a healthy unlimited primary source.
func (m *ModelSnapshot) ComputeRawCapacity(now time.Time) (rawCM int, passthrough bool, sources []ModelPrimarySourceCapacity) {
	if m == nil {
		return 0, false, nil
	}
	sources = make([]ModelPrimarySourceCapacity, 0, len(m.PrimarySources))
	sum := 0
	hasUnlimited := false
	for _, ps := range m.PrimarySources {
		healthy := ps.IsHealthyForModel(m.Code, now)
		health := "unschedulable"
		if ps.Status == "error" || ps.Status == "disabled" {
			health = ps.Status
		} else if healthy {
			health = "healthy"
		}
		counted := false
		if healthy {
			counted = true
			if ps.Concurrency <= 0 {
				hasUnlimited = true
			} else {
				sum += ps.Concurrency
			}
		}
		region := ps.Region
		if region == "" {
			region = "internal"
		}
		tier := ps.PerformanceTier
		if tier == "" {
			tier = "normal"
		}
		sources = append(sources, ModelPrimarySourceCapacity{
			AccountID:       ps.AccountID,
			AccountName:     ps.AccountName,
			Concurrency:     ps.Concurrency,
			Health:          health,
			Counted:         counted,
			Region:          region,
			PerformanceTier: tier,
		})
	}
	if !hasUnlimited && sum == 0 {
		return 0, false, sources
	}
	if m.CappedCM > 0 {
		if hasUnlimited || m.CappedCM < sum {
			return m.CappedCM, false, sources
		}
		return sum, false, sources
	}
	if hasUnlimited {
		return 0, true, sources
	}
	return sum, false, sources
}

// Snapshot is an immutable point-in-time view of QoS settings, queues, VIPs,
// API key bindings, routing policy flags, and published model capacities.
type Snapshot struct {
	GlobalMode             string
	Queues                 map[int64]*Queue
	EnabledQueues          []*Queue
	DefaultQueueID         int64
	UserVIPs               map[int64]bool
	NativeToGatexUser      map[int64]int64
	NativeToTeam           map[int64]int64
	UserBindings           map[int64]int64
	KeyBindings            map[int64]APIKeyBindingSnapshot
	RoutingPolicies        map[int64]RoutingPolicySummary
	DefaultRoutingPolicyID int64
	Models                 map[string]*ModelSnapshot // lowercase canonical code -> model
	ModelsByID             map[int64]*ModelSnapshot
	CfgVer                 int64
	LoadedAt               time.Time
}

func newEmptySnapshot() *Snapshot {
	return &Snapshot{
		GlobalMode:        ModeOff,
		Queues:            make(map[int64]*Queue),
		UserVIPs:          make(map[int64]bool),
		NativeToGatexUser: make(map[int64]int64),
		NativeToTeam:      make(map[int64]int64),
		UserBindings:      make(map[int64]int64),
		KeyBindings:       make(map[int64]APIKeyBindingSnapshot),
		RoutingPolicies:   make(map[int64]RoutingPolicySummary),
		Models:            make(map[string]*ModelSnapshot),
		ModelsByID:        make(map[int64]*ModelSnapshot),
	}
}

// EffectiveMode resolves the rollout mode for modelCode: explicit model mode if
// set (not inherit/empty), otherwise GlobalMode.
func (s *Snapshot) EffectiveMode(modelCode string) string {
	global := ModeOff
	if s != nil && ValidGlobalMode(s.GlobalMode) {
		global = s.GlobalMode
	}
	if s == nil {
		return global
	}
	code := strings.ToLower(strings.TrimSpace(modelCode))
	if m := s.Models[code]; m != nil && m.isPublished() {
		mode := strings.ToLower(strings.TrimSpace(m.QoSMode))
		if mode != "" && mode != ModeInherit && ValidGlobalMode(mode) {
			return mode
		}
	}
	return global
}

// ResolveEffectiveContext resolves queue assignment, VIP identity, per_key_max
// cap, and routing policy ID in O(1) memory lookups.
func (s *Snapshot) ResolveEffectiveContext(nativeUserID, apiKeyID, defaultRoutingPolicyID int64) EffectiveContext {
	if s == nil {
		return EffectiveContext{RoutingPolicyID: defaultRoutingPolicyID}
	}
	var out EffectiveContext
	if nativeUserID > 0 {
		out.GatexUserID = s.NativeToGatexUser[nativeUserID]
	}

	var q *Queue
	var keyBind APIKeyBindingSnapshot
	var hasBind bool
	if apiKeyID > 0 {
		keyBind, hasBind = s.KeyBindings[apiKeyID]
		if hasBind && keyBind.QueueID != nil {
			if candidate := s.Queues[*keyBind.QueueID]; candidate != nil && candidate.Enabled {
				q = candidate
			}
		}
	}
	// Precedence: explicit API key binding > user default binding > built-in default queue.
	if q == nil && out.GatexUserID > 0 {
		if uqid, ok := s.UserBindings[out.GatexUserID]; ok && uqid > 0 {
			if candidate := s.Queues[uqid]; candidate != nil && candidate.Enabled {
				q = candidate
			}
		}
	}
	if q == nil && s.DefaultQueueID > 0 {
		q = s.Queues[s.DefaultQueueID]
	}
	if q != nil {
		out.QueueID = q.ID
		out.QueueCode = q.Code
		out.PerKeyMax = q.PerKeyMax
		out.PerUserMax = q.PerUserMax
		if ValidBillingMultiplier(q.BillingMultiplier) {
			out.BillingMultiplier = q.BillingMultiplier
		} else {
			out.BillingMultiplier = BillingMultiplierStandard
		}
	} else {
		out.BillingMultiplier = BillingMultiplierStandard
	}
	if hasBind && keyBind.PerKeyMaxOverride != nil {
		out.PerKeyMax = *keyBind.PerKeyMaxOverride
	}

	// VIP = gatex_users.is_vip || gatex_api_key_qos_bindings.is_vip
	isVIP := hasBind && keyBind.IsVIP
	if !isVIP && out.GatexUserID > 0 && s.UserVIPs[out.GatexUserID] {
		isVIP = true
	}
	out.IsVIP = isVIP

	// Routing priority chain: explicit API Key override -> Queue routing policy -> Global default
	if hasBind && keyBind.RoutingPolicyID != nil && *keyBind.RoutingPolicyID > 0 {
		out.RoutingPolicyID = *keyBind.RoutingPolicyID
	} else if q != nil && q.RoutingPolicyID != nil && *q.RoutingPolicyID > 0 {
		out.RoutingPolicyID = *q.RoutingPolicyID
	} else {
		out.RoutingPolicyID = defaultRoutingPolicyID
	}
	return out
}

// ResolveEffectiveDetail returns the resolved QoS queue, source, VIP status,
// concurrency caps, and queue scheduling parameters in O(1) memory lookups.
func (s *Snapshot) ResolveEffectiveDetail(nativeUserID, gatexUserID, apiKeyID int64) EffectiveDetail {
	out := EffectiveDetail{
		GlobalMode:  ModeOff,
		QueueSource: "default",
		VIPSource:   "none",
	}
	if s == nil {
		return out
	}
	if ValidGlobalMode(s.GlobalMode) {
		out.GlobalMode = s.GlobalMode
	}
	out.Enabled = out.GlobalMode != ModeOff

	if gatexUserID <= 0 && nativeUserID > 0 {
		gatexUserID = s.NativeToGatexUser[nativeUserID]
	}

	var q *Queue
	var keyBind APIKeyBindingSnapshot
	var hasBind bool
	if apiKeyID > 0 {
		keyBind, hasBind = s.KeyBindings[apiKeyID]
		if hasBind && keyBind.QueueID != nil {
			if candidate := s.Queues[*keyBind.QueueID]; candidate != nil && candidate.Enabled {
				q = candidate
				out.QueueSource = "key_binding"
			}
		}
	}
	if q == nil && gatexUserID > 0 {
		if uqid, ok := s.UserBindings[gatexUserID]; ok && uqid > 0 {
			if candidate := s.Queues[uqid]; candidate != nil && candidate.Enabled {
				q = candidate
				out.QueueSource = "user_binding"
			}
		}
	}
	if q == nil && s.DefaultQueueID > 0 {
		q = s.Queues[s.DefaultQueueID]
		out.QueueSource = "default"
	}
	if q != nil {
		out.QueueID = q.ID
		out.QueueCode = q.Code
		out.QueueName = q.Name
		out.QueuePriority = q.Priority
		out.QueueIsDefault = q.IsDefault
		out.PerKeyMax = q.PerKeyMax
		out.PerUserMax = q.PerUserMax
		out.MinPct = q.MinPct
		out.MaxPct = q.MaxPct
		out.HardReserve = q.HardReserve
		out.OverflowMode = q.OverflowMode
	}
	if hasBind && keyBind.PerKeyMaxOverride != nil {
		out.PerKeyMax = *keyBind.PerKeyMaxOverride
		out.PerKeyOverridden = true
	}

	if hasBind && keyBind.IsVIP {
		out.IsVIP = true
		out.VIPSource = "key"
	} else if gatexUserID > 0 && s.UserVIPs[gatexUserID] {
		out.IsVIP = true
		out.VIPSource = "user"
	}

	var pid int64
	if hasBind && keyBind.RoutingPolicyID != nil && *keyBind.RoutingPolicyID > 0 {
		pid = *keyBind.RoutingPolicyID
	} else if q != nil && q.RoutingPolicyID != nil && *q.RoutingPolicyID > 0 {
		pid = *q.RoutingPolicyID
	} else {
		pid = s.DefaultRoutingPolicyID
	}
	if pid > 0 {
		if pol, ok := s.RoutingPolicies[pid]; ok {
			if pol.Name != "" {
				out.RoutingPolicyName = pol.Name
			} else {
				out.RoutingPolicyName = pol.Code
			}
		}
	}
	return out
}

// GovernanceKeyFilter returns matching API key IDs and GateX user IDs for a
// static governance filter ("vip" or "key_queue").
func (s *Snapshot) GovernanceKeyFilter(kind string) (keyIDs []int64, gatexUserIDs []int64) {
	if s == nil {
		return nil, nil
	}
	switch kind {
	case "vip":
		for id, kb := range s.KeyBindings {
			if kb.IsVIP {
				keyIDs = append(keyIDs, id)
			}
		}
		for uid, vip := range s.UserVIPs {
			if vip {
				gatexUserIDs = append(gatexUserIDs, uid)
			}
		}
	case "key_queue":
		for id, kb := range s.KeyBindings {
			if kb.QueueID != nil {
				if q := s.Queues[*kb.QueueID]; q != nil && q.Enabled {
					keyIDs = append(keyIDs, id)
				}
			}
		}
	}
	return keyIDs, gatexUserIDs
}

// VIPGatexUserIDs returns a copy of all GateX user IDs marked as VIP.
func (s *Snapshot) VIPGatexUserIDs() []int64 {
	if s == nil || len(s.UserVIPs) == 0 {
		return nil
	}
	out := make([]int64, 0, len(s.UserVIPs))
	for uid, vip := range s.UserVIPs {
		if vip {
			out = append(out, uid)
		}
	}
	return out
}

// SlotSpecsForModel builds SlotSpec entries for every enabled queue (and any
// requested draining queue IDs if present in Queues), applying per-model
// overrides when qos_override_enabled is true on m.
func (s *Snapshot) SlotSpecsForModel(m *ModelSnapshot) []SlotSpec {
	if s == nil {
		return nil
	}
	specs := make([]SlotSpec, 0, len(s.EnabledQueues))
	for _, q := range s.EnabledQueues {
		if q == nil {
			continue
		}
		minPct, maxPct := q.MinPct, q.MaxPct
		wdMode, wdVal := NormalizeWaitDepth(q.WaitDepthMode, q.WaitDepthValue)
		if m != nil && m.QoSOverrideEnabled {
			if ov, ok := m.Overrides[q.ID]; ok {
				minPct = ov.MinPct
				maxPct = ov.MaxPct
				if ov.WaitDepthMode != nil && ov.WaitDepthValue != nil {
					wdMode, wdVal = NormalizeWaitDepth(*ov.WaitDepthMode, *ov.WaitDepthValue)
				}
			} else if !q.IsDefault {
				minPct = 0
				maxPct = q.MaxPct
			}
		}
		specs = append(specs, SlotSpec{
			QueueID:        q.ID,
			Priority:       q.Priority,
			MinPct:         minPct,
			MaxPct:         maxPct,
			MaxWaitSeconds: q.MaxWaitSeconds,
			WaitDepthMode:  wdMode,
			WaitDepthValue: wdVal,
			OverflowMode:   q.OverflowMode,
			HardReserve:    q.HardReserve,
			PerKeyMax:      q.PerKeyMax,
			IsDefault:      q.IsDefault,
			State:          StateActive,
		})
	}
	return specs
}

// Model returns the ModelSnapshot by case-insensitive canonical code.
func (s *Snapshot) Model(code string) *ModelSnapshot {
	if s == nil {
		return nil
	}
	return s.Models[strings.ToLower(strings.TrimSpace(code))]
}

type modelEffectiveCap struct {
	effectiveCM int
	passthrough bool
}

type sharedOtherInfo struct {
	otherCM        int
	otherUnlimited bool
	otherCodes     []string
}

// ComputeSharedProviderAnalysis checks whether multiple published models sharing
// the same finite-concurrency primary provider have combined effective capacities
// exceeding the provider's physical concurrency limit (or include a passthrough model).
func (s *Snapshot) ComputeSharedProviderAnalysis(effCaps map[string]modelEffectiveCap) (
	allWarnings []SharedProviderWarning,
	byModel map[int64][]SharedProviderWarning,
	otherByModelAccount map[int64]map[int64]sharedOtherInfo,
) {
	if s == nil {
		return nil, nil, nil
	}
	type providerUsage struct {
		accountID   int64
		accountName string
		concurrency int
		models      []SharedProviderModelRef
		seenModel   map[int64]bool
	}
	byAcc := make(map[int64]*providerUsage)
	for _, ms := range s.Models {
		if !ms.isPublished() {
			continue
		}
		capInfo := effCaps[canonicalModelKeyPart(ms.Code)]
		for _, ps := range ms.PrimarySources {
			u := byAcc[ps.AccountID]
			if u == nil {
				u = &providerUsage{
					accountID:   ps.AccountID,
					accountName: ps.AccountName,
					concurrency: ps.Concurrency,
					seenModel:   make(map[int64]bool),
				}
				byAcc[ps.AccountID] = u
			}
			if u.seenModel[ms.ID] {
				continue
			}
			u.seenModel[ms.ID] = true
			u.models = append(u.models, SharedProviderModelRef{
				ModelID:     ms.ID,
				ModelCode:   ms.Code,
				EffectiveCM: capInfo.effectiveCM,
				CappedCM:    ms.CappedCM,
				Passthrough: capInfo.passthrough,
			})
		}
	}

	accIDs := make([]int64, 0, len(byAcc))
	for id, u := range byAcc {
		if len(u.models) >= 2 {
			accIDs = append(accIDs, id)
		}
	}
	sort.Slice(accIDs, func(i, j int) bool { return accIDs[i] < accIDs[j] })

	byModel = make(map[int64][]SharedProviderWarning)
	otherByModelAccount = make(map[int64]map[int64]sharedOtherInfo)

	for _, id := range accIDs {
		u := byAcc[id]
		sort.Slice(u.models, func(i, j int) bool {
			if u.models[i].ModelCode != u.models[j].ModelCode {
				return u.models[i].ModelCode < u.models[j].ModelCode
			}
			return u.models[i].ModelID < u.models[j].ModelID
		})
		sumCM := 0
		hasUnlimited := false
		for _, m := range u.models {
			if m.Passthrough {
				hasUnlimited = true
			} else if m.EffectiveCM > 0 {
				sumCM += m.EffectiveCM
			}
		}
		for _, self := range u.models {
			otherCM := 0
			otherUnlim := false
			codes := make([]string, 0, len(u.models)-1)
			for _, other := range u.models {
				if other.ModelID == self.ModelID {
					continue
				}
				codes = append(codes, other.ModelCode)
				if other.Passthrough {
					otherUnlim = true
				} else if other.EffectiveCM > 0 {
					otherCM += other.EffectiveCM
				}
			}
			if otherByModelAccount[self.ModelID] == nil {
				otherByModelAccount[self.ModelID] = make(map[int64]sharedOtherInfo)
			}
			otherByModelAccount[self.ModelID][u.accountID] = sharedOtherInfo{
				otherCM:        otherCM,
				otherUnlimited: otherUnlim,
				otherCodes:     codes,
			}
		}
		if u.concurrency > 0 && (sumCM > u.concurrency || hasUnlimited) {
			w := SharedProviderWarning{
				AccountID:           u.accountID,
				AccountName:         u.accountName,
				ProviderConcurrency: u.concurrency,
				SumEffectiveCM:      sumCM,
				HasUnlimitedModel:   hasUnlimited,
				Models:              u.models,
			}
			allWarnings = append(allWarnings, w)
			for _, m := range u.models {
				byModel[m.ModelID] = append(byModel[m.ModelID], w)
			}
		}
	}
	return allWarnings, byModel, otherByModelAccount
}

// ComputeIsolationWarnings flags models whose primary sources mix internal/external
// regions or fast/normal tiers while an active routing policy applies hard filtering.
func (s *Snapshot) ComputeIsolationWarnings(ms *ModelSnapshot) []IsolationWarning {
	if s == nil || ms == nil || len(s.RoutingPolicies) == 0 || len(ms.PrimarySources) < 2 {
		return nil
	}
	var hasInternal, hasExternal, hasFast, hasNormal bool
	for _, ps := range ms.PrimarySources {
		if ps.Region == "external" {
			hasExternal = true
		} else {
			hasInternal = true
		}
		if ps.PerformanceTier == "fast" {
			hasFast = true
		} else {
			hasNormal = true
		}
	}
	if (!hasInternal || !hasExternal) && (!hasFast || !hasNormal) {
		return nil
	}

	activePolicyIDs := make(map[int64]bool)
	for _, q := range s.EnabledQueues {
		if q == nil {
			continue
		}
		if q.RoutingPolicyID != nil && *q.RoutingPolicyID > 0 {
			activePolicyIDs[*q.RoutingPolicyID] = true
		} else if s.DefaultRoutingPolicyID > 0 {
			activePolicyIDs[s.DefaultRoutingPolicyID] = true
		}
	}
	for _, kb := range s.KeyBindings {
		if kb.RoutingPolicyID != nil && *kb.RoutingPolicyID > 0 {
			activePolicyIDs[*kb.RoutingPolicyID] = true
		}
	}
	if len(activePolicyIDs) == 0 && s.DefaultRoutingPolicyID > 0 {
		activePolicyIDs[s.DefaultRoutingPolicyID] = true
	}

	var regionPolicies, vipPolicies []string
	for pid := range activePolicyIDs {
		pol, ok := s.RoutingPolicies[pid]
		if !ok {
			continue
		}
		name := pol.Name
		if name == "" {
			name = pol.Code
		}
		if hasInternal && hasExternal && pol.SensitiveHardFilter {
			regionPolicies = append(regionPolicies, name)
		}
		if hasFast && hasNormal && pol.VIPFastTierEnabled && pol.VIPFastTierAction == "hard_filter" {
			vipPolicies = append(vipPolicies, name)
		}
	}
	sort.Strings(regionPolicies)
	sort.Strings(vipPolicies)

	var out []IsolationWarning
	if len(regionPolicies) > 0 {
		out = append(out, IsolationWarning{
			Kind:        "region_hard_filter",
			PolicyNames: regionPolicies,
			Detail:      "该模型混挂内网与外网节点，且生效调度策略开启了内网硬过滤；建议拆分独立模型分别挂载，避免容量高估导致 503。",
		})
	}
	if len(vipPolicies) > 0 {
		out = append(out, IsolationWarning{
			Kind:        "vip_hard_filter",
			PolicyNames: vipPolicies,
			Detail:      "该模型混挂高速与普通节点，且生效调度策略开启了 VIP 高速硬排除；建议拆分独立模型或改为优先高速、满载降级。",
		})
	}
	return out
}
