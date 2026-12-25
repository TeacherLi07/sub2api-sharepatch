package sharepatch

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/shopspring/decimal"
)

func (s *Store) SetCurrentAmount(ctx context.Context, poolID, amountCents int64) (*Cycle, error) {
	if poolID <= 0 {
		return nil, errors.New("billing pool ID is required")
	}
	if amountCents < 0 {
		return nil, errors.New("CNY total must be nonnegative")
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	active, _, err := readState(ctx, tx)
	if err != nil {
		return nil, err
	}
	if !active {
		return nil, errors.New("sharepatch is not active")
	}
	var cycleID int64
	if err := tx.QueryRowContext(ctx, `
		SELECT id FROM sharepatch_cycles
		WHERE pool_id = $1 AND status = 'current'
		FOR UPDATE
	`, poolID).Scan(&cycleID); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, errors.New("billing pool not found")
		}
		return nil, err
	}
	if _, err := tx.ExecContext(ctx, `
		UPDATE sharepatch_cycles SET amount_cents = $1 WHERE id = $2
	`, amountCents, cycleID); err != nil {
		return nil, err
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	return loadCycle(ctx, s.db, cycleID)
}

func (s *Store) SetAllocationMode(ctx context.Context, poolID, cycleID int64, mode string) error {
	if mode != linear && mode != nonlinearV1 {
		return errors.New("不支持的分摊模式")
	}
	// UPDATE serializes with settlement's FOR UPDATE and rechecks status
	// after waiting, so a stale switch can never edit a finalized cycle.
	var id int64
	err := s.db.QueryRowContext(ctx, `
        UPDATE sharepatch_cycles SET allocation_mode = $3
        WHERE pool_id = $1 AND id = $2 AND status = 'current'
          AND EXISTS (SELECT 1 FROM sharepatch_state WHERE id = 1 AND active)
        RETURNING id
    `, poolID, cycleID, mode).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		return errors.New("账单周期已变化，请刷新后重试")
	}
	return err
}

func (s *Store) Settle(ctx context.Context, poolID int64, idempotencyKey string) (*PeriodLedger, error) {
	return s.settleExternal(ctx, poolID, idempotencyKey, externalClose{})
}

