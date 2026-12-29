package reqlog

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"slices"
	"sort"
	"strings"
	"time"
)

// Retention deletes the documents older than the configured number of days,
// once a day at 02:00 Beijing time, the way AIStack's call-log retention does
// (modules/sub2api/call_log_retention*.go):
//
//   - the daily trigger is a gatex/jobs cron schedule (Asia/Shanghai 02:00);
//     the one replica that wins the PostgreSQL advisory lock acts, so one
//     round runs per day whatever the number of instances. A replica that was
//     down at 02:00 catches the latest window up on its next start
//     (CatchupLatestOnly);
//   - the deletion is one asynchronous _delete_by_query over the monthly
//     indices (range @timestamp < cutoff), tagged with an X-Opaque-Id so that a
//     round whose submission answer was lost finds its task again; the task is
//     polled by an asynchronous gatex/jobs observer until it completes and its
//     counts are stored. The observer schedules its successor while the task
//     runs, so no hand-written ticker races the daily round.
//
// Unlike AIStack, a round whose outcome cannot be established is closed with
// an error instead of pausing the cleanup for good: deleting old documents a
// second time the next night is harmless.
type Retention struct {
	svc   *Service
	store RetentionStore
	log   *slog.Logger
}

// retentionLocation is fixed UTC+8 (Beijing time), like AIStack's.
var retentionLocation = time.FixedZone("UTC+8", 8*60*60)

// Messages stored for the operator (shown on the 系统设置 page as they are).
const (
	retentionMsgPartial     = "部分日志未清理成功，将在次日凌晨2点重试"
	retentionMsgUnconfirmed = "上一轮清理结果无法确认，将在次日凌晨2点重试"
	retentionMsgPollFailed  = "清理任务状态读取失败，正在重试"
	retentionMsgSubmitFail  = "清理任务提交失败，将在次日凌晨2点重试"
	retentionMsgSubmitUnk   = "清理提交结果未确认，正在核对已有任务"
	retentionMsgMapping     = "日志时间字段映射不是日期类型，未执行清理"
)

// retentionTimeout bounds one tick (every Elasticsearch call of it included).
// It bounds the Elasticsearch calls of one observation; the job that runs the
// observation carries its own, larger, worker timeout.
const retentionTimeout = 30 * time.Second

// RetentionPollInterval is how long the daily round's asynchronous observer
// waits between two checks of the running Elasticsearch task.
const RetentionPollInterval = 15 * time.Second

// deleteRequestsPerSecond throttles the deletion (documents per second).
const deleteRequestsPerSecond = 1000

// NewRetention builds the worker over the service's Elasticsearch client.
func (s *Service) NewRetention(store RetentionStore) *Retention {
	return &Retention{svc: s, store: store, log: s.log}
}

// errRetentionBusy is returned when the daily trigger could not take the
// advisory lock: another instance is starting or observing a round, and the
// trigger must be retried rather than silently skipped for the day.
var errRetentionBusy = errors.New("reqlog: the retention row is locked by another instance")

// StartDailyRound starts a round whatever the time of day; it is what the
// gatex/jobs schedule calls at 02:00 (and on a latest_only catch-up after a
// missed one). A round already running is observed instead of being
// overwritten. The returned bool reports whether a round is still running
// afterwards, i.e. whether the asynchronous poll must keep observing it.
func (r *Retention) StartDailyRound(ctx context.Context, now time.Time) (running bool, err error) {
	ctx, cancel := context.WithTimeout(ctx, retentionTimeout)
	defer cancel()
	ran := false
	err = r.store.Locked(ctx, func(st *RetentionState, save func() error) error {
		ran = true
		if st.Running {
			running = true
			if err := r.observe(ctx, st, save, now); err != nil {
				return err
			}
			running = st.Running
			return nil
		}
		if !st.Enabled || st.Days < MinRetentionDays {
			return nil
		}
		if err := r.startRound(ctx, st, save, now); err != nil {
			return err
		}
		running = st.Running
		return nil
	})
	if err != nil {
		return false, err
	}
	if !ran {
		// Another instance holds the lock. Keep observing its round, but never
		// start a round from here: that instance owns the start.
		st, readErr := r.store.Read(ctx)
		if readErr != nil {
			return false, readErr
		}
		if st.Running {
			return true, nil
		}
		return false, errRetentionBusy
	}
	return running, nil
}

