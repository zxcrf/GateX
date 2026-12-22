package qos

import (
	"context"
	"fmt"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/redis/go-redis/v9"
)

const (
	activeModelsIndexKey = "qos:active_models"
	configReloadChannel  = "qos:config:reload"
)

func canonicalModelKeyPart(modelCode string) string {
	return strings.ToLower(strings.TrimSpace(modelCode))
}

func metaKey(model string) string {
	return "qos:{" + canonicalModelKeyPart(model) + "}:meta"
}

func activeQueuesKey(model string) string {
	return "qos:{" + canonicalModelKeyPart(model) + "}:active_queues"
}

func inflightKey(model string) string {
	return "qos:{" + canonicalModelKeyPart(model) + "}:inflight"
}

func waitExpKey(model string) string {
	return "qos:{" + canonicalModelKeyPart(model) + "}:wait_exp"
}

func queueInflightKey(model string, qid int64) string {
	return fmt.Sprintf("qos:{%s}:q:%d:inflight", canonicalModelKeyPart(model), qid)
}

func queueWaitKey(model string, qid int64) string {
	return fmt.Sprintf("qos:{%s}:q:%d:wait", canonicalModelKeyPart(model), qid)
}

func statsKey(model, yyyymmdd string) string {
	return "qos:stats:{" + canonicalModelKeyPart(model) + "}:" + yyyymmdd
}

func wakeupChannel(model string) string {
	return "qos:wakeup:" + canonicalModelKeyPart(model)
}

func apiKeySlotKey(apiKeyID int64) string {
	return fmt.Sprintf("concurrency:api_key:%d", apiKeyID)
}

func userQueueSlotKey(gatexUserID, nativeUserID, queueID int64) string {
	if queueID <= 0 {
		return ""
	}
	if gatexUserID > 0 {
		return fmt.Sprintf("concurrency:guser:%d:q:%d", gatexUserID, queueID)
	}
	if nativeUserID > 0 {
		return fmt.Sprintf("concurrency:user:%d:q:%d", nativeUserID, queueID)
	}
	return ""
}

func cloneContextRedisClient(rdb *redis.Client) (hot *redis.Client, owned *redis.Client) {
	if rdb == nil {
		return nil, nil
	}
	if rdb.Options().ContextTimeoutEnabled {
		return rdb, nil
	}
	o := *rdb.Options()
	o.ContextTimeoutEnabled = true
	if o.MinIdleConns > 16 {
		o.MinIdleConns = 16
	}
	own := redis.NewClient(&o)
	return own, own
}

// Level-1 per-API-key slot scripts using Unix seconds (compatible with upstream concurrency:api_key:{id}).
// KEYS[1] = concurrency:api_key:<id>
// ARGV[1] = perKeyMax (0 = track unlimited)
// ARGV[2] = leaseTtlSeconds
// ARGV[3] = reqID
// ARGV[4] = shadowOnly (1 = read-only check)
var acquireKeySlotScript = redis.NewScript(`
redis.replicate_commands()
local key = KEYS[1]
local maxConc = tonumber(ARGV[1])
local ttlSec = tonumber(ARGV[2])
local reqID = ARGV[3]
local shadow = tonumber(ARGV[4])

local now = tonumber(redis.call('TIME')[1])
redis.call('ZREMRANGEBYSCORE', key, '-inf', now - ttlSec)

if shadow == 1 then
  if maxConc > 0 and redis.call('ZCARD', key) >= maxConc then
    return 0
  end
  return 1
end

if redis.call('ZSCORE', key, reqID) ~= false then
  redis.call('ZADD', key, now, reqID)
  redis.call('EXPIRE', key, math.max(ttlSec * 2, 120))
  return 1
end

if maxConc > 0 and redis.call('ZCARD', key) >= maxConc then
  return 0
end

redis.call('ZADD', key, now, reqID)
redis.call('EXPIRE', key, math.max(ttlSec * 2, 120))
return 1
`)

var renewKeySlotScript = redis.NewScript(`
redis.replicate_commands()
local key = KEYS[1]
local ttlSec = tonumber(ARGV[1])
local reqID = ARGV[2]
local now = tonumber(redis.call('TIME')[1])
if redis.call('ZSCORE', key, reqID) == false then
  return 0
end
redis.call('ZADD', key, now, reqID)
redis.call('EXPIRE', key, math.max(ttlSec * 2, 120))
return 1
`)

var releaseKeySlotScript = redis.NewScript(`
return redis.call('ZREM', KEYS[1], ARGV[1])
`)

