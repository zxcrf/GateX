-- People, teams and memberships of a GateX database, merged into AIStack's tables. Run by merge.sh, in AIStack's
-- database, in one transaction, with the staging tables gx_* already filled and, as psql variables, where GateX's
-- numbering stands (users_next, teams_next, members_next).
--
-- The same person is found by e-mail, the same team by code. GateX's values win: its login, status and names are
-- what people use. GateX's numbers stay as they are; AIStack's own rows get new ones after them. Except:
--   - a person whose GateX password is still the temporary one an import gave (must_change_password) keeps the
--     AIStack password they actually use;
--   - a person keeps the higher of the two roles (platform_admin, then ops_admin, then user);
--   - an AIStack team whose name a GateX team takes, under the same parent, is renamed "name（code）".
-- Each exception is reported as a warning.

SET LOCAL client_min_messages = warning;

-- AIStack's people as they were, for the rules above and the check at the end.
CREATE TEMP TABLE ai_users AS
SELECT lower(email) AS email, password_hash, must_change_password, system_role
FROM users WHERE deleted_at IS NULL AND email IS NOT NULL;
CREATE UNIQUE INDEX ON ai_users (email);

-- The higher of two roles.
CREATE FUNCTION pg_temp.higher_role(a TEXT, b TEXT) RETURNS TEXT LANGUAGE sql IMMUTABLE AS $$
  SELECT CASE WHEN 'platform_admin' IN (a, b) THEN 'platform_admin'
              WHEN 'ops_admin' IN (a, b) THEN 'ops_admin'
              ELSE coalesce(b, a) END
$$;

-- Whether the AIStack password is kept: GateX's is still an unused temporary one, and AIStack has one.
CREATE FUNCTION pg_temp.keeps_aistack_password(gx_must_change BOOLEAN, ai_hash TEXT) RETURNS BOOLEAN
LANGUAGE sql IMMUTABLE AS $$ SELECT coalesce(gx_must_change, FALSE) AND ai_hash IS NOT NULL $$;

-- 1. AIStack's numbers, out of the way. Teams one by one, parents first: their paths follow.
UPDATE team_memberships SET gatex_id = gatex_id + 1000000000;
UPDATE users SET gatex_id = gatex_id + 1000000000;
DO $$
DECLARE t RECORD;
BEGIN
  FOR t IN SELECT id FROM teams ORDER BY depth, gatex_id LOOP
    UPDATE teams SET gatex_id = gatex_id + 1000000000 WHERE id = t.id;
  END LOOP;
END $$;

-- Rows added below without a number take one up there too, until step 5.
SELECT setval(pg_get_serial_sequence('team_memberships', 'gatex_id'), 2000000000);

-- 2. People.
DO $$
DECLARE n BIGINT;
BEGIN
  SELECT count(*) INTO n FROM gx_users g JOIN ai_users a USING (email)
  WHERE g.deleted_at IS NULL AND pg_temp.keeps_aistack_password(g.must_change_password, a.password_hash);
  IF n > 0 THEN RAISE WARNING '% people keep their AIStack password (their GateX one was an unused temporary password)', n; END IF;
  SELECT count(*) INTO n FROM gx_users g JOIN ai_users a USING (email)
  WHERE g.deleted_at IS NULL AND pg_temp.higher_role(a.system_role, g.system_role) IS DISTINCT FROM g.system_role;
  IF n > 0 THEN RAISE WARNING '% people keep their higher AIStack role', n; END IF;
END $$;

UPDATE users u SET gatex_id = g.gatex_id, gatex_managed = TRUE, email = g.email, display_name = g.display_name,
  password_hash = CASE WHEN pg_temp.keeps_aistack_password(g.must_change_password, u.password_hash)
                       THEN u.password_hash ELSE g.password_hash END,
  must_change_password = CASE WHEN pg_temp.keeps_aistack_password(g.must_change_password, u.password_hash)
                              THEN u.must_change_password ELSE g.must_change_password END,
  system_role = pg_temp.higher_role(u.system_role, g.system_role),
  status = g.status, disabled_reason = g.disabled_reason, last_login_at = g.last_login_at, is_vip = g.is_vip,
  vip_granted_at = g.vip_granted_at, updated_at = now()
FROM gx_users g WHERE lower(u.email) = g.email AND u.deleted_at IS NULL AND g.deleted_at IS NULL;

INSERT INTO users (gatex_id, gatex_managed, username, email, display_name, password_hash, system_role, status, disabled_reason,
  must_change_password, last_login_at, is_vip, vip_granted_at, email_verified_at, created_at, updated_at, deleted_at)
SELECT gatex_id, TRUE, username, email, display_name, password_hash, system_role, status, disabled_reason,
  must_change_password, last_login_at, is_vip, vip_granted_at, created_at, created_at, updated_at, deleted_at
FROM gx_users g WHERE NOT EXISTS (SELECT 1 FROM users u WHERE u.gatex_id = g.gatex_id) ORDER BY gatex_id;

-- As AIStack does for everybody it creates: a place in its default team.
INSERT INTO team_memberships (team_id, user_id, role)
SELECT t.id, u.id, 'team_member' FROM users u JOIN gx_users g USING (gatex_id), teams t
WHERE t.kind = 'system_default' AND t.deleted_at IS NULL AND u.deleted_at IS NULL
  AND NOT EXISTS (SELECT 1 FROM team_memberships m WHERE m.team_id = t.id AND m.user_id = u.id);

