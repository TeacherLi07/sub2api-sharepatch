LOCK TABLE users IN SHARE MODE;

CREATE TABLE IF NOT EXISTS sharepatch_pools (
    id BIGSERIAL PRIMARY KEY,
    name TEXT NOT NULL CHECK (length(btrim(name)) > 0 AND length(name) <= 64),
    is_default BOOLEAN NOT NULL DEFAULT FALSE,
    created_at TIMESTAMPTZ NOT NULL DEFAULT clock_timestamp()
);

CREATE UNIQUE INDEX IF NOT EXISTS sharepatch_pools_name_unique
    ON sharepatch_pools (lower(name));
CREATE UNIQUE INDEX IF NOT EXISTS sharepatch_one_default_pool
    ON sharepatch_pools ((is_default)) WHERE is_default;

ALTER TABLE sharepatch_cycles ADD COLUMN IF NOT EXISTS pool_id BIGINT;

DO $$
DECLARE
    v_pool_id BIGINT;
BEGIN
    IF EXISTS (SELECT 1 FROM sharepatch_state WHERE active)
       OR EXISTS (SELECT 1 FROM sharepatch_cycles) THEN
        SELECT id INTO v_pool_id FROM sharepatch_pools WHERE is_default;
        IF v_pool_id IS NULL THEN
            INSERT INTO sharepatch_pools (name, is_default)
            VALUES ('GPT', TRUE)
            RETURNING id INTO v_pool_id;
        END IF;
        UPDATE sharepatch_cycles SET pool_id = v_pool_id WHERE pool_id IS NULL;
    END IF;
END $$;

ALTER TABLE sharepatch_cycles
    ADD CONSTRAINT sharepatch_cycles_pool_fk FOREIGN KEY (pool_id) REFERENCES sharepatch_pools(id);
ALTER TABLE sharepatch_cycles ALTER COLUMN pool_id SET NOT NULL;

DROP INDEX IF EXISTS sharepatch_one_current_cycle;
CREATE UNIQUE INDEX IF NOT EXISTS sharepatch_one_current_cycle_per_pool
    ON sharepatch_cycles (pool_id) WHERE status = 'current';

CREATE TABLE IF NOT EXISTS sharepatch_cycle_openings (
    cycle_id BIGINT NOT NULL REFERENCES sharepatch_cycles(id),
    user_id BIGINT NOT NULL,
    usd_usage NUMERIC(20,8) NOT NULL CHECK (usd_usage >= 0),
    PRIMARY KEY (cycle_id, user_id)
);

-- The old balance difference becomes the opening reading of the current
-- legacy cycle. Future periods are calculated from immutable charge rows.
INSERT INTO sharepatch_cycle_openings (cycle_id, user_id, usd_usage)
SELECT c.id,
       u.id,
       GREATEST(COALESCE(b.balance, 10000000.00000000) - u.balance, 0)
FROM sharepatch_cycles c
CROSS JOIN users u
LEFT JOIN sharepatch_boundaries b
  ON b.cycle_id = c.id AND b.boundary = 'start' AND b.user_id = u.id
WHERE c.status = 'current' AND u.deleted_at IS NULL
ON CONFLICT (cycle_id, user_id) DO NOTHING;

CREATE TABLE IF NOT EXISTS sharepatch_account_pools (
    account_id BIGINT PRIMARY KEY,
    pool_id BIGINT NOT NULL REFERENCES sharepatch_pools(id),
    assigned_at TIMESTAMPTZ NOT NULL DEFAULT clock_timestamp()
);

-- Every pre-existing account keeps contributing to the historical GPT pool.
INSERT INTO sharepatch_account_pools (account_id, pool_id)
SELECT a.id, p.id
FROM accounts a
CROSS JOIN sharepatch_pools p
WHERE p.is_default
ON CONFLICT (account_id) DO NOTHING;

CREATE OR REPLACE FUNCTION sharepatch_guard_account_pool_assignment() RETURNS trigger
LANGUAGE plpgsql AS $$
BEGIN
    IF TG_OP = 'UPDATE' THEN
        RAISE EXCEPTION 'sharepatch account pool assignment is immutable' USING ERRCODE = '55000';
    END IF;
    IF TG_OP = 'DELETE' THEN
        RAISE EXCEPTION 'sharepatch account pool assignment is immutable' USING ERRCODE = '55000';
    END IF;
    RETURN NEW;
END;
$$;

DROP TRIGGER IF EXISTS sharepatch_account_pool_guard ON sharepatch_account_pools;
CREATE TRIGGER sharepatch_account_pool_guard
    BEFORE UPDATE OR DELETE ON sharepatch_account_pools
    FOR EACH ROW EXECUTE FUNCTION sharepatch_guard_account_pool_assignment();

