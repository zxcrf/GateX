//go:build unit

package guard

// Internal tests for the bypass audit worker: the sampling rule, the excerpt
// rule, the flush counters and the queue's backpressure and lifecycle. The
// lifecycle cases touch no database — the worker is built over a Store with no
// pool, and every path they assert either never flushes or flushes an empty
// batch. The flush cases run over a sqlmock pool, so the statement is asserted
// without a real PostgreSQL.

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/stretchr/testify/require"
)

// ---------------------------------------------------------------------------
// ShouldAudit
// ---------------------------------------------------------------------------

// TestShouldAuditAlwaysRecordsAVerdict: a rate of 0 means "record nothing that
// is clean", so every true below can only come from the verdict itself. That is
// the property the trail depends on: sampling must never hide a request the
// guard acted on.
func TestShouldAuditAlwaysRecordsAVerdict(t *testing.T) {
	p := Policy{AuditSampleRate: 0}
	for _, res := range []EvalResult{
		{FinalAction: ActionBlock, HitCount: 1},
		{FinalAction: ActionMask, HitCount: 1, Masked: true},
		{FinalAction: ActionWarn, HitCount: 1},
		{FinalAction: ActionShadow, HitCount: 1},
		{FinalAction: ActionHardFilter, HitCount: 1},
		{FinalAction: ActionAllow, HitCount: 1},         // a whitelist hit
		{FinalAction: ActionAllow, AttachmentHit: true}, // an attachment hit
	} {
		require.True(t, ShouldAudit(p, res), "%+v must be recorded at rate 0", res)
	}
}

// TestShouldAuditSamplesCleanRequests: only a clean pass is subject to the rate,
// and the two ends of the range are absolute rather than probabilistic.
func TestShouldAuditSamplesCleanRequests(t *testing.T) {
	clean := EvalResult{FinalAction: ActionAllow}

	require.False(t, ShouldAudit(Policy{AuditSampleRate: 0}, clean),
		"rate 0 must record no clean request at all")
	require.True(t, ShouldAudit(Policy{AuditSampleRate: 100}, clean),
		"rate 100 must record every clean request")

	// 1..99 is a real sample: over many draws both outcomes must appear, and the
	// observed rate must sit near the configured one.
	const draws = 2000
	p := Policy{AuditSampleRate: 50}
	kept := 0
	for i := 0; i < draws; i++ {
		if ShouldAudit(p, clean) {
			kept++
		}
	}
	require.NotZero(t, kept, "rate 50 must keep some clean requests")
	require.NotEqual(t, draws, kept, "rate 50 must drop some clean requests")
	require.InDelta(t, draws/2, kept, draws/5, "the observed rate must be near 50%%")
}

// ---------------------------------------------------------------------------
// Backpressure
// ---------------------------------------------------------------------------

// TestAuditWorkerDropsWhenTheQueueIsFull: Enqueue must never block. With a
// queue of one and no consumer, the first event is buffered and the other nine
// are dropped and counted.
func TestAuditWorkerDropsWhenTheQueueIsFull(t *testing.T) {
	w := newAuditWorker(New(nil), RuntimeOptions{AuditQueueSize: 1}, nil)

	for i := 0; i < 10; i++ {
		w.Enqueue(AuditEvent{RequestID: fmt.Sprintf("req-%d", i)})
	}

	queued, dropped, flushed, failed := w.Stats()
	require.Equal(t, int64(1), queued, "one event fits the queue")
	require.Equal(t, int64(9), dropped, "the other nine are dropped, not blocked on")
	require.Zero(t, flushed)
	require.Zero(t, failed)
}

