-- GateX: enterprise in-process security guard (global rules, grading & audit).
--
-- The data layer of the guard: one global policy row, one rule store that
-- carries all four recognition kinds (keyword / whitelist / builtin / regex),
-- the per-API-key level overrides, the published rule snapshots and the
-- bypass audit events. Read and written by backend/internal/gatex/guard.
--
-- Boundary with upstream's own content safety: upstream keeps
-- prompt_audit_jobs / prompt_audit_events (migration 181) and
-- content_moderation_logs (migration 135) for prompt content moderation. The
-- guard owns data grading, PII/secret recognition, the enterprise word lists
-- and compliance routing. The two never share an event table and never write
-- each other's rows.
--
-- This migration creates only tables of our own: no ALTER on upstream tables
-- (accounts, api_keys, users, groups, ...) and no foreign key into them. The
-- upstream account contract is carried in accounts.extra as two optional keys,
-- guard_max_data_level (int, 1..7, absent means 1) and guard_is_internal
-- (bool, default false); it needs no DDL here.
--
-- Immutable once released. Creates only tables of our own.

SET LOCAL lock_timeout = '5s';

-- 1) Global security and grading policy (a single row).
CREATE TABLE IF NOT EXISTS gatex_guard_policy (
  id                           SMALLINT    PRIMARY KEY DEFAULT 1 CHECK (id = 1),
  enabled                      BOOLEAN     NOT NULL DEFAULT FALSE,
  fail_mode                    TEXT        NOT NULL DEFAULT 'fail_open'
                                           CHECK (fail_mode IN ('fail_open', 'fail_closed')),
  -- Grading and the sensitive verdict.
  sensitive_level_threshold    SMALLINT    NOT NULL DEFAULT 4 CHECK (sensitive_level_threshold BETWEEN 1 AND 7),
  -- What a request at or above the threshold gets. 'block' rejects it;
  -- 'hard_filter' lets it through but routes it to the internal compliance
  -- model instead of the public one; 'warn' only records it.
  sensitive_default_action     TEXT        NOT NULL DEFAULT 'hard_filter'
                                           CHECK (sensitive_default_action IN ('block', 'hard_filter', 'warn')),
  recalculate_level_after_mask BOOLEAN     NOT NULL DEFAULT FALSE,
  header_level_enabled         BOOLEAN     NOT NULL DEFAULT FALSE,
  header_level_name            TEXT        NOT NULL DEFAULT 'X-Route-Data-Level'
                                           CHECK (header_level_name ~ '^[A-Za-z0-9-]+$'),
  -- Module switches. Text recognisers are switched per rule in
  -- gatex_guard_rules; pii_enabled is the master switch for category 'pii'.
  pii_enabled                  BOOLEAN     NOT NULL DEFAULT TRUE,
  attachment_enabled           BOOLEAN     NOT NULL DEFAULT TRUE,
  -- Attachment recognition is configured here and nowhere else: it is not a
  -- text rule and never appears in gatex_guard_rules.
  attachment_config            JSONB       NOT NULL DEFAULT '{
    "mime_prefixes": ["image/", "application/pdf", "application/vnd.ms-excel", "application/vnd.openxmlformats-officedocument"],
    "extensions": [".pdf", ".xlsx", ".xls", ".docx", ".csv", ".png", ".jpg", ".jpeg"],
    "action": "hard_filter",
    "data_level": 5
  }'::jsonb
                                           CHECK (jsonb_typeof(attachment_config) = 'object'),
  -- Block response and audit parameters.
  block_http_status            INTEGER     NOT NULL DEFAULT 403 CHECK (block_http_status BETWEEN 400 AND 499),
  block_message                TEXT        NOT NULL DEFAULT '请求触发企业安全合规策略，已被拦截',
  audit_sample_rate            SMALLINT    NOT NULL DEFAULT 100 CHECK (audit_sample_rate BETWEEN 0 AND 100),
  audit_retention_days         INTEGER     NOT NULL DEFAULT 90 CHECK (audit_retention_days BETWEEN 1 AND 3650),
  -- Version control: the policy's optimistic lock and the published snapshot.
  policy_version               BIGINT      NOT NULL DEFAULT 1,
  active_snapshot_version      BIGINT      NOT NULL DEFAULT 0,
  updated_at                   TIMESTAMPTZ NOT NULL DEFAULT NOW(),
  updated_by                   BIGINT,
  -- The engine reads the attachment action and level from here, so a malformed
  -- config must not be storable. A missing key fails the check as well.
  CONSTRAINT chk_guard_policy_attachment_action CHECK (
    attachment_config ? 'action'
    AND attachment_config->>'action' IN ('block', 'hard_filter', 'mask', 'warn', 'shadow', 'allow')
  ),
  CONSTRAINT chk_guard_policy_attachment_level CHECK (
    attachment_config ? 'data_level'
    AND attachment_config->>'data_level' ~ '^[1-7]$'
  )
);

