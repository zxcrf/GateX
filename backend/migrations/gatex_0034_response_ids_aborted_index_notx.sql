-- GateX: the call lists' 「客户端中断：是」 filter (usage RecordFilter.ClientAborted)
-- reads the few aborted rows of a time range through this partial index
-- instead of every gatex_response_ids row in the range.
--
-- Built without blocking the writer (a _notx file: the runner applies it
-- outside a transaction). A build that was cut short leaves an invalid index
-- that IF NOT EXISTS would keep, and this file is applied again only when it did
-- not finish, so it drops the index first and builds it afresh.
-- Immutable once released. Touches only a table of our own.
DROP INDEX CONCURRENTLY IF EXISTS idx_gatex_response_ids_aborted;

CREATE INDEX CONCURRENTLY IF NOT EXISTS idx_gatex_response_ids_aborted
    ON gatex_response_ids (created_at) WHERE client_aborted;
