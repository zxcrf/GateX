-- GateX: scheduling/routing policy templates, provider routing attributes,
-- model source roles (primary vs fallback), and cross-model fallback targets.
-- Immutable once released. Touches only GateX tables (no upstream Ent schema edits).

SET LOCAL lock_timeout = '5s';

-- 1. Routing policy templates (pure machine selection & resilience rules; no quota fields).
CREATE TABLE IF NOT EXISTS gatex_routing_policies (
  id BIGSERIAL PRIMARY KEY,
  code VARCHAR(64) NOT NULL CHECK (code ~ '^[a-z][a-z0-9_-]{1,63}$'),
  name VARCHAR(100) NOT NULL CHECK (btrim(name) <> ''),
  description VARCHAR(500) NOT NULL DEFAULT '',
  selection_mode VARCHAR(16) NOT NULL DEFAULT 'default'
    CHECK (selection_mode IN ('default','ttft','tpot','weight')),
  strategy_params JSONB NOT NULL DEFAULT '{}'::jsonb CHECK (jsonb_typeof(strategy_params) = 'object'),
  ttft_p99_fallback_enabled BOOLEAN NOT NULL DEFAULT FALSE,
  model_fallback_enabled BOOLEAN NOT NULL DEFAULT TRUE,
  vip_fast_tier_enabled BOOLEAN NOT NULL DEFAULT TRUE,
  -- Reserved for data-security integration (inactive in Stage 1/2).
  sensitive_hard_filter_enabled BOOLEAN NOT NULL DEFAULT FALSE,
  enabled BOOLEAN NOT NULL DEFAULT TRUE,
  is_default BOOLEAN NOT NULL DEFAULT FALSE,
  is_builtin BOOLEAN NOT NULL DEFAULT FALSE,
  created_by_member_id BIGINT,
  updated_by_member_id BIGINT,
  created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
  updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
);
CREATE UNIQUE INDEX IF NOT EXISTS gatex_routing_policies_code_uidx ON gatex_routing_policies (code);
CREATE UNIQUE INDEX IF NOT EXISTS gatex_routing_policies_name_uidx ON gatex_routing_policies (lower(name));
CREATE UNIQUE INDEX IF NOT EXISTS gatex_routing_policies_default_uidx ON gatex_routing_policies (is_default) WHERE is_default;

INSERT INTO gatex_routing_policies (
  code, name, description, selection_mode, ttft_p99_fallback_enabled, model_fallback_enabled, vip_fast_tier_enabled, is_default, is_builtin
)
VALUES
  ('default-affinity', '全局默认策略（Default · 保持亲和）', '按优先级分层，同层保持会话缓存亲和并按负载率均衡，满载自动软漂移', 'default', FALSE, TRUE, TRUE, TRUE, TRUE),
  ('fast-ttft',        '极速低延迟策略（TTFT 优先）',       '按优先级分层，同层优先选择首字延迟（TTFT）最低的健康节点，适合实时交互', 'ttft',    TRUE,  TRUE, TRUE, FALSE, TRUE),
  ('throughput-tpot',  '批量高吞吐策略（TPOT 优先）',       '按优先级分层，同层优先选择单 Token 生成耗时（TPOT）最低的节点，适合批量任务', 'tpot',    FALSE, TRUE, TRUE, FALSE, TRUE),
  ('smooth-weight',    '平滑权重分配策略（Weight）',         '按优先级分层，同层按账号权重（load_factor）执行平滑加权轮询，带亲和容差', 'weight',  FALSE, TRUE, TRUE, FALSE, TRUE)
ON CONFLICT (code) DO NOTHING;

-- 2. Provider node attributes: internal/external region, performance tier, TTFT P99 threshold, data-level ceiling.
ALTER TABLE gatex_providers
  ADD COLUMN IF NOT EXISTS region VARCHAR(32) NOT NULL DEFAULT 'internal'
    CHECK (region IN ('internal','external')),
  ADD COLUMN IF NOT EXISTS performance_tier VARCHAR(16) NOT NULL DEFAULT 'normal'
    CHECK (performance_tier IN ('normal','fast')),
  ADD COLUMN IF NOT EXISTS ttft_p99_threshold_ms INT NOT NULL DEFAULT 0
    CHECK (ttft_p99_threshold_ms >= 0),
  ADD COLUMN IF NOT EXISTS max_data_level SMALLINT NOT NULL DEFAULT 0
    CHECK (max_data_level >= 0 AND max_data_level <= 100);

-- 3. Catalog sources: separate primary pool from ordered fallback-only sources.
ALTER TABLE gatex_model_sources
  ADD COLUMN IF NOT EXISTS source_role VARCHAR(16) NOT NULL DEFAULT 'primary'
    CHECK (source_role IN ('primary','fallback')),
  ADD COLUMN IF NOT EXISTS fallback_priority INT NOT NULL DEFAULT 0
    CHECK (fallback_priority >= 0);

CREATE INDEX IF NOT EXISTS gatex_model_sources_ver_role_idx
  ON gatex_model_sources (version_id, source_role, fallback_priority, id);

-- 4. Catalog models: manual concurrency cap C_m_hat, per-model QoS rollout mode, override flag.
ALTER TABLE gatex_models
  ADD COLUMN IF NOT EXISTS capped_cm INT NOT NULL DEFAULT 0 CHECK (capped_cm >= 0),
  ADD COLUMN IF NOT EXISTS qos_mode VARCHAR(16) NOT NULL DEFAULT 'inherit'
    CHECK (qos_mode IN ('inherit','off','shadow','enforce')),
  ADD COLUMN IF NOT EXISTS qos_override_enabled BOOLEAN NOT NULL DEFAULT FALSE;

-- 5. Cross-model / cross-platform fallback target chain.
CREATE TABLE IF NOT EXISTS gatex_model_fallback_models (
  model_id BIGINT NOT NULL REFERENCES gatex_models(id) ON DELETE CASCADE,
  priority INT NOT NULL DEFAULT 0 CHECK (priority >= 0),
  fallback_model_id BIGINT NOT NULL REFERENCES gatex_models(id) ON DELETE CASCADE,
  created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
  PRIMARY KEY (model_id, fallback_model_id),
  CHECK (model_id <> fallback_model_id)
);
CREATE INDEX IF NOT EXISTS gatex_model_fallback_models_order_idx
  ON gatex_model_fallback_models (model_id, priority, fallback_model_id);