// Poll observes the running round once and reports whether it is still
// running. It never starts a round: that is the daily trigger's job.
func (r *Retention) Poll(ctx context.Context, now time.Time) (running bool, err error) {
	ctx, cancel := context.WithTimeout(ctx, retentionTimeout)
	defer cancel()
	ran := false
	err = r.store.Locked(ctx, func(st *RetentionState, save func() error) error {
		ran = true
		if !st.Running {
			return nil
		}
		running = true
		if err := r.observe(ctx, st, save, now); err != nil {
			return err
		}
		running = st.Running
		return nil
	})
	if err != nil {
		return false, err
	}
	if !ran {
		// Another instance holds the lock: read the shared row to decide
		// whether the observer chain must continue instead of stopping on a
		// lock collision.
		st, readErr := r.store.Read(ctx)
		if readErr != nil {
			return false, readErr
		}
		return st.Running, nil
	}
	return running, nil
}

// Tick is one check: observe a running round, or start today's when it is due.
// Production drives StartDailyRound and Poll through gatex/jobs; Tick remains
// the single-call entry point the unit tests exercise.
func (r *Retention) Tick(ctx context.Context, now time.Time) error {
	return r.store.Locked(ctx, func(st *RetentionState, save func() error) error {
		if st.Running {
			return r.observe(ctx, st, save, now)
		}
		if !st.Enabled || st.Days < MinRetentionDays {
			return nil
		}
		if !retentionDue(now, st) {
			return nil
		}
		return r.startRound(ctx, st, save, now)
	})
}

// retentionDue: within the 02:00 minute (UTC+8), and no round started or
// finished since today's 02:00.
func retentionDue(now time.Time, st *RetentionState) bool {
	local := now.In(retentionLocation)
	if local.Hour() != 2 || local.Minute() != 0 {
		return false
	}
	due := time.Date(local.Year(), local.Month(), local.Day(), 2, 0, 0, 0, retentionLocation)
	return (st.StartedAt == nil || st.StartedAt.Before(due)) && (st.FinishedAt == nil || st.FinishedAt.Before(due))
}

// NextRetentionRun is the next 02:00 (UTC+8) after now.
func NextRetentionRun(now time.Time) time.Time {
	local := now.In(retentionLocation)
	next := time.Date(local.Year(), local.Month(), local.Day(), 2, 0, 0, 0, retentionLocation)
	if !next.After(now) {
		next = next.AddDate(0, 0, 1)
	}
	return next.UTC()
}

// startRound saves the round before submitting the deletion, so a lost answer
// is recovered by its opaque id instead of being submitted again.
func (r *Retention) startRound(ctx context.Context, st *RetentionState, save func() error, now time.Time) error {
	cutoff := now.Add(-time.Duration(st.Days) * 24 * time.Hour)
	opaque, err := newOpaqueID()
	if err != nil {
		return err
	}
	st.StartedAt, st.Cutoff, st.FinishedAt = &now, &cutoff, nil
	st.Running, st.NeedsAttention = true, false
	st.Deleted, st.MissingTimestamp, st.Error = 0, 0, ""
	st.TaskID, st.OpaqueID = "", opaque
	if err := save(); err != nil {
		return err
	}
	r.log.Info("gatex reqlog: retention round started", "cutoff", cutoff.Format(time.RFC3339), "pattern", r.svc.indexWildcard(), "legacy_patterns", r.svc.cfg.LegacyIndexPatterns)
	task, missing, err := r.svc.startDeletion(ctx, opaque, cutoff)
	st.MissingTimestamp = missing
	st.TaskID = task
	switch {
	case errors.Is(err, errRetentionSubmitUnknown):
		st.NeedsAttention = true
		st.Error = retentionMsgSubmitUnk
		return save()
	case errors.Is(err, errRetentionMapping):
		return finishRetention(st, save, now, retentionResult{Complete: true, Failed: true}, retentionMsgMapping)
	case err != nil:
		r.log.Warn("gatex reqlog: retention round could not be submitted", "error", err)
		return finishRetention(st, save, now, retentionResult{Complete: true, Failed: true}, retentionMsgSubmitFail)
	case task == "":
		// No index holds documents: nothing to delete.
		return finishRetention(st, save, now, retentionResult{Complete: true}, "")
	}
	return save()
}

