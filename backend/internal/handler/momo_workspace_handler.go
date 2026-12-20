package handler

import (
	"encoding/json"
	"io"
	"net/http"
	"strconv"
	"strings"

	"github.com/Wei-Shaw/sub2api/internal/pkg/response"
	"github.com/Wei-Shaw/sub2api/internal/server/middleware"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
)

type MomoWorkspaceHandler struct {
	workspaces *service.MomoWorkspaceService
	sessions   *service.MomoSessionService
}

func NewMomoWorkspaceHandler(workspaces *service.MomoWorkspaceService, sessions *service.MomoSessionService) *MomoWorkspaceHandler {
	return &MomoWorkspaceHandler{workspaces: workspaces, sessions: sessions}
}

func momoUser(c *gin.Context) (int64, bool) {
	subject, ok := middleware.GetAuthSubjectFromContext(c)
	if !ok || subject.UserID <= 0 {
		response.Unauthorized(c, "Sign in to OmniFlow to open MoMo bot.")
		return 0, false
	}
	return subject.UserID, true
}

func momoRequestToken(c *gin.Context) string {
	scheme, token, ok := strings.Cut(c.GetHeader("Authorization"), " ")
	if !ok || !strings.EqualFold(scheme, "Bearer") || token == "" || len(token) > 8192 || strings.ContainsAny(token, " \t\r\n") {
		response.ErrorFrom(c, service.ErrMomoSessionInvalid)
		return ""
	}
	return token
}

func momoReadRequest(c *gin.Context, out any) bool {
	if c.Request.URL.RawQuery != "" || c.Request.URL.ForceQuery {
		response.BadRequest(c, "Invalid MoMo request.")
		return false
	}
	body := http.MaxBytesReader(c.Writer, c.Request.Body, 1024)
	decoder := json.NewDecoder(body)
	decoder.DisallowUnknownFields()
	if decoder.Decode(out) != nil || decoder.Decode(new(any)) != io.EOF {
		response.BadRequest(c, "Invalid MoMo request.")
		return false
	}
	return true
}

func (h *MomoWorkspaceHandler) GetConfig(c *gin.Context) {
	c.Header("Cache-Control", "no-store")
	userID, ok := momoUser(c)
	if !ok {
		return
	}
	result, err := h.workspaces.CustomerConfig(c.Request.Context(), userID)
	if !response.ErrorFrom(c, err) {
		response.Success(c, result)
	}
}

func (h *MomoWorkspaceHandler) Open(c *gin.Context) {
	c.Header("Cache-Control", "no-store")
	userID, ok := momoUser(c)
	var body *struct{}
	if !ok || !momoReadRequest(c, &body) {
		return
	}
	if body == nil {
		response.BadRequest(c, "Invalid MoMo request.")
		return
	}
	result, err := h.workspaces.MakeReady(c.Request.Context(), userID)
	if !response.ErrorFrom(c, err) {
		response.Success(c, result)
	}
}

func (h *MomoWorkspaceHandler) Authorize(c *gin.Context) {
	c.Header("Cache-Control", "no-store")
	userID, ok := momoUser(c)
	if !ok {
		return
	}
	token := momoRequestToken(c)
	var body struct {
		Workspace string `json:"workspace"`
		State     string `json:"state"`
		Challenge string `json:"code_challenge"`
	}
	if token == "" || !momoReadRequest(c, &body) {
		return
	}
	callback, err := h.sessions.AuthorizeMomoSession(c.Request.Context(), userID, token, body.Workspace, body.State, body.Challenge)
	if !response.ErrorFrom(c, err) {
		response.Success(c, gin.H{"callback": callback})
	}
}

func (h *MomoWorkspaceHandler) Exchange(c *gin.Context) {
	c.Header("Cache-Control", "no-store")
	var body struct {
		Workspace string `json:"workspace"`
		Code      string `json:"code"`
		Verifier  string `json:"code_verifier"`
	}
	if !momoReadRequest(c, &body) {
		return
	}
	result, err := h.sessions.ExchangeMomoSession(c.Request.Context(), body.Workspace, body.Code, body.Verifier)
	if !response.ErrorFrom(c, err) {
		response.Success(c, result)
	}
}

func (h *MomoWorkspaceHandler) Check(c *gin.Context) {
	c.Header("Cache-Control", "no-store")
	var body struct {
		Workspace string `json:"workspace"`
	}
	token := momoRequestToken(c)
	if token == "" || !momoReadRequest(c, &body) {
		return
	}
	_, err := h.sessions.CheckMomoSession(c.Request.Context(), body.Workspace, token)
	if !response.ErrorFrom(c, err) {
		response.Success(c, gin.H{})
	}
}

func momoAdminUser(c *gin.Context) (int64, bool) {
	userID, err := strconv.ParseInt(c.Param("id"), 10, 64)
	if err != nil || userID <= 0 {
		response.BadRequest(c, "Invalid account ID.")
		return 0, false
	}
	return userID, true
}

func (h *MomoWorkspaceHandler) AdminConfig(c *gin.Context) {
	c.Header("Cache-Control", "no-store")
	userID, ok := momoAdminUser(c)
	if !ok {
		return
	}
	result, err := h.workspaces.AdminConfig(c.Request.Context(), userID)
	if !response.ErrorFrom(c, err) {
		response.Success(c, result)
	}
}

func (h *MomoWorkspaceHandler) Admin(c *gin.Context) {
	c.Header("Cache-Control", "no-store")
	userID, ok := momoAdminUser(c)
	if !ok {
		return
	}
	var body *struct{}
	if !momoReadRequest(c, &body) {
		return
	}
	if body == nil {
		response.BadRequest(c, "Invalid MoMo request.")
		return
	}
	action := c.Param("action")
	var result *service.MomoWorkspaceView
	var err error
	switch action {
	case "grant":
		middleware.SetAuditAction(c, "admin.momo_workspace.grant")
		result, err = h.workspaces.Grant(c.Request.Context(), userID)
	case "grant-trial":
		middleware.SetAuditAction(c, "admin.momo_workspace.grant_trial")
		result, err = h.workspaces.GrantTrial(c.Request.Context(), userID)
	case "status", "suspend", "resume", "revoke":
		middleware.SetAuditAction(c, "admin.momo_workspace."+action)
		result, err = h.workspaces.AdminOperate(c.Request.Context(), userID, action)
	default:
		err = service.ErrMomoWorkspaceState
	}
	if !response.ErrorFrom(c, err) {
		response.Success(c, result)
	}
}
