package qos

import (
	"context"
	"log/slog"
	"sort"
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

// wakeupHub maintains a single process-wide Redis Pub/Sub connection for
// qos:wakeup:* and qos:config:reload and dispatches wakeups per queue to the
// earliest-deadline local waiters (up to maxWakePerQueue per queue, avoiding
// both thundering herds and cross-queue wakeup starvation).
type wakeupHub struct {
	rdb      *redis.Client
	log      *slog.Logger
	onReload func(context.Context)

	mu      sync.Mutex
	nextSeq atomic.Uint64
	waiters map[string][]*waitEntry

	cancel context.CancelFunc
	done   chan struct{}
}

func newWakeupHub(rdb *redis.Client, log *slog.Logger, onReload func(context.Context)) *wakeupHub {
	if log == nil {
		log = slog.Default()
	}
	return &wakeupHub{
		rdb:      rdb,
		log:      log,
		onReload: onReload,
		waiters:  make(map[string][]*waitEntry),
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
		ps := h.rdb.PSubscribe(ctx, "qos:wakeup:*", configReloadChannel)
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
				if strings.HasPrefix(msg.Channel, "qos:wakeup:") {
					model := strings.TrimPrefix(msg.Channel, "qos:wakeup:")
					h.WakeLocal(model, 2)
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
	if h == nil {
		return
	}
	m := canonicalModelKeyPart(model)
	h.WakeLocal(m, 2)
	if h.rdb != nil {
		_ = h.rdb.Publish(ctx, wakeupChannel(m), "1").Err()
	}
}
