-- Graceful-shutdown e2e (kind-e2e.sh step 7): a DeepSeek account speaking Chat Completions to the slow mock
-- upstream (slow-upstream.py), in its own group, and an API key of the first admin on that group.
-- Runs after the upgrade, so the gateway accounts are gatex_gateway_users (gatex_0032).
--   psql -v base_url=http://<mock>:8000 -v api_key=sk-... -f e2e-slow-upstream.sql
UPDATE gatex_gateway_users SET balance = 1000
WHERE id = (SELECT id FROM gatex_gateway_users WHERE role = 'admin' AND deleted_at IS NULL ORDER BY id LIMIT 1);

WITH g AS (
  INSERT INTO groups (name, platform, status) VALUES ('e2e-slow', 'deepseek', 'active') RETURNING id
), a AS (
  INSERT INTO accounts (name, platform, type, credentials, status, schedulable, concurrency)
  VALUES ('e2e-slow', 'deepseek', 'apikey',
          jsonb_build_object('api_key', 'sk-e2e-upstream', 'base_url', :'base_url',
                             'api_protocol', 'chat_completions', 'account_mode', 'payg'),
          'active', TRUE, 100)
  RETURNING id
), ag AS (
  INSERT INTO account_groups (account_id, group_id) SELECT a.id, g.id FROM a, g RETURNING group_id
)
INSERT INTO api_keys (user_id, key, name, group_id, status)
SELECT (SELECT id FROM gatex_gateway_users WHERE role = 'admin' AND deleted_at IS NULL ORDER BY id LIMIT 1), :'api_key', 'e2e-slow', ag.group_id, 'active'
FROM ag
RETURNING id;
