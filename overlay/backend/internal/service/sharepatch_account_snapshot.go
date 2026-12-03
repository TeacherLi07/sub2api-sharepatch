package service

import (
	"context"
	"time"
)

// SharepatchUsageSnapshot only reads stored observations and local statistics.
// Unlike the management page's active query, it must not probe upstreams, reset
// quota, refresh tokens, or clear account errors when a member views a bill.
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
		return usage, nil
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
