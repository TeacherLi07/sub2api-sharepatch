package sharepatch

import (
	"context"
	"encoding/json"
	"time"

	"github.com/shopspring/decimal"
)

// The percent scale depends on the peak day in THIS response. Never merge
// pages or store these values as Credits. Ratios within one response are stable.
type usageBreakdown struct {
	Units string `json:"units"`
	Group string `json:"group_by"`
	Data  []struct {
		Date     string                      `json:"date"`
		Surfaces map[string]*decimal.Decimal `json:"product_surface_usage_values"`
		Models   []struct {
			Value *decimal.Decimal `json:"credits"`
		} `json:"models"`
	} `json:"data"`
}

func parseBreakdown(data []byte, start, end time.Time) (map[string]decimal.Decimal, decimal.Decimal, error) {
	var p usageBreakdown
	if json.Unmarshal(data, &p) != nil || p.Units != "percent" || p.Group != "day" || len(p.Data) != int(end.Sub(start)/(24*time.Hour))+1 {
		return nil, decimal.Zero, invalidBreakdown
	}
	cli := make(map[string]decimal.Decimal, len(p.Data))
	extra := decimal.Zero
	for _, d := range p.Data {
		day, err := time.Parse(time.DateOnly, d.Date)
		_, duplicate := cli[d.Date]
		if err != nil || duplicate || day.Before(start) || day.After(end) || d.Surfaces["cli"] == nil {
			return nil, decimal.Zero, invalidBreakdown
		}
		total, models := decimal.Zero, decimal.Zero
		for _, v := range d.Surfaces {
			if v == nil || v.IsNegative() {
				return nil, decimal.Zero, invalidBreakdown
			}
			total = total.Add(*v)
		}
		for _, m := range d.Models {
			if m.Value == nil || m.Value.IsNegative() {
				return nil, decimal.Zero, invalidBreakdown
			}
			models = models.Add(*m.Value)
		}
		// Surface attribution and model totals must describe the same usage.
		tolerance := decimal.New(1, -8)
		if total.GreaterThan(decimal.NewFromInt(100).Add(tolerance)) || total.Sub(models).Abs().GreaterThan(tolerance) {
			return nil, decimal.Zero, invalidBreakdown
		}
		cli[d.Date] = *d.Surfaces["cli"]
		extra = extra.Add(total.Sub(cli[d.Date]))
	}
	return cli, extra, nil
}

// A UTC day belongs to the cycle in which it ends. Include the opening
// day's external usage, but never price a full CLI day with partial charges.
func (s *Store) syncBreakdown(ctx context.Context, id int64, today time.Time, fetch fetchUsage) error {
	var cycle int64
	var start time.Time
	err := s.db.QueryRowContext(ctx, `SELECT e.window_cycle,b.starts_at
 FROM sharepatch_external e JOIN sharepatch_cycles b ON b.id=e.window_cycle
 WHERE e.enabled AND e.account_id=$1`, id).Scan(&cycle, &start)
	if err != nil {
		return err
	}
	opening := start.UTC()
	start = opening.Truncate(24 * time.Hour)
	firstFull := start
	if opening.After(start) {
		firstFull = start.AddDate(0, 0, 1)
	}
	end := today.AddDate(0, 0, -1)
	if firstFull.After(end) {
		return waitingForDays
	}
	data, err := fetch(start, end)
	if err != nil {
		return err
	}
	days, extra, err := parseBreakdown(data, start, end)
	if err != nil {
		return err
	}

	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var recognized decimal.Decimal
	err = tx.QueryRowContext(ctx, `SELECT recognized FROM sharepatch_external
 WHERE account_id=$1 AND enabled AND window_cycle=$2 FOR UPDATE`, id, cycle).Scan(&recognized)
	if err != nil {
		return err
	}
	rows, err := tx.QueryContext(ctx, externalCharges+`
 SELECT day::text,usd FROM charges WHERE day BETWEEN $2 AND $3 AND usd>0
 AND NOT EXISTS (SELECT FROM mismatch)`, id, firstFull.Format(time.DateOnly), end.Format(time.DateOnly))
	if err != nil {
		return err
	}
	defer rows.Close()
	usd, cli := decimal.Zero, decimal.Zero
	for rows.Next() {
		var day string
		var cost decimal.Decimal
		if err := rows.Scan(&day, &cost); err != nil {
			return err
		}
		if !days[day].IsPositive() {
			return unmatchedUsage
		}
		usd = usd.Add(cost)
		cli = cli.Add(days[day])
	}
	if err := rows.Err(); err != nil {
		return err
	}
	if !cli.IsPositive() {
		return unmatchedUsage
	}
	quote := usd.Mul(extra).DivRound(cli, 8).Sub(recognized)
	_, err = tx.ExecContext(ctx, `UPDATE sharepatch_external SET failed=false,synced_at=clock_timestamp(),
 through_day=$2,quote_reason='',quote=$3,quoted_at=clock_timestamp(),quote_cli=NULL,quote_usd=NULL WHERE account_id=$1`, id, end.Format(time.DateOnly), quote)
	if err != nil {
		return err
	}
	return tx.Commit()
}
