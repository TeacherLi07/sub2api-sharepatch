//go:build integration

package sharepatch_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/handler/admin"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/Wei-Shaw/sub2api/internal/sharepatch"
	"github.com/gin-gonic/gin"
)

type sharepatchOverviewAdminStub struct {
	service.AdminService
	requested []int64
}

func (stub *sharepatchOverviewAdminStub) GetAccount(_ context.Context, id int64) (*service.Account, error) {
	stub.requested = append(stub.requested, id)
	return &service.Account{ID: id, Name: "account", Status: "active", Schedulable: true, Concurrency: 4, Credentials: map[string]any{"access_token": "SECRET_TOKEN"}}, nil
}

func TestSharepatchOverviewHTTPDoesNotAcceptHiddenAccountOverrides(t *testing.T) {
	ctx, db := sharepatch.OpenPostgresTestFixture(t)
	shared, err := sharepatch.NewHandler(db, "standard")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.ExecContext(ctx, `INSERT INTO accounts(id) VALUES (1), (2); INSERT INTO sharepatch_account_visibility(account_id, visible) VALUES (1, FALSE)`); err != nil {
		t.Fatal(err)
	}
	var poolID int64
	if err := db.QueryRowContext(ctx, `INSERT INTO sharepatch_pools(name) VALUES ('Claude') RETURNING id`).Scan(&poolID); err != nil {
		t.Fatal(err)
	}
	if _, err := db.ExecContext(ctx, `INSERT INTO sharepatch_account_pools(account_id, pool_id) VALUES (2, $1)`, poolID); err != nil {
		t.Fatal(err)
	}
	stub := &sharepatchOverviewAdminStub{}
	accounts := admin.NewAccountHandler(stub, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil)
	router := gin.New()
	router.GET("/accounts", accounts.SharepatchAccounts(shared, false))
	router.GET("/admin/accounts", accounts.SharepatchAccounts(shared, true))
	router.PUT("/admin/accounts/:id/visibility", shared.SetAccountVisibility)
	get := func(path string) *httptest.ResponseRecorder {
		recorder := httptest.NewRecorder()
		router.ServeHTTP(recorder, httptest.NewRequest(http.MethodGet, path, nil))
		return recorder
	}
	recorder := get("/accounts?include_hidden=true&admin=true&account_ids=1&page_size=1000")
	if recorder.Code != http.StatusOK || len(stub.requested) != 1 || stub.requested[0] != 2 || strings.Contains(recorder.Body.String(), "visible") || strings.Contains(recorder.Body.String(), "SECRET") || !strings.Contains(recorder.Body.String(), `"pool":{"id":`) {
		t.Fatalf("public overview leaked hidden/private data: %s; fetched=%v", recorder.Body.String(), stub.requested)
	}
	recorder = get("/admin/accounts")
	if recorder.Code != http.StatusOK || !strings.Contains(recorder.Body.String(), `"visible":false`) || !strings.Contains(recorder.Body.String(), `"pool":null`) || !strings.Contains(recorder.Body.String(), `"name":"Claude"`) {
		t.Fatalf("admin cannot see hidden account: %s", recorder.Body.String())
	}
	for _, body := range []string{`{}`, `{"visible":null}`, `{"visible":"false"}`} {
		recorder = httptest.NewRecorder()
		request := httptest.NewRequest(http.MethodPut, "/admin/accounts/1/visibility", strings.NewReader(body))
		request.Header.Set("Content-Type", "application/json")
		router.ServeHTTP(recorder, request)
		if recorder.Code != http.StatusBadRequest {
			t.Fatalf("invalid preference accepted: %s: %d", body, recorder.Code)
		}
	}
	recorder = httptest.NewRecorder()
	request := httptest.NewRequest(http.MethodPut, "/admin/accounts/1/visibility", strings.NewReader(`{"visible":true}`))
	request.Header.Set("Content-Type", "application/json")
	router.ServeHTTP(recorder, request)
	if recorder.Code != http.StatusOK {
		t.Fatal(recorder.Body.String())
	}
	stub.requested = nil
	recorder = get("/accounts")
	if recorder.Code != http.StatusOK || len(stub.requested) != 2 {
		t.Fatalf("restored visibility not applied: %s", recorder.Body.String())
	}
}