// TestAuditWorkerEnqueueDoesNotBlockOnAFullQueue: the drop above is only correct
// if the call that finds the queue full returns. A blocking send would hang the
// request path — the guard would stall the gateway in order to preserve its own
// log, which is the priority the queue exists to invert.
//
// The assertion is a deadline rather than a stopwatch: a send that blocks has no
// consumer here, so it would never return and the test would hang instead of
// failing. The elapsed time is measured too, and reported.
func TestAuditWorkerEnqueueDoesNotBlockOnAFullQueue(t *testing.T) {
	const capacity = 4
	w := newAuditWorker(New(nil), RuntimeOptions{AuditQueueSize: capacity}, nil)

	// Fill the queue. Nothing drains it: the worker was never started.
	for i := 0; i < capacity; i++ {
		w.Enqueue(AuditEvent{RequestID: fmt.Sprintf("req-fill-%d", i)})
	}

	// The next send is the one that finds the queue full.
	start := time.Now()
	done := make(chan struct{})
	go func() {
		defer close(done)
		w.Enqueue(AuditEvent{RequestID: "req-overflow"})
	}()
	select {
	case <-done:
	case <-time.After(50 * time.Millisecond):
		t.Fatal("Enqueue blocked on a full queue; the request path must never wait for the audit trail")
	}
	elapsed := time.Since(start)
	t.Logf("Enqueue on a full queue returned in %s", elapsed)
	require.Less(t, elapsed, 50*time.Millisecond)

	// A burst of further sends is dropped the same way, and the counters stay
	// consistent: queued never exceeds the capacity, and every refused event is
	// counted as dropped.
	const burst = 1000
	burstStart := time.Now()
	for i := 0; i < burst; i++ {
		w.Enqueue(AuditEvent{RequestID: fmt.Sprintf("req-burst-%d", i)})
	}
	t.Logf("%d further Enqueues on a full queue returned in %s", burst, time.Since(burstStart))

	queued, dropped, flushed, failed := w.Stats()
	require.Equal(t, int64(capacity), queued, "queued counts the accepted events")
	require.LessOrEqual(t, queued, int64(capacity), "queued must never exceed the capacity")
	require.Equal(t, int64(1+burst), dropped, "every refused event is counted")
	require.Zero(t, flushed)
	require.Zero(t, failed)
}

// TestAuditWorkerFlushesAfterDropping: a drop must not poison the worker. The
// events that were accepted still have to reach the database, so the drain that
// Stop runs is exercised here directly — deterministically, without a goroutine
// racing the assertions.
func TestAuditWorkerFlushesAfterDropping(t *testing.T) {
	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })

	w := newAuditWorker(New(db), RuntimeOptions{AuditQueueSize: 2, AuditBatchSize: 100}, nil)

	batch := flushBatch()
	w.Enqueue(batch[0])
	w.Enqueue(batch[1])
	for i := 0; i < 5; i++ {
		w.Enqueue(AuditEvent{RequestID: fmt.Sprintf("req-dropped-%d", i)})
	}

	queued, dropped, _, _ := w.Stats()
	require.Equal(t, int64(2), queued)
	require.Equal(t, int64(5), dropped)

	// The two accepted events are still written, in one batch.
	mock.ExpectBegin()
	mock.ExpectExec(`SET LOCAL lock_timeout`).WillReturnResult(sqlmock.NewResult(0, 0))
	mock.ExpectExec(`INSERT INTO gatex_guard_events`).WillReturnResult(sqlmock.NewResult(0, 2))
	mock.ExpectCommit()

	w.drain(context.Background(), nil)

	_, _, flushed, failed := w.Stats()
	require.Equal(t, int64(2), flushed, "a drop must not stop the worker from flushing what it accepted")
	require.Zero(t, failed)
	require.NoError(t, mock.ExpectationsWereMet())
}

// ---------------------------------------------------------------------------
// Lifecycle
// ---------------------------------------------------------------------------

// TestAuditWorkerLifecycleIsIdempotent: Stop on a worker that was never started
// is a no-op, and Start and Stop may each be called twice. A shutdown path that
// panics is worse than one that leaks, so this is asserted rather than assumed.
func TestAuditWorkerLifecycleIsIdempotent(t *testing.T) {
	ctx := context.Background()
	w := newAuditWorker(New(nil), RuntimeOptions{AuditFlushInterval: time.Hour}, nil)

	require.NotPanics(t, func() { w.Stop(ctx) }, "Stop before Start must be a no-op")

	require.NotPanics(t, func() {
		w.Start(ctx)
		w.Start(ctx)
		w.Stop(ctx)
		w.Stop(ctx)
	})

	// Once stopped, the worker refuses events instead of buffering them into a
	// queue nobody drains.
	w.Enqueue(AuditEvent{RequestID: "req-after-stop"})
	_, dropped, _, _ := w.Stats()
	require.Equal(t, int64(1), dropped, "an event after Stop is dropped and counted")
}

