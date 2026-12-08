package live

import (
	"math"
	"sort"
	"time"
)

// Phases of an in-flight request.
const (
	// PhaseQueued: no upstream account chosen yet (waiting for a slot, for an
	// account, or still being read and checked).
	PhaseQueued = "queued"
	// PhaseWaiting: sent upstream, nothing of the answer's output yet.
	PhaseWaiting = "waiting"
	// PhaseStreaming: output arrived within StallAfter.
	PhaseStreaming = "streaming"
	// PhaseStalled: output arrived before, none for StallAfter.
	PhaseStalled = "stalled"
	// PhaseFinishing: the answer's terminal frame was sent; the gateway is
	// closing the request (usage, billing).
	PhaseFinishing = "finishing"
)

// minTPOTFrames is the dashboards' TPOT sample threshold (usage package), here
// in output frames.
const minTPOTFrames = 10

// OldestLimit is how many of the oldest requests a summary lists.
const OldestLimit = 20

// PhaseOf returns the phase of r at nowMs.
func PhaseOf(r Request, nowMs int64) string {
	switch {
	case r.Terminal:
		return PhaseFinishing
	case r.LastOutMs > 0:
		if nowMs-r.LastOutMs >= StallAfter.Milliseconds() {
			return PhaseStalled
		}
		return PhaseStreaming
	case r.AccountID > 0:
		return PhaseWaiting
	default:
		return PhaseQueued
	}
}

// Counts summarises a set of in-flight requests. Ages are milliseconds.
type Counts struct {
	InFlight  int64 `json:"in_flight"`
	Stream    int64 `json:"stream"`
	Queued    int64 `json:"queued"`
	Waiting   int64 `json:"waiting"`
	Streaming int64 `json:"streaming"`
	Stalled   int64 `json:"stalled"`
	Finishing int64 `json:"finishing"`
	// Silent is every request without output for at least StallAfter: queued or
	// waiting that long, or stalled.
	Silent int64 `json:"silent"`
	// ClientGone: the client disconnected, the gateway is still reading the
	// upstream (to bill what it produced).
	ClientGone int64    `json:"client_gone"`
	Over1m     int64    `json:"over_1m"`
	Over5m     int64    `json:"over_5m"`
	Over30m    int64    `json:"over_30m"`
	AgeP50     *float64 `json:"age_p50_ms"`
	AgeP90     *float64 `json:"age_p90_ms"`
	AgeP99     *float64 `json:"age_p99_ms"`
	AgeMax     *float64 `json:"age_max_ms"`
	// OldestWithoutOutput is the age of the oldest request that has had no
	// output yet (queued or waiting).
	OldestWithoutOutput *float64 `json:"oldest_without_output_ms"`
}

// AccountLive is one upstream account's share of a model's in-flight requests
// (AccountID 0: not yet assigned).
type AccountLive struct {
	AccountID int64  `json:"account_id"`
	Counts    Counts `json:"counts"`
}

// ModelLive is one requested model's in-flight requests.
type ModelLive struct {
	Model    string        `json:"model"`
	Counts   Counts        `json:"counts"`
	Accounts []AccountLive `json:"accounts"`
}

// OldestRequest is one of the longest-running in-flight requests.
type OldestRequest struct {
	Instance     string `json:"instance"`
	Model        string `json:"model"`
	Path         string `json:"path"`
	Stream       bool   `json:"stream"`
	AccountID    int64  `json:"account_id"`
	APIKeyID     int64  `json:"api_key_id"`
	APIKeyName   string `json:"api_key_name"`
	UserID       int64  `json:"user_id"`
	Phase        string `json:"phase"`
	StartedAt    int64  `json:"started_at_ms"`
	AgeMs        int64  `json:"age_ms"`
	TTFTMs       *int64 `json:"ttft_ms"`
	SinceOutMs   *int64 `json:"since_output_ms"`
	OutputFrames int64  `json:"output_frames"`
	ClientGone   bool   `json:"client_gone"`
}

// Summary is the in-flight picture of a set of requests.
type Summary struct {
	Totals Counts          `json:"totals"`
	Models []ModelLive     `json:"models"`
	Oldest []OldestRequest `json:"oldest"`
}

// Samples are the in-flight requests' contributions to latency percentiles.
// Every value is a lower bound of what the request will finally show: a
// request without output has waited at least its age for its first token, and
// a running one will last at least its age. TPOT is the time per output frame
// so far, stalls included.
type Samples struct {
	TTFT         []float64
	TTFTCensored int
	Duration     []float64
	TPOT         []float64
}

// Filter selects requests; zero fields match everything.
type Filter struct {
	Model string
	// GroupID: the group of the caller's API key (Request.GroupID).
	GroupID int64
}

func (f Filter) match(r Request) bool {
	return (f.Model == "" || r.Model == f.Model) && (f.GroupID == 0 || r.GroupID == f.GroupID)
}

// Select returns the requests f matches.
func Select(reqs []Request, f Filter) []Request {
	out := make([]Request, 0, len(reqs))
	for _, r := range reqs {
		if f.match(r) {
			out = append(out, r)
		}
	}
	return out
}

