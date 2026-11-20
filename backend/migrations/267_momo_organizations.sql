CREATE TABLE momo_organizations (
    id BIGSERIAL PRIMARY KEY,
    workspace_user_id BIGINT NOT NULL UNIQUE REFERENCES momo_workspaces(user_id) ON DELETE RESTRICT,
    creation_key UUID UNIQUE,
    creation_digest CHAR(64),
    CHECK ((creation_key IS NULL) = (creation_digest IS NULL)),
    name VARCHAR(100) NOT NULL,
    seats INTEGER NOT NULL CHECK (seats BETWEEN 1 AND 500),
    monthly_budget_usd NUMERIC(20,8) NOT NULL CHECK (monthly_budget_usd >= 0),
    expires_at TIMESTAMPTZ NOT NULL,
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

CREATE TABLE momo_organization_members (
    organization_id BIGINT NOT NULL REFERENCES momo_organizations(id) ON DELETE CASCADE,
    user_id BIGINT NOT NULL REFERENCES users(id) ON DELETE RESTRICT,
    role VARCHAR(12) NOT NULL CHECK (role IN ('owner','admin','finance','member')),
    access_version BIGINT NOT NULL DEFAULT 1,
    removed_at TIMESTAMPTZ,
    PRIMARY KEY (organization_id, user_id)
);
CREATE UNIQUE INDEX momo_organization_single_owner ON momo_organization_members (organization_id) WHERE role='owner';
CREATE INDEX momo_organization_members_by_user ON momo_organization_members (user_id) WHERE removed_at IS NULL;

CREATE TABLE momo_organization_invites (
    id BIGSERIAL PRIMARY KEY,
    organization_id BIGINT NOT NULL REFERENCES momo_organizations(id) ON DELETE CASCADE,
    user_id BIGINT NOT NULL REFERENCES users(id) ON DELETE RESTRICT,
    role VARCHAR(12) NOT NULL CHECK (role IN ('admin','finance','member')),
    invited_by BIGINT NOT NULL REFERENCES users(id) ON DELETE RESTRICT,
    expires_at TIMESTAMPTZ NOT NULL,
    accepted_at TIMESTAMPTZ,
    revoked_at TIMESTAMPTZ
);
CREATE INDEX momo_organization_invites_by_user ON momo_organization_invites (user_id) WHERE accepted_at IS NULL AND revoked_at IS NULL;

ALTER TABLE momo_workspace_session_codes
    ADD COLUMN actor_user_id BIGINT REFERENCES users(id) ON DELETE CASCADE,
    ADD COLUMN actor_membership_version BIGINT;
ALTER TABLE momo_workspace_sessions
    ADD COLUMN actor_user_id BIGINT REFERENCES users(id) ON DELETE CASCADE,
    ADD COLUMN actor_membership_version BIGINT;
