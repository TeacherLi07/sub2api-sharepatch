//go:build integration

package sharepatch

import (
	"testing"
	"time"
)

func TestPostgresExistingSharepatchDataMigratesIntoGPTAndClaudePools(t *testing.T) {
	ctx, db := OpenPostgresTestFixture(t)
	for _, name := range []string{"001_sharepatch.sql", "002_account_visibility.sql"} {
		migration, err := migrationFiles.ReadFile("migrations/" + name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := db.ExecContext(ctx, string(migration)); err != nil {
			t.Fatal(err)
		}
	}

	var firstUser, secondUser int64
	if err := db.QueryRowContext(ctx, `
		INSERT INTO users (email, status, balance)
		VALUES ('legacy@example.test', 'active', 9999996) RETURNING id
	`).Scan(&firstUser); err != nil {
		t.Fatal(err)
	}
	if err := db.QueryRowContext(ctx, `
		INSERT INTO users (email, status, balance)
		VALUES ('zero@example.test', 'active', 10000000) RETURNING id
	`).Scan(&secondUser); err != nil {
		t.Fatal(err)
	}
	var oldAccount int64
	if err := db.QueryRowContext(ctx, `INSERT INTO accounts DEFAULT VALUES RETURNING id`).Scan(&oldAccount); err != nil {
		t.Fatal(err)
	}

	var settledCycle, currentCycle int64
	if err := db.QueryRowContext(ctx, `
		INSERT INTO sharepatch_cycles (starts_at, ends_at, amount_cents, status, settled_at)
		VALUES (clock_timestamp() - interval '40 days', clock_timestamp() - interval '10 days', 100, 'settled', clock_timestamp() - interval '10 days')
		RETURNING id
	`).Scan(&settledCycle); err != nil {
		t.Fatal(err)
	}
	if _, err := db.ExecContext(ctx, `
		INSERT INTO sharepatch_lines (cycle_id, user_id, email_snapshot, usd_usage, share_ratio, amount_cents)
		VALUES ($1, $2, 'legacy@example.test', 4.25, 1, 100)
	`, settledCycle, firstUser); err != nil {
		t.Fatal(err)
	}
	if err := db.QueryRowContext(ctx, `
		INSERT INTO sharepatch_cycles (starts_at, amount_cents, status)
		VALUES (clock_timestamp() - interval '10 days', 200, 'current') RETURNING id
	`).Scan(&currentCycle); err != nil {
		t.Fatal(err)
	}
	if _, err := db.ExecContext(ctx, `
		INSERT INTO sharepatch_boundaries
			(cycle_id, boundary, user_id, email_snapshot, status_snapshot, created_at_snapshot, balance, captured_at)
		VALUES
			($1, 'start', $2, 'legacy@example.test', 'active', clock_timestamp(), 10000000, clock_timestamp()),
			($1, 'start', $3, 'zero@example.test', 'active', clock_timestamp(), 10000000, clock_timestamp())
	`, currentCycle, firstUser, secondUser); err != nil {
		t.Fatal(err)
	}
	if _, err := db.ExecContext(ctx, `
		UPDATE sharepatch_state SET active = TRUE, current_cycle_id = $1, activated_at = clock_timestamp()
	`, currentCycle); err != nil {
		t.Fatal(err)
	}

	for _, name := range []string{"003_billing_pools.sql", "004_external.sql", "005_external_estimates.sql", "006_allocation_mode.sql"} {
		migration, err := migrationFiles.ReadFile("migrations/" + name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := db.ExecContext(ctx, string(migration)); err != nil {
			t.Fatal(err)
		}
	}

	var gptPool int64
	if err := db.QueryRowContext(ctx, `SELECT id FROM sharepatch_pools WHERE is_default AND name = 'GPT'`).Scan(&gptPool); err != nil {
		t.Fatal(err)
	}
	var cyclePool int64
	if err := db.QueryRowContext(ctx, `SELECT pool_id FROM sharepatch_cycles WHERE id = $1`, currentCycle).Scan(&cyclePool); err != nil {
		t.Fatal(err)
	}
	if cyclePool != gptPool {
		t.Fatalf("current legacy cycle pool = %d, want GPT %d", cyclePool, gptPool)
	}
	var opening string
	if err := db.QueryRowContext(ctx, `
		SELECT usd_usage::text FROM sharepatch_cycle_openings WHERE cycle_id = $1 AND user_id = $2
	`, currentCycle, firstUser).Scan(&opening); err != nil {
		t.Fatal(err)
	}
	if opening != "4.00000000" {
		t.Fatalf("migrated opening usage = %s, want 4.00000000", opening)
	}
	var historyEmail string
	if err := db.QueryRowContext(ctx, `SELECT email_snapshot FROM sharepatch_lines WHERE cycle_id = $1`, settledCycle).Scan(&historyEmail); err != nil {
		t.Fatal(err)
	}
	if historyEmail != "legacy@example.test" {
		t.Fatalf("migrated historical snapshot = %q", historyEmail)
	}
	var mappedPool int64
	if err := db.QueryRowContext(ctx, `SELECT pool_id FROM sharepatch_account_pools WHERE account_id = $1`, oldAccount).Scan(&mappedPool); err != nil {
		t.Fatal(err)
	}
	if mappedPool != gptPool {
		t.Fatalf("legacy account pool = %d, want GPT", mappedPool)
	}

	var newPoolID int64
	if err := db.QueryRowContext(ctx, `
		INSERT INTO sharepatch_pools (name) VALUES ('Claude') RETURNING id
	`).Scan(&newPoolID); err != nil {
		t.Fatal(err)
	}
	if _, err := db.ExecContext(ctx, `
		INSERT INTO sharepatch_cycles (pool_id, starts_at, amount_cents, status)
		VALUES ($1, clock_timestamp(), 300, 'current')
	`, newPoolID); err != nil {
		t.Fatal(err)
	}
	var claudeAccount int64
	if err := db.QueryRowContext(ctx, `
		INSERT INTO accounts (extra) VALUES (jsonb_build_object($1::text, $2::bigint)) RETURNING id
	`, AccountPoolExtraKey, newPoolID).Scan(&claudeAccount); err != nil {
		t.Fatal(err)
	}
	var mappedClaude int
	if err := db.QueryRowContext(ctx, `
		SELECT pool_id::int FROM sharepatch_account_pools WHERE account_id = $1
	`, claudeAccount).Scan(&mappedClaude); err != nil {
		t.Fatal(err)
	}
	var leakedKey bool
	if err := db.QueryRowContext(ctx, `
		SELECT extra ? $2 FROM accounts WHERE id = $1
	`, claudeAccount, AccountPoolExtraKey).Scan(&leakedKey); err != nil {
		t.Fatal(err)
	}
	if mappedClaude != int(newPoolID) || leakedKey {
		t.Fatalf("new account mapping = %d, internal key remained = %t", mappedClaude, leakedKey)
	}

	store := &Store{db: db}
	preview, err := store.currentPreview(ctx, db, currentCycle, "Asia/Shanghai")
	if err != nil {
		t.Fatal(err)
	}
	if preview.TotalUSD != "4.00000000" {
		t.Fatalf("migrated preview total = %s, want 4.00000000", preview.TotalUSD)
	}
	if _, err := store.Settle(ctx, gptPool, "migrated-cycle"); err != nil {
		t.Fatalf("settle migrated GPT cycle: %v", err)
	}
}

func TestPostgresUnassignedUsageDoesNotEnterPool(t *testing.T) {
	ctx, db := OpenPostgresTestFixture(t)
	store, err := NewStore(ctx, db)
	if err != nil {
		t.Fatal(err)
	}
	var userID int64
	if err := db.QueryRowContext(ctx, `
		INSERT INTO users (email, status) VALUES ('unassigned@example.test', 'active') RETURNING id
	`).Scan(&userID); err != nil {
		t.Fatal(err)
	}
	if _, err := store.Activate(ctx, time.Now().Add(-time.Hour), 100, true); err != nil {
		t.Fatal(err)
	}
	var accountID int64
	if err := db.QueryRowContext(ctx, `INSERT INTO accounts DEFAULT VALUES RETURNING id`).Scan(&accountID); err != nil {
		t.Fatal(err)
	}
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := tx.ExecContext(ctx, `SELECT set_config('sharepatch.billing', 'on', TRUE)`); err != nil {
		_ = tx.Rollback()
		t.Fatal(err)
	}
	if _, err := tx.ExecContext(ctx, `UPDATE users SET balance = balance - 1 WHERE id = $1`, userID); err != nil {
		_ = tx.Rollback()
		t.Fatal(err)
	}
	if err := RecordBalanceUsageBatch(ctx, tx, "1.00000000", []BalanceUsage{{
		UserID: userID, AccountID: accountID, APIKeyID: 1, RequestID: "unassigned", USDAmount: "1.00000000",
	}}); err != nil {
		_ = tx.Rollback()
		t.Fatal(err)
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	var poolRefs, cycleRefs int
	if err := db.QueryRowContext(ctx, `
		SELECT count(pool_id), count(cycle_id) FROM sharepatch_usage_charges WHERE request_id = 'unassigned'
	`).Scan(&poolRefs, &cycleRefs); err != nil {
		t.Fatal(err)
	}
	if poolRefs != 0 || cycleRefs != 0 {
		t.Fatalf("unassigned usage pool refs=%d cycle refs=%d", poolRefs, cycleRefs)
	}
	var total string
	if err := db.QueryRowContext(ctx, `
		SELECT COALESCE(SUM(usd_usage), 0)::text
		FROM sharepatch_cycle_openings o
		JOIN sharepatch_cycles c ON c.id = o.cycle_id AND c.status = 'current'
	`).Scan(&total); err != nil {
		t.Fatal(err)
	}
	if total != "0.00000000" {
		t.Fatalf("unassigned usage affected pool opening = %s", total)
	}
}

func TestPostgresPoolsSettleIndependently(t *testing.T) {
	ctx, db := OpenPostgresTestFixture(t)
	store, err := NewStore(ctx, db)
	if err != nil {
		t.Fatal(err)
	}
	var gptUser, claudeUser, gptAccount int64
	if err := db.QueryRowContext(ctx, `
		INSERT INTO users (email, status) VALUES ('gpt@example.test', 'active') RETURNING id
	`).Scan(&gptUser); err != nil {
		t.Fatal(err)
	}
	if err := db.QueryRowContext(ctx, `
		INSERT INTO users (email, status) VALUES ('claude@example.test', 'active') RETURNING id
	`).Scan(&claudeUser); err != nil {
		t.Fatal(err)
	}
	if err := db.QueryRowContext(ctx, `INSERT INTO accounts DEFAULT VALUES RETURNING id`).Scan(&gptAccount); err != nil {
		t.Fatal(err)
	}
	if _, err := store.Activate(ctx, time.Now().Add(-time.Hour), 100, true); err != nil {
		t.Fatal(err)
	}
	gptPool, err := store.defaultPoolID(ctx, db)
	if err != nil {
		t.Fatal(err)
	}
	claudePool, err := store.CreatePool(ctx, "Claude", 200)
	if err != nil {
		t.Fatal(err)
	}
	var claudeAccount int64
	if err := db.QueryRowContext(ctx, `
		INSERT INTO accounts (extra) VALUES (jsonb_build_object($1::text, $2::bigint)) RETURNING id
	`, AccountPoolExtraKey, claudePool.ID).Scan(&claudeAccount); err != nil {
		t.Fatal(err)
	}

	applyUsage := func(userID, accountID int64, requestID, amount string) {
		t.Helper()
		tx, err := db.BeginTx(ctx, nil)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := tx.ExecContext(ctx, `SELECT set_config('sharepatch.billing', 'on', TRUE)`); err != nil {
			_ = tx.Rollback()
			t.Fatal(err)
		}
		if _, err := tx.ExecContext(ctx, `UPDATE users SET balance = balance - $1::numeric WHERE id = $2`, amount, userID); err != nil {
			_ = tx.Rollback()
			t.Fatal(err)
		}
		if err := RecordBalanceUsageBatch(ctx, tx, amount, []BalanceUsage{{
			UserID: userID, AccountID: accountID, APIKeyID: 1, RequestID: requestID, USDAmount: amount,
		}}); err != nil {
			_ = tx.Rollback()
			t.Fatal(err)
		}
		if err := tx.Commit(); err != nil {
			t.Fatal(err)
		}
	}
	applyUsage(gptUser, gptAccount, "gpt-usage", "1.00000000")
	applyUsage(claudeUser, claudeAccount, "claude-usage", "2.00000000")

	gptBill, err := store.Settle(ctx, gptPool, "settle-gpt")
	if err != nil {
		t.Fatal(err)
	}
	if len(gptBill.Lines) != 2 {
		t.Fatalf("GPT bill lines = %d", len(gptBill.Lines))
	}
	if gptBill.Lines[0].USDUsage != "1.00000000" || gptBill.Lines[1].USDUsage != "0.00000000" {
		t.Fatalf("GPT usage leaked another pool: %#v", gptBill.Lines)
	}

	dashboard, err := store.Dashboard(ctx)
	if err != nil {
		t.Fatal(err)
	}
	var claudeCurrent *CurrentPreview
	for _, entry := range dashboard.Pools {
		if entry.Pool.ID == claudePool.ID {
			claudeCurrent = entry.Current
		}
	}
	if claudeCurrent == nil || claudeCurrent.TotalUSD != "2.00000000" || claudeCurrent.Cycle.PoolID != claudePool.ID {
		t.Fatalf("Claude pool changed while GPT settled: %#v", claudeCurrent)
	}
	claudeBill, err := store.Settle(ctx, claudePool.ID, "settle-gpt")
	if err != nil {
		t.Fatal(err)
	}
	if claudeBill.Lines[0].USDUsage != "0.00000000" || claudeBill.Lines[1].USDUsage != "2.00000000" {
		t.Fatalf("Claude usage = %#v", claudeBill.Lines)
	}
}
