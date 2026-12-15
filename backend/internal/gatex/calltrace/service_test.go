package calltrace

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"
)

type memRepo struct {
	mu           sync.Mutex
	records      map[string]*TraceRecord
	scopes       map[int64]string
	samplingMode SamplingMode
	hasMode      bool
}

func newMemRepo() *memRepo {
	return &memRepo{
		records: make(map[string]*TraceRecord),
		scopes:  make(map[int64]string),
	}
}

func (r *memRepo) BatchInsert(_ context.Context, records []*TraceRecord) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, rec := range records {
		if rec != nil {
			id := normalizeRequestID(rec.RequestID)
			if id != "" {
				cp := *rec
				cp.RequestID = id
				r.records[id] = &cp
			}
		}
	}
	return nil
}

func (r *memRepo) GetByRequestID(_ context.Context, requestID string) (*TraceRecord, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	rec, ok := r.records[normalizeRequestID(requestID)]
	if !ok {
		return nil, ErrNotFound
	}
	return rec, nil
}

func (r *memRepo) IsNativeUserInScope(_ context.Context, nativeUserID int64, scopePath string) (bool, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	p, ok := r.scopes[nativeUserID]
	if !ok {
		return false, nil
	}
	sp := normalizeScopePath(scopePath)
	return sp != "" && strings.HasPrefix(p, sp), nil
}

func (r *memRepo) GetSamplingMode(_ context.Context) (SamplingMode, bool, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if !r.hasMode {
		return "", false, nil
	}
	return r.samplingMode, true, nil
}

func (r *memRepo) SetSamplingMode(_ context.Context, mode SamplingMode) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.samplingMode = mode
	r.hasMode = true
	return nil
}

func (r *memRepo) DeleteExpiredBefore(_ context.Context, cutoff time.Time, _ int) (int64, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	var n int64
	for id, rec := range r.records {
		if rec.CreatedAt.Before(cutoff) {
			delete(r.records, id)
			n++
		}
	}
	return n, nil
}

