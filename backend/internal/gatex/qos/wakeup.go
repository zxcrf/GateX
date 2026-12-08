package qos

import (
	"context"
	"log/slog"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/redis/go-redis/v9"
)

type waitEntry struct {
	id          uint64
	queueID     int64
	vDeadlineMs int64
	ch          chan struct{}
}

type keyWaitEntry struct {
	id uint64
	ch chan struct{}
}

// wakeupHub maintains a single process-wide Redis Pub/Sub connection for
// qos:wakeup:*, qos:keywake:*, and qos:config:reload and dispatches wakeups per queue
// to the earliest-deadline local waiters (or FIFO per-key waiters).
type wakeupHub struct {
	rdb        *redis.Client
	instanceID string
	log        *slog.Logger
	onReload   func(context.Context)

	mu           sync.Mutex
	nextSeq      atomic.Uint64
	waiters      map[string][]*waitEntry
	keyWaiters   map[int64][]*keyWaitEntry
	lastChainPub map[string]int64

	cancel context.CancelFunc
	done   chan struct{}
}

func newWakeupHub(rdb *redis.Client, instanceID string, log *slog.Logger, onReload func(context.Context)) *wakeupHub {
	if log == nil {
		log = slog.Default()
	}
	return &wakeupHub{
		rdb:          rdb,
		instanceID:   instanceID,
		log:          log,
		onReload:     onReload,
		waiters:      make(map[string][]*waitEntry),
		keyWaiters:   make(map[int64][]*keyWaitEntry),
		lastChainPub: make(map[string]int64),
	}
}

func (h *wakeupHub) Start() {
	if h == nil || h.rdb == nil {
		return
	}
	ctx, cancel := context.WithCancel(context.Background())
	h.cancel = cancel
	h.done = make(chan struct{})
	go h.loop(ctx)
}

func (h *wakeupHub) Stop(ctx context.Context) {
	if h == nil || h.cancel == nil {
		return
	}
	h.cancel()
	select {
	case <-h.done:
	case <-ctx.Done():
	}
}

func (h *wakeupHub) loop(ctx context.Context) {
	defer close(h.done)
	backoff := 100 * time.Millisecond
	for ctx.Err() == nil {
		ps := h.rdb.PSubscribe(ctx, "qos:wakeup:*", "qos:keywake:*", configReloadChannel)
		ch := ps.Channel()
		closed := false
		for !closed {
			select {
			case <-ctx.Done():
				_ = ps.Close()
				return
			case msg, ok := <-ch:
				if !ok {
					closed = true
					break
				}
				backoff = 100 * time.Millisecond
				if msg == nil {
					continue
				}
				if msg.Channel == configReloadChannel {
					if h.onReload != nil {
						go h.onReload(context.Background())
					}
					continue
				}
				sender, count, hasSender := parseWakePayload(msg.Payload)
				if hasSender && h.instanceID != "" && sender == h.instanceID {
					continue
				}
				if strings.HasPrefix(msg.Channel, "qos:wakeup:") {
					model := strings.TrimPrefix(msg.Channel, "qos:wakeup:")
					h.WakeLocal(model, count)
				} else if strings.HasPrefix(msg.Channel, "qos:keywake:") {
					rawID := strings.TrimPrefix(msg.Channel, "qos:keywake:")
					if apiKeyID, err := strconv.ParseInt(rawID, 10, 64); err == nil && apiKeyID > 0 {
						h.WakeKeyLocal(apiKeyID, count)
					}
				}
			}
		}
		_ = ps.Close()
		if ctx.Err() != nil {
			return
		}
		timer := time.NewTimer(backoff)
		select {
		case <-ctx.Done():
			timer.Stop()
			return
		case <-timer.C:
		}
		if backoff < 2*time.Second {
			backoff *= 2
		}
	}
}

// Register adds a local waiter for (model, queueID) and returns a wakeup channel plus cleanup func.
func (h *wakeupHub) Register(model string, queueID int64, vDeadlineMs int64) (<-chan struct{}, func()) {
	m := canonicalModelKeyPart(model)
	entry := &waitEntry{
		id:          h.nextSeq.Add(1),
		queueID:     queueID,
		vDeadlineMs: vDeadlineMs,
		ch:          make(chan struct{}, 1),
	}
	h.mu.Lock()
	list := append(h.waiters[m], entry)
	sort.Slice(list, func(i, j int) bool {
		if list[i].vDeadlineMs != list[j].vDeadlineMs {
			return list[i].vDeadlineMs < list[j].vDeadlineMs
		}
		return list[i].id < list[j].id
	})
	h.waiters[m] = list
	h.mu.Unlock()

	var once sync.Once
	return entry.ch, func() {
		once.Do(func() {
			h.mu.Lock()
			defer h.mu.Unlock()
			cur := h.waiters[m]
			for i, w := range cur {
				if w.id == entry.id {
					cur = append(cur[:i], cur[i+1:]...)
					break
				}
			}
			if len(cur) == 0 {
				delete(h.waiters, m)
			} else {
				h.waiters[m] = cur
			}
		})
	}
}

