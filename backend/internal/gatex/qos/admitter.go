package qos

import (
	"context"
	"fmt"
	"math/rand/v2"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/redis/go-redis/v9"
)

// AdmitAction describes the outcome of QoS admission.
type AdmitAction int

const (
	ActionLegacy AdmitAction = iota
	ActionAdmitted
	ActionOverflowFallback
)

// AdmitErrorKind distinguishes QoS rejection causes for HTTP / SSE error rendering.
type AdmitErrorKind string

const (
	ErrKindQueueTimeout      AdmitErrorKind = "timeout"
	ErrKindQueueFull         AdmitErrorKind = "queue_full"
	ErrKindFailFast          AdmitErrorKind = "fail_fast"
	ErrKindKeyLimitExceeded  AdmitErrorKind = "key_limit_exceeded"
	ErrKindUserLimitExceeded AdmitErrorKind = "user_limit_exceeded"
	ErrKindNoCapacity        AdmitErrorKind = "no_capacity"
)

// AdmitDiag carries per-request QoS diagnostic telemetry for Call Trace.
type AdmitDiag struct {
	Mode              string
	Level             string
	Path              string
	WaitMs            int64
	Rank              int
	QueueUsed         int
	QueueMinSlots     int
	QueueMaxSlots     int
	PoolUsed          int
	PoolCapacity      int
	HardReserveNote   string
	OverflowPolicy    string
	RejectKind        string
	BillingMultiplier float64
}

// AdmitError represents an intentional QoS rejection (never returned on Fail-Open).
type AdmitError struct {
	Kind       AdmitErrorKind
	Message    string
	RetryAfter int
	Effective  EffectiveContext
	MaxWaitS   int
	Diag       AdmitDiag
}

func (e *AdmitError) Error() string { return e.Message }

// AdmitRequest carries per-request inputs to the QoS admitter.
type AdmitRequest struct {
	NativeUserID              int64
	APIKeyID                  int64
	ModelCode                 string
	DefaultPolicyID           int64
	IsStream                  bool
	NonBlocking               bool
	SensitiveHardFilter       bool
	AllowZeroCapacityFallback bool
	OnStreamPing              func() error
}

// AdmitResult holds the admission decision and reverse-order release closure.
type AdmitResult struct {
	Action            AdmitAction
	Degraded          bool
	Release           func()
	Effective         EffectiveContext
	QueueID           int64
	MaxWaitS          int
	BillingMultiplier float64
	Diag              AdmitDiag
}

func effectiveBillingMultiplier(action AdmitAction, degraded bool, path string, q *Queue) float64 {
	if action == ActionLegacy || degraded || path == "passthrough" || path == "unmanaged_passthrough" || q == nil {
		return BillingMultiplierStandard
	}
	if ValidBillingMultiplier(q.BillingMultiplier) {
		return q.BillingMultiplier
	}
	return BillingMultiplierStandard
}

func canOverflowFallback(q *Queue, req AdmitRequest) bool {
	return q != nil && q.OverflowMode == OverflowFallback && !req.SensitiveHardFilter
}

func (s *Service) nextRequestID() string {
	return s.instanceID + ":" + strconv.FormatUint(s.seq.Add(1), 10)
}

func (s *Service) warnFailOpen(op, model string, err error) {
	nowUnix := s.opt.Now().Unix()
	last := s.warnAt.Load()
	if nowUnix-last < 30 {
		s.warnSkip.Add(1)
		return
	}
	if s.warnAt.CompareAndSwap(last, nowUnix) {
		skipped := s.warnSkip.Swap(0)
		s.log.Warn("gatex qos: redis unavailable, failing open",
			"op", op, "model", model, "error", err, "skipped", skipped)
	}
}

// Admit executes two-level QoS concurrency admission:
// Level 1: per-API-key limit on concurrency:api_key:{id} (if per_key_max > 0)
// Level 2: canonical model queue admission on qos:{m}:* cluster-safe slot.
func (s *Service) Admit(ctx context.Context, req AdmitRequest) (AdmitResult, error) {
	snap := s.Snapshot()
	eff := snap.ResolveEffectiveContext(req.NativeUserID, req.APIKeyID, req.DefaultPolicyID)
	q := snap.Queues[eff.QueueID]

	mode := snap.EffectiveMode(req.ModelCode)
	ovfPolicy := ""
	if q != nil {
		ovfPolicy = q.OverflowMode
	}
	if mode == ModeOff {
		return AdmitResult{
			Action:            ActionLegacy,
			Effective:         eff,
			QueueID:           eff.QueueID,
			BillingMultiplier: BillingMultiplierStandard,
			Diag: AdmitDiag{
				Mode:              ModeOff,
				Level:             "none",
				Path:              "legacy_off",
				OverflowPolicy:    ovfPolicy,
				BillingMultiplier: BillingMultiplierStandard,
			},
		}, nil
	}

	// Shadow mode: execute read-only QoS Lua check for metrics, then hand back to legacy.
	if mode == ModeShadow {
		diag := s.evaluateShadow(ctx, snap, eff, q, req)
		diag.Mode = ModeShadow
		diag.OverflowPolicy = ovfPolicy
		diag.BillingMultiplier = BillingMultiplierStandard
		return AdmitResult{Action: ActionLegacy, Effective: eff, QueueID: eff.QueueID, BillingMultiplier: BillingMultiplierStandard, Diag: diag}, nil
	}

	// Empty model code (e.g. non-model management/probe endpoint): keep legacy behavior.
	canonModel := canonicalModelKeyPart(req.ModelCode)
	if canonModel == "" {
		return AdmitResult{
			Action:            ActionLegacy,
			Effective:         eff,
			QueueID:           eff.QueueID,
			BillingMultiplier: BillingMultiplierStandard,
			Diag: AdmitDiag{
				Mode:              mode,
				Level:             "none",
				Path:              "empty_model_legacy",
				OverflowPolicy:    ovfPolicy,
				BillingMultiplier: BillingMultiplierStandard,
			},
		}, nil
	}

	maxWaitS := 10
	if q != nil && q.MaxWaitSeconds > 0 {
		maxWaitS = q.MaxWaitSeconds
	}
	reqID := s.nextRequestID()
	deadline := time.Now().Add(time.Duration(maxWaitS) * time.Second)

	var pingMu sync.Mutex
	maybePing := func() error {
		if !req.IsStream || maxWaitS <= 12 || req.OnStreamPing == nil {
			return nil
		}
		pingMu.Lock()
		defer pingMu.Unlock()
		return req.OnStreamPing()
	}

	// Level 1: Non-blocking Redis concurrency leases (per_key_max and optional per_user_max).
	// Strict intersection: if both are set and the user lease rejects, the key lease MUST roll back immediately.
	keyRelease, keyOK, keyDegraded := s.acquireKeySlot(ctx, req.APIKeyID, eff.PerKeyMax, reqID)
	if !keyOK {
		if q != nil {
			ctr := s.metrics.counter(canonModel, q.ID)
			ctr.incBusyRejected()
			ctr.incRejected()
		}
		return AdmitResult{}, &AdmitError{
			Kind:       ErrKindKeyLimitExceeded,
			Message:    "qos concurrency limit exceeded: per-key concurrency limit reached",
			RetryAfter: 1,
			Effective:  eff,
			MaxWaitS:   maxWaitS,
			Diag: AdmitDiag{
				Mode:           mode,
				Level:          "l1_key",
				Path:           "rejected_l1_key_limit",
				OverflowPolicy: ovfPolicy,
				RejectKind:     string(ErrKindKeyLimitExceeded),
			},
		}
	}

	userSlotKey := ""
	userRelease := func() {}
	userDegraded := false
	if eff.PerUserMax > 0 {
		userSlotKey = userQueueSlotKey(eff.GatexUserID, req.NativeUserID, eff.QueueID)
		var userOK bool
		userRelease, userOK, userDegraded = s.acquireUserSlot(ctx, userSlotKey, eff.PerUserMax, reqID)
		if !userOK {
			// Roll back pre-acquired API key lease immediately.
			keyRelease()
			if q != nil {
				ctr := s.metrics.counter(canonModel, q.ID)
				ctr.incBusyRejected()
				ctr.incRejected()
			}
			return AdmitResult{}, &AdmitError{
				Kind:       ErrKindUserLimitExceeded,
				Message:    "qos concurrency limit exceeded: per-user concurrency limit reached",
				RetryAfter: 1,
				Effective:  eff,
				MaxWaitS:   maxWaitS,
				Diag: AdmitDiag{
					Mode:           mode,
					Level:          "l1_user",
					Path:           "rejected_l1_user_limit",
					OverflowPolicy: ovfPolicy,
					RejectKind:     string(ErrKindUserLimitExceeded),
				},
			}
		}
	}

	l1Degraded := keyDegraded || userDegraded
	var l1ReleaseOnce sync.Once
	l1Release := func() {
		l1ReleaseOnce.Do(func() {
			userRelease()
			keyRelease()
		})
	}

	// Ensure Level 1 API-key & user leases stay alive while waiting in Level 2 and during execution.
	hb := s.startLeaseHeartbeat(req.APIKeyID, userSlotKey, reqID)

	// Unmanaged or non-published model: Level 1 protects per_key_max / per_user_max and model pool passes through.
	ms := snap.Model(canonModel)
	if !ms.isPublished() || q == nil {
		rel := func() {
			hb.Stop()
			l1Release()
		}
		path := "unmanaged_passthrough"
		if l1Degraded {
			path = "fail_open_degraded"
		}
		return AdmitResult{
			Action:            ActionAdmitted,
			Degraded:          l1Degraded,
			Release:           rel,
			Effective:         eff,
			QueueID:           eff.QueueID,
			MaxWaitS:          maxWaitS,
			BillingMultiplier: BillingMultiplierStandard,
			Diag: AdmitDiag{
				Mode:              mode,
				Level:             "l1_key",
				Path:              path,
				OverflowPolicy:    ovfPolicy,
				BillingMultiplier: BillingMultiplierStandard,
			},
		}, nil
	}

	// Level 2: Model queue admission.
	res, err := s.admitModel(ctx, snap, ms, q, eff, req, reqID, deadline, maybePing, l1Release, hb, 0)
	if err != nil {
		hb.Stop()
		l1Release()
		return AdmitResult{}, err
	}
	if l1Degraded && (res.Action == ActionAdmitted || res.Action == ActionOverflowFallback) {
		res.Degraded = true
		res.BillingMultiplier = BillingMultiplierStandard
		res.Diag.BillingMultiplier = BillingMultiplierStandard
	}
	return res, nil
}

