package usage

import (
	"context"
	"database/sql"
	"fmt"
	"math"
	"sort"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/gatex/tasktag"
)

// Task split by application (按应用): which applications the calls come from,
// what the rules say each one does, and what the classified sample of each
// says (docs/gatex/design/task-sampling-attribution.md 6.6).
//
// Rules of the figures:
//   - The rows are the labelled usage rows of the window matching the filter
//     (gatex_response_ids.task_tag on request_id), as TaskStats' Labelled.
//   - The application of a call is composed when read, first that applies:
//     the application name of its key (gatex_api_key_apps, as it is now), the
//     title the call declared (app_title), the host of the referer it
//     declared (app_referer), the client its User-Agent names (the tasktag
//     catalog), else TaskAppUndeclared. Source says which.
//   - Rules: the application's calls by stage 1 label.
//   - Samples: its classified samples (gatex_task_samples) of the window,
//     matched on the same usage rows. With at least minSamples of them the
//     estimate spreads the application's calls, tokens and cost over the
//     sampled labels by their share of the samples; with fewer there is no
//     estimate (Insufficient: 样本不足).
//   - The first TaskAppsLimit applications by cost are listed; the rest are
//     summed in Others.

// TaskAppUndeclared names the calls of no known application.
const TaskAppUndeclared = "未声明"

// Where an application name comes from.
const (
	TaskAppSourceKey     = "key"
	TaskAppSourceTitle   = "title"
	TaskAppSourceReferer = "referer"
	TaskAppSourceClient  = "client"
	TaskAppSourceNone    = "none"
)

// TaskAppsLimit is how many applications are listed.
const TaskAppsLimit = 50

// TaskShare is one label of an application, with its calls (rules) or its
// estimated calls (sample).
type TaskShare struct {
	Tag string `json:"tag"`
	TaskFigures
	// Samples and Share: the samples with this label and their share of the
	// application's samples (estimate only).
	Samples int64   `json:"samples,omitempty"`
	Share   float64 `json:"share,omitempty"`
}

// TaskApp is one application.
type TaskApp struct {
	Name   string `json:"name"`
	Source string `json:"source"`
	TaskFigures
	Rules   []TaskShare `json:"rules"`
	Samples int64       `json:"samples"`
	// Insufficient: fewer samples than the minimum, no estimate.
	Insufficient bool        `json:"insufficient"`
	Estimate     []TaskShare `json:"estimate"`
}

// TaskAppsResult is the task split by application of a window.
type TaskAppsResult struct {
	MinSamples int         `json:"min_samples"`
	Total      TaskFigures `json:"total"`
	// Samples is every classified sample of the window.
	Samples     int64       `json:"samples"`
	Apps        []TaskApp   `json:"apps"`
	Others      TaskFigures `json:"others"`
	OtherApps   int         `json:"other_apps"`
	OtherSample int64       `json:"other_samples"`
}

// taskAppCols reads what names the application of a call; the User-Agent
// only when nothing else does (it is many values).
const taskAppCols = `COALESCE(ka.app_name, ''), COALESCE(r.app_title, ''), COALESCE(r.app_referer, ''),
       CASE WHEN ka.app_name IS NULL AND r.app_title IS NULL AND r.app_referer IS NULL THEN COALESCE(ul.user_agent, '') ELSE '' END`

const taskAppRulesQuery = `SELECT ` + taskAppCols + `, r.task_tag,
       COUNT(*),
       COALESCE(SUM(ul.input_tokens + ul.output_tokens + ul.cache_creation_tokens + ul.cache_read_tokens), 0),
       COALESCE(SUM(ul.actual_cost), 0)
FROM usage_logs ul
JOIN gatex_response_ids r ON r.request_id = ul.request_id
LEFT JOIN gatex_api_key_apps ka ON ka.api_key_id = ul.api_key_id
WHERE ul.created_at >= $1 AND ul.created_at < $2 AND r.task_tag IS NOT NULL`

const taskAppSamplesQuery = `SELECT ` + taskAppCols + `, s.llm_tag, COUNT(*)
FROM gatex_task_samples s
JOIN usage_logs ul ON ul.request_id = s.request_id
JOIN gatex_response_ids r ON r.request_id = ul.request_id
LEFT JOIN gatex_api_key_apps ka ON ka.api_key_id = ul.api_key_id
WHERE ul.created_at >= $1 AND ul.created_at < $2 AND r.task_tag IS NOT NULL`

// TaskAppName composes the application name of a call (see above).
func TaskAppName(keyApp, title, referer, userAgent string) (name, source string) {
	switch {
	case keyApp != "":
		return keyApp, TaskAppSourceKey
	case title != "":
		return title, TaskAppSourceTitle
	}
	if h := tasktag.RefererHost(referer); h != "" {
		return h, TaskAppSourceReferer
	}
	if c, ok := tasktag.LookupClient(userAgent); ok && c.Name != "" {
		return c.Name, TaskAppSourceClient
	}
	return TaskAppUndeclared, TaskAppSourceNone
}

