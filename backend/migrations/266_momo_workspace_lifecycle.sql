ALTER TABLE momo_workspaces
    ADD COLUMN billing_suspended BOOLEAN NOT NULL DEFAULT FALSE,
    ADD COLUMN reconcile_at TIMESTAMPTZ,
    ADD COLUMN reconcile_version BIGINT NOT NULL DEFAULT 0;

CREATE INDEX momo_workspaces_reconcile_due ON momo_workspaces (reconcile_at, user_id) WHERE reconcile_at IS NOT NULL;

CREATE FUNCTION schedule_momo_workspace_reconcile() RETURNS TRIGGER LANGUAGE plpgsql AS $$
BEGIN
    UPDATE momo_workspaces
    SET reconcile_at = NOW(), reconcile_version = reconcile_version + 1,
        access_version = access_version + CASE WHEN NEW.kind = 'refund' THEN 1 ELSE 0 END
    WHERE user_id = NEW.user_id;
    RETURN NEW;
END;
$$;

CREATE TRIGGER momo_hosting_ledger_schedule_workspace
AFTER INSERT ON momo_hosting_ledger FOR EACH ROW
EXECUTE FUNCTION schedule_momo_workspace_reconcile();

UPDATE momo_workspaces w SET reconcile_at = NOW()
WHERE w.status <> 'unopened' OR EXISTS (SELECT 1 FROM momo_hosting_ledger l WHERE l.user_id = w.user_id);
