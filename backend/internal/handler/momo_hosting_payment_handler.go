package handler

import (
	"strconv"

	"github.com/Wei-Shaw/sub2api/internal/pkg/response"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
)

func (h *PaymentHandler) GetMomoHosting(c *gin.Context) {
	subject, ok := requireAuth(c)
	if !ok {
		return
	}
	beforeID, err := strconv.ParseInt(c.DefaultQuery("before_id", "0"), 10, 64)
	if err != nil || beforeID < 0 {
		response.BadRequest(c, "invalid hosting ledger cursor")
		return
	}
	ctx := c.Request.Context()
	plans := []service.MomoHostingPlan{}
	purchasable, err := h.paymentService.MomoHostingPurchasable(ctx, subject.UserID)
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}
	if purchasable && h.configService.IsPaymentEnabled(ctx) {
		plans, err = h.paymentService.ListMomoHostingPlans(ctx, true)
		if err != nil {
			response.ErrorFrom(c, err)
			return
		}
	}
	entitlement, err := h.paymentService.GetMomoHostingEntitlement(ctx, subject.UserID)
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}
	entries, err := h.paymentService.ListMomoHostingLedger(ctx, subject.UserID, beforeID, 20)
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}
	var next int64
	if len(entries) == 20 {
		next = entries[19].ID
	}
	c.Header("Cache-Control", "no-store")
	response.Success(c, gin.H{"plans": plans, "entitlement": entitlement, "ledger": entries, "next_before_id": next})
}
