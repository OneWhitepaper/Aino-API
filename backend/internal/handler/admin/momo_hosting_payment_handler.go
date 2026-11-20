package admin

import (
	"strconv"

	"github.com/Wei-Shaw/sub2api/internal/pkg/response"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
)

func (h *PaymentHandler) GetMomoHosting(c *gin.Context) {
	userID, err := strconv.ParseInt(c.DefaultQuery("user_id", "0"), 10, 64)
	beforeID, cursorErr := strconv.ParseInt(c.DefaultQuery("before_id", "0"), 10, 64)
	if err != nil || cursorErr != nil || userID < 0 || beforeID < 0 {
		response.BadRequest(c, "invalid hosting ledger filter")
		return
	}
	ctx := c.Request.Context()
	plans, err := h.paymentService.ListMomoHostingPlans(ctx, false)
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}
	var entitlement *service.MomoHostingEntitlement
	if userID > 0 {
		entitlement, err = h.paymentService.GetMomoHostingEntitlement(ctx, userID)
		if err != nil {
			response.ErrorFrom(c, err)
			return
		}
	}
	entries, err := h.paymentService.ListMomoHostingLedger(ctx, userID, beforeID, 50)
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}
	var next int64
	if len(entries) == 50 {
		next = entries[49].ID
	}
	c.Header("Cache-Control", "no-store")
	response.Success(c, gin.H{"plans": plans, "entitlement": entitlement, "ledger": entries, "next_before_id": next})
}

func (h *PaymentHandler) PublishMomoHostingPlan(c *gin.Context) {
	var body service.MomoHostingPlanInput
	if err := c.ShouldBindJSON(&body); err != nil {
		response.BadRequest(c, "invalid hosting plan")
		return
	}
	plan, err := h.paymentService.PublishMomoHostingPlan(c.Request.Context(), body)
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}
	response.Success(c, plan)
}

func (h *PaymentHandler) RetireMomoHostingPlan(c *gin.Context) {
	id, ok := parseIDParam(c, "id")
	if !ok {
		return
	}
	if err := h.paymentService.RetireMomoHostingPlan(c.Request.Context(), id); err != nil {
		response.ErrorFrom(c, err)
		return
	}
	response.Success(c, gin.H{"id": id})
}
