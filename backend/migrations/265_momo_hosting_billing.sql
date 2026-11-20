CREATE TABLE momo_hosting_plan_versions (
    id BIGSERIAL PRIMARY KEY,
    code VARCHAR(40) NOT NULL,
    version INTEGER NOT NULL CHECK (version > 0),
    name VARCHAR(100) NOT NULL,
    currency VARCHAR(3) NOT NULL CHECK (currency = 'CNY'),
    price_minor BIGINT NOT NULL CHECK (price_minor BETWEEN 1 AND 100000000),
    term_days INTEGER NOT NULL CHECK (term_days BETWEEN 1 AND 366),
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    retired_at TIMESTAMPTZ,
    UNIQUE (code, version)
);

CREATE UNIQUE INDEX momo_hosting_one_sale_version ON momo_hosting_plan_versions (code) WHERE retired_at IS NULL;

CREATE TABLE momo_hosting_accounts (
    user_id BIGINT PRIMARY KEY REFERENCES users (id)
);

CREATE TABLE momo_hosting_order_snapshots (
    payment_order_id BIGINT PRIMARY KEY REFERENCES payment_orders (id),
    user_id BIGINT NOT NULL REFERENCES users (id),
    plan_version_id BIGINT NOT NULL REFERENCES momo_hosting_plan_versions (id),
    plan_code VARCHAR(40) NOT NULL,
    plan_version INTEGER NOT NULL,
    plan_name VARCHAR(100) NOT NULL,
    currency VARCHAR(3) NOT NULL,
    price_minor BIGINT NOT NULL CHECK (price_minor > 0),
    term_days INTEGER NOT NULL CHECK (term_days BETWEEN 1 AND 366),
    activated_at TIMESTAMPTZ,
    UNIQUE (payment_order_id, user_id)
);

CREATE INDEX momo_hosting_order_snapshots_by_user ON momo_hosting_order_snapshots (user_id, activated_at, payment_order_id);

CREATE TABLE momo_hosting_ledger (
    id BIGSERIAL PRIMARY KEY,
    payment_order_id BIGINT NOT NULL,
    user_id BIGINT NOT NULL,
    kind VARCHAR(8) NOT NULL,
    currency VARCHAR(3) NOT NULL,
    amount_minor BIGINT NOT NULL,
    occurred_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    FOREIGN KEY (payment_order_id, user_id) REFERENCES momo_hosting_order_snapshots (payment_order_id, user_id),
    CHECK ((kind = 'purchase' AND amount_minor > 0) OR (kind = 'refund' AND amount_minor < 0)),
    UNIQUE (payment_order_id, kind)
);

CREATE INDEX momo_hosting_ledger_by_user ON momo_hosting_ledger (user_id, id DESC);
