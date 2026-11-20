package routes

import (
	"github.com/Wei-Shaw/sub2api/internal/handler"
	"github.com/gin-gonic/gin"
)

func registerMomoOrganizationRoutes(parent *gin.RouterGroup, h *handler.MomoOrganizationHandler, heavy gin.HandlerFunc) {
	if h == nil {
		return
	}
	orgs := parent.Group("/momo/organizations")
	orgs.GET("", h.List)
	orgs.GET("/:organization_id/members", h.Members)
	orgs.POST("/:organization_id/open", heavy, h.Open)
	orgs.POST("/:organization_id/invitations", heavy, h.Invite)
	orgs.POST("/:organization_id/invitations/:invitation_id/accept", heavy, h.Accept)
	orgs.DELETE("/:organization_id/members/:member_id", heavy, h.Remove)
	orgs.GET("/:organization_id/billing.csv", heavy, h.Export)
}

func registerMomoOrganizationAdminRoutes(parent *gin.RouterGroup, h *handler.MomoOrganizationHandler, heavy gin.HandlerFunc) {
	if h != nil {
		parent.GET("/users/:id/momo-contracts", h.AdminContracts)
		parent.GET("/users/:id/momo-model-charges", heavy, h.RecentModelCharges)
		parent.POST("/momo/organizations", heavy, h.Create)
		parent.PUT("/momo/organizations/:organization_id", heavy, h.UpdateContract)
	}
}
