//go:build integration

package sharepatch

import (
	"fmt"
	"net/http/httptest"
	"strings"

	"github.com/gin-gonic/gin"
	"testing"
	"time"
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
		must(s.saveDays(ctx, 1, today, today, []byte(data)))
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
}
