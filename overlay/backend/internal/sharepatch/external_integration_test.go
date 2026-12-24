//go:build integration

package sharepatch

import (
	"errors"
	"fmt"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
)

func TestExternalSettlement(t *testing.T) {
	ctx, db := OpenPostgresTestFixture(t)
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	exec := func(query string, args ...any) { t.Helper(); _, err := db.ExecContext(ctx, query, args...); must(err) }
	exec(`ALTER TABLE users ADD COLUMN role text;
 INSERT INTO users(email,status,role) VALUES('a','active','admin'),('b','active','user');
 ALTER TABLE accounts ADD COLUMN platform text DEFAULT 'openai', ADD COLUMN type text DEFAULT 'oauth', ADD COLUMN credentials jsonb DEFAULT '{"chatgpt_account_id":"test"}';
 INSERT INTO accounts DEFAULT VALUES;
 INSERT INTO accounts DEFAULT VALUES`)
	s, err := NewStore(ctx, db)
	must(err)
	_, err = s.Activate(ctx, time.Now().Add(-time.Hour), 100, true)
	must(err)
	pool, err := s.defaultPoolID(ctx, db)
	must(err)
	today := time.Now().UTC().Truncate(24 * time.Hour)
	h := &Handler{store: s}
	toggle := func(id string, enabled bool, want int) {
		w := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(w)
		c.Params = gin.Params{{Key: "id", Value: id}}
		c.Request = httptest.NewRequest("PUT", "/", strings.NewReader(fmt.Sprintf(`{"enabled":%t}`, enabled)))
		h.SetExternal(c)
		if w.Code != want {
			t.Fatalf("toggle %s: %s", id, w.Body.String())
		}
	}
	charge := func(key string) {
		exec(`INSERT INTO sharepatch_usage_charges(cycle_id,pool_id,user_id,account_id,api_key_id,request_id,usd_amount)
 SELECT id,pool_id,2,1,1,$1,100 FROM sharepatch_cycles WHERE status='current' AND pool_id=$2`, key, pool)
	}
	charge("a")
	preview := func(want string) string {
		var id int64
		must(db.QueryRowContext(ctx, "SELECT id FROM sharepatch_cycles WHERE status='current' AND pool_id=$1", pool).Scan(&id))
		p, err := s.currentPreview(ctx, db, id, "UTC")
		must(err)
		if p.TotalUSD != want {
			t.Fatalf("usage %s want %s", p.TotalUSD, want)
		}
		if p.Lines[1].ExternalStatus != "" {
			t.Fatal("unexpected external status for member")
		}
		return p.Lines[0].ExternalStatus
	}
	if preview("100.00000000") != "" {
		t.Fatal("disabled account")
	}
	toggle("1", true, 200)
	toggle("2", true, 409)
	if preview("100.00000000") != "pending" {
		t.Fatal("waiting for first sync")
	}
	var cycle int64
	must(db.QueryRowContext(ctx, "SELECT window_cycle FROM sharepatch_external").Scan(&cycle))
	// A price saved before the endpoint switch may be displayed, but not
	// silently finalized or added to the first successful breakdown.
	exec(`UPDATE sharepatch_external SET quote=10,quote_cli=50,quote_usd=100,
 quoted_at=now(),synced_at='2026-01-02 03:30:00+08',quote_reason='',through_day=current_date`)
	if preview("110.00000000") != "estimated" {
		t.Fatal("legacy estimate finalized")
	}
	if err := s.syncBreakdown(ctx, 1, today, nil); !errors.Is(err, waitingForDays) {
		t.Fatal(err)
	}
	s.markExternalFailure(ctx, 1, waitingForDays)
	accounts, _, err := h.AccountPage(ctx, true, 1, 20)
	must(err)
	if accounts[0].External.Synced != "2026-01-01T19:30:00Z" || accounts[0].External.Reason != waitingForDays.Error() {
		t.Fatal(accounts)
	}
	toggle("1", false, 200)
	preview("100.00000000")
	toggle("1", true, 200)
	if _, err = s.Settle(ctx, pool, "no-confirm"); err == nil || err.Error() != fmt.Sprintf("EXTERNAL_CONFIRM:%d", cycle) {
		t.Fatal(err)
	}
	opts := externalClose{ConfirmCycle: cycle}
	bill, err := s.settleExternal(ctx, pool, "estimate", opts)
	must(err)
	if bill.Lines[0].External != "10.00000000" {
		t.Fatal(bill)
	}
	preview("0.00000000")
	if _, err = s.settleExternal(ctx, pool, "stale", opts); err == nil {
		t.Fatal("accepted stale confirmation")
	}
	charge("b")
	// A second confirmed estimate with no data must not bill the same $10.
	var next int64
	must(db.QueryRowContext(ctx, "SELECT id FROM sharepatch_cycles WHERE status='current' AND pool_id=$1", pool).Scan(&next))
	_, err = s.settleExternal(ctx, pool, "deferred", externalClose{ConfirmCycle: next})
	must(err)
	replay, err := s.settleExternal(ctx, pool, "estimate", opts)
	must(err)
	if replay.Cycle.ID != cycle || replay.Lines[0].External != "10.00000000" {
		t.Fatal(replay)
	}
	var ok bool
	must(db.QueryRowContext(ctx, "SELECT recognized=10 AND window_cycle=$1 AND quote IS NULL FROM sharepatch_external", cycle).Scan(&ok))
	if !ok {
		t.Fatal("lost recognized amount")
	}
}

