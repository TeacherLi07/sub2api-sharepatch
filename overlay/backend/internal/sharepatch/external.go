package sharepatch

import (
	"context"
	"database/sql"
	"errors"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/pkg/response"
	"github.com/gin-gonic/gin"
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
 INSERT INTO sharepatch_external(account_id,workspace,enabled,window_cycle,since_day)
 SELECT a.id,trim(a.credentials->>'chatgpt_account_id'),true,c.id,(c.starts_at AT TIME ZONE 'UTC')::date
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
		rows, err := h.store.db.QueryContext(ctx, `SELECT e.account_id,e.workspace
 FROM sharepatch_external e JOIN accounts a ON a.id=e.account_id JOIN sharepatch_account_pools p ON p.account_id=e.account_id
 WHERE enabled AND a.deleted_at IS NULL AND ($1::bigint=0 OR p.pool_id=$1) ORDER BY synced_at NULLS FIRST`, pool)
		if err != nil {
			sharepatchLogger.Warn("external sync query failed")
			return
		}
		type task struct {
			id        int64
			workspace string
		}
		var tasks []task
		for rows.Next() {
			var t task
			if rows.Scan(&t.id, &t.workspace) == nil {
				tasks = append(tasks, t)
			}
		}
		rows.Close()
		for _, t := range tasks {
			err := h.store.collect(ctx, auth, t.id, t.workspace)
			if err != nil {
				mark, stop := context.WithTimeout(context.WithoutCancel(ctx), 2*time.Second)
				h.store.markExternalFailure(mark, t.id, err)
				stop()
				if ctx.Err() != nil {
					return
				}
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

// Never expose upstream errors, which can include connection details.
func (s *Store) markExternalFailure(ctx context.Context, id int64, err error) {
	reason := "同步失败"
	for _, known := range []error{invalidBreakdown, unmatchedUsage, waitingForDays} {
		if errors.Is(err, known) {
			reason = known.Error()
			break
		}
	}
	if _, err := s.db.ExecContext(ctx, "UPDATE sharepatch_external SET failed=true, quote_reason=$2 WHERE account_id=$1 AND enabled", id, reason); err != nil {
		sharepatchLogger.Warn("external sync failure status update failed")
	}
}

var invalidBreakdown = errors.New("上游分客户端用量数据不完整或异常")
var unmatchedUsage = errors.New("本地扣费与 CLI 用量暂时无法核对")
var waitingForDays = errors.New("等待完整 UTC 日用量")

type fetchUsage func(start, end time.Time) ([]byte, error)

func breakdownURL(start, end time.Time) string {
	return "https://chatgpt.com/backend-api/wham/usage/daily-token-usage-breakdown?group_by=day&start_date=" + start.Format(time.DateOnly) + "&end_date=" + end.Format(time.DateOnly)
}

func (s *Store) collect(ctx context.Context, auth ExternalAuth, id int64, workspace string) error {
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
			return errors.New("invalid proxy URL")
		}
		transport.Proxy = http.ProxyURL(u)
	}
	client := http.Client{Transport: transport, Timeout: 20 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	fetch := func(start, end time.Time) ([]byte, error) {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, breakdownURL(start, end), nil)
		if err != nil {
			return nil, err
		}
		req.Header.Set("Authorization", "Bearer "+token)
		req.Header.Set("ChatGPT-Account-Id", workspace)
		req.Header.Set("Accept", "application/json")
		res, err := client.Do(req)
		if err != nil {
			return nil, err
		}
		defer res.Body.Close()
		if res.StatusCode != http.StatusOK {
			return nil, errors.New("usage request failed")
		}
		return io.ReadAll(io.LimitReader(res.Body, 8<<20))
	}
	return s.syncBreakdown(ctx, id, time.Now().UTC().Truncate(24*time.Hour), fetch)
}
