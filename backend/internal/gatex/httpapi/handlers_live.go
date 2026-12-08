package httpapi

import (
	"context"
	"log/slog"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/Wei-Shaw/sub2api/internal/gatex/live"
	"github.com/Wei-Shaw/sub2api/internal/gatex/usage"
	"github.com/Wei-Shaw/sub2api/internal/pkg/response"
	"github.com/Wei-Shaw/sub2api/internal/util/logredact"
)

// GET /admin/dashboard/live: the requests in flight right now on every
// instance, and the latency of the last few minutes with and without them.
//
// Every other dashboard figure comes from usage_logs, which is written when a
// request ends: a backlog of stuck requests is invisible there until they end,
// and the percentiles of the requests that did end stay pretty meanwhile. This
// answer is never cached.
//
// Query: model (optional, exact; the requested model for the in-flight
// requests, the raw usage_logs.model for the finished ones), group_id
// (optional; the group of the caller's API key for the in-flight requests,
// usage_logs.group_id for the finished ones), window_minutes (1..60,
// default 5: the finished requests the latency covers) and latency (default
// 1; 0 skips the finished requests: latency is null, for a reader that wants
// the in-flight requests alone).

// LiveSource is the deployment's in-flight requests (*live.Cluster).
type LiveSource interface {
	Collect(ctx context.Context) *live.Collected
}

// liveLatencyTimeout bounds the reads of one live answer.
const liveLatencyTimeout = 5 * time.Second

type liveAccount struct {
	AccountID int64  `json:"account_id"`
	Name      string `json:"name"`
	Platform  string `json:"platform"`
	Deleted   bool   `json:"deleted"`
	// Concurrency is the account's slots in use (every model), null when unknown.
	Concurrency *int        `json:"concurrency"`
	Counts      live.Counts `json:"counts"`
}

type liveModel struct {
	Model    string        `json:"model"`
	Counts   live.Counts   `json:"counts"`
	Accounts []liveAccount `json:"accounts"`
}

type liveOldest struct {
	live.OldestRequest
	AccountName string `json:"account_name"`
}

type liveResp struct {
	At    time.Time `json:"at"`
	Scope string    `json:"scope"`
	// Instances is how many gateway instances the answer covers; Unpublished
	// the requests other instances had beyond what they publish.
	Instances   int    `json:"instances"`
	Unpublished int    `json:"unpublished"`
	Warning     string `json:"warning,omitempty"`
	// StallAfterMs: without output that long a request counts as silent.
	StallAfterMs  int64  `json:"stall_after_ms"`
	Model         string `json:"model"`
	GroupID       int64  `json:"group_id"`
	WindowMinutes int    `json:"window_minutes"`

	Totals live.Counts  `json:"totals"`
	Models []liveModel  `json:"models"`
	Oldest []liveOldest `json:"oldest"`
	// Latency is null when the finished requests could not be read
	// (LatencyError says why); the in-flight figures stand on their own.
	Latency      *usage.LiveLatency `json:"latency"`
	LatencyError string             `json:"latency_error,omitempty"`
}

func liveWindow(c *gin.Context) (time.Duration, bool) {
	raw := strings.TrimSpace(c.Query("window_minutes"))
	if raw == "" {
		return usage.DefaultLiveWindow, true
	}
	n, err := strconv.Atoi(raw)
	if err != nil || n < 1 || time.Duration(n)*time.Minute > usage.MaxLiveWindow {
		failReason(c, http.StatusBadRequest, ReasonInvalidRequest, "window_minutes must be 1..60")
		return 0, false
	}
	return time.Duration(n) * time.Minute, true
}

