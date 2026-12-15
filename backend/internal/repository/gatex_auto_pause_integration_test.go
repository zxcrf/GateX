//go:build integration

package repository

import (
	"strconv"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/Wei-Shaw/sub2api/migrations"
)

// GateX: every automatic pause the repository stores lasts at most
// service.AutoPauseMaxDuration, and a running one is never moved later by
// another automatic write (gatex_auto_pause.go).

const autoPauseCapMigration = "gatex_0032_cap_auto_pause_5m.sql"

func (s *AccountRepoSuite) requireAutoPauseCapped(got *time.Time, before, after time.Time) {
	s.T().Helper()
	s.Require().NotNil(got)
	s.Require().WithinRange(*got, before.Add(service.AutoPauseMaxDuration).Add(-time.Second), after.Add(service.AutoPauseMaxDuration).Add(time.Second))
}

func (s *AccountRepoSuite) modelResetAt(a *service.Account, scope string) *time.Time {
	s.T().Helper()
	limits, _ := a.Extra["model_rate_limits"].(map[string]any)
	entry, _ := limits[scope].(map[string]any)
	raw, _ := entry["rate_limit_reset_at"].(string)
	if raw == "" {
		return nil
	}
	t, err := time.Parse(time.RFC3339, raw)
	s.Require().NoError(err)
	return &t
}

// shiftPauses moves every stored deadline of the account back by d, as if d
// had passed.
func (s *AccountRepoSuite) shiftPauses(id int64, d time.Duration) {
	s.T().Helper()
	interval := d.String()
	_, err := s.repo.sql.ExecContext(s.ctx, `
		UPDATE accounts SET
			rate_limited_at = rate_limited_at - $2::interval,
			rate_limit_reset_at = rate_limit_reset_at - $2::interval,
			overload_until = overload_until - $2::interval,
			temp_unschedulable_until = temp_unschedulable_until - $2::interval,
			extra = CASE WHEN jsonb_typeof(extra->'model_rate_limits') = 'object' THEN jsonb_set(extra, '{model_rate_limits}', (
				SELECT COALESCE(jsonb_object_agg(e.key, jsonb_set(e.value, '{rate_limit_reset_at}',
					to_jsonb(to_char(((e.value->>'rate_limit_reset_at')::timestamptz - $2::interval) AT TIME ZONE 'UTC', 'YYYY-MM-DD"T"HH24:MI:SS"Z"')))), '{}'::jsonb)
				FROM jsonb_each(extra->'model_rate_limits') e)) ELSE extra END
		WHERE id = $1`, id, interval)
	s.Require().NoError(err)
}

func (s *AccountRepoSuite) TestAutoPause_ModelNotFoundPausesOnlyThatModelForFiveMinutes() {
	account := mustCreateAccount(s.T(), s.client, &service.Account{Name: "auto-pause-404", Platform: service.PlatformOpenAI, Type: service.AccountTypeAPIKey})
	const model = "deepseek-v4.1-flash-1017"

	before := time.Now()
	s.Require().NoError(s.repo.SetModelRateLimit(s.ctx, account.ID, model, before.Add(30*time.Minute), "upstream_404_model_not_found"))
	after := time.Now()

	got, err := s.repo.GetByID(s.ctx, account.ID)
	s.Require().NoError(err)
	s.requireAutoPauseCapped(s.modelResetAt(got, model), before, after)
	s.Require().Nil(got.RateLimitResetAt)
	s.Require().Nil(got.TempUnschedulableUntil)
	s.Require().Nil(got.OverloadUntil)
	s.Require().True(got.IsSchedulable())
	s.Require().False(got.IsSchedulableForModel(model))
	s.Require().True(got.IsSchedulableForModel("deepseek-v4.1-pro"))

	// Five minutes later the model is scheduled again.
	s.shiftPauses(account.ID, service.AutoPauseMaxDuration)
	got, err = s.repo.GetByID(s.ctx, account.ID)
	s.Require().NoError(err)
	s.Require().True(got.IsSchedulableForModel(model))
}