// evaluateCapacityScript advances the asymmetric capacity debounce state machine
// inside qos:{m}:meta using Redis server TIME so multi-replica nodes and rolling
// restarts share a single clock and never reset pending expansion timers.
//
// KEYS[1] = qos:{m}:meta
// ARGV[1] = rawCM
// ARGV[2] = rawPT ("0"|"1")
// ARGV[3] = debounceMs
// ARGV[4] = incomingCfgVer
//
// Returns {effCM, effPT, capEpoch, debouncePending(0|1), changed(0|1), needMetaSync(0|1), staleCfg(0|1), storedCapCfgVer}.
var evaluateCapacityScript = redis.NewScript(`
redis.replicate_commands()
local metaKey = KEYS[1]
local rawCM = tonumber(ARGV[1] or '0')
local rawPT = tonumber(ARGV[2] or '0')
local debounceMs = tonumber(ARGV[3] or '30000')
local incomingCfgVer = tonumber(ARGV[4] or '0') or 0
if incomingCfgVer < 0 then incomingCfgVer = 0 end
if rawCM < 0 then rawCM = 0 end
if rawPT == 1 then rawCM = 0 end

local t = redis.call('TIME')
local nowMs = tonumber(t[1]) * 1000 + math.floor(tonumber(t[2]) / 1000)

local function isIncreased(rCM, rPT, cCM, cPT)
  if rPT == 1 and cPT == 0 then return true end
  if rPT == 0 and cPT == 1 then return false end
  if rPT == 1 and cPT == 1 then return false end
  return rCM > cCM
end

local function isDecreased(rCM, rPT, cCM, cPT)
  if rPT == 0 and cPT == 1 then return true end
  if rPT == 1 and cPT == 0 then return false end
  if rPT == 1 and cPT == 1 then return false end
  return rCM < cCM
end

local function capMin(aCM, aPT, bCM, bPT)
  if aPT == 1 then return bCM, bPT end
  if bPT == 1 then return aCM, aPT end
  if bCM < aCM then return bCM, bPT end
  return aCM, aPT
end

local metaCMRaw = redis.call('HGET', metaKey, 'cm')
local metaPTRaw = redis.call('HGET', metaKey, 'passthrough')

local function metaDiffers(curCM, curPT)
  if metaCMRaw == false or metaPTRaw == false then
    return 1
  end
  if tonumber(metaCMRaw) ~= curCM or tonumber(metaPTRaw) ~= curPT then
    return 1
  end
  return 0
end

local effCMRaw = redis.call('HGET', metaKey, 'eff_cm')
local curCM, curPT, capEpoch
local hasPending = false
local pCM, pPT, pAtMs = 0, 0, 0
local prevCapCfgVer = incomingCfgVer

if effCMRaw == false then
  if metaCMRaw ~= false then
    -- Rolling upgrade compatibility: seed from legacy cm/passthrough without breaking debounce.
    curCM = tonumber(metaCMRaw) or 0
    curPT = tonumber(metaPTRaw or '0') or 0
    if curPT == 1 then curCM = 0 end
    capEpoch = 1
    redis.call('HSET', metaKey, 'eff_cm', tostring(curCM), 'eff_pt', tostring(curPT), 'has_pending', '0', 'cap_epoch', tostring(capEpoch), 'cap_cfg_ver', tostring(incomingCfgVer))
  else
    curCM = rawCM
    curPT = rawPT
    capEpoch = 1
    redis.call('HSET', metaKey, 'eff_cm', tostring(curCM), 'eff_pt', tostring(curPT), 'has_pending', '0', 'cap_epoch', tostring(capEpoch), 'cap_cfg_ver', tostring(incomingCfgVer))
    return {curCM, curPT, capEpoch, 0, 1, 1, 0}
  end
else
  curCM = tonumber(effCMRaw) or 0
  curPT = tonumber(redis.call('HGET', metaKey, 'eff_pt') or '0') or 0
  if curPT == 1 then curCM = 0 end
  capEpoch = tonumber(redis.call('HGET', metaKey, 'cap_epoch') or '1') or 1
  if capEpoch <= 0 then capEpoch = 1 end
  hasPending = (redis.call('HGET', metaKey, 'has_pending') == '1')
  pCM = tonumber(redis.call('HGET', metaKey, 'pending_cm') or '0') or 0
  pPT = tonumber(redis.call('HGET', metaKey, 'pending_pt') or '0') or 0
  pAtMs = tonumber(redis.call('HGET', metaKey, 'pending_at_ms') or '0') or 0
  prevCapCfgVer = tonumber(redis.call('HGET', metaKey, 'cap_cfg_ver') or '0') or 0
  if incomingCfgVer < prevCapCfgVer then
    return {curCM, curPT, capEpoch, hasPending and 1 or 0, 0, 0, 1, prevCapCfgVer}
  end
  if incomingCfgVer > prevCapCfgVer then
    redis.call('HSET', metaKey, 'cap_cfg_ver', tostring(incomingCfgVer))
  end
end

if rawCM == curCM and rawPT == curPT then
  if hasPending then
    local pSeenMs = tonumber(redis.call('HGET', metaKey, 'pending_seen_ms') or '0') or 0
    if incomingCfgVer == 0 or incomingCfgVer > prevCapCfgVer or (pSeenMs > 0 and (nowMs - pSeenMs) >= 15000) then
      redis.call('HSET', metaKey, 'has_pending', '0')
      redis.call('HDEL', metaKey, 'pending_cm', 'pending_pt', 'pending_at_ms', 'pending_seen_ms')
      hasPending = false
    end
  end
  return {curCM, curPT, capEpoch, hasPending and 1 or 0, 0, metaDiffers(curCM, curPT), 0}
end

if isDecreased(rawCM, rawPT, curCM, curPT) then
  curCM = rawCM
  curPT = rawPT
  capEpoch = capEpoch + 1
  redis.call('HSET', metaKey, 'eff_cm', tostring(curCM), 'eff_pt', tostring(curPT), 'has_pending', '0', 'cap_epoch', tostring(capEpoch))
  redis.call('HDEL', metaKey, 'pending_cm', 'pending_pt', 'pending_at_ms', 'pending_seen_ms')
  return {curCM, curPT, capEpoch, 0, 1, metaDiffers(curCM, curPT), 0}
end

if isIncreased(rawCM, rawPT, curCM, curPT) then
  if curPT == 0 and curCM == 0 then
    -- Immediate revival out of total zero capacity.
    curCM = rawCM
    curPT = rawPT
    capEpoch = capEpoch + 1
    redis.call('HSET', metaKey, 'eff_cm', tostring(curCM), 'eff_pt', tostring(curPT), 'has_pending', '0', 'cap_epoch', tostring(capEpoch))
    redis.call('HDEL', metaKey, 'pending_cm', 'pending_pt', 'pending_at_ms', 'pending_seen_ms')
    return {curCM, curPT, capEpoch, 0, 1, metaDiffers(curCM, curPT), 0}
  end
  if not hasPending then
    hasPending = true
    pCM = rawCM
    pPT = rawPT
    pAtMs = nowMs
    redis.call('HSET', metaKey, 'has_pending', '1', 'pending_cm', tostring(pCM), 'pending_pt', tostring(pPT), 'pending_at_ms', tostring(pAtMs), 'pending_seen_ms', tostring(nowMs))
  else
    pCM, pPT = capMin(pCM, pPT, rawCM, rawPT)
    redis.call('HSET', metaKey, 'pending_cm', tostring(pCM), 'pending_pt', tostring(pPT), 'pending_seen_ms', tostring(nowMs))
  end
  if (nowMs - pAtMs) >= debounceMs then
    curCM = pCM
    curPT = pPT
    capEpoch = capEpoch + 1
    if isIncreased(rawCM, rawPT, curCM, curPT) then
      redis.call('HSET', metaKey, 'eff_cm', tostring(curCM), 'eff_pt', tostring(curPT), 'cap_epoch', tostring(capEpoch), 'has_pending', '1', 'pending_cm', tostring(rawCM), 'pending_pt', tostring(rawPT), 'pending_at_ms', tostring(nowMs), 'pending_seen_ms', tostring(nowMs))
      return {curCM, curPT, capEpoch, 1, 1, metaDiffers(curCM, curPT), 0}
    end
    redis.call('HSET', metaKey, 'eff_cm', tostring(curCM), 'eff_pt', tostring(curPT), 'cap_epoch', tostring(capEpoch), 'has_pending', '0')
    redis.call('HDEL', metaKey, 'pending_cm', 'pending_pt', 'pending_at_ms', 'pending_seen_ms')
    return {curCM, curPT, capEpoch, 0, 1, metaDiffers(curCM, curPT), 0}
  end
  return {curCM, curPT, capEpoch, 1, 0, metaDiffers(curCM, curPT), 0}
end

return {curCM, curPT, capEpoch, 0, 0, metaDiffers(curCM, curPT), 0}
`)

