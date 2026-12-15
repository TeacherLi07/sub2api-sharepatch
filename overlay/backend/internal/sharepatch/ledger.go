package sharepatch

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"math/big"
	"strings"
)

type BalanceUsage struct {
	UserID             int64
	AccountID          int64
	APIKeyID           int64
	RequestID          string
	RequestFingerprint string
	USDAmount          string
}

// AccountPoolExtraKey is a transaction-only bridge used while an upstream
// account INSERT is in flight. A database trigger consumes it atomically and
// removes it before the account row becomes visible.
const AccountPoolExtraKey = "__sharepatch_pool_id"

// RecordBalanceUsageBatch appends the immutable pool attribution for a set of
// requests charged in one upstream billing transaction. Unassigned accounts are
// still recorded and receive NULL pool/cycle references.
func RecordBalanceUsageBatch(ctx context.Context, tx *sql.Tx, totalUSD string, usage []BalanceUsage) error {
	if tx == nil {
		return errors.New("sharepatch usage transaction is nil")
	}
	if len(usage) == 0 {
		return nil
	}
	var active bool
	if err := tx.QueryRowContext(ctx, `SELECT active FROM sharepatch_state WHERE id = $1`, stateRowID).Scan(&active); err != nil {
		return err
	}
	if !active {
		return errors.New("sharepatch is not active")
	}

	totalUnits, err := decimalUnits(totalUSD)
	if err != nil {
		return fmt.Errorf("normalize balance charge total: %w", err)
	}
	var sum big.Int
	cycleByPool := make(map[int64]int64)
	for _, charge := range usage {
		units, err := decimalUnits(charge.USDAmount)
		if err != nil {
			return fmt.Errorf("invalid balance charge %q: %w", charge.USDAmount, err)
		}
		if units.Sign() <= 0 {
			return fmt.Errorf("balance charge %q must be positive", charge.USDAmount)
		}
		sum.Add(&sum, units)
		if charge.UserID <= 0 {
			return errors.New("balance usage requires a user ID")
		}
		charge.RequestID = strings.TrimSpace(charge.RequestID)
		if charge.RequestID == "" {
			return errors.New("balance usage request_id is required")
		}

		var poolID sql.NullInt64
		err = tx.QueryRowContext(ctx, `
			SELECT pool_id
			FROM sharepatch_account_pools
			WHERE account_id = $1
		`, charge.AccountID).Scan(&poolID)
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return err
		}
		var cycleID sql.NullInt64
		if poolID.Valid {
			cycle, ok := cycleByPool[poolID.Int64]
			if !ok {
				if err := tx.QueryRowContext(ctx, `
					SELECT id FROM sharepatch_cycles
					WHERE pool_id = $1 AND status = 'current'
				`, poolID.Int64).Scan(&cycle); err != nil {
					return fmt.Errorf("load current cycle for billing pool %d: %w", poolID.Int64, err)
				}
				cycleByPool[poolID.Int64] = cycle
			}
			cycleID = sql.NullInt64{Int64: cycle, Valid: true}
		}

		if _, err := tx.ExecContext(ctx, `
			INSERT INTO sharepatch_usage_charges
				(cycle_id, pool_id, user_id, account_id, api_key_id, request_id, request_fingerprint, usd_amount)
			VALUES ($1, $2, $3, $4, $5, $6, $7, $8::numeric)
		`, cycleID, poolID, charge.UserID, charge.AccountID, charge.APIKeyID,
			charge.RequestID, strings.TrimSpace(charge.RequestFingerprint), charge.USDAmount); err != nil {
			return err
		}
	}
	if sum.Cmp(totalUnits) != 0 {
		return fmt.Errorf("balance charge %s does not match attributed usage %s", totalUSD, unitsDecimal(&sum))
	}
	return nil
}

// UsageChargesForCycle is used by integration tests and diagnostics. Normal
// reads aggregate inside Postgres; callers must not use this to compute bills.
func (s *Store) UsageChargesForCycle(ctx context.Context, cycleID int64) (int64, error) {
	var count int64
	err := s.db.QueryRowContext(ctx, `
		SELECT COUNT(*) FROM sharepatch_usage_charges WHERE cycle_id = $1
	`, cycleID).Scan(&count)
	return count, err
}