// SwitchModelSlot enforces strict ordering during cross-model fallback:
// it releases the previous model's QoS/key slot BEFORE checking allowCheck and
// non-blockingly attempting admission on targetModel.
func (s *Service) SwitchModelSlot(
	ctx context.Context,
	req AdmitRequest,
	prevRelease func(),
	allowCheck func(context.Context, string) error,
) (AdmitResult, error) {
	if prevRelease != nil {
		prevRelease()
	}
	if allowCheck != nil {
		if err := allowCheck(ctx, req.ModelCode); err != nil {
			return AdmitResult{}, err
		}
	}
	req.NonBlocking = true
	return s.Admit(ctx, req)
}

func (s *Service) evaluateShadow(ctx context.Context, snap *Snapshot, eff EffectiveContext, q *Queue, req AdmitRequest) AdmitDiag {
	if s.hot == nil || q == nil {
		return AdmitDiag{Mode: ModeShadow, Level: "none", Path: "shadow_pass"}
	}
	canonModel := canonicalModelKeyPart(req.ModelCode)
	ms := snap.Model(canonModel)
	if !ms.isPublished() {
		return AdmitDiag{Mode: ModeShadow, Level: "none", Path: "shadow_unmanaged"}
	}
	ctr := s.metrics.counter(canonModel, q.ID)
	ctr.incShadowTotal()

	if eff.PerKeyMax > 0 && req.APIKeyID > 0 {
		rctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), s.opt.AdmitTimeout)
		okInt, err := acquireKeySlotScript.Run(rctx, s.hot, []string{apiKeySlotKey(req.APIKeyID)},
			eff.PerKeyMax, int(s.opt.LeaseTTL.Seconds()), "shadow", 1).Int()
		cancel()
		if err == nil && okInt == 0 {
			ctr.incShadowWouldBlock()
			return AdmitDiag{
				Mode:           ModeShadow,
				Level:          "l1_key",
				Path:           "shadow_key_would_block",
				OverflowPolicy: q.OverflowMode,
			}
		}
	}

	if eff.PerUserMax > 0 {
		if uKey := userQueueSlotKey(eff.GatexUserID, req.NativeUserID, eff.QueueID); uKey != "" {
			rctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), s.opt.AdmitTimeout)
			okInt, err := acquireKeySlotScript.Run(rctx, s.hot, []string{uKey},
				eff.PerUserMax, int(s.opt.LeaseTTL.Seconds()), "shadow", 1).Int()
			cancel()
			if err == nil && okInt == 0 {
				ctr.incShadowWouldBlock()
				return AdmitDiag{
					Mode:           ModeShadow,
					Level:          "l1_user",
					Path:           "shadow_user_would_block",
					OverflowPolicy: q.OverflowMode,
				}
			}
		}
	}

	reqID := s.nextRequestID()
	luaRes, err := s.runAdmitLuaEx(ctx, canonModel, q.ID, reqID, AgeDelayMs(q.MaxWaitSeconds, eff.IsVIP), int64(q.MaxWaitSeconds)*1000+2000, 2)
	if err != nil {
		return AdmitDiag{Mode: ModeShadow, Level: "l2_model", Path: "shadow_error", OverflowPolicy: q.OverflowMode}
	}
	if luaRes.status == "need_sync" {
		if _, serr := s.SyncModelMeta(ctx, canonModel); serr == nil {
			luaRes, err = s.runAdmitLuaEx(ctx, canonModel, q.ID, reqID, AgeDelayMs(q.MaxWaitSeconds, eff.IsVIP), int64(q.MaxWaitSeconds)*1000+2000, 2)
		}
	}
	if err != nil {
		return AdmitDiag{Mode: ModeShadow, Level: "l2_model", Path: "shadow_error", OverflowPolicy: q.OverflowMode}
	}
	switch luaRes.status {
	case "shadow_would_wait", "shadow_queue_full", "shadow_fail_fast", "shadow_zero_capacity":
		ctr.incShadowWouldBlock()
	}
	return luaRes.toDiag(ModeShadow, "l2_model", luaRes.status, 0, 0, q, "")
}

func jitterDuration(d time.Duration) time.Duration {
	if d <= 0 {
		return time.Millisecond
	}
	factor := 0.75 + 0.5*rand.Float64()
	out := time.Duration(float64(d) * factor)
	if out < time.Millisecond {
		return time.Millisecond
	}
	return out
}