func (s *AccountRepoSuite) TestAutoPause_SettersCapLongDeadlines() {
	account := mustCreateAccount(s.T(), s.client, &service.Account{Name: "auto-pause-cap"})

	before := time.Now()
	s.Require().NoError(s.repo.SetRateLimited(s.ctx, account.ID, before.Add(time.Hour)))
	s.Require().NoError(s.repo.SetOverloaded(s.ctx, account.ID, before.Add(10*time.Minute)))
	s.Require().NoError(s.repo.SetTempUnschedulable(s.ctx, account.ID, before.Add(30*time.Minute), "upstream transport error (proxy/network): x"))
	after := time.Now()

	got, err := s.repo.GetByID(s.ctx, account.ID)
	s.Require().NoError(err)
	s.requireAutoPauseCapped(got.RateLimitResetAt, before, after)
	s.requireAutoPauseCapped(got.OverloadUntil, before, after)
	s.requireAutoPauseCapped(got.TempUnschedulableUntil, before, after)

	other := mustCreateAccount(s.T(), s.client, &service.Account{Name: "auto-pause-cap-later", Platform: service.PlatformGrok})
	before = time.Now()
	s.Require().NoError(s.repo.SetRateLimitedIfLater(s.ctx, other.ID, before.Add(6*time.Hour)))
	after = time.Now()
	got, err = s.repo.GetByID(s.ctx, other.ID)
	s.Require().NoError(err)
	s.requireAutoPauseCapped(got.RateLimitResetAt, before, after)
}

func (s *AccountRepoSuite) TestAutoPause_ShortDeadlinesAreKept() {
	account := mustCreateAccount(s.T(), s.client, &service.Account{Name: "auto-pause-short"})
	resetAt := time.Now().Add(90 * time.Second).UTC().Truncate(time.Second)

	s.Require().NoError(s.repo.SetRateLimited(s.ctx, account.ID, resetAt))
	s.Require().NoError(s.repo.SetModelRateLimit(s.ctx, account.ID, "m", resetAt, "bedrock_throttling"))

	got, err := s.repo.GetByID(s.ctx, account.ID)
	s.Require().NoError(err)
	s.Require().WithinDuration(resetAt, *got.RateLimitResetAt, time.Second)
	s.Require().WithinDuration(resetAt, *s.modelResetAt(got, "m"), time.Second)
}

// Four minutes into a pause, failures that come back late (in-flight requests,
// concurrent requests) must not push its end later.
func (s *AccountRepoSuite) TestAutoPause_RunningPauseIsNotExtended() {
	account := mustCreateAccount(s.T(), s.client, &service.Account{Name: "auto-pause-no-extend", Platform: service.PlatformGrok})
	const model = "glm-5.3"

	s.Require().NoError(s.repo.SetRateLimited(s.ctx, account.ID, time.Now().Add(time.Hour)))
	s.Require().NoError(s.repo.SetOverloaded(s.ctx, account.ID, time.Now().Add(time.Hour)))
	s.Require().NoError(s.repo.SetTempUnschedulable(s.ctx, account.ID, time.Now().Add(time.Hour), "first"))
	s.Require().NoError(s.repo.SetModelRateLimit(s.ctx, account.ID, model, time.Now().Add(time.Hour), "upstream_404_model_not_found"))
	s.shiftPauses(account.ID, 4*time.Minute)
	running, err := s.repo.GetByID(s.ctx, account.ID)
	s.Require().NoError(err)

	for i := 0; i < 3; i++ {
		s.Require().NoError(s.repo.SetRateLimited(s.ctx, account.ID, time.Now().Add(time.Hour)))
		s.Require().NoError(s.repo.SetRateLimitedIfLater(s.ctx, account.ID, time.Now().Add(time.Hour)))
		s.Require().NoError(s.repo.SetOverloaded(s.ctx, account.ID, time.Now().Add(time.Hour)))
		s.Require().NoError(s.repo.SetTempUnschedulable(s.ctx, account.ID, time.Now().Add(time.Hour), "late"))
		s.Require().NoError(s.repo.SetModelRateLimit(s.ctx, account.ID, model, time.Now().Add(time.Hour), "upstream_404_model_not_found"))
	}

	got, err := s.repo.GetByID(s.ctx, account.ID)
	s.Require().NoError(err)
	s.Require().WithinDuration(*running.RateLimitResetAt, *got.RateLimitResetAt, time.Millisecond)
	s.Require().WithinDuration(*running.OverloadUntil, *got.OverloadUntil, time.Millisecond)
	s.Require().WithinDuration(*running.TempUnschedulableUntil, *got.TempUnschedulableUntil, time.Millisecond)
	s.Require().Equal("first", got.TempUnschedulableReason)
	s.Require().Equal(*s.modelResetAt(running, model), *s.modelResetAt(got, model))
	s.Require().True(got.RateLimitResetAt.Before(time.Now().Add(time.Minute + time.Second)))

	// The compare-and-set (the usage probe's write-back) may not carry it past
	// five minutes after it started either, and keeps that start.
	updated, err := s.repo.SetRateLimitedIfUnchanged(s.ctx, account.ID, got.UpdatedAt, got.RateLimitedAt, got.RateLimitResetAt, time.Now().Add(time.Hour))
	s.Require().NoError(err)
	s.Require().True(updated)
	afterCAS, err := s.repo.GetByID(s.ctx, account.ID)
	s.Require().NoError(err)
	s.Require().False(afterCAS.RateLimitResetAt.After(got.RateLimitedAt.Add(service.AutoPauseMaxDuration)))
	s.Require().WithinDuration(*got.RateLimitedAt, *afterCAS.RateLimitedAt, time.Millisecond)
	s.Require().True(afterCAS.RateLimitResetAt.Before(time.Now().Add(time.Minute + time.Second)))

	// Once it has run out, the next failure starts a new pause of at most five minutes.
	s.shiftPauses(account.ID, 2*time.Minute)
	before := time.Now()
	s.Require().NoError(s.repo.SetTempUnschedulable(s.ctx, account.ID, before.Add(time.Hour), "second"))
	after := time.Now()
	got, err = s.repo.GetByID(s.ctx, account.ID)
	s.Require().NoError(err)
	s.requireAutoPauseCapped(got.TempUnschedulableUntil, before, after)
	s.Require().Equal("second", got.TempUnschedulableReason)
}

