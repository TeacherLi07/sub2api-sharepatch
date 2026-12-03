CREATE TABLE sharepatch_account_visibility (
    account_id BIGINT PRIMARY KEY REFERENCES accounts(id) ON DELETE CASCADE,
    visible BOOLEAN NOT NULL DEFAULT TRUE
);