// syncMetaScript atomically updates qos:{m}:meta and qos:{m}:active_queues while
// preserving any previously active queues whose ZCARD(inflight)+ZCARD(wait) > 0
// in 'draining' state (min_slots=0, hard_reserve=0). When expectedCapEpoch > 0,
// enforces dual-version CAS: incoming cap_epoch must equal stored cap_epoch and
// incoming cfg_ver must be >= stored cfg_ver. All touched Redis keys are passed
// explicitly in KEYS[] (zero dynamic key concatenation).
//
// KEYS[1] = qos:{m}:meta
// KEYS[2] = qos:{m}:active_queues
// KEYS[3] = qos:{m}:inflight
// KEYS[4..] = pairs (qInfKey, qWaitKey) for extra candidate draining queues [1..E]
//
// ARGV[1] = cm
// ARGV[2] = passthrough ("1"|"0")
// ARGV[3] = ver
// ARGV[4] = expectedCapEpoch (0 bypasses CAS for legacy/fallback callers)
// ARGV[5] = incomingCfgVer
// ARGV[6] = D (number of active queues)
// ARGV[7..7+3*D-1] = qid_1, spec_1, wd_1, ..., qid_D, spec_D, wd_D
// ARGV[7+3*D] = E (number of extra candidate draining queues)
// ARGV[8+3*D..] = extra_qid_1, ..., extra_qid_E
//
// Returns {'ok', qid_1, ...}, {'stale_epoch', storedEpoch}, or {'stale_cfg', storedCfgVer}.
var syncMetaScript = redis.NewScript(`
redis.replicate_commands()
local metaKey = KEYS[1]
local activeQueuesKey = KEYS[2]
local inflightKey = KEYS[3]

local t = redis.call('TIME')
local nowMs = tonumber(t[1]) * 1000 + math.floor(tonumber(t[2]) / 1000)

local cm = ARGV[1]
local pt = ARGV[2]
local ver = ARGV[3]
local expectedEpoch = tonumber(ARGV[4] or '0')
local incomingCfgVer = tonumber(ARGV[5] or '0')
local dCount = tonumber(ARGV[6])

if expectedEpoch > 0 then
  local storedEpoch = tonumber(redis.call('HGET', metaKey, 'cap_epoch') or '0')
  if storedEpoch > 0 and storedEpoch ~= expectedEpoch then
    return {'stale_epoch', tostring(storedEpoch)}
  end
  local storedCfgVer = tonumber(redis.call('HGET', metaKey, 'cfg_ver') or '0')
  if incomingCfgVer < storedCfgVer then
    return {'stale_cfg', tostring(storedCfgVer)}
  end
  if storedEpoch == 0 then
    redis.call('HSET', metaKey, 'eff_cm', cm, 'eff_pt', pt, 'has_pending', '0', 'cap_epoch', tostring(expectedEpoch))
  end
end

redis.call('ZREMRANGEBYSCORE', inflightKey, '-inf', nowMs)

redis.call('HSET', metaKey, 'cm', cm, 'passthrough', pt, 'ver', ver, 'cfg_ver', tostring(incomingCfgVer))
redis.call('DEL', activeQueuesKey)

local desiredSet = {}
local resultQIDs = {'ok'}
local idx = 7
for i = 1, dCount do
  local qid = ARGV[idx]
  local spec = ARGV[idx + 1]
  local wd = ARGV[idx + 2]
  idx = idx + 3
  desiredSet[qid] = true
  -- Strictly keep q:{qid} in legacy 8-part format for rolling-upgrade compatibility.
  -- Wait depth is stored in an independent hash field wd:{qid}.
  redis.call('HSET', metaKey, 'q:' .. qid, spec, 'wd:' .. qid, wd)
  redis.call('SADD', activeQueuesKey, qid)
  table.insert(resultQIDs, qid)
end

local eCount = tonumber(ARGV[idx] or '0')
idx = idx + 1
for j = 1, eCount do
  local qid = ARGV[idx + j - 1]
  if not desiredSet[qid] then
    local qInfKey = KEYS[3 + 2*(j-1) + 1]
    local qWaitKey = KEYS[3 + 2*(j-1) + 2]
    redis.call('ZREMRANGEBYSCORE', qInfKey, '-inf', nowMs)
    local cnt = redis.call('ZCARD', qInfKey) + redis.call('ZCARD', qWaitKey)
    if cnt > 0 then
      local cur = redis.call('HGET', metaKey, 'q:' .. qid)
      local prio, maxS, waitMs, ovf, perKeyMax = '3', '1', '10000', 'retry_pool', '0'
      if cur ~= false then
        local p, _, mx, wm, ov, _, pk, _ = string.match(cur, "^(%d+):(%d+):(%d+):(%d+):([^:]+):(%d+):(%d+):([^:]+)$")
        if p ~= nil then
          prio, maxS, waitMs, ovf, perKeyMax = p, mx, wm, ov, pk
        end
      end
      local drainingSpec = prio .. ':0:' .. maxS .. ':' .. waitMs .. ':' .. ovf .. ':0:' .. perKeyMax .. ':draining'
      redis.call('HSET', metaKey, 'q:' .. qid, drainingSpec)
      redis.call('SADD', activeQueuesKey, qid)
      table.insert(resultQIDs, qid)
    else
      redis.call('HDEL', metaKey, 'q:' .. qid, 'wd:' .. qid)
    end
  end
end

return resultQIDs
`)

