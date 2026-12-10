package qos

import (
	"context"
	"errors"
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
	ErrKindQueueTimeout AdmitErrorKind = "timeout"
	ErrKindQueueFull    AdmitErrorKind = "queue_full"
	ErrKindNoCapacity   AdmitErrorKind = "no_capacity"
)

// AdmitError represents an intentional QoS rejection (never returned on Fail-Open).
type AdmitError struct {
	Kind       AdmitErrorKind
	Message    string
	RetryAfter int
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
	Action    AdmitAction
	Degraded  bool
	Release   func()
	Effective EffectiveContext
	QueueID   int64
	MaxWaitS  int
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
	if mode == ModeOff {
		return AdmitResult{Action: ActionLegacy, Effective: eff, QueueID: eff.QueueID}, nil
	}

	// Shadow mode: execute read-only QoS Lua check for metrics, then hand back to legacy.
	if mode == ModeShadow {
		s.evaluateShadow(ctx, snap, eff, q, req)
		return AdmitResult{Action: ActionLegacy, Effective: eff, QueueID: eff.QueueID}, nil
	}

	// Empty model code (e.g. non-model management/probe endpoint): keep legacy behavior.
	canonModel := canonicalModelKeyPart(req.ModelCode)
	if canonModel == "" {
		return AdmitResult{Action: ActionLegacy, Effective: eff, QueueID: eff.QueueID}, nil
	}

	maxWaitS := 10
	if q != nil && q.MaxWaitSeconds > 0 {
		maxWaitS = q.MaxWaitSeconds
	}
	reqID := s.nextRequestID()
	deadline := time.Now().Add(time.Duration(maxWaitS) * time.Second)

	var pingMu sync.Mutex
	var nextPingIn time.Duration
	if req.IsStream && maxWaitS > 12 && req.OnStreamPing != nil {
		nextPingIn = StreamPingDelay
	}
	maybePing := func() error {
		if !req.IsStream || maxWaitS <= 12 || req.OnStreamPing == nil {
			return nil
		}
		pingMu.Lock()
		defer pingMu.Unlock()
		return req.OnStreamPing()
	}

	// Level 1: API key concurrency lease + per_key_max enforcement.
	keyRelease, ok, keyDegraded, err := s.acquireKeySlot(ctx, req.APIKeyID, eff.PerKeyMax, reqID, req.NonBlocking, deadline, nextPingIn, maybePing)
	if err != nil {
		if ctx != nil && ctx.Err() != nil {
			return AdmitResult{}, ctx.Err()
		}
		// Timeout or wait queue full waiting for own per_key_max: reject with 429 (do not overflow external paid fallback for runaway key).
		if q != nil {
			ctr := s.metrics.counter(canonModel, q.ID)
			var ae *AdmitError
			if errors.As(err, &ae) && ae != nil && ae.Kind == ErrKindQueueFull {
				ctr.queueFull.Add(1)
			} else {
				ctr.timeout.Add(1)
				ctr.timeoutRejected.Add(1)
			}
			ctr.rejected.Add(1)
		}
		return AdmitResult{}, err
	}
	if !ok {
		// Non-blocking busy on per_key_max.
		if q != nil {
			ctr := s.metrics.counter(canonModel, q.ID)
			ctr.busyRejected.Add(1)
			ctr.rejected.Add(1)
		}
		return AdmitResult{}, &AdmitError{
			Kind:       ErrKindQueueTimeout,
			Message:    "qos concurrency limit exceeded: per-key concurrency limit reached",
			RetryAfter: 1,
		}
	}

	// Ensure Level 1 API-key lease stays alive while waiting in Level 2 and during execution.
	hb := s.startLeaseHeartbeat(req.APIKeyID, reqID)

	// Unmanaged or non-published model: Level 1 protects per_key_max and model pool passes through.
	ms := snap.Model(canonModel)
	if !ms.isPublished() || q == nil {
		rel := func() {
			hb.Stop()
			keyRelease()
		}
		return AdmitResult{Action: ActionAdmitted, Degraded: keyDegraded, Release: rel, Effective: eff, QueueID: eff.QueueID, MaxWaitS: maxWaitS}, nil
	}

	// Level 2: Model queue admission.
	res, err := s.admitModel(ctx, snap, ms, q, eff, req, reqID, deadline, maybePing, keyRelease, hb)
	if err != nil {
		hb.Stop()
		keyRelease()
		return AdmitResult{}, err
	}
	if keyDegraded && res.Action == ActionAdmitted {
		res.Degraded = true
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

func (s *Service) evaluateShadow(ctx context.Context, snap *Snapshot, eff EffectiveContext, q *Queue, req AdmitRequest) {
	if s.hot == nil || q == nil {
		return
	}
	canonModel := canonicalModelKeyPart(req.ModelCode)
	ms := snap.Model(canonModel)
	if !ms.isPublished() {
		return
	}
	ctr := s.metrics.counter(canonModel, q.ID)
	ctr.shadowTotal.Add(1)

	if eff.PerKeyMax > 0 && req.APIKeyID > 0 {
		rctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), s.opt.AdmitTimeout)
		okInt, err := acquireKeySlotScript.Run(rctx, s.hot, []string{apiKeySlotKey(req.APIKeyID)},
			eff.PerKeyMax, int(s.opt.LeaseTTL.Seconds()), "shadow", 1).Int()
		cancel()
		if err == nil && okInt == 0 {
			ctr.shadowWouldBlock.Add(1)
			return
		}
	}

	reqID := s.nextRequestID()
	status, _, err := s.runAdmitLua(ctx, canonModel, q.ID, reqID, AgeDelayMs(q.MaxWaitSeconds, eff.IsVIP), int64(q.MaxWaitSeconds)*1000+2000, 2)
	if err != nil {
		return
	}
	if status == "need_sync" {
		if _, serr := s.SyncModelMeta(ctx, canonModel); serr == nil {
			status, _, err = s.runAdmitLua(ctx, canonModel, q.ID, reqID, AgeDelayMs(q.MaxWaitSeconds, eff.IsVIP), int64(q.MaxWaitSeconds)*1000+2000, 2)
		}
	}
	if err != nil {
		return
	}
	switch status {
	case "shadow_would_wait", "shadow_queue_full", "shadow_zero_capacity":
		ctr.shadowWouldBlock.Add(1)
	}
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
	nonBlocking bool,
	deadline time.Time,
	pingDelay time.Duration,
	maybePing func() error,
) (release func(), ok bool, degraded bool, err error) {
	if apiKeyID <= 0 {
		return func() {}, true, false, nil
	}
	if s.hot == nil {
		return func() {}, true, true, nil
	}
	ttlSec := int(s.opt.LeaseTTL.Seconds())
	if ttlSec < 1 {
		ttlSec = 60
	}
	tryOnce := func() (bool, error) {
		rctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), s.opt.AdmitTimeout)
		defer cancel()
		v, err := acquireKeySlotScript.Run(rctx, s.hot, []string{apiKeySlotKey(apiKeyID)},
			perKeyMax, ttlSec, reqID, 0).Int()
		if err != nil {
			return false, err
		}
		return v == 1, nil
	}

	relFn := func() {
		rctx, cancel := context.WithTimeout(context.Background(), s.opt.AdmitTimeout)
		removed, err := releaseKeySlotScript.Run(rctx, s.hot, []string{apiKeySlotKey(apiKeyID)}, reqID).Int64()
		if err != nil {
			s.enqueueCleanup(cleanupTask{kind: cleanupReleaseKey, apiKeyID: apiKeyID, reqID: reqID})
		} else if removed > 0 {
			s.wakeup.PublishKeyWakeup(rctx, apiKeyID)
		}
		cancel()
	}
	uncertainKeyRelFn := func() {
		s.enqueueCleanup(cleanupTask{kind: cleanupReleaseKey, apiKeyID: apiKeyID, reqID: reqID})
	}

	acquired, err := tryOnce()
	if err != nil {
		s.warnFailOpen("acquire_key_slot", strconv.FormatInt(apiKeyID, 10), err)
		return uncertainKeyRelFn, true, true, nil
	}
	if acquired {
		return relFn, true, false, nil
	}
	if nonBlocking {
		return nil, false, false, nil
	}

	keyWaitCap := 2 * perKeyMax
	if keyWaitCap < 16 {
		keyWaitCap = 16
	}
	keyWakeCh, keyUnreg, regOK := s.wakeup.RegisterKey(apiKeyID, keyWaitCap)
	if !regOK {
		return nil, false, false, &AdmitError{
			Kind:       ErrKindQueueFull,
			Message:    "qos concurrency limit exceeded: per-key wait queue is full",
			RetryAfter: 1,
		}
	}
	defer keyUnreg()

	rem := time.Until(deadline)
	if rem <= 0 {
		return nil, false, false, &AdmitError{
			Kind:       ErrKindQueueTimeout,
			Message:    "qos concurrency limit exceeded: per-key concurrency wait timeout",
			RetryAfter: 1,
		}
	}
	waitTimer := time.NewTimer(rem)
	defer waitTimer.Stop()
	pollDelay := 50 * time.Millisecond
	pollTimer := time.NewTimer(jitterDuration(pollDelay))
	defer pollTimer.Stop()

	var pingCh <-chan time.Time
	var pingTicker *time.Ticker
	if pingDelay > 0 {
		pingTicker = time.NewTicker(pingDelay)
		defer pingTicker.Stop()
		pingCh = pingTicker.C
	}

	for {
		select {
		case <-ctx.Done():
			return nil, false, false, ctx.Err()
		case <-pingCh:
			if perr := maybePing(); perr != nil {
				return nil, false, false, perr
			}
		case <-waitTimer.C:
			return nil, false, false, &AdmitError{
				Kind:       ErrKindQueueTimeout,
				Message:    "qos concurrency limit exceeded: per-key concurrency wait timeout",
				RetryAfter: 1,
			}
		case <-keyWakeCh:
			acquired, err := tryOnce()
			if err != nil {
				s.warnFailOpen("acquire_key_slot_wakeup", strconv.FormatInt(apiKeyID, 10), err)
				return uncertainKeyRelFn, true, true, nil
			}
			if acquired {
				return relFn, true, false, nil
			}
		case <-pollTimer.C:
			acquired, err := tryOnce()
			if err != nil {
				s.warnFailOpen("acquire_key_slot_wait", strconv.FormatInt(apiKeyID, 10), err)
				return uncertainKeyRelFn, true, true, nil
			}
			if acquired {
				return relFn, true, false, nil
			}
			pollDelay *= 2
			if pollDelay > 300*time.Millisecond {
				pollDelay = 300 * time.Millisecond
			}
			pollTimer.Reset(jitterDuration(pollDelay))
		}
	}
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
	case "admitted", "passthrough":
		if len(raw) >= 2 {
			out.dyedQID, _ = strconv.ParseInt(raw[1], 10, 64)
		}
		if len(raw) >= 3 {
			out.wakeHint, _ = strconv.Atoi(raw[2])
		}
		if len(raw) >= 4 {
			out.totalWaitAfter, _ = strconv.Atoi(raw[3])
		}
	case "enqueued":
		if len(raw) >= 3 {
			if r, perr := strconv.Atoi(raw[2]); perr == nil {
				out.rank = r
			}
		}
	case "wait":
		if len(raw) >= 2 {
			if r, perr := strconv.Atoi(raw[1]); perr == nil {
				out.rank = r
			}
		}
	}
	return out, nil
}

