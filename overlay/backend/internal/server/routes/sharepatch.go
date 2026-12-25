package routes

import (
	"github.com/Wei-Shaw/sub2api/internal/handler/admin"
	"github.com/Wei-Shaw/sub2api/internal/server/middleware"
	"github.com/Wei-Shaw/sub2api/internal/sharepatch"
	"github.com/gin-gonic/gin"
)

func RegisterSharepatchRoutes(
	v1 *gin.RouterGroup,
	h *sharepatch.Handler,
	accounts *admin.AccountHandler,
	jwtAuth middleware.JWTAuthMiddleware,
	adminAuth middleware.AdminAuthMiddleware,
	auditLog middleware.AuditLogMiddleware,
) {
	users := v1.Group("/sharepatch")
	users.Use(gin.HandlerFunc(jwtAuth))
	users.GET("/dashboard", h.Dashboard)
	users.GET("/accounts", accounts.SharepatchAccounts(h, false))

	admin := v1.Group("/admin/sharepatch")
	admin.Use(gin.HandlerFunc(adminAuth), gin.HandlerFunc(auditLog))
	admin.GET("/status", h.AdminStatus)
	admin.GET("/pools", h.Pools)
	admin.POST("/pools", h.CreatePool)
	admin.GET("/accounts", accounts.SharepatchAccounts(h, true))
	admin.PUT("/accounts/:id/visibility", h.SetAccountVisibility)
	admin.PUT("/accounts/:id/external", h.SetExternal)
	admin.POST("/activation-preview", h.ActivationPreview)
	admin.POST("/activate", h.Activate)
	admin.PUT("/current-amount", h.SetCurrentAmount)
	admin.POST("/settlements", h.Settle)
	admin.PUT("/pools/:pool_id/current-amount", h.SetPoolCurrentAmount)
	admin.PUT("/pools/:pool_id/allocation-mode", h.SetPoolAllocationMode)
	admin.POST("/pools/:pool_id/settlements", h.SettlePool)
}
