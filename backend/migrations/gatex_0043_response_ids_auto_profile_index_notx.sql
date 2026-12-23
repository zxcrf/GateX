-- GateX: the auto router's per-profile statistics
-- (gatex_response_ids.auto_profile, gatex_0042) are read through this partial
-- index instead of every row: the non-auto calls (the vast majority) are
-- neither indexed nor scanned.
--
-- Built without blocking the writer (a _notx file: the runner applies it
-- outside a transaction). A build that was cut short leaves an invalid index
-- that IF NOT EXISTS would keep, and this file is applied again only when it
-- did not finish, so it drops the index first and builds it afresh.
-- Immutable once released. Touches only a table of our own.
DROP INDEX CONCURRENTLY IF EXISTS idx_gatex_response_ids_auto_profile;

CREATE INDEX CONCURRENTLY IF NOT EXISTS idx_gatex_response_ids_auto_profile
    ON gatex_response_ids (auto_profile, created_at) WHERE auto_profile IS NOT NULL;
