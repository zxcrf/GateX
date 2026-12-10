package qos

import (
	"sort"
	"strings"
	"sync"
	"sync/atomic"
)

const waitSampleRingSize = 256

type metricsKey struct {
	model   string
	queueID int64
}

type queueCounter struct {
	admitted           atomic.Int64
	enqueued           atomic.Int64
	timeout            atomic.Int64
	timeoutRejected    atomic.Int64
	overflow           atomic.Int64
	queueFull          atomic.Int64
	busyRejected       atomic.Int64
	noCapacityRejected atomic.Int64
	rejected           atomic.Int64
	shadowTotal        atomic.Int64
	shadowWouldBlock   atomic.Int64

	mu      sync.Mutex
	samples [waitSampleRingSize]int64
	count   int
	cursor  int
}

func (q *queueCounter) observeWait(waitMs int64) {
	if waitMs < 0 {
		waitMs = 0
	}
	q.mu.Lock()
	q.samples[q.cursor] = waitMs
	q.cursor = (q.cursor + 1) % waitSampleRingSize
	if q.count < waitSampleRingSize {
		q.count++
	}
	q.mu.Unlock()
}

func (q *queueCounter) percentiles() (p50, p95 int64) {
	q.mu.Lock()
	n := q.count
	if n == 0 {
		q.mu.Unlock()
		return 0, 0
	}
	cp := make([]int64, n)
	copy(cp, q.samples[:n])
	q.mu.Unlock()
	sort.Slice(cp, func(i, j int) bool { return cp[i] < cp[j] })
	p50 = cp[(n-1)*50/100]
	p95 = cp[(n-1)*95/100]
	return p50, p95
}

type metricsRegistry struct {
	mu          sync.RWMutex
	queues      map[metricsKey]*queueCounter
	cmChangeByM map[string]*atomic.Int64
}

func newMetricsRegistry() *metricsRegistry {
	return &metricsRegistry{
		queues:      make(map[metricsKey]*queueCounter),
		cmChangeByM: make(map[string]*atomic.Int64),
	}
}

func (r *metricsRegistry) counter(model string, queueID int64) *queueCounter {
	m := strings.ToLower(strings.TrimSpace(model))
	k := metricsKey{model: m, queueID: queueID}
	r.mu.RLock()
	c := r.queues[k]
	r.mu.RUnlock()
	if c != nil {
		return c
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if c = r.queues[k]; c == nil {
		c = &queueCounter{}
		r.queues[k] = c
	}
	return c
}

func (r *metricsRegistry) cmCounter(model string) *atomic.Int64 {
	m := strings.ToLower(strings.TrimSpace(model))
	r.mu.RLock()
	c := r.cmChangeByM[m]
	r.mu.RUnlock()
	if c != nil {
		return c
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if c = r.cmChangeByM[m]; c == nil {
		c = &atomic.Int64{}
		r.cmChangeByM[m] = c
	}
	return c
}

func (r *metricsRegistry) recordCMChange(model string) {
	r.cmCounter(model).Add(1)
}

func (r *metricsRegistry) cmChanges(model string) int64 {
	m := strings.ToLower(strings.TrimSpace(model))
	r.mu.RLock()
	c := r.cmChangeByM[m]
	r.mu.RUnlock()
	if c == nil {
		return 0
	}
	return c.Load()
}

type queueCounterSnap struct {
	admitted, enqueued, timeout, timeoutRejected, overflow, queueFull, busyRejected, noCapacityRejected, rejected int64
	shadowTotal, shadowWouldBlock                                                                                 int64
	shadowRate                                                                                                    float64
	p50Ms, p95Ms                                                                                                  int64
}

func (r *metricsRegistry) readQueue(model string, queueID int64) queueCounterSnap {
	m := strings.ToLower(strings.TrimSpace(model))
	k := metricsKey{model: m, queueID: queueID}
	r.mu.RLock()
	c := r.queues[k]
	r.mu.RUnlock()
	if c == nil {
		return queueCounterSnap{}
	}
	st := c.shadowTotal.Load()
	sb := c.shadowWouldBlock.Load()
	var rate float64
	if st > 0 {
		rate = float64(sb) / float64(st)
	}
	p50, p95 := c.percentiles()
	return queueCounterSnap{
		admitted:           c.admitted.Load(),
		enqueued:           c.enqueued.Load(),
		timeout:            c.timeout.Load(),
		timeoutRejected:    c.timeoutRejected.Load(),
		overflow:           c.overflow.Load(),
		queueFull:          c.queueFull.Load(),
		busyRejected:       c.busyRejected.Load(),
		noCapacityRejected: c.noCapacityRejected.Load(),
		rejected:           c.rejected.Load(),
		shadowTotal:        st,
		shadowWouldBlock:   sb,
		shadowRate:         rate,
		p50Ms:              p50,
		p95Ms:              p95,
	}
}