INSERT INTO gatex_guard_policy (id) VALUES (1) ON CONFLICT (id) DO NOTHING;

-- 2) Global recognition rules and word lists (keyword / whitelist / builtin / regex).
CREATE TABLE IF NOT EXISTS gatex_guard_rules (
  -- BY DEFAULT, not ALWAYS: restoring a snapshot must be able to keep the ids
  -- that audit events already reference in hits_json.rule_id.
  id               BIGINT      GENERATED BY DEFAULT AS IDENTITY PRIMARY KEY,
  rule_type        TEXT        NOT NULL
                               CHECK (rule_type IN ('keyword', 'whitelist', 'builtin', 'regex')),
  category         TEXT        NOT NULL DEFAULT 'general',
  name             TEXT        NOT NULL DEFAULT '',          -- builtin / regex readable name; keyword may leave it empty
  pattern          TEXT        NOT NULL DEFAULT '',          -- the word or the regular expression; empty for builtin
  detector_code    TEXT        NOT NULL DEFAULT '',          -- builtin only: phone_cn / id_card_cn / bank_card / email / private_key / cloud_ak_sk
  anchor_prefix    TEXT        NOT NULL DEFAULT '',          -- regex only: AC pre-filter anchor (e.g. "EMP-")
  match_mode       TEXT        NOT NULL DEFAULT 'auto'
                               CHECK (match_mode IN ('auto', 'word_boundary', 'substring')),
  action           TEXT        NOT NULL
                               CHECK (action IN ('block', 'mask', 'warn', 'shadow', 'allow')),
  mask_style       TEXT        NOT NULL DEFAULT 'replace'
                               CHECK (mask_style IN ('replace', 'keep_3_4', 'keep_last_4', 'keep_domain')),
  mask_replacement TEXT        NOT NULL DEFAULT '***',
  data_level       SMALLINT    NOT NULL DEFAULT 1 CHECK (data_level BETWEEN 1 AND 7),
  -- Lower number wins when two rules disagree, so 0 is not allowed: an unset
  -- priority must not outrank the seeded critical rules (private_key is 1).
  priority         SMALLINT    NOT NULL DEFAULT 100 CHECK (priority >= 1),
  enabled          BOOLEAN     NOT NULL DEFAULT TRUE,
  source           TEXT        NOT NULL DEFAULT 'manual'
                               CHECK (source IN ('manual', 'import', 'builtin')),
  remark           TEXT        NOT NULL DEFAULT '',
  -- Optimistic lock for the admin console: two editors cannot silently
  -- overwrite each other on a security rule.
  version          BIGINT      NOT NULL DEFAULT 1,
  created_at       TIMESTAMPTZ NOT NULL DEFAULT NOW(),
  updated_at       TIMESTAMPTZ NOT NULL DEFAULT NOW(),
  created_by       BIGINT,
  updated_by       BIGINT,
  CONSTRAINT chk_guard_builtin_code         CHECK ((rule_type = 'builtin' AND detector_code <> '') OR (rule_type <> 'builtin' AND detector_code = '')),
  CONSTRAINT chk_guard_non_builtin_pattern  CHECK (rule_type = 'builtin' OR char_length(pattern) BETWEEN 1 AND 500),
  CONSTRAINT chk_guard_builtin_pattern      CHECK (rule_type <> 'builtin' OR pattern = ''),
  CONSTRAINT chk_guard_builtin_source       CHECK (rule_type <> 'builtin' OR source = 'builtin'),
  CONSTRAINT chk_guard_anchor_only_regex    CHECK (rule_type = 'regex' OR anchor_prefix = ''),
  CONSTRAINT chk_guard_whitelist_action     CHECK (rule_type <> 'whitelist' OR action = 'allow'),
  CONSTRAINT chk_guard_non_whitelist_action CHECK (rule_type = 'whitelist' OR action <> 'allow')
);

