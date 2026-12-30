// Package usage aggregates upstream usage for a team or a team subtree.
//
// MVP (design section 8): collect the upstream user ids of every member row
// under the team (disabled, removed and purged members included, so history
// stays complete; upstream-admin rows are left out for non-platform callers),
// ask upstream's DashboardService.GetBatchUserUsageStats for
// them in chunks, and sum in Go. The SQL, the success filter
// (usage_logs.actual_cost > 0) and the platform attribution stay upstream's.
//
// Range semantics inherited from upstream (usage_log_repo_stats.go): a log
// counts toward Cost when start <= created_at < end (start inclusive, end
// exclusive, compared as TIMESTAMPTZ instants, so the caller's time zone only
// matters in how it builds start/end). TodayCost is independent of the range:
// logs with created_at >= start of today in the server's configured timezone
// (pkg/timezone.Today), with no upper bound.
//
// Upstream's batch stats expose actual cost only, so request and token counts
// come from a read-only aggregate query of this package (metrics.go) over the
// same id sets, ranges and chunks. Its semantics are those of upstream's own
// per-user usage stats (UserDashboardStats / GetUserStatsAggregated): every
// usage_logs row of the user in [start, end) counts as a request (no success
// filter) and the token fields are summed as stored.
package usage

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"strings"
	"sync/atomic"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/gatex/domain"
	"github.com/Wei-Shaw/sub2api/internal/gatex/store"
	"github.com/Wei-Shaw/sub2api/internal/pkg/usagestats"
)

const (
	// MaxRange is the longest accepted end-start span.
	MaxRange = 93 * 24 * time.Hour
	// ChunkSize is the largest id list sent to one upstream call.
	ChunkSize = 500
)

var (
	// ErrInvalidRange: start is zero or end is not after start.
	ErrInvalidRange = errors.New("gatex usage: end must be after start")
	// ErrRangeTooLarge: the range exceeds MaxRange.
	ErrRangeTooLarge = errors.New("gatex usage: time range exceeds 93 days")
)

// BatchStatsSource is satisfied by *service.DashboardService.
type BatchStatsSource interface {
	GetBatchUserUsageStats(ctx context.Context, userIDs []int64, startTime, endTime time.Time) (map[int64]*usagestats.BatchUserUsageStats, error)
}

// Service computes team-scoped usage.
type Service struct {
	st      *store.Store
	src     BatchStatsSource
	metrics MetricsSource
	// body is the request-body read configuration (body.go); nil = disabled.
	body atomic.Pointer[BodyAccess]
	// opsPolicy says whether ops_error_logs can be trusted (model_providers.go).
	opsPolicy OpsPolicy
	// now is the clock of the calendar-day statistics (tests replace it).
	now func() time.Time
	// tagging remembers when task tagging went live (task_stats.go).
	tagging atomic.Pointer[taggingSinceMemo]
	// rollupRead turns the three-layer operations-report read on
	// (gatex.usage.hourly_rollup_enabled, #180). Off means every report read
	// scans usage_logs exactly as before.
	rollupRead atomic.Bool
}

// SetUsageRollupEnabled turns the three-layer read path of the operations report
// on or off (gatex.usage.hourly_rollup_enabled, wire.go). Off is the untouched
// raw usage_logs path, the one-way fallback of #180.
func (s *Service) SetUsageRollupEnabled(on bool) { s.rollupRead.Store(on) }

// usageRollupEnabled reports whether the report reads may use the rollup.
func (s *Service) usageRollupEnabled() bool { return s.rollupRead.Load() }

// RollupOnly reports whether the operations report reads the rollup summaries
// only (#197): usage_logs is never scanned, and a running period is cut at the
// Event-Time Watermark. Off is the untouched raw usage_logs path of #180.
func (s *Service) RollupOnly() bool { return s.usageRollupEnabled() }

// New builds a Service whose request and token counts are read from the
// store's database.
func New(st *store.Store, src BatchStatsSource) *Service {
	return &Service{st: st, src: src, metrics: sqlMetrics{db: st.DB()}, opsPolicy: OpsPolicy{HardEnabled: true}, now: time.Now}
}

// PlatformCost is a cost split by upstream's effective platform.
type PlatformCost struct {
	Platform  string  `json:"platform"`
	Cost      float64 `json:"cost"`
	TodayCost float64 `json:"today_cost"`
}

// MemberUsage is one membership's usage (one upstream user row).
type MemberUsage struct {
	MemberID     int64          `json:"member_id"`
	NativeUserID int64          `json:"native_user_id"`
	GatexUserID  int64          `json:"gatex_user_id"`
	Email        string         `json:"email"`
	DisplayName  string         `json:"display_name"`
	TeamID       int64          `json:"team_id"`
	TeamCode     string         `json:"team_code"`
	MemberStatus string         `json:"member_status"`
	Cost         float64        `json:"cost"`
	TodayCost    float64        `json:"today_cost"`
	ByPlatform   []PlatformCost `json:"by_platform,omitempty"`
	Metrics
	// Latency is the member's TTFT and TPOT over the range; absent when the
	// member made no request in it.
	Latency *UserLatency `json:"latency,omitempty"`
}