// TaskApps splits the labelled calls of [start, end) matching f by
// application. minSamples (at least 1) is the fewest samples an estimate
// is made from.
func (s *Service) TaskApps(ctx context.Context, start, end time.Time, f DashboardFilter, minSamples int) (*TaskAppsResult, error) {
	if err := checkRange(start, end); err != nil {
		return nil, err
	}
	minSamples = max(minSamples, 1)
	cond, args := f.where([]any{start, end}, "ul.model")
	type key struct{ name, source string }
	apps := map[key]*TaskApp{}
	rules := map[key]map[string]*TaskShare{}
	samples := map[key]map[string]int64{}
	app := func(k key) *TaskApp {
		a := apps[k]
		if a == nil {
			a = &TaskApp{Name: k.name, Source: k.source, Rules: []TaskShare{}, Estimate: []TaskShare{}}
			apps[k] = a
			rules[k] = map[string]*TaskShare{}
			samples[k] = map[string]int64{}
		}
		return a
	}
	out := &TaskAppsResult{MinSamples: minSamples, Apps: []TaskApp{}}
	err := s.readTx(ctx, DashboardQueryTimeout, func(ctx context.Context, tx *sql.Tx) error {
		if err := eachRow(ctx, tx, func(rs *sql.Rows) error {
			var ka, title, referer, ua, tag string
			var fig TaskFigures
			if err := rs.Scan(&ka, &title, &referer, &ua, &tag, &fig.Requests, &fig.TotalTokens, &fig.ActualCost); err != nil {
				return err
			}
			name, src := TaskAppName(ka, title, referer, ua)
			k := key{name, src}
			a := app(k)
			a.add(fig)
			out.Total.add(fig)
			sh := rules[k][tag]
			if sh == nil {
				sh = &TaskShare{Tag: tag}
				rules[k][tag] = sh
			}
			sh.add(fig)
			return nil
		}, taskAppRulesQuery+cond+` GROUP BY 1, 2, 3, 4, 5`, args...); err != nil {
			return err
		}
		return eachRow(ctx, tx, func(rs *sql.Rows) error {
			var ka, title, referer, ua, tag string
			var n int64
			if err := rs.Scan(&ka, &title, &referer, &ua, &tag, &n); err != nil {
				return err
			}
			name, src := TaskAppName(ka, title, referer, ua)
			k := key{name, src}
			app(k).Samples += n
			samples[k][tag] += n
			out.Samples += n
			return nil
		}, taskAppSamplesQuery+cond+` GROUP BY 1, 2, 3, 4, 5`, args...)
	})
	if err != nil {
		return nil, fmt.Errorf("gatex usage: task apps: %w", err)
	}
	list := make([]TaskApp, 0, len(apps))
	for k, a := range apps {
		for _, sh := range rules[k] {
			a.Rules = append(a.Rules, *sh)
		}
		sort.Slice(a.Rules, func(i, j int) bool {
			return figuresBefore(a.Rules[i].TaskFigures, a.Rules[j].TaskFigures, a.Rules[i].Tag, a.Rules[j].Tag)
		})
		a.Insufficient = a.Samples < int64(minSamples)
		if !a.Insufficient {
			a.Estimate = estimate(a.TaskFigures, a.Samples, samples[k])
		}
		list = append(list, *a)
	}
	sort.Slice(list, func(i, j int) bool {
		return figuresBefore(list[i].TaskFigures, list[j].TaskFigures, list[i].Name+"\x00"+list[i].Source, list[j].Name+"\x00"+list[j].Source)
	})
	if len(list) > TaskAppsLimit {
		for _, a := range list[TaskAppsLimit:] {
			out.Others.add(a.TaskFigures)
			out.OtherSample += a.Samples
		}
		out.OtherApps = len(list) - TaskAppsLimit
		list = list[:TaskAppsLimit]
	}
	out.Apps = list
	return out, nil
}

// estimate spreads the application's figures over the sampled labels by
// their share of its samples, largest first.
func estimate(total TaskFigures, n int64, byTag map[string]int64) []TaskShare {
	out := make([]TaskShare, 0, len(byTag))
	for tag, c := range byTag {
		p := float64(c) / float64(n)
		out = append(out, TaskShare{Tag: tag, Samples: c, Share: p, TaskFigures: TaskFigures{
			Requests:    int64(math.Round(p * float64(total.Requests))),
			TotalTokens: int64(math.Round(p * float64(total.TotalTokens))),
			ActualCost:  p * total.ActualCost,
		}})
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Samples != out[j].Samples {
			return out[i].Samples > out[j].Samples
		}
		return out[i].Tag < out[j].Tag
	})
	return out
}
