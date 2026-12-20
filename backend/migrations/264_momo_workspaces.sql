CREATE TABLE momo_workspaces (
    user_id BIGINT PRIMARY KEY REFERENCES users(id) ON DELETE RESTRICT,
    slug VARCHAR(26) NOT NULL UNIQUE CHECK (slug ~ '^m-[0-9a-f]{24}$'),
    pilot_admitted BOOLEAN NOT NULL DEFAULT FALSE,
    desired_suspended BOOLEAN NOT NULL DEFAULT FALSE,
    control_version BIGINT NOT NULL DEFAULT 1 CHECK (control_version > 0),
    access_version BIGINT NOT NULL DEFAULT 1 CHECK (access_version > 0),
    status VARCHAR(16) NOT NULL DEFAULT 'unopened' CHECK (status IN ('unopened', 'provisioning', 'running', 'suspended', 'error')),
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

CREATE TABLE momo_workspace_session_codes (
    code_hash CHAR(64) PRIMARY KEY,
    user_id BIGINT NOT NULL REFERENCES momo_workspaces(user_id) ON DELETE CASCADE,
    challenge VARCHAR(43) NOT NULL,
    access_version BIGINT NOT NULL,
    token_version BIGINT NOT NULL,
    session_family VARCHAR(128) NOT NULL,
    expires_at TIMESTAMPTZ NOT NULL
);
CREATE INDEX momo_workspace_session_codes_expiry ON momo_workspace_session_codes (user_id, expires_at);

CREATE TABLE momo_workspace_sessions (
    session_hash CHAR(64) PRIMARY KEY,
    user_id BIGINT NOT NULL REFERENCES momo_workspaces(user_id) ON DELETE CASCADE,
    access_version BIGINT NOT NULL,
    token_version BIGINT NOT NULL,
    session_family VARCHAR(128) NOT NULL,
    expires_at TIMESTAMPTZ NOT NULL
);
CREATE INDEX momo_workspace_sessions_expiry ON momo_workspace_sessions (user_id, expires_at);