// The Ollama usage probe turns a short 429 pause into the usage-window pause:
// the compare-and-set may let the running pause run on, but only until five
// minutes after it started.
func (s *AccountRepoSuite) TestAutoPause_CompareAndSetExtendsShortPauseWithinFiveMinutesOfItsStart() {
	account := mustCreateAccount(s.T(), s.client, &service.Account{Name: "auto-pause-cas"})
	s.Require().NoError(s.repo.SetRateLimited(s.ctx, account.ID, time.Now().Add(30*time.Second)))
	short, err := s.repo.GetByID(s.ctx, account.ID)
	s.Require().NoError(err)

	updated, err := s.repo.SetRateLimitedIfUnchanged(s.ctx, account.ID, short.UpdatedAt, short.RateLimitedAt, short.RateLimitResetAt, time.Now().Add(6*time.Hour))
	s.Require().NoError(err)
	s.Require().True(updated)

	got, err := s.repo.GetByID(s.ctx, account.ID)
	s.Require().NoError(err)
	s.Require().WithinDuration(short.RateLimitedAt.Add(service.AutoPauseMaxDuration), *got.RateLimitResetAt, time.Millisecond)
	s.Require().WithinDuration(*short.RateLimitedAt, *got.RateLimitedAt, time.Millisecond, "the pause keeps its start")
}

// A write that ends a running pause (the pause probe's clear) still applies.
func (s *AccountRepoSuite) TestAutoPause_EndingWriteApplies() {
	account := mustCreateAccount(s.T(), s.client, &service.Account{Name: "auto-pause-end"})
	s.Require().NoError(s.repo.SetOverloaded(s.ctx, account.ID, time.Now().Add(3*time.Minute)))
	now := time.Now()
	s.Require().NoError(s.repo.SetOverloaded(s.ctx, account.ID, now))
	got, err := s.repo.GetByID(s.ctx, account.ID)
	s.Require().NoError(err)
	s.Require().WithinDuration(now, *got.OverloadUntil, time.Second)
}

// The administrator-configured scheduling threshold is exempt: it keeps its
// window-long deadline and upstream's extend-only semantics.
func (s *AccountRepoSuite) TestAutoPause_ExemptWriteKeepsItsDeadline() {
	account := mustCreateAccount(s.T(), s.client, &service.Account{Name: "auto-pause-exempt"})
	until := time.Now().Add(3 * time.Hour).UTC().Truncate(time.Second)
	ctx := service.WithAutoPauseExempt(s.ctx)

	s.Require().NoError(s.repo.SetTempUnschedulable(ctx, account.ID, until, `{"source":"account_scheduling_threshold","error_message":"x"}`))
	s.Require().NoError(s.repo.SetModelRateLimit(ctx, account.ID, "fable", until, `{"source":"account_scheduling_threshold","error_message":"x"}`))

	got, err := s.repo.GetByID(s.ctx, account.ID)
	s.Require().NoError(err)
	s.Require().WithinDuration(until, *got.TempUnschedulableUntil, time.Second)
	s.Require().WithinDuration(until, *s.modelResetAt(got, "fable"), time.Second)
}