// TestAuditWorkerOutlivesTheStartupContext: the composition root passes the
// context of the wiring phase, and that context is cancelled as soon as wiring
// returns. The worker must not follow it — if it did, the loop would exit, set
// stopping, and every later Enqueue would be counted as dropped instead of
// queued. That is the P0 this test pins: a guard whose trail is silently empty.
func TestAuditWorkerOutlivesTheStartupContext(t *testing.T) {
	// An hour, so the loop never flushes: the only thing under test is whether
	// it is still there to accept the event.
	w := newAuditWorker(New(nil), RuntimeOptions{AuditFlushInterval: time.Hour}, nil)

	startupCtx, cancelStartup := context.WithCancel(context.Background())
	w.Start(startupCtx)
	t.Cleanup(func() { w.Stop(context.Background()) })

	cancelStartup()
	// Give the loop time to observe the cancellation: on the buggy code it
	// returns here, which is what makes the assertion below deterministic.
	time.Sleep(100 * time.Millisecond)

	// The action is deliberately invalid, so the final drain of Stop fails
	// validation instead of reaching the nil pool of this Store.
	w.Enqueue(AuditEvent{RequestID: "req-after-startup-cancel"})

	queued, dropped, _, _ := w.Stats()
	require.Zero(t, dropped, "the worker must still be running after the startup context is cancelled")
	require.Equal(t, int64(1), queued, "the event must be queued, not dropped")
}

// ---------------------------------------------------------------------------
// flush
// ---------------------------------------------------------------------------

// newFlushWorker is a worker over a sqlmock pool, for the flush tests.
func newFlushWorker(t *testing.T) (*AuditWorker, sqlmock.Sqlmock) {
	t.Helper()
	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	return newAuditWorker(New(db), RuntimeOptions{}, nil), mock
}

// flushBatch is three hits with three different keys, so nothing is folded and
// the counters are unambiguous.
func flushBatch() []AuditEvent {
	t0 := time.Date(2026, 1, 2, 3, 0, 0, 0, time.UTC)
	out := make([]AuditEvent, 0, 3)
	for i, key := range []string{"key-a", "key-b", "key-c"} {
		out = append(out, AuditEvent{
			RequestID:   fmt.Sprintf("req-%d", i+1),
			Source:      EventSourceGateway,
			FinalAction: ActionMask,
			DataLevel:   3,
			HitCount:    1,
			CreatedAt:   t0,
			DedupKey:    key,
			Decision:    NewDecision(EvalResult{FinalAction: ActionMask, DataLevel: 3, HitCount: 1}, 0, ExcerptMaskedContext),
		})
	}
	return out
}

// TestAuditWorkerFlushCountsTheEventsItWrote: the counters count events, and one
// request is one row, so a written batch of three is three flushed.
func TestAuditWorkerFlushCountsTheEventsItWrote(t *testing.T) {
	w, mock := newFlushWorker(t)
	mock.ExpectBegin()
	mock.ExpectExec(`SET LOCAL lock_timeout`).WillReturnResult(sqlmock.NewResult(0, 0))
	mock.ExpectExec(`INSERT INTO gatex_guard_events`).WillReturnResult(sqlmock.NewResult(0, 3))
	mock.ExpectCommit()

	w.flush(context.Background(), flushBatch())

	_, _, flushed, failed := w.Stats()
	require.Equal(t, int64(3), flushed)
	require.Zero(t, failed)
	require.NoError(t, mock.ExpectationsWereMet())
}

