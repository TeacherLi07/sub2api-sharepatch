package admin

import (
	"context"
	"errors"
	"net/http"
	"sort"
	"sync"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/handler/dto"
	"github.com/Wei-Shaw/sub2api/internal/pkg/response"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/Wei-Shaw/sub2api/internal/sharepatch"
	"github.com/gin-gonic/gin"
)

// These DTOs deliberately contain no credentials, extra maps, proxy details,
// error messages, or upstream validation links, even for administrators.
type sharepatchCapacity struct {
	Label    string   `json:"label"`
	Current  *float64 `json:"current"`
	Limit    float64  `json:"limit"`
	Currency bool     `json:"currency"`
}

type sharepatchWindow struct {
	Label       string     `json:"label"`
	Utilization float64    `json:"utilization"`
	Unknown     bool       `json:"unknown"`
	ResetsAt    *time.Time `json:"resets_at"`
}

type sharepatchAccountPool struct {
	ID   int64  `json:"id"`
	Name string `json:"name"`
}

type sharepatchAccount struct {
	External         *sharepatch.ExternalStatus `json:"external,omitempty"`
	ID               int64                      `json:"id"`
	Name             string                     `json:"name"`
	Pool             *sharepatchAccountPool     `json:"pool"`
	Capacities       []sharepatchCapacity       `json:"capacities"`
	Status           string                     `json:"status"`
	ResumesAt        *time.Time                 `json:"resumes_at"`
	Windows          []sharepatchWindow         `json:"windows"`
	UsageUnavailable bool                       `json:"usage_unavailable"`
	UsageUpdatedAt   *time.Time                 `json:"usage_updated_at"`
	LastUsedAt       *time.Time                 `json:"last_used_at"`
	Visible          *bool                      `json:"visible,omitempty"`
}

func sharepatchAccountSnapshot(account *service.Account, visible *bool, pool *sharepatchAccountPool) sharepatchAccount {
	row := sharepatchAccount{
		ID: account.ID, Name: account.Name, Pool: pool, Status: account.Status,
		LastUsedAt: account.LastUsedAt, Visible: visible,
		Capacities: []sharepatchCapacity{}, Windows: []sharepatchWindow{},
	}
	now := time.Now()
	// Preserve terminal/disabled states before temporary scheduling conditions.
	if account.Status == "active" {
		switch {
		case account.AutoPauseOnExpired && account.ExpiresAt != nil && account.ExpiresAt.Before(now):
			row.Status = "expired"
		case account.RateLimitResetAt != nil && account.RateLimitResetAt.After(now):
			row.Status, row.ResumesAt = "rate_limited", account.RateLimitResetAt
		case account.OverloadUntil != nil && account.OverloadUntil.After(now):
			row.Status, row.ResumesAt = "overloaded", account.OverloadUntil
		case account.TempUnschedulableUntil != nil && account.TempUnschedulableUntil.After(now):
			row.Status, row.ResumesAt = "temporarily_unavailable", account.TempUnschedulableUntil
		case !account.Schedulable:
			row.Status = "unschedulable"
		}
	}
	// Reuse upstream quota extraction, including expired daily/weekly periods,
	// while copying only the numeric fields needed by this overview.
	config := dto.AccountFromService(account)
	add := func(label string, used, limit *float64) {
		if limit != nil && *limit > 0 {
			row.Capacities = append(row.Capacities, sharepatchCapacity{Label: label, Current: used, Limit: *limit, Currency: true})
		}
	}
	row.Capacities = append(row.Capacities, sharepatchCapacity{Label: "并发", Limit: float64(account.Concurrency)})
	add("日额度", config.QuotaDailyUsed, config.QuotaDailyLimit)
	add("周额度", config.QuotaWeeklyUsed, config.QuotaWeeklyLimit)
	add("总额度", config.QuotaUsed, config.QuotaLimit)
	if account.IsAnthropicOAuthOrSetupToken() {
		add("5h 费用", nil, config.WindowCostLimit)
		if config.MaxSessions != nil {
			row.Capacities = append(row.Capacities, sharepatchCapacity{Label: "会话", Limit: float64(*config.MaxSessions)})
		}
		if config.BaseRPM != nil {
			row.Capacities = append(row.Capacities, sharepatchCapacity{Label: "RPM", Limit: float64(*config.BaseRPM)})
		}
	}
	return row
}

func sharepatchUsageWindows(usage *service.UsageInfo) []sharepatchWindow {
	windows := make([]sharepatchWindow, 0)
	if usage == nil {
		return windows
	}
	add := func(label string, progress *service.UsageProgress) {
		if progress != nil {
			windows = append(windows, sharepatchWindow{label, progress.Utilization, progress.UtilizationUnknown, progress.ResetsAt})
		}
	}
	add("5h", usage.FiveHour)
	add("7d", usage.SevenDay)
	add("Sonnet 7d", usage.SevenDaySonnet)
	add("Fable 7d", usage.SevenDayFable)
	add("30d", usage.ThirtyDay)
	add("共享日", usage.GeminiSharedDaily)
	add("Pro 日", usage.GeminiProDaily)
	add("Flash 日", usage.GeminiFlashDaily)
	add("共享 RPM", usage.GeminiSharedMinute)
	add("Pro RPM", usage.GeminiProMinute)
	add("Flash RPM", usage.GeminiFlashMinute)
	for _, group := range usage.AntigravityQuotaGroups {
		if group == nil {
			continue
		}
		for _, window := range group.Windows {
			if window != nil {
				windows = append(windows, sharepatchWindow{group.Name + " " + window.Window, window.Utilization, false, window.ResetsAt})
			}
		}
	}
	if len(usage.AntigravityQuotaGroups) == 0 {
		keys := make([]string, 0, len(usage.AntigravityQuota))
		for key := range usage.AntigravityQuota {
			keys = append(keys, key)
		}
		sort.Strings(keys)
		for _, key := range keys {
			quota := usage.AntigravityQuota[key]
			if quota == nil {
				continue
			}
			var reset *time.Time
			if parsed, err := time.Parse(time.RFC3339, quota.ResetTime); err == nil {
				reset = &parsed
			}
			windows = append(windows, sharepatchWindow{key, float64(quota.Utilization), false, reset})
		}
	}
	return windows
}