func (s *Service) acquireKeySlot(
	ctx context.Context,
	apiKeyID int64,
	perKeyMax int,
	reqID string,
) (release func(), ok bool, degraded bool) {
	if apiKeyID <= 0 {
		return func() {}, true, false
	}
	if s.hot == nil {
		return func() {}, true, true
	}
	ttlSec := int(s.opt.LeaseTTL.Seconds())
	if ttlSec < 1 {
		ttlSec = 60
	}
	rctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), s.opt.AdmitTimeout)
	v, err := acquireKeySlotScript.Run(rctx, s.hot, []string{apiKeySlotKey(apiKeyID)},
		perKeyMax, ttlSec, reqID, 0).Int()
	cancel()
	if err != nil {
		s.warnFailOpen("acquire_key_slot", strconv.FormatInt(apiKeyID, 10), err)
		var once sync.Once
		return func() {
			once.Do(func() {
				s.enqueueCleanup(cleanupTask{kind: cleanupReleaseKey, apiKeyID: apiKeyID, reqID: reqID})
			})
		}, true, true
	}
	if v != 1 {
		return func() {}, false, false
	}
	var once sync.Once
	return func() {
		once.Do(func() {
			rctx, cancel := context.WithTimeout(context.Background(), s.opt.AdmitTimeout)
			err := releaseKeySlotScript.Run(rctx, s.hot, []string{apiKeySlotKey(apiKeyID)}, reqID).Err()
			cancel()
			if err != nil {
				s.enqueueCleanup(cleanupTask{kind: cleanupReleaseKey, apiKeyID: apiKeyID, reqID: reqID})
			}
		})
	}, true, false
}

func (s *Service) acquireUserSlot(
	ctx context.Context,
	slotKey string,
	perUserMax int,
	reqID string,
) (release func(), ok bool, degraded bool) {
	if perUserMax <= 0 || slotKey == "" {
		return func() {}, true, false
	}
	if s.hot == nil {
		return func() {}, true, true
	}
	ttlSec := int(s.opt.LeaseTTL.Seconds())
	if ttlSec < 1 {
		ttlSec = 60
	}
	rctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), s.opt.AdmitTimeout)
	v, err := acquireKeySlotScript.Run(rctx, s.hot, []string{slotKey},
		perUserMax, ttlSec, reqID, 0).Int()
	cancel()
	if err != nil {
		s.warnFailOpen("acquire_user_slot", slotKey, err)
		var once sync.Once
		return func() {
			once.Do(func() {
				s.enqueueCleanup(cleanupTask{kind: cleanupReleaseUser, userKey: slotKey, reqID: reqID})
			})
		}, true, true
	}
	if v != 1 {
		return func() {}, false, false
	}
	var once sync.Once
	return func() {
		once.Do(func() {
			rctx, cancel := context.WithTimeout(context.Background(), s.opt.AdmitTimeout)
			err := releaseKeySlotScript.Run(rctx, s.hot, []string{slotKey}, reqID).Err()
			cancel()
			if err != nil {
				s.enqueueCleanup(cleanupTask{kind: cleanupReleaseUser, userKey: slotKey, reqID: reqID})
			}
		})
	}, true, false
}

func (s *Service) knownQueueIDsFor(model string, snap *Snapshot, extraID int64) []int64 {
	canon := canonicalModelKeyPart(model)
	set := make(map[int64]struct{})
	if extraID > 0 {
		set[extraID] = struct{}{}
	}
	s.knownQueuesMu.RLock()
	cached := s.knownQueues[canon]
	s.knownQueuesMu.RUnlock()
	for _, id := range cached {
		set[id] = struct{}{}
	}
	if snap != nil {
		for _, q := range snap.EnabledQueues {
			if q != nil {
				set[q.ID] = struct{}{}
			}
		}
	}
	out := make([]int64, 0, len(set))
	for id := range set {
		out = append(out, id)
	}
	return out
}

type admitLuaRes struct {
	status         string
	dyedQID        int64
	wakeHint       int
	totalWaitAfter int
	rank           int
	enqueuedAtMs   int64
	hasDiag        bool
	queueUsed      int
	queueMinSlots  int
	queueMaxSlots  int
	poolUsed       int
	poolCapacity   int
	hrDeficit      int
	hardReserve    int
}

func (r *admitLuaRes) parseMetrics(raw []string, startIdx int) {
	if len(raw) < startIdx+7 {
		return
	}
	r.hasDiag = true
	r.queueUsed, _ = strconv.Atoi(raw[startIdx])
	r.queueMinSlots, _ = strconv.Atoi(raw[startIdx+1])
	r.queueMaxSlots, _ = strconv.Atoi(raw[startIdx+2])
	r.poolUsed, _ = strconv.Atoi(raw[startIdx+3])
	r.poolCapacity, _ = strconv.Atoi(raw[startIdx+4])
	r.hrDeficit, _ = strconv.Atoi(raw[startIdx+5])
	r.hardReserve, _ = strconv.Atoi(raw[startIdx+6])
}

func buildHardReserveNote(q *Queue, r admitLuaRes) string {
	if q == nil {
		return ""
	}
	softened := q.HardReserve && r.hasDiag && r.hardReserve == 0 && r.poolCapacity > 0
	blockedByHR := r.hasDiag && r.hrDeficit > 0
	switch {
	case softened && blockedByHR:
		return fmt.Sprintf("本队列硬预留因池容量受限已软化；其他队列硬预留占用 %d 槽位", r.hrDeficit)
	case softened:
		return "本队列硬预留因池容量受限已软化"
	case blockedByHR:
		return fmt.Sprintf("其他队列硬预留锁定 %d 槽位", r.hrDeficit)
	case q.HardReserve:
		return "已启用硬预留（保底额度独占锁定）"
	default:
		return ""
	}
}

func (r admitLuaRes) toDiag(mode, level, path string, waitMs int64, initialRank int, q *Queue, rejectKind string) AdmitDiag {
	ovf := ""
	if q != nil {
		ovf = q.OverflowMode
	}
	return AdmitDiag{
		Mode:            mode,
		Level:           level,
		Path:            path,
		WaitMs:          waitMs,
		Rank:            initialRank,
		QueueUsed:       r.queueUsed,
		QueueMinSlots:   r.queueMinSlots,
		QueueMaxSlots:   r.queueMaxSlots,
		PoolUsed:        r.poolUsed,
		PoolCapacity:    r.poolCapacity,
		HardReserveNote: buildHardReserveNote(q, r),
		OverflowPolicy:  ovf,
		RejectKind:      rejectKind,
	}
}

