package usage

import (
	"context"
	"database/sql"
	"fmt"
	"sort"
	"strconv"
	"time"
)

// Task breakdown (任务下钻): the calls of one task (task_tag, see TaskStats)
// split by model, by caller or by team: which models serve the task, who asks
// for it, and which teams.
//
// Rules of the figures:
//   - The rows are the usage_logs rows of the window matching the filter whose
//     label (gatex_response_ids on request_id) is the task.
//   - A caller is the upstream user of the call (usage_logs.user_id), named by
//     its GateX member row when it has one (native_user_id is unique there).
//   - A team is the CURRENT team of the caller's member row: a member moved to
//     another team brings its past calls along. Callers without a member row (or
//     whose team is deleted) are team 0, "no team". Level > 0 rolls the teams
//     up the tree: a team deeper than the level counts under its ancestor at
//     that depth (gatex_teams.path is "/root/…/id/", the root at depth 0).
//   - The first TaskBreakdownLimit groups by cost are listed; the rest are
//     summed in Others.

// The dimensions of a breakdown.
const (
	TaskByModel = "model"
	TaskByUser  = "user"
	TaskByTeam  = "team"
)

// TaskBreakdownLimit is how many groups a breakdown lists.
const TaskBreakdownLimit = 20

// TaskMaxTeamLevel is the deepest level teams can be rolled up to (the depth
// limit of gatex_teams).
const TaskMaxTeamLevel = 8

// TaskBreakdownQuery is what to split.
type TaskBreakdownQuery struct {
	// Tag is the task, "macro:sub".
	Tag string
	// By is TaskByModel, TaskByUser or TaskByTeam.
	By string
	// Level rolls the teams up to this depth (By team only); 0 keeps each
	// caller's own team.
	Level int
}

// TaskGroup is one model, caller or team of a task.
type TaskGroup struct {
	// Key is the model, the upstream user id (the key of the user drill-down
	// page) or the team id (0: no team).
	Key string `json:"key"`
	// Name is the model, the person's display name or the team's name.
	Name string `json:"name"`
	// Detail is the caller's e-mail and Team the caller's team (By user).
	Detail string `json:"detail,omitempty"`
	Team   string `json:"team,omitempty"`
	TaskFigures
}

// TaskBreakdownResult is one task split by one dimension.
type TaskBreakdownResult struct {
	Tag   string `json:"tag"`
	By    string `json:"by"`
	Level int    `json:"level"`
	// Total is every call of the task; Groups the first groups by cost; Others
	// the rest, in OtherGroups groups.
	Total       TaskFigures `json:"total"`
	Groups      []TaskGroup `json:"groups"`
	Others      TaskFigures `json:"others"`
	OtherGroups int         `json:"other_groups"`
}

const taskBreakdownBase = `WITH t AS (
  SELECT ul.model, ul.user_id,
         ul.input_tokens + ul.output_tokens + ul.cache_creation_tokens + ul.cache_read_tokens AS tokens,
         ul.actual_cost
  FROM usage_logs ul
  JOIN gatex_response_ids r ON r.request_id = ul.request_id
  WHERE ul.created_at >= $1 AND ul.created_at < $2 AND r.task_tag = $3%s
)
`

const taskFigureCols = `COUNT(*), COALESCE(SUM(t.tokens), 0), COALESCE(SUM(t.actual_cost), 0)`