// admitOrEnqueueScript runs atomic single-slot admission, anti-steal checking,
// Tier 1/Tier 2 cross-queue arbitration, Tier 3 virtual-deadline head validation,
// and wait_exp orphan eviction. Zero dynamic Redis keys constructed in Lua.
//
// KEYS[1] = qos:{m}:meta
// KEYS[2] = qos:{m}:active_queues
// KEYS[3] = qos:{m}:inflight
// KEYS[4] = qos:{m}:wait_exp
// KEYS[5..4+2*N] = pairs (qInfKey_i, qWaitKey_i) for i=1..N matching ARGV[7..6+N]
//
// ARGV[1] = targetQID
// ARGV[2] = reqID
// ARGV[3] = leaseTtlMs
// ARGV[4] = ageDelayMs (0 for VIP, min(10s, 0.5*wait) for normal)
// ARGV[5] = waitExpOffsetMs (waitMs + 2000)
// ARGV[6] = mode (0=nonblock/final-probe, 1=arrive/enqueue, 2=shadow, 3=wait-loop poll with seniority-preserving re-enqueue; when mode==3, ARGV[4] carries original absolute vDeadlineMs)
// ARGV[7..6+N] = passed queue IDs
var admitOrEnqueueScript = redis.NewScript(`
redis.replicate_commands()
local metaKey = KEYS[1]
local activeQueuesKey = KEYS[2]
local inflightKey = KEYS[3]
local waitExpKey = KEYS[4]

if redis.call('EXISTS', metaKey) == 0 then
  return {'need_sync'}
end

local targetQID = ARGV[1]
local reqID = ARGV[2]
local leaseTtlMs = tonumber(ARGV[3])
local ageDelayMs = tonumber(ARGV[4])
local waitExpOffsetMs = tonumber(ARGV[5])
local mode = tonumber(ARGV[6])

local t = redis.call('TIME')
local nowMs = tonumber(t[1]) * 1000 + math.floor(tonumber(t[2]) / 1000)

local qKeys = {}
local nPassed = #ARGV - 6
for i = 1, nPassed do
  local qid = ARGV[6 + i]
  qKeys[qid] = {
    infKey = KEYS[4 + 2*(i-1) + 1],
    waitKey = KEYS[4 + 2*(i-1) + 2],
  }
end

local activeList = redis.call('SMEMBERS', activeQueuesKey)
for _, qid in ipairs(activeList) do
  if qKeys[qid] == nil then
    return {'need_sync'}
  end
end
if qKeys[targetQID] == nil then
  return {'need_sync'}
end

local cm = tonumber(redis.call('HGET', metaKey, 'cm') or '0')
local pt = tonumber(redis.call('HGET', metaKey, 'passthrough') or '0')

if mode ~= 2 then
  redis.call('ZREMRANGEBYSCORE', inflightKey, '-inf', nowMs)
end

local queues = {}
for _, qid in ipairs(activeList) do
  local raw = redis.call('HGET', metaKey, 'q:' .. qid)
  if raw == false then
    return {'need_sync'}
  end
  local p, mn, mx, wm, ov, hr, _, st = string.match(raw, "^(%d+):(%d+):(%d+):(%d+):([^:]+):(%d+):(%d+):([^:]+)$")
  if p == nil then
    return {'need_sync'}
  end
  local k = qKeys[qid]
  local u = 0
  if mode ~= 2 then
    redis.call('ZREMRANGEBYSCORE', k.infKey, '-inf', nowMs)
    u = redis.call('ZCARD', k.infKey)
    -- Evict crashed-pod orphan heads using wait_exp before reading queue head
    local cleaned = 0
    while cleaned < 64 do
      local hd = redis.call('ZRANGE', k.waitKey, 0, 0)
      if #hd == 0 then break end
      local expRaw = redis.call('HGET', waitExpKey, hd[1])
      if expRaw ~= false and tonumber(expRaw) <= nowMs then
        redis.call('ZREM', k.waitKey, hd[1])
        redis.call('HDEL', waitExpKey, hd[1])
        cleaned = cleaned + 1
      else
        break
      end
    end
  else
    u = redis.call('ZCOUNT', k.infKey, '(' .. tostring(nowMs), '+inf')
  end

  local waitLen = redis.call('ZCARD', k.waitKey)
  local headID, headScore = nil, nil
  if waitLen > 0 then
    local hd = redis.call('ZRANGE', k.waitKey, 0, 0, 'WITHSCORES')
    if #hd >= 2 then
      headID = hd[1]
      headScore = tonumber(hd[2])
    end
  end

  local waitDepth = nil
  local wdRaw = redis.call('HGET', metaKey, 'wd:' .. qid)
  if wdRaw ~= false then
    waitDepth = tonumber(wdRaw)
  end

  queues[qid] = {
    id = qid,
    infKey = k.infKey,
    waitKey = k.waitKey,
    prio = tonumber(p),
    minSlots = tonumber(mn),
    maxSlots = tonumber(mx),
    waitMs = tonumber(wm),
    ovf = ov,
    hardReserve = tonumber(hr),
    state = st,
    waitDepth = waitDepth,
    u = u,
    waitLen = waitLen,
    headID = headID,
    headScore = headScore,
  }
end

local tq = queues[targetQID]
if tq == nil then
  return {'need_sync'}
end

if pt == 1 then
  local uTotalPt = 0
  if mode ~= 2 then
    uTotalPt = redis.call('ZCARD', inflightKey)
  else
    uTotalPt = redis.call('ZCOUNT', inflightKey, '(' .. tostring(nowMs), '+inf')
  end
  if mode == 2 then
    return {'shadow_pass', tostring(tq.u), '0', '0', tostring(uTotalPt), '0', '0', '0'}
  end
  local expMs = nowMs + leaseTtlMs
  redis.call('ZREM', tq.waitKey, reqID)
  redis.call('HDEL', waitExpKey, reqID)
  redis.call('ZADD', inflightKey, expMs, targetQID .. ':' .. reqID)
  redis.call('ZADD', tq.infKey, expMs, reqID)
  local keyTTL = math.max(math.ceil(leaseTtlMs / 1000) * 3, 180)
  redis.call('EXPIRE', inflightKey, keyTTL)
  redis.call('EXPIRE', tq.infKey, keyTTL)
  return {'passthrough', targetQID, '0', '0', tostring(tq.u + 1), '0', '0', tostring(uTotalPt + 1), '0', '0', '0'}
end

if cm <= 0 then
  local uTotalZero = 0
  if mode ~= 2 then
    uTotalZero = redis.call('ZCARD', inflightKey)
  else
    uTotalZero = redis.call('ZCOUNT', inflightKey, '(' .. tostring(nowMs), '+inf')
  end
  if mode == 2 then
    return {'shadow_zero_capacity', tostring(tq.u), tostring(tq.minSlots), tostring(tq.maxSlots), tostring(uTotalZero), tostring(cm), '0', tostring(tq.hardReserve)}
  end
  return {'zero_capacity', tostring(tq.u), tostring(tq.minSlots), tostring(tq.maxSlots), tostring(uTotalZero), tostring(cm), '0', tostring(tq.hardReserve)}
end

local myWaitScore = redis.call('ZSCORE', tq.waitKey, reqID)
if tq.state == 'draining' and myWaitScore == false and mode ~= 3 then
  return {'need_sync'}
end

local uTotal = 0
if mode ~= 2 then
  uTotal = redis.call('ZCARD', inflightKey)
else
  uTotal = redis.call('ZCOUNT', inflightKey, '(' .. tostring(nowMs), '+inf')
end

local function hardReserveDeficitExcept(skipQID)
  local need = 0
  for _, q in pairs(queues) do
    if q.id ~= skipQID and q.state == 'active' and q.hardReserve == 1 then
      local d = q.minSlots - q.u
      if d > 0 then
        need = need + d
      end
    end
  end
  return need
end

local hrDeficit = hardReserveDeficitExcept(targetQID)
local globalAvail = cm - uTotal - hrDeficit
local queueAvail = tq.maxSlots - tq.u
local availForTarget = math.min(globalAvail, queueAvail)
if availForTarget < 0 then
  availForTarget = 0
end
local canRunTarget = availForTarget >= 1

-- Check own queue anti-steal / Tier 3 head position (allow front rank < availForTarget to drain in parallel)
local ownHeadOK = false
local myRank = -1
local myEffectiveScore = nowMs + ageDelayMs
if mode == 3 and ageDelayMs > 0 then
  myEffectiveScore = ageDelayMs
end
if myWaitScore ~= false then
  myEffectiveScore = tonumber(myWaitScore)
  local r = redis.call('ZRANK', tq.waitKey, reqID)
  if r ~= false then
    myRank = tonumber(r)
    if canRunTarget and myRank < availForTarget then
      ownHeadOK = true
    end
  end
else
  if tq.waitLen == 0 or (canRunTarget and availForTarget > tq.waitLen) then
    ownHeadOK = true
  elseif mode == 3 and canRunTarget and tq.headScore ~= nil and myEffectiveScore <= tq.headScore then
    ownHeadOK = true
  end
end

local function isUnderGuaranteed(q)
  return q.state == 'active' and q.minSlots > 0 and q.u < q.minSlots
end

local function outranks(k, target)
  local kUnder = isUnderGuaranteed(k)
  local tUnder = isUnderGuaranteed(target)
  if kUnder and not tUnder then
    return true
  end
  if not kUnder and tUnder then
    return false
  end
  if kUnder and tUnder then
    -- Tier 1: lower u/min ratio wins (integer cross multiplication)
    local lhs = k.u * target.minSlots
    local rhs = target.u * k.minSlots
    if lhs ~= rhs then
      return lhs < rhs
    end
    if k.prio ~= target.prio then
      return k.prio < target.prio
    end
    local kUrgent = (k.headScore <= nowMs)
    local tUrgent = (myEffectiveScore <= nowMs)
    if kUrgent ~= tUrgent then
      return kUrgent
    end
    if k.headScore ~= myEffectiveScore then
      return k.headScore < myEffectiveScore
    end
    return tonumber(k.id) < tonumber(target.id)
  end
  -- Tier 2: priority ASC -> head within immediate VIP/aged window -> lower u/max -> earliest deadline -> qid
  if k.prio ~= target.prio then
    return k.prio < target.prio
  end
  local kUrgent = (k.headScore <= nowMs)
  local tUrgent = (myEffectiveScore <= nowMs)
  if kUrgent ~= tUrgent then
    return kUrgent
  end
  local kSat = k.u * target.maxSlots
  local tSat = target.u * k.maxSlots
  if kSat ~= tSat then
    return kSat < tSat
  end
  if k.headScore ~= myEffectiveScore then
    return k.headScore < myEffectiveScore
  end
  return tonumber(k.id) < tonumber(target.id)
end

local higherWaiterExists = false
if canRunTarget and ownHeadOK then
  for _, k in pairs(queues) do
    if k.id ~= targetQID and k.waitLen > 0 and k.headID ~= nil and k.u < k.maxSlots then
      if (uTotal + 1 + hardReserveDeficitExcept(k.id)) <= cm then
        if outranks(k, tq) then
          higherWaiterExists = true
          break
        end
      end
    end
  end
end

if canRunTarget and ownHeadOK and not higherWaiterExists then
  if mode == 2 then
    return {'shadow_pass', tostring(tq.u), tostring(tq.minSlots), tostring(tq.maxSlots), tostring(uTotal), tostring(cm), tostring(hrDeficit), tostring(tq.hardReserve)}
  end
  local expMs = nowMs + leaseTtlMs
  local tqRemWait = tq.waitLen
  if myWaitScore ~= false then
    redis.call('ZREM', tq.waitKey, reqID)
    redis.call('HDEL', waitExpKey, reqID)
    if tqRemWait > 0 then
      tqRemWait = tqRemWait - 1
    end
  end
  local totalWaitAfter = 0
  for _, q in pairs(queues) do
    if q.id == targetQID then
      totalWaitAfter = totalWaitAfter + tqRemWait
    else
      totalWaitAfter = totalWaitAfter + q.waitLen
    end
  end
  redis.call('ZADD', inflightKey, expMs, targetQID .. ':' .. reqID)
  redis.call('ZADD', tq.infKey, expMs, reqID)
  local keyTTL = math.max(math.ceil(leaseTtlMs / 1000) * 3, 180)
  redis.call('EXPIRE', inflightKey, keyTTL)
  redis.call('EXPIRE', tq.infKey, keyTTL)
  local availAfter = availForTarget - 1
  if availAfter < 0 then
    availAfter = 0
  end
  local wakeHint = 0
  if totalWaitAfter > 0 then
    if availAfter > 0 and tqRemWait > 0 then
      wakeHint = math.min(availAfter, tqRemWait)
    elseif (globalAvail - 1) > 0 and totalWaitAfter > tqRemWait then
      wakeHint = math.min(globalAvail - 1, totalWaitAfter - tqRemWait)
    elseif availAfter > 0 then
      wakeHint = math.min(availAfter, totalWaitAfter)
    end
  end
  return {'admitted', targetQID, tostring(wakeHint), tostring(totalWaitAfter), tostring(tq.u + 1), tostring(tq.minSlots), tostring(tq.maxSlots), tostring(uTotal + 1), tostring(cm), tostring(hrDeficit), tostring(tq.hardReserve)}
end

local isFailFast = (tq.ovf == 'fail_fast')
local waitDepth = tq.waitDepth
if waitDepth == nil or waitDepth < 0 then
  if isFailFast then
    waitDepth = 0
  else
    waitDepth = math.floor((tq.maxSlots * 50 + 99) / 100)
  end
end

if mode == 2 then
  if isFailFast then
    return {'shadow_fail_fast', tostring(tq.u), tostring(tq.minSlots), tostring(tq.maxSlots), tostring(uTotal), tostring(cm), tostring(hrDeficit), tostring(tq.hardReserve)}
  end
  if myWaitScore == false and tq.waitLen >= waitDepth then
    return {'shadow_queue_full', tostring(tq.u), tostring(tq.minSlots), tostring(tq.maxSlots), tostring(uTotal), tostring(cm), tostring(hrDeficit), tostring(tq.hardReserve)}
  end
  return {'shadow_would_wait', tostring(tq.u), tostring(tq.minSlots), tostring(tq.maxSlots), tostring(uTotal), tostring(cm), tostring(hrDeficit), tostring(tq.hardReserve)}
end

if mode == 0 and myWaitScore == false and isFailFast then
  return {'fail_fast', tostring(tq.u), tostring(tq.minSlots), tostring(tq.maxSlots), tostring(uTotal), tostring(cm), tostring(hrDeficit), tostring(tq.hardReserve)}
end

if mode == 1 and myWaitScore == false then
  -- Hot-switch safety: only reject NEW arrivals (myWaitScore == false). Already-queued waiters drain naturally below.
  if isFailFast then
    return {'fail_fast', tostring(tq.u), tostring(tq.minSlots), tostring(tq.maxSlots), tostring(uTotal), tostring(cm), tostring(hrDeficit), tostring(tq.hardReserve)}
  end
  if tq.waitLen >= waitDepth then
    return {'queue_full', tostring(tq.u), tostring(tq.minSlots), tostring(tq.maxSlots), tostring(uTotal), tostring(cm), tostring(hrDeficit), tostring(tq.hardReserve)}
  end
  local vDeadline = nowMs + ageDelayMs
  local waitExp = nowMs + waitExpOffsetMs
  redis.call('ZADD', tq.waitKey, vDeadline, reqID)
  redis.call('HSET', waitExpKey, reqID, waitExp)
  local r = redis.call('ZRANK', tq.waitKey, reqID)
  local myNewRank = tq.waitLen
  if r ~= false then
    myNewRank = tonumber(r)
  end
  local wTTL = math.max(math.ceil(waitExpOffsetMs / 1000) * 3, 180)
  redis.call('EXPIRE', tq.waitKey, wTTL)
  redis.call('EXPIRE', waitExpKey, wTTL)
  return {'enqueued', tostring(nowMs), tostring(myNewRank), tostring(tq.u), tostring(tq.minSlots), tostring(tq.maxSlots), tostring(uTotal), tostring(cm), tostring(hrDeficit), tostring(tq.hardReserve)}
end

if mode == 3 and myWaitScore == false then
  -- Self-heal a live waiter evicted by transient >WaitLivenessTTL jitter or Redis flush:
  -- re-attach using original virtual deadline, bypassing hot-switched fail_fast / wait_depth.
  local vDeadline = ageDelayMs
  if vDeadline <= 0 then
    vDeadline = nowMs
  end
  local waitExp = nowMs + waitExpOffsetMs
  redis.call('ZADD', tq.waitKey, vDeadline, reqID)
  redis.call('HSET', waitExpKey, reqID, waitExp)
  local r = redis.call('ZRANK', tq.waitKey, reqID)
  local myNewRank = tq.waitLen
  if r ~= false then
    myNewRank = tonumber(r)
  end
  local wTTL = math.max(math.ceil(waitExpOffsetMs / 1000) * 3, 180)
  redis.call('EXPIRE', tq.waitKey, wTTL)
  redis.call('EXPIRE', waitExpKey, wTTL)
  return {'wait', tostring(myNewRank), tostring(tq.u), tostring(tq.minSlots), tostring(tq.maxSlots), tostring(uTotal), tostring(cm), tostring(hrDeficit), tostring(tq.hardReserve)}
end

if myWaitScore ~= false then
  local waitExp = nowMs + waitExpOffsetMs
  redis.call('HSET', waitExpKey, reqID, waitExp)
  local wTTL = math.max(math.ceil(waitExpOffsetMs / 1000) * 3, 180)
  redis.call('EXPIRE', tq.waitKey, wTTL)
  redis.call('EXPIRE', waitExpKey, wTTL)
end
return {'wait', tostring(myRank), tostring(tq.u), tostring(tq.minSlots), tostring(tq.maxSlots), tostring(uTotal), tostring(cm), tostring(hrDeficit), tostring(tq.hardReserve)}
`)

