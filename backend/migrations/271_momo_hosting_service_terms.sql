ALTER TABLE momo_hosting_plan_versions
    ADD COLUMN workspace_count INTEGER NOT NULL DEFAULT 1 CHECK (workspace_count > 0),
    ADD COLUMN cpu_quota_percent INTEGER NOT NULL DEFAULT 100 CHECK (cpu_quota_percent BETWEEN 10 AND 1000),
    ADD COLUMN memory_mib INTEGER NOT NULL DEFAULT 1024 CHECK (memory_mib > 0),
    ADD COLUMN data_mib INTEGER NOT NULL DEFAULT 4096 CHECK (data_mib > 0),
    ADD COLUMN export_request_days_after_stop INTEGER NOT NULL DEFAULT 30 CHECK (export_request_days_after_stop > 0);

ALTER TABLE momo_hosting_order_snapshots
    ADD COLUMN workspace_count INTEGER NOT NULL DEFAULT 1 CHECK (workspace_count > 0),
    ADD COLUMN cpu_quota_percent INTEGER NOT NULL DEFAULT 100 CHECK (cpu_quota_percent BETWEEN 10 AND 1000),
    ADD COLUMN memory_mib INTEGER NOT NULL DEFAULT 1024 CHECK (memory_mib > 0),
    ADD COLUMN data_mib INTEGER NOT NULL DEFAULT 4096 CHECK (data_mib > 0),
    ADD COLUMN export_request_days_after_stop INTEGER NOT NULL DEFAULT 30 CHECK (export_request_days_after_stop > 0);

ALTER TABLE momo_hosting_order_snapshots
    ALTER COLUMN workspace_count DROP DEFAULT,
    ALTER COLUMN cpu_quota_percent DROP DEFAULT,
    ALTER COLUMN memory_mib DROP DEFAULT,
    ALTER COLUMN data_mib DROP DEFAULT,
    ALTER COLUMN export_request_days_after_stop DROP DEFAULT;
