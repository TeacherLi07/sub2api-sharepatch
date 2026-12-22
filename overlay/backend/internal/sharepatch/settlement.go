package sharepatch

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"math/big"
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
	return s.cycle(ctx, s.db, cycleID)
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
	if err := tx.QueryRowContext(ctx, `
		SELECT id, amount_cents
		FROM sharepatch_cycles
		WHERE pool_id = $1 AND status = 'current'
		FOR UPDATE
	`, poolID).Scan(&cycleID, &amountCents); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, errors.New("billing pool not found")
		}
		return nil, err
	}
	if opts.ConfirmCycle != 0 && opts.ConfirmCycle != cycleID {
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
	inputs := make([]allocationInput, 0, len(users))
	usageByID := make(map[int64]*big.Int, len(users))
	for _, user := range users {
		units, err := usageUnits(user)
		if err != nil {
			return nil, err
		}
		inputs = append(inputs, allocationInput{UserID: user.ID, Units: units})
		usageByID[user.ID] = units
	}
	allocations, totalUnits, err := allocateCents(inputs, amountCents)
	if err != nil {
		return nil, err
	}
	allocationByID := make(map[int64]allocation, len(allocations))
	for _, row := range allocations {
		allocationByID[row.UserID] = row
	}
	for _, user := range users {
		row := allocationByID[user.ID]
		ratio := "0.00000000000000000000"
		if totalUnits.Sign() > 0 {
			ratio = decimal.NewFromBigInt(usageByID[user.ID], 0).
				DivRound(decimal.NewFromBigInt(totalUnits, 0), 20).StringFixed(20)
		}
		if _, err := tx.ExecContext(ctx, `
			INSERT INTO sharepatch_lines
				(cycle_id, user_id, email_snapshot, usd_usage, share_ratio, amount_cents, external_usd)
			VALUES ($1, $2, $3, $4::numeric, $5::numeric, $6,$7)
		`, cycleID, user.ID, user.Email, unitsDecimal(usageByID[user.ID]), ratio, row.Cents, user.External); err != nil {
			return nil, err
		}
	}
	if _, err := tx.ExecContext(ctx, `
		UPDATE sharepatch_cycles SET status = 'settled', ends_at = $1, settled_at = $1 WHERE id = $2
	`, boundary, cycleID); err != nil {
		return nil, err
	}
	var nextCycleID int64
	if err := tx.QueryRowContext(ctx, `
		INSERT INTO sharepatch_cycles (pool_id, starts_at, amount_cents, status)
		VALUES ($1, $2, $3, 'current') RETURNING id
	`, poolID, boundary, amountCents).Scan(&nextCycleID); err != nil {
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
	var cycle Cycle
	var end sql.NullTime
	var cents int64
	if err := q.QueryRowContext(ctx, `
		SELECT id, pool_id, starts_at, ends_at, amount_cents, status
		FROM sharepatch_cycles WHERE id = $1
	`, cycleID).Scan(&cycle.ID, &cycle.PoolID, &cycle.StartsAt, &end, &cents, &cycle.Status); err != nil {
		return nil, err
	}
	cycle.AmountCNY = formatCNY(cents)
	if end.Valid {
		cycle.EndsAt = &end.Time
	}
	rows, err := q.QueryContext(ctx, `
		SELECT user_id, email_snapshot, usd_usage::text, external_usd::text, share_ratio::text, amount_cents
		FROM sharepatch_lines WHERE cycle_id = $1 ORDER BY user_id
	`, cycleID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	ledger := &PeriodLedger{Cycle: cycle, Lines: []BillLine{}}
	for rows.Next() {
		var line BillLine
		var ratio string
		var lineCents int64
		if err := rows.Scan(&line.UserID, &line.Email, &line.USDUsage, &line.External, &ratio, &lineCents); err != nil {
			return nil, err
		}
		d, err := decimal.NewFromString(ratio)
		if err != nil {
			return nil, err
		}
		line.SharePercent = d.Mul(decimal.NewFromInt(100)).StringFixed(8)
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
