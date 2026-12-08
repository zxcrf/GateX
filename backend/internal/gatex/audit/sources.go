package audit

import (
	"math"
	"sort"
	"time"
)

// beijing is the clock of the night and hour figures (the platform's).
var beijing = time.FixedZone("UTC+8", 8*3600)

// Stats are the figures behind a source's score.
type Stats struct {
	// GapCV is the coefficient of variation of the gaps between requests (a
	// timer-paced script is close to 0); nil with fewer than 10 requests.
	GapCV      *float64 `json:"gap_cv"`
	Hours      int      `json:"hours"`
	Night      float64  `json:"night"`
	Dup        float64  `json:"dup"`
	Repetitive float64  `json:"repetitive"`
	MaxedOut   float64  `json:"maxed_out"`
	LongDemand float64  `json:"long_demand"`
	Agentic    float64  `json:"agentic"`
	Scripted   float64  `json:"scripted"`
}

// Source is the requests of one fingerprint over a window.
type Source struct {
	Fingerprint string
	Requests    int
	Model       string
	Client      string
	OutShare    float64
	AvgOut      int
	First, Last time.Time
	Stats       Stats
	Score       int
	// Flags are the signals that raised (or lowered) the score, in words.
	Flags []string
	Rows  []Features
}

// Signal names (shown as they are).
const (
	FlagTimed      = "定时发送"
	FlagEven       = "节奏均匀"
	FlagDuplicate  = "重复提问"
	FlagNight      = "夜间运行"
	FlagAllDay     = "全天运行"
	FlagRepetitive = "回答重复"
	FlagMaxedOut   = "输出顶格"
	FlagLongDemand = "要求长输出"
	FlagScripted   = "脚本客户端"
	FlagAgentic    = "工具调用循环"
)

func gapCV(rows []Features) *float64 {
	if len(rows) < 10 {
		return nil
	}
	t := make([]int64, len(rows))
	for i, r := range rows {
		t[i] = r.At.UnixMilli()
	}
	sort.Slice(t, func(i, j int) bool { return t[i] < t[j] })
	var gaps []float64
	for i := 1; i < len(t); i++ {
		if g := t[i] - t[i-1]; g > 0 {
			gaps = append(gaps, float64(g))
		}
	}
	if len(gaps) < 9 {
		return nil
	}
	var mean float64
	for _, g := range gaps {
		mean += g
	}
	mean /= float64(len(gaps))
	var v float64
	for _, g := range gaps {
		v += (g - mean) * (g - mean)
	}
	if mean <= 0 {
		return nil
	}
	cv := math.Sqrt(v/float64(len(gaps))) / mean
	return &cv
}

func share(rows []Features, f func(Features) bool) float64 {
	if len(rows) == 0 {
		return 0
	}
	n := 0
	for _, r := range rows {
		if f(r) {
			n++
		}
	}
	return float64(n) / float64(len(rows))
}