// releaseSlotScript removes only the caller's dyed inflight entry without transferring slots.
// KEYS[1] = qos:{m}:inflight
// KEYS[2] = qos:{m}:q:{dyedQID}:inflight
// ARGV[1] = dyedQID .. ":" .. reqID
// ARGV[2] = reqID
var releaseSlotScript = redis.NewScript(`
local a = redis.call('ZREM', KEYS[1], ARGV[1])
local b = redis.call('ZREM', KEYS[2], ARGV[2])
return a + b
`)

// renewSlotScript refreshes lease expiration on active inflight members.
// KEYS[1] = qos:{m}:inflight
// KEYS[2] = qos:{m}:q:{dyedQID}:inflight
// ARGV[1] = dyedQID .. ":" .. reqID
// ARGV[2] = reqID
// ARGV[3] = leaseTtlMs
var renewSlotScript = redis.NewScript(`
redis.replicate_commands()
local t = redis.call('TIME')
local nowMs = tonumber(t[1]) * 1000 + math.floor(tonumber(t[2]) / 1000)
local expMs = nowMs + tonumber(ARGV[3])
if redis.call('ZSCORE', KEYS[1], ARGV[1]) == false then
  return 0
end
redis.call('ZADD', KEYS[1], expMs, ARGV[1])
if redis.call('ZSCORE', KEYS[2], ARGV[2]) ~= false then
  redis.call('ZADD', KEYS[2], expMs, ARGV[2])
end
return 1
`)