-- Non-builtin rules are unique per (rule_type, pattern), so a 100k-entry word
-- list imports idempotently; builtin rules are unique per detector_code.
CREATE UNIQUE INDEX IF NOT EXISTS uq_gatex_guard_rules_type_pattern
  ON gatex_guard_rules (rule_type, pattern)
  WHERE rule_type <> 'builtin';

CREATE UNIQUE INDEX IF NOT EXISTS uq_gatex_guard_rules_builtin_code
  ON gatex_guard_rules (detector_code)
  WHERE rule_type = 'builtin';

-- Snapshot builds load every enabled rule in one ordered pass.
CREATE INDEX IF NOT EXISTS idx_gatex_guard_rules_active_load
  ON gatex_guard_rules (rule_type, priority, id)
  WHERE enabled = TRUE;

-- Admin console list filtering and ordering.
CREATE INDEX IF NOT EXISTS idx_gatex_guard_rules_filter
  ON gatex_guard_rules (rule_type, category, action, data_level, updated_at DESC);

-- The console's default list order. updated_at alone is not unique (one import
-- shares a single NOW()), so id breaks the tie and keeps paging stable.
CREATE INDEX IF NOT EXISTS idx_gatex_guard_rules_recent
  ON gatex_guard_rules (updated_at DESC, id DESC);

-- "Only the disabled rules" is a frequent console filter, and the active-load
-- index is partial on enabled = TRUE, so it cannot serve it.
CREATE INDEX IF NOT EXISTS idx_gatex_guard_rules_enabled_recent
  ON gatex_guard_rules (enabled, updated_at DESC, id DESC);

-- The console searches name and pattern with ILIKE '%…%': trigram indexes serve
-- it. pg_trgm is optional, as in gatex_0016: without it the search still works,
-- by scanning this table.
DO $$
BEGIN
  BEGIN
    CREATE EXTENSION IF NOT EXISTS pg_trgm;
  EXCEPTION WHEN OTHERS THEN
    RAISE NOTICE 'pg_trgm extension not created: %', SQLERRM;
  END;
  IF EXISTS (SELECT 1 FROM pg_extension WHERE extname = 'pg_trgm') THEN
    EXECUTE 'CREATE INDEX IF NOT EXISTS idx_gatex_guard_rules_name_trgm
             ON gatex_guard_rules USING gin (name gin_trgm_ops)';
    EXECUTE 'CREATE INDEX IF NOT EXISTS idx_gatex_guard_rules_pattern_trgm
             ON gatex_guard_rules USING gin (pattern gin_trgm_ops)';
  ELSE
    RAISE NOTICE 'skip the guard rule trigram indexes because pg_trgm is unavailable';
  END IF;
END $$;

-- The six builtin Go recognisers. Idempotent: an administrator's later edits
-- to these rows are never overwritten by a re-run.
INSERT INTO gatex_guard_rules
  (rule_type, category, name, detector_code, action, mask_style, data_level, priority, source)
VALUES
  ('builtin', 'pii',    '中国大陆手机号',   'phone_cn',    'mask',  'keep_3_4',    4, 10, 'builtin'),
  ('builtin', 'pii',    '18位身份证号',     'id_card_cn',  'mask',  'replace',     5, 10, 'builtin'),
  ('builtin', 'pii',    '银行卡号',         'bank_card',   'mask',  'keep_last_4', 5, 10, 'builtin'),
  ('builtin', 'pii',    '电子邮箱',         'email',       'warn',  'keep_domain', 3, 20, 'builtin'),
  ('builtin', 'secret', '私钥块(PEM)',      'private_key', 'block', 'replace',     7,  1, 'builtin'),
  ('builtin', 'secret', '云/AI平台AK-SK',   'cloud_ak_sk', 'block', 'replace',     7,  1, 'builtin')
ON CONFLICT (detector_code) WHERE rule_type = 'builtin' DO NOTHING;

-- 3) Per-API-key default level and exemptions (no foreign key into api_keys).
CREATE TABLE IF NOT EXISTS gatex_guard_key_policies (
  api_key_id         BIGINT      PRIMARY KEY,
  default_data_level SMALLINT    NOT NULL DEFAULT 1 CHECK (default_data_level BETWEEN 1 AND 7),
  exempt_mode        TEXT        NOT NULL DEFAULT 'none'
                                 CHECK (exempt_mode IN ('none', 'full_bypass', 'shadow_only', 'category_exempt')),
  exempt_categories  JSONB       NOT NULL DEFAULT '[]'::jsonb
                                 CHECK (jsonb_typeof(exempt_categories) = 'array'),
  remark             TEXT        NOT NULL DEFAULT '',
  updated_at         TIMESTAMPTZ NOT NULL DEFAULT NOW(),
  updated_by         BIGINT,
  CONSTRAINT chk_guard_key_policies_category_exempt CHECK (
    exempt_mode <> 'category_exempt'
    OR CASE WHEN jsonb_typeof(exempt_categories) = 'array'
            THEN jsonb_array_length(exempt_categories) > 0
            ELSE FALSE END
  )
);