// taskBreakdownSQL is the statement of the dimension; every row scans as
// (key, name, detail, team, requests, tokens, cost).
func taskBreakdownSQL(q TaskBreakdownQuery, levelParam string) string {
	switch q.By {
	case TaskByUser:
		return `SELECT t.user_id::text, COALESCE(fu.display_name, us.username, ''), COALESCE(fu.email, us.email, ''),
       COALESCE(ft.name, ''), ` + taskFigureCols + `
FROM t
LEFT JOIN gatex_gateway_users us ON us.id = t.user_id
LEFT JOIN gatex_members fm ON fm.native_user_id = t.user_id
LEFT JOIN gatex_users fu ON fu.id = fm.gatex_user_id
LEFT JOIN gatex_teams ft ON ft.id = fm.team_id AND ft.deleted_at IS NULL
GROUP BY 1, 2, 3, 4`
	case TaskByTeam:
		// The team at the level: its own id when not deeper, else the path's
		// element at that depth (path "/a/b/c/": split_part 2 is depth 0).
		return `, g AS (
  SELECT CASE WHEN ft.id IS NULL THEN 0
              WHEN ` + levelParam + `::int > 0 AND ft.depth > ` + levelParam + `::int
                THEN split_part(ft.path, '/', ` + levelParam + `::int + 2)::bigint
              ELSE ft.id END AS team_id,
         t.tokens, t.actual_cost
  FROM t
  LEFT JOIN gatex_members fm ON fm.native_user_id = t.user_id
  LEFT JOIN gatex_teams ft ON ft.id = fm.team_id AND ft.deleted_at IS NULL
)
SELECT g.team_id::text, COALESCE(tt.name, ''), '', '',
       COUNT(*), COALESCE(SUM(g.tokens), 0), COALESCE(SUM(g.actual_cost), 0)
FROM g
LEFT JOIN gatex_teams tt ON tt.id = g.team_id
GROUP BY 1, 2`
	default:
		return `SELECT t.model, t.model, '', '', ` + taskFigureCols + `
FROM t
GROUP BY 1`
	}
}

// TaskBreakdown splits the calls of one task in [start, end) matching f.
func (s *Service) TaskBreakdown(ctx context.Context, start, end time.Time, f DashboardFilter, q TaskBreakdownQuery) (*TaskBreakdownResult, error) {
	if err := checkRange(start, end); err != nil {
		return nil, err
	}
	switch q.By {
	case TaskByModel, TaskByUser:
		q.Level = 0
	case TaskByTeam:
		if q.Level < 0 || q.Level > TaskMaxTeamLevel {
			return nil, fmt.Errorf("gatex usage: task breakdown: level %d out of range", q.Level)
		}
	default:
		return nil, fmt.Errorf("gatex usage: task breakdown: unknown dimension %q", q.By)
	}
	cond, args := f.where([]any{start, end, q.Tag}, "ul.model")
	levelParam := ""
	if q.By == TaskByTeam {
		args = append(args, q.Level)
		levelParam = "$" + strconv.Itoa(len(args))
	}
	query := fmt.Sprintf(taskBreakdownBase, cond) + taskBreakdownSQL(q, levelParam)
	var groups []TaskGroup
	err := s.readTx(ctx, DashboardQueryTimeout, func(ctx context.Context, tx *sql.Tx) error {
		return eachRow(ctx, tx, func(rs *sql.Rows) error {
			var g TaskGroup
			if err := rs.Scan(&g.Key, &g.Name, &g.Detail, &g.Team, &g.Requests, &g.TotalTokens, &g.ActualCost); err != nil {
				return err
			}
			groups = append(groups, g)
			return nil
		}, query, args...)
	})
	if err != nil {
		return nil, fmt.Errorf("gatex usage: task breakdown: %w", err)
	}
	return buildTaskBreakdown(q, groups), nil
}

// buildTaskBreakdown orders the groups by cost and folds the tail into Others.
func buildTaskBreakdown(q TaskBreakdownQuery, groups []TaskGroup) *TaskBreakdownResult {
	out := &TaskBreakdownResult{Tag: q.Tag, By: q.By, Level: q.Level, Groups: []TaskGroup{}}
	sortGroups(groups)
	for i, g := range groups {
		out.Total.add(g.TaskFigures)
		if i < TaskBreakdownLimit {
			out.Groups = append(out.Groups, g)
			continue
		}
		out.Others.add(g.TaskFigures)
		out.OtherGroups++
	}
	return out
}

func sortGroups(groups []TaskGroup) {
	sort.Slice(groups, func(i, j int) bool {
		return figuresBefore(groups[i].TaskFigures, groups[j].TaskFigures, groups[i].Key, groups[j].Key)
	})
}
