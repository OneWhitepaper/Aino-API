package handler

import (
	"bytes"
	"net/http"
	"strconv"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/pkg/response"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
)

type MomoOrganizationHandler struct {
	orgs *service.MomoOrganizationService
}

func NewMomoOrganizationHandler(orgs *service.MomoOrganizationService) *MomoOrganizationHandler {
	return &MomoOrganizationHandler{orgs: orgs}
}

func momoPathID(c *gin.Context, param string) (int64, bool) {
	id, err := strconv.ParseInt(c.Param(param), 10, 64)
	if err != nil || id <= 0 {
		response.BadRequest(c, "Invalid organization identifier.")
		return 0, false
	}
	return id, true
}

func (h *MomoOrganizationHandler) AdminContracts(c *gin.Context) {
	c.Header("Cache-Control", "no-store")
	id, ok := momoAdminUser(c)
	if !ok {
		return
	}
	items, err := h.orgs.AdminContracts(c.Request.Context(), id)
	if !response.ErrorFrom(c, err) {
		response.Success(c, items)
	}
}

func (h *MomoOrganizationHandler) RecentModelCharges(c *gin.Context) {
	c.Header("Cache-Control", "no-store")
	id, ok := momoAdminUser(c)
	if !ok {
		return
	}
	before, err := strconv.ParseInt(c.DefaultQuery("before_id", "0"), 10, 64)
	if err != nil || before < 0 {
		response.BadRequest(c, "Invalid settlement cursor.")
		return
	}
	items, err := h.orgs.RecentModelCharges(c.Request.Context(), id, before)
	if !response.ErrorFrom(c, err) {
		response.Success(c, items)
	}
}

func (h *MomoOrganizationHandler) List(c *gin.Context) {
	c.Header("Cache-Control", "no-store")
	actor, ok := momoUser(c)
	if !ok {
		return
	}
	items, err := h.orgs.List(c.Request.Context(), actor)
	if response.ErrorFrom(c, err) {
		return
	}
	invites, err := h.orgs.Invites(c.Request.Context(), actor)
	if !response.ErrorFrom(c, err) {
		response.Success(c, gin.H{"organizations": items, "invitations": invites})
	}
}

func (h *MomoOrganizationHandler) Create(c *gin.Context) {
	var spec service.MomoOrganizationContract
	if !momoReadRequest(c, &spec) {
		return
	}
	organization, payer, err := h.orgs.Create(c.Request.Context(), c.GetHeader("Idempotency-Key"), spec)
	if !response.ErrorFrom(c, err) {
		response.Success(c, gin.H{"organization": organization, "payer_user_id": payer})
	}
}

func (h *MomoOrganizationHandler) UpdateContract(c *gin.Context) {
	org, ok := momoPathID(c, "organization_id")
	if !ok {
		return
	}
	var spec service.MomoOrganizationContract
	if !momoReadRequest(c, &spec) {
		return
	}
	if !response.ErrorFrom(c, h.orgs.UpdateContract(c.Request.Context(), org, spec)) {
		response.Success(c, gin.H{"ok": true})
	}
}

func (h *MomoOrganizationHandler) Members(c *gin.Context) {
	actor, ok := momoUser(c)
	if !ok {
		return
	}
	org, ok := momoPathID(c, "organization_id")
	if !ok {
		return
	}
	items, err := h.orgs.Members(c.Request.Context(), org, actor)
	if !response.ErrorFrom(c, err) {
		response.Success(c, items)
	}
}

func (h *MomoOrganizationHandler) Open(c *gin.Context) {
	actor, ok := momoUser(c)
	if !ok {
		return
	}
	org, ok := momoPathID(c, "organization_id")
	if !ok {
		return
	}
	item, err := h.orgs.Open(c.Request.Context(), org, actor)
	if !response.ErrorFrom(c, err) {
		response.Success(c, item)
	}
}

func (h *MomoOrganizationHandler) Invite(c *gin.Context) {
	actor, ok := momoUser(c)
	if !ok {
		return
	}
	org, ok := momoPathID(c, "organization_id")
	if !ok {
		return
	}
	var input struct {
		UserID int64  `json:"user_id"`
		Role   string `json:"role"`
	}
	if !momoReadRequest(c, &input) {
		return
	}
	if !response.ErrorFrom(c, h.orgs.Invite(c.Request.Context(), org, actor, input.UserID, input.Role)) {
		response.Success(c, gin.H{"ok": true})
	}
}

func (h *MomoOrganizationHandler) Accept(c *gin.Context) {
	actor, ok := momoUser(c)
	if !ok {
		return
	}
	org, ok := momoPathID(c, "organization_id")
	if !ok {
		return
	}
	invite, ok := momoPathID(c, "invitation_id")
	if !ok {
		return
	}
	if !response.ErrorFrom(c, h.orgs.Accept(c.Request.Context(), org, invite, actor)) {
		response.Success(c, gin.H{"ok": true})
	}
}

func (h *MomoOrganizationHandler) Remove(c *gin.Context) {
	actor, ok := momoUser(c)
	if !ok {
		return
	}
	org, ok := momoPathID(c, "organization_id")
	if !ok {
		return
	}
	member, ok := momoPathID(c, "member_id")
	if !ok {
		return
	}
	if !response.ErrorFrom(c, h.orgs.Remove(c.Request.Context(), org, actor, member)) {
		response.Success(c, gin.H{"ok": true})
	}
}

func (h *MomoOrganizationHandler) Export(c *gin.Context) {
	c.Header("Cache-Control", "no-store")
	actor, ok := momoUser(c)
	if !ok {
		return
	}
	org, ok := momoPathID(c, "organization_id")
	if !ok {
		return
	}
	month, err := time.Parse("2006-01", c.Query("month"))
	if err != nil || month.Year() < 2020 || month.After(time.Now()) {
		response.BadRequest(c, "Use a UTC month in YYYY-MM format.")
		return
	}
	var content bytes.Buffer
	if !response.ErrorFrom(c, h.orgs.ExportBilling(c.Request.Context(), &content, org, actor, month)) {
		c.Header("Content-Disposition", `attachment; filename="momo-usage-`+month.Format("2006-01")+`.csv"`)
		c.Data(http.StatusOK, "text/csv; charset=utf-8", content.Bytes())
	}
}