func (a *API) dashboardLive(c *gin.Context) {
	model, ok := queryText(c, "model", 200)
	if !ok {
		return
	}
	groupID, ok := queryID(c, "group_id")
	if !ok {
		return
	}
	window, ok := liveWindow(c)
	if !ok {
		return
	}
	withLatency := true
	if c.Query("latency") != "" {
		if withLatency, ok = queryBool(c, "latency"); !ok {
			return
		}
	}
	ctx, cancel := context.WithTimeout(c.Request.Context(), liveLatencyTimeout)
	defer cancel()

	col := a.d.Live.Collect(ctx)
	reqs := live.Select(col.Requests, live.Filter{Model: model, GroupID: groupID})
	sum := live.Summarize(reqs, col.At)
	out := liveResp{
		At: col.At, Scope: col.Scope, Instances: col.Instances, Unpublished: col.Unpublished, Warning: col.Warning,
		StallAfterMs: live.StallAfter.Milliseconds(), Model: model, GroupID: groupID, WindowMinutes: int(window / time.Minute),
		Totals: sum.Totals, Models: make([]liveModel, 0, len(sum.Models)), Oldest: make([]liveOldest, 0, len(sum.Oldest)),
	}

	if withLatency {
		samples := live.InflightSamples(reqs, col.At)
		lat, err := a.d.Usage.LiveLatency(ctx, col.At.Add(-window), col.At, usage.DashboardFilter{Model: model, GroupID: groupID}, usage.InflightValues{
			TTFT: samples.TTFT, TTFTCensored: samples.TTFTCensored, Duration: samples.Duration, TPOT: samples.TPOT,
		})
		if err != nil {
			out.LatencyError = "the finished requests could not be read"
			liveWarn(c, "reading the finished requests failed", err)
		} else {
			out.Latency = lat
		}
	}

	ids := liveAccountIDs(sum)
	refs, err := a.d.Usage.AccountRefs(ctx, ids)
	if err != nil {
		liveWarn(c, "reading the account names failed", err)
		refs = map[int64]usage.AccountRef{}
	}
	var load map[int64]int
	if a.d.AccountLoad != nil && len(ids) > 0 {
		if load, err = a.d.AccountLoad.GetAccountConcurrencyBatch(ctx, ids); err != nil {
			liveWarn(c, "reading the account concurrency failed", err)
			load = nil
		}
	}
	for _, m := range sum.Models {
		lm := liveModel{Model: m.Model, Counts: m.Counts, Accounts: make([]liveAccount, 0, len(m.Accounts))}
		for _, acc := range m.Accounts {
			la := liveAccount{AccountID: acc.AccountID, Counts: acc.Counts}
			if r, ok := refs[acc.AccountID]; ok {
				la.Name, la.Platform, la.Deleted = r.Name, r.Platform, r.Deleted
			}
			if n, ok := load[acc.AccountID]; ok && acc.AccountID > 0 {
				la.Concurrency = &n
			}
			lm.Accounts = append(lm.Accounts, la)
		}
		out.Models = append(out.Models, lm)
	}
	for _, o := range sum.Oldest {
		out.Oldest = append(out.Oldest, liveOldest{OldestRequest: o, AccountName: refs[o.AccountID].Name})
	}
	c.Header("Cache-Control", "no-store")
	response.Success(c, out)
}

// liveAccountIDs are the assigned accounts of a summary, ascending.
func liveAccountIDs(s live.Summary) []int64 {
	seen := map[int64]bool{}
	for _, m := range s.Models {
		for _, a := range m.Accounts {
			if a.AccountID > 0 {
				seen[a.AccountID] = true
			}
		}
	}
	for _, o := range s.Oldest {
		if o.AccountID > 0 {
			seen[o.AccountID] = true
		}
	}
	ids := make([]int64, 0, len(seen))
	for id := range seen {
		ids = append(ids, id)
	}
	sort.Slice(ids, func(i, j int) bool { return ids[i] < ids[j] })
	return ids
}

func liveWarn(c *gin.Context, what string, err error) {
	slog.Warn("gatex: live dashboard: "+what, "request_id", requestID(c), "error", logredact.RedactText(err.Error()))
}
