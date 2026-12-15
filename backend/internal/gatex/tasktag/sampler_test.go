//go:build unit

package tasktag

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"
)

// The sample depends on the request id alone, and its share is the rate.
func TestSampledDeterministicAndProportional(t *testing.T) {
	const n = 100000
	for _, rate := range []float64{DefaultSampleRate, 0.01} {
		hits := 0
		for i := 0; i < n; i++ {
			id := fmt.Sprintf("client:%08x-%d", i*2654435761, i)
			got := Sampled(id, rate)
			if got != Sampled(id, rate) {
				t.Fatalf("%s: not deterministic", id)
			}
			if got {
				hits++
			}
		}
		share := float64(hits) / n
		if d := share - rate; d > 0.0005 || d < -0.0005 {
			t.Fatalf("rate %v: sampled %d of %d (%.4f%%), off by more than 0.05 pp", rate, hits, n, share*100)
		}
	}
	// Sequential uuid-like ids (what gateways send) spread as well.
	hits := 0
	for i := 0; i < n; i++ {
		if Sampled(fmt.Sprintf("client:0190a3b2-7c4d-7e8f-9a0b-%012d", i), DefaultSampleRate) {
			hits++
		}
	}
	if share := float64(hits) / n; share-DefaultSampleRate > 0.0005 || share-DefaultSampleRate < -0.0005 {
		t.Fatalf("sequential ids: %.4f%%", share*100)
	}
	if Sampled("client:x", 0) || !Sampled("client:x", 1) || Sampled("", 1) {
		t.Fatal("bounds")
	}
}

func TestSerialize(t *testing.T) {
	body := []byte(`{"model":"gpt-x","messages":[
	  {"role":"system","content":"You are a ticket triage bot."},
	  {"role":"user","content":"first question"},
	  {"role":"assistant","content":"answer"},
	  {"role":"user","content":[{"type":"text","text":"<system-reminder>skip</system-reminder>middle"}]},
	  {"role":"user","content":"` + strings.Repeat("长", 50) + `"}],
	  "tools":[{"type":"function","function":{"name":"search","description":"SECRET DEFINITION","parameters":{}}}]}`)
	text, model := Serialize(body, 20, 8000)
	if model != "gpt-x" {
		t.Fatalf("model %q", model)
	}
	// The first and the latest user turns; the middle is elided.
	want := "SYSTEM: You are a ticket tri\nTOOLS: search\nUSER: first question\n...\nUSER: " + strings.Repeat("长", 20)
	if text != want {
		t.Fatalf("text =\n%s\nwant\n%s", text, want)
	}
	if strings.Contains(text, "SECRET") || strings.Contains(text, "answer") {
		t.Fatal("tool definitions and assistant turns must not be sent")
	}
	short, _ := Serialize(body, 1000, 40)
	if len([]rune(short)) > 40 {
		t.Fatalf("total cut: %d chars", len([]rune(short)))
	}
}

type memStore struct {
	mu   sync.Mutex
	rows []SampleRecord
}

func (m *memStore) SaveSample(_ context.Context, r SampleRecord) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.rows = append(m.rows, r)
	return nil
}

func (m *memStore) len() int {
	m.mu.Lock()
	defer m.mu.Unlock()
	return len(m.rows)
}

func modelConfig() Config {
	c := DefaultConfig()
	c.LLM = LLMConfig{BaseURL: "http://classifier.invalid/v1", Model: "small", APIKey: "k", Timeout: 50 * time.Millisecond}
	return c
}

func sample(id string) Sample {
	return Sample{RequestID: id, APIKeyID: 1, At: time.Now(), RuleTag: "unknown:unknown", Text: "USER: hello"}
}

// waitFor polls cond for up to 2 s.
func waitFor(t *testing.T, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", what)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func TestSamplerClassifiesAndWrites(t *testing.T) {
	st := NewSettings(modelConfig(), nil, nil)
	store := &memStore{}
	s := NewSampler(st, store, 8, nil)
	s.SetClassify(func(_ context.Context, m LLMConfig, text string) (string, string, float64, error) {
		if m.Model != "small" || text != "USER: hello" {
			return "", "", 0, errors.New("unexpected call")
		}
		return MacroWriting, SubTranslation, 0.9, nil
	})
	s.Start()
	defer s.Stop()
	s.Offer(sample("client:a"))
	waitFor(t, "the label", func() bool { return store.len() == 1 })
	if r := store.rows[0]; r.LLMTag != "writing:translation" || r.LLMConf != 0.9 || r.RuleTag != "unknown:unknown" {
		t.Fatalf("row = %+v", r)
	}
}

