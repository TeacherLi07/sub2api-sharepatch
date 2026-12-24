package sharepatch

import (
	"context"
	"database/sql"
	"errors"
	"net/http"
	"strconv"

	"github.com/Wei-Shaw/sub2api/internal/pkg/response"
	"github.com/gin-gonic/gin"
	"github.com/lib/pq"
)

type AccountPoolRef struct {
	ID   int64
	Name string
}

type ExternalStatus struct {
	Enabled bool   `json:"enabled"`
	Failed  bool   `json:"failed"`
	Synced  string `json:"synced"`
	Reason  string `json:"reason,omitempty"`
}
type AccountSelection struct {
	External ExternalStatus
	ID       int64
	Visible  bool
	Pool     *AccountPoolRef
}

// IsInvalidAccountPoolAssignmentError recognizes the foreign-key failure raised
// when account creation requests a billing pool that does not exist.
func IsInvalidAccountPoolAssignmentError(err error) bool {
	var postgresErr *pq.Error
	return errors.As(err, &postgresErr) && postgresErr.Code == "23503" &&
		postgresErr.Constraint == "sharepatch_account_pools_pool_id_fkey"
}

// AccountPage filters before pagination. Missing preferences include future accounts.
func (h *Handler) AccountPage(ctx context.Context, includeHidden bool, page, pageSize int) ([]AccountSelection, int64, error) {
	tx, err := h.store.db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true, Isolation: sql.LevelRepeatableRead})
	if err != nil {
		return nil, 0, err
	}
	defer tx.Rollback()
	const from = ` FROM accounts a
        LEFT JOIN sharepatch_account_visibility v ON v.account_id = a.id
        LEFT JOIN sharepatch_external e ON e.account_id=a.id
        LEFT JOIN sharepatch_account_pools ap ON ap.account_id = a.id
        LEFT JOIN sharepatch_pools p ON p.id = ap.pool_id
        WHERE a.deleted_at IS NULL AND ($1 OR COALESCE(v.visible, TRUE))`
	var total int64
	if err := tx.QueryRowContext(ctx, `SELECT COUNT(*)`+from, includeHidden).Scan(&total); err != nil {
		return nil, 0, err
	}
	rows, err := tx.QueryContext(ctx, `SELECT a.id, COALESCE(v.visible, TRUE), p.id, p.name, COALESCE(e.enabled,false), COALESCE(e.failed,false), COALESCE(e.quote_reason,''), COALESCE(to_char(e.synced_at AT TIME ZONE 'UTC','YYYY-MM-DD"T"HH24:MI:SS"Z"'),'')`+from+` ORDER BY a.id LIMIT $2 OFFSET $3`, includeHidden, pageSize, (page-1)*pageSize)
	if err != nil {
		return nil, 0, err
	}
	items := make([]AccountSelection, 0)
	for rows.Next() {
		var item AccountSelection
		var poolID sql.NullInt64
		var poolName sql.NullString
		if err := rows.Scan(&item.ID, &item.Visible, &poolID, &poolName, &item.External.Enabled, &item.External.Failed, &item.External.Reason, &item.External.Synced); err != nil {
			rows.Close()
			return nil, 0, err
		}
		if poolID.Valid && poolName.Valid {
			item.Pool = &AccountPoolRef{ID: poolID.Int64, Name: poolName.String}
		}
		items = append(items, item)
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return nil, 0, err
	}
	if err := tx.Commit(); err != nil {
		return nil, 0, err
	}
	return items, total, nil
}

func (s *Store) setAccountVisibility(ctx context.Context, accountID int64, visible bool) error {
	result, err := s.db.ExecContext(ctx, `
        INSERT INTO sharepatch_account_visibility(account_id, visible)
        SELECT id, $2 FROM accounts WHERE id = $1 AND deleted_at IS NULL
        ON CONFLICT (account_id) DO UPDATE SET visible = EXCLUDED.visible`, accountID, visible)
	if err != nil {
		return err
	}
	count, err := result.RowsAffected()
	if err != nil {
		return err
	}
	if count == 0 {
		return sql.ErrNoRows
	}
	return nil
}

func (h *Handler) SetAccountVisibility(c *gin.Context) {
	id, err := strconv.ParseInt(c.Param("id"), 10, 64)
	if err != nil || id <= 0 {
		response.BadRequest(c, "invalid account ID")
		return
	}
	var req struct {
		Visible *bool `json:"visible" binding:"required"`
	}
	if c.ShouldBindJSON(&req) != nil {
		response.BadRequest(c, "visible must be a boolean")
		return
	}
	err = h.store.setAccountVisibility(c.Request.Context(), id, *req.Visible)
	if errors.Is(err, sql.ErrNoRows) {
		response.Error(c, http.StatusNotFound, "account not found")
		return
	}
	if err != nil {
		sharepatchLogger.Error("account visibility update failed", "error", safeSharepatchError(err))
		response.Error(c, http.StatusInternalServerError, "failed to save account visibility")
		return
	}
	response.Success(c, gin.H{"visible": *req.Visible})
}
