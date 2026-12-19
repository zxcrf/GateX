package qos

import (
	"fmt"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

const waitSampleRingSize = 256

const numWaitBuckets = 9

// waitBucketBoundsMs defines upper bounds (inclusive) for histogram buckets 0..7;
// bucket 8 counts waits strictly greater than 60000ms.
var waitBucketBoundsMs = [numWaitBuckets - 1]int64{
	100, 500, 1000, 3000, 5000, 10000, 30000, 60000,
}

var shanghaiTZ = time.FixedZone("Asia/Shanghai", 8*3600)

func statsDay(t time.Time) (keyDate string, isoDate string) {
	in := t.In(shanghaiTZ)
	return in.Format("20060102"), in.Format("2006-01-02")
}

func waitBucketIndex(waitMs int64) int {
	if waitMs < 0 {
		waitMs = 0
	}
	for i, b := range waitBucketBoundsMs {
		if waitMs <= b {
			return i
		}
	}
	return numWaitBuckets - 1
}

// histogramPercentiles computes linear-interpolated P50/P95 estimates from the
// 9 fixed wait-latency buckets so cluster nodes can sum bucket counts accurately.
func histogramPercentiles(buckets [numWaitBuckets]int64) (p50, p95 int64) {
	var total int64
	for _, c := range buckets {
		if c > 0 {
			total += c
		}
	}
	if total <= 0 {
		return 0, 0
	}
	estimate := func(q float64) int64 {
		target := q * float64(total)
		var cum int64
		for i, c := range buckets {
			if c <= 0 {
				continue
			}
			prevCum := cum
			cum += c
			if float64(cum) >= target {
				var lo, hi int64
				if i == 0 {
					lo, hi = 0, waitBucketBoundsMs[0]
				} else if i < numWaitBuckets-1 {
					lo, hi = waitBucketBoundsMs[i-1], waitBucketBoundsMs[i]
				} else {
					lo, hi = waitBucketBoundsMs[numWaitBuckets-2], 90000
				}
				frac := (target - float64(prevCum)) / float64(c)
				if frac < 0 {
					frac = 0
				} else if frac > 1 {
					frac = 1
				}
				return lo + int64(float64(hi-lo)*frac)
			}
		}
		return waitBucketBoundsMs[numWaitBuckets-2]
	}
	p50 = estimate(0.50)
	p95 = estimate(0.95)
	if p95 < p50 {
		p95 = p50
	}
	return p50, p95
}

type metricsKey struct {
	model   string
	queueID int64
}

type queuePendingDelta struct {
	admitted           int64
	enqueued           int64
	timeout            int64
	timeoutRejected    int64
	overflow           int64
	queueFull          int64
	busyRejected       int64
	noCapacityRejected int64
	rejected           int64
	shadowTotal        int64
	shadowWouldBlock   int64
	buckets            [numWaitBuckets]int64
}

func (d queuePendingDelta) isZero() bool {
	if d.admitted != 0 || d.enqueued != 0 || d.timeout != 0 || d.timeoutRejected != 0 ||
		d.overflow != 0 || d.queueFull != 0 || d.busyRejected != 0 || d.noCapacityRejected != 0 ||
		d.rejected != 0 || d.shadowTotal != 0 || d.shadowWouldBlock != 0 {
		return false
	}
	for _, b := range d.buckets {
		if b != 0 {
			return false
		}
	}
	return true
}

type modelPendingDelta struct {
	cmChanges int64
	queues    map[int64]queuePendingDelta
}

func (m modelPendingDelta) isZero() bool {
	if m.cmChanges != 0 {
		return false
	}
	for _, q := range m.queues {
		if !q.isZero() {
			return false
		}
	}
	return true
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

	// Unflushed deltas awaiting the next async Redis stats pipeline flush.
	pAdmitted           atomic.Int64
	pEnqueued           atomic.Int64
	pTimeout            atomic.Int64
	pTimeoutRejected    atomic.Int64
	pOverflow           atomic.Int64
	pQueueFull          atomic.Int64
	pBusyRejected       atomic.Int64
	pNoCapacityRejected atomic.Int64
	pRejected           atomic.Int64
	pShadowTotal        atomic.Int64
	pShadowWouldBlock   atomic.Int64
	pBuckets            [numWaitBuckets]atomic.Int64

	mu      sync.Mutex
	samples [waitSampleRingSize]int64
	count   int
	cursor  int
}

func (q *queueCounter) incAdmitted() {
	q.admitted.Add(1)
	q.pAdmitted.Add(1)
}
func (q *queueCounter) incEnqueued() {
	q.enqueued.Add(1)
	q.pEnqueued.Add(1)
}
func (q *queueCounter) incTimeout() {
	q.timeout.Add(1)
	q.pTimeout.Add(1)
}
func (q *queueCounter) incTimeoutRejected() {
	q.timeoutRejected.Add(1)
	q.pTimeoutRejected.Add(1)
}
func (q *queueCounter) incOverflow() {
	q.overflow.Add(1)
	q.pOverflow.Add(1)
}
func (q *queueCounter) incQueueFull() {
	q.queueFull.Add(1)
	q.pQueueFull.Add(1)
}
func (q *queueCounter) incBusyRejected() {
	q.busyRejected.Add(1)
	q.pBusyRejected.Add(1)
}
func (q *queueCounter) incNoCapacityRejected() {
	q.noCapacityRejected.Add(1)
	q.pNoCapacityRejected.Add(1)
}
func (q *queueCounter) incRejected() {
	q.rejected.Add(1)
	q.pRejected.Add(1)
}
func (q *queueCounter) incShadowTotal() {
	q.shadowTotal.Add(1)
	q.pShadowTotal.Add(1)
}
func (q *queueCounter) incShadowWouldBlock() {
	q.shadowWouldBlock.Add(1)
	q.pShadowWouldBlock.Add(1)
}

func (q *queueCounter) observeWait(waitMs int64) {
	if waitMs < 0 {
		waitMs = 0
	}
	q.pBuckets[waitBucketIndex(waitMs)].Add(1)
	q.mu.Lock()
	q.samples[q.cursor] = waitMs
	q.cursor = (q.cursor + 1) % waitSampleRingSize
	if q.count < waitSampleRingSize {
		q.count++
	}
	q.mu.Unlock()
}

func (q *queueCounter) swapPending() queuePendingDelta {
	d := queuePendingDelta{
		admitted:           q.pAdmitted.Swap(0),
		enqueued:           q.pEnqueued.Swap(0),
		timeout:            q.pTimeout.Swap(0),
		timeoutRejected:    q.pTimeoutRejected.Swap(0),
		overflow:           q.pOverflow.Swap(0),
		queueFull:          q.pQueueFull.Swap(0),
		busyRejected:       q.pBusyRejected.Swap(0),
		noCapacityRejected: q.pNoCapacityRejected.Swap(0),
		rejected:           q.pRejected.Swap(0),
		shadowTotal:        q.pShadowTotal.Swap(0),
		shadowWouldBlock:   q.pShadowWouldBlock.Swap(0),
	}
	for i := range d.buckets {
		d.buckets[i] = q.pBuckets[i].Swap(0)
	}
	return d
}

func (q *queueCounter) peekPending() queuePendingDelta {
	d := queuePendingDelta{
		admitted:           q.pAdmitted.Load(),
		enqueued:           q.pEnqueued.Load(),
		timeout:            q.pTimeout.Load(),
		timeoutRejected:    q.pTimeoutRejected.Load(),
		overflow:           q.pOverflow.Load(),
		queueFull:          q.pQueueFull.Load(),
		busyRejected:       q.pBusyRejected.Load(),
		noCapacityRejected: q.pNoCapacityRejected.Load(),
		rejected:           q.pRejected.Load(),
		shadowTotal:        q.pShadowTotal.Load(),
		shadowWouldBlock:   q.pShadowWouldBlock.Load(),
	}
	for i := range d.buckets {
		d.buckets[i] = q.pBuckets[i].Load()
	}
	return d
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
	mu           sync.RWMutex
	queues       map[metricsKey]*queueCounter
	cmChangeByM  map[string]*atomic.Int64
	pCMChangeByM map[string]*atomic.Int64
}

func newMetricsRegistry() *metricsRegistry {
	return &metricsRegistry{
		queues:       make(map[metricsKey]*queueCounter),
		cmChangeByM:  make(map[string]*atomic.Int64),
		pCMChangeByM: make(map[string]*atomic.Int64),
	}
}

func (r *metricsRegistry) counter(model string, queueID int64) *queueCounter {
	m := canonicalModelKeyPart(model)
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

func (r *metricsRegistry) cmCounterPair(model string) (total, pending *atomic.Int64) {
	m := canonicalModelKeyPart(model)
	r.mu.RLock()
	total = r.cmChangeByM[m]
	pending = r.pCMChangeByM[m]
	r.mu.RUnlock()
	if total != nil && pending != nil {
		return total, pending
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if total = r.cmChangeByM[m]; total == nil {
		total = &atomic.Int64{}
		r.cmChangeByM[m] = total
	}
	if pending = r.pCMChangeByM[m]; pending == nil {
		pending = &atomic.Int64{}
		r.pCMChangeByM[m] = pending
	}
	return total, pending
}

func (r *metricsRegistry) recordCMChange(model string) {
	total, pending := r.cmCounterPair(model)
	total.Add(1)
	pending.Add(1)
}

func (r *metricsRegistry) cmChanges(model string) int64 {
	m := canonicalModelKeyPart(model)
	r.mu.RLock()
	c := r.cmChangeByM[m]
	r.mu.RUnlock()
	if c == nil {
		return 0
	}
	return c.Load()
}

func (r *metricsRegistry) peekPendingCMChanges(model string) int64 {
	m := canonicalModelKeyPart(model)
	r.mu.RLock()
	c := r.pCMChangeByM[m]
	r.mu.RUnlock()
	if c == nil {
		return 0
	}
	return c.Load()
}

func (r *metricsRegistry) peekPending(model string, queueID int64) queuePendingDelta {
	m := canonicalModelKeyPart(model)
	k := metricsKey{model: m, queueID: queueID}
	r.mu.RLock()
	c := r.queues[k]
	r.mu.RUnlock()
	if c == nil {
		return queuePendingDelta{}
	}
	return c.peekPending()
}

// swapPending drains pending deltas strictly for published models and enabled queues,
// pruning stale/unpublished entries to enforce the bounded-cardinality safety rule.
func (r *metricsRegistry) swapPending(publishedModels map[string]struct{}, enabledQueues map[int64]struct{}) map[string]modelPendingDelta {
	r.mu.Lock()
	var out map[string]modelPendingDelta
	for k, c := range r.queues {
		_, mOK := publishedModels[k.model]
		_, qOK := enabledQueues[k.queueID]
		if !mOK || !qOK {
			delete(r.queues, k)
			continue
		}
		d := c.swapPending()
		if d.isZero() {
			continue
		}
		if out == nil {
			out = make(map[string]modelPendingDelta)
		}
		mp := out[k.model]
		if mp.queues == nil {
			mp.queues = make(map[int64]queuePendingDelta)
		}
		mp.queues[k.queueID] = d
		out[k.model] = mp
	}
	for m, pc := range r.pCMChangeByM {
		if _, mOK := publishedModels[m]; !mOK {
			delete(r.pCMChangeByM, m)
			delete(r.cmChangeByM, m)
			continue
		}
		delta := pc.Swap(0)
		if delta == 0 {
			continue
		}
		if out == nil {
			out = make(map[string]modelPendingDelta)
		}
		mp := out[m]
		mp.cmChanges += delta
		out[m] = mp
	}
	r.mu.Unlock()
	return out
}

type queueCounterSnap struct {
	admitted, enqueued, timeout, timeoutRejected, overflow, queueFull, busyRejected, noCapacityRejected, rejected int64
	shadowTotal, shadowWouldBlock                                                                                 int64
	shadowRate                                                                                                    float64
	p50Ms, p95Ms                                                                                                  int64
}

func (r *metricsRegistry) readQueue(model string, queueID int64) queueCounterSnap {
	m := canonicalModelKeyPart(model)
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

func statsField(qid int64, name string) string {
	return fmt.Sprintf("q:%d:%s", qid, name)
}

func statsBucketField(qid int64, idx int) string {
	return fmt.Sprintf("q:%d:wb:%d", qid, idx)
}

func (r *metricsRegistry) readClusterQueue(model string, queueID int64, fields map[string]int64) queueCounterSnap {
	p := r.peekPending(model, queueID)
	get := func(name string) int64 {
		if fields == nil {
			return 0
		}
		return fields[statsField(queueID, name)]
	}
	admitted := get("admitted") + p.admitted
	enqueued := get("enqueued") + p.enqueued
	timeout := get("timeout") + p.timeout
	timeoutRejected := get("timeout_rejected") + p.timeoutRejected
	overflow := get("overflow") + p.overflow
	queueFull := get("queue_full") + p.queueFull
	busyRejected := get("busy_rejected") + p.busyRejected
	noCapRejected := get("no_capacity_rejected") + p.noCapacityRejected
	rejected := get("rejected") + p.rejected
	shadowTotal := get("shadow_total") + p.shadowTotal
	shadowWouldBlock := get("shadow_would_block") + p.shadowWouldBlock
	var buckets [numWaitBuckets]int64
	for i := range buckets {
		var rv int64
		if fields != nil {
			rv = fields[statsBucketField(queueID, i)]
		}
		buckets[i] = rv + p.buckets[i]
	}
	var rate float64
	if shadowTotal > 0 {
		rate = float64(shadowWouldBlock) / float64(shadowTotal)
	}
	p50, p95 := histogramPercentiles(buckets)
	return queueCounterSnap{
		admitted:           admitted,
		enqueued:           enqueued,
		timeout:            timeout,
		timeoutRejected:    timeoutRejected,
		overflow:           overflow,
		queueFull:          queueFull,
		busyRejected:       busyRejected,
		noCapacityRejected: noCapRejected,
		rejected:           rejected,
		shadowTotal:        shadowTotal,
		shadowWouldBlock:   shadowWouldBlock,
		shadowRate:         rate,
		p50Ms:              p50,
		p95Ms:              p95,
	}
}

func parseRedisHashInt64(raw map[string]string) map[string]int64 {
	if len(raw) == 0 {
		return nil
	}
	out := make(map[string]int64, len(raw))
	for k, v := range raw {
		if n, err := strconv.ParseInt(strings.TrimSpace(v), 10, 64); err == nil {
			out[k] = n
		}
	}
	return out
}
