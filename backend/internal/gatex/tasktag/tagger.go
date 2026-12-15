package tasktag

import (
	"net/http"
	"time"
)

// Sample is a call picked for stage 2 (Sampled), as handed to the Sampler:
// the conversation already serialized and cut (Serialize). It is held in
// memory only.
type Sample struct {
	RequestID string // usage_logs.request_id form
	APIKeyID  int64
	At        time.Time
	// RuleTag is stage 1's label of the call ("macro:sub").
	RuleTag string
	// ClientName is the catalog's name of the User-Agent ("" when unknown).
	ClientName string
	App        Attribution
	Model      string
	Text       string
	// TurnChars, TotalChars: the cuts the text was made with.
	TurnChars, TotalChars int
}

// Sampler is stage 2: it receives the sampled calls and may label them later
// (gatex_task_samples). Offer must never block.
type Sampler interface {
	Offer(Sample)
}

// Result is what the tagger tells of one call.
type Result struct {
	Label Label
	App   Attribution
	// Sampled: the call is in stage 2's sample (whether or not the sampler
	// could take it).
	Sampled bool
}

// Tagger labels requests by the settings that apply now. A nil Tagger labels
// nothing.
type Tagger struct {
	settings *Settings
	sampler  Sampler
}

// New returns the tagger of settings (nil: none). sampler may be nil: no
// stage 2.
func New(settings *Settings, sampler Sampler) *Tagger {
	if settings == nil {
		return nil
	}
	return &Tagger{settings: settings, sampler: sampler}
}

// Settings are the tagger's settings (nil on nil).
func (t *Tagger) Settings() *Settings {
	if t == nil {
		return nil
	}
	return t.settings
}

// Tag labels one finished request: its URL path, headers, the host it was
// sent to, and the body the gateway already read (nil when none). It reads the
// declared application, and hands a sampled call to the sampler. requestID,
// apiKeyID and at only travel to stage 2.
func (t *Tagger) Tag(path string, header http.Header, host string, body []byte, requestID string, apiKeyID int64, at time.Time) Result {
	if t == nil {
		return Result{}
	}
	e := t.settings.Current()
	if !e.Enabled {
		return Result{}
	}
	f := Extract(path, header, body)
	r := Result{Label: Classify(f), App: ReadAttribution(header, host, e.TitleHeaders, e.RefererHeaders)}
	if !Sampled(requestID, clampRate(e.Sample.Rate)) {
		return r
	}
	r.Sampled = true
	t.settings.stats.sampled.Add(1)
	if t.sampler == nil {
		return r
	}
	text, model := Serialize(body, e.Sample.TurnChars, e.Sample.TotalChars)
	t.sampler.Offer(Sample{RequestID: requestID, APIKeyID: apiKeyID, At: at, RuleTag: r.Label.Tag(), ClientName: f.ClientName,
		App: r.App, Model: model, Text: text, TurnChars: e.Sample.TurnChars, TotalChars: e.Sample.TotalChars})
	return r
}

// SampledNow reports whether the call is in the sample of the settings that
// apply now (the request log's body_scope sampled). False on nil.
func (t *Tagger) SampledNow(requestID string) bool {
	if t == nil {
		return false
	}
	e := t.settings.Current()
	return e.Enabled && Sampled(requestID, clampRate(e.Sample.Rate))
}