// cancelWaitScript removes a waiting request from wait ZSET + wait_exp and reports
// whether U_total < cm so the caller can issue a compensatory wakeup broadcast.
// KEYS[1] = qos:{m}:q:{qid}:wait
// KEYS[2] = qos:{m}:wait_exp
// KEYS[3] = qos:{m}:inflight
// KEYS[4] = qos:{m}:meta
// ARGV[1] = reqID
var cancelWaitScript = redis.NewScript(`
redis.replicate_commands()
local removed = redis.call('ZREM', KEYS[1], ARGV[1])
redis.call('HDEL', KEYS[2], ARGV[1])
local t = redis.call('TIME')
local nowMs = tonumber(t[1]) * 1000 + math.floor(tonumber(t[2]) / 1000)
redis.call('ZREMRANGEBYSCORE', KEYS[3], '-inf', nowMs)
local cm = tonumber(redis.call('HGET', KEYS[4], 'cm') or '0')
local pt = tonumber(redis.call('HGET', KEYS[4], 'passthrough') or '0')
local u = redis.call('ZCARD', KEYS[3])
local needWakeup = 0
if removed > 0 and pt == 0 and cm > 0 and u < cm then
  needWakeup = 1
end
return {removed, needWakeup}
`)

// sweepExpiredWaitersScript scans front members of wait ZSETs for one model and
// removes expired waiters (ghost waiters whose client disconnected during jitter
// or crash). Zero dynamic key construction inside Lua (Redis Cluster safe).
// KEYS[1] = qos:{m}:wait_exp
// KEYS[2..] = qos:{m}:q:{qid}:wait
// ARGV[1] = maxPerQueue (default 256)
var sweepExpiredWaitersScript = redis.NewScript(`
redis.replicate_commands()
local waitExpKey = KEYS[1]
local maxPerQ = tonumber(ARGV[1] or '256')
if maxPerQ <= 0 then
  maxPerQ = 256
end
local t = redis.call('TIME')
local nowMs = tonumber(t[1]) * 1000 + math.floor(tonumber(t[2]) / 1000)
local removed = 0
for i = 2, #KEYS do
  local wk = KEYS[i]
  if redis.call('ZCARD', wk) > 0 then
    local items = redis.call('ZRANGE', wk, 0, maxPerQ - 1, 'WITHSCORES')
    for j = 1, #items, 2 do
      local member = items[j]
      local score = tonumber(items[j + 1])
      local expRaw = redis.call('HGET', waitExpKey, member)
      if (expRaw ~= false and tonumber(expRaw) <= nowMs) or (expRaw == false and score ~= nil and score <= (nowMs - 60000)) then
        redis.call('ZREM', wk, member)
        redis.call('HDEL', waitExpKey, member)
        removed = removed + 1
      end
    end
  end
end
return removed
`)

