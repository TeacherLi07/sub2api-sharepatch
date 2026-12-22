package sharepatch

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"embed"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"math/big"
	"sort"
	"strings"
	"time"

	"github.com/shopspring/decimal"
)

//go:embed migrations/*.sql
var migrationFiles embed.FS

const (
	stateRowID = 1
	lockName   = "sub2api-sharepatch-migrations-v1"
)

type Store struct {
	db *sql.DB
}

func NewStore(ctx context.Context, db *sql.DB) (*Store, error) {
	if db == nil {
		return nil, errors.New("sharepatch database is nil")
	}
	s := &Store{db: db}
	if err := s.Migrate(ctx); err != nil {
		return nil, fmt.Errorf("initialize sharepatch database: %w", err)
	}
	return s, nil
}

func (s *Store) Migrate(ctx context.Context) error {
	sharepatchLogger.Debug("checking database migrations")
	if _, err := s.db.ExecContext(ctx, `
		CREATE TABLE IF NOT EXISTS sharepatch_schema_migrations (
			version TEXT PRIMARY KEY,
			checksum TEXT NOT NULL,
			applied_at TIMESTAMPTZ NOT NULL DEFAULT clock_timestamp()
		)
	`); err != nil {
		return err
	}
	entries, err := fs.ReadDir(migrationFiles, "migrations")
	if err != nil {
		return err
	}
	sort.Slice(entries, func(i, j int) bool { return entries[i].Name() < entries[j].Name() })
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".sql") {
			continue
		}
		version := strings.TrimSuffix(entry.Name(), ".sql")
		sharepatchLogger.Debug("checking database migration", "version", version)
		sqlBytes, err := migrationFiles.ReadFile("migrations/" + entry.Name())
		if err != nil {
			return err
		}
		sum := sha256.Sum256(sqlBytes)
		checksum := hex.EncodeToString(sum[:])
		tx, err := s.db.BeginTx(ctx, nil)
		if err != nil {
			return err
		}
		if _, err = tx.ExecContext(ctx, `SELECT pg_advisory_xact_lock(hashtext($1))`, lockName); err != nil {
			_ = tx.Rollback()
			return err
		}
		var appliedChecksum string
		err = tx.QueryRowContext(ctx,
			`SELECT checksum FROM sharepatch_schema_migrations WHERE version = $1`, version,
		).Scan(&appliedChecksum)
		switch {
		case err == nil:
			if appliedChecksum != checksum {
				_ = tx.Rollback()
				return fmt.Errorf("sharepatch migration %s checksum changed", version)
			}
		case errors.Is(err, sql.ErrNoRows):
			if _, err = tx.ExecContext(ctx, string(sqlBytes)); err == nil {
				_, err = tx.ExecContext(ctx,
					`INSERT INTO sharepatch_schema_migrations(version, checksum) VALUES ($1, $2)`,
					version, checksum,
				)
			}
		default:
			_ = tx.Rollback()
			return err
		}
		if err != nil {
			_ = tx.Rollback()
			sharepatchLogger.Error("database migration failed", "version", version, "error", safeSharepatchError(err))
			return fmt.Errorf("apply sharepatch migration %s: %w", version, err)
		}
		if err := tx.Commit(); err != nil {
			sharepatchLogger.Error("database migration commit failed", "version", version, "error", safeSharepatchError(err))
			return err
		}
		sharepatchLogger.Info("database migration ready", "version", version)
	}
	sharepatchLogger.Debug("database migrations ready")
	return nil
}

type Cycle struct {
	ID        int64      `json:"id"`
	PoolID    int64      `json:"pool_id"`
	StartsAt  time.Time  `json:"starts_at"`
	EndsAt    *time.Time `json:"ends_at,omitempty"`
	AmountCNY string     `json:"amount_cny"`
	Status    string     `json:"status"`
}

type BillLine struct {
	External     string `json:"external_usd"`
	UserID       int64  `json:"user_id"`
	Email        string `json:"email"`
	Status       string `json:"status,omitempty"`
	CreatedAt    string `json:"created_at,omitempty"`
	USDUsage     string `json:"usd_usage"`
	SharePercent string `json:"share_percent"`
	AmountCNY    string `json:"amount_cny"`
}

type CurrentPreview struct {
	Cycle           *Cycle            `json:"cycle,omitempty"`
	TotalUSD        string            `json:"total_usd"`
	AsOf            time.Time         `json:"as_of"`
	EstimatedEndsAt time.Time         `json:"estimated_ends_at"`
	Lines           []CurrentBillLine `json:"lines"`
}

type CurrentBillLine struct {
	ExternalUnavailable bool           `json:"external_unavailable,omitempty"`
	ExternalNotes       []externalNote `json:"external_notes,omitempty"`
	ExternalStatus      string         `json:"external_status,omitempty"`
	BillLine
	AmountCNY         *string `json:"amount_cny"`
	ProratedAmountCNY *string `json:"prorated_amount_cny"`
}