func TestRedactForTeamAdminStripsUpstreamSecrets(t *testing.T) {
	src := &TraceRecord{
		RequestID:      "req-1",
		NativeUserID:   42,
		RequestedModel: "qwen3-235b",
		Stage1: &Stage1Ingress{
			Summary:          "渠道映射 → qwen3-235b · 复合平台(openai)",
			ChannelMapped:    true,
			ChannelID:        77,
			MappedModel:      "qwen3-235b",
			CompositeMatched: true,
			CompositeSource:  "model_probe",
			TargetPlatform:   "openai",
			UpstreamModel:    "gpt-5-secret",
			Endpoint:         "/v1/chat/completions",
			CompositeDetail:  "Source=route TargetPlatform=openai",
		},
		Stage4: &Stage4Routing{
			Summary: "选出 bank-qwen-a，备选 bank-qwen-fb1",
			Rounds: []RoutingRound{
				{
					Label: "第 1 轮 · bank-qwen-a",
					Mode:  "ModeDefault",
					Candidates: []CandidateSnapshot{
						{AccountID: 101, AccountName: "bank-qwen-a", Status: "selected", Reason: "LoadRate 最低"},
						{AccountID: 102, AccountName: "bank-qwen-fb1", Status: "excluded", Reason: "备源隔离"},
					},
				},
			},
		},
		Stage5: &Stage5Southbound{
			Summary: "Attempt #1 bank-qwen-a 504 -> bank-qwen-fb1 200",
			Attempts: []AttemptRecord{
				{Index: 1, AccountID: 101, AccountName: "bank-qwen-a", Endpoint: "/v1/responses", UpstreamModel: "gpt-5-secret", DecisionDetail: "拉黑 bank-qwen-a 切源"},
				{Index: 2, AccountID: 102, AccountName: "bank-qwen-fb1", Endpoint: "/v1/chat/completions", UpstreamModel: "qwen3-235b", DecisionDetail: "转发成功"},
			},
		},
		ShortCircuit: "账号 bank-qwen-a 触发熔断",
	}

	redacted := RedactForTeamAdmin(src)
	if redacted == nil {
		t.Fatal("expected non-nil redacted record")
	}

	raw, _ := json.Marshal(redacted)
	body := string(raw)
	for _, secret := range []string{"bank-qwen-a", "bank-qwen-fb1", "Source=route", "复合平台(openai)", "gpt-5-secret", "model_probe", "/v1/responses"} {
		if strings.Contains(body, secret) {
			t.Fatalf("redacted payload leaked %q: %s", secret, body)
		}
	}
	if redacted.Stage1.ChannelID != 0 || redacted.Stage1.TargetPlatform != "" || redacted.Stage1.Endpoint != "" {
		t.Fatalf("expected stage1 secrets cleared, got %+v", redacted.Stage1)
	}
	if !strings.Contains(redacted.Stage1.Summary, "复合路由已命中") {
		t.Fatalf("expected stage1 composite summary redacted, got %q", redacted.Stage1.Summary)
	}
	if len(redacted.Stage4.Rounds[0].Candidates) != 0 {
		t.Fatalf("expected candidates stripped, got %d", len(redacted.Stage4.Rounds[0].Candidates))
	}
	if redacted.Stage4.Rounds[0].CandidateCount != 2 {
		t.Fatalf("expected CandidateCount=2 preserved, got %d", redacted.Stage4.Rounds[0].CandidateCount)
	}
	if strings.Contains(redacted.Stage4.Rounds[0].Label, "bank-qwen-a") {
		t.Fatalf("expected stage4 label scrubbed, got %q", redacted.Stage4.Rounds[0].Label)
	}
	if redacted.Stage5.Attempts[0].AccountID != 0 || !strings.HasPrefix(redacted.Stage5.Attempts[0].AccountName, "上游节点 #") {
		t.Fatalf("expected attempt account masked, got id=%d name=%q",
			redacted.Stage5.Attempts[0].AccountID, redacted.Stage5.Attempts[0].AccountName)
	}
	if redacted.Stage5.Attempts[0].Endpoint != "已隐藏" || redacted.Stage5.Attempts[0].UpstreamModel != "已隐藏" {
		t.Fatalf("expected stage5 endpoint and composite upstream model hidden, got %+v", redacted.Stage5.Attempts[0])
	}
	// MappedModel match on Attempt #2 remains visible while Endpoint is still hidden.
	if redacted.Stage5.Attempts[1].UpstreamModel != "qwen3-235b" || redacted.Stage5.Attempts[1].Endpoint != "已隐藏" {
		t.Fatalf("unexpected redaction on mapped attempt #2: %+v", redacted.Stage5.Attempts[1])
	}
	// Original must remain untouched.
	if src.Stage5.Attempts[0].AccountName != "bank-qwen-a" {
		t.Fatalf("source record was mutated")
	}
}

func TestServiceAsyncBatchWriteAndDropOnFull(t *testing.T) {
	repo := newMemRepo()
	svc := NewWithRepo(repo, Options{
		QueueSize:     2,
		BatchSize:     2,
		FlushInterval: 50 * time.Millisecond,
	})
	// Before Start, queue capacity is 2 -> 3rd Enqueue must drop without blocking.
	if !svc.Enqueue(&TraceRecord{RequestID: "r1"}) {
		t.Fatal("expected r1 enqueued")
	}
	if !svc.Enqueue(&TraceRecord{RequestID: "r2"}) {
		t.Fatal("expected r2 enqueued")
	}
	if svc.Enqueue(&TraceRecord{RequestID: "r3"}) {
		t.Fatal("expected r3 dropped when queue full")
	}
	if got := svc.Stats().Dropped; got != 1 {
		t.Fatalf("expected dropped=1, got %d", got)
	}

	svc.Start()
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	svc.Stop(ctx)

	if got := svc.Stats().Written; got != 2 {
		t.Fatalf("expected written=2 after drain, got %d", got)
	}
	if _, err := repo.GetByRequestID(ctx, "r1"); err != nil {
		t.Fatalf("expected r1 persisted: %v", err)
	}
	if _, err := repo.GetByRequestID(ctx, "r2"); err != nil {
		t.Fatalf("expected r2 persisted: %v", err)
	}
}

