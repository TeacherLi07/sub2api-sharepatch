//go:build integration

package sharepatch

import (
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
	save := func(cli, extra int) {
		data := fmt.Sprintf(`{"balance_unit":"credit","group_by":"day","data":[{"date":"%s","totals":{"credits":%d},"clients":[{"client_id":"CODEX_CLI","credits":%d},{"client_id":"NEW","credits":%d}]}]}`, today.Format(time.DateOnly), cli+extra, cli, extra)
		must(s.saveBatch(ctx, 1, today, today, []byte(data), true))
	}
	if preview("100.00000000") != "pending" {
		t.Fatal("waiting for first sync")
	}
	save(0, 20)
	if preview("100.00000000") != "pending" {
		t.Fatal("missing CLI credits")
	}
	exec(`UPDATE sharepatch_external SET synced_at='2026-01-02 03:30:00+08'`)
	accounts, _, err := h.AccountPage(ctx, true, 1, 20)
	must(err)
	if accounts[0].External.Synced != "2026-01-01T19:30:00Z" {
		t.Fatal(accounts)
	}
	save(80, 0)
	if preview("100.00000000") != "ready" {
		t.Fatal("zero external usage")
	}
	save(80, 20)
	save(80, 20)
	preview("125.00000000")
	toggle("1", false, 200)
	preview("100.00000000")
	toggle("1", true, 200)
	bill, err := s.Settle(ctx, pool, "first")
	must(err)
	if bill.Lines[0].External != "25.00000000" || bill.Lines[0].AmountCNY != "0.20" {
		t.Fatal(bill)
	}
	charge("b")
	save(160, 12)
	preview("100.00000000")
	_, err = s.Settle(ctx, pool, "second")
	must(err)
	charge("c")
	save(240, 28)
	preview("110.00000000")
	old, err := s.Settle(ctx, pool, "first")
	must(err)
	if old.Lines[0].External != "25.00000000" {
		t.Fatal(old)
	}
	preview("110.00000000")

	// An extra local charge without new CLI data must not double the quote.
	charge("d")
	save(240, 28)
	if preview("210.00000000") != "estimated" {
		t.Fatal("expected last quote with carry")
	}
	exec("UPDATE sharepatch_external SET failed=true")
	if preview("210.00000000") != "estimated" {
		t.Fatal("failed sync lost quote")
	}
	var cycle int64
	must(db.QueryRowContext(ctx, "SELECT id FROM sharepatch_cycles WHERE pool_id=$1 AND status='current'", pool).Scan(&cycle))
	if _, err = s.Settle(ctx, pool, "estimate"); err == nil || err.Error() != fmt.Sprintf("EXTERNAL_CONFIRM:%d", cycle) {
		t.Fatalf("missing confirmation: %v", err)
	}
	opts := externalClose{ConfirmCycle: cycle}
	estimated, err := s.settleExternal(ctx, pool, "estimate", opts)
	must(err)
	if estimated.Lines[0].External != "10.00000000" {
		t.Fatal(estimated)
	}
	preview("0.00000000")
	if _, err = s.settleExternal(ctx, pool, "stale", opts); err == nil {
		t.Fatal("accepted stale confirmation")
	}
	// The open window now has $200 / 160 CLI * 24 extra = $30.
	// $20 was recognized ($10 offset the old negative carry), so only $10 remains.
	save(320, 36)
	preview("10.00000000")
	replay, err := s.settleExternal(ctx, pool, "estimate", opts)
	must(err)
	if replay.Cycle.ID != cycle {
		t.Fatal("estimate retry closed a new cycle")
	}
	preview("10.00000000")
	_, err = s.Settle(ctx, pool, "reconciled")
	must(err)
	save(320, 36)
	preview("0.00000000")

	// No quote at the first close: carry the charge forward without billing it twice.
	charge("e")
	save(320, 44)
	if preview("100.00000000") != "pending" {
		t.Fatal("missing CLI increment")
	}
	must(db.QueryRowContext(ctx, "SELECT id FROM sharepatch_cycles WHERE pool_id=$1 AND status='current'", pool).Scan(&cycle))
	_, err = s.settleExternal(ctx, pool, "deferred", externalClose{ConfirmCycle: cycle})
	must(err)
	save(400, 44)
	preview("10.00000000")
	// A partial backfill must not replace the last usable quote.
	must(s.saveBatch(ctx, 1, today, today, []byte(`{"balance_unit":"credit","group_by":"day","data":[]}`), false))
	if preview("10.00000000") != "estimated" {
		t.Fatal("partial sync replaced quote")
	}
	save(400, 44)
	if preview("10.00000000") != "ready" {
		t.Fatal("sync did not recover")
	}
}