type PeriodLedger struct {
	Cycle Cycle      `json:"cycle"`
	Lines []BillLine `json:"lines"`
}

type Pool struct {
	ID        int64     `json:"id"`
	Name      string    `json:"name"`
	IsDefault bool      `json:"is_default"`
	CreatedAt time.Time `json:"created_at"`
}

type PoolLedger struct {
	Pool    Pool            `json:"pool"`
	Current *CurrentPreview `json:"current,omitempty"`
	History []PeriodLedger  `json:"history"`
}

type Dashboard struct {
	Active   bool         `json:"active"`
	Timezone string       `json:"timezone"`
	Pools    []PoolLedger `json:"pools"`
}

type userUsage struct {
	ExternalUnavailable bool
	ExternalNotes       []externalNote
	ExternalStatus      string
	External            string
	ID                  int64
	Email               string
	Status              string
	CreatedAt           time.Time
	USDUsage            string
}

type queryer interface {
	QueryRowContext(context.Context, string, ...any) *sql.Row
	QueryContext(context.Context, string, ...any) (*sql.Rows, error)
}

func (s *Store) state(ctx context.Context) (bool, string, error) {
	var active bool
	var timezone string
	err := s.db.QueryRowContext(ctx,
		`SELECT active, timezone FROM sharepatch_state WHERE id = $1`, stateRowID,
	).Scan(&active, &timezone)
	if err != nil {
		return false, "", err
	}
	return active, timezone, nil
}

func (s *Store) cycle(ctx context.Context, q queryer, cycleID int64) (*Cycle, error) {
	var cycle Cycle
	var cents int64
	var end sql.NullTime
	err := q.QueryRowContext(ctx, `
		SELECT id, pool_id, starts_at, ends_at, amount_cents, status
		FROM sharepatch_cycles WHERE id = $1
	`, cycleID).Scan(&cycle.ID, &cycle.PoolID, &cycle.StartsAt, &end, &cents, &cycle.Status)
	if err != nil {
		return nil, err
	}
	if end.Valid {
		cycle.EndsAt = &end.Time
	}
	cycle.AmountCNY = formatCNY(cents)
	return &cycle, nil
}

