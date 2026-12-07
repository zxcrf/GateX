package qos

import (
	"context"
	"fmt"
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
	keyRelease, ok, err := s.acquireKeySlot(ctx, req.APIKeyID, eff.PerKeyMax, reqID, req.NonBlocking, deadline, nextPingIn, maybePing)
	if err != nil {
		if ctx != nil && ctx.Err() != nil {
			return AdmitResult{}, ctx.Err()
		}
		// Timeout waiting for own per_key_max: reject with 429 (do not overflow external paid fallback for runaway key).
		if q != nil {
			s.metrics.counter(canonModel, q.ID).timeout.Add(1)
			s.metrics.counter(canonModel, q.ID).rejected.Add(1)
		}
		return AdmitResult{}, err
	}
	if !ok {
		// Non-blocking busy on per_key_max.
		if q != nil {
			s.metrics.counter(canonModel, q.ID).rejected.Add(1)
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
		return AdmitResult{Action: ActionAdmitted, Release: rel, Effective: eff, QueueID: eff.QueueID, MaxWaitS: maxWaitS}, nil
	}

	// Level 2: Model queue admission.
	res, err := s.admitModel(ctx, snap, ms, q, eff, req, reqID, deadline, maybePing, keyRelease, hb)
	if err != nil {
		hb.Stop()
		keyRelease()
		return AdmitResult{}, err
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

func (s *Service) acquireKeySlot(
	ctx context.Context,
	apiKeyID int64,
	perKeyMax int,
	reqID string,
	nonBlocking bool,
	deadline time.Time,
	pingDelay time.Duration,
	maybePing func() error,
) (release func(), ok bool, err error) {
	if s.hot == nil || apiKeyID <= 0 {
		return func() {}, true, nil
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
		defer cancel()
		_ = releaseKeySlotScript.Run(rctx, s.hot, []string{apiKeySlotKey(apiKeyID)}, reqID).Err()
	}

	acquired, err := tryOnce()
	if err != nil {
		s.warnFailOpen("acquire_key_slot", strconv.FormatInt(apiKeyID, 10), err)
		return func() {}, true, nil
	}
	if acquired {
		return relFn, true, nil
	}
	if nonBlocking {
		return nil, false, nil
	}

	rem := time.Until(deadline)
	if rem <= 0 {
		return nil, false, &AdmitError{
			Kind:       ErrKindQueueTimeout,
			Message:    "qos concurrency limit exceeded: per-key concurrency wait timeout",
			RetryAfter: 1,
		}
	}
	waitTimer := time.NewTimer(rem)
	defer waitTimer.Stop()
	pollTicker := time.NewTicker(40 * time.Millisecond)
	defer pollTicker.Stop()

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
			return nil, false, ctx.Err()
		case <-pingCh:
			if perr := maybePing(); perr != nil {
				return nil, false, perr
			}
		case <-waitTimer.C:
			return nil, false, &AdmitError{
				Kind:       ErrKindQueueTimeout,
				Message:    "qos concurrency limit exceeded: per-key concurrency wait timeout",
				RetryAfter: 1,
			}
		case <-pollTicker.C:
			acquired, err := tryOnce()
			if err != nil {
				s.warnFailOpen("acquire_key_slot_wait", strconv.FormatInt(apiKeyID, 10), err)
				return func() {}, true, nil
			}
			if acquired {
				return relFn, true, nil
			}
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

func (s *Service) runAdmitLua(ctx context.Context, model string, targetQID int64, reqID string, ageDelayMs, waitExpOffsetMs int64, mode int) (status string, dyedQID int64, err error) {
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
		return "", 0, err
	}
	if len(raw) == 0 {
		return "", 0, fmt.Errorf("empty lua reply")
	}
	status = raw[0]
	if len(raw) >= 2 && (status == "admitted" || status == "passthrough") {
		dyedQID, _ = strconv.ParseInt(raw[1], 10, 64)
	}
	return status, dyedQID, nil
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
	if err == nil && len(res) >= 2 {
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
		return AdmitResult{Action: ActionAdmitted, Release: rel, Effective: eff, QueueID: q.ID, MaxWaitS: q.MaxWaitSeconds}, nil
	}

	canon := canonicalModelKeyPart(ms.Code)
	targetQID := q.ID
	ageDelayMs := AgeDelayMs(q.MaxWaitSeconds, eff.IsVIP)
	waitExpOffsetMs := int64(q.MaxWaitSeconds)*1000 + 2000
	ctr := s.metrics.counter(canon, targetQID)

	buildModelRelease := func(dyedQID int64, passthrough bool) func() {
		hb.AttachModel(canon, dyedQID)
		var once sync.Once
		return func() {
			once.Do(func() {
				hb.Stop()
				relCtx, cancel := context.WithTimeout(context.Background(), s.opt.AdmitTimeout)
				_ = releaseSlotScript.Run(relCtx, s.hot,
					[]string{inflightKey(canon), queueInflightKey(canon, dyedQID)},
					strconv.FormatInt(dyedQID, 10)+":"+reqID,
					reqID,
				).Err()
				if !passthrough {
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

	execAdmit := func(m int) (string, int64, error) {
		st, dq, err := s.runAdmitLua(ctx, canon, targetQID, reqID, ageDelayMs, waitExpOffsetMs, m)
		if err == nil && st == "need_sync" {
			if _, serr := s.SyncModelMeta(ctx, canon); serr == nil {
				// Reload target queue if it was just disabled/reassigned in snapshot.
				curSnap := s.Snapshot()
				curEff := curSnap.ResolveEffectiveContext(req.NativeUserID, req.APIKeyID, req.DefaultPolicyID)
				if curQ := curSnap.Queues[curEff.QueueID]; curQ != nil && curQ.ID != targetQID && m == 1 {
					targetQID = curQ.ID
					q = curQ
					eff = curEff
					ageDelayMs = AgeDelayMs(q.MaxWaitSeconds, eff.IsVIP)
					waitExpOffsetMs = int64(q.MaxWaitSeconds)*1000 + 2000
					ctr = s.metrics.counter(canon, targetQID)
				}
				st, dq, err = s.runAdmitLua(ctx, canon, targetQID, reqID, ageDelayMs, waitExpOffsetMs, m)
			}
		}
		return st, dq, err
	}

	st, dq, err := execAdmit(mode)
	if err != nil {
		s.warnFailOpen("admit_model", canon, err)
		rel := func() {
			hb.Stop()
			keyRelease()
		}
		return AdmitResult{Action: ActionAdmitted, Release: rel, Effective: eff, QueueID: targetQID, MaxWaitS: q.MaxWaitSeconds}, nil
	}

	switch st {
	case "admitted", "passthrough":
		ctr.admitted.Add(1)
		if dq <= 0 {
			dq = targetQID
		}
		return AdmitResult{
			Action:    ActionAdmitted,
			Release:   buildModelRelease(dq, st == "passthrough"),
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
		return AdmitResult{Action: ActionAdmitted, Release: rel, Effective: eff, QueueID: targetQID, MaxWaitS: q.MaxWaitSeconds}, nil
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
		ctr.rejected.Add(1)
		return AdmitResult{}, &AdmitError{
			Kind:       ErrKindQueueTimeout,
			Message:    "qos concurrency limit exceeded: queue wait timeout",
			RetryAfter: 1,
		}
	}

	waitTimer := time.NewTimer(rem)
	defer waitTimer.Stop()
	pollTicker := time.NewTicker(s.opt.WakeupPollInterval)
	defer pollTicker.Stop()

	var pingCh <-chan time.Time
	if req.IsStream && q.MaxWaitSeconds > 12 && req.OnStreamPing != nil {
		pt := time.NewTicker(StreamPingDelay)
		defer pt.Stop()
		pingCh = pt.C
	}

	tryPollAdmit := func(op string) (done bool, res AdmitResult, err error) {
		st, dq, aerr := execAdmit(0)
		if aerr != nil {
			s.cancelWait(canon, dyedWaitQID, reqID)
			s.warnFailOpen(op, canon, aerr)
			rel := func() { hb.Stop(); keyRelease() }
			return true, AdmitResult{Action: ActionAdmitted, Release: rel, Effective: eff, QueueID: targetQID, MaxWaitS: q.MaxWaitSeconds}, nil
		}
		if st == "admitted" || st == "passthrough" {
			ctr.observeWait(time.Since(enqueuedAt).Milliseconds())
			ctr.admitted.Add(1)
			if dq <= 0 {
				dq = dyedWaitQID
			}
			return true, AdmitResult{
				Action:    ActionAdmitted,
				Release:   buildModelRelease(dq, st == "passthrough"),
				Effective: eff,
				QueueID:   dq,
				MaxWaitS:  q.MaxWaitSeconds,
			}, nil
		}
		if st == "zero_capacity" {
			s.cancelWait(canon, dyedWaitQID, reqID)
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
			return AdmitResult{}, ctx.Err()

		case <-pingCh:
			if perr := maybePing(); perr != nil {
				s.cancelWait(canon, dyedWaitQID, reqID)
				return AdmitResult{}, perr
			}

		case <-waitTimer.C:
			st, dq, err := execAdmit(0)
			if err == nil && (st == "admitted" || st == "passthrough") {
				ctr.observeWait(time.Since(enqueuedAt).Milliseconds())
				ctr.admitted.Add(1)
				if dq <= 0 {
					dq = dyedWaitQID
				}
				return AdmitResult{
					Action:    ActionAdmitted,
					Release:   buildModelRelease(dq, st == "passthrough"),
					Effective: eff,
					QueueID:   dq,
					MaxWaitS:  q.MaxWaitSeconds,
				}, nil
			}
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

		case <-pollTicker.C:
			if done, res, rerr := tryPollAdmit("admit_poll"); done {
				return res, rerr
			}
		}
	}
}

type leaseHeartbeat struct {
	svc      *Service
	apiKeyID int64
	reqID    string

	mu        sync.Mutex
	model     string
	dyedQID   int64
	hasModel  bool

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

// WaitQueueKey returns a read-only count helper used in unit tests and metrics.
func (s *Service) RedisLiveCounts(ctx context.Context, model string, qids []int64) (totalInflight int64, byQ map[int64][2]int64) {
	byQ = make(map[int64][2]int64, len(qids))
	if s.hot == nil {
		return 0, byQ
	}
	canon := canonicalModelKeyPart(model)
	nowMs := time.Now().UnixMilli()
	minScore := "(" + strconv.FormatInt(nowMs, 10)
	pipe := s.hot.Pipeline()
	totCmd := pipe.ZCount(ctx, inflightKey(canon), minScore, "+inf")
	type qCmds struct {
		inf  *redis.IntCmd
		wait *redis.IntCmd
	}
	cmds := make(map[int64]qCmds, len(qids))
	for _, qid := range qids {
		cmds[qid] = qCmds{
			inf:  pipe.ZCount(ctx, queueInflightKey(canon, qid), minScore, "+inf"),
			wait: pipe.ZCard(ctx, queueWaitKey(canon, qid)),
		}
	}
	_, _ = pipe.Exec(ctx)
	if v, err := totCmd.Result(); err == nil {
		totalInflight = v
	}
	for qid, qc := range cmds {
		var infV, waitV int64
		if v, err := qc.inf.Result(); err == nil {
			infV = v
		}
		if v, err := qc.wait.Result(); err == nil {
			waitV = v
		}
		byQ[qid] = [2]int64{infV, waitV}
	}
	_ = strings.Builder{}
	_ = atomic.Bool{}
	return totalInflight, byQ
}
