CREATE FUNCTION suspend_momo_on_account_deactivation() RETURNS TRIGGER LANGUAGE plpgsql AS $$
BEGIN
    UPDATE momo_workspaces
    SET desired_suspended = TRUE, access_version = access_version + 1, control_version = control_version + 1,
        reconcile_version = reconcile_version + 1, reconcile_at = NOW(), updated_at = NOW()
    WHERE user_id = NEW.id;

    UPDATE momo_organization_members SET access_version = access_version + 1
    WHERE user_id = NEW.id AND removed_at IS NULL;

    RETURN NEW;
END;
$$;

CREATE TRIGGER momo_account_deactivation
AFTER UPDATE OF status, deleted_at ON users FOR EACH ROW
WHEN ((OLD.status = 'active' AND NEW.status <> 'active') OR (OLD.deleted_at IS NULL AND NEW.deleted_at IS NOT NULL))
EXECUTE FUNCTION suspend_momo_on_account_deactivation();

UPDATE momo_workspaces w
SET desired_suspended = TRUE, access_version = access_version + 1, control_version = control_version + 1,
    reconcile_version = reconcile_version + 1, reconcile_at = NOW(), updated_at = NOW()
FROM users u WHERE w.user_id = u.id AND (u.status <> 'active' OR u.deleted_at IS NOT NULL);

UPDATE momo_organization_members m SET access_version = access_version + 1
FROM users u WHERE m.user_id = u.id AND m.removed_at IS NULL AND (u.status <> 'active' OR u.deleted_at IS NOT NULL);
