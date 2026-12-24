package sharepatch

import (
	"strings"
	"testing"
	"time"
)

func TestBreakdownURL(t *testing.T) {
	start := time.Date(2026, 11, 25, 0, 0, 0, 0, time.UTC)
	want := "https://chatgpt.com/backend-api/wham/usage/daily-token-usage-breakdown?group_by=day&start_date=2026-11-25&end_date=2026-12-23"
	if got := breakdownURL(start, start.AddDate(0, 0, 28)); got != want {
		t.Fatal(got)
	}
}

func TestParseBreakdown(t *testing.T) {
	start := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	end := start.AddDate(0, 0, 1)
	const data = `{"units":"percent","group_by":"day","data":[
 {"date":"2026-01-01","product_surface_usage_values":{"cli":80,"work_web":15,"new_client":5},"models":[{"credits":100}]},
 {"date":"2026-01-02","product_surface_usage_values":{"cli":0,"work_mobile":0.012345678901},"models":[{"credits":0.01234567890100001}]}]}`
	cli, extra, err := parseBreakdown([]byte(data), start, end)
	if err != nil || cli["2026-01-01"].String() != "80" || extra.String() != "20.012345678901" {
		t.Fatal(cli, extra, err)
	}
	for from, to := range map[string]string{
		"percent": "credit", "2026-01-02": "2026-01-01", "2026-01-01": "2025-12-31",
		`"cli":80`: `"cli":null`, `"cli":0`: `"other":0`, `"credits":100`: `"credits":90`,
		`"work_web":15`: `"work_web":-15`, `"new_client":5`: `"new_client":null`,
	} {
		if _, _, err := parseBreakdown([]byte(strings.Replace(data, from, to, 1)), start, end); err == nil {
			t.Fatal("accepted", to)
		}
	}
	if _, _, err := parseBreakdown([]byte(data), start, end.AddDate(0, 0, 1)); err == nil {
		t.Fatal("accepted partial period")
	}
}
