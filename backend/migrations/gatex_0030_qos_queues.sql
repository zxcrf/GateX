-- GateX: Tiered QoS settings, user VIP attributes, scene preset templates,
-- scenario concurrency queues (with built-in 100% balance default queue),
-- API key QoS bindings, and per-model override quotas.
-- Immutable once released. Touches only GateX tables (no upstream Ent schema edits).

SET LOCAL lock_timeout = '5s';

-- 1. Global QoS rollout switch singleton (off | shadow | enforce).
CREATE TABLE IF NOT EXISTS gatex_qos_settings (
  id SMALLINT PRIMARY KEY DEFAULT 1 CHECK (id = 1),
  global_mode VARCHAR(16) NOT NULL DEFAULT 'off'
    CHECK (global_mode IN ('off','shadow','enforce')),
  updated_by_member_id BIGINT,
  updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

INSERT INTO gatex_qos_settings (id, global_mode)
VALUES (1, 'off')
ON CONFLICT (id) DO NOTHING;

-- 2. User-level VIP attribute on gatex_users (cross-team person identity).
ALTER TABLE gatex_users
  ADD COLUMN IF NOT EXISTS is_vip BOOLEAN NOT NULL DEFAULT FALSE,
  ADD COLUMN IF NOT EXISTS vip_granted_at TIMESTAMPTZ;

CREATE INDEX IF NOT EXISTS gatex_users_vip_idx
  ON gatex_users (id) WHERE is_vip AND deleted_at IS NULL;

-- 3. Scenario preset templates (defaults for newly created QoS queues).
CREATE TABLE IF NOT EXISTS gatex_qos_templates (
  id BIGSERIAL PRIMARY KEY,
  code VARCHAR(64) NOT NULL CHECK (code ~ '^[a-z][a-z0-9_-]{1,63}$'),
  name VARCHAR(100) NOT NULL CHECK (btrim(name) <> ''),
  description VARCHAR(500) NOT NULL DEFAULT '',
  default_priority SMALLINT NOT NULL DEFAULT 3 CHECK (default_priority BETWEEN 1 AND 4),
  default_max_wait_seconds INT NOT NULL DEFAULT 10 CHECK (default_max_wait_seconds BETWEEN 1 AND 45),
  default_overflow_mode VARCHAR(16) NOT NULL DEFAULT 'retry_pool'
    CHECK (default_overflow_mode IN ('fallback','retry_pool','fail_fast')),
  default_routing_policy_id BIGINT REFERENCES gatex_routing_policies(id) ON DELETE RESTRICT,
  default_profile_isl INT NOT NULL DEFAULT 4000 CHECK (default_profile_isl >= 0),
  default_profile_osl INT NOT NULL DEFAULT 600 CHECK (default_profile_osl >= 0),
  default_profile_cache_hit_pct SMALLINT NOT NULL DEFAULT 50 CHECK (default_profile_cache_hit_pct BETWEEN 0 AND 100),
  default_min_pct SMALLINT NOT NULL DEFAULT 0 CHECK (default_min_pct BETWEEN 0 AND 100),
  default_max_pct SMALLINT NOT NULL DEFAULT 100 CHECK (default_max_pct BETWEEN 0 AND 100 AND default_max_pct >= default_min_pct),
  is_builtin BOOLEAN NOT NULL DEFAULT FALSE,
  created_by_member_id BIGINT,
  updated_by_member_id BIGINT,
  created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
  updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

CREATE UNIQUE INDEX IF NOT EXISTS gatex_qos_templates_code_uidx
  ON gatex_qos_templates (code);
CREATE UNIQUE INDEX IF NOT EXISTS gatex_qos_templates_name_uidx
  ON gatex_qos_templates (lower(name));

DO $$
BEGIN
  IF NOT EXISTS (SELECT 1 FROM gatex_qos_templates) THEN
    INSERT INTO gatex_qos_templates (
      code, name, description, default_priority, default_max_wait_seconds, default_overflow_mode,
      default_routing_policy_id, default_profile_isl, default_profile_osl, default_profile_cache_hit_pct,
      default_min_pct, default_max_pct, is_builtin
    )
    VALUES
      (
        'realtime',
        '实时生产',
        '适用于一线实时客服、装维助手等交互场景，短等待快速响应，超时可溢出兜底备源',
        1,
        3,
        'fallback',
        (SELECT id FROM gatex_routing_policies WHERE code = 'fast-ttft' LIMIT 1),
        2000,
        300,
        30,
        40,
        80,
        TRUE
      ),
      (
        'agent',
        '长程智能体',
        '适用于运维根因 Agent 与长链路工具调用，高缓存命中与适度等待',
        2,
        20,
        'retry_pool',
        (SELECT id FROM gatex_routing_policies WHERE code = 'default-affinity' LIMIT 1),
        24000,
        1200,
        80,
        30,
        60,
        TRUE
      ),
      (
        'general',
        '通用办公',
        '适用于日常办公问答、写作及默认兜底流量，保持会话缓存亲和',
        3,
        10,
        'retry_pool',
        (SELECT id FROM gatex_routing_policies WHERE code = 'default-affinity' LIMIT 1),
        4000,
        600,
        50,
        20,
        70,
        TRUE
      ),
      (
        'batch',
        '离线批量',
        '适用于历史话务质检与夜间回归批量任务，低优先级高吞吐并在闲时借用余量',
        4,
        30,
        'fail_fast',
        (SELECT id FROM gatex_routing_policies WHERE code = 'throughput-tpot' LIMIT 1),
        16000,
        400,
        20,
        0,
        20,
        TRUE
      )
    ON CONFLICT DO NOTHING;
  END IF;
END $$;

-- 4. Global scenario concurrency queues (min_pct across enabled queues always sums to 100).
CREATE TABLE IF NOT EXISTS gatex_qos_queues (
  id BIGSERIAL PRIMARY KEY,
  code VARCHAR(64) NOT NULL CHECK (code ~ '^[a-z][a-z0-9_-]{1,63}$'),
  name VARCHAR(100) NOT NULL CHECK (btrim(name) <> ''),
  description VARCHAR(500) NOT NULL DEFAULT '',
  template_id BIGINT REFERENCES gatex_qos_templates(id) ON DELETE SET NULL,
  priority SMALLINT NOT NULL DEFAULT 3 CHECK (priority BETWEEN 1 AND 4),
  max_wait_seconds INT NOT NULL DEFAULT 10 CHECK (max_wait_seconds BETWEEN 1 AND 45),
  overflow_mode VARCHAR(16) NOT NULL DEFAULT 'retry_pool'
    CHECK (overflow_mode IN ('fallback','retry_pool','fail_fast')),
  min_pct SMALLINT NOT NULL DEFAULT 0 CHECK (min_pct BETWEEN 0 AND 100),
  max_pct SMALLINT NOT NULL DEFAULT 100 CHECK (max_pct BETWEEN 0 AND 100 AND max_pct >= min_pct),
  hard_reserve BOOLEAN NOT NULL DEFAULT FALSE,
  per_key_max INT NOT NULL DEFAULT 0 CHECK (per_key_max >= 0),
  routing_policy_id BIGINT REFERENCES gatex_routing_policies(id) ON DELETE RESTRICT,
  profile_isl INT NOT NULL DEFAULT 0 CHECK (profile_isl >= 0),
  profile_osl INT NOT NULL DEFAULT 0 CHECK (profile_osl >= 0),
  profile_cache_hit_pct SMALLINT NOT NULL DEFAULT 0 CHECK (profile_cache_hit_pct BETWEEN 0 AND 100),
  enabled BOOLEAN NOT NULL DEFAULT TRUE,
  is_default BOOLEAN NOT NULL DEFAULT FALSE,
  created_by_member_id BIGINT,
  updated_by_member_id BIGINT,
  created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
  updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
  CHECK (NOT is_default OR enabled)
);

CREATE UNIQUE INDEX IF NOT EXISTS gatex_qos_queues_code_uidx
  ON gatex_qos_queues (code);
CREATE UNIQUE INDEX IF NOT EXISTS gatex_qos_queues_name_uidx
  ON gatex_qos_queues (lower(name));
CREATE UNIQUE INDEX IF NOT EXISTS gatex_qos_queues_default_uidx
  ON gatex_qos_queues (is_default) WHERE is_default;

DO $$
BEGIN
  IF NOT EXISTS (SELECT 1 FROM gatex_qos_queues WHERE is_default) THEN
    INSERT INTO gatex_qos_queues (
      code, name, description, template_id, priority, max_wait_seconds, overflow_mode,
      min_pct, max_pct, hard_reserve, per_key_max, routing_policy_id,
      profile_isl, profile_osl, profile_cache_hit_pct, enabled, is_default
    )
    VALUES (
      'default',
      'default 默认队列',
      '内置全局兜底队列（不可停用、不可删除），自动承接所有未绑定场景队列的 API Key 与剩余保底配额',
      (SELECT id FROM gatex_qos_templates WHERE code = 'general' LIMIT 1),
      3,
      10,
      'retry_pool',
      100,
      100,
      FALSE,
      0,
      (SELECT id FROM gatex_routing_policies WHERE code = 'default-affinity' LIMIT 1),
      4000,
      600,
      50,
      TRUE,
      TRUE
    )
    ON CONFLICT DO NOTHING;
  END IF;
END $$;

-- 5. API Key QoS bindings sidecar table (keeps upstream api_keys table untouched).
CREATE TABLE IF NOT EXISTS gatex_api_key_qos_bindings (
  api_key_id BIGINT PRIMARY KEY,
  queue_id BIGINT REFERENCES gatex_qos_queues(id) ON DELETE SET NULL,
  is_vip BOOLEAN NOT NULL DEFAULT FALSE,
  vip_granted_at TIMESTAMPTZ,
  per_key_max_override INT CHECK (per_key_max_override IS NULL OR per_key_max_override >= 0),
  routing_policy_id BIGINT REFERENCES gatex_routing_policies(id) ON DELETE RESTRICT,
  updated_by_member_id BIGINT,
  updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

CREATE INDEX IF NOT EXISTS gatex_api_key_qos_queue_idx
  ON gatex_api_key_qos_bindings (queue_id) WHERE queue_id IS NOT NULL;
CREATE INDEX IF NOT EXISTS gatex_api_key_qos_vip_idx
  ON gatex_api_key_qos_bindings (api_key_id) WHERE is_vip;
CREATE INDEX IF NOT EXISTS gatex_api_key_qos_policy_idx
  ON gatex_api_key_qos_bindings (routing_policy_id) WHERE routing_policy_id IS NOT NULL;

-- 6. Per-model quota overrides (synced transactionally when global queues change).
CREATE TABLE IF NOT EXISTS gatex_qos_model_overrides (
  model_id BIGINT NOT NULL REFERENCES gatex_models(id) ON DELETE CASCADE,
  queue_id BIGINT NOT NULL REFERENCES gatex_qos_queues(id) ON DELETE CASCADE,
  min_pct SMALLINT NOT NULL DEFAULT 0 CHECK (min_pct BETWEEN 0 AND 100),
  max_pct SMALLINT NOT NULL DEFAULT 100 CHECK (max_pct BETWEEN 0 AND 100 AND max_pct >= min_pct),
  updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
  PRIMARY KEY (model_id, queue_id)
);