// TeamCost is one team's usage inside a subtree query. Cost counts the team's
// own members only; SubtreeCost also counts every descendant team.
type TeamCost struct {
	TeamID      int64   `json:"team_id"`
	Code        string  `json:"code"`
	Name        string  `json:"name"`
	Path        string  `json:"path"`
	Cost        float64 `json:"cost"`
	TodayCost   float64 `json:"today_cost"`
	SubtreeCost float64 `json:"subtree_cost"`
	// Metrics counts the team's own members only (like Cost).
	Metrics
}

// TeamUsageResult is the answer of TeamUsage: cost (upstream's batch stats) and
// request/token counts (metrics.go) over the same rows.
type TeamUsageResult struct {
	TotalCost float64 `json:"total_cost"`
	// TodayCost is not limited by the requested range (see package doc).
	TodayCost float64 `json:"today_cost"`
	// UnlistedCost is the part of TotalCost that belongs to soft-deleted member
	// rows or soft-deleted teams, which have no row in ByMember.
	UnlistedCost float64 `json:"unlisted_cost"`
	// UnlistedUsage is the same part of the request and token counts.
	UnlistedUsage Metrics        `json:"unlisted_usage"`
	ByPlatform    []PlatformCost `json:"by_platform,omitempty"`
	ByMember      []MemberUsage  `json:"by_member"`
	ByTeam        []TeamCost     `json:"by_team,omitempty"` // only with includeSubtree
	MemberCount   int            `json:"member_count"`
	// Metrics are the request and token totals of every counted member row.
	Metrics
}

