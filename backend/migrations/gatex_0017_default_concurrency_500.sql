-- GateX: the concurrency a new member gets is 500 (was upstream's 5).
--
-- The code default (config default.user_concurrency, setup) is 500 now, but an
-- installed instance keeps the config.yaml its setup wrote (user_concurrency: 5)
-- and may have that value seeded into settings. The settings row wins over the
-- config, so it is written here: created as 500 when missing, raised to 500 when
-- it is still the untouched seed ('5'). Any other value was set on purpose and
-- is kept. Existing members keep their own limit.
-- Immutable once released.

SET LOCAL lock_timeout = '5s';

INSERT INTO settings (key, value, updated_at)
VALUES ('default_concurrency', '500', NOW())
ON CONFLICT (key) DO UPDATE SET value = '500', updated_at = NOW()
WHERE settings.value = '5';