-- 4) Published rule snapshots (the version every instance aligns on).
CREATE TABLE IF NOT EXISTS gatex_guard_snapshots (
  version      BIGINT      GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
  rule_count   INTEGER     NOT NULL DEFAULT 0 CHECK (rule_count >= 0),
  checksum     TEXT        NOT NULL,
  -- The rules as published, so a version can be restored without guessing.
  payload      JSONB,
  status       TEXT        NOT NULL DEFAULT 'published'
                           CHECK (status IN ('published', 'rolled_back')),
  note         TEXT        NOT NULL DEFAULT '',
  published_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
  published_by BIGINT,
  -- Set when this version is rolled back, so the history stays readable.
  rolled_back_at TIMESTAMPTZ,
  rolled_back_by BIGINT
);

-- 5) Bypass audit: what the guard decided, per request.
CREATE TABLE IF NOT EXISTS gatex_guard_events (
  id                BIGINT      GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
  request_id        TEXT        NOT NULL CHECK (char_length(request_id) BETWEEN 1 AND 128),
  source            TEXT        NOT NULL CHECK (source IN ('gateway', 'moderation_api')),
  api_key_id        BIGINT,
  user_id           BIGINT,
  group_id          BIGINT,
  protocol          TEXT        NOT NULL DEFAULT '',
  endpoint          TEXT        NOT NULL DEFAULT '',
  model             TEXT        NOT NULL DEFAULT '',
  final_action      TEXT        NOT NULL
                                CHECK (final_action IN ('block', 'mask', 'hard_filter', 'warn', 'shadow', 'allow')),
  data_level        SMALLINT    NOT NULL DEFAULT 1 CHECK (data_level BETWEEN 1 AND 7),
  sensitive_content BOOLEAN     NOT NULL DEFAULT FALSE,
  -- hit_count is the true number of hits; hits_json is capped, so the two can
  -- legitimately differ.
  hit_count         INTEGER     NOT NULL DEFAULT 0 CHECK (hit_count >= 0),
  hits_json         JSONB       NOT NULL DEFAULT '[]'::jsonb,
  input_excerpt     TEXT        NOT NULL DEFAULT '' CHECK (char_length(input_excerpt) <= 1024),
  latency_us        INTEGER     NOT NULL DEFAULT 0 CHECK (latency_us >= 0),
  snapshot_version  BIGINT      NOT NULL DEFAULT 0,
  created_at        TIMESTAMPTZ NOT NULL DEFAULT NOW(),
  CONSTRAINT chk_guard_events_hits_json CHECK (
    CASE jsonb_typeof(hits_json)
      WHEN 'array' THEN jsonb_array_length(hits_json) <= 200
      ELSE FALSE
    END
  )
);

CREATE INDEX IF NOT EXISTS idx_gatex_guard_events_created_at
  ON gatex_guard_events (created_at DESC);
-- Two two-column indexes rather than one three-column: the console filters by
-- action or by level, rarely by both, and a middle column would block the time
-- range from being an index condition.
CREATE INDEX IF NOT EXISTS idx_gatex_guard_events_action_created
  ON gatex_guard_events (final_action, created_at DESC);
CREATE INDEX IF NOT EXISTS idx_gatex_guard_events_level_created
  ON gatex_guard_events (data_level, created_at DESC);
CREATE INDEX IF NOT EXISTS idx_gatex_guard_events_request_id
  ON gatex_guard_events (request_id);
CREATE INDEX IF NOT EXISTS idx_gatex_guard_events_api_key_id
  ON gatex_guard_events (api_key_id, created_at DESC)
  WHERE api_key_id IS NOT NULL;
CREATE INDEX IF NOT EXISTS idx_gatex_guard_events_user_id
  ON gatex_guard_events (user_id, created_at DESC)
  WHERE user_id IS NOT NULL;
CREATE INDEX IF NOT EXISTS idx_gatex_guard_events_group_id
  ON gatex_guard_events (group_id, created_at DESC)
  WHERE group_id IS NOT NULL;
