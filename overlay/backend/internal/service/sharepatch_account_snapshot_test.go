package service

import (
	"context"
	"encoding/json"
	"testing"
	"time"
)

func TestSharepatchUsageSnapshotDoesNotProbeOrMutateAccounts(t *testing.T) {
	// All network clients and repositories are intentionally absent. Even stale
	// observations must be usable without any active-probe dependency.
	usageService := &AccountUsageService{}
	observed := time.Now().Add(-24 * time.Hour).UTC().Format(time.RFC3339)
	reset := time.Now().Add(time.Hour).UTC().Format(time.RFC3339)
	account := &Account{ID: 7, Platform: PlatformOpenAI, Type: AccountTypeOAuth, Status: "error", ErrorMessage: "reauth required", Extra: map[string]any{
		"codex_usage_updated_at": observed,
		"codex_5h_used_percent":  35.0, "codex_5h_reset_at": reset,
		"codex_7d_used_percent": 60.0, "codex_7d_reset_at": reset,
	}}
	before, _ := json.Marshal(account)
	usage, err := usageService.SharepatchUsageSnapshot(context.Background(), account)
	if err != nil || usage == nil || usage.FiveHour == nil || usage.FiveHour.Utilization != 35 || usage.SevenDay.Utilization != 60 || usage.UpdatedAt == nil || usage.UpdatedAt.Format(time.RFC3339) != observed {
		t.Fatalf("snapshot: %+v, err=%v", usage, err)
	}
	after, _ := json.Marshal(account)
	if string(before) != string(after) {
		t.Fatal("read-only snapshot changed account state")
	}
	account.Extra = nil
	usage, err = usageService.SharepatchUsageSnapshot(context.Background(), account)
	if err != nil || usage.FiveHour != nil || usage.SevenDay != nil {
		t.Fatalf("missing observations must remain unknown: %+v, err=%v", usage, err)
	}
}

func TestSharepatchAnthropicSnapshotRetainsPassiveWindowsWithoutProbing(t *testing.T) {
	reset := time.Now().Add(time.Hour)
	account := &Account{ID: 8, Platform: PlatformAnthropic, Type: AccountTypeOAuth, SessionWindowEnd: &reset, Extra: map[string]any{
		"session_window_utilization":   0.4,
		"passive_usage_7d_utilization": 0.7, "passive_usage_7d_reset": float64(reset.Unix()),
	}}
	usage, err := (&AccountUsageService{}).SharepatchUsageSnapshot(context.Background(), account)
	if err != nil || usage.FiveHour.Utilization != 40 || usage.SevenDay.Utilization != 70 {
		t.Fatalf("passive windows: %+v, err=%v", usage, err)
	}
}
