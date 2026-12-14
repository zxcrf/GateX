package routing

import (
	"math"
	"sort"
	"sync"
	"time"
)

const (
	weightCreditCapMargin  = 2
	weightCreditMaxEntries = 4096
	weightCreditIdleTTL    = time.Hour
)

// WeightCreditKey scopes smooth weighted round-robin state per (group, model, tier).
type WeightCreditKey struct {
	GroupID   int64
	ModelCode string
	Tier      int
}

type weightCreditState struct {
	credits    map[int64]float64
	weights    map[int64]int
	generation uint64
	lastUsed   time.Time
}

// WeightMember describes one candidate inside a priority tier for weight scheduling.
type WeightMember struct {
	AccountID int64
	Weight    int
	ErrorRate float64
	InUse     int
}

// WeightReservation captures one tier's pre-charge so callers can settle or
// roll back once slot acquisition resolves.
type WeightReservation struct {
	key           WeightCreditKey
	generation    uint64
	members       []WeightMember
	total         float64
	chargedID     int64
	Order         []int64
	RetainedID    int64
	EscapedID     int64
	shares        map[int64]float64
	CreditsBefore map[int64]float64
	CreditsAfter  map[int64]float64
	Weights       map[int64]int
}

// WeightCreditTracker maintains in-process smooth weighted round-robin state.
type WeightCreditTracker struct {
	mu     sync.Mutex
	states map[WeightCreditKey]*weightCreditState
}

// NewWeightCreditTracker returns a new empty tracker.
func NewWeightCreditTracker() *WeightCreditTracker {
	return &WeightCreditTracker{
		states: make(map[WeightCreditKey]*weightCreditState),
	}
}

func (t *WeightCreditTracker) stateLocked(key WeightCreditKey, members []WeightMember, now time.Time) *weightCreditState {
	if t.states == nil {
		t.states = make(map[WeightCreditKey]*weightCreditState)
	}
	state := t.states[key]
	if state == nil {
		t.evictLocked(now)
		state = &weightCreditState{
			credits: make(map[int64]float64, len(members)),
			weights: make(map[int64]int, len(members)),
		}
		t.states[key] = state
	}
	for _, m := range members {
		if known, ok := state.weights[m.AccountID]; ok && known != m.Weight {
			// Weight configuration changed: reset accumulated credits immediately.
			state.credits = make(map[int64]float64, len(members))
			state.weights = make(map[int64]int, len(members))
			state.generation++
			break
		}
	}
	for _, m := range members {
		state.weights[m.AccountID] = m.Weight
	}
	state.lastUsed = now
	return state
}

func (t *WeightCreditTracker) evictLocked(now time.Time) {
	if len(t.states) < weightCreditMaxEntries {
		return
	}
	var oldestKey WeightCreditKey
	var oldest time.Time
	for k, s := range t.states {
		if now.Sub(s.lastUsed) > weightCreditIdleTTL {
			delete(t.states, k)
			continue
		}
		if oldest.IsZero() || s.lastUsed.Before(oldest) {
			oldest, oldestKey = s.lastUsed, k
		}
	}
	if len(t.states) >= weightCreditMaxEntries {
		delete(t.states, oldestKey)
	}
}

// Reserve advances credits for members in key, prefers boundID if within
// toleranceRequests, and returns the ordered candidate IDs.
func (t *WeightCreditTracker) Reserve(key WeightCreditKey, members []WeightMember, boundID int64, toleranceRequests int, now time.Time) *WeightReservation {
	return t.ReserveTracked(key, members, boundID, toleranceRequests, now, false)
}