var ensureVersionScript = redis.NewScript(`
redis.replicate_commands()
local cur = tonumber(redis.call('GET', KEYS[1]) or '0') or 0
if cur > 0 then
  return cur
end
local t = redis.call('TIME')
local nowMs = tonumber(t[1]) * 1000 + math.floor(tonumber(t[2]) / 1000)
if nowMs < 1 then nowMs = 1 end
redis.call('SET', KEYS[1], tostring(nowMs))
return nowMs
`)

var bumpVersionScript = redis.NewScript(`
redis.replicate_commands()
local cur = tonumber(redis.call('GET', KEYS[1]) or '0') or 0
if cur <= 0 then
  local t = redis.call('TIME')
  local nowMs = tonumber(t[1]) * 1000 + math.floor(tonumber(t[2]) / 1000)
  if nowMs < 1 then nowMs = 1 end
  redis.call('SET', KEYS[1], tostring(nowMs))
  return nowMs
end
return redis.call('INCR', KEYS[1])
`)

var advanceVersionFloorScript = redis.NewScript(`
local floor = tonumber(ARGV[1] or '0') or 0
if floor < 1 then
  return tonumber(redis.call('GET', KEYS[1]) or '0') or 0
end
local cur = tonumber(redis.call('GET', KEYS[1]) or '0') or 0
if floor > cur then
  redis.call('SET', KEYS[1], tostring(floor))
  return floor
end
return cur
`)

func runEnsureVersion(ctx context.Context, rdb *redis.Client, key string) (int64, error) {
	if rdb == nil {
		return 0, fmt.Errorf("gatex qos: redis client is nil")
	}
	return ensureVersionScript.Run(ctx, rdb, []string{key}).Int64()
}

func runBumpVersion(ctx context.Context, rdb *redis.Client, key string) (int64, error) {
	if rdb == nil {
		return 0, fmt.Errorf("gatex qos: redis client is nil")
	}
	return bumpVersionScript.Run(ctx, rdb, []string{key}).Int64()
}

func runAdvanceVersionFloor(ctx context.Context, rdb *redis.Client, key string, floor int64) (int64, error) {
	if rdb == nil {
		return 0, fmt.Errorf("gatex qos: redis client is nil")
	}
	return advanceVersionFloorScript.Run(ctx, rdb, []string{key}, floor).Int64()
}

type clusterCapacityEval struct {
	CapacityResult
	capEpoch        int64
	needMetaSync    bool
	staleCfg        bool
	storedCapCfgVer int64
}

type clusterCapacityView struct {
	effectiveCM     int
	passthrough     bool
	debouncePending bool
	ok              bool
}

type modelRedisSyncResult struct {
	knownQueueIDs []int64
	staleEpoch    bool
	staleCfg      bool
	storedCfgVer  int64
}

func runEvaluateCapacity(ctx context.Context, rdb *redis.Client, model string, rawCM int, rawPT bool, debounce time.Duration, cfgVer int64) (clusterCapacityEval, error) {
	if rdb == nil {
		return clusterCapacityEval{}, fmt.Errorf("gatex qos: redis client is nil")
	}
	canonical := canonicalModelKeyPart(model)
	ptArg := "0"
	if rawPT {
		ptArg = "1"
	}
	if debounce <= 0 {
		debounce = DefaultCapacityUpDebounce
	}
	if cfgVer < 0 {
		cfgVer = 0
	}
	rawRes, err := evaluateCapacityScript.Run(ctx, rdb, []string{metaKey(canonical)}, rawCM, ptArg, debounce.Milliseconds(), cfgVer).Int64Slice()
	if err != nil {
		return clusterCapacityEval{}, err
	}
	if len(rawRes) < 6 {
		return clusterCapacityEval{}, fmt.Errorf("gatex qos: unexpected evaluateCapacityScript reply len %d", len(rawRes))
	}
	return clusterCapacityEval{
		CapacityResult: CapacityResult{
			RawCM:           rawCM,
			RawPassthrough:  rawPT,
			EffectiveCM:     int(rawRes[0]),
			Passthrough:     rawRes[1] == 1,
			DebouncePending: rawRes[3] == 1,
			Changed:         rawRes[4] == 1,
		},
		capEpoch:     rawRes[2],
		needMetaSync: rawRes[5] == 1,
		staleCfg:     len(rawRes) >= 7 && rawRes[6] == 1,
		storedCapCfgVer: func() int64 {
			if len(rawRes) >= 8 {
				return rawRes[7]
			}
			return 0
		}(),
	}, nil
}