// TestAuditWorkerDoesNotRetryAFailedBatch: the write is a plain INSERT, so a
// failure is the database's and is counted immediately. The second attempt is set
// up to succeed on purpose: a retry would consume those expectations and flip
// flushed to 3, so their being unmet is the proof that no retry happened.
func TestAuditWorkerDoesNotRetryAFailedBatch(t *testing.T) {
	w, mock := newFlushWorker(t)
	mock.ExpectBegin()
	mock.ExpectExec(`SET LOCAL lock_timeout`).WillReturnResult(sqlmock.NewResult(0, 0))
	mock.ExpectExec(`INSERT INTO gatex_guard_events`).WillReturnError(fmt.Errorf("connection refused"))
	mock.ExpectRollback()
	mock.ExpectBegin()
	mock.ExpectExec(`SET LOCAL lock_timeout`).WillReturnResult(sqlmock.NewResult(0, 0))
	mock.ExpectExec(`INSERT INTO gatex_guard_events`).WillReturnResult(sqlmock.NewResult(0, 3))
	mock.ExpectCommit()

	w.flush(context.Background(), flushBatch())

	_, _, flushed, failed := w.Stats()
	require.Zero(t, flushed, "a failed batch is not retried")
	require.Equal(t, int64(3), failed, "the counter counts events, not batches")
	require.Error(t, mock.ExpectationsWereMet(),
		"the second attempt must never happen, so its expectations stay unmet")
}

// ---------------------------------------------------------------------------
// BuildExcerpt
// ---------------------------------------------------------------------------

// excerptField is one scanned field with one hit at the given substring.
func excerptField(t *testing.T, role, text, hit string, h MatchHit) FieldHit {
	t.Helper()
	at := strings.Index(text, hit)
	require.GreaterOrEqual(t, at, 0, "the hit %q must be in the text", hit)
	h.Offset, h.Length = at, len(hit)
	return FieldHit{Path: "messages.0.content", Role: role, Text: text, Hits: []MatchHit{h}}
}

// TestBuildExcerptStrictRedactedKeepsNoText: the strict mode is the one a
// regulated deployment enables, so it must never carry a byte of the input.
func TestBuildExcerptStrictRedactedKeepsNoText(t *testing.T) {
	text := "我的手机号是13800138000"
	fields := []FieldHit{excerptField(t, "user", text, "13800138000", MatchHit{RuleName: "手机号"})}

	// A block keeps its own marker: the request never reached a model.
	require.Equal(t, "[BLOCKED]",
		BuildExcerpt(ExcerptStrictRedacted, fields, EvalResult{FinalAction: ActionBlock, HitCount: 1}))

	// Every other disposition that hit something keeps the redaction marker.
	for _, a := range []Action{ActionMask, ActionWarn, ActionShadow, ActionHardFilter, ActionAllow} {
		got := BuildExcerpt(ExcerptStrictRedacted, fields, EvalResult{FinalAction: a, HitCount: 1})
		require.Equal(t, "[REDACTED]", got, a)
		require.NotContains(t, got, "13800138000", a)
	}

	// An attachment hit is a hit even with no text rule behind it.
	require.Equal(t, "[REDACTED]",
		BuildExcerpt(ExcerptStrictRedacted, nil, EvalResult{FinalAction: ActionHardFilter, AttachmentHit: true}))

	// A clean pass keeps nothing at all.
	require.Empty(t, BuildExcerpt(ExcerptStrictRedacted, fields, EvalResult{FinalAction: ActionAllow}))
}

// TestBuildExcerptMaskedContextHidesTheHit: the masked mode keeps the context
// around the hit but replaces the hit itself, so the row shows where it sat
// without carrying it.
func TestBuildExcerptMaskedContextHidesTheHit(t *testing.T) {
	phone := "13800138000"
	text := "请帮我核对一下这个订单，我的手机号是" + phone + "，谢谢。"
	fields := []FieldHit{excerptField(t, "user", text, phone, MatchHit{RuleName: "手机号", Category: "pii"})}

	got := BuildExcerpt(ExcerptMaskedContext, fields, EvalResult{FinalAction: ActionMask, HitCount: 1})
	require.NotContains(t, got, phone, "the masked excerpt must not carry the number")
	require.Contains(t, got, "[已脱敏:手机号]")
	require.Contains(t, got, "请帮我核对", "the context around the hit is kept")

	// A hit with no rule name falls back to its category, and one with neither
	// to the bare marker.
	key := "sk-abcdef1234567890abcdef"
	keyText := "key=" + key + ";"
	got = BuildExcerpt(ExcerptMaskedContext,
		[]FieldHit{excerptField(t, "user", keyText, key, MatchHit{Category: "secret"})},
		EvalResult{FinalAction: ActionMask, HitCount: 1})
	require.NotContains(t, got, key, "the masked excerpt must not carry the key")
	require.Contains(t, got, "[已脱敏:secret]")

	got = BuildExcerpt(ExcerptMaskedContext,
		[]FieldHit{excerptField(t, "user", keyText, key, MatchHit{})},
		EvalResult{FinalAction: ActionMask, HitCount: 1})
	require.NotContains(t, got, key)
	require.Contains(t, got, "[已脱敏]")
}

