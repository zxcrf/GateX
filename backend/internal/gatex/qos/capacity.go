package qos

import (
	"strings"
	"sync"
	"time"
)

type capTarget struct {
	cm          int
	passthrough bool
}

type modelCapacityState struct {
	initialized bool
	current     capTarget
	hasPending  bool
	pending     capTarget
	pendingAt   time.Time
}

// CapacityResult reports the debounced capacity decision for a published model.
type CapacityResult struct {
	RawCM           int
	RawPassthrough  bool
	EffectiveCM     int
	Passthrough     bool
	DebouncePending bool
	Changed         bool
}

// CapacityTracker stabilizes northbound model concurrency C_m: decreases
// (including dropping from passthrough to finite C_m) apply immediately for
// safety, while increases wait for a continuous debounce period (default 30s).
type CapacityTracker struct {
	mu       sync.Mutex
	now      func() time.Time
	debounce time.Duration
	states   map[string]*modelCapacityState
}

func NewCapacityTracker(debounce time.Duration, now func() time.Time) *CapacityTracker {
	if debounce <= 0 {
		debounce = DefaultCapacityUpDebounce
	}
	if now == nil {
		now = time.Now
	}
	return &CapacityTracker{
		now:      now,
		debounce: debounce,
		states:   make(map[string]*modelCapacityState),
	}
}

func capacityIncreased(rawCM int, rawPT bool, cur capTarget) bool {
	if rawPT && !cur.passthrough {
		return true
	}
	if !rawPT && cur.passthrough {
		return false
	}
	if rawPT && cur.passthrough {
		return false
	}
	return rawCM > cur.cm
}

func capacityDecreased(rawCM int, rawPT bool, cur capTarget) bool {
	if !rawPT && cur.passthrough {
		return true
	}
	if rawPT && !cur.passthrough {
		return false
	}
	if rawPT && cur.passthrough {
		return false
	}
	return rawCM < cur.cm
}

func capMin(a, b capTarget) capTarget {
	if a.passthrough {
		return b
	}
	if b.passthrough {
		return a
	}
	if b.cm < a.cm {
		return b
	}
	return a
}

// Evaluate applies debounce rules for one model and returns the effective C_m.
func (t *CapacityTracker) Evaluate(modelCode string, rawCM int, rawPassthrough bool) CapacityResult {
	code := strings.ToLower(strings.TrimSpace(modelCode))
	if rawCM < 0 {
		rawCM = 0
	}
	if rawPassthrough {
		rawCM = 0
	}
	now := t.now()
	target := capTarget{cm: rawCM, passthrough: rawPassthrough}

	t.mu.Lock()
	defer t.mu.Unlock()

	st := t.states[code]
	if st == nil {
		st = &modelCapacityState{
			initialized: true,
			current:     target,
		}
		t.states[code] = st
		return CapacityResult{
			RawCM:          rawCM,
			RawPassthrough: rawPassthrough,
			EffectiveCM:    target.cm,
			Passthrough:    target.passthrough,
			Changed:        true,
		}
	}

	if target == st.current {
		st.hasPending = false
		return CapacityResult{
			RawCM:          rawCM,
			RawPassthrough: rawPassthrough,
			EffectiveCM:    st.current.cm,
			Passthrough:    st.current.passthrough,
		}
	}

	if capacityDecreased(rawCM, rawPassthrough, st.current) {
		st.current = target
		st.hasPending = false
		return CapacityResult{
			RawCM:          rawCM,
			RawPassthrough: rawPassthrough,
			EffectiveCM:    st.current.cm,
			Passthrough:    st.current.passthrough,
			Changed:        true,
		}
	}

	if capacityIncreased(rawCM, rawPassthrough, st.current) {
		// Recovering out of total zero capacity bypasses the 30s lockout so healthy
		// restored traffic resumes immediately rather than rejecting everything as 503.
		if !st.current.passthrough && st.current.cm == 0 {
			st.current = target
			st.hasPending = false
			return CapacityResult{
				RawCM:          rawCM,
				RawPassthrough: rawPassthrough,
				EffectiveCM:    st.current.cm,
				Passthrough:    st.current.passthrough,
				Changed:        true,
			}
		}
		if !st.hasPending {
			st.hasPending = true
			st.pending = target
			st.pendingAt = now
		} else {
			// Keep the sustained floor without resetting pendingAt so staged node
			// recoveries never push the original timer backward.
			st.pending = capMin(st.pending, target)
		}
		if now.Sub(st.pendingAt) >= t.debounce {
			st.current = st.pending
			if capacityIncreased(rawCM, rawPassthrough, st.current) {
				st.hasPending = true
				st.pending = target
				st.pendingAt = now
				return CapacityResult{
					RawCM:           rawCM,
					RawPassthrough:  rawPassthrough,
					EffectiveCM:     st.current.cm,
					Passthrough:     st.current.passthrough,
					DebouncePending: true,
					Changed:         true,
				}
			}
			st.hasPending = false
			return CapacityResult{
				RawCM:          rawCM,
				RawPassthrough: rawPassthrough,
				EffectiveCM:    st.current.cm,
				Passthrough:    st.current.passthrough,
				Changed:        true,
			}
		}
		return CapacityResult{
			RawCM:           rawCM,
			RawPassthrough:  rawPassthrough,
			EffectiveCM:     st.current.cm,
			Passthrough:     st.current.passthrough,
			DebouncePending: true,
		}
	}

	return CapacityResult{
		RawCM:          rawCM,
		RawPassthrough: rawPassthrough,
		EffectiveCM:    st.current.cm,
		Passthrough:    st.current.passthrough,
	}
}

// Peek returns the last committed capacity without mutating state.
func (t *CapacityTracker) Peek(modelCode string) (effectiveCM int, passthrough bool, debouncePending bool, ok bool) {
	code := strings.ToLower(strings.TrimSpace(modelCode))
	t.mu.Lock()
	defer t.mu.Unlock()
	st := t.states[code]
	if st == nil || !st.initialized {
		return 0, false, false, false
	}
	return st.current.cm, st.current.passthrough, st.hasPending, true
}

// SyncFromCluster mirrors the Redis-coordinated effective capacity into the
// local fallback tracker so Redis outages degrade from a warm state.
func (t *CapacityTracker) SyncFromCluster(modelCode string, effectiveCM int, passthrough bool, debouncePending bool) {
	code := strings.ToLower(strings.TrimSpace(modelCode))
	if effectiveCM < 0 {
		effectiveCM = 0
	}
	if passthrough {
		effectiveCM = 0
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	st := t.states[code]
	if st == nil {
		st = &modelCapacityState{}
		t.states[code] = st
	}
	st.initialized = true
	st.current = capTarget{cm: effectiveCM, passthrough: passthrough}
	st.hasPending = debouncePending
}

// Prune removes tracking entries for models no longer present in the catalog.
func (t *CapacityTracker) Prune(activeCodes map[string]struct{}) {
	t.mu.Lock()
	defer t.mu.Unlock()
	for code := range t.states {
		if _, ok := activeCodes[code]; !ok {
			delete(t.states, code)
		}
	}
}