func readClusterCapacitiesBatch(ctx context.Context, rdb *redis.Client, codes []string) map[string]clusterCapacityView {
	out := make(map[string]clusterCapacityView, len(codes))
	if rdb == nil || len(codes) == 0 {
		return out
	}
	canons := make([]string, 0, len(codes))
	seen := make(map[string]struct{}, len(codes))
	for _, c := range codes {
		canon := canonicalModelKeyPart(c)
		if _, ok := seen[canon]; ok {
			continue
		}
		seen[canon] = struct{}{}
		canons = append(canons, canon)
	}
	pipe := rdb.Pipeline()
	cmds := make(map[string]*redis.SliceCmd, len(canons))
	for _, canon := range canons {
		cmds[canon] = pipe.HMGet(ctx, metaKey(canon), "eff_cm", "eff_pt", "has_pending", "cm", "passthrough")
	}
	if _, err := pipe.Exec(ctx); err != nil && err != redis.Nil {
		return out
	}
	for _, canon := range canons {
		vals, err := cmds[canon].Result()
		if err != nil || len(vals) < 5 {
			continue
		}
		asStr := func(v any) (string, bool) {
			s, ok := v.(string)
			return s, ok
		}
		if effCMStr, ok := asStr(vals[0]); ok {
			effCM, perr := strconv.Atoi(effCMStr)
			if perr != nil {
				continue
			}
			effPTStr, _ := asStr(vals[1])
			pendStr, _ := asStr(vals[2])
			pt := effPTStr == "1"
			if pt {
				effCM = 0
			}
			out[canon] = clusterCapacityView{
				effectiveCM:     effCM,
				passthrough:     pt,
				debouncePending: pendStr == "1",
				ok:              true,
			}
			continue
		}
		// Legacy pod compatibility: fall back to cm/passthrough if eff_cm is absent.
		if cmStr, ok := asStr(vals[3]); ok {
			cm, perr := strconv.Atoi(cmStr)
			if perr != nil {
				continue
			}
			ptStr, _ := asStr(vals[4])
			pt := ptStr == "1"
			if pt {
				cm = 0
			}
			out[canon] = clusterCapacityView{
				effectiveCM: cm,
				passthrough: pt,
				ok:          true,
			}
		}
	}
	return out
}

func runSyncMeta(ctx context.Context, rdb *redis.Client, model string, cm int, passthrough bool, ver int64, expectedCapEpoch int64, incomingCfgVer int64, slots map[int64]AllocatedSlot) (modelRedisSyncResult, error) {
	if rdb == nil {
		return modelRedisSyncResult{}, nil
	}
	canonical := canonicalModelKeyPart(model)
	mKey := metaKey(canonical)
	aqKey := activeQueuesKey(canonical)
	infKey := inflightKey(canonical)

	// Discover previously active or orphaned queue fields in meta/active_queues so
	// disabled/deleted queues with waiting or inflight requests transition to draining.
	pipe := rdb.Pipeline()
	smCmd := pipe.SMembers(ctx, aqKey)
	hkCmd := pipe.HKeys(ctx, mKey)
	_, _ = pipe.Exec(ctx)

	desiredSet := make(map[int64]bool, len(slots))
	activeIDs := make([]int64, 0, len(slots))
	for qid, sp := range slots {
		if sp.State == StateActive {
			desiredSet[qid] = true
			activeIDs = append(activeIDs, qid)
		}
	}
	sort.Slice(activeIDs, func(i, j int) bool { return activeIDs[i] < activeIDs[j] })

	extraSet := make(map[int64]struct{})
	if members, err := smCmd.Result(); err == nil {
		for _, s := range members {
			if qid, perr := strconv.ParseInt(s, 10, 64); perr == nil && qid > 0 && !desiredSet[qid] {
				extraSet[qid] = struct{}{}
			}
		}
	}
	if fields, err := hkCmd.Result(); err == nil {
		for _, f := range fields {
			if strings.HasPrefix(f, "q:") {
				if qid, perr := strconv.ParseInt(strings.TrimPrefix(f, "q:"), 10, 64); perr == nil && qid > 0 && !desiredSet[qid] {
					extraSet[qid] = struct{}{}
				}
			}
		}
	}
	extraIDs := make([]int64, 0, len(extraSet))
	for qid := range extraSet {
		extraIDs = append(extraIDs, qid)
	}
	sort.Slice(extraIDs, func(i, j int) bool { return extraIDs[i] < extraIDs[j] })

	keys := make([]string, 0, 3+2*len(extraIDs))
	keys = append(keys, mKey, aqKey, infKey)
	for _, eid := range extraIDs {
		keys = append(keys, queueInflightKey(canonical, eid), queueWaitKey(canonical, eid))
	}

	ptArg := "0"
	if passthrough {
		ptArg = "1"
	}
	args := make([]any, 0, 7+3*len(activeIDs)+len(extraIDs))
	args = append(args, cm, ptArg, ver, expectedCapEpoch, incomingCfgVer, len(activeIDs))
	for _, qid := range activeIDs {
		slot := slots[qid]
		args = append(args, strconv.FormatInt(qid, 10), slot.RedisSpec(), strconv.Itoa(slot.WaitDepth))
	}
	args = append(args, len(extraIDs))
	for _, eid := range extraIDs {
		args = append(args, strconv.FormatInt(eid, 10))
	}

	rawRes, err := syncMetaScript.Run(ctx, rdb, keys, args...).StringSlice()
	if err != nil {
		return modelRedisSyncResult{}, err
	}
	if len(rawRes) > 0 {
		switch rawRes[0] {
		case "stale_epoch":
			return modelRedisSyncResult{staleEpoch: true}, nil
		case "stale_cfg":
			var storedCfg int64
			if len(rawRes) > 1 {
				storedCfg, _ = strconv.ParseInt(rawRes[1], 10, 64)
			}
			return modelRedisSyncResult{staleCfg: true, storedCfgVer: storedCfg}, nil
		case "ok":
			rawRes = rawRes[1:]
		}
	}
	known := make([]int64, 0, len(rawRes))
	for _, s := range rawRes {
		if qid, perr := strconv.ParseInt(s, 10, 64); perr == nil && qid > 0 {
			known = append(known, qid)
		}
	}
	sort.Slice(known, func(i, j int) bool { return known[i] < known[j] })
	return modelRedisSyncResult{knownQueueIDs: known}, nil
}