func TestServiceTeamScopeAndPlatformView(t *testing.T) {
	repo := newMemRepo()
	repo.scopes[10] = "/1/5/"
	repo.scopes[11] = "/1/5/12/"
	repo.scopes[12] = "/1/50/"
	repo.records["req-fin"] = &TraceRecord{
		RequestID:    "req-fin",
		NativeUserID: 10,
		Stage5: &Stage5Southbound{
			Attempts: []AttemptRecord{{Index: 1, AccountID: 99, AccountName: "secret-upstream"}},
		},
	}
	repo.records["req-child"] = &TraceRecord{
		RequestID:    "req-child",
		NativeUserID: 11,
	}
	repo.records["req-sibling"] = &TraceRecord{
		RequestID:    "req-sibling",
		NativeUserID: 12,
	}

	svc := NewWithRepo(repo, Options{RetentionDays: 7})

	// Platform admin gets full unredacted view (including client: prefix lookup).
	pRes, err := svc.GetForPlatform(context.Background(), "client:req-fin")
	if err != nil || !pRes.Found || pRes.Redacted {
		t.Fatalf("unexpected platform view: %+v err=%v", pRes, err)
	}
	if pRes.Trace.Stage5.Attempts[0].AccountName != "secret-upstream" {
		t.Fatalf("platform admin should see real account name")
	}

	// Same-team admin gets redacted view.
	tRes, err := svc.GetForTeam(context.Background(), "req-fin", "/1/5/")
	if err != nil || !tRes.Found || !tRes.Redacted {
		t.Fatalf("unexpected team view: %+v err=%v", tRes, err)
	}
	if tRes.Trace.Stage5.Attempts[0].AccountName == "secret-upstream" {
		t.Fatalf("team admin must not see real account name")
	}

	// Child-team trace is inside parent team scope.
	cRes, err := svc.GetForTeam(context.Background(), "req-child", "/1/5/")
	if err != nil || !cRes.Found {
		t.Fatalf("expected child team trace accessible, got %+v err=%v", cRes, err)
	}

	// Sibling prefix (/1/50/ vs /1/5/) must NOT match.
	_, err = svc.GetForTeam(context.Background(), "req-sibling", "/1/5/")
	if !errors.Is(err, ErrForbidden) {
		t.Fatalf("expected ErrForbidden for sibling team prefix, got %v", err)
	}

	// Other-team admin gets ErrForbidden.
	_, err = svc.GetForTeam(context.Background(), "req-fin", "/1/9/")
	if !errors.Is(err, ErrForbidden) {
		t.Fatalf("expected ErrForbidden for cross-team access, got %v", err)
	}

	// Missing trace returns Found=false, Expired=true.
	mRes, err := svc.GetForPlatform(context.Background(), "req-missing")
	if err != nil || mRes.Found || !mRes.Expired {
		t.Fatalf("expected expired empty response, got %+v err=%v", mRes, err)
	}
}

func TestServiceSamplingModeLifecycle(t *testing.T) {
	repo := newMemRepo()
	svc := NewWithRepo(repo, Options{RetentionDays: 7, SlowThresholdMs: 4000})

	var hookCalls []SamplingMode
	svc.SetModeChangeHook(func(m SamplingMode) {
		hookCalls = append(hookCalls, m)
	})
	if got := svc.SamplingMode(); got != SamplingAbnormal {
		t.Fatalf("expected default SamplingAbnormal, got %q", got)
	}

	view, err := svc.SetSamplingMode(context.Background(), "all")
	if err != nil || view.SamplingMode != SamplingAll || view.SlowThresholdMs != 4000 {
		t.Fatalf("unexpected view after SetSamplingMode(all): %+v err=%v", view, err)
	}

	gotView, err := svc.GetSettings(context.Background())
	if err != nil || gotView.SamplingMode != SamplingAll {
		t.Fatalf("expected persisted SamplingAll, got %+v err=%v", gotView, err)
	}

	if _, err := svc.SetSamplingMode(context.Background(), "off"); err != nil {
		t.Fatalf("unexpected error setting off: %v", err)
	}
	if _, err := svc.SetSamplingMode(context.Background(), "bogus"); !errors.Is(err, ErrInvalidSamplingMode) {
		t.Fatalf("expected ErrInvalidSamplingMode, got %v", err)
	}
	if len(hookCalls) != 3 || hookCalls[0] != SamplingAbnormal || hookCalls[1] != SamplingAll || hookCalls[2] != SamplingOff {
		t.Fatalf("unexpected hook sequence: %+v", hookCalls)
	}
}