// ReserveTracked behaves like Reserve and optionally captures pre/post SWRR credit snapshots for call tracing.
func (t *WeightCreditTracker) ReserveTracked(key WeightCreditKey, members []WeightMember, boundID int64, toleranceRequests int, now time.Time, captureTrace bool) *WeightReservation {
	if t == nil || len(members) == 0 {
		return nil
	}
	if toleranceRequests <= 0 {
		toleranceRequests = DefaultAffinityTolerance
	}
	normalized := make([]WeightMember, len(members))
	total := 0.0
	for i, m := range members {
		w := m.Weight
		if w <= 0 {
			w = 1
		}
		m.Weight = w
		normalized[i] = m
		total += float64(w)
	}

	t.mu.Lock()
	defer t.mu.Unlock()
	state := t.stateLocked(key, normalized, now)
	limit := float64(toleranceRequests+weightCreditCapMargin) * total
	for _, m := range normalized {
		state.credits[m.AccountID] = clampWeightCredit(state.credits[m.AccountID]+float64(m.Weight), limit)
	}

	ordered := append([]WeightMember(nil), normalized...)
	sort.SliceStable(ordered, func(i, j int) bool {
		a, b := ordered[i], ordered[j]
		ca, cb := state.credits[a.AccountID], state.credits[b.AccountID]
		if math.Abs(ca-cb) > 1e-9 {
			return ca > cb
		}
		if a.ErrorRate != b.ErrorRate {
			return a.ErrorRate < b.ErrorRate
		}
		if a.InUse != b.InUse {
			return a.InUse < b.InUse
		}
		return a.AccountID < b.AccountID
	})

	res := &WeightReservation{
		key:        key,
		generation: state.generation,
		members:    normalized,
		total:      total,
		shares:     make(map[int64]float64, len(normalized)),
	}
	if captureTrace {
		res.CreditsBefore = make(map[int64]float64, len(normalized))
		res.CreditsAfter = make(map[int64]float64, len(normalized))
		res.Weights = make(map[int64]int, len(normalized))
		for _, m := range normalized {
			res.CreditsBefore[m.AccountID] = state.credits[m.AccountID]
			res.Weights[m.AccountID] = m.Weight
		}
	}
	for _, m := range normalized {
		res.shares[m.AccountID] = float64(m.Weight) / total
		if m.AccountID != boundID {
			continue
		}
		if state.credits[boundID] >= -float64(toleranceRequests)*total {
			res.RetainedID = boundID
		} else {
			res.EscapedID = boundID
		}
	}

	first := ordered[0].AccountID
	if res.RetainedID != 0 {
		first = res.RetainedID
	}
	res.Order = make([]int64, 0, len(ordered))
	res.Order = append(res.Order, first)
	for _, m := range ordered {
		if m.AccountID != first {
			res.Order = append(res.Order, m.AccountID)
		}
	}
	res.chargedID = first
	state.credits[first] = clampWeightCredit(state.credits[first]-total, limit)
	if captureTrace {
		for _, m := range normalized {
			res.CreditsAfter[m.AccountID] = state.credits[m.AccountID]
		}
	}
	return res
}

// Settle reconciles a prior reservation against the account that actually
// acquired a slot (selectedID == 0 rolls back the entire reservation).
func (t *WeightCreditTracker) Settle(res *WeightReservation, selectedID int64) {
	if t == nil || res == nil {
		return
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	state := t.states[res.key]
	if state == nil || state.generation != res.generation {
		return
	}
	if _, inTier := res.shares[selectedID]; inTier {
		if selectedID != res.chargedID {
			state.credits[res.chargedID] += res.total
			state.credits[selectedID] -= res.total
		}
		return
	}
	state.credits[res.chargedID] += res.total
	for _, m := range res.members {
		state.credits[m.AccountID] -= float64(m.Weight)
	}
}

func clampWeightCredit(v, limit float64) float64 {
	if v > limit {
		return limit
	}
	if v < -limit {
		return -limit
	}
	return v
}

// WeightSelection tracks reservations across priority tiers for a single request.
type WeightSelection struct {
	tracker      *WeightCreditTracker
	reservations []*WeightReservation
}

// Commit settles all tier reservations against the selected account ID (0 = none).
func (w *WeightSelection) Commit(selectedID int64) {
	if w == nil || w.tracker == nil {
		return
	}
	for _, r := range w.reservations {
		w.tracker.Settle(r, selectedID)
	}
	w.reservations = nil
}

// Cancel rolls back all tier reservations without charging any account.
func (w *WeightSelection) Cancel() {
	w.Commit(0)
}