func (s *Store) settleExternal(ctx context.Context, poolID int64, idempotencyKey string, opts externalClose) (*PeriodLedger, error) {
	if poolID <= 0 {
		return nil, errors.New("billing pool ID is required")
	}
	idempotencyKey = strings.TrimSpace(idempotencyKey)
	if idempotencyKey == "" || len(idempotencyKey) > 128 {
		return nil, errors.New("Idempotency-Key is required and must be at most 128 characters")
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	var claimed string
	err = tx.QueryRowContext(ctx, `
		INSERT INTO sharepatch_settlement_keys (pool_id, idempotency_key, status)
		VALUES ($1, $2, 'pending')
		ON CONFLICT (pool_id, idempotency_key) DO NOTHING
		RETURNING idempotency_key
	`, poolID, idempotencyKey).Scan(&claimed)
	if errors.Is(err, sql.ErrNoRows) {
		var cycleID sql.NullInt64
		var status string
		if err := tx.QueryRowContext(ctx, `
			SELECT cycle_id, status FROM sharepatch_settlement_keys
			WHERE pool_id = $1 AND idempotency_key = $2
		`, poolID, idempotencyKey).Scan(&cycleID, &status); err != nil {
			return nil, err
		}
		if status != "complete" || !cycleID.Valid {
			return nil, errors.New("settlement idempotency key is pending without a committed bill")
		}
		ledger, err := loadPeriodLedger(ctx, tx, cycleID.Int64)
		if err != nil {
			return nil, err
		}
		if ledger.Cycle.PoolID != poolID {
			return nil, errors.New("settlement idempotency key belongs to another billing pool")
		}
		return ledger, tx.Commit()
	}
	if err != nil {
		return nil, err
	}

	active, _, err := readState(ctx, tx)
	if err != nil {
		return nil, err
	}
	if !active {
		return nil, errors.New("sharepatch is not active")
	}
	var cycleID int64
	var amountCents int64
	var mode string
	if err := tx.QueryRowContext(ctx, `
		SELECT id, amount_cents, allocation_mode
		FROM sharepatch_cycles
		WHERE pool_id = $1 AND status = 'current'
		FOR UPDATE
	`, poolID).Scan(&cycleID, &amountCents, &mode); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, errors.New("billing pool not found")
		}
		return nil, err
	}
	if opts.ExpectedMode != "" && opts.ExpectedMode != mode {
		return nil, errors.New("分摊模式已变化，请刷新后重试")
	}
	if (opts.ExpectedCycle != 0 && opts.ExpectedCycle != cycleID) || (opts.ConfirmCycle != 0 && opts.ConfirmCycle != cycleID) {
		return nil, errors.New("账单周期已变化，请刷新后重试")
	}
	// SHARE places every concurrent balance deduction and roster write wholly
	// before or after the database-clock boundary. Each pool still settles its
	// own cycle; the shared lock only serializes the short commit boundary.
	if _, err := tx.ExecContext(ctx, `LOCK TABLE users IN SHARE MODE`); err != nil {
		return nil, err
	}
	var boundary time.Time
	if err := tx.QueryRowContext(ctx, `SELECT clock_timestamp()`).Scan(&boundary); err != nil {
		return nil, err
	}
	users, err := s.loadCycleUsers(ctx, tx, cycleID)
	if err == nil {
		err = applyExternal(ctx, tx, cycleID, users, tx, opts)
	}
	if err != nil {
		return nil, err
	}
	if len(users) == 0 {
		return nil, errors.New("cannot settle a cycle without participants")
	}
	allocationByID, _, err := allocateBill(users, amountCents, mode, false)
	if err != nil {
		return nil, err
	}
	for _, user := range users {
		row := allocationByID[user.ID]
		if _, err := tx.ExecContext(ctx, `
			INSERT INTO sharepatch_lines
				(cycle_id, user_id, email_snapshot, usd_usage, share_ratio, fee_ratio, amount_cents, external_usd)
			VALUES ($1, $2, $3, $4::numeric, $5::numeric, $6::numeric, $7, $8)
		`, cycleID, user.ID, user.Email, unitsDecimal(row.Units), row.UsageRatio, row.FeeRatio, row.Cents, user.External); err != nil {
			return nil, err
		}
	}
	params := "{}"
	if mode == nonlinearV1 {
		snapshot, err := json.Marshal(nonlinearParameters)
		if err != nil {
			return nil, err
		}
		params = string(snapshot)
	}
	if _, err := tx.ExecContext(ctx, `
		UPDATE sharepatch_cycles SET status = 'settled', ends_at = $1, settled_at = $1, allocation_params = $3 WHERE id = $2
	`, boundary, cycleID, params); err != nil {
		return nil, err
	}
	var nextCycleID int64
	if err := tx.QueryRowContext(ctx, `
		INSERT INTO sharepatch_cycles (pool_id, starts_at, amount_cents, status, allocation_mode)
		VALUES ($1, $2, $3, 'current', $4) RETURNING id
	`, poolID, boundary, amountCents, mode).Scan(&nextCycleID); err != nil {
		return nil, err
	}
	// Never reuse a quote in another cycle, including disabled accounts.
	if _, err = tx.ExecContext(ctx, `UPDATE sharepatch_external e SET window_cycle=coalesce(e.window_cycle,$2),
   quote=NULL,quoted_at=NULL,quote_usd=NULL,quote_cli=NULL,quote_reason='新周期等待换算'
   FROM sharepatch_account_pools p WHERE p.pool_id=$1 AND p.account_id=e.account_id
   AND (e.window_cycle IS NULL OR e.quote IS NOT NULL)`, poolID, nextCycleID); err != nil {
		return nil, err
	}
	if _, err := tx.ExecContext(ctx, `
		UPDATE sharepatch_settlement_keys
		SET cycle_id = $1, status = 'complete', completed_at = $2
		WHERE pool_id = $3 AND idempotency_key = $4
	`, cycleID, boundary, poolID, idempotencyKey); err != nil {
		return nil, err
	}
	ledger, err := loadPeriodLedger(ctx, tx, cycleID)
	if err != nil {
		return nil, err
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	return ledger, nil
}

func loadPeriodLedger(ctx context.Context, q queryer, cycleID int64) (*PeriodLedger, error) {
	cycle, err := loadCycle(ctx, q, cycleID)
	if err != nil {
		return nil, err
	}
	rows, err := q.QueryContext(ctx, `
		SELECT user_id, email_snapshot, usd_usage::text, external_usd::text, share_ratio, COALESCE(fee_ratio, share_ratio), amount_cents
		FROM sharepatch_lines WHERE cycle_id = $1 ORDER BY user_id
	`, cycleID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	ledger := &PeriodLedger{Cycle: *cycle, Lines: []BillLine{}}
	for rows.Next() {
		var line BillLine
		var ratio, fee decimal.Decimal
		var lineCents int64
		if err := rows.Scan(&line.UserID, &line.Email, &line.USDUsage, &line.External, &ratio, &fee, &lineCents); err != nil {
			return nil, err
		}
		line.SharePercent = percent(ratio)
		line.FeePercent = percent(fee)
		line.AmountCNY = formatCNY(lineCents)
		ledger.Lines = append(ledger.Lines, line)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return ledger, nil
}

func (s *Store) Status(ctx context.Context) (bool, string, error) {
	return s.state(ctx)
}

func (s *Store) ActivationStatusError(ctx context.Context) error {
	active, _, err := s.state(ctx)
	if err != nil {
		return err
	}
	if !active {
		return errors.New("sharepatch is pending activation")
	}
	return nil
}

func checkAmountString(raw string) (int64, error) {
	cents, err := parseCNYCents(raw)
	if err != nil {
		return 0, fmt.Errorf("invalid total_cny: %w", err)
	}
	return cents, nil
}
