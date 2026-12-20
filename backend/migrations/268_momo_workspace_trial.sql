ALTER TABLE momo_workspaces
    ADD COLUMN trial_days SMALLINT NOT NULL DEFAULT 0 CHECK (trial_days BETWEEN 0 AND 30),
    ADD COLUMN trial_started_at TIMESTAMPTZ,
    ADD CONSTRAINT momo_trial_start_requires_grant CHECK (trial_started_at IS NULL OR trial_days > 0);
