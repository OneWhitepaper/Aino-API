ALTER TABLE momo_workspaces
    ADD COLUMN fleet_host_id VARCHAR(63) NOT NULL DEFAULT '',
    ADD COLUMN fleet_origin VARCHAR(272) NOT NULL DEFAULT '',
    ADD COLUMN fleet_workspace_domain VARCHAR(226) NOT NULL DEFAULT '',
    ADD COLUMN fleet_failure VARCHAR(16) NOT NULL DEFAULT '' CHECK (fleet_failure IN ('', 'capacity', 'model', 'unavailable')),
    ADD CONSTRAINT momo_workspaces_fleet_route CHECK (
        (fleet_host_id IN ('', 'legacy') AND fleet_origin='' AND fleet_workspace_domain='')
        OR (fleet_host_id ~ '^[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?$' AND fleet_origin<>'' AND fleet_workspace_domain<>'')
    );

UPDATE momo_workspaces SET fleet_host_id='legacy';

CREATE INDEX momo_workspaces_fleet_placement ON momo_workspaces (fleet_host_id, fleet_origin, fleet_workspace_domain)
WHERE fleet_host_id<>'';
