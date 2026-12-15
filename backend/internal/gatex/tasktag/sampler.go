package tasktag

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"strings"
	"sync"
	"time"
)

// Stage 2: the sampled calls classified by a small model.
//
// The gateway answer has been sent when a call is offered: Offer only puts it
// in a bounded queue (full: dropped), after the per-minute cap (over it:
// dropped). One worker asks the model, one call at a time, and writes the
// label to gatex_task_samples beside stage 1's label (never over it). A
// failure (no model, timeout, an answer that is not a label) writes nothing;
// nothing of it reaches the request, which is long finished.
//
// The text sent (Serialize) and the answer stay in memory: neither is written
// to the database or to a log.
//
// BILLING. The model is called directly at its own address with its own key:
// the deployment's gatex.task_tag.llm.* (base_url, model, api_key), else the
// usage audit's model settings (用量审计, the settings row gatex_usage_audit,
// with its key). The call does not go through the gateway's billing: it is
// charged to whoever owns that key at that provider, never to the caller whose
// request was sampled. (Pointing base_url at this gateway itself with one of
// its keys would charge that key's owner like any other call.)

// ConfidenceFloor: a label below it is recorded as unknown (OpenRouter drops
// categories below 0.5).
const ConfidenceFloor = 0.5

// classifyMaxTokens bounds the model's answer (a small JSON object).
const classifyMaxTokens = 200

// SampleRecord is one classified sample (gatex_task_samples).
type SampleRecord struct {
	Sample
	LLMTag  string
	LLMConf float64
}

// SampleStore writes classified samples.
type SampleStore interface {
	SaveSample(ctx context.Context, r SampleRecord) error
}

// ModelClassifier asks a model for the task of a text; tests replace it.
type ModelClassifier func(ctx context.Context, m LLMConfig, text string) (macro, sub string, conf float64, err error)

// SamplerOne is the stage 2 worker. A nil *SamplerOne takes nothing.
type SamplerOne struct {
	settings *Settings
	store    SampleStore
	classify ModelClassifier
	log      *slog.Logger
	q        chan Sample

	mu          sync.Mutex
	minute      time.Time
	inMinute    int
	now         func() time.Time
	stopOnce    sync.Once
	done        chan struct{}
	stopCh      chan struct{}
	lastWarn    time.Time
	saveTimeout time.Duration
}

// NewSampler returns the stage 2 worker of settings, writing to store, with a
// queue of queueSize samples. Start it before offering.
func NewSampler(settings *Settings, store SampleStore, queueSize int, log *slog.Logger) *SamplerOne {
	if log == nil {
		log = slog.Default()
	}
	if queueSize < 1 {
		queueSize = DefaultSampleQueueSize
	}
	return &SamplerOne{settings: settings, store: store, classify: ClassifyOpenAI, log: log, q: make(chan Sample, queueSize),
		now: time.Now, done: make(chan struct{}), stopCh: make(chan struct{}), saveTimeout: 5 * time.Second}
}

// SetClassify replaces the model call (tests); before Start.
func (s *SamplerOne) SetClassify(c ModelClassifier) { s.classify = c }

// Offer queues a sample without blocking; a full queue or the per-minute cap
// drops it.
func (s *SamplerOne) Offer(x Sample) {
	if s == nil {
		return
	}
	if !s.allow() {
		s.settings.stats.dropped.Add(1)
		return
	}
	select {
	case s.q <- x:
	default:
		s.settings.stats.dropped.Add(1)
	}
}

// allow counts the sample against the per-minute cap.
func (s *SamplerOne) allow() bool {
	limit := s.settings.Current().Sample.MaxPerMinute
	s.mu.Lock()
	defer s.mu.Unlock()
	now := s.now().Truncate(time.Minute)
	if !now.Equal(s.minute) {
		s.minute, s.inMinute = now, 0
	}
	if s.inMinute >= limit {
		return false
	}
	s.inMinute++
	return true
}

// Start runs the worker.
func (s *SamplerOne) Start() {
	go func() {
		defer close(s.done)
		for {
			select {
			case <-s.stopCh:
				return
			case x := <-s.q:
				s.handle(x)
			}
		}
	}()
}

// Stop ends the worker; queued samples are dropped (they are a sample).
func (s *SamplerOne) Stop() {
	if s == nil {
		return
	}
	s.stopOnce.Do(func() { close(s.stopCh) })
	<-s.done
}

