DO $$
BEGIN
    IF (SELECT count(DISTINCT checksum) FROM schema_migrations WHERE filename IN (
           '264_desktop_app_classification.sql', '264_momo_workspaces.sql'
       )) <> 2 THEN
        RAISE EXCEPTION 'expected both 264 migrations with separate checksums';
    END IF;

    IF (SELECT count(*) FROM api_keys WHERE desktop_app = 'aino' AND desktop_managed) <> 3
       OR (SELECT count(*) FROM api_keys WHERE desktop_app = '' AND NOT desktop_managed) <> 1
       OR NOT EXISTS (SELECT FROM api_keys WHERE key_hash_type = 'sha256' AND desktop_app = 'aino'
                      AND billing_policy = 'balance_only' AND desktop_key_version = 3)
       OR NOT EXISTS (SELECT FROM api_keys WHERE status = 'disabled' AND deleted_at IS NOT NULL
                      AND desktop_app = 'aino') THEN
        RAISE EXCEPTION 'legacy key provenance or billing policy changed';
    END IF;

    IF EXISTS (SELECT FROM momo_workspaces) OR EXISTS (SELECT FROM momo_hosting_accounts)
       OR EXISTS (SELECT FROM momo_hosting_order_snapshots) OR EXISTS (SELECT FROM momo_hosting_ledger)
       OR EXISTS (SELECT FROM momo_organizations) THEN
        RAISE EXCEPTION 'existing accounts or orders must not create a MoMo entitlement';
    END IF;

    IF NOT EXISTS (SELECT FROM pg_index
                   WHERE indexrelid = to_regclass('personal_funding_reservations_budget_month_idx') AND indisvalid) THEN
        RAISE EXCEPTION 'budget month index missing or invalid';
    END IF;
END;
$$;

BEGIN;
INSERT INTO momo_workspaces(user_id, slug, pilot_admitted)
SELECT id, 'm-000000000000000000000001', TRUE FROM users WHERE email = 'upgrade-owner@example.test';

INSERT INTO api_keys(user_id, key, name, desktop_managed, desktop_credential_type,
                     desktop_device_id, desktop_key_version, key_hash_type, billing_policy, desktop_app)
SELECT id, 'sha256:' || repeat('b', 64), 'New fixture MoMo key', TRUE, 'device',
       'm-000000000000000000000001', 1, 'sha256', 'balance_only', 'momo'
FROM users WHERE email = 'upgrade-owner@example.test';

UPDATE users SET status = 'disabled' WHERE email = 'upgrade-owner@example.test';

DO $$
BEGIN
    IF NOT EXISTS (SELECT FROM momo_workspaces WHERE slug = 'm-000000000000000000000001'
                   AND desired_suspended AND access_version = 2 AND control_version = 2
                   AND reconcile_at IS NOT NULL AND fleet_host_id = '') THEN
        RAISE EXCEPTION 'new MoMo workspace did not get its account stop intent';
    END IF;

    IF NOT EXISTS (SELECT FROM api_keys WHERE key = 'sha256:' || repeat('b', 64)
                   AND desktop_app = 'momo' AND status = 'disabled' AND billing_policy = 'balance_only') THEN
        RAISE EXCEPTION 'new MoMo model key was not classified or deactivated';
    END IF;
END;
$$;
ROLLBACK;
