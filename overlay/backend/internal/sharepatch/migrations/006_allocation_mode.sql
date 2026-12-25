ALTER TABLE sharepatch_cycles
    ADD COLUMN allocation_mode TEXT NOT NULL DEFAULT 'linear'
        CHECK (allocation_mode IN ('linear', 'nonlinear_v1')),
    ADD COLUMN allocation_params JSONB NOT NULL DEFAULT '{}';

-- share_ratio remains the USD usage fraction, including for historical bills.
ALTER TABLE sharepatch_lines
    ADD COLUMN fee_ratio NUMERIC(38,20) CHECK (fee_ratio BETWEEN 0 AND 1);
