-- GateX model catalog: a delisted model can be deleted (模型目录 → 删除).
--
-- Until now only a never-published draft could be deleted: deleting a model
-- cascades to its versions, and a frozen (published once) version refuses to be
-- deleted (gatex_model_version_frozen, gatex_0009). A delisted model is no
-- longer served (its delist was applied: nothing upstream names it, and the
-- reconciliation's target leaves it out like a draft), so it may go too, with
-- its versions, sources, aliases and member grants.
--
-- The frozen rule keeps guarding a version whose model is still there: a
-- version, frozen or not, is deleted only by the cascade of deleting its model,
-- when the model row is already gone. A served model, or one with an intent the
-- reconciliation has yet to apply (下架未完成, a queued publication), cannot be
-- deleted at all (gatex_models_delete_guard below); catalog.Service.Delete says
-- the same before it tries.
--
-- Its code is free again afterwards: a new model under the same code starts
-- with no versions, aliases or grants of the old one.
--
-- Immutable once released: never edit, add gatex_NNNN_*.sql instead.

SET LOCAL lock_timeout = '5s';

-- A frozen version never changes. It is deleted only with its model: the
-- cascade from gatex_models runs after the model row is gone, which this
-- function sees (a trigger's queries see the effects of the statement that
-- fired the cascade).
CREATE OR REPLACE FUNCTION gatex_model_version_frozen() RETURNS trigger AS $$
BEGIN
  IF OLD.frozen_at IS NOT NULL THEN
    IF TG_OP = 'DELETE' AND NOT EXISTS (SELECT 1 FROM gatex_models WHERE id = OLD.model_id) THEN
      RETURN OLD;
    END IF;
    RAISE EXCEPTION 'model version % is frozen', OLD.id
      USING ERRCODE = '23001', CONSTRAINT = 'gatex_model_version_frozen';
  END IF;
  IF TG_OP = 'DELETE' THEN RETURN OLD; END IF;
  RETURN NEW;
END $$ LANGUAGE plpgsql SET search_path = pg_catalog, public;

-- A model that is served, or whose publication or delist is still to be
-- applied, is never deleted: delist it first and let the reconciliation finish.
CREATE OR REPLACE FUNCTION gatex_models_delete_guard() RETURNS trigger AS $$
BEGIN
  IF OLD.status = 'published' OR OLD.pending_action IS NOT NULL THEN
    RAISE EXCEPTION 'model % is published or has a publication in progress; delist it first', OLD.id
      USING ERRCODE = '23001', CONSTRAINT = 'gatex_models_delete_guard';
  END IF;
  RETURN OLD;
END $$ LANGUAGE plpgsql SET search_path = pg_catalog, public;

DROP TRIGGER IF EXISTS gatex_models_delete_guard ON gatex_models;
CREATE TRIGGER gatex_models_delete_guard BEFORE DELETE ON gatex_models
  FOR EACH ROW EXECUTE FUNCTION gatex_models_delete_guard();
