package sharepatch

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/pkg/response"
	"github.com/gin-gonic/gin"
	"github.com/shopspring/decimal"
)

func (h *Handler) SetExternal(c *gin.Context) {
	id, err := strconv.ParseInt(c.Param("id"), 10, 64)
	var body struct {
		Enabled *bool `json:"enabled"`
	}
	if err != nil || c.ShouldBindJSON(&body) != nil || body.Enabled == nil {
		response.Error(c, 400, "invalid setting")
		return
	}
	ctx := c.Request.Context()
	if *body.Enabled {
		var result sql.Result
		result, err = h.store.db.ExecContext(ctx, `
 INSERT INTO sharepatch_external(account_id,workspace,enabled,since_day)
 SELECT a.id,trim(a.credentials->>'chatgpt_account_id'),true,(c.starts_at AT TIME ZONE 'UTC')::date
 FROM accounts a JOIN sharepatch_account_pools p ON p.account_id=a.id
 JOIN sharepatch_cycles c ON c.pool_id=p.pool_id AND c.status='current'
 WHERE a.id=$1 AND a.deleted_at IS NULL AND a.platform='openai' AND a.type='oauth'
 AND trim(a.credentials->>'chatgpt_account_id')<>''
 ON CONFLICT(account_id) DO UPDATE SET enabled=true WHERE sharepatch_external.workspace=excluded.workspace`, id)
		if err == nil {
			if n, _ := result.RowsAffected(); n != 1 {
				err = errors.New("invalid workspace")
			}
		}
	} else {
		_, err = h.store.db.ExecContext(ctx, "UPDATE sharepatch_external SET enabled=false WHERE account_id=$1", id)
	}
	if err != nil {
		response.Error(c, 409, "cannot configure workspace")
		return
	}
	response.Success(c, gin.H{"enabled": *body.Enabled})
	if *body.Enabled && h.syncExternal != nil {
		go h.syncExternal(context.Background(), 0)
	}
}

type ExternalAuth func(context.Context, int64, string) (token, proxy string, err error)

func (h *Handler) StartExternal(auth ExternalAuth) {
	busy := make(chan struct{}, 1)
	h.syncExternal = func(parent context.Context, pool int64) {
		select {
		case busy <- struct{}{}:
			defer func() { <-busy }()
		default:
			return
		}
		ctx, cancel := context.WithTimeout(parent, 10*time.Minute)
		defer cancel()
		rows, err := h.store.db.QueryContext(ctx, `SELECT e.account_id,e.workspace,
 greatest(since_day,coalesce(least(through_day+1,(now() AT TIME ZONE 'UTC')::date-59),since_day))
 FROM sharepatch_external e JOIN accounts a ON a.id=e.account_id JOIN sharepatch_account_pools p ON p.account_id=e.account_id
 WHERE enabled AND a.deleted_at IS NULL AND ($1::bigint=0 OR p.pool_id=$1) ORDER BY synced_at NULLS FIRST`, pool)
		if err != nil {
			sharepatchLogger.Warn("external sync query failed")
			return
		}
		type task struct {
			id        int64
			workspace string
			start     time.Time
		}
		var tasks []task
		for rows.Next() {
			var t task
			if rows.Scan(&t.id, &t.workspace, &t.start) == nil {
				tasks = append(tasks, t)
			}
		}
		rows.Close()
		for _, t := range tasks {
			err := h.store.collect(ctx, auth, t.id, t.workspace, t.start)
			if err != nil {
				_, _ = h.store.db.ExecContext(ctx, "UPDATE sharepatch_external SET failed=true WHERE account_id=$1", t.id)
			}
		}
	}
	go func() {
		ticker := time.NewTicker(2 * time.Hour)
		defer ticker.Stop()
		for {
			h.syncExternal(context.Background(), 0)
			<-ticker.C
		}
	}()
}

type creditDay struct {
	Date   string `json:"date"`
	Totals struct {
		Credits *decimal.Decimal `json:"credits"`
	} `json:"totals"`
	Clients []struct {
		ID      string           `json:"client_id"`
		Credits *decimal.Decimal `json:"credits"`
	} `json:"clients"`
}

