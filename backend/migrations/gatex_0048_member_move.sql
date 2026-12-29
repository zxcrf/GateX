-- GateX 0048: Controlled member move across teams (zero FOR UPDATE, shared-DB safe).
--
-- Keeps gatex_user_id, user_id and gateway_user_id unconditionally immutable,
-- and allows changing gatex_team_id / team_id ONLY inside a transaction that
-- sets SET LOCAL gatex.allow_member_move = 'on' (store.MoveMember).
--
-- Implemented purely by replacing GateX-owned gatex_members_immutable() (no DDL
-- on AIStack-owned public.team_memberships) so it runs cleanly under the least-
-- privilege gatex_app role in merged shared-DB deployments as well as standalone.
-- On a controlled move it also:
--   1. keeps public.team_memberships.team_id <-> gatex_team_id in sync;
--   2. verifies the target team exists and is not soft-deleted (serializing
--      against concurrent team soft-delete via UPDATE updated_at, matching
--      gatex_member_team_live);
--   3. retires any AIStack-only shell row (gateway_user_id IS NULL) in the
--      target team so unique (team_id, user_id) WHERE deleted_at IS NULL holds.

CREATE OR REPLACE FUNCTION gatex_members_immutable() RETURNS trigger
LANGUAGE plpgsql SECURITY DEFINER SET search_path = pg_catalog, public AS $$
DECLARE
  tdel TIMESTAMPTZ;
BEGIN
  IF NEW.gatex_user_id IS DISTINCT FROM OLD.gatex_user_id
     OR NEW.user_id IS DISTINCT FROM OLD.user_id
     OR NEW.gateway_user_id IS DISTINCT FROM OLD.gateway_user_id THEN
    RAISE EXCEPTION 'a member''s person and gateway account are immutable' USING ERRCODE = '23001';
  END IF;

  IF NEW.gatex_team_id IS DISTINCT FROM OLD.gatex_team_id
     OR NEW.team_id IS DISTINCT FROM OLD.team_id THEN
    IF COALESCE(current_setting('gatex.allow_member_move', true), '') <> 'on' THEN
      RAISE EXCEPTION 'a member''s person, team and gateway account are immutable' USING ERRCODE = '23001';
    END IF;

    IF NEW.gatex_team_id IS DISTINCT FROM OLD.gatex_team_id THEN
      SELECT id, deleted_at INTO NEW.team_id, tdel FROM public.teams WHERE gatex_id = NEW.gatex_team_id;
    ELSE
      SELECT gatex_id, deleted_at INTO NEW.gatex_team_id, tdel FROM public.teams WHERE id = NEW.team_id;
    END IF;

    IF NEW.team_id IS NULL OR NEW.gatex_team_id IS NULL THEN
      RAISE EXCEPTION 'team does not exist' USING ERRCODE = '23503', CONSTRAINT = 'team_memberships_team_id_fkey';
    END IF;

    IF NEW.purged_at IS NULL AND NEW.gatex_status <> 'removed' THEN
      UPDATE public.teams SET updated_at = updated_at WHERE gatex_id = NEW.gatex_team_id RETURNING deleted_at INTO tdel;
      IF FOUND AND tdel IS NOT NULL THEN
        RAISE EXCEPTION 'team % is soft-deleted', NEW.gatex_team_id
          USING ERRCODE = '23514', CONSTRAINT = 'gatex_member_team_live';
      END IF;
    END IF;

    IF NEW.deleted_at IS NULL AND NEW.purged_at IS NULL THEN
      -- Retire any AIStack-only shell row (no gateway account) in the target team.
      UPDATE public.team_memberships
      SET deleted_at = now(), updated_at = now()
      WHERE team_id = NEW.team_id
        AND user_id = NEW.user_id
        AND deleted_at IS NULL
        AND gateway_user_id IS NULL
        AND id <> NEW.id;
    END IF;
  END IF;

  RETURN NEW;
END $$;
