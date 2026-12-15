package sharepatch

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
)

func loadPools(ctx context.Context, q queryer) ([]Pool, error) {
	rows, err := q.QueryContext(ctx, `
		SELECT id, name, is_default, created_at
		FROM sharepatch_pools
		ORDER BY is_default DESC, id
	`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	pools := make([]Pool, 0)
	for rows.Next() {
		var pool Pool
		if err := rows.Scan(&pool.ID, &pool.Name, &pool.IsDefault, &pool.CreatedAt); err != nil {
			return nil, err
		}
		pools = append(pools, pool)
	}
	return pools, rows.Err()
}

func (s *Store) Pools(ctx context.Context) ([]Pool, error) {
	return loadPools(ctx, s.db)
}

func (s *Store) CreatePool(ctx context.Context, name string, amountCents int64) (*Pool, error) {
	name = strings.TrimSpace(name)
	if name == "" || len([]rune(name)) > 64 {
		return nil, errors.New("pool name must contain 1 to 64 characters")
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
	var exists bool
	if err := tx.QueryRowContext(ctx, `
		SELECT EXISTS (SELECT 1 FROM sharepatch_pools WHERE lower(name) = lower($1))
	`, name).Scan(&exists); err != nil {
		return nil, err
	}
	if exists {
		return nil, fmt.Errorf("billing pool %q already exists", name)
	}
	var pool Pool
	if err := tx.QueryRowContext(ctx, `
		INSERT INTO sharepatch_pools (name)
		VALUES ($1)
		RETURNING id, name, is_default, created_at
	`, name).Scan(&pool.ID, &pool.Name, &pool.IsDefault, &pool.CreatedAt); err != nil {
		return nil, err
	}
	if _, err := tx.ExecContext(ctx, `
		INSERT INTO sharepatch_cycles (pool_id, starts_at, amount_cents, status)
		VALUES ($1, clock_timestamp(), $2, 'current')
	`, pool.ID, amountCents); err != nil {
		return nil, err
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	return &pool, nil
}

func (s *Store) defaultPoolID(ctx context.Context, q queryer) (int64, error) {
	var poolID int64
	err := q.QueryRowContext(ctx, `SELECT id FROM sharepatch_pools WHERE is_default`).Scan(&poolID)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, errors.New("default billing pool is unavailable")
	}
	return poolID, err
}