// TestBuildExcerptRawExcerptKeepsTheHit: the raw mode is what an incident
// review needs, and it must still be a valid, bounded string.
func TestBuildExcerptRawExcerptKeepsTheHit(t *testing.T) {
	phone := "13800138000"
	text := "我的手机号是" + phone + "，请核对。"
	fields := []FieldHit{excerptField(t, "user", text, phone, MatchHit{RuleName: "手机号"})}

	got := BuildExcerpt(ExcerptRawExcerpt, fields, EvalResult{FinalAction: ActionWarn, HitCount: 1})
	require.Contains(t, got, phone, "the raw excerpt keeps the hit")

	// A hit that spans more than the column cap is cut to 1024 runes, and the
	// cut lands on a rune boundary: a Chinese prompt must never become invalid
	// UTF-8.
	long := strings.Repeat("敏", 3000)
	got = BuildExcerpt(ExcerptRawExcerpt,
		[]FieldHit{{Path: "messages.0.content", Role: "user", Text: long,
			Hits: []MatchHit{{Offset: 0, Length: len(long)}}}},
		EvalResult{FinalAction: ActionWarn, HitCount: 1})
	require.Equal(t, maxEventExcerptRunes, utf8.RuneCountInString(got))
	require.True(t, utf8.ValidString(got), "the cut must not split a rune")
	require.Equal(t, string([]rune(long)[:maxEventExcerptRunes]), got)
}

// TestBuildExcerptCleanSampleSkipsTheSystemPrompt: a sampled clean pass exists
// to measure the miss rate of the rule set, and the standing instruction is the
// least useful thing to sample for that.
func TestBuildExcerptCleanSampleSkipsTheSystemPrompt(t *testing.T) {
	// Longer than the excerpt cap, so the sample is a real cut rather than the
	// whole field.
	system := strings.Repeat("系", auditExcerptRunes+500)
	user := strings.Repeat("用", auditExcerptRunes+500)
	fields := []FieldHit{
		{Path: "messages.0.content", Role: "system", Text: system},
		{Path: "messages.1.content", Role: "user", Text: user},
	}
	clean := EvalResult{FinalAction: ActionAllow}

	for _, mode := range []ExcerptMode{ExcerptMaskedContext, ExcerptRawExcerpt} {
		got := BuildExcerpt(mode, fields, clean)
		require.Equal(t, strings.Repeat("用", auditExcerptRunes), got, mode)
		require.NotContains(t, got, "系", mode)
	}

	// Every field being a system prompt leaves nothing better to fall back to.
	got := BuildExcerpt(ExcerptMaskedContext,
		[]FieldHit{{Path: "system", Role: "system", Text: system}}, clean)
	require.Equal(t, strings.Repeat("系", auditExcerptRunes), got)

	// No field at all is an empty excerpt, not a panic.
	require.Empty(t, BuildExcerpt(ExcerptMaskedContext, nil, clean))
}

