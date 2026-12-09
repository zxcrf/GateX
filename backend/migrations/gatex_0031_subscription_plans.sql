-- GateX 订阅套餐 (subscription plans / tiers: Plus, Pro, Max ...). A plan is
-- one upstream group of the subscription type that serves the catalog exactly
-- like the public group (allowlist, routes, the public channel's binding, the
-- source accounts); plans differ only in their daily / weekly / monthly quota,
-- which lives on the upstream group (groups.*_limit_usd, in yuan since GateX
-- bills in CNY) and which GateX keeps equal to the plan's. The catalog
-- reconciliation makes each plan's group through upstream's services (never
-- by SQL) and records group_id; NULL until then.
--
-- tier orders the plans (higher = more): assigning a higher plan to a member
-- who holds a lower one switches at once (upgrade), a lower one is scheduled
-- for the end of the current subscription (downgrade, gatex_subscription_changes).
-- A member holds one plan at a time.
--
-- The single subscription group of gatex_0028 becomes the first plan (标准),
-- with the quota its group has (a limit of 0 is upstream's "no limit", so it
-- becomes NULL). gatex_public_gateway.sub_group_id keeps naming that plan's
-- group, for a rollback to the version before this one.
--
-- The grants snapshot reads the plan group ids, so a change is logged for it
-- (gatex_0013).
--
-- Immutable once released: never edit, add gatex_NNNN_*.sql instead.

SET LOCAL lock_timeout = '5s';

CREATE TABLE IF NOT EXISTS gatex_subscription_plans (
  id BIGSERIAL PRIMARY KEY,
  name VARCHAR(32) NOT NULL,
  tier INT NOT NULL,
  daily_limit DECIMAL(20, 8),
  weekly_limit DECIMAL(20, 8),
  monthly_limit DECIMAL(20, 8),
  group_name VARCHAR(100) NOT NULL UNIQUE,
  group_id BIGINT UNIQUE,
  disabled_at TIMESTAMPTZ,
  created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
  updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
  CONSTRAINT gatex_subscription_plans_tier_uq UNIQUE (tier) DEFERRABLE INITIALLY DEFERRED,
  CHECK (daily_limit IS NULL OR daily_limit > 0),
  CHECK (weekly_limit IS NULL OR weekly_limit > 0),
  CHECK (monthly_limit IS NULL OR monthly_limit > 0)
);
CREATE UNIQUE INDEX IF NOT EXISTS gatex_subscription_plans_name_uidx ON gatex_subscription_plans (lower(name));

INSERT INTO gatex_subscription_plans (name, tier, daily_limit, weekly_limit, monthly_limit, group_name, group_id)
SELECT '标准', 1, NULLIF(GREATEST(g.daily_limit_usd, 0), 0), NULLIF(GREATEST(g.weekly_limit_usd, 0), 0),
       NULLIF(GREATEST(g.monthly_limit_usd, 0), 0), 'gatex-public-sub', pg.sub_group_id
FROM gatex_public_gateway pg
LEFT JOIN groups g ON g.id = pg.sub_group_id
WHERE pg.id = 1 AND pg.sub_group_id IS NOT NULL
  AND NOT EXISTS (SELECT 1 FROM gatex_subscription_plans);


-- Plan changes: an upgrade is applied at once and recorded here; a downgrade
-- waits (pending) until the subscription it replaces ends, then GateX assigns
-- the lower plan and moves the member's subscription keys to it. One pending
-- change per member; revoking the current subscription cancels it.
CREATE TABLE IF NOT EXISTS gatex_subscription_changes (
  id BIGSERIAL PRIMARY KEY,
  user_id BIGINT NOT NULL,
  kind VARCHAR(16) NOT NULL CHECK (kind IN ('upgrade','downgrade')),
  from_subscription_id BIGINT NOT NULL,
  from_plan_id BIGINT REFERENCES gatex_subscription_plans(id),
  to_plan_id BIGINT NOT NULL REFERENCES gatex_subscription_plans(id),
  validity_days INT NOT NULL CHECK (validity_days > 0),
  notes TEXT NOT NULL DEFAULT '',
  status VARCHAR(16) NOT NULL DEFAULT 'pending' CHECK (status IN ('pending','applied','canceled')),
  to_subscription_id BIGINT,
  cancel_reason VARCHAR(32) NOT NULL DEFAULT '',
  last_error TEXT NOT NULL DEFAULT '',
  created_by_member_id BIGINT,
  assigned_by BIGINT,
  created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
  updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
  applied_at TIMESTAMPTZ,
  canceled_at TIMESTAMPTZ
);
CREATE UNIQUE INDEX IF NOT EXISTS gatex_subscription_changes_pending_uidx ON gatex_subscription_changes (user_id) WHERE status = 'pending';
CREATE INDEX IF NOT EXISTS gatex_subscription_changes_from_idx ON gatex_subscription_changes (from_subscription_id);

DROP TRIGGER IF EXISTS gatex_subscription_plans_log ON gatex_subscription_plans;
CREATE TRIGGER gatex_subscription_plans_log AFTER INSERT OR DELETE OR UPDATE OF group_id ON gatex_subscription_plans
  FOR EACH STATEMENT EXECUTE FUNCTION gatex_grant_changed();