// SharepatchAccounts exposes a fixed read-only projection. includeHidden is
// chosen by the route, never by a query parameter supplied by a regular user.
func (h *AccountHandler) SharepatchAccounts(shared *sharepatch.Handler, includeHidden bool) gin.HandlerFunc {
	return func(c *gin.Context) {
		ctx := c.Request.Context()
		page, pageSize := response.ParsePagination(c)
		if pageSize > 20 {
			pageSize = 20
		}
		selected, total, err := shared.AccountPage(ctx, includeHidden, page, pageSize)
		if err != nil {
			response.Error(c, http.StatusInternalServerError, "failed to load account overview")
			return
		}
		ids := make([]int64, 0, len(selected))
		accounts := make([]*service.Account, 0, len(selected))
		external := make(map[int64]*sharepatch.ExternalStatus, len(selected))
		visibility := make(map[int64]bool, len(selected))
		pools := make(map[int64]*sharepatchAccountPool, len(selected))
		for _, item := range selected {
			account, err := h.adminService.GetAccount(ctx, item.ID)
			if errors.Is(err, service.ErrAccountNotFound) {
				continue
			}
			if err != nil {
				response.Error(c, http.StatusInternalServerError, "failed to load account overview")
				return
			}
			ids = append(ids, item.ID)
			accounts = append(accounts, account)
			visibility[item.ID] = item.Visible
			external[item.ID] = &item.External
			if item.Pool != nil {
				pools[item.ID] = &sharepatchAccountPool{ID: item.Pool.ID, Name: item.Pool.Name}
			}
		}
		counts := make(map[int64]int)
		countsAvailable := false
		if h.concurrencyService != nil {
			if current, err := h.concurrencyService.GetAccountConcurrencyBatch(ctx, ids); err == nil && current != nil {
				counts, countsAvailable = current, true
			}
		}
		// Bound both concurrency and total waiting time for stale Codex observations.
		usageCtx, cancelUsage := context.WithTimeout(ctx, 15*time.Second)
		defer cancelUsage()
		usages := make([]*service.UsageInfo, len(accounts))
		jobs := make(chan int, len(accounts))
		for i := range accounts {
			jobs <- i
		}
		close(jobs)
		var workers sync.WaitGroup
		for worker := 0; worker < 4; worker++ {
			workers.Add(1)
			go func() {
				defer workers.Done()
				for i := range jobs {
					if h.accountUsageService != nil {
						usages[i], _ = h.accountUsageService.SharepatchUsageSnapshot(usageCtx, accounts[i])
					}
				}
			}()
		}
		workers.Wait()
		rows := make([]sharepatchAccount, 0, len(accounts))
		for index, account := range accounts {
			var visible *bool
			if includeHidden {
				value := visibility[account.ID]
				visible = &value
			}
			row := sharepatchAccountSnapshot(account, visible, pools[account.ID])
			if includeHidden && (external[account.ID].Enabled || row.Pool != nil && account.Type == "oauth" && account.GetChatGPTAccountID() != "") {
				row.External = external[account.ID]
			}
			for i := range row.Capacities {
				capacity := &row.Capacities[i]
				switch capacity.Label {
				case "并发":
					if countsAvailable {
						value := float64(counts[account.ID])
						capacity.Current = &value
					}
				case "5h 费用":
					if h.accountUsageService != nil {
						if stats, err := h.accountUsageService.GetAccountWindowStats(ctx, account.ID, account.GetCurrentWindowStartTime()); err == nil && stats != nil {
							capacity.Current = &stats.StandardCost
						}
					}
				case "会话":
					if h.sessionLimitCache != nil {
						idle := map[int64]time.Duration{account.ID: time.Duration(account.GetSessionIdleTimeoutMinutes()) * time.Minute}
						if current, err := h.sessionLimitCache.GetActiveSessionCountBatch(ctx, []int64{account.ID}, idle); err == nil {
							value := float64(current[account.ID])
							capacity.Current = &value
						}
					}
				case "RPM":
					if h.rpmCache != nil {
						if current, err := h.rpmCache.GetRPMBatch(ctx, []int64{account.ID}); err == nil {
							value := float64(current[account.ID])
							capacity.Current = &value
						}
					}
				}
			}
			usage := usages[index]
			row.Windows = sharepatchUsageWindows(usage)
			row.UsageUnavailable = usage == nil || usage.Error != "" || len(row.Windows) == 0
			if usage != nil {
				row.UsageUpdatedAt = usage.UpdatedAt
			}
			rows = append(rows, row)
		}
		response.Success(c, gin.H{"items": rows, "total": total, "page": page, "page_size": pageSize})
	}
}
