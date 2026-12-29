package qos

import "sort"

// SlotSpec describes a queue's percentage quotas and runtime state for slot allocation.
type SlotSpec struct {
	QueueID        int64
	Priority       int
	MinPct         int
	MaxPct         int
	MaxWaitSeconds int
	WaitDepthMode  string
	WaitDepthValue int
	OverflowMode   string
	HardReserve    bool
	PerKeyMax      int
	IsDefault      bool
	State          string // StateActive | StateDraining
}

// AllocatedSlot holds the computed integer concurrency bounds for a single queue
// at a given model concurrency C_m.
type AllocatedSlot struct {
	QueueID      int64
	Priority     int
	MinSlots     int
	MaxSlots     int
	WaitDepth    int
	MaxWaitMs    int64
	OverflowMode string
	HardReserve  bool
	PerKeyMax    int
	State        string
}

// RedisSpec returns the compact colon-delimited value stored in qos:{m}:meta.
func (a AllocatedSlot) RedisSpec() string {
	hr := 0
	if a.HardReserve && a.State == StateActive {
		hr = 1
	}
	ov := a.OverflowMode
	if !ValidOverflowMode(ov) {
		ov = OverflowRetryPool
	}
	state := a.State
	if state == "" {
		state = StateActive
	}
	return fmtSpec(a.Priority, a.MinSlots, a.MaxSlots, a.MaxWaitMs, ov, hr, a.PerKeyMax, state)
}

func fmtSpec(prio, minS, maxS int, waitMs int64, ov string, hr, perKeyMax int, state string) string {
	return itoa(prio) + ":" + itoa(minS) + ":" + itoa(maxS) + ":" + i64toa(waitMs) + ":" + ov + ":" + itoa(hr) + ":" + itoa(perKeyMax) + ":" + state
}

// AllocateSlots runs the three-step non-negative integer conservation algorithm
// over active queues and preserves draining queues with min_slots = 0.
// For any C_m >= 1 and active queue specs with sum(min_pct) == 100 (and a
// default queue present), sum(MinSlots over active queues) == C_m and every
// MinSlots >= 0.
func AllocateSlots(cm int, specs []SlotSpec) map[int64]AllocatedSlot {
	out := make(map[int64]AllocatedSlot, len(specs))
	if cm <= 0 {
		for _, s := range specs {
			state := s.State
			if state == "" {
				state = StateActive
			}
			out[s.QueueID] = AllocatedSlot{
				QueueID:      s.QueueID,
				Priority:     s.Priority,
				MinSlots:     0,
				MaxSlots:     0,
				WaitDepth:    0,
				MaxWaitMs:    int64(s.MaxWaitSeconds) * 1000,
				OverflowMode: s.OverflowMode,
				HardReserve:  s.HardReserve && state == StateActive,
				PerKeyMax:    s.PerKeyMax,
				State:        state,
			}
		}
		return out
	}

	var active []*SlotSpec
	var defaultIdx = -1
	base := make([]int, len(specs))
	sumBase := 0

	for i := range specs {
		s := specs[i]
		state := s.State
		if state == "" {
			state = StateActive
		}
		if state == StateDraining {
			rawMax := (cm * s.MaxPct) / 100
			if rawMax < 1 {
				rawMax = 1
			}
			if rawMax > cm {
				rawMax = cm
			}
			wd := ComputeWaitDepth(rawMax, s.WaitDepthMode, s.WaitDepthValue)
			if s.OverflowMode == OverflowFailFast {
				wd = 0
			}
			out[s.QueueID] = AllocatedSlot{
				QueueID:      s.QueueID,
				Priority:     s.Priority,
				MinSlots:     0,
				MaxSlots:     rawMax,
				WaitDepth:    wd,
				MaxWaitMs:    int64(s.MaxWaitSeconds) * 1000,
				OverflowMode: s.OverflowMode,
				HardReserve:  false,
				PerKeyMax:    s.PerKeyMax,
				State:        StateDraining,
			}
			continue
		}
		idx := len(active)
		active = append(active, &specs[i])
		b := (cm * s.MinPct) / 100
		if b < 0 {
			b = 0
		}
		base[idx] = b
		sumBase += b
		if s.IsDefault && defaultIdx == -1 {
			defaultIdx = idx
		}
	}

	if len(active) == 0 {
		return out
	}

	remainder := cm - sumBase
	if remainder > 0 {
		// Step 2: sort non-default active queues with MinPct > 0 and floor == 0
		// by Priority ASC (P1 before P4), tie-breaking by QueueID ASC.
		type candidate struct {
			idx      int
			priority int
			queueID  int64
		}
		var zeroCands []candidate
		for idx, s := range active {
			if idx == defaultIdx {
				continue
			}
			if s.MinPct > 0 && base[idx] == 0 {
				zeroCands = append(zeroCands, candidate{idx: idx, priority: s.Priority, queueID: s.QueueID})
			}
		}
		sort.Slice(zeroCands, func(i, j int) bool {
			if zeroCands[i].priority != zeroCands[j].priority {
				return zeroCands[i].priority < zeroCands[j].priority
			}
			return zeroCands[i].queueID < zeroCands[j].queueID
		})
		for _, c := range zeroCands {
			if remainder <= 0 {
				break
			}
			base[c.idx]++
			remainder--
		}
	}

	if remainder > 0 {
		// Step 3: return remaining integer dust to the default queue (or highest
		// priority active queue if no default exists in test fixtures).
		targetIdx := defaultIdx
		if targetIdx < 0 {
			bestP := active[0].Priority
			bestID := active[0].QueueID
			targetIdx = 0
			for idx, s := range active[1:] {
				realIdx := idx + 1
				if s.Priority < bestP || (s.Priority == bestP && s.QueueID < bestID) {
					bestP = s.Priority
					bestID = s.QueueID
					targetIdx = realIdx
				}
			}
		}
		base[targetIdx] += remainder
	} else if remainder < 0 {
		// Defensive guard against inconsistent test inputs summing > 100%: trim from
		// default first, then lowest-priority queues so total never exceeds C_m.
		excess := -remainder
		if defaultIdx >= 0 && base[defaultIdx] > 0 {
			take := excess
			if take > base[defaultIdx] {
				take = base[defaultIdx]
			}
			base[defaultIdx] -= take
			excess -= take
		}
		if excess > 0 {
			idxs := make([]int, len(active))
			for i := range idxs {
				idxs[i] = i
			}
			sort.Slice(idxs, func(i, j int) bool {
				ai, aj := active[idxs[i]], active[idxs[j]]
				if ai.Priority != aj.Priority {
					return ai.Priority > aj.Priority
				}
				return ai.QueueID > aj.QueueID
			})
			for _, idx := range idxs {
				if excess <= 0 {
					break
				}
				take := excess
				if take > base[idx] {
					take = base[idx]
				}
				base[idx] -= take
				excess -= take
			}
		}
	}

	// When hard-reserved queues consume 100% of C_m (e.g. C_m=1 integer rounding)
	// while non-hard-reserved queues exist, soften hard_reserve for this model so
	// idle slots can be borrowed and high-priority queues still reclaim via Tier 1.
	sumHardReserveMin := 0
	hasNonHardReserve := false
	for idx, s := range active {
		if s.HardReserve {
			sumHardReserveMin += base[idx]
		} else {
			hasNonHardReserve = true
		}
	}
	softenHardReserve := hasNonHardReserve && sumHardReserveMin >= cm

	for idx, s := range active {
		minS := base[idx]
		rawMax := (cm * s.MaxPct) / 100
		if s.MaxPct > 0 && rawMax < 1 {
			rawMax = 1
		}
		if rawMax < minS {
			rawMax = minS
		}
		if rawMax > cm {
			rawMax = cm
		}
		wd := ComputeWaitDepth(rawMax, s.WaitDepthMode, s.WaitDepthValue)
		if s.OverflowMode == OverflowFailFast {
			wd = 0
		}
		out[s.QueueID] = AllocatedSlot{
			QueueID:      s.QueueID,
			Priority:     s.Priority,
			MinSlots:     minS,
			MaxSlots:     rawMax,
			WaitDepth:    wd,
			MaxWaitMs:    int64(s.MaxWaitSeconds) * 1000,
			OverflowMode: s.OverflowMode,
			HardReserve:  s.HardReserve && !softenHardReserve,
			PerKeyMax:    s.PerKeyMax,
			State:        StateActive,
		}
	}
	return out
}