// Summarize builds the summary of reqs at now.
func Summarize(reqs []Request, now time.Time) Summary {
	nowMs := now.UnixMilli()
	s := Summary{Models: []ModelLive{}, Oldest: []OldestRequest{}}
	type acc struct {
		reqs []Request
	}
	byModel := map[string]map[int64]*acc{}
	for _, r := range reqs {
		m := byModel[r.Model]
		if m == nil {
			m = map[int64]*acc{}
			byModel[r.Model] = m
		}
		a := m[r.AccountID]
		if a == nil {
			a = &acc{}
			m[r.AccountID] = a
		}
		a.reqs = append(a.reqs, r)
	}
	s.Totals = count(reqs, nowMs)
	for model, accounts := range byModel {
		ml := ModelLive{Model: model, Accounts: []AccountLive{}}
		var all []Request
		for id, a := range accounts {
			ml.Accounts = append(ml.Accounts, AccountLive{AccountID: id, Counts: count(a.reqs, nowMs)})
			all = append(all, a.reqs...)
		}
		ml.Counts = count(all, nowMs)
		sort.Slice(ml.Accounts, func(i, j int) bool {
			if ml.Accounts[i].Counts.InFlight != ml.Accounts[j].Counts.InFlight {
				return ml.Accounts[i].Counts.InFlight > ml.Accounts[j].Counts.InFlight
			}
			return ml.Accounts[i].AccountID < ml.Accounts[j].AccountID
		})
		s.Models = append(s.Models, ml)
	}
	sort.Slice(s.Models, func(i, j int) bool {
		if s.Models[i].Counts.InFlight != s.Models[j].Counts.InFlight {
			return s.Models[i].Counts.InFlight > s.Models[j].Counts.InFlight
		}
		return s.Models[i].Model < s.Models[j].Model
	})
	oldest := append([]Request(nil), reqs...)
	sort.Slice(oldest, func(i, j int) bool {
		if oldest[i].StartMs != oldest[j].StartMs {
			return oldest[i].StartMs < oldest[j].StartMs
		}
		return oldest[i].ID < oldest[j].ID
	})
	if len(oldest) > OldestLimit {
		oldest = oldest[:OldestLimit]
	}
	for _, r := range oldest {
		o := OldestRequest{
			Instance: r.Instance, Model: r.Model, Path: r.Path, Stream: r.Stream, AccountID: r.AccountID,
			APIKeyID: r.APIKeyID, APIKeyName: r.APIKeyName, UserID: r.UserID, Phase: PhaseOf(r, nowMs),
			StartedAt: r.StartMs, AgeMs: max(nowMs-r.StartMs, 0), OutputFrames: r.OutputFrames, ClientGone: r.ClientGone,
		}
		if r.FirstOutMs > 0 {
			v := max(r.FirstOutMs-r.StartMs, 0)
			o.TTFTMs = &v
		}
		if r.LastOutMs > 0 {
			v := max(nowMs-r.LastOutMs, 0)
			o.SinceOutMs = &v
		}
		s.Oldest = append(s.Oldest, o)
	}
	return s
}

func count(reqs []Request, nowMs int64) Counts {
	var c Counts
	stall := StallAfter.Milliseconds()
	ages := make([]float64, 0, len(reqs))
	var oldestNoOut float64 = -1
	for _, r := range reqs {
		age := float64(max(nowMs-r.StartMs, 0))
		ages = append(ages, age)
		c.InFlight++
		if r.Stream {
			c.Stream++
		}
		if r.ClientGone {
			c.ClientGone++
		}
		switch phase := PhaseOf(r, nowMs); phase {
		case PhaseQueued:
			c.Queued++
		case PhaseWaiting:
			c.Waiting++
		case PhaseStreaming:
			c.Streaming++
		case PhaseStalled:
			c.Stalled++
			c.Silent++
		case PhaseFinishing:
			c.Finishing++
		}
		if r.LastOutMs == 0 && !r.Terminal {
			if age >= float64(stall) {
				c.Silent++
			}
			if age > oldestNoOut {
				oldestNoOut = age
			}
		}
		if age >= float64(time.Minute.Milliseconds()) {
			c.Over1m++
		}
		if age >= float64((5 * time.Minute).Milliseconds()) {
			c.Over5m++
		}
		if age >= float64((30 * time.Minute).Milliseconds()) {
			c.Over30m++
		}
	}
	if len(ages) > 0 {
		sort.Float64s(ages)
		c.AgeP50, c.AgeP90, c.AgeP99 = ptr(Percentile(ages, 0.5)), ptr(Percentile(ages, 0.9)), ptr(Percentile(ages, 0.99))
		c.AgeMax = ptr(ages[len(ages)-1])
	}
	if oldestNoOut >= 0 {
		c.OldestWithoutOutput = ptr(oldestNoOut)
	}
	return c
}

// InflightSamples returns the latency contributions of the streamed requests
// among reqs (TTFT and TPOT only exist for streams, as in usage_logs) and the
// duration of every request.
func InflightSamples(reqs []Request, now time.Time) Samples {
	nowMs := now.UnixMilli()
	var s Samples
	for _, r := range reqs {
		age := float64(max(nowMs-r.StartMs, 1))
		s.Duration = append(s.Duration, age)
		if !r.Stream {
			continue
		}
		if r.FirstOutMs > 0 {
			s.TTFT = append(s.TTFT, float64(max(r.FirstOutMs-r.StartMs, 1)))
			if r.OutputFrames >= minTPOTFrames {
				s.TPOT = append(s.TPOT, float64(max(nowMs-r.FirstOutMs, 1))/float64(r.OutputFrames))
			}
		} else {
			s.TTFT = append(s.TTFT, age)
			s.TTFTCensored++
		}
	}
	return s
}

// Percentile is the linear-interpolation percentile (PostgreSQL's
// percentile_cont) of sorted values; p in [0,1].
func Percentile(sorted []float64, p float64) float64 {
	n := len(sorted)
	if n == 0 {
		return math.NaN()
	}
	if n == 1 {
		return sorted[0]
	}
	pos := p * float64(n-1)
	lo := int(math.Floor(pos))
	hi := int(math.Ceil(pos))
	if lo == hi {
		return sorted[lo]
	}
	return sorted[lo] + (sorted[hi]-sorted[lo])*(pos-float64(lo))
}

func ptr(v float64) *float64 { return &v }
