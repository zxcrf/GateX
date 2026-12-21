-- GateX: what the auto model router decided for a call (auto 路由归因元数据).
--
-- gatex_response_ids (gatex_0016) gets the auto router's attribution for one
-- request, written by the gateway tap with the response id and the status
-- (backend/internal/gatex/reqlog/response_store.go), taken from the decision the
-- router put on the request context
-- (backend/internal/server/middleware/gatex_autorouter.go):
--   auto_profile          the routing policy that served the call: "auto" or
--                         "auto:<slug>"
--   auto_tier             the tier pool the candidate came from: eco, balanced
--                         or quality
--   auto_reason           why that tier was chosen (heuristic:*, classifier:*,
--                         explicit_tier, sticky, escalated); in shadow mode the
--                         pre-shadow reason, so the real answer is kept
--   auto_shadow           TRUE when the call was served in shadow mode (a shadow
--                         target answered, the pre-shadow candidate is in
--                         auto_suggested_model)
--   auto_suggested_model  the model shadow mode would have served; NULL outside
--                         shadow mode
--   auto_degraded_reason  why the router fell back to a degraded answer (for
--                         example no healthy candidate), NULL when it did not
-- NULL on non-auto calls and on the rows written before this migration.
--
-- Zero privacy: scalar routing metadata only, never a prompt, a message, a
-- response body or user identity.
--
-- The partial index on auto_profile is built separately, outside a
-- transaction (gatex_0043_response_ids_auto_profile_index_notx.sql): a
-- CREATE INDEX inside this transactional migration would hold ShareLock on
-- gatex_response_ids while it scans the whole table and stall every writer.
--
-- Nullable TEXT columns without defaults: catalog changes only, no table
-- rewrite and no backfill. The writer truncates each value to its column
-- contract (64/16/200/200 characters), so the partial index below stays small.
-- Immutable once released. Touches only a table of our own.

SET LOCAL lock_timeout = '5s';

ALTER TABLE gatex_response_ids ADD COLUMN IF NOT EXISTS auto_profile TEXT;
ALTER TABLE gatex_response_ids ADD COLUMN IF NOT EXISTS auto_tier TEXT;
ALTER TABLE gatex_response_ids ADD COLUMN IF NOT EXISTS auto_reason TEXT;
ALTER TABLE gatex_response_ids ADD COLUMN IF NOT EXISTS auto_shadow BOOLEAN;
ALTER TABLE gatex_response_ids ADD COLUMN IF NOT EXISTS auto_suggested_model TEXT;
ALTER TABLE gatex_response_ids ADD COLUMN IF NOT EXISTS auto_degraded_reason TEXT;