// AgeDelayMs returns the lockless virtual-deadline offset added to normal
// requests in Tier 3: 0 for VIP, min(10s, 0.5 * maxWait) for regular traffic.
func AgeDelayMs(maxWaitSeconds int, isVIP bool) int64 {
	if isVIP {
		return 0
	}
	half := (int64(maxWaitSeconds) * 1000) / 2
	if half < 0 {
		half = 0
	}
	if half > MaxAgeDelayMs {
		return MaxAgeDelayMs
	}
	return half
}

// VirtualDeadlineMs computes the static ZSET score for Tier 3 queue ordering.
func VirtualDeadlineMs(nowMs int64, maxWaitSeconds int, isVIP bool) int64 {
	return nowMs + AgeDelayMs(maxWaitSeconds, isVIP)
}

// ComputeWaitDepth computes the integer max waiting queue length for a queue.
// When mode is empty, defaults to ("pct", 50). For pct > 0 and maxSlots > 0,
// rounds up via ceil(maxSlots * pct / 100) so small models never truncate to 0.
func ComputeWaitDepth(maxSlots int, mode string, value int) int {
	m, v := NormalizeWaitDepth(mode, value)
	if m == WaitDepthModeFixed {
		return v
	}
	if v <= 0 || maxSlots <= 0 {
		return 0
	}
	return (maxSlots*v + 99) / 100
}

func itoa(v int) string {
	return i64toa(int64(v))
}

func i64toa(v int64) string {
	if v == 0 {
		return "0"
	}
	neg := v < 0
	if neg {
		v = -v
	}
	var buf [24]byte
	i := len(buf)
	for v > 0 {
		i--
		buf[i] = byte('0' + v%10)
		v /= 10
	}
	if neg {
		i--
		buf[i] = '-'
	}
	return string(buf[i:])
}
