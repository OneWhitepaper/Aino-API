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
}

func registerMomoWorkspaceVerificationRoute(public *gin.RouterGroup, h *handler.MomoWorkspaceHandler, guards ...gin.HandlerFunc) {
	if h == nil {
		return
	}
	verification := public.Group("", guards...)
	verification.POST("/momo/workspace/verify", h.Verify)
}