func (s *Service) runAdmitLuaEx(ctx context.Context, model string, targetQID int64, reqID string, ageDelayMs, waitExpOffsetMs int64, mode int) (admitLuaRes, error) {
	canon := canonicalModelKeyPart(model)
	snap := s.Snapshot()
	qids := s.knownQueueIDsFor(canon, snap, targetQID)

	keys := make([]string, 0, 4+2*len(qids))
	keys = append(keys, metaKey(canon), activeQueuesKey(canon), inflightKey(canon), waitExpKey(canon))
	args := make([]any, 0, 6+len(qids))
	args = append(args,
		strconv.FormatInt(targetQID, 10),
		reqID,
		s.opt.LeaseTTL.Milliseconds(),
		ageDelayMs,
		waitExpOffsetMs,
		mode,
	)
	for _, qid := range qids {
		keys = append(keys, queueInflightKey(canon, qid), queueWaitKey(canon, qid))
		args = append(args, strconv.FormatInt(qid, 10))
	}

	rctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), s.opt.AdmitTimeout)
	defer cancel()
	raw, err := admitOrEnqueueScript.Run(rctx, s.hot, keys, args...).StringSlice()
	if err != nil {
		return admitLuaRes{}, err
	}
	if len(raw) == 0 {
		return admitLuaRes{}, fmt.Errorf("empty lua reply")
	}
	out := admitLuaRes{status: raw[0], rank: -1}
	switch out.status {
	case "admitted":
		if len(raw) >= 2 {
			out.dyedQID, _ = strconv.ParseInt(raw[1], 10, 64)
		}
		if len(raw) >= 3 {
			out.wakeHint, _ = strconv.Atoi(raw[2])
		}
		if len(raw) >= 4 {
			out.totalWaitAfter, _ = strconv.Atoi(raw[3])
		}
		out.parseMetrics(raw, 4)
	case "passthrough":
		if len(raw) >= 2 {
			out.dyedQID, _ = strconv.ParseInt(raw[1], 10, 64)
		}
		out.parseMetrics(raw, 4)
	case "enqueued":
		if len(raw) >= 2 {
			out.enqueuedAtMs, _ = strconv.ParseInt(raw[1], 10, 64)
		}
		if len(raw) >= 3 {
			if r, perr := strconv.Atoi(raw[2]); perr == nil {
				out.rank = r
			}
		}
		out.parseMetrics(raw, 3)
	case "wait":
		if len(raw) >= 2 {
			if r, perr := strconv.Atoi(raw[1]); perr == nil {
				out.rank = r
			}
		}
		out.parseMetrics(raw, 2)
	case "zero_capacity", "queue_full", "fail_fast", "shadow_pass", "shadow_zero_capacity", "shadow_queue_full", "shadow_fail_fast", "shadow_would_wait":
		out.parseMetrics(raw, 1)
	}
	return out, nil
}

func (s *Service) triggerChainWakeup(model string, res admitLuaRes) {
	if s == nil || s.wakeup == nil || res.status != "admitted" || res.wakeHint <= 0 || res.totalWaitAfter <= 0 {
		return
	}
	pubTimeout := s.opt.AdmitTimeout
	if pubTimeout > 100*time.Millisecond {
		pubTimeout = 100 * time.Millisecond
	}
	wctx, wcancel := context.WithTimeout(context.Background(), pubTimeout)
	s.wakeup.PublishChainWakeup(wctx, model, res.wakeHint)
	wcancel()
}

type cleanupKind uint8

const (
	cleanupCancelWait cleanupKind = iota
	cleanupReleaseModel
	cleanupReleaseKey
	cleanupReleaseUser
)

type cleanupTask struct {
	kind     cleanupKind
	model    string
	qid      int64
	apiKeyID int64
	userKey  string
	reqID    string
}

func (s *Service) waitLivenessMs() int64 {
	if s == nil {
		return DefaultWaitLivenessTTL.Milliseconds()
	}
	ttlMs := s.opt.WaitLivenessTTL.Milliseconds()
	if ttlMs <= 0 {
		ttlMs = DefaultWaitLivenessTTL.Milliseconds()
	}
	pollMs := s.opt.WakeupPollInterval.Milliseconds()
	if pollMs <= 0 {
		pollMs = DefaultWakeupPoll.Milliseconds()
	}
	mult := int64(3)
	if s.opt.WaitLivenessTTL >= DefaultWaitLivenessTTL {
		mult = 6
	}
	if minMs := pollMs * mult; ttlMs < minMs {
		ttlMs = minMs
	}
	return ttlMs
}

func (s *Service) startCleanupWorkers() {
	if s == nil || s.cleanupCh == nil || s.cleanupCtx == nil {
		return
	}
	s.cleanupOnce.Do(func() {
		const workerCount = 2
		s.cleanupWg.Add(workerCount)
		for i := 0; i < workerCount; i++ {
			go s.runCleanupWorker()
		}
	})
}

func (s *Service) runCleanupWorker() {
	defer s.cleanupWg.Done()
	for {
		select {
		case <-s.cleanupCtx.Done():
			for {
				select {
				case task := <-s.cleanupCh:
					s.runCleanupTask(task, true)
				default:
					return
				}
			}
		case task := <-s.cleanupCh:
			s.runCleanupTask(task, false)
		}
	}
}

func (s *Service) enqueueCleanup(task cleanupTask) {
	if s == nil || s.hot == nil || s.cleanupCh == nil || s.cleanupCtx == nil {
		return
	}
	select {
	case <-s.cleanupCtx.Done():
		return
	default:
	}
	s.startCleanupWorkers()
	select {
	case s.cleanupCh <- task:
	default:
	}
}

func (s *Service) runCleanupTask(task cleanupTask, draining bool) {
	if s == nil || s.hot == nil {
		return
	}
	if draining {
		rctx, cancel := context.WithTimeout(context.Background(), 150*time.Millisecond)
		s.execCleanupOnce(rctx, task)
		cancel()
		return
	}
	backoffs := []time.Duration{200 * time.Millisecond, 500 * time.Millisecond, 1000 * time.Millisecond}
	for _, d := range backoffs {
		t := time.NewTimer(d)
		select {
		case <-s.cleanupCtx.Done():
			t.Stop()
			return
		case <-t.C:
		}
		rctx, cancel := context.WithTimeout(s.cleanupCtx, 1500*time.Millisecond)
		ok := s.execCleanupOnce(rctx, task)
		cancel()
		if ok {
			return
		}
	}
}

func (s *Service) execCleanupOnce(ctx context.Context, task cleanupTask) bool {
	switch task.kind {
	case cleanupCancelWait:
		if task.qid <= 0 {
			return true
		}
		canon := canonicalModelKeyPart(task.model)
		res, err := cancelWaitScript.Run(ctx, s.hot,
			[]string{queueWaitKey(canon, task.qid), waitExpKey(canon), inflightKey(canon), metaKey(canon)},
			task.reqID).Slice()
		if err != nil {
			return false
		}
		if len(res) >= 2 {
			if needWake, ok := res[1].(int64); ok && needWake == 1 {
				s.wakeup.PublishWakeup(ctx, canon)
			}
		}
		return true
	case cleanupReleaseModel:
		if task.qid <= 0 {
			return true
		}
		canon := canonicalModelKeyPart(task.model)
		removed, err := releaseSlotScript.Run(ctx, s.hot,
			[]string{inflightKey(canon), queueInflightKey(canon, task.qid)},
			strconv.FormatInt(task.qid, 10)+":"+task.reqID,
			task.reqID,
		).Int64()
		if err != nil {
			return false
		}
		if removed > 0 {
			s.wakeup.PublishWakeup(ctx, canon)
		}
		return true
	case cleanupReleaseKey:
		if task.apiKeyID <= 0 {
			return true
		}
		err := releaseKeySlotScript.Run(ctx, s.hot, []string{apiKeySlotKey(task.apiKeyID)}, task.reqID).Err()
		return err == nil
	case cleanupReleaseUser:
		if task.userKey == "" {
			return true
		}
		err := releaseKeySlotScript.Run(ctx, s.hot, []string{task.userKey}, task.reqID).Err()
		return err == nil
	default:
		return true
	}
}

func (s *Service) cancelWait(model string, qid int64, reqID string) {
	if s.hot == nil || qid <= 0 {
		return
	}
	canon := canonicalModelKeyPart(model)
	rctx, cancel := context.WithTimeout(context.Background(), s.opt.AdmitTimeout)
	defer cancel()
	res, err := cancelWaitScript.Run(rctx, s.hot,
		[]string{queueWaitKey(canon, qid), waitExpKey(canon), inflightKey(canon), metaKey(canon)},
		reqID).Slice()
	if err != nil {
		s.enqueueCleanup(cleanupTask{kind: cleanupCancelWait, model: canon, qid: qid, reqID: reqID})
		return
	}
	if len(res) >= 2 {
		if needWake, ok := res[1].(int64); ok && needWake == 1 {
			s.wakeup.PublishWakeup(rctx, canon)
		}
	}
}

