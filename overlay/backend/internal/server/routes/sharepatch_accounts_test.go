package routes

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/handler/admin"
	"github.com/Wei-Shaw/sub2api/internal/server/middleware"
	"github.com/Wei-Shaw/sub2api/internal/sharepatch"
	"github.com/gin-gonic/gin"
)

func TestSharepatchAccountRoutesRequireTheirAuthenticationMiddleware(t *testing.T) {
	router := gin.New()
	var users, admins int
	jwt := middleware.JWTAuthMiddleware(func(c *gin.Context) { users++; c.AbortWithStatus(http.StatusUnauthorized) })
	adminAuth := middleware.AdminAuthMiddleware(func(c *gin.Context) { admins++; c.AbortWithStatus(http.StatusForbidden) })
	audit := middleware.AuditLogMiddleware(func(c *gin.Context) { c.Next() })
	RegisterSharepatchRoutes(router.Group("/api/v1"), &sharepatch.Handler{}, &admin.AccountHandler{}, jwt, adminAuth, audit)
	for _, test := range []struct {
		method, path string
		status       int
	}{
		{http.MethodGet, "/api/v1/sharepatch/accounts?include_hidden=true", http.StatusUnauthorized},
		{http.MethodGet, "/api/v1/admin/sharepatch/accounts", http.StatusForbidden},
		{http.MethodPut, "/api/v1/admin/sharepatch/accounts/1/visibility", http.StatusForbidden},
		{http.MethodPut, "/api/v1/admin/sharepatch/accounts/1/external", http.StatusForbidden},
		{http.MethodPost, "/api/v1/admin/sharepatch/pools", http.StatusForbidden},
		{http.MethodPost, "/api/v1/admin/sharepatch/pools/2/settlements", http.StatusForbidden},
		{http.MethodPut, "/api/v1/admin/sharepatch/pools/2/allocation-mode", http.StatusForbidden},
	} {
		recorder := httptest.NewRecorder()
		router.ServeHTTP(recorder, httptest.NewRequest(test.method, test.path, strings.NewReader(`{"visible":true}`)))
		if recorder.Code != test.status {
			t.Fatalf("%s status=%d want=%d", test.path, recorder.Code, test.status)
		}
	}
	if users != 1 || admins != 6 {
		t.Fatalf("authentication middleware bypassed: users=%d admins=%d", users, admins)
	}
}
