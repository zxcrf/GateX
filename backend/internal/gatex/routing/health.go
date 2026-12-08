package routing

import (
	"context"
	"fmt"
	"log/slog"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/redis/go-redis/v9"
)

const (
	healthKeyPrefix         = "gatex:routing:health:"
	healthRedisTTLSeconds   = 1800 // 30m idle expiry
	healthL1TTL             = 3 * time.Second
	healthReadTimeout       = 100 * time.Millisecond
	healthWriteTimeout      = 500 * time.Millisecond
	healthAsyncQueueSize    = 4096
	healthAsyncBatchSize    = 64
	healthAlphaError        = 0.20
	healthAlphaLatency      = 0.25
)

// TTFTWindowSample is one timestamped first-token measurement in ms.
type TTFTWindowSample struct {
	RecordedAtMs int64
	TTFTMs       float64
}

// AccountHealth holds runtime health metrics & rolling TTFT window for one account.
type AccountHealth struct {
	AccountID              int64
	Found                  bool
	ErrorRate              float64
	HasErrorRate           bool
	TTFTEwmaMs             float64
	HasTTFTEwma            bool
	TPOTEwmaMs             float64
	HasTPOTEwma            bool
	TTFTWindow             []TTFTWindowSample
	TTFTWindowSamples      int
	TTFTLatestMs           float64
	TTFTLatestRecordedAtMs int64
	TTFTP99Ms              float64
	TTFTPrevP99Ms          float64
	UpdatedAtMs            int64
	ObservedAt             time.Time // Redis server time at read
	ReadAt                 time.Time // local monotonic time at read
}

type healthSample struct {
	accountID    int64
	success      bool
	firstTokenMs float64
	tpotMs       float64
	nowMs        int64
}

type l1Entry struct {
	health    AccountHealth
	expiresAt time.Time
}

// HealthStore maintains shared account health metrics in Redis plus a short-TTL
// L1 cache and an async non-blocking writer.
type HealthStore struct {
	rdb    *redis.Client
	ownHot *redis.Client
	now    func() time.Time
	log    *slog.Logger

	l1Mu sync.RWMutex
	l1   map[int64]l1Entry

	ch      chan healthSample
	dropped atomic.Int64
	cancel  context.CancelFunc
	done    chan struct{}
	once    sync.Once
}

var recordHealthLua = redis.NewScript(`
local key = KEYS[1]
local success = tonumber(ARGV[1])
local ttft = tonumber(ARGV[2])
local tpot = tonumber(ARGV[3])
local nowMs = tonumber(ARGV[4])
local ttlSec = tonumber(ARGV[5])
local winMs = tonumber(ARGV[6])
local maxSamples = tonumber(ARGV[7])

local t = redis.call('TIME')
local rNowMs = tonumber(t[1]) * 1000 + math.floor(tonumber(t[2]) / 1000)
if rNowMs > 0 then
  nowMs = rNowMs
end

local cur = redis.call('HMGET', key, 'err_ewma', 'ttft_ewma_ms', 'tpot_ewma_ms', 'ttft_samples')
local errVal = tonumber(cur[1])
local sampleErr = 0
if success == 0 then
  sampleErr = 1
end
if errVal == nil then
  errVal = sampleErr
else
  errVal = 0.2 * sampleErr + 0.8 * errVal
end

local fields = {'err_ewma', string.format('%.6f', errVal), 'updated_at_ms', tostring(nowMs)}

if ttft ~= nil and ttft > 0 then
  local ttftEwma = tonumber(cur[2])
  if ttftEwma == nil or ttftEwma <= 0 then
    ttftEwma = ttft
  else
    ttftEwma = 0.25 * ttft + 0.75 * ttftEwma
  end
  table.insert(fields, 'ttft_ewma_ms')
  table.insert(fields, string.format('%.3f', ttftEwma))

  local rawSamples = cur[4] or ''
  local kept = {}
  local minTs = nowMs - winMs
  for entry in string.gmatch(rawSamples, '[^;]+') do
    local sep = string.find(entry, ':', 1, true)
    if sep ~= nil then
      local ts = tonumber(string.sub(entry, 1, sep - 1))
      local val = tonumber(string.sub(entry, sep + 1))
      if ts ~= nil and val ~= nil and ts >= minTs and ts <= nowMs and val > 0 then
        table.insert(kept, tostring(ts) .. ':' .. string.format('%.2f', val))
      end
    end
  end
  table.insert(kept, tostring(nowMs) .. ':' .. string.format('%.2f', ttft))
  if #kept > maxSamples then
    local trimmed = {}
    for i = #kept - maxSamples + 1, #kept do
      table.insert(trimmed, kept[i])
    end
    kept = trimmed
  end
  table.insert(fields, 'ttft_samples')
  table.insert(fields, table.concat(kept, ';'))
end

if tpot ~= nil and tpot > 0 then
  local tpotEwma = tonumber(cur[3])
  if tpotEwma == nil or tpotEwma <= 0 then
    tpotEwma = tpot
  else
    tpotEwma = 0.25 * tpot + 0.75 * tpotEwma
  end
  table.insert(fields, 'tpot_ewma_ms')
  table.insert(fields, string.format('%.3f', tpotEwma))
end

redis.call('HSET', key, unpack(fields))
redis.call('EXPIRE', key, ttlSec)
return 1
`)

