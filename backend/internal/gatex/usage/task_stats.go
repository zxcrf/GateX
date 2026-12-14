package usage

import (
	"context"
	"database/sql"
	"fmt"
	"sort"
	"strings"
	"time"
)

// Task statistics (请求任务类型): the usage of a window split by the task label
// the gateway tap stores with every call (gatex_response_ids.task_*, gatex_0035,
// package tasktag), with the models that serve each task. It answers two
// questions:
//
//   - Which tasks the spend goes to, and which models lead each task (the
//     OpenRouter "Top models by task" view).
//   - How much the rules cannot tell (unknown): the share that a stage 2 LLM
//     classifier would have to label.
//
// Rules of the figures:
//   - The rows are the usage_logs rows of the window matching the filter, as
//     every dashboard read. A row joins its label on request_id. A row without
//     one is "unlabelled": written before the labels existed or while tagging
//     was off, or a call that has no gatex_response_ids row (WebSocket turns,
//     batch and async image settlements, forced ids: see reqlog.DocumentID).
//   - Unknown counts the labelled rows only: MacroUnknown is the share whose
//     macro category is unknown; SubUnknown is the share whose sub-category is
//     unknown (including the unknown macro category).
//   - Cost is actual_cost (what the users were charged), tokens the dashboard's
//     total (input + output + cache creation + cache read).

// TaskTopModels is how many models each task lists.
const TaskTopModels = 5

// TaskFigures are the usage of one group of rows.
type TaskFigures struct {
	Requests    int64   `json:"requests"`
	TotalTokens int64   `json:"total_tokens"`
	ActualCost  float64 `json:"actual_cost"`
}

func (f *TaskFigures) add(o TaskFigures) {
	f.Requests += o.Requests
	f.TotalTokens += o.TotalTokens
	f.ActualCost += o.ActualCost
}

// TaskModel is one model of a task.
type TaskModel struct {
	Model string `json:"model"`
	TaskFigures
}

// TaskTagStat is one task (macro:sub) with its leading models by cost.
type TaskTagStat struct {
	Macro string `json:"macro"`
	Tag   string `json:"tag"`
	TaskFigures
	Models []TaskModel `json:"models"`
}

// TaskMacroStat is one macro category.
type TaskMacroStat struct {
	Macro string `json:"macro"`
	TaskFigures
}

// TaskUnknown is the share the rules could not tell, of the labelled rows.
type TaskUnknown struct {
	// MacroUnknown: rows whose macro category is unknown.
	MacroUnknown TaskFigures `json:"macro_unknown"`
	// SubUnknown: rows whose sub-category is unknown (MacroUnknown included).
	SubUnknown TaskFigures `json:"sub_unknown"`
}

// TaskStatsResult is the task split of a window.
type TaskStatsResult struct {
	// Total is every usage row of the window; Labelled the rows with a label;
	// Unlabelled the others.
	Total      TaskFigures     `json:"total"`
	Labelled   TaskFigures     `json:"labelled"`
	Unlabelled TaskFigures     `json:"unlabelled"`
	Unknown    TaskUnknown     `json:"unknown"`
	Macros     []TaskMacroStat `json:"macros"`
	// Tags are ordered by cost, then requests, then tag.
	Tags []TaskTagStat `json:"tags"`
}

const taskStatsQuery = `SELECT COALESCE(r.task_macro, ''), COALESCE(r.task_tag, ''), ul.model,
       COUNT(*),
       COALESCE(SUM(ul.input_tokens + ul.output_tokens + ul.cache_creation_tokens + ul.cache_read_tokens), 0),
       COALESCE(SUM(ul.actual_cost), 0)
FROM usage_logs ul
LEFT JOIN gatex_response_ids r ON r.request_id = ul.request_id
WHERE ul.created_at >= $1 AND ul.created_at < $2`

// TaskStats returns the task split of the usage rows in [start, end) matching f.
func (s *Service) TaskStats(ctx context.Context, start, end time.Time, f DashboardFilter) (*TaskStatsResult, error) {
	if err := checkRange(start, end); err != nil {
		return nil, err
	}
	cond, args := f.where([]any{start, end}, "ul.model")
	query := taskStatsQuery + cond + ` GROUP BY 1, 2, 3`
	var rows []taskRow
	err := s.readTx(ctx, DashboardQueryTimeout, func(ctx context.Context, tx *sql.Tx) error {
		return eachRow(ctx, tx, func(rs *sql.Rows) error {
			var r taskRow
			if err := rs.Scan(&r.Macro, &r.Tag, &r.Model, &r.Figures.Requests, &r.Figures.TotalTokens, &r.Figures.ActualCost); err != nil {
				return err
			}
			rows = append(rows, r)
			return nil
		}, query, args...)
	})
	if err != nil {
		return nil, fmt.Errorf("gatex usage: task stats: %w", err)
	}
	return buildTaskStats(rows), nil
}

// taskRow is one (macro, tag, model) group; macro "" is unlabelled.
type taskRow struct {
	Macro, Tag, Model string
	Figures           TaskFigures
}

// buildTaskStats folds the groups into the result.
func buildTaskStats(rows []taskRow) *TaskStatsResult {
	out := &TaskStatsResult{Macros: []TaskMacroStat{}, Tags: []TaskTagStat{}}
	macros := map[string]*TaskMacroStat{}
	tags := map[string]*TaskTagStat{}
	for _, r := range rows {
		out.Total.add(r.Figures)
		if r.Macro == "" {
			out.Unlabelled.add(r.Figures)
			continue
		}
		out.Labelled.add(r.Figures)
		if r.Macro == "unknown" {
			out.Unknown.MacroUnknown.add(r.Figures)
		}
		if strings.HasSuffix(r.Tag, ":unknown") {
			out.Unknown.SubUnknown.add(r.Figures)
		}
		m := macros[r.Macro]
		if m == nil {
			m = &TaskMacroStat{Macro: r.Macro}
			macros[r.Macro] = m
		}
		m.add(r.Figures)
		t := tags[r.Tag]
		if t == nil {
			t = &TaskTagStat{Macro: r.Macro, Tag: r.Tag, Models: []TaskModel{}}
			tags[r.Tag] = t
		}
		t.add(r.Figures)
		t.Models = append(t.Models, TaskModel{Model: r.Model, TaskFigures: r.Figures})
	}
	for _, m := range macros {
		out.Macros = append(out.Macros, *m)
	}
	sort.Slice(out.Macros, func(i, j int) bool {
		return figuresBefore(out.Macros[i].TaskFigures, out.Macros[j].TaskFigures, out.Macros[i].Macro, out.Macros[j].Macro)
	})
	for _, t := range tags {
		sort.Slice(t.Models, func(i, j int) bool {
			return figuresBefore(t.Models[i].TaskFigures, t.Models[j].TaskFigures, t.Models[i].Model, t.Models[j].Model)
		})
		if len(t.Models) > TaskTopModels {
			t.Models = t.Models[:TaskTopModels]
		}
		out.Tags = append(out.Tags, *t)
	}
	sort.Slice(out.Tags, func(i, j int) bool {
		return figuresBefore(out.Tags[i].TaskFigures, out.Tags[j].TaskFigures, out.Tags[i].Tag, out.Tags[j].Tag)
	})
	return out
}

// figuresBefore orders by cost, then requests (both descending), then name.
func figuresBefore(a, b TaskFigures, an, bn string) bool {
	if a.ActualCost != b.ActualCost {
		return a.ActualCost > b.ActualCost
	}
	if a.Requests != b.Requests {
		return a.Requests > b.Requests
	}
	return an < bn
}