// Both the stored deadline and the scheduler's query agree once the pause has
// run out: the account is selected again. A manual pause and an error status
// are not recovered by any deadline.
func (s *AccountRepoSuite) TestAutoPause_ExpiredPauseIsSchedulableManualAndErrorAreNot() {
	paused := mustCreateAccount(s.T(), s.client, &service.Account{Name: "auto-pause-expire"})
	manual := mustCreateAccount(s.T(), s.client, &service.Account{Name: "auto-pause-manual"})
	errored := mustCreateAccount(s.T(), s.client, &service.Account{Name: "auto-pause-error"})
	s.Require().NoError(s.repo.SetSchedulable(s.ctx, manual.ID, false))
	s.Require().NoError(s.repo.SetError(s.ctx, errored.ID, "invalid credentials"))
	for _, id := range []int64{paused.ID, manual.ID, errored.ID} {
		s.Require().NoError(s.repo.SetRateLimited(s.ctx, id, time.Now().Add(time.Hour)))
		s.Require().NoError(s.repo.SetTempUnschedulable(s.ctx, id, time.Now().Add(time.Hour), "upstream transport error (proxy/network): x"))
	}

	listed := func() map[int64]bool {
		accounts, err := s.repo.ListSchedulable(s.ctx)
		s.Require().NoError(err)
		ids := map[int64]bool{}
		for _, a := range accounts {
			ids[a.ID] = true
		}
		return ids
	}
	s.Require().False(listed()[paused.ID])

	for _, id := range []int64{paused.ID, manual.ID, errored.ID} {
		s.shiftPauses(id, service.AutoPauseMaxDuration+time.Second)
	}
	ids := listed()
	s.Require().True(ids[paused.ID], "five minutes after the pause it is selected again")
	s.Require().False(ids[manual.ID])
	s.Require().False(ids[errored.ID])

	got, err := s.repo.GetByID(s.ctx, errored.ID)
	s.Require().NoError(err)
	s.Require().Equal(service.StatusError, got.Status)
	got, err = s.repo.GetByID(s.ctx, manual.ID)
	s.Require().NoError(err)
	s.Require().False(got.Schedulable)
}

