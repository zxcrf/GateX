-- GateX: scheduled periods (潮汐时段) of a rate-limit policy. A policy may hold
-- up to 8 recurring periods of the week, each
--   {"name": "", "days": [1..7], "start": "HH:MM", "end": "HH:MM",
--    "request_rules": [...], "token_rules": [...]}
-- whose rules replace the base rules while the wall clock, read in the
-- policy's own IANA zone, is inside it (end <= start: the period ends the next
-- day). Nothing switches a policy: every replica resolves the period per
-- request from its snapshot and the clock, so the zone is stored here rather
-- than taken from each replica's TZ setting.
-- Additive with constant defaults (no table rewrite on PostgreSQL 11+): a
-- replica of the previous release keeps working beside this one, enforcing the
-- base rules and leaving both columns untouched on its writes.
-- Immutable once released. Touches only our own objects.

SET LOCAL lock_timeout = '5s';

ALTER TABLE gatex_rate_policies
  ADD COLUMN IF NOT EXISTS schedules JSONB NOT NULL DEFAULT '[]'::jsonb CHECK (jsonb_typeof(schedules) = 'array'),
  ADD COLUMN IF NOT EXISTS timezone VARCHAR(64) NOT NULL DEFAULT '';
