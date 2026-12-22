-- An estimated close leaves daily cursors untouched. Reprice the open window
-- on recovery and subtract the signed amount already recognized.
ALTER TABLE sharepatch_external
    ADD COLUMN window_cycle BIGINT,
    ADD COLUMN recognized NUMERIC(20,8) NOT NULL DEFAULT 0,
    ADD COLUMN quote NUMERIC(20,8),
    ADD COLUMN quoted_at TIMESTAMPTZ,
    ADD COLUMN quote_reason TEXT NOT NULL DEFAULT '等待首次换算',
    ADD COLUMN quote_cli NUMERIC,
    ADD COLUMN quote_usd NUMERIC;
UPDATE sharepatch_external e SET window_cycle = b.id
FROM sharepatch_account_pools p JOIN sharepatch_cycles b ON b.pool_id=p.pool_id
WHERE p.account_id=e.account_id AND b.status='current';
