package service

import (
	"context"
	"fmt"
	"time"

	"golang.org/x/sync/singleflight"
)

// SharepatchUsageSnapshot prefers stored observations. Codex may refresh through
// the upstream non-forced path; other platforms remain passive. The context marker
// prevents quota-reset notifications from a member's quota read.
func (s *AccountUsageService) SharepatchUsageSnapshot(ctx context.Context, account *Account) (*UsageInfo, error) {
	if err := scopedAccountAccess(ctx, s.accountRepo, account, "accounts.usage.read", false); err != nil {
		return nil, err
	}
	if account == nil {
		return nil, nil
	}
	switch {
	case account.IsOpenAIOAuth():
		usage := &UsageInfo{Source: "passive"}
		applyExtraToUsage(usage, account.Extra, time.Now())
		// Fresh observations never probe, even if the account is rate-limited.
		// No cache/repository means this service cannot safely refresh/persist.
		if ctx.Err() != nil || s.cache == nil || s.accountRepo == nil ||
			(usage.FiveHour != nil && usage.SevenDay != nil && usage.UpdatedAt != nil && time.Since(*usage.UpdatedAt) < openAIProbeCacheTTL) ||
			!shouldRefreshOpenAICodexSnapshot(account, usage, time.Now()) {
			return usage, nil
		}
		result := sharepatchCodexRefreshes.DoChan(fmt.Sprintf("%p:%d", s, account.ID), func() (any, error) {
			// Decouple one browser disconnect from other members awaiting this read.
			refreshCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 15*time.Second)
			defer cancel()
			refreshCtx = context.WithValue(refreshCtx, sharepatchQuotaReadKey{}, true)
			// Re-read after joining the flight, including any newly persisted sampling.
			current, err := s.accountRepo.GetByID(refreshCtx, account.ID)
			if err != nil {
				return nil, err
			}
			latest := &UsageInfo{Source: "passive"}
			applyExtraToUsage(latest, current.Extra, time.Now())
			if latest.FiveHour != nil && latest.SevenDay != nil && latest.UpdatedAt != nil && time.Since(*latest.UpdatedAt) < openAIProbeCacheTTL {
				return latest, nil
			}
			return s.getOpenAIUsage(refreshCtx, current, false)
		})
		select {
		case <-ctx.Done():
			usage.Error = "Quota refresh timed out; displaying the last observation"
			return usage, nil
		case result := <-result:
			if result.Err != nil {
				usage.Error = "Quota refresh unavailable; displaying the last observation"
				return usage, nil
			}
			return result.Val.(*UsageInfo), nil
		}
	case account.IsAnthropicOAuthOrSetupToken():
		usage := s.estimateSetupTokenUsage(account)
		usage.Source = "passive"
		if account.SessionWindowEnd == nil {
			usage.FiveHour = nil
		}
		usage.SevenDay = buildPassiveUsageWindow(account.Extra, "passive_usage_7d_utilization", "passive_usage_7d_reset")
		usage.SevenDayFable = buildPassiveUsageWindow(account.Extra, "passive_usage_7d_oi_utilization", "passive_usage_7d_oi_reset")
		if raw, ok := account.Extra["passive_usage_sampled_at"].(string); ok {
			if observed, err := time.Parse(time.RFC3339, raw); err == nil {
				usage.UpdatedAt = &observed
			}
		}
		return usage, nil
	case account.Platform == PlatformGemini:
		// This method aggregates local logs using configured quota limits.
		return s.getGeminiUsage(ctx, account)
	case account.Platform == PlatformGrok && s.grokQuotaFetcher != nil:
		return s.grokQuotaFetcher.BuildUsageInfo(account), nil
	case account.Platform == PlatformAntigravity && s.cache != nil:
		if value, ok := s.cache.antigravityCache.Load(account.ID); ok {
			if cached, ok := value.(*antigravityUsageCache); ok && cached.usageInfo != nil {
				// The DTO consumer copies only utilization and reset timestamps.
				return cached.usageInfo, nil
			}
		}
	}
	return nil, nil
}

// Flights are scoped to the service instance and account, shared by all members.
// Upstream's openAIProbeCache supplies the cooldown, including failed attempts.
var sharepatchCodexRefreshes singleflight.Group

type sharepatchQuotaReadKey struct{}

func sharepatchQuotaReadOnly(ctx context.Context) bool {
	readOnly, _ := ctx.Value(sharepatchQuotaReadKey{}).(bool)
	return readOnly
}
