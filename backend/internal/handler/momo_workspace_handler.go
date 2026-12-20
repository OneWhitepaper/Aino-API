package handler

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/pkg/response"
	"github.com/Wei-Shaw/sub2api/internal/server/middleware"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
)

type MomoWorkspaceHandler struct {
	config config.MomoConfig
	client *http.Client
	grants momoWorkspaceGrantService
}

type momoWorkspaceGrantService interface {
	IssueMomoWorkspaceGrant(context.Context, string, int64) (string, error)
	VerifyMomoWorkspaceGrant(context.Context, string) (int64, error)
}

func NewMomoWorkspaceHandler(cfg *config.Config, auth *service.AuthService) *MomoWorkspaceHandler {
	var settings config.MomoConfig
	if cfg != nil {
		settings = cfg.Momo
	}
	if settings.Validate() != nil {
		settings = config.MomoConfig{}
	}
	h := &MomoWorkspaceHandler{config: settings, client: &http.Client{
		Timeout:       90 * time.Second,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}}
	if auth != nil {
		h.grants = auth
	}
	return h
}

func momoAuthenticated(c *gin.Context) bool {
	subject, ok := middleware.GetAuthSubjectFromContext(c)
	if !ok || subject.UserID <= 0 {
		response.Unauthorized(c, "Sign in to Aino to open MoMo bot.")
		return false
	}
	return true
}

func (h *MomoWorkspaceHandler) GetConfig(c *gin.Context) {
	c.Header("Cache-Control", "no-store")
	if momoAuthenticated(c) {
		response.Success(c, gin.H{"enabled": h.config.Enabled()})
	}
}

type momoWorkspaceResult struct {
	Reused    *bool `json:"reused"`
	Workspace struct {
		Slug   string `json:"slug"`
		URL    string `json:"url"`
		Status string `json:"status"`
	} `json:"workspace"`
}

var momoBearer = regexp.MustCompile(`(?i)^Bearer ([A-Za-z0-9._~-]+)$`)
var momoWorkspaceSlug = regexp.MustCompile(`^[a-z][a-z0-9-]{1,30}$`)

func momoRequestToken(c *gin.Context) string {
	token := momoBearer.FindStringSubmatch(c.GetHeader("Authorization"))
	if token == nil || len(token[1]) > 8192 {
		response.Unauthorized(c, "MoMo bot authorization is invalid or expired.")
		return ""
	}
	return token[1]
}

func momoEmptyRequest(c *gin.Context) bool {
	if c.Request.URL.RawQuery != "" || c.Request.URL.ForceQuery {
		response.BadRequest(c, "Workspace settings are managed by the operator.")
		return false
	}
	body, err := io.ReadAll(http.MaxBytesReader(c.Writer, c.Request.Body, 1024))
	if err != nil {
		response.Error(c, http.StatusRequestEntityTooLarge, "Workspace request is too large.")
		return false
	}
	var input map[string]json.RawMessage
	if json.Unmarshal(body, &input) != nil || input == nil || len(input) != 0 {
		response.BadRequest(c, "Workspace settings are managed by the operator.")
		return false
	}
	return true
}

func (h *MomoWorkspaceHandler) Verify(c *gin.Context) {
	c.Header("Cache-Control", "no-store")
	if !h.config.Enabled() {
		response.NotFound(c, "MoMo bot is not enabled.")
		return
	}
	token := momoRequestToken(c)
	if token == "" || !momoEmptyRequest(c) {
		return
	}
	if h.grants == nil {
		response.ErrorFrom(c, service.ErrServiceUnavailable)
		return
	}
	id, err := h.grants.VerifyMomoWorkspaceGrant(c.Request.Context(), token)
	if response.ErrorFrom(c, err) {
		return
	}
	response.Success(c, gin.H{"id": id})
}

func (h *MomoWorkspaceHandler) validDestination(result momoWorkspaceResult) bool {
	workspace := result.Workspace
	if result.Reused == nil || !momoWorkspaceSlug.MatchString(workspace.Slug) || (workspace.Status != "running" && workspace.Status != "suspended") {
		return false
	}
	u, err := url.Parse(workspace.URL)
	return err == nil && u.Scheme == "https" && u.Host == workspace.Slug+"."+h.config.WorkspaceDomain && u.User == nil && u.Path == "" && u.RawQuery == "" && !u.ForceQuery && !strings.Contains(workspace.URL, "#")
}

func (h *MomoWorkspaceHandler) Open(c *gin.Context) {
	c.Header("Cache-Control", "no-store")
	if !momoAuthenticated(c) {
		return
	}
	if !h.config.Enabled() {
		response.NotFound(c, "MoMo bot is not enabled.")
		return
	}
	token := momoRequestToken(c)
	if token == "" || !momoEmptyRequest(c) {
		return
	}
	if h.grants == nil {
		response.ErrorFrom(c, service.ErrServiceUnavailable)
		return
	}
	subject, _ := middleware.GetAuthSubjectFromContext(c)
	grant, err := h.grants.IssueMomoWorkspaceGrant(c.Request.Context(), token, subject.UserID)
	if response.ErrorFrom(c, err) {
		return
	}
	req, err := http.NewRequestWithContext(c.Request.Context(), http.MethodPost, h.config.FleetOrigin+"/aino/workspace", strings.NewReader("{}"))
	if err != nil {
		momoUnavailable(c)
		return
	}
	req.Header.Set("Authorization", "Bearer "+grant)
	req.Header.Set("Content-Type", "application/json")
	upstream, err := h.client.Do(req)
	if err != nil {
		momoUnavailable(c)
		return
	}
	defer upstream.Body.Close()
	if upstream.StatusCode == http.StatusUnauthorized {
		response.Unauthorized(c, "Sign in to Aino again to open MoMo bot.")
		return
	}
	if upstream.StatusCode != http.StatusOK {
		momoUnavailable(c)
		return
	}
	payload, err := io.ReadAll(io.LimitReader(upstream.Body, 65537))
	var result momoWorkspaceResult
	if err != nil || len(payload) > 65536 || json.Unmarshal(payload, &result) != nil || !h.validDestination(result) {
		momoUnavailable(c)
		return
	}
	response.Success(c, result)
}

func momoUnavailable(c *gin.Context) {
	response.Error(c, http.StatusBadGateway, "MoMo bot could not be opened. Try again or contact support.")
}