func (s *SamplerOne) handle(x Sample) {
	if strings.TrimSpace(x.Text) == "" {
		s.settings.stats.dropped.Add(1)
		return
	}
	m, _, ok := s.settings.Model(context.Background())
	if !ok {
		s.settings.stats.dropped.Add(1)
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), m.Timeout)
	macro, sub, conf, err := s.classify(ctx, m, x.Text)
	cancel()
	if err != nil {
		s.settings.stats.failed.Add(1)
		s.warn("gatex: task sample classification failed", err)
		return
	}
	tag := macro + ":" + sub
	if conf < ConfidenceFloor {
		tag = MacroUnknown + ":" + SubUnknown
	}
	ctx, cancel = context.WithTimeout(context.Background(), s.saveTimeout)
	err = s.store.SaveSample(ctx, SampleRecord{Sample: x, LLMTag: tag, LLMConf: conf})
	cancel()
	if err != nil {
		s.settings.stats.failed.Add(1)
		s.warn("gatex: task sample write failed", err)
		return
	}
	s.settings.stats.classified.Add(1)
}

// warn logs at most once a minute; err never carries a body or the key.
func (s *SamplerOne) warn(msg string, err error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.now().Sub(s.lastWarn) < time.Minute {
		return
	}
	s.lastWarn = s.now()
	s.log.Warn(msg, "error", err)
}

// ErrLabel: the model did not answer a label of the taxonomy.
var ErrLabel = errors.New("tasktag: the model answer is not a label")

// classifierClient talks to the model directly: no environment proxy, no
// redirects (the prompt must not leave anywhere else).
var classifierClient = &http.Client{
	Transport: &http.Transport{
		Proxy:               nil,
		DialContext:         (&net.Dialer{Timeout: 5 * time.Second}).DialContext,
		TLSHandshakeTimeout: 5 * time.Second,
		MaxIdleConns:        2,
	},
	CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
}

// ClassifyOpenAI asks an OpenAI-compatible chat completions endpoint for the
// task of text, with structured output (a JSON schema limited to Taxonomy).
// Errors name the cause (status, timeout), never the key or a body.
func ClassifyOpenAI(ctx context.Context, m LLMConfig, text string) (string, string, float64, error) {
	body, err := json.Marshal(map[string]any{
		"model": m.Model, "temperature": 0, "max_tokens": classifyMaxTokens,
		"messages": []map[string]string{{"role": "system", "content": classifierPrompt()}, {"role": "user", "content": text}},
		"response_format": map[string]any{"type": "json_schema", "json_schema": map[string]any{
			"name": "task_label", "strict": true, "schema": labelSchema()}},
	})
	if err != nil {
		return "", "", 0, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, strings.TrimRight(m.BaseURL, "/")+"/chat/completions", bytes.NewReader(body))
	if err != nil {
		return "", "", 0, errors.New("tasktag: bad classifier address")
	}
	req.Header.Set("Content-Type", "application/json")
	if m.APIKey != "" {
		req.Header.Set("Authorization", "Bearer "+m.APIKey)
	}
	resp, err := classifierClient.Do(req)
	if err != nil {
		if ctx.Err() != nil {
			return "", "", 0, errors.New("tasktag: classifier timeout")
		}
		return "", "", 0, errors.New("tasktag: classifier unreachable")
	}
	defer func() { _ = resp.Body.Close() }()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return "", "", 0, fmt.Errorf("tasktag: classifier http %d", resp.StatusCode)
	}
	var out struct {
		Choices []struct {
			Message struct {
				Content string `json:"content"`
				// Some servers (an SGLang / vLLM reasoning parser in front of
				// a DeepSeek model) put the structured answer here and leave
				// content empty; "reasoning" is the same field elsewhere.
				ReasoningContent string `json:"reasoning_content"`
				Reasoning        string `json:"reasoning"`
			} `json:"message"`
		} `json:"choices"`
	}
	if json.Unmarshal(raw, &out) != nil || len(out.Choices) == 0 {
		return "", "", 0, ErrLabel
	}
	msg := out.Choices[0].Message
	return ParseLabel(answerText(msg.Content, msg.ReasoningContent, msg.Reasoning))
}

