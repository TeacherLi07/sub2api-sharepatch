//go:build integration

package sharepatch

import (
	"database/sql"
	"errors"
	"testing"
)

func TestAccountVisibilityDefaultsPersistenceAndPagination(t *testing.T) {
	ctx, db := OpenPostgresTestFixture(t)
	store, err := NewStore(ctx, db)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.ExecContext(ctx, `INSERT INTO accounts(id) VALUES (1), (2), (3)`); err != nil {
		t.Fatal(err)
	}
	var poolID int64
	if err := db.QueryRowContext(ctx, `INSERT INTO sharepatch_pools(name) VALUES ('Claude') RETURNING id`).Scan(&poolID); err != nil {
		t.Fatal(err)
	}
	if _, err := db.ExecContext(ctx, `INSERT INTO sharepatch_account_pools(account_id, pool_id) VALUES (1, $1)`, poolID); err != nil {
		t.Fatal(err)
	}
	handler := &Handler{store: store}
	items, total, err := handler.AccountPage(ctx, false, 1, 2)
	if err != nil || total != 3 || len(items) != 2 || !items[0].Visible || !items[1].Visible {
		t.Fatalf("default visibility: items=%v total=%d err=%v", items, total, err)
	}
	if items[0].Pool == nil || items[0].Pool.ID != poolID || items[0].Pool.Name != "Claude" || items[1].Pool != nil {
		t.Fatalf("pool attribution was not preserved: items=%v", items)
	}
	for _, id := range []int64{1, 2} {
		if err := store.setAccountVisibility(ctx, id, false); err != nil {
			t.Fatal(err)
		}
	}
	// Filtering must happen before LIMIT/OFFSET and total counting.
	items, total, err = handler.AccountPage(ctx, false, 1, 2)
	if err != nil || total != 1 || len(items) != 1 || items[0].ID != 3 {
		t.Fatalf("hidden accounts leaked or broke pagination: items=%v total=%d err=%v", items, total, err)
	}
	restarted, err := NewStore(ctx, db)
	if err != nil {
		t.Fatal(err)
	}
	handler = &Handler{store: restarted}
	items, total, err = handler.AccountPage(ctx, true, 1, 2)
	if err != nil || total != 3 || len(items) != 2 || items[0].Visible || items[1].Visible {
		t.Fatalf("admin cannot recover hidden accounts: items=%v total=%d err=%v", items, total, err)
	}
	if _, err := db.ExecContext(ctx, `INSERT INTO accounts(id) VALUES (4)`); err != nil {
		t.Fatal(err)
	}
	items, total, err = handler.AccountPage(ctx, false, 1, 2)
	if err != nil || total != 2 || len(items) != 2 || items[1].ID != 4 || !items[1].Visible {
		t.Fatalf("new account not visible: items=%v total=%d err=%v", items, total, err)
	}
	if err := restarted.setAccountVisibility(ctx, 1, true); err != nil {
		t.Fatal(err)
	}
	if _, err := db.ExecContext(ctx, `UPDATE accounts SET deleted_at = clock_timestamp() WHERE id = 3`); err != nil {
		t.Fatal(err)
	}
	if err := restarted.setAccountVisibility(ctx, 3, true); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("deleted account update: %v", err)
	}
	if err := restarted.setAccountVisibility(ctx, 999, false); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("missing account update: %v", err)
	}
	items, total, err = handler.AccountPage(ctx, false, 2, 1)
	if err != nil || total != 2 || len(items) != 1 || items[0].ID != 4 {
		t.Fatalf("restored/deleted pagination: items=%v total=%d err=%v", items, total, err)
	}
}