-- Account creation can carry a transaction-only pool choice in extra. The
-- trigger writes the immutable assignment and removes the internal key in the
-- same statement, so no account exists without either a pool or a deliberate
-- unassigned result.
CREATE OR REPLACE FUNCTION sharepatch_assign_account_pool() RETURNS trigger
LANGUAGE plpgsql AS $$
DECLARE
    v_raw TEXT;
    v_pool_id BIGINT;
    v_key CONSTANT TEXT := '__sharepatch_pool_id';
BEGIN
    IF TG_OP = 'INSERT' AND NEW.extra IS NOT NULL AND (NEW.extra ? v_key) AND NEW.extra->>v_key IS NOT NULL THEN
        v_raw := btrim(NEW.extra->>v_key);
        IF v_raw !~ '^[1-9][0-9]*$' THEN
            RAISE EXCEPTION 'invalid sharepatch billing pool' USING ERRCODE = '22023';
        END IF;
        v_pool_id := v_raw::BIGINT;
        INSERT INTO sharepatch_account_pools (account_id, pool_id)
        VALUES (NEW.id, v_pool_id);
        NEW.extra := NEW.extra - v_key;
    ELSIF NEW.extra IS NOT NULL AND (NEW.extra ? v_key) THEN
        NEW.extra := NEW.extra - v_key;
    END IF;
    RETURN NEW;
END;
$$;

DROP TRIGGER IF EXISTS sharepatch_accounts_pool_assignment ON accounts;
CREATE TRIGGER sharepatch_accounts_pool_assignment
    BEFORE INSERT OR UPDATE OF extra ON accounts
    FOR EACH ROW EXECUTE FUNCTION sharepatch_assign_account_pool();

CREATE TABLE IF NOT EXISTS sharepatch_usage_charges (
    id BIGSERIAL PRIMARY KEY,
    cycle_id BIGINT REFERENCES sharepatch_cycles(id),
    pool_id BIGINT REFERENCES sharepatch_pools(id),
    user_id BIGINT NOT NULL,
    account_id BIGINT NOT NULL,
    api_key_id BIGINT NOT NULL,
    request_id TEXT NOT NULL,
    request_fingerprint TEXT,
    usd_amount NUMERIC(20,8) NOT NULL CHECK (usd_amount > 0),
    created_at TIMESTAMPTZ NOT NULL DEFAULT clock_timestamp(),
    CHECK ((cycle_id IS NULL) = (pool_id IS NULL)),
    UNIQUE (api_key_id, request_id)
);

CREATE INDEX IF NOT EXISTS sharepatch_usage_charges_cycle_user
    ON sharepatch_usage_charges (cycle_id, user_id);
CREATE INDEX IF NOT EXISTS sharepatch_usage_charges_pool_created
    ON sharepatch_usage_charges (pool_id, created_at) WHERE pool_id IS NOT NULL;

ALTER TABLE sharepatch_settlement_keys ADD COLUMN IF NOT EXISTS pool_id BIGINT;
UPDATE sharepatch_settlement_keys k
SET pool_id = c.pool_id
FROM sharepatch_cycles c
WHERE k.cycle_id = c.id AND k.pool_id IS NULL;
UPDATE sharepatch_settlement_keys
SET pool_id = (SELECT id FROM sharepatch_pools WHERE is_default)
WHERE pool_id IS NULL;
ALTER TABLE sharepatch_settlement_keys ALTER COLUMN pool_id SET NOT NULL;
ALTER TABLE sharepatch_settlement_keys
    ADD CONSTRAINT sharepatch_settlement_keys_pool_fk FOREIGN KEY (pool_id) REFERENCES sharepatch_pools(id);
ALTER TABLE sharepatch_settlement_keys DROP CONSTRAINT IF EXISTS sharepatch_settlement_keys_pkey;
ALTER TABLE sharepatch_settlement_keys
    ADD PRIMARY KEY (pool_id, idempotency_key);

CREATE OR REPLACE FUNCTION sharepatch_guard_user_delete() RETURNS trigger
LANGUAGE plpgsql AS $$
DECLARE
    v_active BOOLEAN;
BEGIN
    IF OLD.deleted_at IS NULL AND NEW.deleted_at IS NOT NULL THEN
        SELECT active INTO v_active FROM sharepatch_state WHERE id = 1;
        IF COALESCE(v_active, FALSE) AND (
            EXISTS (
                SELECT 1
                FROM sharepatch_cycle_openings o
                JOIN sharepatch_cycles c ON c.id = o.cycle_id
                WHERE o.user_id = OLD.id AND o.usd_usage > 0 AND c.status = 'current'
            )
            OR EXISTS (
                SELECT 1
                FROM sharepatch_usage_charges u
                JOIN sharepatch_cycles c ON c.id = u.cycle_id
                WHERE u.user_id = OLD.id AND c.status = 'current'
            )
        ) THEN
            RAISE EXCEPTION 'user has current-cycle usage; disable the account instead of deleting it'
                USING ERRCODE = '55000';
        END IF;
    END IF;
    RETURN NEW;
END;
$$;