func TestBreakdownEstimateAndRecovery(t *testing.T) {
	t.Run("additional usage", func(t *testing.T) { testBreakdownRecovery(t, 15, "5", "5.00000000", "0") })
	t.Run("overestimate carried forward", func(t *testing.T) { testBreakdownRecovery(t, 5, "-5", "0.00000000", "-5") })
}

func testBreakdownRecovery(t *testing.T, revised int, wantQuote, wantExternal, wantCarry string) {
	ctx, db := OpenPostgresTestFixture(t)
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	exec := func(q string, args ...any) { t.Helper(); _, err := db.ExecContext(ctx, q, args...); must(err) }
	today := time.Now().UTC().Truncate(24 * time.Hour)
	first, last := today.AddDate(0, 0, -2), today.AddDate(0, 0, -1)
	exec(`ALTER TABLE users ADD COLUMN role text;
 INSERT INTO users(email,status,role) VALUES('a','active','admin');
 INSERT INTO accounts DEFAULT VALUES`)
	exec(`INSERT INTO usage_logs(user_id,account_id,billing_type,actual_cost,created_at) VALUES(1,1,0,40,$1)`, first)
	s, err := NewStore(ctx, db)
	must(err)
	_, err = s.Activate(ctx, first.Add(-time.Hour), 100, true)
	must(err)
	pool, err := s.defaultPoolID(ctx, db)
	must(err)
	var cycle int64
	must(db.QueryRowContext(ctx, `SELECT id FROM sharepatch_cycles WHERE pool_id=$1 AND status='current'`, pool).Scan(&cycle))
	exec(`INSERT INTO sharepatch_external(account_id,workspace,enabled,window_cycle,since_day) VALUES(1,'test',true,$1,$2)`, cycle, first.Add(-time.Hour))
	exec(`INSERT INTO sharepatch_usage_charges(cycle_id,pool_id,user_id,account_id,api_key_id,request_id,usd_amount,created_at)
 VALUES($1,$2,1,1,1,'r',60,$3)`, cycle, pool, last)
	// Include non-CLI usage from the partial opening day, but only use
	// the two full days ($40 opening + $60 ledger) for the conversion rate.
	extra := 10
	calls := 0
	fetch := func(start, end time.Time) ([]byte, error) {
		calls++
		if !start.Equal(first.AddDate(0, 0, -1)) || !end.Equal(last) {
			t.Fatal(start, end)
		}
		return []byte(fmt.Sprintf(`{"units":"percent","group_by":"day","data":[
 {"date":"%s","product_surface_usage_values":{"cli":60,"web":5},"models":[{"credits":65}]},
 {"date":"%s","product_surface_usage_values":{"cli":30,"web":5},"models":[{"credits":35}]},
 {"date":"%s","product_surface_usage_values":{"cli":70,"work_mobile":%d},"models":[{"credits":%d}]}]}`,
			start.Format(time.DateOnly), first.Format(time.DateOnly), last.Format(time.DateOnly), extra, 70+extra)), nil
	}
	check := func(want string) {
		t.Helper()
		var ok bool
		must(db.QueryRowContext(ctx, `SELECT quote=$1 AND NOT failed AND quote_reason='' AND quote_cli IS NULL AND quote_usd IS NULL AND through_day=$2 AND NOT EXISTS(SELECT FROM sharepatch_external_days) FROM sharepatch_external`, want, last.Format(time.DateOnly)).Scan(&ok))
		if !ok {
			t.Fatalf("expected breakdown amount %s", want)
		}
	}
	exec("UPDATE sharepatch_external SET quote=12,quote_cli=10,quote_usd=15")
	must(s.syncBreakdown(ctx, 1, today, fetch))
	if calls != 1 {
		t.Fatal("expected exactly one breakdown request", calls)
	}
	check("20")
	must(s.syncBreakdown(ctx, 1, today, fetch))
	check("20")
	exec("UPDATE usage_logs SET actual_cost=39")
	if err := s.syncBreakdown(ctx, 1, today, fetch); !errors.Is(err, unmatchedUsage) {
		t.Fatal("ignored opening mismatch", err)
	}
	check("20")
	exec("UPDATE usage_logs SET actual_cost=40")
	broken := func(time.Time, time.Time) ([]byte, error) {
		return []byte(`{"units":"percent","group_by":"day","data":[]}`), nil
	}
	err = s.syncBreakdown(ctx, 1, today, broken)
	if !errors.Is(err, invalidBreakdown) {
		t.Fatal(err)
	}
	s.markExternalFailure(ctx, 1, err)
	if _, err = s.Settle(ctx, pool, "no-confirm"); err == nil || !strings.HasPrefix(err.Error(), "EXTERNAL_CONFIRM:") {
		t.Fatal(err)
	}
	bill, err := s.settleExternal(ctx, pool, "confirm", externalClose{ConfirmCycle: cycle})
	must(err)
	if bill.Lines[0].External != "20.00000000" {
		t.Fatal(bill)
	}
	must(s.syncBreakdown(ctx, 1, today, fetch))
	check("0")
	extra = revised
	must(s.syncBreakdown(ctx, 1, today, fetch))
	check(wantQuote)
	adjusted, err := s.Settle(ctx, pool, "reconciled")
	must(err)
	if adjusted.Lines[0].External != wantExternal {
		t.Fatal(adjusted)
	}
	var ok bool
	must(db.QueryRowContext(ctx, `SELECT recognized=0 AND window_cycle<>$1 AND quote IS NULL AND carry=$2 FROM sharepatch_external`, cycle, wantCarry).Scan(&ok))
	if !ok {
		t.Fatal("window did not advance")
	}
	if err := s.syncBreakdown(ctx, 1, today, nil); !errors.Is(err, waitingForDays) {
		t.Fatal("reused settled days", err)
	}
}