// WakeLocal signals up to maxPerQueue earliest-deadline local waiters per waiting queue for model.
func (h *wakeupHub) WakeLocal(model string, maxPerQueue int) {
	if h == nil || maxPerQueue <= 0 {
		return
	}
	m := canonicalModelKeyPart(model)
	h.mu.Lock()
	cur := h.waiters[m]
	if len(cur) == 0 {
		h.mu.Unlock()
		return
	}
	wokenPerQ := make(map[int64]int)
	for _, w := range cur {
		if wokenPerQ[w.queueID] >= maxPerQueue {
			continue
		}
		select {
		case w.ch <- struct{}{}:
			wokenPerQ[w.queueID]++
		default:
		}
	}
	h.mu.Unlock()
}

// PublishWakeup emits a wakeup signal on Redis Pub/Sub and also wakes locally
// so single-instance operation has zero Pub/Sub lag.
func (h *wakeupHub) PublishWakeup(ctx context.Context, model string) {
	h.PublishWakeupN(ctx, model, 2)
}

// PublishWakeupN wakes up to count earliest-deadline waiters per queue locally and on peers.
func (h *wakeupHub) PublishWakeupN(ctx context.Context, model string, count int) {
	if h == nil {
		return
	}
	if count < 1 {
		count = 1
	} else if count > 32 {
		count = 32
	}
	m := canonicalModelKeyPart(model)
	h.WakeLocal(m, count)
	if h.rdb != nil {
		payload := h.instanceID + ":" + strconv.Itoa(count)
		_ = h.rdb.Publish(ctx, wakeupChannel(m), payload).Err()
	}
}

// PublishChainWakeup signals local waiters immediately after an admission leaves free slots
// and rate-limits remote Redis Pub/Sub fanout to at most once every 5ms per model.
func (h *wakeupHub) PublishChainWakeup(ctx context.Context, model string, availAfter int) {
	if h == nil || availAfter <= 0 {
		return
	}
	wakeCount := availAfter
	if wakeCount > 16 {
		wakeCount = 16
	}
	m := canonicalModelKeyPart(model)
	h.WakeLocal(m, wakeCount)
	if h.rdb == nil {
		return
	}
	nowMs := time.Now().UnixMilli()
	h.mu.Lock()
	shouldPub := nowMs-h.lastChainPub[m] >= 5
	if shouldPub {
		h.lastChainPub[m] = nowMs
	}
	h.mu.Unlock()
	if shouldPub {
		payload := h.instanceID + ":" + strconv.Itoa(wakeCount)
		_ = h.rdb.Publish(ctx, wakeupChannel(m), payload).Err()
	}
}

// RegisterKey adds a local per-API-key waiter if local queue depth < maxWaiters.
func (h *wakeupHub) RegisterKey(apiKeyID int64, maxWaiters int) (<-chan struct{}, func(), bool) {
	if h == nil {
		ch := make(chan struct{})
		return ch, func() {}, true
	}
	entry := &keyWaitEntry{
		id: h.nextSeq.Add(1),
		ch: make(chan struct{}, 1),
	}
	h.mu.Lock()
	cur := h.keyWaiters[apiKeyID]
	if maxWaiters > 0 && len(cur) >= maxWaiters {
		h.mu.Unlock()
		return nil, nil, false
	}
	h.keyWaiters[apiKeyID] = append(cur, entry)
	h.mu.Unlock()

	var once sync.Once
	return entry.ch, func() {
		once.Do(func() {
			h.mu.Lock()
			defer h.mu.Unlock()
			list := h.keyWaiters[apiKeyID]
			for i, w := range list {
				if w.id == entry.id {
					list = append(list[:i], list[i+1:]...)
					break
				}
			}
			if len(list) == 0 {
				delete(h.keyWaiters, apiKeyID)
			} else {
				h.keyWaiters[apiKeyID] = list
			}
		})
	}, true
}

// WakeKeyLocal wakes up to maxWake oldest local waiters for apiKeyID.
func (h *wakeupHub) WakeKeyLocal(apiKeyID int64, maxWake int) {
	if h == nil || apiKeyID <= 0 || maxWake <= 0 {
		return
	}
	h.mu.Lock()
	cur := h.keyWaiters[apiKeyID]
	if len(cur) == 0 {
		h.mu.Unlock()
		return
	}
	woken := 0
	for _, w := range cur {
		if woken >= maxWake {
			break
		}
		select {
		case w.ch <- struct{}{}:
			woken++
		default:
		}
	}
	h.mu.Unlock()
}

// PublishKeyWakeup notifies local and peer per-key waiters that a key slot was released.
func (h *wakeupHub) PublishKeyWakeup(ctx context.Context, apiKeyID int64) {
	if h == nil || apiKeyID <= 0 {
		return
	}
	h.WakeKeyLocal(apiKeyID, 2)
	if h.rdb != nil {
		payload := h.instanceID + ":2"
		_ = h.rdb.Publish(ctx, keyWakeupChannel(apiKeyID), payload).Err()
	}
}

func parseWakePayload(payload string) (senderID string, count int, hasSender bool) {
	count = 2
	if payload == "" {
		return "", count, false
	}
	if idx := strings.LastIndexByte(payload, ':'); idx >= 0 {
		sender := payload[:idx]
		if n, err := strconv.Atoi(payload[idx+1:]); err == nil && n > 0 {
			if n > 32 {
				n = 32
			}
			return sender, n, sender != ""
		}
	}
	if n, err := strconv.Atoi(payload); err == nil && n > 0 {
		if n > 32 {
			n = 32
		}
		return "", n, false
	}
	return "", count, false
}