// TestBuildExcerptWindowStaysInBounds: a hit at either end of the text must not
// walk the window past the string.
func TestBuildExcerptWindowStaysInBounds(t *testing.T) {
	phone := "13800138000"

	// The hit is the whole text.
	got := BuildExcerpt(ExcerptRawExcerpt,
		[]FieldHit{{Path: "p", Role: "user", Text: phone, Hits: []MatchHit{{Offset: 0, Length: len(phone)}}}},
		EvalResult{FinalAction: ActionWarn, HitCount: 1})
	require.Equal(t, phone, got)

	// The hit is at the very start of a long text.
	head := phone + strings.Repeat("尾", 500)
	got = BuildExcerpt(ExcerptRawExcerpt,
		[]FieldHit{{Path: "p", Role: "user", Text: head, Hits: []MatchHit{{Offset: 0, Length: len(phone)}}}},
		EvalResult{FinalAction: ActionWarn, HitCount: 1})
	require.True(t, strings.HasPrefix(got, phone))
	require.True(t, utf8.ValidString(got))
	require.LessOrEqual(t, utf8.RuneCountInString(got), auditExcerptWindowRunes+len(phone)+auditExcerptWindowRunes)

	// The hit is at the very end of a long text.
	tail := strings.Repeat("头", 500) + phone
	at := len(tail) - len(phone)
	got = BuildExcerpt(ExcerptRawExcerpt,
		[]FieldHit{{Path: "p", Role: "user", Text: tail, Hits: []MatchHit{{Offset: at, Length: len(phone)}}}},
		EvalResult{FinalAction: ActionWarn, HitCount: 1})
	require.True(t, strings.HasSuffix(got, phone))
	require.True(t, utf8.ValidString(got))

	// The same two bounds in the masked mode, where the marker replaces the hit.
	got = BuildExcerpt(ExcerptMaskedContext,
		[]FieldHit{{Path: "p", Role: "user", Text: phone, Hits: []MatchHit{{Offset: 0, Length: len(phone)}}}},
		EvalResult{FinalAction: ActionMask, HitCount: 1})
	require.Equal(t, "[已脱敏]", got)
}

// TestBuildExcerptDefaultsToMasked: an unset mode is the column default, and a
// row written before the mode existed is read the same way.
func TestBuildExcerptDefaultsToMasked(t *testing.T) {
	phone := "13800138000"
	fields := []FieldHit{excerptField(t, "user", "号码"+phone, phone, MatchHit{RuleName: "手机号"})}
	agg := EvalResult{FinalAction: ActionMask, HitCount: 1}

	require.Equal(t, BuildExcerpt(ExcerptMaskedContext, fields, agg), BuildExcerpt("", fields, agg))
	require.Equal(t, BuildExcerpt(ExcerptMaskedContext, fields, agg), BuildExcerpt("bogus", fields, agg))
}

// TestBuildExcerptMasksEverySpan: the masked mode replaces all the hits of the
// field, not just the first one, so a second secret in the same window cannot
// ride along.
func TestBuildExcerptMasksEverySpan(t *testing.T) {
	first, second := "13800138000", "13900139000"
	text := "甲" + first + "乙" + second + "丙"
	fields := []FieldHit{{Path: "p", Role: "user", Text: text, Hits: []MatchHit{
		{RuleName: "手机号", Offset: strings.Index(text, first), Length: len(first)},
		{RuleName: "手机号", Offset: strings.Index(text, second), Length: len(second)},
	}}}

	got := BuildExcerpt(ExcerptMaskedContext, fields, EvalResult{FinalAction: ActionMask, HitCount: 2})
	require.NotContains(t, got, first)
	require.NotContains(t, got, second)
	require.Equal(t, 2, strings.Count(got, "[已脱敏:手机号]"))
}

// TestValidExcerptMode pins the three modes and rejects everything else.
func TestValidExcerptMode(t *testing.T) {
	for _, m := range []ExcerptMode{ExcerptStrictRedacted, ExcerptMaskedContext, ExcerptRawExcerpt} {
		require.True(t, ValidExcerptMode(m), m)
	}
	for _, m := range []ExcerptMode{"", "masked", "raw", "STRICT_REDACTED", "strict"} {
		require.False(t, ValidExcerptMode(m), m)
	}
}