// A low confidence is recorded as unknown.
func TestSamplerLowConfidenceIsUnknown(t *testing.T) {
	st := NewSettings(modelConfig(), nil, nil)
	store := &memStore{}
	s := NewSampler(st, store, 8, nil)
	s.SetClassify(func(context.Context, LLMConfig, string) (string, string, float64, error) {
		return MacroWriting, SubTranslation, 0.3, nil
	})
	s.Start()
	defer s.Stop()
	s.Offer(sample("client:low"))
	waitFor(t, "the label", func() bool { return store.len() == 1 })
	if store.rows[0].LLMTag != "unknown:unknown" {
		t.Fatalf("tag = %s", store.rows[0].LLMTag)
	}
}

// Failures write nothing: a model timeout, an answer that is not a label, no
// model at all.
func TestSamplerFailuresWriteNothing(t *testing.T) {
	t.Run("timeout", func(t *testing.T) {
		st := NewSettings(modelConfig(), nil, nil)
		store := &memStore{}
		s := NewSampler(st, store, 8, nil)
		s.SetClassify(func(ctx context.Context, _ LLMConfig, _ string) (string, string, float64, error) {
			<-ctx.Done()
			return "", "", 0, ctx.Err()
		})
		s.Start()
		defer s.Stop()
		s.Offer(sample("client:slow"))
		waitFor(t, "the failure", func() bool { return st.View(context.Background()).Status.Failed == 1 })
		if store.len() != 0 {
			t.Fatal("a timeout must write nothing")
		}
	})
	t.Run("invalid answer", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			_, _ = w.Write([]byte(`{"choices":[{"message":{"content":"{\"macro\":\"cooking\",\"sub\":\"recipes\",\"confidence\":0.9}"}}]}`))
		}))
		defer srv.Close()
		c := modelConfig()
		c.LLM.BaseURL, c.LLM.Timeout = srv.URL, time.Second
		st := NewSettings(c, nil, nil)
		store := &memStore{}
		s := NewSampler(st, store, 8, nil)
		s.Start()
		defer s.Stop()
		s.Offer(sample("client:bad"))
		waitFor(t, "the failure", func() bool { return st.View(context.Background()).Status.Failed == 1 })
		if store.len() != 0 {
			t.Fatal("an answer outside the taxonomy must write nothing")
		}
	})
	t.Run("no model", func(t *testing.T) {
		st := NewSettings(DefaultConfig(), nil, nil)
		store := &memStore{}
		called := false
		s := NewSampler(st, store, 8, nil)
		s.SetClassify(func(context.Context, LLMConfig, string) (string, string, float64, error) {
			called = true
			return MacroWriting, SubTranslation, 1, nil
		})
		s.Start()
		s.Offer(sample("client:none"))
		waitFor(t, "the drop", func() bool { return st.View(context.Background()).Status.Dropped == 1 })
		s.Stop()
		if called || store.len() != 0 {
			t.Fatal("without a model nothing is asked or written")
		}
	})
}

// A full queue and the per-minute cap drop samples; Offer never blocks.
func TestSamplerQueueAndRateLimit(t *testing.T) {
	t.Run("queue full", func(t *testing.T) {
		st := NewSettings(modelConfig(), nil, nil)
		s := NewSampler(st, &memStore{}, 2, nil) // not started: nothing drains
		start := time.Now()
		for i := 0; i < 10; i++ {
			s.Offer(sample(fmt.Sprintf("client:%d", i)))
		}
		if time.Since(start) > 100*time.Millisecond {
			t.Fatal("Offer blocked")
		}
		if d := st.View(context.Background()).Status.Dropped; d != 8 {
			t.Fatalf("dropped = %d, want 8", d)
		}
	})
	t.Run("per-minute cap", func(t *testing.T) {
		c := modelConfig()
		c.Sample.MaxPerMinute = 3
		st := NewSettings(c, nil, nil)
		s := NewSampler(st, &memStore{}, 100, nil)
		now := time.Date(2026, 12, 14, 10, 0, 0, 0, time.UTC)
		s.now = func() time.Time { return now }
		for i := 0; i < 5; i++ {
			s.Offer(sample(fmt.Sprintf("client:%d", i)))
		}
		if d := st.View(context.Background()).Status.Dropped; d != 2 {
			t.Fatalf("dropped = %d, want 2", d)
		}
		now = now.Add(time.Minute)
		s.Offer(sample("client:next-minute"))
		if d := st.View(context.Background()).Status.Dropped; d != 2 {
			t.Fatal("a new minute starts a new count")
		}
	})
}

