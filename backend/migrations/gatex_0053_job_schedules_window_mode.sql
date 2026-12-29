-- GateX: closed data interval semantics and per-schedule attempt budget on the
-- thin schedule table (gatex_0047), docs/gatex/design/job-queue.md §5.1.
--
--   window_mode          'forward' (default, today's behaviour: the window starts
--                        at next_run_at and the data is still being written) or
--                        'closed' (the window is only dispatched once its data
--                        range has closed: next_run_at = window end + delay)
--   window_delay_seconds how long a closed window waits after its end before it
--                        is dispatched (0 = right after the boundary); the
--                        safety margin for the writer of the data interval
--   next_window_start    start of the not-yet-dispatched closed window; NULL in
--                        forward mode, where next_run_at already is the boundary
--   max_attempts         attempt budget of this schedule's windows; 0 means the
--                        deployment default (jobs.Options.MaxAttempts)
--
-- Idempotent. Immutable once released. Touches only GateX's own table; every
-- column carries a default/backfill value, so existing rows keep behaving
-- exactly like before (window_mode='forward', max_attempts=0).

SET LOCAL lock_timeout = '5s';

ALTER TABLE gatex_job_schedules
  ADD COLUMN IF NOT EXISTS window_mode TEXT NOT NULL DEFAULT 'forward'
    CONSTRAINT gatex_job_schedules_window_mode_chk CHECK (window_mode IN ('forward', 'closed')),
  ADD COLUMN IF NOT EXISTS window_delay_seconds INTEGER NOT NULL DEFAULT 0
    CONSTRAINT gatex_job_schedules_window_delay_chk CHECK (window_delay_seconds >= 0),
  ADD COLUMN IF NOT EXISTS next_window_start TIMESTAMPTZ,
  ADD COLUMN IF NOT EXISTS max_attempts INTEGER NOT NULL DEFAULT 0
    CONSTRAINT gatex_job_schedules_max_attempts_chk CHECK (max_attempts >= 0);
