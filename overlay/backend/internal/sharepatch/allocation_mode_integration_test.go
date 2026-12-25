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

func TestAllocationModePreviewAndSettlement(t *testing.T) {
	ctx, db := OpenPostgresTestFixture(t)
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	_, err := db.ExecContext(ctx, `
        ALTER TABLE users ADD COLUMN role TEXT;
        INSERT INTO users(email,status,role) VALUES ('a','active','admin'),('b','active','user');
        INSERT INTO accounts DEFAULT VALUES;
        INSERT INTO usage_logs(user_id,billing_type,actual_cost) VALUES (1,0,1),(2,0,1)`)
	must(err)
	h, err := NewHandler(db, "standard")
	must(err)
	s := h.store
	cycle, err := s.Activate(ctx, time.Now().Add(-time.Hour), 20000, true)
	must(err)
	pool := cycle.PoolID
	// Raw usage is even. The external adjustment must change the split to 3:1
	// before the nonlinear discount cap applies.
	_, err = db.ExecContext(ctx, `
        INSERT INTO sharepatch_external(account_id,workspace,enabled,since_day,through_day,quote,quote_reason,window_cycle)
        VALUES (1,'example',true,current_date,current_date,2,'',$1)`, cycle.ID)
	must(err)
	other, err := s.CreatePool(ctx, "Other", 20000)
	must(err)
	dashboard := func() *Dashboard {
		t.Helper()
		d, err := s.Dashboard(ctx)
		must(err)
		if d.Pools[1].Pool.ID != other.ID || d.Pools[1].Current.Cycle.AllocationMode != linear {
			t.Fatal("mode leaked to second pool")
		}
		return d
	}
	current := dashboard().Pools[0].Current
	if current.Cycle.AllocationMode != linear || *current.Lines[0].AmountCNY != "150.00" || *current.Lines[0].NonlinearAmountCNY != "145.00" {
		t.Fatalf("linear preview: %+v", current)
	}
	toggle := func(id int64, mode string, status int) {
		t.Helper()
		w := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(w)
		c.Params = gin.Params{{Key: "pool_id", Value: fmt.Sprint(pool)}}
		c.Request = httptest.NewRequest("PUT", "/", strings.NewReader(fmt.Sprintf(`{"cycle_id":%d,"allocation_mode":%q}`, id, mode)))
		h.SetPoolAllocationMode(c)
		if w.Code != status {
			t.Fatalf("toggle status %d, want %d: %s", w.Code, status, w.Body)
		}
	}
	toggle(cycle.ID, "invalid", 400)
	toggle(cycle.ID, nonlinearV1, 200)
	current = dashboard().Pools[0].Current
	first := current.Lines[0]
	if current.Cycle.AllocationMode != nonlinearV1 || first.NonlinearAmountCNY != nil || *first.AmountCNY != "145.00" ||
		first.SharePercent != "75.00000000" || first.FeePercent != "72.50000000" || first.USDUsage != "3.00000000" || first.External != "2.00000000" {
		t.Fatalf("nonlinear preview: %+v", current)
	}
	settle := func(id int64, mode, key string, status int) {
		t.Helper()
		w := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(w)
		c.Params = gin.Params{{Key: "pool_id", Value: fmt.Sprint(pool)}}
		c.Request = httptest.NewRequest("POST", fmt.Sprintf("/?cycle_id=%d&allocation_mode=%s", id, mode), nil)
		c.Request.Header.Set("Idempotency-Key", key)
		h.SettlePool(c)
		if w.Code != status {
			t.Fatalf("settle status %d, want %d: %s", w.Code, status, w.Body)
		}
	}
	settle(cycle.ID, linear, "first", 409)
	settle(cycle.ID, nonlinearV1, "first", 200)
	toggle(cycle.ID, linear, 409)
	var snapshot bool
	must(db.QueryRowContext(ctx, `SELECT allocation_params =
      '{"threshold_multiplier":"1.4","surcharge_factor":"0.35","minimum_factor":"0.1","minimum_epsilon":"0.005","minimum_slope":"0.5","max_discount_rate":"0.5"}'::jsonb
      FROM sharepatch_cycles WHERE id=$1`, cycle.ID).Scan(&snapshot))
	if !snapshot {
		t.Fatal("missing nonlinear parameters")
	}
	_, err = db.ExecContext(ctx, "UPDATE sharepatch_external SET enabled=false")
	must(err)
	next := dashboard().Pools[0].Current
	if next.Cycle.AllocationMode != nonlinearV1 || next.Lines[0].AmountCNY != nil {
		t.Fatalf("next cycle: %+v", next)
	}
	settle(cycle.ID, nonlinearV1, "stale", 409)
	settle(next.Cycle.ID, nonlinearV1, "empty", 409)
	toggle(next.Cycle.ID, linear, 200)
	settle(cycle.ID, nonlinearV1, "first", 200) // retry reads the completed bill before checking current mode
	replay, err := s.Settle(ctx, pool, "first")
	must(err)
	history := dashboard().Pools[0].History
	if len(history) != 1 {
		t.Fatalf("history length %d", len(history))
	}
	for _, bill := range []PeriodLedger{*replay, history[0]} {
		row := bill.Lines[0]
		if bill.Cycle.ID != cycle.ID || bill.Cycle.AllocationMode != nonlinearV1 || row.AmountCNY != *first.AmountCNY ||
			row.FeePercent != first.FeePercent || row.SharePercent != first.SharePercent || row.USDUsage != first.USDUsage || row.External != first.External {
			t.Fatalf("settled snapshot changed: %+v", bill)
		}
	}
	settle(next.Cycle.ID, linear, "empty", 200)
	if bill := dashboard().Pools[0].History[0]; bill.Cycle.AllocationMode != linear || bill.Lines[0].AmountCNY != "100.00" {
		t.Fatalf("linear zero-usage bill: %+v", bill)
	}
}
