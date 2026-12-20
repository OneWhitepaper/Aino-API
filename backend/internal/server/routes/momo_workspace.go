package routes

import (
	"github.com/Wei-Shaw/sub2api/internal/handler"
	"github.com/gin-gonic/gin"
)

func registerMomoWorkspaceRoutes(authenticated *gin.RouterGroup, h *handler.MomoWorkspaceHandler, heavy gin.HandlerFunc) {
	if h == nil {
		return
	}
	authenticated.GET("/momo/workspace", h.GetConfig)
	authenticated.POST("/momo/workspace", heavy, h.Open)
	authenticated.POST("/momo/session/authorize", heavy, h.Authorize)
}

func registerMomoSessionRoutes(public *gin.RouterGroup, h *handler.MomoWorkspaceHandler, exchangeLimit, checkLimit gin.HandlerFunc, guards ...gin.HandlerFunc) {
	if h == nil {
		return
	}
	login := public.Group("/momo/session", guards...)
	login.POST("/exchange", exchangeLimit, h.Exchange)
	login.POST("/check", checkLimit, h.Check)
}

func registerMomoWorkspaceAdminRoutes(admin *gin.RouterGroup, h *handler.MomoWorkspaceHandler, heavy gin.HandlerFunc) {
	if h != nil {
		admin.GET("/users/:id/momo-workspace", h.AdminConfig)
		admin.POST("/users/:id/momo-workspace/:action", heavy, h.Admin)
	}
}
