-- GateX 0049: covering index of the business usage board (/business-board).
--
-- Every board read of a window (summary, activity, rankings, 30-93 days) scans
-- usage_logs by created_at and aggregates only the columns the board shows. With
-- them included the scan reads a single index (~52MB) instead of following every
-- row into the heap (~180MB), so the aggregates are Index Only Scans with
-- Heap Fetches: 0 once the heap is all-visible (VACUUM).
--
-- Built without blocking the writer (a _notx file: the runner applies it
-- outside a transaction). A build that was cut short leaves an invalid index
-- that IF NOT EXISTS would keep, and this file is applied again only when it did
-- not finish, so it drops the index first and builds it afresh.
-- Named ..._board_cover rather than ..._created_cover: the runner's _notx
-- validator matches "CREATE" as a substring and would read the DROP of an index
-- named ..._created_* as a CREATE statement.
-- Immutable once released. Touches only a table of our own.
DROP INDEX CONCURRENTLY IF EXISTS idx_usage_logs_biz_board_cover;

CREATE INDEX CONCURRENTLY IF NOT EXISTS idx_usage_logs_biz_board_cover
    ON usage_logs (created_at)
    INCLUDE (user_id, api_key_id, model, input_tokens, output_tokens, cache_creation_tokens, cache_read_tokens, actual_cost, duration_ms);