func (s *Service) admitModel(
	ctx context.Context,
	snap *Snapshot,
	ms *ModelSnapshot,
	q *Queue,
	eff EffectiveContext,
	req AdmitRequest,
	reqID string,
	deadline time.Time,
	maybePing func() error,
	keyRelease func(),
	hb *leaseHeartbeat,
	keyWaitMs int64,
) (AdmitResult, error) {
	if s.hot == nil {
		rel := func() {
			hb.Stop()
			keyRelease()
		}
		return AdmitResult{
			Action:            ActionAdmitted,
			Degraded:          true,
			Release:           rel,
			Effective:         eff,
			QueueID:           q.ID,
			MaxWaitS:          q.MaxWaitSeconds,
			BillingMultiplier: BillingMultiplierStandard,
			Diag: AdmitDiag{
				Mode:              ModeEnforce,
				Level:             "l2_model",
				Path:              "fail_open_degraded",
				WaitMs:            keyWaitMs,
				OverflowPolicy:    q.OverflowMode,
				BillingMultiplier: BillingMultiplierStandard,
			},
		}, nil
	}

	canon := canonicalModelKeyPart(ms.Code)
	targetQID := q.ID
	ageDelayMs := AgeDelayMs(q.MaxWaitSeconds, eff.IsVIP)
	waitExpOffsetMs := s.waitLivenessMs()
	ctr := s.metrics.counter(canon, targetQID)

	buildModelRelease := func(dyedQID int64, passthrough bool) func() {
		hb.AttachModel(canon, dyedQID)
		var once sync.Once
		return func() {
			once.Do(func() {
				hb.Stop()
				relCtx, cancel := context.WithTimeout(context.Background(), s.opt.AdmitTimeout)
				err := releaseSlotScript.Run(relCtx, s.hot,
					[]string{inflightKey(canon), queueInflightKey(canon, dyedQID)},
					strconv.FormatInt(dyedQID, 10)+":"+reqID,
					reqID,
				).Err()
				if err != nil {
					s.enqueueCleanup(cleanupTask{kind: cleanupReleaseModel, model: canon, qid: dyedQID, reqID: reqID})
				} else if !passthrough {
					s.wakeup.PublishWakeup(relCtx, canon)
				}
				cancel()
				keyRelease()
			})
		}
	}

	mode := 1
	if req.NonBlocking {
		mode = 0
	}

	var origVDeadlineMs int64
	execAdmit := func(m int, allowQueueSwitch bool) (admitLuaRes, error) {
		scoreArg := ageDelayMs
		if m == 3 {
			scoreArg = origVDeadlineMs
		}
		res, err := s.runAdmitLuaEx(ctx, canon, targetQID, reqID, scoreArg, waitExpOffsetMs, m)
		if err == nil && res.status == "need_sync" {
			if _, serr := s.SyncModelMeta(ctx, canon); serr == nil {
				// Reload target queue if it was just disabled/reassigned in snapshot
				// (allowed for both blocking and non-blocking initial admit so the
				// final admitted queue's BillingMultiplier is locked accurately).
				curSnap := s.Snapshot()
				curEff := curSnap.ResolveEffectiveContext(req.NativeUserID, req.APIKeyID, req.DefaultPolicyID)
				if curQ := curSnap.Queues[curEff.QueueID]; curQ != nil && curQ.ID != targetQID && allowQueueSwitch {
					targetQID = curQ.ID
					q = curQ
					eff = curEff
					ageDelayMs = AgeDelayMs(q.MaxWaitSeconds, eff.IsVIP)
					if m != 3 {
						scoreArg = ageDelayMs
					}
					waitExpOffsetMs = s.waitLivenessMs()
					ctr = s.metrics.counter(canon, targetQID)
				}
				res, err = s.runAdmitLuaEx(ctx, canon, targetQID, reqID, scoreArg, waitExpOffsetMs, m)
			}
		}
		return res, err
	}

	enqueueUncertainRelease := func(qid int64) {
		if qid > 0 {
			s.enqueueCleanup(cleanupTask{kind: cleanupReleaseModel, model: canon, qid: qid, reqID: reqID})
		}
	}

	initRes, err := execAdmit(mode, true)
	if err != nil {
		s.warnFailOpen("admit_model", canon, err)
		rel := func() {
			hb.Stop()
			enqueueUncertainRelease(targetQID)
			keyRelease()
		}
		return AdmitResult{
			Action:            ActionAdmitted,
			Degraded:          true,
			Release:           rel,
			Effective:         eff,
			QueueID:           targetQID,
			MaxWaitS:          q.MaxWaitSeconds,
			BillingMultiplier: BillingMultiplierStandard,
			Diag: AdmitDiag{
				Mode:              ModeEnforce,
				Level:             "l2_model",
				Path:              "fail_open_degraded",
				WaitMs:            keyWaitMs,
				OverflowPolicy:    q.OverflowMode,
				BillingMultiplier: BillingMultiplierStandard,
			},
		}, nil
	}

	switch initRes.status {
	case "admitted", "passthrough":
		ctr.incAdmitted()
		dq := initRes.dyedQID
		if dq <= 0 {
			dq = targetQID
		}
		s.triggerChainWakeup(canon, initRes)
		path := "direct_admit"
		if initRes.status == "passthrough" {
			path = "passthrough"
		}
		mult := effectiveBillingMultiplier(ActionAdmitted, false, path, q)
		diag := initRes.toDiag(ModeEnforce, "l2_model", path, keyWaitMs, 0, q, "")
		diag.BillingMultiplier = mult
		return AdmitResult{
			Action:            ActionAdmitted,
			Release:           buildModelRelease(dq, initRes.status == "passthrough"),
			Effective:         eff,
			QueueID:           targetQID,
			MaxWaitS:          q.MaxWaitSeconds,
			BillingMultiplier: mult,
			Diag:              diag,
		}, nil
	case "zero_capacity":
		if canOverflowFallback(q, req) || req.AllowZeroCapacityFallback {
			ctr.incOverflow()
			mult := effectiveBillingMultiplier(ActionOverflowFallback, false, "overflow_fallback", q)
			diag := initRes.toDiag(ModeEnforce, "l2_model", "overflow_fallback", keyWaitMs, 0, q, "")
			diag.BillingMultiplier = mult
			return AdmitResult{
				Action:            ActionOverflowFallback,
				Release:           func() { hb.Stop(); keyRelease() },
				Effective:         eff,
				QueueID:           targetQID,
				MaxWaitS:          q.MaxWaitSeconds,
				BillingMultiplier: mult,
				Diag:              diag,
			}, nil
		}
		ctr.incNoCapacityRejected()
		ctr.incRejected()
		return AdmitResult{}, &AdmitError{
			Kind:       ErrKindNoCapacity,
			Message:    "qos concurrency limit exceeded: no healthy capacity for model " + canon,
			RetryAfter: 1,
			Effective:  eff,
			MaxWaitS:   q.MaxWaitSeconds,
			Diag:       initRes.toDiag(ModeEnforce, "l2_model", "rejected_zero_capacity", keyWaitMs, 0, q, string(ErrKindNoCapacity)),
		}
	case "fail_fast":
		ctr.incBusyRejected()
		ctr.incRejected()
		return AdmitResult{}, &AdmitError{
			Kind:       ErrKindFailFast,
			Message:    "qos concurrency limit exceeded: queue fail-fast rejected",
			RetryAfter: 1,
			Effective:  eff,
			MaxWaitS:   q.MaxWaitSeconds,
			Diag:       initRes.toDiag(ModeEnforce, "l2_model", "rejected_fail_fast", keyWaitMs, 0, q, string(ErrKindFailFast)),
		}
	case "queue_full":
		if canOverflowFallback(q, req) {
			ctr.incOverflow()
			mult := effectiveBillingMultiplier(ActionOverflowFallback, false, "overflow_fallback", q)
			diag := initRes.toDiag(ModeEnforce, "l2_model", "overflow_fallback", keyWaitMs, 0, q, "")
			diag.BillingMultiplier = mult
			return AdmitResult{
				Action:            ActionOverflowFallback,
				Release:           func() { hb.Stop(); keyRelease() },
				Effective:         eff,
				QueueID:           targetQID,
				MaxWaitS:          q.MaxWaitSeconds,
				BillingMultiplier: mult,
				Diag:              diag,
			}, nil
		}
		ctr.incQueueFull()
		ctr.incRejected()
		return AdmitResult{}, &AdmitError{
			Kind:       ErrKindQueueFull,
			Message:    "qos concurrency limit exceeded: wait queue is full",
			RetryAfter: 1,
			Effective:  eff,
			MaxWaitS:   q.MaxWaitSeconds,
			Diag:       initRes.toDiag(ModeEnforce, "l2_model", "rejected_queue_full", keyWaitMs, 0, q, string(ErrKindQueueFull)),
		}
	case "wait":
		// NonBlocking returned "wait" without enqueueing
		if canOverflowFallback(q, req) {
			ctr.incOverflow()
			mult := effectiveBillingMultiplier(ActionOverflowFallback, false, "overflow_fallback", q)
			diag := initRes.toDiag(ModeEnforce, "l2_model", "overflow_fallback", keyWaitMs, 0, q, "")
			diag.BillingMultiplier = mult
			return AdmitResult{
				Action:            ActionOverflowFallback,
				Release:           func() { hb.Stop(); keyRelease() },
				Effective:         eff,
				QueueID:           targetQID,
				MaxWaitS:          q.MaxWaitSeconds,
				BillingMultiplier: mult,
				Diag:              diag,
			}, nil
		}
		ctr.incBusyRejected()
		ctr.incRejected()
		return AdmitResult{}, &AdmitError{
			Kind:       ErrKindQueueTimeout,
			Message:    "qos concurrency limit exceeded: model concurrency busy",
			RetryAfter: 1,
			Effective:  eff,
			MaxWaitS:   q.MaxWaitSeconds,
			Diag:       initRes.toDiag(ModeEnforce, "l2_model", "rejected_busy", keyWaitMs, 0, q, string(ErrKindQueueTimeout)),
		}
	case "enqueued":
		// Continue to wait loop below
	default:
		// Unexpected need_sync / unknown status: fail-open rather than stalling traffic
		rel := func() {
			hb.Stop()
			keyRelease()
		}
		diag := initRes.toDiag(ModeEnforce, "l2_model", "fail_open_degraded", keyWaitMs, 0, q, "")
		diag.BillingMultiplier = BillingMultiplierStandard
		return AdmitResult{
			Action:            ActionAdmitted,
			Degraded:          true,
			Release:           rel,
			Effective:         eff,
			QueueID:           targetQID,
			MaxWaitS:          q.MaxWaitSeconds,
			BillingMultiplier: BillingMultiplierStandard,
			Diag:              diag,
		}, nil
	}

	if initRes.enqueuedAtMs > 0 {
		origVDeadlineMs = initRes.enqueuedAtMs + ageDelayMs
	}
	enqueuedAt := time.Now()
	initialRank := 0
	if initRes.rank >= 0 {
		initialRank = initRes.rank + 1
	}
	lastRes := initRes
	ctr.incEnqueued()
	dyedWaitQID := targetQID
	wakeCh, unreg := s.wakeup.Register(canon, dyedWaitQID, enqueuedAt.UnixMilli()+ageDelayMs)
	defer unreg()

	rem := time.Until(deadline)
	if rem <= 0 {
		s.cancelWait(canon, dyedWaitQID, reqID)
		ctr.incTimeout()
		totalWait := keyWaitMs + time.Since(enqueuedAt).Milliseconds()
		if canOverflowFallback(q, req) {
			ctr.incOverflow()
			mult := effectiveBillingMultiplier(ActionOverflowFallback, false, "overflow_fallback", q)
			diag := lastRes.toDiag(ModeEnforce, "l2_model", "overflow_fallback", totalWait, initialRank, q, "")
			diag.BillingMultiplier = mult
			return AdmitResult{
				Action:            ActionOverflowFallback,
				Release:           func() { hb.Stop(); keyRelease() },
				Effective:         eff,
				QueueID:           targetQID,
				MaxWaitS:          q.MaxWaitSeconds,
				BillingMultiplier: mult,
				Diag:              diag,
			}, nil
		}
		ctr.incTimeoutRejected()
		ctr.incRejected()
		return AdmitResult{}, &AdmitError{
			Kind:       ErrKindQueueTimeout,
			Message:    "qos concurrency limit exceeded: queue wait timeout",
			RetryAfter: 1,
			Effective:  eff,
			MaxWaitS:   q.MaxWaitSeconds,
			Diag:       lastRes.toDiag(ModeEnforce, "l2_model", "rejected_timeout", totalWait, initialRank, q, string(ErrKindQueueTimeout)),
		}
	}

	nextModelPollDelay := func(rank int) time.Duration {
		base := s.opt.WakeupPollInterval
		if base <= 0 {
			base = DefaultWakeupPoll
		}
		var d time.Duration
		switch {
		case rank >= 32:
			d = base * 5
		case rank >= 8:
			d = (base * 5) / 2
		default:
			d = base
		}
		maxPoll := time.Duration(s.waitLivenessMs()/4) * time.Millisecond
		if maxPoll < base {
			maxPoll = base
		}
		if maxPoll > 600*time.Millisecond {
			maxPoll = 600 * time.Millisecond
		}
		if d > maxPoll {
			d = maxPoll
		}
		return jitterDuration(d)
	}

	curRank := initRes.rank
	waitTimer := time.NewTimer(rem)
	defer waitTimer.Stop()
	pollTimer := time.NewTimer(nextModelPollDelay(curRank))
	defer pollTimer.Stop()

	var pingCh <-chan time.Time
	if req.IsStream && q.MaxWaitSeconds > 12 && req.OnStreamPing != nil {
		pt := time.NewTicker(StreamPingDelay)
		defer pt.Stop()
		pingCh = pt.C
	}

	consecErrs := 0
	uncertainAdmit := false
	tryPollAdmit := func(op string) (done bool, res AdmitResult, err error) {
		luaRes, aerr := execAdmit(3, false)
		if aerr != nil {
			uncertainAdmit = true
			consecErrs++
			if consecErrs < 3 && time.Until(deadline) > s.opt.AdmitTimeout {
				return false, AdmitResult{}, nil
			}
			s.cancelWait(canon, dyedWaitQID, reqID)
			s.warnFailOpen(op, canon, aerr)
			rel := func() {
				hb.Stop()
				enqueueUncertainRelease(dyedWaitQID)
				keyRelease()
			}
			totalWait := keyWaitMs + time.Since(enqueuedAt).Milliseconds()
			diag := lastRes.toDiag(ModeEnforce, "l2_model", "fail_open_degraded", totalWait, initialRank, q, "")
			diag.BillingMultiplier = BillingMultiplierStandard
			return true, AdmitResult{
				Action:            ActionAdmitted,
				Degraded:          true,
				Release:           rel,
				Effective:         eff,
				QueueID:           targetQID,
				MaxWaitS:          q.MaxWaitSeconds,
				BillingMultiplier: BillingMultiplierStandard,
				Diag:              diag,
			}, nil
		}
		consecErrs = 0
		if luaRes.hasDiag {
			lastRes = luaRes
		}
		if luaRes.status == "wait" && luaRes.rank >= 0 {
			curRank = luaRes.rank
		}
		if luaRes.status == "admitted" || luaRes.status == "passthrough" {
			waitedMs := time.Since(enqueuedAt).Milliseconds()
			ctr.observeWait(waitedMs)
			ctr.incAdmitted()
			dq := luaRes.dyedQID
			if dq <= 0 {
				dq = dyedWaitQID
			}
			s.triggerChainWakeup(canon, luaRes)
			path := "queued_admit"
			if luaRes.status == "passthrough" {
				path = "passthrough"
			}
			mult := effectiveBillingMultiplier(ActionAdmitted, false, path, q)
			diag := luaRes.toDiag(ModeEnforce, "l2_model", path, keyWaitMs+waitedMs, initialRank, q, "")
			diag.BillingMultiplier = mult
			return true, AdmitResult{
				Action:            ActionAdmitted,
				Release:           buildModelRelease(dq, luaRes.status == "passthrough"),
				Effective:         eff,
				QueueID:           dq,
				MaxWaitS:          q.MaxWaitSeconds,
				BillingMultiplier: mult,
				Diag:              diag,
			}, nil
		}
		if luaRes.status == "zero_capacity" {
			s.cancelWait(canon, dyedWaitQID, reqID)
			if uncertainAdmit {
				enqueueUncertainRelease(dyedWaitQID)
			}
			totalWait := keyWaitMs + time.Since(enqueuedAt).Milliseconds()
			if canOverflowFallback(q, req) || req.AllowZeroCapacityFallback {
				ctr.incOverflow()
				mult := effectiveBillingMultiplier(ActionOverflowFallback, false, "overflow_fallback", q)
				diag := luaRes.toDiag(ModeEnforce, "l2_model", "overflow_fallback", totalWait, initialRank, q, "")
				diag.BillingMultiplier = mult
				return true, AdmitResult{
					Action:            ActionOverflowFallback,
					Release:           func() { hb.Stop(); keyRelease() },
					Effective:         eff,
					QueueID:           targetQID,
					MaxWaitS:          q.MaxWaitSeconds,
					BillingMultiplier: mult,
					Diag:              diag,
				}, nil
			}
			ctr.incNoCapacityRejected()
			ctr.incRejected()
			return true, AdmitResult{}, &AdmitError{
				Kind:       ErrKindNoCapacity,
				Message:    "qos concurrency limit exceeded: no healthy capacity for model " + canon,
				RetryAfter: 1,
				Effective:  eff,
				MaxWaitS:   q.MaxWaitSeconds,
				Diag:       luaRes.toDiag(ModeEnforce, "l2_model", "rejected_zero_capacity", totalWait, initialRank, q, string(ErrKindNoCapacity)),
			}
		}
		return false, AdmitResult{}, nil
	}

	for {
		select {
		case <-ctx.Done():
			s.cancelWait(canon, dyedWaitQID, reqID)
			if uncertainAdmit {
				enqueueUncertainRelease(dyedWaitQID)
			}
			return AdmitResult{}, ctx.Err()

		case <-pingCh:
			if perr := maybePing(); perr != nil {
				s.cancelWait(canon, dyedWaitQID, reqID)
				if uncertainAdmit {
					enqueueUncertainRelease(dyedWaitQID)
				}
				return AdmitResult{}, perr
			}

		case <-waitTimer.C:
			luaRes, err := execAdmit(0, false)
			if err == nil && luaRes.hasDiag {
				lastRes = luaRes
			}
			if err == nil && (luaRes.status == "admitted" || luaRes.status == "passthrough") {
				waitedMs := time.Since(enqueuedAt).Milliseconds()
				ctr.observeWait(waitedMs)
				ctr.incAdmitted()
				dq := luaRes.dyedQID
				if dq <= 0 {
					dq = dyedWaitQID
				}
				s.triggerChainWakeup(canon, luaRes)
				path := "queued_admit"
				if luaRes.status == "passthrough" {
					path = "passthrough"
				}
				mult := effectiveBillingMultiplier(ActionAdmitted, false, path, q)
				diag := luaRes.toDiag(ModeEnforce, "l2_model", path, keyWaitMs+waitedMs, initialRank, q, "")
				diag.BillingMultiplier = mult
				return AdmitResult{
					Action:            ActionAdmitted,
					Release:           buildModelRelease(dq, luaRes.status == "passthrough"),
					Effective:         eff,
					QueueID:           dq,
					MaxWaitS:          q.MaxWaitSeconds,
					BillingMultiplier: mult,
					Diag:              diag,
				}, nil
			}
			if err == nil && luaRes.status == "zero_capacity" {
				s.cancelWait(canon, dyedWaitQID, reqID)
				if uncertainAdmit {
					enqueueUncertainRelease(dyedWaitQID)
				}
				totalWait := keyWaitMs + time.Since(enqueuedAt).Milliseconds()
				if canOverflowFallback(q, req) || req.AllowZeroCapacityFallback {
					ctr.incOverflow()
					mult := effectiveBillingMultiplier(ActionOverflowFallback, false, "overflow_fallback", q)
					diag := luaRes.toDiag(ModeEnforce, "l2_model", "overflow_fallback", totalWait, initialRank, q, "")
					diag.BillingMultiplier = mult
					return AdmitResult{
						Action:            ActionOverflowFallback,
						Release:           func() { hb.Stop(); keyRelease() },
						Effective:         eff,
						QueueID:           targetQID,
						MaxWaitS:          q.MaxWaitSeconds,
						BillingMultiplier: mult,
						Diag:              diag,
					}, nil
				}
				ctr.incNoCapacityRejected()
				ctr.incRejected()
				return AdmitResult{}, &AdmitError{
					Kind:       ErrKindNoCapacity,
					Message:    "qos concurrency limit exceeded: no healthy capacity for model " + canon,
					RetryAfter: 1,
					Effective:  eff,
					MaxWaitS:   q.MaxWaitSeconds,
					Diag:       luaRes.toDiag(ModeEnforce, "l2_model", "rejected_zero_capacity", totalWait, initialRank, q, string(ErrKindNoCapacity)),
				}
			}
			if err != nil {
				uncertainAdmit = true
			}
			s.cancelWait(canon, dyedWaitQID, reqID)
			if uncertainAdmit {
				enqueueUncertainRelease(dyedWaitQID)
			}
			totalWait := keyWaitMs + time.Since(enqueuedAt).Milliseconds()
			ctr.incTimeout()
			if canOverflowFallback(q, req) {
				ctr.incOverflow()
				mult := effectiveBillingMultiplier(ActionOverflowFallback, false, "overflow_fallback", q)
				diag := lastRes.toDiag(ModeEnforce, "l2_model", "overflow_fallback", totalWait, initialRank, q, "")
				diag.BillingMultiplier = mult
				return AdmitResult{
					Action:            ActionOverflowFallback,
					Release:           func() { hb.Stop(); keyRelease() },
					Effective:         eff,
					QueueID:           targetQID,
					MaxWaitS:          q.MaxWaitSeconds,
					BillingMultiplier: mult,
					Diag:              diag,
				}, nil
			}
			ctr.incTimeoutRejected()
			ctr.incRejected()
			return AdmitResult{}, &AdmitError{
				Kind:       ErrKindQueueTimeout,
				Message:    "qos concurrency limit exceeded: queue wait timeout",
				RetryAfter: 1,
				Effective:  eff,
				MaxWaitS:   q.MaxWaitSeconds,
				Diag:       lastRes.toDiag(ModeEnforce, "l2_model", "rejected_timeout", totalWait, initialRank, q, string(ErrKindQueueTimeout)),
			}

		case <-wakeCh:
			if done, res, rerr := tryPollAdmit("admit_wakeup"); done {
				return res, rerr
			}

		case <-pollTimer.C:
			if done, res, rerr := tryPollAdmit("admit_poll"); done {
				return res, rerr
			}
			pollTimer.Reset(nextModelPollDelay(curRank))
		}
	}
}