// NewHealthStore creates a HealthStore. rdb may be nil (in-memory/no-op mode).
func NewHealthStore(rdb *redis.Client, now func() time.Time, log *slog.Logger) *HealthStore {
	if now == nil {
		now = time.Now
	}
	if log == nil {
		log = slog.Default()
	}
	hot := rdb
	var own *redis.Client
	if rdb != nil && !rdb.Options().ContextTimeoutEnabled {
		o := *rdb.Options()
		o.ContextTimeoutEnabled = true
		if o.MinIdleConns > 16 {
			o.MinIdleConns = 16
		}
		own = redis.NewClient(&o)
		hot = own
	}
	return &HealthStore{
		rdb:    hot,
		ownHot: own,
		now:    now,
		log:    log,
		l1:     make(map[int64]l1Entry),
		ch:     make(chan healthSample, healthAsyncQueueSize),
	}
}

// Start launches the async health writer goroutine.
func (h *HealthStore) Start() {
	if h == nil {
		return
	}
	bg, cancel := context.WithCancel(context.Background())
	h.cancel = cancel
	h.done = make(chan struct{})
	go h.worker(bg)
}

// Stop flushes pending samples (bounded by ctx) and closes any owned Redis client.
func (h *HealthStore) Stop(ctx context.Context) {
	if h == nil {
		return
	}
	h.once.Do(func() {
		if h.cancel != nil {
			h.cancel()
			select {
			case <-h.done:
			case <-ctx.Done():
			}
		}
		if h.ownHot != nil {
			_ = h.ownHot.Close()
		}
	})
}

// DroppedSamples returns how many samples were dropped when the async queue filled.
func (h *HealthStore) DroppedSamples() int64 {
	if h == nil {
		return 0
	}
	return h.dropped.Load()
}

// RecordAsync records an execution outcome into L1 immediately and queues Redis
// persistence without blocking the caller.
func (h *HealthStore) RecordAsync(accountID int64, success bool, firstTokenMs, tpotMs float64) {
	if h == nil || accountID <= 0 {
		return
	}
	now := h.now()
	s := healthSample{
		accountID:    accountID,
		success:      success,
		firstTokenMs: firstTokenMs,
		tpotMs:       tpotMs,
		nowMs:        now.UnixMilli(),
	}
	h.applyToL1(s, now)
	if h.rdb == nil {
		return
	}
	if h.done == nil {
		// Worker not started (e.g. direct test): drop silently rather than filling forever.
		h.dropped.Add(1)
		return
	}
	select {
	case h.ch <- s:
	default:
		h.dropped.Add(1)
	}
}

// RecordSync writes one sample synchronously (intended for deterministic tests).
func (h *HealthStore) RecordSync(ctx context.Context, accountID int64, success bool, firstTokenMs, tpotMs float64) error {
	if h == nil || accountID <= 0 {
		return nil
	}
	now := h.now()
	s := healthSample{
		accountID:    accountID,
		success:      success,
		firstTokenMs: firstTokenMs,
		tpotMs:       tpotMs,
		nowMs:        now.UnixMilli(),
	}
	h.applyToL1(s, now)
	if h.rdb == nil {
		return nil
	}
	wctx, cancel := context.WithTimeout(ctx, healthWriteTimeout)
	defer cancel()
	return h.writeBatch(wctx, []healthSample{s})
}