// TeamUsage returns usage of teamID (and its descendants when includeSubtree)
// for logs in [start, end). The team must lie inside actorScopePath, otherwise
// domain.ErrNotFound (a team outside the actor's scope is indistinguishable
// from a missing one). Soft-deleted teams in scope remain readable.
//
// platform says whether the caller is the platform admin. Everyone else never
// sees (nor is charged for) member rows whose upstream user has role admin.
// Totals always cover the same set of rows with or without the subtree: every
// member row of the team(s), soft-deleted ones included.
func (s *Service) TeamUsage(ctx context.Context, actorScopePath string, platform bool, teamID int64, includeSubtree bool, start, end time.Time) (*TeamUsageResult, error) {
	if start.IsZero() || end.IsZero() || !end.After(start) {
		return nil, ErrInvalidRange
	}
	if end.Sub(start) > MaxRange {
		return nil, ErrRangeTooLarge
	}
	team, err := s.st.GetTeamByIDRaw(ctx, teamID)
	if err != nil {
		return nil, err
	}
	if !domain.InScope(actorScopePath, team.Path) {
		return nil, domain.ErrNotFound
	}

	opts := store.ListOpts{ExcludeUpstreamAdmins: !platform}
	members, err := s.listMembers(ctx, team, includeSubtree, opts)
	if err != nil {
		return nil, err
	}
	ids := make([]int64, 0, len(members))
	seen := make(map[int64]struct{}, len(members))
	add := func(id int64) {
		if _, dup := seen[id]; !dup {
			seen[id] = struct{}{}
			ids = append(ids, id)
		}
	}
	for _, m := range members {
		add(m.NativeUserID)
	}
	// Complete id set, including soft-deleted members (and teams in a subtree).
	var all []int64
	if includeSubtree {
		all, err = s.st.ListNativeUserIDsByScopeOpts(ctx, team.Path, opts)
	} else {
		all, err = s.st.ListNativeUserIDsByTeamOpts(ctx, team.ID, opts)
	}
	if err != nil {
		return nil, err
	}
	for _, id := range all {
		add(id)
	}

	res := &TeamUsageResult{ByMember: []MemberUsage{}, MemberCount: len(ids)}
	stats, err := s.fetch(ctx, ids, start, end)
	if err != nil {
		return nil, err
	}

	mstats, err := s.fetchMetrics(ctx, ids, start, end)
	if err != nil {
		return nil, err
	}
	// The listed members' latency (the unlisted rows have no row to show it on).
	memberIDs := make([]int64, 0, len(members))
	for _, m := range members {
		memberIDs = append(memberIDs, m.NativeUserID)
	}
	latency, err := s.fetchLatency(ctx, memberIDs, start, end)
	if err != nil {
		return nil, err
	}
	platforms := map[string]*PlatformCost{}
	listed := make(map[int64]struct{}, len(members))
	teamOwn := map[int64]*TeamCost{}
	var teams []TeamCost
	if includeSubtree {
		subtree, err := s.st.ListSubtree(ctx, team.Path, true)
		if err != nil {
			return nil, err
		}
		teams = make([]TeamCost, len(subtree))
		for i, t := range subtree {
			teams[i] = TeamCost{TeamID: t.ID, Code: t.Code, Name: t.Name, Path: t.Path}
			teamOwn[t.ID] = &teams[i]
		}
	}

	for _, id := range ids {
		res.add(mstats[id])
		st := stats[id]
		if st == nil {
			continue
		}
		res.TotalCost += st.TotalActualCost
		res.TodayCost += st.TodayActualCost
		for _, p := range st.ByPlatform {
			pc := platforms[p.Platform]
			if pc == nil {
				pc = &PlatformCost{Platform: p.Platform}
				platforms[p.Platform] = pc
			}
			pc.Cost += p.TotalActualCost
			pc.TodayCost += p.TodayActualCost
		}
	}
	for _, m := range members {
		listed[m.NativeUserID] = struct{}{}
		mu := MemberUsage{
			MemberID: m.ID, NativeUserID: m.NativeUserID, GatexUserID: m.GatexUserID,
			Email: m.User.Email, DisplayName: m.User.DisplayName,
			TeamID: m.TeamID, TeamCode: m.Team.Code, MemberStatus: m.Status,
		}
		if st := stats[m.NativeUserID]; st != nil {
			mu.Cost, mu.TodayCost = st.TotalActualCost, st.TodayActualCost
			for _, p := range st.ByPlatform {
				mu.ByPlatform = append(mu.ByPlatform, PlatformCost{Platform: p.Platform, Cost: p.TotalActualCost, TodayCost: p.TodayActualCost})
			}
		}
		mu.Metrics = mstats[m.NativeUserID]
		if l, ok := latency[m.NativeUserID]; ok {
			mu.Latency = &l
		}
		if tc := teamOwn[m.TeamID]; tc != nil {
			tc.Cost += mu.Cost
			tc.TodayCost += mu.TodayCost
			tc.add(mu.Metrics)
		}
		res.ByMember = append(res.ByMember, mu)
	}
	for _, id := range ids {
		if _, ok := listed[id]; ok {
			continue
		}
		if stats[id] != nil {
			res.UnlistedCost += stats[id].TotalActualCost
		}
		res.UnlistedUsage.add(mstats[id])
	}
	for _, p := range platforms {
		res.ByPlatform = append(res.ByPlatform, *p)
	}
	sort.Slice(res.ByPlatform, func(i, j int) bool { return res.ByPlatform[i].Platform < res.ByPlatform[j].Platform })
	sort.Slice(res.ByMember, func(i, j int) bool { return res.ByMember[i].MemberID < res.ByMember[j].MemberID })

	if includeSubtree {
		for i := range teams {
			for j := range teams {
				if strings.HasPrefix(teams[j].Path, teams[i].Path) {
					teams[i].SubtreeCost += teams[j].Cost
				}
			}
		}
		res.ByTeam = teams
	}
	return res, nil
}

// listMembers pages every non-deleted member row (all statuses) of the team,
// or of the team's whole subtree.
func (s *Service) listMembers(ctx context.Context, team *domain.Team, subtree bool, o store.ListOpts) ([]domain.MemberDetail, error) {
	var out []domain.MemberDetail
	for offset := 0; ; {
		p := store.Page{Limit: store.MaxPageSize, Offset: offset}
		var (
			rows  []domain.MemberDetail
			total int
			err   error
		)
		if subtree {
			rows, total, err = s.st.ListMembersByScopeOpts(ctx, team.Path, store.AllStatuses, p, o)
		} else {
			rows, total, err = s.st.ListMembersByTeamOpts(ctx, team.ID, store.AllStatuses, p, o)
		}
		if err != nil {
			return nil, err
		}
		out = append(out, rows...)
		offset += len(rows)
		if len(rows) == 0 || offset >= total {
			return out, nil
		}
	}
}

// fetch calls upstream in chunks of ChunkSize and merges the results.
func (s *Service) fetch(ctx context.Context, ids []int64, start, end time.Time) (map[int64]*usagestats.BatchUserUsageStats, error) {
	merged := make(map[int64]*usagestats.BatchUserUsageStats, len(ids))
	for i := 0; i < len(ids); i += ChunkSize {
		chunk := ids[i:min(i+ChunkSize, len(ids))]
		got, err := s.src.GetBatchUserUsageStats(ctx, chunk, start, end)
		if err != nil {
			return nil, fmt.Errorf("gatex usage: batch stats: %w", err)
		}
		for id, st := range got {
			merged[id] = st
		}
	}
	return merged, nil
}