// Pauses written before the upgrade (30 minutes, hours) end within five
// minutes of it; administrator thresholds, manual pauses and errors stay.
func (s *AccountRepoSuite) TestAutoPause_MigrationCapsPausesLeftByTheOldVersion() {
	body, err := migrations.FS.ReadFile(autoPauseCapMigration)
	s.Require().NoError(err)

	far := time.Now().Add(30 * time.Minute).UTC().Truncate(time.Second)
	farRaw := far.Format(time.RFC3339)
	threshold := `{"source":"account_scheduling_threshold","error_message":"5h 95%"}`
	ruleReason := `{"until_unix":` + itoa64(far.Unix()) + `,"triggered_at_unix":1,"status_code":503,"matched_keyword":"overloaded","rule_index":0,"error_message":"x"}`

	old := mustCreateAccount(s.T(), s.client, &service.Account{Name: "auto-pause-legacy", Extra: map[string]any{
		"model_rate_limits": map[string]any{
			"deepseek-v4.1-flash-1017": map[string]any{"rate_limited_at": time.Now().UTC().Format(time.RFC3339), "rate_limit_reset_at": farRaw, "reason": "upstream_404_model_not_found"},
			"fable":                    map[string]any{"rate_limited_at": time.Now().UTC().Format(time.RFC3339), "rate_limit_reset_at": farRaw, "reason": threshold},
			"short":                    map[string]any{"rate_limit_reset_at": time.Now().Add(time.Minute).UTC().Format(time.RFC3339)},
			"AICredits":                map[string]any{"rate_limited_at": time.Now().UTC().Format(time.RFC3339), "rate_limit_reset_at": farRaw},
			"cline-credits":            map[string]any{"rate_limit_reset_at": farRaw, "reason": "cline_credits_low: balance 0.5 USD below threshold 1.00"},
		},
		"quota_used": 1,
	}})
	thresholdAcc := mustCreateAccount(s.T(), s.client, &service.Account{Name: "auto-pause-legacy-threshold"})
	balanceCheck := mustCreateAccount(s.T(), s.client, &service.Account{Name: "auto-pause-legacy-balance-check"})
	balanceUpstream := mustCreateAccount(s.T(), s.client, &service.Account{Name: "auto-pause-legacy-balance-upstream"})
	_, err = s.repo.sql.ExecContext(s.ctx, `UPDATE accounts SET temp_unschedulable_until = $2, temp_unschedulable_reason = $3 WHERE id = $1`, balanceCheck.ID, far, "cn_balance_low: 余额 1.5 CNY 低于阈值 5.00")
	s.Require().NoError(err)
	_, err = s.repo.sql.ExecContext(s.ctx, `UPDATE accounts SET temp_unschedulable_until = $2, temp_unschedulable_reason = $3 WHERE id = $1`, balanceUpstream.ID, far, "cn_balance_low: Insufficient Balance")
	s.Require().NoError(err)
	manual := mustCreateAccount(s.T(), s.client, &service.Account{Name: "auto-pause-legacy-manual"})
	errored := mustCreateAccount(s.T(), s.client, &service.Account{Name: "auto-pause-legacy-error"})
	_, err = s.repo.sql.ExecContext(s.ctx, `UPDATE accounts SET rate_limited_at = NOW(), rate_limit_reset_at = $2, overload_until = $2, temp_unschedulable_until = $2, temp_unschedulable_reason = $3 WHERE id = $1`, old.ID, far, ruleReason)
	s.Require().NoError(err)
	_, err = s.repo.sql.ExecContext(s.ctx, `UPDATE accounts SET temp_unschedulable_until = $2, temp_unschedulable_reason = $3 WHERE id = $1`, thresholdAcc.ID, far, threshold)
	s.Require().NoError(err)
	_, err = s.repo.sql.ExecContext(s.ctx, `UPDATE accounts SET schedulable = FALSE WHERE id = $1`, manual.ID)
	s.Require().NoError(err)
	_, err = s.repo.sql.ExecContext(s.ctx, `UPDATE accounts SET status = 'error', error_message = 'invalid credentials', schedulable = FALSE WHERE id = $1`, errored.ID)
	s.Require().NoError(err)
	_, err = s.repo.sql.ExecContext(s.ctx, "TRUNCATE scheduler_outbox")
	s.Require().NoError(err)

	var migrationNow time.Time
	s.Require().NoError(scanSingleRow(s.ctx, s.repo.sql, "SELECT NOW()", nil, &migrationNow))
	_, err = s.repo.sql.ExecContext(s.ctx, string(body))
	s.Require().NoError(err)
	limit := migrationNow.Add(service.AutoPauseMaxDuration)

	got, err := s.repo.GetByID(s.ctx, old.ID)
	s.Require().NoError(err)
	s.Require().WithinDuration(limit, *got.RateLimitResetAt, time.Second)
	s.Require().WithinDuration(limit, *got.OverloadUntil, time.Second)
	s.Require().WithinDuration(limit, *got.TempUnschedulableUntil, time.Second)
	s.Require().Contains(got.TempUnschedulableReason, `"until_unix":`+itoa64(got.TempUnschedulableUntil.Unix()))
	s.Require().WithinDuration(limit, *s.modelResetAt(got, "deepseek-v4.1-flash-1017"), time.Second)
	s.Require().WithinDuration(far, *s.modelResetAt(got, "fable"), time.Second, "an administrator threshold is not an automatic pause")
	s.Require().True(s.modelResetAt(got, "short").Before(limit))
	s.Require().WithinDuration(far, *s.modelResetAt(got, "AICredits"), time.Second, "the AICredits marker is left open, kept as it is")
	s.Require().WithinDuration(far, *s.modelResetAt(got, "cline-credits"), time.Second, "the credits-threshold pause is left open, kept as it is")
	s.Require().EqualValues(1, got.Extra["quota_used"])

	got, err = s.repo.GetByID(s.ctx, thresholdAcc.ID)
	s.Require().NoError(err)
	s.Require().WithinDuration(far, *got.TempUnschedulableUntil, time.Second)
	got, err = s.repo.GetByID(s.ctx, balanceCheck.ID)
	s.Require().NoError(err)
	s.Require().WithinDuration(far, *got.TempUnschedulableUntil, time.Second, "the balance-threshold pause is left open, kept as it is")
	got, err = s.repo.GetByID(s.ctx, balanceUpstream.ID)
	s.Require().NoError(err)
	s.Require().WithinDuration(limit, *got.TempUnschedulableUntil, time.Second, "an upstream insufficient-balance error is an automatic pause")

	got, err = s.repo.GetByID(s.ctx, manual.ID)
	s.Require().NoError(err)
	s.Require().False(got.Schedulable)
	got, err = s.repo.GetByID(s.ctx, errored.ID)
	s.Require().NoError(err)
	s.Require().Equal(service.StatusError, got.Status)

	var queued int
	s.Require().NoError(scanSingleRow(s.ctx, s.repo.sql, "SELECT COUNT(*) FROM scheduler_outbox WHERE event_type = 'account_changed' AND account_id = $1", []any{old.ID}, &queued))
	s.Require().GreaterOrEqual(queued, 1, "the scheduler snapshot must learn the shortened pause")

	// Running it again changes nothing.
	_, err = s.repo.sql.ExecContext(s.ctx, string(body))
	s.Require().NoError(err)
}

func itoa64(v int64) string { return strconv.FormatInt(v, 10) }