// observe follows the running round until its task completes.
func (r *Retention) observe(ctx context.Context, st *RetentionState, save func() error, now time.Time) error {
	if st.TaskID == "" {
		task, err := r.svc.findDeletion(ctx, st.OpaqueID)
		if err != nil {
			return err
		}
		if task == "" {
			// Never submitted, or already finished without its answer: the
			// outcome is unknown, and the next night deletes the rest.
			return finishRetention(st, save, now, retentionResult{Complete: true, Failed: true}, retentionMsgUnconfirmed)
		}
		st.TaskID, st.NeedsAttention, st.Error = task, false, ""
		if err := save(); err != nil {
			return err
		}
	}
	res, err := r.svc.pollDeletion(ctx, st.TaskID)
	switch {
	case errors.Is(err, errRetentionTaskGone):
		return finishRetention(st, save, now, retentionResult{Complete: true, Failed: true}, retentionMsgUnconfirmed)
	case err != nil:
		st.NeedsAttention = true
		st.Error = retentionMsgPollFailed
		return save()
	case !res.Complete:
		st.NeedsAttention, st.Error = false, ""
		return save()
	}
	if err := finishRetention(st, save, now, res, ""); err != nil {
		return err
	}
	r.log.Info("gatex reqlog: retention round finished", "deleted", res.Deleted, "missing_timestamp", st.MissingTimestamp,
		"failed", res.Failed, "conflicts", res.Conflicts)
	return nil
}

func finishRetention(st *RetentionState, save func() error, now time.Time, res retentionResult, msg string) error {
	st.Running, st.NeedsAttention = false, false
	st.FinishedAt = &now
	st.Deleted = res.Deleted
	st.Error = msg
	if msg == "" && (res.Failed || res.Conflicts > 0) {
		st.Error = retentionMsgPartial
	}
	if st.Error == "" {
		st.LastSuccessAt = &now
	}
	return save()
}

func newOpaqueID() (string, error) {
	b := make([]byte, 12)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return "gatex-reqlog-retention-" + hex.EncodeToString(b), nil
}

/* ---- Elasticsearch ---- */

var (
	errRetentionSubmitUnknown = errors.New("reqlog: the outcome of the deletion request is unknown")
	errRetentionMapping       = errors.New("reqlog: @timestamp is not mapped as a date")
	errRetentionTaskGone      = errors.New("reqlog: the deletion task is gone")
)

// retentionResult is the outcome of a deletion task; no Elasticsearch error
// text or document content is kept.
type retentionResult struct {
	Complete  bool
	Failed    bool
	Deleted   int64
	Conflicts int64
}

// esStatusError is a non-2xx Elasticsearch answer.
type esStatusError struct{ status int }

func (e *esStatusError) Error() string { return fmt.Sprintf("elasticsearch answered %d", e.status) }