// The tagger answers the same label whatever stage 2 does: a stuck sampler
// does not slow the tap, and a sampled call is offered with its text cut.
func TestTaggerOffersSampledCalls(t *testing.T) {
	c := modelConfig()
	c.Sample.Rate = 1
	st := NewSettings(c, nil, nil)
	block := make(chan struct{})
	s := NewSampler(st, &memStore{}, 1, nil)
	s.SetClassify(func(context.Context, LLMConfig, string) (string, string, float64, error) {
		<-block
		return "", "", 0, errors.New("never")
	})
	s.Start()
	defer func() { close(block); s.Stop() }()
	tg := New(st, s)
	body := []byte(`{"model":"m","messages":[{"role":"user","content":"请把这段话翻译成英文"}]}`)
	want := tg.Tag("/v1/chat/completions", nil, "gw", body, "client:0", 1, time.Now()).Label
	start := time.Now()
	for i := 0; i < 50; i++ {
		r := tg.Tag("/v1/chat/completions", nil, "gw", body, fmt.Sprintf("client:%d", i), 1, time.Now())
		if !r.Sampled || r.Label != want {
			t.Fatalf("result = %+v", r)
		}
	}
	if time.Since(start) > time.Second {
		t.Fatal("tagging waited for stage 2")
	}
	if v := st.View(context.Background()).Status; v.Sampled != 51 || v.Dropped < 40 {
		t.Fatalf("status = %+v", v)
	}
	if !tg.SampledNow("client:any") {
		t.Fatal("rate 1 samples everything")
	}
}

func TestClassifyOpenAI(t *testing.T) {
	var got map[string]any
	var auth string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		auth = r.Header.Get("Authorization")
		_ = json.NewDecoder(r.Body).Decode(&got)
		_, _ = w.Write([]byte("{\"choices\":[{\"message\":{\"content\":\"```json\\n{\\\"macro\\\":\\\"software\\\",\\\"sub\\\":\\\"debugging\\\",\\\"confidence\\\":0.82}\\n```\"}}]}"))
	}))
	defer srv.Close()
	macro, sub, conf, err := ClassifyOpenAI(context.Background(), LLMConfig{BaseURL: srv.URL, Model: "small", APIKey: "sk-test"}, "USER: x")
	if err != nil || macro != "software" || sub != "debugging" || conf != 0.82 {
		t.Fatalf("%s %s %v %v", macro, sub, conf, err)
	}
	if auth != "Bearer sk-test" || got["model"] != "small" {
		t.Fatalf("request: auth %q model %v", auth, got["model"])
	}
	rf, _ := got["response_format"].(map[string]any)
	if rf["type"] != "json_schema" {
		t.Fatalf("response_format = %v", got["response_format"])
	}

	// A reasoning parser moved the answer to reasoning_content (DeepSeek
	// behind SGLang): content is empty, the label is read from there.
	moved := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`{"choices":[{"index":0,"message":{"role":"assistant","content":"","reasoning_content":"{\"macro\": \"software\", \"sub\": \"implementation\", \"confidence\": 0.95}"},"finish_reason":"stop"}]}`))
	}))
	defer moved.Close()
	macro, sub, conf, err = ClassifyOpenAI(context.Background(), LLMConfig{BaseURL: moved.URL, Model: "small"}, "USER: x")
	if err != nil || macro != "software" || sub != "implementation" || conf != 0.95 {
		t.Fatalf("reasoning_content: %s %s %v %v", macro, sub, conf, err)
	}
	// Content wins when it has the answer; nothing anywhere is not a label.
	if answerText("{}", "x") != "{}" || answerText(" ", "", "r") != "r" || answerText("", "") != "" {
		t.Fatal("answerText")
	}
	empty := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`{"choices":[{"message":{"content":"","reasoning_content":""}}]}`))
	}))
	defer empty.Close()
	if _, _, _, err := ClassifyOpenAI(context.Background(), LLMConfig{BaseURL: empty.URL, Model: "small"}, "USER: x"); !errors.Is(err, ErrLabel) {
		t.Fatalf("empty answer: %v", err)
	}

	for _, bad := range []string{`not json`, `{"macro":"software","sub":"cooking","confidence":0.9}`, `{"macro":"software","sub":"debugging","confidence":2}`} {
		if _, _, _, err := ParseLabel(bad); !errors.Is(err, ErrLabel) {
			t.Fatalf("%s: err = %v", bad, err)
		}
	}

	slow := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-r.Context().Done():
		case <-time.After(500 * time.Millisecond):
		}
	}))
	defer slow.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	_, _, _, err = ClassifyOpenAI(ctx, LLMConfig{BaseURL: slow.URL, Model: "small", APIKey: "sk-test"}, "USER: x")
	if err == nil || strings.Contains(err.Error(), "sk-test") {
		t.Fatalf("timeout err = %v", err)
	}
}