func (h *HealthStore) applyToL1(s healthSample, now time.Time) {
	h.l1Mu.Lock()
	defer h.l1Mu.Unlock()
	ent := h.l1[s.accountID]
	ah := ent.health
	ah.AccountID = s.accountID
	ah.Found = true

	sampleErr := 0.0
	if !s.success {
		sampleErr = 1.0
	}
	if !ah.HasErrorRate {
		ah.ErrorRate = sampleErr
		ah.HasErrorRate = true
	} else {
		ah.ErrorRate = healthAlphaError*sampleErr + (1-healthAlphaError)*ah.ErrorRate
	}
	if s.firstTokenMs > 0 {
		if !ah.HasTTFTEwma || ah.TTFTEwmaMs <= 0 {
			ah.TTFTEwmaMs = s.firstTokenMs
		} else {
			ah.TTFTEwmaMs = healthAlphaLatency*s.firstTokenMs + (1-healthAlphaLatency)*ah.TTFTEwmaMs
		}
		ah.HasTTFTEwma = true
		ah.TTFTWindow = append(ah.TTFTWindow, TTFTWindowSample{RecordedAtMs: s.nowMs, TTFTMs: s.firstTokenMs})
		ah = NormalizeTTFTWindow(ah, now)
	}
	if s.tpotMs > 0 {
		if !ah.HasTPOTEwma || ah.TPOTEwmaMs <= 0 {
			ah.TPOTEwmaMs = s.tpotMs
		} else {
			ah.TPOTEwmaMs = healthAlphaLatency*s.tpotMs + (1-healthAlphaLatency)*ah.TPOTEwmaMs
		}
		ah.HasTPOTEwma = true
	}
	ah.UpdatedAtMs = s.nowMs
	ah.ObservedAt = now
	ah.ReadAt = now
	h.l1[s.accountID] = l1Entry{health: ah, expiresAt: now.Add(healthL1TTL)}
}

func (h *HealthStore) worker(ctx context.Context) {
	defer close(h.done)
	batch := make([]healthSample, 0, healthAsyncBatchSize)
	flush := func() {
		if len(batch) == 0 {
			return
		}
		wctx, cancel := context.WithTimeout(context.Background(), healthWriteTimeout)
		err := h.writeBatch(wctx, batch)
		cancel()
		if err != nil {
			h.log.Warn("gatex routing: health batch write failed", "count", len(batch), "error", err)
		}
		batch = batch[:0]
	}
	ticker := time.NewTicker(100 * time.Millisecond)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			for {
				select {
				case s := <-h.ch:
					batch = append(batch, s)
					if len(batch) >= healthAsyncBatchSize {
						flush()
					}
				default:
					flush()
					return
				}
			}
		case s := <-h.ch:
			batch = append(batch, s)
			if len(batch) >= healthAsyncBatchSize {
				flush()
			}
		case <-ticker.C:
			flush()
		}
	}
}

func (h *HealthStore) writeBatch(ctx context.Context, batch []healthSample) error {
	if h.rdb == nil || len(batch) == 0 {
		return nil
	}
	err := h.execBatch(ctx, batch, false)
	if err != nil && strings.Contains(err.Error(), "NOSCRIPT") {
		return h.execBatch(ctx, batch, true)
	}
	return err
}

func (h *HealthStore) execBatch(ctx context.Context, batch []healthSample, forceEval bool) error {
	pipe := h.rdb.Pipeline()
	for _, s := range batch {
		succ := 1
		if !s.success {
			succ = 0
		}
		key := fmt.Sprintf("%s%d", healthKeyPrefix, s.accountID)
		args := []any{
			succ,
			strconv.FormatFloat(s.firstTokenMs, 'f', 3, 64),
			strconv.FormatFloat(s.tpotMs, 'f', 3, 64),
			s.nowMs,
			healthRedisTTLSeconds,
			DefaultTTFTP99WindowMs,
			MaxTTFTWindowSamples,
		}
		if forceEval {
			recordHealthLua.Eval(ctx, pipe, []string{key}, args...)
		} else {
			recordHealthLua.Run(ctx, pipe, []string{key}, args...)
		}
	}
	_, err := pipe.Exec(ctx)
	return err
}

