-- GateX: guard audit row schema — retention mode, decision payload, dedup key.
--
-- The audit row used to keep one fixed shape of excerpt: the masked text for a
-- mask verdict, a marker for everything else, and the first 256 runes of the
-- input for a sampled clean pass. That is one policy for every deployment, and
-- it is wrong at both ends: a regulated deployment wants no input text at all,
-- and an incident review wants the raw window around the hit.
--
-- The retention mode is now a policy column, and each audit row records the mode
-- that produced its excerpt, so a row written under one mode is never read as if
-- it had been written under another.
--
-- The row is also the whole decision now: one audited request is one row, written
-- with a plain INSERT, and decision_json carries the verdict the console renders.
-- There is no payload table and no fold — a repeated hit is a second row, and
-- dedup_key is what lets the console group them.
--
-- Immutable once released; modifies only gatex_guard_* tables.
--
-- This is a new file rather than an edit to gatex_0017 because the runner pins
-- every applied migration by SHA-256: editing an applied file refuses to start
-- on each database that already ran it.
--
-- Every statement is idempotent, so a re-run is a no-op.

SET LOCAL lock_timeout = '5s';

-- 1) Policy: how much of a hit the audit row keeps.
ALTER TABLE gatex_guard_policy
  ADD COLUMN IF NOT EXISTS audit_excerpt_mode TEXT NOT NULL DEFAULT 'raw_excerpt';

DO $$
BEGIN
  IF NOT EXISTS (
    SELECT 1 FROM pg_constraint
     WHERE conname = 'chk_guard_policy_audit_excerpt_mode'
       AND conrelid = 'gatex_guard_policy'::regclass
  ) THEN
    ALTER TABLE gatex_guard_policy
      ADD CONSTRAINT chk_guard_policy_audit_excerpt_mode
      CHECK (audit_excerpt_mode IN ('strict_redacted', 'masked_context', 'raw_excerpt'));
  END IF;
END $$;

-- 2) Events: the mode that produced each row's excerpt, the decision the console
-- renders, the key that groups repeats of the same hit, and the two facts the
-- console filters and sorts on.
--
-- '' means a row written before this migration; the console treats it as masked.
-- dedup_key is '' for a clean pass, which is never grouped.
--
-- policy_version and attachment_hit are index projections, not a second copy of
-- decision_json. attachment_hit takes part in the dedup_key computation and in
-- the list filter, and policy_version is rendered in both the list and the
-- detail, so each needs a column of its own to be indexed and sorted on — a
-- jsonb expression index would answer neither cheaply. The same value is written
-- to both places from one point in recordAudit, and a consistency test pins the
-- two together.
ALTER TABLE gatex_guard_events
  ADD COLUMN IF NOT EXISTS excerpt_mode TEXT NOT NULL DEFAULT '',
  ADD COLUMN IF NOT EXISTS decision_json JSONB NOT NULL DEFAULT '{}'::jsonb,
  ADD COLUMN IF NOT EXISTS dedup_key TEXT NOT NULL DEFAULT '',
  ADD COLUMN IF NOT EXISTS policy_version BIGINT NOT NULL DEFAULT 0,
  ADD COLUMN IF NOT EXISTS attachment_hit BOOLEAN NOT NULL DEFAULT FALSE;

