-- GateX: the sampled calls a small model classified (任务抽样分类,
-- docs/gatex/design/task-sampling-attribution.md §6.4).
--
-- A share of every gateway call (gatex.task_tag.sample.rate, default 0.25%,
-- picked by a hash of the request id) is classified asynchronously by a small
-- model (backend/internal/gatex/tasktag/sampler.go). One row per classified
-- call; stage 1's label stays in gatex_response_ids.task_* and is never
-- overwritten. No request text is stored, only the labels.
--   request_id   usage_logs.request_id form ("client:" + the client request id)
--   api_key_id   the key of the call (api_keys.id; no foreign key, keys of
--                deleted rows stay countable)
--   rule_tag     stage 1's "macro:sub" of the call
--   llm_tag      the model's "macro:sub"; unknown:unknown below confidence 0.5
--   llm_conf     the model's confidence, 0 to 1
--   client_name  the client the User-Agent names (catalog), when known
--   app_name     the application name composed when sampled: the key's
--                application name, else the declared title, else the
--                referer's host, else client_name
--   model        the model the call asked for
--   created_at   when the call finished
--
-- A new table of our own; idempotent. Immutable once released.

SET LOCAL lock_timeout = '5s';

CREATE TABLE IF NOT EXISTS gatex_task_samples (
    request_id  TEXT PRIMARY KEY,
    api_key_id  BIGINT NOT NULL,
    rule_tag    VARCHAR(64),
    llm_tag     VARCHAR(64) NOT NULL,
    llm_conf    REAL NOT NULL,
    client_name VARCHAR(128),
    app_name    VARCHAR(256),
    model       VARCHAR(128),
    created_at  TIMESTAMPTZ NOT NULL
);

CREATE INDEX IF NOT EXISTS idx_gatex_task_samples_created_at ON gatex_task_samples (created_at);