type leaseHeartbeat struct {
	svc      *Service
	apiKeyID int64
	userKey  string
	reqID    string

	mu       sync.Mutex
	model    string
	dyedQID  int64
	hasModel bool

	stopOnce sync.Once
	cancel   context.CancelFunc
	wg       sync.WaitGroup
}

func (s *Service) startLeaseHeartbeat(apiKeyID int64, userKey, reqID string) *leaseHeartbeat {
	ctx, cancel := context.WithCancel(context.Background())
	hb := &leaseHeartbeat{
		svc:      s,
		apiKeyID: apiKeyID,
		userKey:  userKey,
		reqID:    reqID,
		cancel:   cancel,
	}
	if s.hot == nil || s.opt.HeartbeatInterval <= 0 {
		return hb
	}
	hb.wg.Add(1)
	go hb.run(ctx)
	return hb
}

func (hb *leaseHeartbeat) AttachModel(model string, dyedQID int64) {
	hb.mu.Lock()
	hb.model = canonicalModelKeyPart(model)
	hb.dyedQID = dyedQID
	hb.hasModel = true
	hb.mu.Unlock()
}

func (hb *leaseHeartbeat) Stop() {
	if hb == nil {
		return
	}
	hb.stopOnce.Do(func() {
		if hb.cancel != nil {
			hb.cancel()
		}
		hb.wg.Wait()
	})
}