-- The mode decides whether the console withholds the excerpt, so a misspelt
-- value would silently turn the withholding off. The CHECK is the backstop.
--
-- NOT VALID on purpose. gatex_guard_events is one row per audited request and
-- ShouldAudit records every hit plus a 100% sample of clean passes, so at 90
-- days of retention it holds tens of millions of rows. A plain ADD CONSTRAINT
-- validates the whole table while holding ACCESS EXCLUSIVE: with the 5s
-- lock_timeout above it would time out and roll back the whole file (the
-- instance then refuses to start), and when it does win the lock it blocks the
-- audit worker's INSERTs for the length of the scan, which drops rows on the
-- compliance path. NOT VALID skips the scan and applies to new rows only.
--
-- A separate validation pass is deliberately NOT run here: the runner wraps the
-- whole file in one transaction, so the lock ADD took is held until commit and
-- the scan would still run under it. The write side is already guarded twice —
-- the policy column carries the same CHECK, and validatePolicy refuses any mode
-- outside the three before the row is built — so no invalid value can arrive.
DO $$
BEGIN
  IF NOT EXISTS (
    SELECT 1 FROM pg_constraint
     WHERE conname = 'chk_guard_events_excerpt_mode'
       AND conrelid = 'gatex_guard_events'::regclass
  ) THEN
    ALTER TABLE gatex_guard_events
      ADD CONSTRAINT chk_guard_events_excerpt_mode
      CHECK (excerpt_mode IN ('', 'strict_redacted', 'masked_context', 'raw_excerpt')) NOT VALID;
  END IF;
END $$;

-- decision_json is read as an object by every console path, so a scalar or an
-- array would render as an empty card instead of failing loudly. NOT VALID for
-- the same reason as the check above.
DO $$
BEGIN
  IF NOT EXISTS (
    SELECT 1 FROM pg_constraint
     WHERE conname = 'chk_guard_events_decision_json'
       AND conrelid = 'gatex_guard_events'::regclass
  ) THEN
    ALTER TABLE gatex_guard_events
      ADD CONSTRAINT chk_guard_events_decision_json
      CHECK (jsonb_typeof(decision_json) = 'object') NOT VALID;
  END IF;
END $$;

-- 3) Pre-release convergence.
--
-- This section is a no-op on a fresh database: none of these columns or tables
-- exists there. It only does work on a database that ran the earlier, unreleased
-- 0020~0023 set, which this file replaces.
--
-- It is not cosmetic. The old set left a UNIQUE index uq_gatex_guard_events_dedup
-- on (dedup_key, dedup_bucket). The column survives a plain ADD COLUMN, so the
-- index survives with it, and the new write path is a plain INSERT: the second
-- row carrying the same dedup_key would fail with 23505 and the audit worker
-- would drop the batch. Dropping the column takes the index with it; gatex_0021
-- drops the index by name as well, as an idempotent backstop for an index left
-- INVALID by an interrupted concurrent build.
--
-- The payload table is dropped rather than left behind: nothing reads it after
-- this file, and it is the largest object the old set created.
ALTER TABLE gatex_guard_events
  DROP COLUMN IF EXISTS dedup_bucket,
  DROP COLUMN IF EXISTS repeat_count,
  DROP COLUMN IF EXISTS last_seen_at,
  DROP COLUMN IF EXISTS recent_request_ids,
  DROP COLUMN IF EXISTS hit_fields_json;

DROP TABLE IF EXISTS gatex_guard_payloads;

-- 4) The retention mode's default, for a database that ran the old set.
--
-- ADD COLUMN IF NOT EXISTS above is a no-op on a database that already ran the
-- earlier 0020: that file created the column with DEFAULT 'masked_context', and
-- the file that flipped the default to 'raw_excerpt' was the earlier 0023, which
-- this file replaces and which no longer exists. Without the two statements
-- below such a database keeps 'masked_context' as the default for every policy
-- row written from now on, while a fresh database gets 'raw_excerpt': one
-- release, two behaviours, decided by history alone.
--
-- The UPDATE is not redundant with the DEFAULT change. A column default is read
-- only when a row is inserted, and gatex_guard_policy is a single row inserted by
-- gatex_0017, so the new default would never reach it. Only the row still
-- carrying the old default is moved, so a deployment that chose masked_context on
-- purpose keeps it.
ALTER TABLE gatex_guard_policy ALTER COLUMN audit_excerpt_mode SET DEFAULT 'raw_excerpt';

UPDATE gatex_guard_policy SET audit_excerpt_mode = 'raw_excerpt'
 WHERE id = 1 AND audit_excerpt_mode = 'masked_context';
