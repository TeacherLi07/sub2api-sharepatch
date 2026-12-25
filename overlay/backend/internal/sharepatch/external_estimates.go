package sharepatch

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"sort"
	"time"

	"github.com/shopspring/decimal"
)

// The first pool cycle can contain opening balances from before per-request
// charging. Only use the logs to split those balances across accounts/days
// when they reproduce every user's opening amount at ledger precision.
const externalCharges = `
 WITH periods AS (
   SELECT b.id,b.starts_at
   FROM sharepatch_external e JOIN sharepatch_account_pools p ON p.account_id=e.account_id
   JOIN sharepatch_cycles b ON b.pool_id=p.pool_id AND b.id>=e.window_cycle
   WHERE e.account_id=$1
 ), opening AS (
   SELECT o.cycle_id,o.user_id,o.usd_usage FROM sharepatch_cycle_openings o
   JOIN periods b ON o.cycle_id=b.id WHERE o.usd_usage>0
 ), logs AS (
   SELECT b.id AS cycle_id,l.user_id,l.account_id,l.created_at,round(l.actual_cost,8) AS usd
   FROM periods b JOIN usage_logs l ON l.created_at>=b.starts_at
     AND l.created_at < greatest(
       (SELECT applied_at FROM sharepatch_schema_migrations WHERE version='003_billing_pools'),
       (SELECT activated_at FROM sharepatch_state WHERE id=1))
   WHERE EXISTS (SELECT FROM opening WHERE cycle_id=b.id) AND l.billing_type=0 AND l.actual_cost>0
 ), mismatch AS (
   SELECT FROM opening o FULL JOIN
     (SELECT cycle_id,user_id,sum(usd) AS usd FROM logs GROUP BY 1,2) l USING(cycle_id,user_id)
   WHERE coalesce(o.usd_usage,0)<>coalesce(l.usd,0)
 ), charges AS (
   SELECT (created_at AT TIME ZONE 'UTC')::date AS day,sum(usd) AS usd FROM (
     SELECT c.created_at,c.usd_amount AS usd FROM sharepatch_usage_charges c
     JOIN periods b ON c.cycle_id=b.id WHERE c.account_id=$1
     UNION ALL
     SELECT created_at,usd FROM logs WHERE account_id=$1 AND NOT EXISTS (SELECT FROM mismatch)
   ) u GROUP BY 1
 )`

type externalClose struct {
	ExpectedMode  string
	ExpectedCycle int64
	ConfirmCycle  int64
	SyncStarted   time.Time
}

type externalNote struct {
	Reason   string `json:"reason"`
	QuotedAt string `json:"quoted_at,omitempty"`
}

type externalEntry struct {
	id           int64
	carry, delta decimal.Decimal
	quote        decimal.NullDecimal
	at           sql.NullTime
	reason       string
}

// Share the exact same signed deltas between preview and settlement. Positive
// adjustments are applied first so refunds can offset them across accounts.
func applyExternal(ctx context.Context, q queryer, cycle int64, users []userUsage, settle *sql.Tx, closeOpts externalClose) error {
	if settle != nil {
		if _, err := settle.ExecContext(ctx, "LOCK TABLE sharepatch_external IN SHARE ROW EXCLUSIVE MODE"); err != nil {
			return err
		}
	}
	rows, err := q.QueryContext(ctx, `
 SELECT e.account_id,e.carry,e.quote,e.quoted_at,
 CASE WHEN e.quote_reason<>'' THEN e.quote_reason
      WHEN e.failed THEN '同步失败'
      WHEN e.quote_cli IS NOT NULL THEN '等待分客户端用量同步'
      WHEN e.synced_at < $2 THEN '结算前同步未完成'
      WHEN e.through_day IS NULL OR e.through_day < (now() AT TIME ZONE 'UTC')::date-1
        THEN '尚未同步至上一个 UTC 日'
      ELSE '' END
 FROM sharepatch_cycles b JOIN sharepatch_account_pools p ON b.pool_id=p.pool_id
 JOIN sharepatch_external e ON e.account_id=p.account_id AND e.enabled
 WHERE b.id=$1 ORDER BY e.account_id`, cycle, closeOpts.SyncStarted)
	if err != nil {
		return err
	}
	var entries []externalEntry
	for rows.Next() {
		var v externalEntry
		if err = rows.Scan(&v.id, &v.carry, &v.quote, &v.at, &v.reason); err != nil {
			rows.Close()
			return err
		}
		v.delta = v.carry
		if v.quote.Valid {
			v.delta = v.delta.Add(v.quote.Decimal)
		}
		entries = append(entries, v)
	}
	rows.Close()
	if rows.Err() != nil || len(entries) == 0 {
		return rows.Err()
	}
	sort.SliceStable(entries, func(i, j int) bool { return entries[i].delta.GreaterThan(entries[j].delta) })
	var admin int64
	err = q.QueryRowContext(ctx, `SELECT id FROM users WHERE role='admin' AND status='active' AND deleted_at IS NULL ORDER BY id LIMIT 1`).Scan(&admin)
	if errors.Is(err, sql.ErrNoRows) {
		if settle != nil && closeOpts.ConfirmCycle != cycle {
			return fmt.Errorf("EXTERNAL_CONFIRM:%d", cycle)
		}
		return nil
	}
	if err != nil {
		return err
	}
	for i := range users {
		u := &users[i]
		if u.ID != admin {
			continue
		}
		local, err := decimal.NewFromString(u.USDUsage)
		if err != nil {
			return err
		}
		total := local
		u.ExternalStatus = "ready"
		hasQuote := false
		for _, v := range entries {
			hasQuote = hasQuote || v.quote.Valid
			if v.reason != "" {
				if settle != nil && closeOpts.ConfirmCycle != cycle {
					return fmt.Errorf("EXTERNAL_CONFIRM:%d", cycle)
				}
				detail := externalNote{Reason: v.reason}
				if v.quote.Valid {
					u.ExternalStatus = "estimated"
					detail.QuotedAt = v.at.Time.UTC().Format(time.RFC3339)
				} else if u.ExternalStatus != "estimated" {
					u.ExternalStatus = "pending"
				}
				u.ExternalNotes = append(u.ExternalNotes, detail)
			}
			next := total.Add(v.delta)
			total = decimal.Max(decimal.Zero, next)
			if settle == nil {
				continue
			}
			// Carry tracks only the part below zero. Recognized tracks the full
			// estimated quote (including negative amounts), independently of carry.
			_, err = settle.ExecContext(ctx, `UPDATE sharepatch_external SET carry=$2,
     recognized=CASE WHEN $3 THEN recognized+coalesce(quote,0) ELSE 0 END,
     window_cycle=CASE WHEN $3 THEN window_cycle ELSE NULL END,
     quote=NULL,quoted_at=NULL,quote_usd=NULL,quote_cli=NULL,quote_reason='新周期等待换算'
     WHERE account_id=$1`, v.id, next.Sub(total), v.reason != "")
			if err != nil {
				return err
			}
		}
		u.USDUsage = total.StringFixed(8)
		u.External = total.Sub(local).StringFixed(8)
		if settle == nil && !hasQuote && total.Equal(local) {
			u.ExternalUnavailable = true
		}
	}
	return nil
}