// answerText is the model's answer: content, or, when content is empty, the
// first non-empty reasoning field (where a reasoning parser may have put the
// structured output). ParseLabel still requires a label of the taxonomy.
func answerText(content string, reasoning ...string) string {
	if strings.TrimSpace(content) != "" {
		return content
	}
	for _, r := range reasoning {
		if strings.TrimSpace(r) != "" {
			return r
		}
	}
	return ""
}

// ParseLabel reads the model's answer: {"macro", "sub", "confidence"} with a
// pair of the taxonomy and a confidence in [0, 1]. A fenced or padded object
// is accepted; anything else is ErrLabel.
func ParseLabel(content string) (string, string, float64, error) {
	content = strings.TrimSpace(content)
	if i, j := strings.IndexByte(content, '{'), strings.LastIndexByte(content, '}'); i >= 0 && j > i {
		content = content[i : j+1]
	}
	var v struct {
		Macro      *string  `json:"macro"`
		Sub        *string  `json:"sub"`
		Confidence *float64 `json:"confidence"`
	}
	if json.Unmarshal([]byte(content), &v) != nil || v.Macro == nil || v.Sub == nil || v.Confidence == nil {
		return "", "", 0, ErrLabel
	}
	c := *v.Confidence
	if c != c || c < 0 || c > 1 || !inTaxonomy(*v.Macro, *v.Sub) {
		return "", "", 0, ErrLabel
	}
	return *v.Macro, *v.Sub, c, nil
}

func inTaxonomy(macro, sub string) bool {
	for _, t := range Taxonomy {
		if t.Macro != macro {
			continue
		}
		for _, s := range t.Subs {
			if s == sub {
				return true
			}
		}
	}
	return false
}

// labelSchema is the JSON schema of the answer.
func labelSchema() map[string]any {
	var macros, subs []string
	seen := map[string]bool{}
	for _, t := range Taxonomy {
		macros = append(macros, t.Macro)
		for _, s := range t.Subs {
			if !seen[s] {
				seen[s] = true
				subs = append(subs, s)
			}
		}
	}
	return map[string]any{
		"type": "object",
		"properties": map[string]any{
			"macro":      map[string]any{"type": "string", "enum": macros},
			"sub":        map[string]any{"type": "string", "enum": subs},
			"confidence": map[string]any{"type": "number"},
		},
		"required":             []string{"macro", "sub", "confidence"},
		"additionalProperties": false,
	}
}

// classifierPrompt lists the taxonomy for the model.
func classifierPrompt() string {
	var b strings.Builder
	_, _ = b.WriteString("You classify what a request to an AI model asks for. The request is given as SYSTEM, TOOLS (tool names only) and USER turns, cut. ")
	_, _ = b.WriteString("Answer only with JSON {\"macro\": ..., \"sub\": ..., \"confidence\": 0..1}. Pick the pair from this list (macro: subs); ")
	_, _ = b.WriteString("use sub \"unknown\" when the macro is clear but the sub is not, and macro \"unknown\" when nothing fits:\n")
	for _, t := range Taxonomy {
		_, _ = b.WriteString(t.Macro + ": " + strings.Join(t.Subs, ", ") + "\n")
	}
	return b.String()
}

// SQLSampleStore writes gatex_task_samples. The application name is the
// composed one at the time of the sample (the key's name, else the declared
// title, else the referer's host, else the User-Agent's catalog name).
type SQLSampleStore struct{ db *sql.DB }

// NewSQLSampleStore is the PostgreSQL SampleStore.
func NewSQLSampleStore(db *sql.DB) *SQLSampleStore { return &SQLSampleStore{db: db} }

func (s *SQLSampleStore) SaveSample(ctx context.Context, r SampleRecord) error {
	_, err := s.db.ExecContext(ctx, `INSERT INTO gatex_task_samples
  (request_id, api_key_id, rule_tag, llm_tag, llm_conf, client_name, app_name, model, created_at)
VALUES ($1, $2, NULLIF($3, ''), $4, $5, NULLIF($6, ''),
  COALESCE((SELECT app_name FROM gatex_api_key_apps WHERE api_key_id = $2), NULLIF($7, ''), NULLIF($8, ''), NULLIF($6, '')),
  NULLIF($9, ''), $10)
ON CONFLICT (request_id) DO NOTHING`,
		r.RequestID, r.APIKeyID, r.RuleTag, r.LLMTag, r.LLMConf, cut(r.ClientName, 128), r.App.Title, RefererHost(r.App.Referer),
		cut(r.Model, 128), r.At)
	return err
}