func (s *Store) loadCycleUsers(ctx context.Context, q queryer, cycleID int64) ([]userUsage, error) {
	rows, err := q.QueryContext(ctx, `
		SELECT u.id, u.email, u.status, u.created_at,
		       (COALESCE(o.usd_usage, 0) + COALESCE((
		           SELECT SUM(c.usd_amount)
		           FROM sharepatch_usage_charges c
		           WHERE c.cycle_id = $1 AND c.user_id = u.id
		       ), 0))::text
		FROM users u
		LEFT JOIN sharepatch_cycle_openings o
		  ON o.cycle_id = $1 AND o.user_id = u.id
		WHERE u.deleted_at IS NULL
		ORDER BY u.id
	`, cycleID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var users []userUsage
	for rows.Next() {
		var u userUsage
		u.External = "0"
		if err := rows.Scan(&u.ID, &u.Email, &u.Status, &u.CreatedAt, &u.USDUsage); err != nil {
			return nil, err
		}
		users = append(users, u)
	}
	return users, rows.Err()
}

func usageUnits(user userUsage) (*big.Int, error) {
	return decimalUnits(user.USDUsage)
}

func (s *Store) currentPreview(ctx context.Context, q queryer, cycleID int64, timezone string) (*CurrentPreview, error) {
	cycle, err := s.cycle(ctx, q, cycleID)
	if err != nil {
		return nil, err
	}
	users, err := s.loadCycleUsers(ctx, q, cycleID)
	if err == nil {
		err = applyExternal(ctx, q, cycleID, users, nil, externalClose{})
	}
	if err != nil {
		return nil, err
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
	cents, err := parseCNYCents(cycle.AmountCNY)
	if err != nil {
		return nil, err
	}
	allocations, total, err := allocateCents(inputs, cents)
	if err != nil && len(inputs) != 0 {
		return nil, err
	}
	allocationByID := make(map[int64]allocation, len(allocations))
	for _, row := range allocations {
		allocationByID[row.UserID] = row
	}
	location, err := time.LoadLocation(timezone)
	if err != nil {
		return nil, fmt.Errorf("load billing timezone: %w", err)
	}
	var asOf time.Time
	if err := q.QueryRowContext(ctx, `SELECT transaction_timestamp()`).Scan(&asOf); err != nil {
		return nil, err
	}
	end := expectedMonthEnd(cycle.StartsAt, location)
	elapsed := elapsedInMonth(cycle.StartsAt, end, asOf)
	preview := &CurrentPreview{
		Cycle: cycle, TotalUSD: unitsDecimal(total), AsOf: asOf.UTC(), EstimatedEndsAt: end,
		Lines: make([]CurrentBillLine, 0, len(users)),
	}
	for _, user := range users {
		row := allocationByID[user.ID]
		amountCNY, proratedAmountCNY := currentCNYEstimates(row, total, cents, elapsed, end.Sub(cycle.StartsAt))
		sharePercent := row.SharePercent
		if sharePercent == "" {
			sharePercent = "0.00000000"
		}
		preview.Lines = append(preview.Lines, CurrentBillLine{BillLine: BillLine{
			UserID:       user.ID,
			Email:        user.Email,
			Status:       user.Status,
			CreatedAt:    user.CreatedAt.UTC().Format(time.RFC3339Nano),
			USDUsage:     unitsDecimal(usageByID[user.ID]),
			External:     user.External,
			SharePercent: sharePercent,
		},
			ExternalUnavailable: user.ExternalUnavailable,
			ExternalNotes:       user.ExternalNotes,
			ExternalStatus:      user.ExternalStatus,
			AmountCNY:           amountCNY, ProratedAmountCNY: proratedAmountCNY,
		})
	}
	return preview, nil
}

func (s *Store) Dashboard(ctx context.Context) (*Dashboard, error) {
	tx, err := s.db.BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelRepeatableRead, ReadOnly: true})
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	active, timezone, err := readState(ctx, tx)
	if err != nil {
		return nil, err
	}
	dashboard := &Dashboard{Active: active, Timezone: timezone, Pools: []PoolLedger{}}
	if !active {
		return dashboard, tx.Commit()
	}
	pools, err := loadPools(ctx, tx)
	if err != nil {
		return nil, err
	}
	ledgerByPool := make(map[int64]int, len(pools))
	for _, pool := range pools {
		ledgerByPool[pool.ID] = len(dashboard.Pools)
		dashboard.Pools = append(dashboard.Pools, PoolLedger{Pool: pool, History: []PeriodLedger{}})
		var cycleID int64
		if err := tx.QueryRowContext(ctx, `
			SELECT id FROM sharepatch_cycles
			WHERE pool_id = $1 AND status = 'current'
		`, pool.ID).Scan(&cycleID); err != nil {
			return nil, err
		}
		dashboard.Pools[len(dashboard.Pools)-1].Current, err = s.currentPreview(ctx, tx, cycleID, timezone)
		if err != nil {
			return nil, err
		}
	}
	rows, err := tx.QueryContext(ctx, `
		SELECT c.id, c.pool_id, c.starts_at, c.ends_at, c.amount_cents, c.status,
		       l.user_id, l.email_snapshot, l.usd_usage::text, l.external_usd::text,
		       l.share_ratio::text, l.amount_cents
		FROM sharepatch_cycles c
		JOIN sharepatch_lines l ON l.cycle_id = c.id
		WHERE c.status = 'settled'
		ORDER BY c.id DESC, l.user_id
	`)
	if err != nil {
		return nil, err
	}
	periodIndex := make(map[int64]int)
	for rows.Next() {
		var cycle Cycle
		var end sql.NullTime
		var cycleCents int64
		var line BillLine
		var usage, ratio string
		var lineCents int64
		if err := rows.Scan(&cycle.ID, &cycle.PoolID, &cycle.StartsAt, &end, &cycleCents, &cycle.Status,
			&line.UserID, &line.Email, &usage, &line.External, &ratio, &lineCents); err != nil {
			_ = rows.Close()
			return nil, err
		}
		if end.Valid {
			cycle.EndsAt = &end.Time
		}
		cycle.AmountCNY = formatCNY(cycleCents)
		line.USDUsage = usage
		ratioDecimal, err := decimal.NewFromString(ratio)
		if err != nil {
			_ = rows.Close()
			return nil, err
		}
		line.SharePercent = ratioDecimal.Mul(decimal.NewFromInt(100)).StringFixed(8)
		line.AmountCNY = formatCNY(lineCents)
		poolIndex, ok := ledgerByPool[cycle.PoolID]
		if !ok {
			_ = rows.Close()
			return nil, fmt.Errorf("settled cycle %d references an unknown billing pool", cycle.ID)
		}
		index, ok := periodIndex[cycle.ID]
		if !ok {
			index = len(dashboard.Pools[poolIndex].History)
			periodIndex[cycle.ID] = index
			dashboard.Pools[poolIndex].History = append(dashboard.Pools[poolIndex].History, PeriodLedger{Cycle: cycle, Lines: []BillLine{}})
		}
		dashboard.Pools[poolIndex].History[index].Lines = append(dashboard.Pools[poolIndex].History[index].Lines, line)
	}
	if err := rows.Err(); err != nil {
		_ = rows.Close()
		return nil, err
	}
	if err := rows.Close(); err != nil {
		return nil, err
	}
	return dashboard, tx.Commit()
}

func readState(ctx context.Context, q queryer) (bool, string, error) {
	var active bool
	var timezone string
	err := q.QueryRowContext(ctx,
		`SELECT active, timezone FROM sharepatch_state WHERE id = $1`, stateRowID,
	).Scan(&active, &timezone)
	if err != nil {
		return false, "", err
	}
	return active, timezone, nil
}
