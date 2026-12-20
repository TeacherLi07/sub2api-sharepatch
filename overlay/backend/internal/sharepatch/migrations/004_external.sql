ALTER TABLE sharepatch_lines ADD COLUMN external_usd NUMERIC(20,8) NOT NULL DEFAULT 0;
CREATE TABLE sharepatch_external (
 account_id BIGINT PRIMARY KEY,
 workspace TEXT UNIQUE NOT NULL,
 enabled BOOLEAN NOT NULL,
 since_day DATE NOT NULL,
 through_day DATE,
 synced_at TIMESTAMPTZ,
 failed BOOLEAN NOT NULL DEFAULT false,
 carry NUMERIC(20,8) NOT NULL DEFAULT 0
);
CREATE TABLE sharepatch_external_days (
 account_id BIGINT REFERENCES sharepatch_external(account_id),
 day DATE NOT NULL,
 cli NUMERIC NOT NULL,
 settled_cli NUMERIC NOT NULL DEFAULT 0,
 extra NUMERIC NOT NULL,
 settled_extra NUMERIC NOT NULL DEFAULT 0,
 PRIMARY KEY(account_id,day)
);