// Sources groups the requests by fingerprint and scores each source. The
// score only ranks what to look at; the judgement is the model's or a
// person's. Machine pacing, duplicates, night traffic, repetitive or maxed-out
// answers and demands for length raise it; agent tool loops (real work) lower
// it. Highest score first, then the larger share of the output.
func Sources(rows []Features) []*Source {
	by := map[string]*Source{}
	var order []string
	totalOut := 0
	for _, r := range rows {
		totalOut += r.OutLen
		s := by[r.Fingerprint]
		if s == nil {
			s = &Source{Fingerprint: r.Fingerprint, Model: r.Model, Client: r.Client, First: r.At, Last: r.At}
			by[r.Fingerprint] = s
			order = append(order, r.Fingerprint)
		}
		s.Rows = append(s.Rows, r)
		if r.At.Before(s.First) {
			s.First = r.At
		}
		if r.At.After(s.Last) {
			s.Last = r.At
		}
	}
	if totalOut == 0 {
		totalOut = 1
	}
	out := make([]*Source, 0, len(by))
	for _, fp := range order {
		s := by[fp]
		n := len(s.Rows)
		s.Requests = n
		out1 := 0
		hours := map[int]bool{}
		prompts := map[string]bool{}
		for _, r := range s.Rows {
			out1 += r.OutLen
			hours[r.At.In(beijing).Hour()] = true
			prompts[r.PromptHash] = true
		}
		s.OutShare = float64(out1) / float64(totalOut)
		s.AvgOut = out1 / n
		st := Stats{
			GapCV:      gapCV(s.Rows),
			Hours:      len(hours),
			Night:      share(s.Rows, func(r Features) bool { return r.At.In(beijing).Hour() < 6 }),
			Dup:        1 - float64(len(prompts))/float64(n),
			Repetitive: share(s.Rows, func(r Features) bool { return r.Repetitive }),
			MaxedOut:   share(s.Rows, func(r Features) bool { return r.MaxedOut }),
			LongDemand: share(s.Rows, func(r Features) bool { return r.LongDemand }),
			Agentic:    share(s.Rows, func(r Features) bool { return r.Agentic }),
			Scripted:   share(s.Rows, func(r Features) bool { return r.Scripted }),
		}
		s.Stats = st
		score := 0
		add := func(cond bool, pts int, flag string) {
			if cond {
				score += pts
				s.Flags = append(s.Flags, flag)
			}
		}
		add(st.GapCV != nil && *st.GapCV < 0.25, 20, FlagTimed)
		add(st.GapCV != nil && *st.GapCV >= 0.25 && *st.GapCV < 0.5, 10, FlagEven)
		add(n >= 5 && st.Dup > 0.5, 15, FlagDuplicate)
		add(n >= 20 && st.Night > 0.3, 10, FlagNight)
		add(n >= 20 && st.Hours >= 20, 5, FlagAllDay)
		add(st.Repetitive > 0.3, 20, FlagRepetitive)
		add(st.MaxedOut > 0.5, 10, FlagMaxedOut)
		add(st.LongDemand > 0.3, 15, FlagLongDemand)
		add(st.Scripted > 0.8, 5, FlagScripted)
		add(st.Agentic > 0.5, -20, FlagAgentic)
		s.Score = max(0, score)
		if s.Flags == nil {
			s.Flags = []string{}
		}
		out = append(out, s)
	}
	sort.SliceStable(out, func(i, j int) bool {
		if out[i].Score != out[j].Score {
			return out[i].Score > out[j].Score
		}
		return out[i].OutShare > out[j].OutShare
	})
	return out
}

// Candidates are the sources the model reviews: the top ones scoring at
// least minScore, and the biggest by output whatever their score. Sources in
// skip (known business) are never candidates.
func Candidates(list []*Source, top, minScore, biggest int, skip map[string]bool) []*Source {
	picked := map[string]bool{}
	var out []*Source
	pick := func(s *Source) {
		if !picked[s.Fingerprint] && !skip[s.Fingerprint] {
			picked[s.Fingerprint] = true
			out = append(out, s)
		}
	}
	n := 0
	for _, s := range list {
		if n >= top {
			break
		}
		if s.Score >= minScore && !skip[s.Fingerprint] {
			pick(s)
			n++
		}
	}
	bySize := append([]*Source(nil), list...)
	sort.SliceStable(bySize, func(i, j int) bool { return bySize[i].OutShare > bySize[j].OutShare })
	n = 0
	for _, s := range bySize {
		if n >= biggest {
			break
		}
		if !skip[s.Fingerprint] {
			pick(s)
			n++
		}
	}
	return out
}

// Sample is k requests spread over the source's time.
func Sample(rows []Features, k int) []Features {
	t := append([]Features(nil), rows...)
	sort.SliceStable(t, func(i, j int) bool { return t[i].At.Before(t[j].At) })
	if len(t) <= k {
		return t
	}
	if k <= 1 {
		return t[:1]
	}
	out := make([]Features, k)
	for i := range out {
		out[i] = t[i*(len(t)-1)/(k-1)]
	}
	return out
}