type memSettings struct {
	mu  sync.Mutex
	raw string
	ok  bool
}

func (m *memSettings) Get(context.Context) (string, bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.raw, m.ok, nil
}
func (m *memSettings) Set(_ context.Context, v string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.raw, m.ok = v, true
	return nil
}
func (m *memSettings) Delete(context.Context) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.raw, m.ok = "", false
	return nil
}

// A runtime setting written by another instance applies here within the poll
// period; the view names the source of every value; an invalid value is
// refused and leaves the settings as they were.
func TestRuntimeSettings(t *testing.T) {
	store := &memSettings{}
	st := NewSettings(LoadConfig(nil), store, nil)
	st.SetPollInterval(20 * time.Millisecond)
	st.Start(context.Background())
	defer st.Stop()
	if st.Current().Sample.Rate != DefaultSampleRate {
		t.Fatal("default rate")
	}
	_ = store.Set(context.Background(), `{"sample_rate":0.5,"title_headers":["X-My-App"]}`)
	waitFor(t, "the poll", func() bool { return st.Current().Sample.Rate == 0.5 })
	if strings.Join(st.Current().TitleHeaders, ",") != "X-My-App" {
		t.Fatalf("headers = %v", st.Current().TitleHeaders)
	}
	v := st.View(context.Background())
	if v.Items["sample_rate"].Source != SourceRuntime || v.Items["sample_max_per_minute"].Source != SourceDefault ||
		v.Items["sample_rate"].Deployment != DefaultSampleRate {
		t.Fatalf("items = %+v", v.Items)
	}

	bad := 2.0
	if _, err := st.Update(context.Background(), Runtime{SampleRate: &bad}); err == nil {
		t.Fatal("rate 2 must be refused")
	} else if ie := (*InvalidError)(nil); !errors.As(err, &ie) || ie.Field != "sample_rate" {
		t.Fatalf("err = %v", err)
	}
	if st.Current().Sample.Rate != 0.5 {
		t.Fatal("a refused update changes nothing")
	}
	off := false
	if _, err := st.Update(context.Background(), Runtime{Enabled: &off}); err != nil {
		t.Fatal(err)
	}
	if st.Current().Enabled || New(st, nil).Tag("/v1/embeddings", nil, "gw", nil, "client:x", 1, time.Now()) != (Result{}) {
		t.Fatal("switched off at runtime: no label")
	}
	if _, err := st.Reset(context.Background()); err != nil || !st.Current().Enabled || st.Current().Sample.Rate != DefaultSampleRate {
		t.Fatalf("reset: %v %+v", err, st.Current())
	}
}

// The deployment key pins the classifier's address; the key is never in the
// view.
func TestRuntimeSettingsKeepTheKeyAtHome(t *testing.T) {
	st := NewSettings(modelConfig(), &memSettings{}, nil)
	u := "https://elsewhere.example.com/v1"
	if _, err := st.Update(context.Background(), Runtime{LLMBaseURL: &u}); err == nil {
		t.Fatal("the address of a deployment key must not be changeable")
	}
	raw, _ := json.Marshal(st.View(context.Background()))
	if strings.Contains(string(raw), `"k"`) || !strings.Contains(string(raw), `"llm_api_key_set":true`) {
		t.Fatalf("view = %s", raw)
	}
	// Without a model in the settings, the usage audit's applies.
	st = NewSettings(DefaultConfig(), nil, nil)
	st.SetAuditModel(func(context.Context) (LLMConfig, bool) {
		return LLMConfig{BaseURL: "http://audit", Model: "audit-model", APIKey: "audit-key"}, true
	})
	m, src, ok := st.Model(context.Background())
	if !ok || src != SourceUsageAudit || m.Model != "audit-model" || m.Timeout != DefaultLLMTimeout {
		t.Fatalf("model = %+v %s %v", m, src, ok)
	}
}