// esJSON sends one request and decodes a bounded answer into out (nil: drop
// it). The error never carries the answer or credentials.
func (s *Service) esJSON(ctx context.Context, method, path, opaque string, body, out any) error {
	var raw []byte
	if body != nil {
		var err error
		if raw, err = json.Marshal(body); err != nil {
			return err
		}
	}
	req, err := s.newRequest(ctx, method, path, raw, "application/json")
	if err != nil {
		return err
	}
	if opaque != "" {
		req.Header.Set("X-Opaque-Id", opaque)
	}
	resp, err := s.client.Do(req)
	if err != nil {
		return errors.New("elasticsearch request failed")
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 1<<16))
		return &esStatusError{status: resp.StatusCode}
	}
	if out == nil {
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 1<<16))
		return nil
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 4<<20)).Decode(out); err != nil {
		return errors.New("unreadable elasticsearch answer")
	}
	return nil
}

// retentionIndices are the existing monthly indices of the current and the
// legacy patterns (names that are exactly prefix + yyyy.mm). A closed one
// stops the round. AIStack resolves them with _resolve/index (Elasticsearch
// 7.9+); _cat/indices answers the same on every supported version and on
// OpenSearch.
func (s *Service) retentionIndices(ctx context.Context) ([]string, error) {
	var names []string
	for _, prefix := range s.cfg.readPrefixes() {
		got, err := s.prefixIndices(ctx, prefix)
		if err != nil {
			return nil, err
		}
		for _, n := range got {
			if !slices.Contains(names, n) {
				names = append(names, n)
			}
		}
	}
	sort.Strings(names)
	if len(names) > 1024 {
		return nil, errors.New("too many request-log indices")
	}
	return names, nil
}

