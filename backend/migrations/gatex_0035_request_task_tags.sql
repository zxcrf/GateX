-- GateX: the task label of every gateway call (请求任务类型打标,
-- docs/gatex/design/task-tagging.md).
--
-- gatex_response_ids (gatex_0016) gets the label the gateway tap computes when a
-- call finishes (backend/internal/gatex/tasktag, written with the response id
-- by backend/internal/gatex/reqlog/response_store.go):
--   task_macro    the macro category: software, data, information, writing,
--                 assistance, creative, media, retrieval or unknown
--   task_tag      "macro:sub", e.g. software:debugging, software:unknown
--   task_source   rule (stage 1) or llm (stage 2, reserved)
--   task_version  the version of the rules (tasktag.Version)
--   task_conf     the classifier's confidence (stage 2, reserved; NULL for rules)
-- All NULL on rows written before these columns existed or while tagging is
-- off. Usage joins on request_id (usage_logs.request_id) as the call lists do.
--
-- Nullable columns without a default: catalog changes only, no table rewrite.
-- Immutable once released. Touches only a table of our own.

SET LOCAL lock_timeout = '5s';

ALTER TABLE gatex_response_ids ADD COLUMN IF NOT EXISTS task_macro VARCHAR(32);
ALTER TABLE gatex_response_ids ADD COLUMN IF NOT EXISTS task_tag VARCHAR(64);
ALTER TABLE gatex_response_ids ADD COLUMN IF NOT EXISTS task_source VARCHAR(16);
ALTER TABLE gatex_response_ids ADD COLUMN IF NOT EXISTS task_version SMALLINT;
ALTER TABLE gatex_response_ids ADD COLUMN IF NOT EXISTS task_conf REAL;
