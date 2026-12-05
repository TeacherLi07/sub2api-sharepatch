package service

import (
	"context"
	"encoding/json"
	"sync/atomic"
	"testing"
	"time"
)

func TestSharepatchUsageSnapshotWithoutRefreshDependenciesDoesNotMutateAccounts(t *testing.T) {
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

// This repository blocks a refresh so another member can join the same flight.
type sharepatchRefreshRepo struct {
	AccountRepository
	account *Account
	entered chan struct{}
	release chan struct{}
	reads   atomic.Int32
}

func (r *sharepatchRefreshRepo) GetByID(ctx context.Context, id int64) (*Account, error) {
	r.reads.Add(1)
	if r.entered != nil {
		select {
		case r.entered <- struct{}{}:
		default:
		}
		select {
		case <-r.release:
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
	copy := *r.account
	return &copy, nil
}

func TestSharepatchCodexFreshSamplingSkipsProbeEvenWhenRateLimited(t *testing.T) {
	account := &Account{ID: 701, Platform: PlatformOpenAI, Type: AccountTypeOAuth,
		Extra: map[string]any{"codex_usage_updated_at": time.Now().UTC().Format(time.RFC3339),
			"codex_5h_used_percent": 35.0, "codex_7d_used_percent": 60.0}}
	until := time.Now().Add(time.Hour)
	account.RateLimitResetAt = &until
	repo := &sharepatchRefreshRepo{account: account}
	svc := &AccountUsageService{accountRepo: repo, cache: NewUsageCache()}
	usage, err := svc.SharepatchUsageSnapshot(context.Background(), account)
	if err != nil || usage.FiveHour.Utilization != 35 || repo.reads.Load() != 0 {
		t.Fatalf("fresh sampling must bypass refresh: %+v, %v, reads=%d", usage, err, repo.reads.Load())
	}
}

func TestSharepatchCodexFailedProbeUsesUpstreamCooldown(t *testing.T) {
	// No credentials: the upstream probe fails locally, without contacting any service.
	account := &Account{ID: 702, Platform: PlatformOpenAI, Type: AccountTypeOAuth}
	repo := &sharepatchRefreshRepo{account: account}
	svc := &AccountUsageService{accountRepo: repo, cache: NewUsageCache()}
	first, err := svc.SharepatchUsageSnapshot(context.Background(), account)
	if err != nil || first.Error == "" {
		t.Fatalf("expected failed probe: %+v, %v", first, err)
	}
	attempted, ok := svc.cache.openAIProbeCache.Load(account.ID)
	if !ok {
		t.Fatal("failed attempt did not start upstream cooldown")
	}
	for i := 0; i < 3; i++ {
		if _, err := svc.SharepatchUsageSnapshot(context.Background(), account); err != nil {
			t.Fatal(err)
		}
	}
	after, _ := svc.cache.openAIProbeCache.Load(account.ID)
	if after != attempted {
		t.Fatal("member refresh bypassed upstream cooldown")
	}
}

func TestSharepatchCodexMembersShareFlightAndCancelIndependently(t *testing.T) {
	account := &Account{ID: 703, Platform: PlatformOpenAI, Type: AccountTypeOAuth}
	repo := &sharepatchRefreshRepo{account: account, entered: make(chan struct{}, 2), release: make(chan struct{})}
	svc := &AccountUsageService{accountRepo: repo, cache: NewUsageCache()}
	finished := make(chan struct{})
	go func() { defer close(finished); _, _ = svc.SharepatchUsageSnapshot(context.Background(), account) }()
	select {
	case <-repo.entered:
	case <-time.After(time.Second):
		t.Fatal("refresh did not start")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	_, _ = svc.SharepatchUsageSnapshot(ctx, account)
	reads := repo.reads.Load()
	close(repo.release)
	select {
	case <-finished:
	case <-time.After(time.Second):
		t.Fatal("refresh did not finish")
	}
	if reads != 1 {
		t.Fatalf("members started %d refreshes, want 1", reads)
	}
}

func TestSharepatchQuotaReadMarkerSurvivesPersistenceContext(t *testing.T) {
	ctx := context.WithValue(context.Background(), sharepatchQuotaReadKey{}, true)
	if !sharepatchQuotaReadOnly(context.WithoutCancel(ctx)) || sharepatchQuotaReadOnly(context.Background()) {
		t.Fatal("quota read marker must suppress reset notifications only for member reads")
	}
}

func TestSharepatchCodexRefreshRechecksLatestDatabaseSampling(t *testing.T) {
	stale := &Account{ID: 704, Platform: PlatformOpenAI, Type: AccountTypeOAuth}
	latest := *stale
	latest.Extra = map[string]any{"codex_usage_updated_at": time.Now().UTC().Format(time.RFC3339),
		"codex_5h_used_percent": 42.0, "codex_7d_used_percent": 61.0}
	repo := &sharepatchRefreshRepo{account: &latest}
	svc := &AccountUsageService{accountRepo: repo, cache: NewUsageCache()}
	usage, err := svc.SharepatchUsageSnapshot(context.Background(), stale)
	if err != nil || usage.FiveHour == nil || usage.FiveHour.Utilization != 42 {
		t.Fatalf("did not return latest database sampling: %+v, %v", usage, err)
	}
	if _, attempted := svc.cache.openAIProbeCache.Load(stale.ID); attempted {
		t.Fatal("fresh database sampling must not trigger a probe")
	}
}

func TestSharepatchCodexExpiredPageBudgetDoesNotStartProbe(t *testing.T) {
	account := &Account{ID: 705, Platform: PlatformOpenAI, Type: AccountTypeOAuth}
	repo := &sharepatchRefreshRepo{account: account}
	svc := &AccountUsageService{accountRepo: repo, cache: NewUsageCache()}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, _ = svc.SharepatchUsageSnapshot(ctx, account)
	if repo.reads.Load() != 0 {
		t.Fatal("expired page budget started a refresh")
	}
}

func TestSharepatchCodexPersistenceDoesNotNotifyAutoReset(t *testing.T) {
	notifier := &OpenAIQuotaAutoResetService{ctx: context.Background(), queue: make(chan int64, 8)}
	setOpenAIAutoResetNotifier(notifier)
	t.Cleanup(func() { clearOpenAIAutoResetNotifier(notifier) })
	repo := &accountUsageCodexProbeRepo{updateExtraCh: make(chan map[string]any, 2)}
	svc := &AccountUsageService{accountRepo: repo}
	ctx := context.WithValue(context.Background(), sharepatchQuotaReadKey{}, true)
	svc.persistOpenAICodexProbeSnapshotContext(ctx, 706, map[string]any{"codex_5h_used_percent": 35.0})
	select {
	case <-repo.updateExtraCh:
	case <-time.After(time.Second):
		t.Fatal("member sampling was not persisted")
	}
	select {
	case id := <-notifier.queue:
		t.Fatalf("member quota read notified auto reset for %d", id)
	case <-time.After(50 * time.Millisecond):
	}
	// Ordinary management persistence keeps the upstream notification behavior.
	svc.persistOpenAICodexProbeSnapshotContext(context.Background(), 707, map[string]any{"codex_5h_used_percent": 36.0})
	select {
	case id := <-notifier.queue:
		if id != 707 {
			t.Fatalf("unexpected notification for %d", id)
		}
	case <-time.After(time.Second):
		t.Fatal("management notification was suppressed")
	}
}
