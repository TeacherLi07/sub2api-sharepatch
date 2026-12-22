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

// Called with the account configuration locked, after the final page. Only
// compare USD and CLI for the same UTC days. A permanently missing historical
// day must not prevent pricing the remaining external credits.
func updateQuote(ctx context.Context, tx *sql.Tx, id int64, end time.Time, seen map[string]bool) error {
	var usd, cli, extra, recognized decimal.Decimal
	var prevUSD, prevCLI decimal.NullDecimal
	var gap, chargedToday bool
	day := end.Format(time.DateOnly)
	err := tx.QueryRowContext(ctx, `
 WITH charges AS (
   SELECT (c.created_at AT TIME ZONE 'UTC')::date AS day, sum(c.usd_amount) AS usd
   FROM sharepatch_external e JOIN sharepatch_account_pools p ON p.account_id=e.account_id
   JOIN sharepatch_cycles b ON b.pool_id=p.pool_id AND b.id>=e.window_cycle
   JOIN sharepatch_usage_charges c ON c.cycle_id=b.id AND c.account_id=e.account_id
   WHERE e.account_id=$1 GROUP BY 1
 ), matched AS (
   SELECT c.day,c.usd,d.cli-d.settled_cli AS cli FROM charges c
   LEFT JOIN sharepatch_external_days d ON d.account_id=$1 AND d.day=c.day
 )
 -- Prefer complete days so intra-day reporting lag cannot inflate the rate.
 SELECT coalesce(sum(usd) FILTER (WHERE cli>0 AND day<$2::date),sum(usd) FILTER (WHERE cli>0),0),
        coalesce(sum(cli) FILTER (WHERE cli>0 AND day<$2::date),sum(cli) FILTER (WHERE cli>0),0),
        coalesce(bool_or(day >= $2::date-1 AND coalesce(cli,0)<=0),false),
        coalesce(bool_or(day=$2::date),false),
        (SELECT coalesce(sum(extra-settled_extra),0) FROM sharepatch_external_days WHERE account_id=$1),
        e.recognized,e.quote_usd,e.quote_cli
 FROM sharepatch_external e LEFT JOIN matched ON true WHERE e.account_id=$1 GROUP BY e.account_id`, id, day).Scan(&usd, &cli, &gap, &chargedToday, &extra, &recognized, &prevUSD, &prevCLI)
	if err != nil {
		return err
	}
	reason := ""
	switch {
	case len(seen) == 0:
		reason = "上游未返回用量数据"
	case gap || chargedToday && !seen[day]:
		reason = "近期扣费日缺少 CLI 数据"
	case !usd.IsPositive() || !cli.IsPositive():
		reason = "暂无可匹配的本地扣费和 CLI 增量"
	case prevUSD.Valid && prevCLI.Valid && usd.GreaterThan(prevUSD.Decimal) && cli.Equal(prevCLI.Decimal):
		reason = "本地扣费已增加，CLI 数据尚未更新"
	}
	if reason != "" {
		_, err = tx.ExecContext(ctx, `UPDATE sharepatch_external SET failed=false,synced_at=clock_timestamp(),quote_reason=$2 WHERE account_id=$1`, id, reason)
		return err
	}
	quote := usd.Mul(extra).DivRound(cli, 8).Sub(recognized)
	_, err = tx.ExecContext(ctx, `UPDATE sharepatch_external SET failed=false,synced_at=clock_timestamp(),
 quote_reason='',quote=$2,quoted_at=clock_timestamp(),quote_usd=$3,quote_cli=$4 WHERE account_id=$1`, id, quote, usd, cli)
	return err
}

type externalClose struct {
	ConfirmCycle int64
	SyncStarted  time.Time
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
 CASE WHEN e.failed THEN '同步失败'
      WHEN e.quote_reason<>'' THEN e.quote_reason
      WHEN e.synced_at < $2 THEN '结算前同步未完成'
      WHEN EXISTS (SELECT 1 FROM sharepatch_usage_charges c
          WHERE c.cycle_id=b.id AND c.account_id=e.account_id
          AND (c.created_at AT TIME ZONE 'UTC')::date > e.through_day) THEN '新扣费日尚未同步'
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
			if v.reason == "" {
				if _, err = settle.ExecContext(ctx, `UPDATE sharepatch_external_days SET settled_extra=extra,settled_cli=cli
      WHERE account_id=$1 AND (settled_extra<>extra OR settled_cli<>cli)`, v.id); err != nil {
					return err
				}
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