-- 3. Teams, parents first.
DO $$
DECLARE g gx_teams%ROWTYPE; existing UUID; parent UUID; r RECORD;
BEGIN
  FOR g IN SELECT * FROM gx_teams ORDER BY depth, gatex_id LOOP
    existing := NULL;
    IF g.gatex_kind = 'root' THEN
      SELECT id INTO STRICT existing FROM teams WHERE kind = 'system_root' AND deleted_at IS NULL;
    ELSIF g.deleted_at IS NULL THEN
      SELECT id INTO existing FROM teams WHERE code = g.code AND kind = 'business' AND deleted_at IS NULL;
    END IF;
    -- An AIStack team (not one GateX has taken) with this name under the same parent gives the name up.
    IF g.deleted_at IS NULL THEN
      IF g.gatex_kind = 'root' THEN
        SELECT parent_id INTO parent FROM teams WHERE id = existing;
      ELSE
        SELECT id INTO STRICT parent FROM teams WHERE gatex_id = g.gatex_parent_id;
      END IF;
      FOR r IN UPDATE teams t SET name = t.name || '（' || t.code || '）', updated_at = now()
               WHERE t.parent_id IS NOT DISTINCT FROM parent AND lower(t.name) = lower(g.name) AND t.deleted_at IS NULL
                 AND t.gatex_id > 1000000000 AND t.id IS DISTINCT FROM existing
               RETURNING t.code, t.name LOOP
        RAISE WARNING 'AIStack team % is renamed "%": GateX team % has its name', r.code, r.name, g.code;
      END LOOP;
    END IF;
    IF existing IS NOT NULL THEN
      UPDATE teams SET gatex_id = g.gatex_id, name = g.name, status = g.status, updated_at = now() WHERE id = existing;
      IF g.gatex_kind <> 'root' THEN
        UPDATE teams SET gatex_parent_id = g.gatex_parent_id WHERE id = existing AND gatex_parent_id <> g.gatex_parent_id;
      END IF;
    ELSE
      INSERT INTO teams (gatex_id, code, name, gatex_parent_id, gatex_kind, status, created_at, updated_at, deleted_at)
      VALUES (g.gatex_id, g.code, g.name, g.gatex_parent_id, g.gatex_kind, g.status, g.created_at, g.updated_at, g.deleted_at);
    END IF;
  END LOOP;
END $$;

-- 4. Memberships, each with its gateway account.
INSERT INTO team_memberships (gatex_id, gatex_user_id, gatex_team_id, gatex_role, gatex_status, gateway_user_id,
  created_by_gatex_id, created_at, updated_at, deleted_at, purged_at)
SELECT gatex_id, gatex_user_id, gatex_team_id, gatex_role, gatex_status, gateway_user_id,
  created_by_gatex_id, created_at, updated_at, deleted_at, purged_at
FROM gx_members ORDER BY gatex_id;

-- 5. AIStack's own rows: numbers after GateX's, and the numbering goes on from there.
SELECT setval(pg_get_serial_sequence('users', 'gatex_id'), :users_next, false);
SELECT setval(pg_get_serial_sequence('teams', 'gatex_id'), :teams_next, false);
SELECT setval(pg_get_serial_sequence('team_memberships', 'gatex_id'), :members_next, false);
UPDATE users SET gatex_id = nextval(pg_get_serial_sequence('users', 'gatex_id')) WHERE gatex_id > 1000000000;
DO $$
DECLARE t RECORD;
BEGIN
  FOR t IN SELECT id FROM teams WHERE gatex_id > 1000000000 ORDER BY depth, gatex_id LOOP
    UPDATE teams SET gatex_id = nextval(pg_get_serial_sequence('teams', 'gatex_id')) WHERE id = t.id;
  END LOOP;
END $$;
UPDATE team_memberships SET gatex_id = nextval(pg_get_serial_sequence('team_memberships', 'gatex_id')) WHERE gatex_id > 1000000000;

-- 6. Nothing lost, nothing changed but by the rules above.
DO $$
DECLARE n BIGINT;
BEGIN
  SELECT count(*) INTO n FROM gx_users g LEFT JOIN users u USING (gatex_id)
    LEFT JOIN ai_users a ON a.email = g.email AND g.deleted_at IS NULL
  WHERE u.id IS NULL OR (u.email, u.status, u.password_hash, u.system_role) IS DISTINCT FROM (g.email, g.status,
    CASE WHEN pg_temp.keeps_aistack_password(g.must_change_password, a.password_hash) THEN a.password_hash ELSE g.password_hash END,
    pg_temp.higher_role(a.system_role, g.system_role));
  IF n > 0 THEN RAISE EXCEPTION '% people differ after the merge', n; END IF;
  SELECT count(*) INTO n FROM gx_teams g LEFT JOIN teams t USING (gatex_id)
  WHERE t.id IS NULL OR (t.code, t.status, t.path, t.depth) IS DISTINCT FROM (g.code, g.status, g.path, g.depth);
  IF n > 0 THEN RAISE EXCEPTION '% teams differ after the merge', n; END IF;
  SELECT count(*) INTO n FROM gx_members g LEFT JOIN team_memberships m USING (gatex_id)
  WHERE m.id IS NULL OR (m.gatex_user_id, m.gatex_team_id, m.gatex_role, m.gatex_status, m.gateway_user_id)
    IS DISTINCT FROM (g.gatex_user_id, g.gatex_team_id, g.gatex_role, g.gatex_status, g.gateway_user_id);
  IF n > 0 THEN RAISE EXCEPTION '% memberships differ after the merge', n; END IF;
END $$;
