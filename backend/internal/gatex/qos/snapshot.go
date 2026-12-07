package qos

import (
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

// OverrideQuota stores per-model percentages for one queue.
type OverrideQuota struct {
	MinPct int
	MaxPct int
}

// ModelPrimarySourceState stores a primary source's concurrency & health columns
// for continuous $C_m$ recalculation.
type ModelPrimarySourceState struct {
	AccountID              int64
	AccountName            string
	Status                 string
	Schedulable            bool
	Concurrency            int
	RateLimitResetAt       *time.Time
	OverloadUntil          *time.Time
	TempUnschedulableUntil *time.Time
}

// IsHealthy reports whether the upstream account is currently schedulable.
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
		healthy := ps.IsHealthy(now)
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
		sources = append(sources, ModelPrimarySourceCapacity{
			AccountID:   ps.AccountID,
			AccountName: ps.AccountName,
			Concurrency: ps.Concurrency,
			Health:      health,
			Counted:     counted,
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
// API key bindings, and published model capacities.
type Snapshot struct {
	GlobalMode        string
	Queues            map[int64]*Queue
	EnabledQueues     []*Queue
	DefaultQueueID    int64
	UserVIPs          map[int64]bool
	NativeToGatexUser map[int64]int64
	NativeToTeam      map[int64]int64
	KeyBindings       map[int64]APIKeyBindingSnapshot
	Models            map[string]*ModelSnapshot // lowercase canonical code -> model
	ModelsByID        map[int64]*ModelSnapshot
	LoadedAt          time.Time
}

func newEmptySnapshot() *Snapshot {
	return &Snapshot{
		GlobalMode:        ModeOff,
		Queues:            make(map[int64]*Queue),
		UserVIPs:          make(map[int64]bool),
		NativeToGatexUser: make(map[int64]int64),
		NativeToTeam:      make(map[int64]int64),
		KeyBindings:       make(map[int64]APIKeyBindingSnapshot),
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
	if q == nil && s.DefaultQueueID > 0 {
		q = s.Queues[s.DefaultQueueID]
	}

	var out EffectiveContext
	if q != nil {
		out.QueueID = q.ID
		out.QueueCode = q.Code
		out.PerKeyMax = q.PerKeyMax
	}
	if hasBind && keyBind.PerKeyMaxOverride != nil {
		out.PerKeyMax = *keyBind.PerKeyMaxOverride
	}

	// VIP = gatex_users.is_vip || gatex_api_key_qos_bindings.is_vip
	isVIP := hasBind && keyBind.IsVIP
	if !isVIP && nativeUserID > 0 {
		if gid := s.NativeToGatexUser[nativeUserID]; gid > 0 && s.UserVIPs[gid] {
			isVIP = true
		}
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
		if m != nil && m.QoSOverrideEnabled {
			if ov, ok := m.Overrides[q.ID]; ok {
				minPct = ov.MinPct
				maxPct = ov.MaxPct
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