var invalidCredits = errors.New("invalid daily credits")

func (d creditDay) amounts() (decimal.Decimal, decimal.Decimal, error) {
	var cli, sum decimal.Decimal
	if d.Totals.Credits == nil || d.Totals.Credits.IsNegative() {
		return cli, sum, invalidCredits
	}
	for _, v := range d.Clients {
		if v.Credits == nil || v.Credits.IsNegative() || v.ID == "" {
			return cli, sum, invalidCredits
		}
		sum = sum.Add(*v.Credits)
		if v.ID == "CODEX_CLI" {
			cli = cli.Add(*v.Credits)
		}
	}
	if sum.Sub(*d.Totals.Credits).Abs().GreaterThan(decimal.New(1, -8)) {
		return cli, sum, invalidCredits
	}
	return cli, decimal.Max(decimal.Zero, d.Totals.Credits.Sub(cli).Round(10)), nil
}

func (s *Store) collect(ctx context.Context, auth ExternalAuth, id int64, workspace string, start time.Time) error {
	token, proxy, err := auth(ctx, id, workspace)
	if err != nil {
		return err
	}
	base, ok := http.DefaultTransport.(*http.Transport)
	if !ok {
		return errors.New("unsupported default transport")
	}
	transport := base.Clone()
	defer transport.CloseIdleConnections()
	if proxy != "" {
		u, err := url.Parse(proxy)
		if err != nil || u.Host == "" {
			return invalidCredits
		}
		transport.Proxy = http.ProxyURL(u)
	}
	client := http.Client{Transport: transport, Timeout: 20 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	today := time.Now().UTC().Truncate(24 * time.Hour)
	for !start.After(today) {
		end := start.AddDate(0, 0, 59)
		if end.After(today) {
			end = today
		}
		endpoint := "https://chatgpt.com/backend-api/wham/analytics/daily-workspace-usage-counts?group_by=day&workspace_user=true&start_date=" + start.Format(time.DateOnly) + "&end_date=" + end.Format(time.DateOnly)
		req, err := http.NewRequestWithContext(ctx, "GET", endpoint, nil)
		if err != nil {
			return err
		}
		req.Header.Set("Authorization", "Bearer "+token)
		req.Header.Set("ChatGPT-Account-Id", workspace)
		req.Header.Set("Accept", "application/json")
		res, err := client.Do(req)
		if err != nil {
			return err
		}
		data, err := io.ReadAll(io.LimitReader(res.Body, 8<<20))
		res.Body.Close()
		if err != nil || res.StatusCode != 200 {
			return invalidCredits
		}
		if err = s.saveDays(ctx, id, start, end, data); err != nil {
			return err
		}
		start = end.AddDate(0, 0, 1)
	}
	return nil
}

func (s *Store) saveDays(ctx context.Context, id int64, start, end time.Time, data []byte) error {
	var payload struct {
		Unit  string      `json:"balance_unit"`
		Group string      `json:"group_by"`
		Data  []creditDay `json:"data"`
	}
	if json.Unmarshal(data, &payload) != nil || payload.Unit != "credit" || payload.Group != "day" || payload.Data == nil {
		return invalidCredits
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err = tx.QueryRowContext(ctx, "UPDATE sharepatch_external SET through_day=greatest(through_day,$2), synced_at=clock_timestamp(), failed=false WHERE account_id=$1 AND enabled RETURNING account_id", id, end.Format(time.DateOnly)).Scan(&id); err != nil {
		return err
	}
	seen := map[string]bool{}
	for _, d := range payload.Data {
		day, err := time.Parse(time.DateOnly, d.Date)
		if err != nil || day.Before(start) || day.After(end) || seen[d.Date] {
			return invalidCredits
		}
		seen[d.Date] = true
		cli, extra, err := d.amounts()
		if err != nil {
			return err
		}
		_, err = tx.ExecContext(ctx, `INSERT INTO sharepatch_external_days(account_id,day,cli,extra) VALUES($1,$2,$3,$4)
 ON CONFLICT(account_id,day) DO UPDATE SET cli=excluded.cli,extra=excluded.extra`, id, d.Date, cli, extra)
		if err != nil {
			return err
		}
	}
	return tx.Commit()
}

// Settlement locks the configuration before reading. Collectors lock their
// configuration row before replacing any observation, so the snapshot cannot
// change between conversion and advancing the daily cursors.
func applyExternal(ctx context.Context, q queryer, cycle int64, users []userUsage, settle *sql.Tx) error {
	if settle != nil {
		if _, err := settle.ExecContext(ctx, "LOCK TABLE sharepatch_external IN SHARE ROW EXCLUSIVE MODE"); err != nil {
			return err
		}
	}
	rows, err := q.QueryContext(ctx, `
 SELECT e.account_id,e.carry,
 (SELECT CASE WHEN bool_and(observed.cli > observed.settled_cli AND observed.day IS NOT NULL)
              THEN sum(c.usd_amount) END
  FROM sharepatch_usage_charges c
  LEFT JOIN sharepatch_external_days observed ON observed.account_id=c.account_id
    AND observed.day=(c.created_at AT TIME ZONE 'UTC')::date
  WHERE c.account_id=e.account_id AND c.cycle_id=$1),
 sum(d.cli-d.settled_cli) FILTER(WHERE d.day >= (b.starts_at AT TIME ZONE 'UTC')::date),
 sum(d.extra-d.settled_extra)
 FROM sharepatch_cycles b JOIN sharepatch_account_pools p ON b.pool_id=p.pool_id
 JOIN sharepatch_external e ON e.account_id=p.account_id AND e.enabled
 LEFT JOIN sharepatch_external_days d ON d.account_id=e.account_id
 WHERE b.id=$1 GROUP BY e.account_id ORDER BY sum(d.extra-d.settled_extra) DESC,e.account_id`, cycle)
	if err != nil {
		return err
	}
	type entry struct {
		id              int64
		carry           decimal.Decimal
		extra, usd, cli decimal.NullDecimal
	}
	var entries []entry
	for rows.Next() {
		var v entry
		if err = rows.Scan(&v.id, &v.carry, &v.usd, &v.cli, &v.extra); err != nil {
			rows.Close()
			return err
		}
		entries = append(entries, v)
	}
	rows.Close()
	if rows.Err() != nil || len(entries) == 0 {
		return rows.Err()
	}
	var admin int64
	err = q.QueryRowContext(ctx, `SELECT id FROM users WHERE role='admin' AND status='active' AND deleted_at IS NULL ORDER BY id LIMIT 1`).Scan(&admin)
	if errors.Is(err, sql.ErrNoRows) {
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
		for _, v := range entries {
			if !v.extra.Valid {
				// Enabled but no daily observations yet. Leave settlement cursors untouched.
				u.ExternalStatus = "pending"
				continue
			}
			delta := v.carry
			convertible := v.usd.Valid && v.cli.Valid && v.usd.Decimal.IsPositive() && v.cli.Decimal.IsPositive()
			if convertible {
				delta = delta.Add(v.usd.Decimal.Mul(v.extra.Decimal).DivRound(v.cli.Decimal, 8))
			} else {
				u.ExternalStatus = "pending"
			}
			if !convertible && delta.IsZero() {
				continue
			}
			next := total.Add(delta)
			total = decimal.Max(decimal.Zero, next)
			if settle != nil {
				if _, err = settle.ExecContext(ctx, "UPDATE sharepatch_external SET carry=$2 WHERE account_id=$1", v.id, next.Sub(total)); err != nil {
					return err
				}
				if !convertible {
					continue
				}
				if _, err = settle.ExecContext(ctx, `UPDATE sharepatch_external_days SET settled_extra=extra,settled_cli=cli WHERE account_id=$1 AND (settled_extra<>extra OR settled_cli<>cli)`, v.id); err != nil {
					return err
				}
			}
		}
		u.USDUsage = total.StringFixed(8)
		u.External = total.Sub(local).StringFixed(8)
	}
	return nil
}