// TestUpdatePolicyRejectsAnUnknownExcerptMode: the mode is a CHECK in the
// database, so the store must refuse it before the round trip. validatePolicy
// runs first, which is why this needs no pool.
func TestUpdatePolicyRejectsAnUnknownExcerptMode(t *testing.T) {
	valid := Policy{
		FailMode:                FailModeClosed,
		SensitiveDefaultAction:  ActionHardFilter,
		SensitiveLevelThreshold: 4,
		BlockHTTPStatus:         403,
		AuditSampleRate:         10,
		AuditRetentionDays:      90,
		AuditExcerptMode:        ExcerptMaskedContext,
		HeaderLevelName:         "X-Data-Level",
		Attachment:              AttachmentConfig{Action: ActionHardFilter, DataLevel: 5},
	}
	require.NoError(t, validatePolicy(valid))

	for _, m := range []ExcerptMode{"", "masked", "raw_excerpt ", "STRICT_REDACTED"} {
		bad := valid
		bad.AuditExcerptMode = m
		err := validatePolicy(bad)
		require.ErrorIs(t, err, ErrInvalidInput, m)
		require.Contains(t, err.Error(), "audit_excerpt_mode", m)
	}

	// The store refuses it before it ever reaches the pool.
	_, err := New(nil).UpdatePolicy(context.Background(), func() Policy {
		bad := valid
		bad.AuditExcerptMode = "bogus"
		return bad
	}(), 1)
	require.ErrorIs(t, err, ErrInvalidInput)
}

// TestBuildExcerptMaskedContextStopsAtTheLastMaskedSpan: the engine caps the
// hits it reports (capHits keeps the first maxHitsPerEval by offset) while
// HitCount keeps the true number, so a hit past the cap is not in the field's
// Hits and is therefore not masked. The window must not reach past the last
// masked span, or that hit would ride out in the clear.
//
// The hits overlap on purpose: 100 spans at the same offset collapse into one
// marker, which is the only shape where the trailing window can reach past the
// last masked span at all.
func TestBuildExcerptMaskedContextStopsAtTheLastMaskedSpan(t *testing.T) {
	const leak = "UNMASKED-LEAK-9f3a"
	text := "a" + strings.Repeat("x", 40) + leak + strings.Repeat("尾", 200)

	hits := make([]MatchHit, 0, maxHitsPerEval)
	for i := 0; i < maxHitsPerEval; i++ {
		hits = append(hits, MatchHit{RuleName: "手机号", Offset: 0, Length: 1})
	}
	fields := []FieldHit{{Path: "messages.0.content", Role: "user", Text: text, Hits: hits}}

	got := BuildExcerpt(ExcerptMaskedContext, fields,
		EvalResult{FinalAction: ActionMask, HitCount: maxHitsPerEval + 1})

	require.NotContains(t, got, leak, "a hit past the engine's cap must not reach the excerpt")
	require.Contains(t, got, "[已脱敏:手机号]")
	require.True(t, utf8.ValidString(got))
}

// TestBuildExcerptMaskedContextKeepsTheTrailingContext: the clamp above only
// applies to a field whose hit list is at the cap. A field below it lost no hit,
// so the context after the hit is safe and is what makes the mode useful.
func TestBuildExcerptMaskedContextKeepsTheTrailingContext(t *testing.T) {
	phone := "13800138000"
	text := "号码" + phone + "，请核对后回复。"
	fields := []FieldHit{excerptField(t, "user", text, phone, MatchHit{RuleName: "手机号"})}

	got := BuildExcerpt(ExcerptMaskedContext, fields, EvalResult{FinalAction: ActionMask, HitCount: 1})
	require.Contains(t, got, "号码")
	require.Contains(t, got, "，请核对后回复。", "the context after the hit is kept")
	require.NotContains(t, got, phone)
}

// TestMaskHitsNeverFallsBackToTheText: a masking helper that returns the input
// when it has nothing to mask is a trap, even on a branch the caller cannot
// reach today.
func TestMaskHitsNeverFallsBackToTheText(t *testing.T) {
	const text = "我的手机号是13800138000"
	masked, firstStart, firstEnd, lastEnd := maskHits(FieldHit{Path: "p", Role: "user", Text: text})
	require.Equal(t, auditExcerptRedacted, masked)
	require.NotContains(t, masked, "13800138000")
	require.Equal(t, 0, firstStart)
	require.Equal(t, len(auditExcerptRedacted), firstEnd)
	require.Equal(t, len(auditExcerptRedacted), lastEnd)
}