func (hb *leaseHeartbeat) run(ctx context.Context) {
	defer hb.wg.Done()
	ticker := time.NewTicker(hb.svc.opt.HeartbeatInterval)
	defer ticker.Stop()
	ttlSec := int(hb.svc.opt.LeaseTTL.Seconds())
	if ttlSec < 1 {
		ttlSec = 60
	}
	ttlMs := hb.svc.opt.LeaseTTL.Milliseconds()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			if hb.apiKeyID > 0 {
				rctx, cancel := context.WithTimeout(ctx, hb.svc.opt.AdmitTimeout)
				_ = renewKeySlotScript.Run(rctx, hb.svc.hot, []string{apiKeySlotKey(hb.apiKeyID)}, ttlSec, hb.reqID).Err()
				cancel()
			}
			if hb.userKey != "" {
				rctx, cancel := context.WithTimeout(ctx, hb.svc.opt.AdmitTimeout)
				_ = renewKeySlotScript.Run(rctx, hb.svc.hot, []string{hb.userKey}, ttlSec, hb.reqID).Err()
				cancel()
			}
			hb.mu.Lock()
			hasM, model, dyedQID := hb.hasModel, hb.model, hb.dyedQID
			hb.mu.Unlock()
			if hasM && dyedQID > 0 {
				rctx, cancel := context.WithTimeout(ctx, hb.svc.opt.AdmitTimeout)
				_ = renewSlotScript.Run(rctx, hb.svc.hot,
					[]string{inflightKey(model), queueInflightKey(model, dyedQID)},
					strconv.FormatInt(dyedQID, 10)+":"+hb.reqID, hb.reqID, ttlMs,
				).Err()
				cancel()
			}
		}
	}
}