// prefixIndices are the existing monthly indices of one prefix.
func (s *Service) prefixIndices(ctx context.Context, prefix string) ([]string, error) {
	var res []struct {
		Index  string `json:"index"`
		Status string `json:"status"`
	}
	err := s.esJSON(ctx, http.MethodGet, "/_cat/indices/"+url.PathEscape(prefix+"*")+"?format=json&h=index,status&expand_wildcards=all", "", nil, &res)
	var se *esStatusError
	if errors.As(err, &se) && se.status == http.StatusNotFound {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var names []string
	for _, idx := range res {
		month, ok := strings.CutPrefix(idx.Index, prefix)
		if !ok {
			continue
		}
		if t, err := time.Parse(indexMonthLayout, month); err != nil || t.Format(indexMonthLayout) != month {
			continue
		}
		if idx.Status == "close" || idx.Status == "closed" {
			return nil, fmt.Errorf("index %s is closed", idx.Index)
		}
		names = append(names, idx.Index)
	}
	return names, nil
}

// startDeletion submits the asynchronous deletion of the documents older than
// cutoff. It returns the task ("" when there is nothing to delete) and how many
// documents have no @timestamp (they are never deleted).
func (s *Service) startDeletion(ctx context.Context, opaque string, cutoff time.Time) (string, int64, error) {
	names, err := s.retentionIndices(ctx)
	if err != nil || len(names) == 0 {
		return "", 0, err
	}
	escaped := make([]string, len(names))
	for i, n := range names {
		escaped[i] = url.PathEscape(n)
	}
	target := "/" + strings.Join(escaped, ",")
	missing, err := s.checkTimestamps(ctx, target)
	if err != nil {
		return "", 0, err
	}
	query := map[string]any{"query": map[string]any{"range": map[string]any{
		"@timestamp": map[string]any{"lt": cutoff.UTC().Format(time.RFC3339Nano)},
	}}}
	var res struct {
		Task string `json:"task"`
	}
	path := fmt.Sprintf("%s/_delete_by_query?wait_for_completion=false&conflicts=proceed&requests_per_second=%d&refresh=true",
		target, deleteRequestsPerSecond)
	if err := s.esJSON(ctx, http.MethodPost, path, opaque, query, &res); err != nil {
		var se *esStatusError
		// A 4xx is a refusal; a transport error, a 5xx or an unreadable answer
		// may have created the task.
		if errors.As(err, &se) && se.status >= 400 && se.status < 500 {
			return "", missing, err
		}
		return "", missing, errRetentionSubmitUnknown
	}
	if res.Task == "" {
		return "", missing, errRetentionSubmitUnknown
	}
	return res.Task, missing, nil
}

// checkTimestamps refuses a mapping where @timestamp is not a date (a range on
// text would delete the wrong documents) and counts the documents without one.
func (s *Service) checkTimestamps(ctx context.Context, target string) (int64, error) {
	var caps struct {
		Fields map[string]map[string]json.RawMessage `json:"fields"`
	}
	if err := s.esJSON(ctx, http.MethodGet, target+"/_field_caps?fields=%40timestamp&include_unmapped=true", "", nil, &caps); err != nil {
		return 0, err
	}
	for kind := range caps.Fields["@timestamp"] {
		if kind != "date" && kind != "date_nanos" && kind != "unmapped" {
			return 0, errRetentionMapping
		}
	}
	var count struct {
		Count  int64 `json:"count"`
		Shards struct {
			Failed int `json:"failed"`
		} `json:"_shards"`
	}
	query := map[string]any{"query": map[string]any{"bool": map[string]any{
		"must_not": []any{map[string]any{"exists": map[string]any{"field": "@timestamp"}}},
	}}}
	if err := s.esJSON(ctx, http.MethodPost, target+"/_count", "", query, &count); err != nil {
		return 0, err
	}
	if count.Shards.Failed > 0 {
		return 0, errors.New("incomplete timestamp count")
	}
	return count.Count, nil
}

// findDeletion finds the running deletion task submitted with opaque.
func (s *Service) findDeletion(ctx context.Context, opaque string) (string, error) {
	var res struct {
		NodeFailures []json.RawMessage `json:"node_failures"`
		TaskFailures []json.RawMessage `json:"task_failures"`
		Tasks        []struct {
			Node    string            `json:"node"`
			ID      int64             `json:"id"`
			Headers map[string]string `json:"headers"`
		} `json:"tasks"`
	}
	if err := s.esJSON(ctx, http.MethodGet, "/_tasks?actions=indices%3Adata%2Fwrite%2Fdelete%2Fbyquery&detailed=true&group_by=none", "", nil, &res); err != nil {
		return "", err
	}
	if len(res.NodeFailures) > 0 || len(res.TaskFailures) > 0 {
		return "", errors.New("incomplete task listing")
	}
	found := ""
	for _, t := range res.Tasks {
		if opaque != "" && t.Headers["X-Opaque-Id"] == opaque {
			if found != "" {
				return "", errors.New("more than one retention task")
			}
			found = fmt.Sprintf("%s:%d", t.Node, t.ID)
		}
	}
	return found, nil
}

// pollDeletion reads the state of a deletion task.
func (s *Service) pollDeletion(ctx context.Context, task string) (retentionResult, error) {
	var res struct {
		Completed bool            `json:"completed"`
		Error     json.RawMessage `json:"error"`
		Response  *struct {
			Deleted   int64             `json:"deleted"`
			Conflicts int64             `json:"version_conflicts"`
			TimedOut  bool              `json:"timed_out"`
			Failures  []json.RawMessage `json:"failures"`
		} `json:"response"`
	}
	err := s.esJSON(ctx, http.MethodGet, "/_tasks/"+url.PathEscape(task), "", nil, &res)
	var se *esStatusError
	if errors.As(err, &se) && se.status == http.StatusNotFound {
		return retentionResult{}, errRetentionTaskGone
	}
	if err != nil {
		return retentionResult{}, err
	}
	out := retentionResult{Complete: res.Completed}
	if !res.Completed {
		return out, nil
	}
	out.Failed = len(res.Error) > 0 && string(res.Error) != "null"
	if res.Response == nil {
		out.Failed = true
		return out, nil
	}
	out.Deleted, out.Conflicts = res.Response.Deleted, res.Response.Conflicts
	out.Failed = out.Failed || res.Response.TimedOut || len(res.Response.Failures) > 0
	return out, nil
}
