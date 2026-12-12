-- GateX: whether the client left before the answer was over (调用明细的「客户端中断」).
--
-- gatex_response_ids (gatex_0016) gets client_aborted, written by the gateway
-- tap with the response id and the status
-- (backend/internal/gatex/reqlog/response_store.go): TRUE when the request
-- context was cancelled or a write to the client failed, FALSE otherwise, NULL
-- on the rows written before this column existed. From this version on the
-- table is filled whether or not gatex.request_log (Elasticsearch) is on.
--
-- A nullable column without a default: a catalog change only, no table rewrite.
-- Immutable once released.

SET LOCAL lock_timeout = '5s';

ALTER TABLE gatex_response_ids ADD COLUMN IF NOT EXISTS client_aborted BOOLEAN;
