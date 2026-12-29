-- GateX 0050: covering index of the operations report (#167, #166 plan II).
--
-- 0049 built idx_usage_logs_biz_board_cover over created_at with the aggregated
-- columns. It is released and immutable, so this file rebuilds the same index
-- with the three columns the report's experience figures read (first_token_ms,
-- stream, request_id) and adds the business-category side's cover on
-- gatex_response_ids. Measured on 500k rows / 93 days (#166):
--   30d summary P50/P90   78.4 -> 39.3 ms (Index Only Scan, Heap Fetches: 0)
--   1d drill-down         20.3 ->  2.1 ms
--   pivot task_category  295.1 -> 235.5 ms (P50 418.1 -> 330.6 ms)
-- and the paths without the join pay 5-6% (the wider index reads ~350 more
-- pages of a 30d window).
--
-- Both builds are _notx (CONCURRENTLY, outside a transaction): the runner
-- applies each statement on its own. A build that was cut short leaves an
-- invalid index that IF NOT EXISTS would keep, and this file is applied again
-- only when it did not finish, so each index is dropped first and built afresh.
-- The names avoid "created": the runner's _notx validator reads a DROP as a
-- CREATE when the index name carries it.
-- Heap Fetches: 0 needs two VACUUM (FREEZE, ANALYZE) passes after the build: the
-- first marks the pages, the second completes the visibility map.
DROP INDEX CONCURRENTLY IF EXISTS idx_usage_logs_biz_board_cover;

CREATE INDEX CONCURRENTLY IF NOT EXISTS idx_usage_logs_biz_board_cover
    ON usage_logs (created_at)
    INCLUDE (user_id, api_key_id, model, input_tokens, output_tokens, cache_creation_tokens, cache_read_tokens, actual_cost, duration_ms, first_token_ms, stream, request_id);

DROP INDEX CONCURRENTLY IF EXISTS idx_gatex_response_ids_task_macro;

CREATE INDEX CONCURRENTLY IF NOT EXISTS idx_gatex_response_ids_task_macro
    ON gatex_response_ids (request_id)
    INCLUDE (task_macro);