type modelLiveCounts struct {
	totalInflight int64
	byQ           map[int64][2]int64
}

// SweepExpiredWaiters scans front queue wait entries and removes expired ghost waiters.
func (s *Service) SweepExpiredWaiters(ctx context.Context, model string, qids []int64) int64 {
	if s == nil || s.hot == nil || len(qids) == 0 {
		return 0
	}
	canon := canonicalModelKeyPart(model)
	keys := make([]string, 0, 1+len(qids))
	keys = append(keys, waitExpKey(canon))
	for _, qid := range qids {
		if qid > 0 {
			keys = append(keys, queueWaitKey(canon, qid))
		}
	}
	if len(keys) <= 1 {
		return 0
	}
	t := s.opt.AdmitTimeout
	if t < 200*time.Millisecond {
		t = 200 * time.Millisecond
	}
	if t > 500*time.Millisecond {
		t = 500 * time.Millisecond
	}
	rctx, cancel := context.WithTimeout(ctx, t)
	defer cancel()
	removed, err := sweepExpiredWaitersScript.Run(rctx, s.hot, keys, 256).Int64()
	if err != nil {
		return 0
	}
	return removed
}

// RedisLiveCountsBatch collects inflight and wait ZSET counts across all models in one Redis pipeline.
func (s *Service) RedisLiveCountsBatch(ctx context.Context, models []string, qids []int64) map[string]modelLiveCounts {
	out := make(map[string]modelLiveCounts, len(models))
	if len(models) == 0 {
		return out
	}
	if s == nil || s.hot == nil {
		for _, m := range models {
			out[canonicalModelKeyPart(m)] = modelLiveCounts{byQ: make(map[int64][2]int64, len(qids))}
		}
		return out
	}
	nowMs := s.opt.Now().UnixMilli()
	if rt, err := s.hot.Time(ctx).Result(); err == nil && !rt.IsZero() {
		nowMs = rt.UnixMilli()
	}
	minScore := "(" + strconv.FormatInt(nowMs, 10)
	pipe := s.hot.Pipeline()
	type qCmds struct {
		inf  *redis.IntCmd
		wait *redis.IntCmd
	}
	type modelCmds struct {
		tot *redis.IntCmd
		byQ map[int64]qCmds
	}
	cmds := make(map[string]modelCmds, len(models))
	for _, m := range models {
		canon := canonicalModelKeyPart(m)
		if _, exists := cmds[canon]; exists {
			continue
		}
		qc := make(map[int64]qCmds, len(qids))
		totCmd := pipe.ZCount(ctx, inflightKey(canon), minScore, "+inf")
		for _, qid := range qids {
			qc[qid] = qCmds{
				inf:  pipe.ZCount(ctx, queueInflightKey(canon, qid), minScore, "+inf"),
				wait: pipe.ZCard(ctx, queueWaitKey(canon, qid)),
			}
		}
		cmds[canon] = modelCmds{tot: totCmd, byQ: qc}
	}
	_, _ = pipe.Exec(ctx)
	for canon, mc := range cmds {
		var tot int64
		if v, err := mc.tot.Result(); err == nil {
			tot = v
		}
		byQ := make(map[int64][2]int64, len(qids))
		for qid, qc := range mc.byQ {
			var infV, waitV int64
			if v, err := qc.inf.Result(); err == nil {
				infV = v
			}
			if v, err := qc.wait.Result(); err == nil {
				waitV = v
			}
			byQ[qid] = [2]int64{infV, waitV}
		}
		out[canon] = modelLiveCounts{totalInflight: tot, byQ: byQ}
	}
	return out
}

// RedisLiveCounts returns a read-only count helper used in unit tests and metrics.
func (s *Service) RedisLiveCounts(ctx context.Context, model string, qids []int64) (totalInflight int64, byQ map[int64][2]int64) {
	canon := canonicalModelKeyPart(model)
	batch := s.RedisLiveCountsBatch(ctx, []string{canon}, qids)
	if res, ok := batch[canon]; ok {
		_ = strings.Builder{}
		_ = atomic.Bool{}
		return res.totalInflight, res.byQ
	}
	return 0, make(map[int64][2]int64, len(qids))
}