// BatchGetL1 returns health metrics from L1 first, filling misses from Redis
// (best-effort, 100ms cap). Used for EWMA sorting (default/ttft/tpot/weight).
func (h *HealthStore) BatchGetL1(ctx context.Context, ids []int64) map[int64]AccountHealth {
	out := make(map[int64]AccountHealth, len(ids))
	if h == nil || len(ids) == 0 {
		return out
	}
	now := h.now()
	var missing []int64
	h.l1Mu.RLock()
	for _, id := range ids {
		if ent, ok := h.l1[id]; ok && now.Before(ent.expiresAt) {
			out[id] = ent.health
		} else {
			missing = append(missing, id)
		}
	}
	h.l1Mu.RUnlock()

	if len(missing) == 0 || h.rdb == nil {
		return out
	}
	fresh, err := h.BatchGetFresh(ctx, missing)
	if err != nil {
		// Fail-open with whatever stale L1 exists.
		h.l1Mu.RLock()
		for _, id := range missing {
			if ent, ok := h.l1[id]; ok {
				out[id] = ent.health
			}
		}
		h.l1Mu.RUnlock()
		return out
	}
	h.l1Mu.Lock()
	for id, ah := range fresh {
		if ah.Found {
			h.l1[id] = l1Entry{health: ah, expiresAt: now.Add(healthL1TTL)}
		}
		out[id] = ah
	}
	h.l1Mu.Unlock()
	return out
}

// BatchGetFresh reads authoritative Redis health metrics without consulting L1.
// Used exclusively by TTFT P99 evaluation so stale L1 values never mis-exclude
// internal accounts. Returns an error on Redis failure so callers fail-open to
// internal-only.
func (h *HealthStore) BatchGetFresh(ctx context.Context, ids []int64) (map[int64]AccountHealth, error) {
	out := make(map[int64]AccountHealth, len(ids))
	if h == nil || len(ids) == 0 {
		return out, nil
	}
	if h.rdb == nil {
		// No Redis configured (unit tests): return L1 snapshot if present.
		h.l1Mu.RLock()
		defer h.l1Mu.RUnlock()
		for _, id := range ids {
			if ent, ok := h.l1[id]; ok {
				out[id] = ent.health
			}
		}
		return out, nil
	}
	rctx, cancel := context.WithTimeout(ctx, healthReadTimeout)
	defer cancel()

	pipe := h.rdb.Pipeline()
	timeCmd := pipe.Time(rctx)
	cmds := make(map[int64]*redis.MapStringStringCmd, len(ids))
	for _, id := range ids {
		if _, exists := cmds[id]; exists {
			continue
		}
		cmds[id] = pipe.HGetAll(rctx, fmt.Sprintf("%s%d", healthKeyPrefix, id))
	}
	if _, err := pipe.Exec(rctx); err != nil && err != redis.Nil {
		return nil, err
	}
	readAt := h.now()
	observedAt := readAt
	if rt, err := timeCmd.Result(); err == nil && !rt.IsZero() {
		observedAt = rt
	}
	for id, cmd := range cmds {
		m, err := cmd.Result()
		if err != nil && err != redis.Nil {
			return nil, err
		}
		ah := parseHealthHash(id, m, observedAt, readAt)
		ah = NormalizeTTFTWindow(ah, readAt)
		out[id] = ah
	}
	return out, nil
}

func parseHealthHash(id int64, m map[string]string, observedAt, readAt time.Time) AccountHealth {
	ah := AccountHealth{
		AccountID:  id,
		ObservedAt: observedAt,
		ReadAt:     readAt,
	}
	if len(m) == 0 {
		return ah
	}
	ah.Found = true
	if v, err := strconv.ParseFloat(m["err_ewma"], 64); err == nil {
		ah.ErrorRate = v
		ah.HasErrorRate = true
	}
	if v, err := strconv.ParseFloat(m["ttft_ewma_ms"], 64); err == nil && v > 0 {
		ah.TTFTEwmaMs = v
		ah.HasTTFTEwma = true
	}
	if v, err := strconv.ParseFloat(m["tpot_ewma_ms"], 64); err == nil && v > 0 {
		ah.TPOTEwmaMs = v
		ah.HasTPOTEwma = true
	}
	if v, err := strconv.ParseInt(m["updated_at_ms"], 10, 64); err == nil {
		ah.UpdatedAtMs = v
	}
	if raw := m["ttft_samples"]; raw != "" {
		parts := strings.Split(raw, ";")
		samples := make([]TTFTWindowSample, 0, len(parts))
		for _, part := range parts {
			colon := strings.IndexByte(part, ':')
			if colon <= 0 {
				continue
			}
			ts, err1 := strconv.ParseInt(part[:colon], 10, 64)
			val, err2 := strconv.ParseFloat(part[colon+1:], 64)
			if err1 == nil && err2 == nil && ts > 0 && val > 0 {
				samples = append(samples, TTFTWindowSample{RecordedAtMs: ts, TTFTMs: val})
			}
		}
		ah.TTFTWindow = samples
	}
	return ah
}
