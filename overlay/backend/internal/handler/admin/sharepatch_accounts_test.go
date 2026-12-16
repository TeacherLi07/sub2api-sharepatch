package admin

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/service"
)

func TestSharepatchAccountProjectionOmitsPrivateData(t *testing.T) {
	reset := time.Now().Add(time.Hour)
	account := &service.Account{
		ID: 12, Name: "shared", Platform: "openai", Type: "oauth", Status: "active", Schedulable: true,
		Credentials:  map[string]any{"access_token": "SECRET_TOKEN"},
		Extra:        map[string]any{"private": "SECRET_EXTRA"},
		ErrorMessage: "SECRET_ERROR", TempUnschedulableReason: "SECRET_REASON",
		Concurrency: 4, RateLimitResetAt: &reset,
	}
	row := sharepatchAccountSnapshot(account, nil, &sharepatchAccountPool{ID: 3, Name: "Claude"})
	row.Windows = sharepatchUsageWindows(&service.UsageInfo{
		FiveHour: &service.UsageProgress{Utilization: 35, ResetsAt: &reset},
		Error:    "SECRET_USAGE", ValidationURL: "SECRET_URL",
	})
	encoded, err := json.Marshal(row)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(encoded), "SECRET") || strings.Contains(string(encoded), "credentials") || strings.Contains(string(encoded), "extra") || strings.Contains(string(encoded), "visible") || !strings.Contains(string(encoded), `"pool":{"id":3,"name":"Claude"}`) {
		t.Fatalf("private fields in overview: %s", encoded)
	}
	if row.Status != "rate_limited" || row.ResumesAt != &reset || len(row.Windows) != 1 || row.Windows[0].Utilization != 35 {
		t.Fatalf("incorrect overview: %+v", row)
	}
	account.Status = "inactive"
	row = sharepatchAccountSnapshot(account, nil, nil)
	if row.Status != "inactive" || row.ResumesAt != nil {
		t.Fatalf("disabled state masked by rate limit: %+v", row)
	}
	if row.Capacities[0].Current != nil {
		t.Fatal("unavailable concurrency must not be represented as zero")
	}
	encoded, err = json.Marshal(row)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(encoded), `"pool":null`) {
		t.Fatalf("unassigned account did not expose null pool: %s", encoded)
	}
}

func TestSharepatchWindowsPreserveUnknownAndDeterministicOrdering(t *testing.T) {
	windows := sharepatchUsageWindows(&service.UsageInfo{
		FiveHour: &service.UsageProgress{UtilizationUnknown: true},
		AntigravityQuota: map[string]*service.AntigravityModelQuota{
			"z-model": {Utilization: 55}, "a-model": {Utilization: 20},
		},
	})
	if len(windows) != 3 || !windows[0].Unknown || windows[1].Label != "a-model" || windows[2].Label != "z-model" {
		t.Fatalf("incorrect windows: %+v", windows)
	}
}