func (s *Service) runAdmitLua(ctx context.Context, model string, targetQID int64, reqID string, ageDelayMs, waitExpOffsetMs int64, mode int) (status string, dyedQID int64, err error) {
	res, err := s.runAdmitLuaEx(ctx, model, targetQID, reqID, ageDelayMs, waitExpOffsetMs, mode)
	if err != nil {
		return "", 0, err
	}
	return res.status, res.dyedQID, nil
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
)

type cleanupTask struct {
	kind     cleanupKind
	model    string
	qid      int64
	apiKeyID int64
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
		removed, err := releaseKeySlotScript.Run(ctx, s.hot, []string{apiKeySlotKey(task.apiKeyID)}, task.reqID).Int64()
		if err != nil {
			return false
		}
		if removed > 0 {
			s.wakeup.PublishKeyWakeup(ctx, task.apiKeyID)
		}
		return true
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
) (AdmitResult, error) {
	if s.hot == nil {
		rel := func() {
			hb.Stop()
			keyRelease()
		}
		return AdmitResult{Action: ActionAdmitted, Degraded: true, Release: rel, Effective: eff, QueueID: q.ID, MaxWaitS: q.MaxWaitSeconds}, nil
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

	execAdmit := func(m int) (admitLuaRes, error) {
		res, err := s.runAdmitLuaEx(ctx, canon, targetQID, reqID, ageDelayMs, waitExpOffsetMs, m)
		if err == nil && res.status == "need_sync" {
			if _, serr := s.SyncModelMeta(ctx, canon); serr == nil {
				// Reload target queue if it was just disabled/reassigned in snapshot.
				curSnap := s.Snapshot()
				curEff := curSnap.ResolveEffectiveContext(req.NativeUserID, req.APIKeyID, req.DefaultPolicyID)
				if curQ := curSnap.Queues[curEff.QueueID]; curQ != nil && curQ.ID != targetQID && m == 1 {
					targetQID = curQ.ID
					q = curQ
					eff = curEff
					ageDelayMs = AgeDelayMs(q.MaxWaitSeconds, eff.IsVIP)
					waitExpOffsetMs = s.waitLivenessMs()
					ctr = s.metrics.counter(canon, targetQID)
				}
				res, err = s.runAdmitLuaEx(ctx, canon, targetQID, reqID, ageDelayMs, waitExpOffsetMs, m)
			}
		}
		return res, err
	}

	enqueueUncertainRelease := func(qid int64) {
		if qid > 0 {
			s.enqueueCleanup(cleanupTask{kind: cleanupReleaseModel, model: canon, qid: qid, reqID: reqID})
		}
	}

	initRes, err := execAdmit(mode)
	if err != nil {
		s.warnFailOpen("admit_model", canon, err)
		rel := func() {
			hb.Stop()
			enqueueUncertainRelease(targetQID)
			keyRelease()
		}
		return AdmitResult{Action: ActionAdmitted, Degraded: true, Release: rel, Effective: eff, QueueID: targetQID, MaxWaitS: q.MaxWaitSeconds}, nil
	}

	switch initRes.status {
	case "admitted", "passthrough":
		ctr.admitted.Add(1)
		dq := initRes.dyedQID
		if dq <= 0 {
			dq = targetQID
		}
		s.triggerChainWakeup(canon, initRes)
		return AdmitResult{
			Action:    ActionAdmitted,
			Release:   buildModelRelease(dq, initRes.status == "passthrough"),
			Effective: eff,
			QueueID:   targetQID,
			MaxWaitS:  q.MaxWaitSeconds,
		}, nil
	case "zero_capacity":
		if canOverflowFallback(q, req) || req.AllowZeroCapacityFallback {
			ctr.overflow.Add(1)
			return AdmitResult{
				Action:    ActionOverflowFallback,
				Release:   func() { hb.Stop(); keyRelease() },
				Effective: eff,
				QueueID:   targetQID,
				MaxWaitS:  q.MaxWaitSeconds,
			}, nil
		}
		ctr.noCapacityRejected.Add(1)
		ctr.rejected.Add(1)
		return AdmitResult{}, &AdmitError{
			Kind:       ErrKindNoCapacity,
			Message:    "qos concurrency limit exceeded: no healthy capacity for model " + canon,
			RetryAfter: 1,
		}
	case "queue_full":
		if canOverflowFallback(q, req) {
			ctr.overflow.Add(1)
			return AdmitResult{
				Action:    ActionOverflowFallback,
				Release:   func() { hb.Stop(); keyRelease() },
				Effective: eff,
				QueueID:   targetQID,
				MaxWaitS:  q.MaxWaitSeconds,
			}, nil
		}
		ctr.queueFull.Add(1)
		ctr.rejected.Add(1)
		return AdmitResult{}, &AdmitError{
			Kind:       ErrKindQueueFull,
			Message:    "qos concurrency limit exceeded: wait queue is full",
			RetryAfter: 1,
		}
	case "wait":
		// NonBlocking returned "wait" without enqueueing
		if canOverflowFallback(q, req) {
			ctr.overflow.Add(1)
			return AdmitResult{
				Action:    ActionOverflowFallback,
				Release:   func() { hb.Stop(); keyRelease() },
				Effective: eff,
				QueueID:   targetQID,
				MaxWaitS:  q.MaxWaitSeconds,
			}, nil
		}
		ctr.busyRejected.Add(1)
		ctr.rejected.Add(1)
		return AdmitResult{}, &AdmitError{
			Kind:       ErrKindQueueTimeout,
			Message:    "qos concurrency limit exceeded: model concurrency busy",
			RetryAfter: 1,
		}
	case "enqueued":
		// Continue to wait loop below
	default:
		// Unexpected need_sync / unknown status: fail-open rather than stalling traffic
		rel := func() {
			hb.Stop()
			keyRelease()
		}
		return AdmitResult{Action: ActionAdmitted, Degraded: true, Release: rel, Effective: eff, QueueID: targetQID, MaxWaitS: q.MaxWaitSeconds}, nil
	}

	enqueuedAt := time.Now()
	ctr.enqueued.Add(1)
	dyedWaitQID := targetQID
	wakeCh, unreg := s.wakeup.Register(canon, dyedWaitQID, enqueuedAt.UnixMilli()+ageDelayMs)
	defer unreg()

	rem := time.Until(deadline)
	if rem <= 0 {
		s.cancelWait(canon, dyedWaitQID, reqID)
		ctr.timeout.Add(1)
		if canOverflowFallback(q, req) {
			ctr.overflow.Add(1)
			return AdmitResult{
				Action:    ActionOverflowFallback,
				Release:   func() { hb.Stop(); keyRelease() },
				Effective: eff,
				QueueID:   targetQID,
				MaxWaitS:  q.MaxWaitSeconds,
			}, nil
		}
		ctr.timeoutRejected.Add(1)
		ctr.rejected.Add(1)
		return AdmitResult{}, &AdmitError{
			Kind:       ErrKindQueueTimeout,
			Message:    "qos concurrency limit exceeded: queue wait timeout",
			RetryAfter: 1,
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
		luaRes, aerr := execAdmit(0)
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
			return true, AdmitResult{Action: ActionAdmitted, Degraded: true, Release: rel, Effective: eff, QueueID: targetQID, MaxWaitS: q.MaxWaitSeconds}, nil
		}
		consecErrs = 0
		if luaRes.status == "wait" && luaRes.rank >= 0 {
			curRank = luaRes.rank
		}
		if luaRes.status == "admitted" || luaRes.status == "passthrough" {
			ctr.observeWait(time.Since(enqueuedAt).Milliseconds())
			ctr.admitted.Add(1)
			dq := luaRes.dyedQID
			if dq <= 0 {
				dq = dyedWaitQID
			}
			s.triggerChainWakeup(canon, luaRes)
			return true, AdmitResult{
				Action:    ActionAdmitted,
				Release:   buildModelRelease(dq, luaRes.status == "passthrough"),
				Effective: eff,
				QueueID:   dq,
				MaxWaitS:  q.MaxWaitSeconds,
			}, nil
		}
		if luaRes.status == "zero_capacity" {
			s.cancelWait(canon, dyedWaitQID, reqID)
			if uncertainAdmit {
				enqueueUncertainRelease(dyedWaitQID)
			}
			if canOverflowFallback(q, req) || req.AllowZeroCapacityFallback {
				ctr.overflow.Add(1)
				return true, AdmitResult{
					Action:    ActionOverflowFallback,
					Release:   func() { hb.Stop(); keyRelease() },
					Effective: eff,
					QueueID:   targetQID,
					MaxWaitS:  q.MaxWaitSeconds,
				}, nil
			}
			ctr.noCapacityRejected.Add(1)
			ctr.rejected.Add(1)
			return true, AdmitResult{}, &AdmitError{
				Kind:       ErrKindNoCapacity,
				Message:    "qos concurrency limit exceeded: no healthy capacity for model " + canon,
				RetryAfter: 1,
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
			luaRes, err := execAdmit(0)
			if err == nil && (luaRes.status == "admitted" || luaRes.status == "passthrough") {
				ctr.observeWait(time.Since(enqueuedAt).Milliseconds())
				ctr.admitted.Add(1)
				dq := luaRes.dyedQID
				if dq <= 0 {
					dq = dyedWaitQID
				}
				s.triggerChainWakeup(canon, luaRes)
				return AdmitResult{
					Action:    ActionAdmitted,
					Release:   buildModelRelease(dq, luaRes.status == "passthrough"),
					Effective: eff,
					QueueID:   dq,
					MaxWaitS:  q.MaxWaitSeconds,
				}, nil
			}
			if err != nil {
				uncertainAdmit = true
			}
			s.cancelWait(canon, dyedWaitQID, reqID)
			if uncertainAdmit {
				enqueueUncertainRelease(dyedWaitQID)
			}
			ctr.timeout.Add(1)
			if canOverflowFallback(q, req) {
				ctr.overflow.Add(1)
				return AdmitResult{
					Action:    ActionOverflowFallback,
					Release:   func() { hb.Stop(); keyRelease() },
					Effective: eff,
					QueueID:   targetQID,
					MaxWaitS:  q.MaxWaitSeconds,
				}, nil
			}
			ctr.timeoutRejected.Add(1)
			ctr.rejected.Add(1)
			return AdmitResult{}, &AdmitError{
				Kind:       ErrKindQueueTimeout,
				Message:    "qos concurrency limit exceeded: queue wait timeout",
				RetryAfter: 1,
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
	reqID    string

	mu       sync.Mutex
	model    string
	dyedQID  int64
	hasModel bool

	stopOnce sync.Once
	cancel   context.CancelFunc
	wg       sync.WaitGroup
}

func (s *Service) startLeaseHeartbeat(apiKeyID int64, reqID string) *leaseHeartbeat {
	ctx, cancel := context.WithCancel(context.Background())
	hb := &leaseHeartbeat{
		svc:      s,
		apiKeyID: apiKeyID,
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
	nowMs := time.Now().UnixMilli()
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
