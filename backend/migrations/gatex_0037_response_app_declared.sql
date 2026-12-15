-- GateX: the application a gateway call declared (任务抽样分类与应用归属,
-- docs/gatex/design/task-sampling-attribution.md §6.2).
--
-- gatex_response_ids (gatex_0016) gets what the call's own headers said of the
-- application that sent it, read by the gateway tap when the call finishes
-- (backend/internal/gatex/tasktag/attribution.go, written with the task label
-- by backend/internal/gatex/reqlog/response_store.go):
--   app_title    the first non-empty title header (gatex.task_tag.attribution.
--                title_headers, default X-AIStack-Title, X-Title), control
--                characters removed, at most 128 bytes
--   app_referer  the first non-empty referer header (attribution.
--                referer_headers, default HTTP-Referer, Referer), kept as
--                scheme://host only, at most 256 bytes; a referer naming the
--                gateway itself is not a declaration
-- NULL when the call declared nothing, on older rows, or while tagging is off.
-- The application name of a call is composed when read: the key's application
-- name (gatex_api_key_apps), else app_title, else app_referer's host, else the
-- client the User-Agent names, else 「未声明」.
--
-- Nullable columns without a default: catalog changes only, no table rewrite.
-- Immutable once released. Touches only a table of our own.

SET LOCAL lock_timeout = '5s';

ALTER TABLE gatex_response_ids ADD COLUMN IF NOT EXISTS app_title VARCHAR(128);
ALTER TABLE gatex_response_ids ADD COLUMN IF NOT EXISTS app_referer VARCHAR(256);
