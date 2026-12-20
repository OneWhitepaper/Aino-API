package middleware

import (
	"context"
	"net/http"
	"strings"

	infraerrors "github.com/Wei-Shaw/sub2api/internal/pkg/errors"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
)

type momoModelAccess interface {
	AuthorizeMomoModel(context.Context, *service.APIKey, string) error
}

func enforceMomoModel(c *gin.Context, key *service.APIKey, access momoModelAccess) bool {
	if !service.IsMomoWorkspaceModelKey(key) {
		if key != nil && key.User.IsWorkspacePayer() {
			AbortWithError(c, http.StatusForbidden, "MOMO_MODEL_SCOPE", "The workspace wallet is limited to MoMo chat")
			return false
		}
		return true
	}
	if c.Request.Method != http.MethodPost || c.Request.URL.Path != "/v1/chat/completions" || c.Request.URL.RawQuery != "" || c.Request.Header.Get("Upgrade") != "" {
		AbortWithError(c, http.StatusForbidden, "MOMO_MODEL_SCOPE", "MoMo authorization is limited to workspace chat")
		return false
	}
	model := c.Request.Header.Values("X-Aino-Model-ID")
	operation := c.Request.Header.Values("X-Aino-Operation-ID")
	if len(model) != 1 || strings.TrimSpace(model[0]) == "" || len(model[0]) > 128 || len(operation) != 1 || !service.ValidDesktopUsageID(operation[0]) {
		AbortWithError(c, http.StatusBadRequest, "MOMO_MODEL_REQUEST_INVALID", "MoMo chat requires its assigned model and an operation identifier")
		return false
	}
	if access == nil {
		abortDesktopRouteError(c, service.ErrMomoWorkspaceDisabled)
		return false
	}
	if err := access.AuthorizeMomoModel(c.Request.Context(), key, model[0]); err != nil {
		abortDesktopRouteError(c, err)
		return false
	}
	return true
}

// Workspace chat uses the OpenAI-compatible error envelope, just like its successful
// responses. A flat portal error would hide the funding decision behind a generic UI message.
func abortRequestFundingError(c *gin.Context, key *service.APIKey, err error) {
	status, code, message := infraerrors.Code(err), infraerrors.Reason(err), infraerrors.Message(err)
	if !service.IsMomoWorkspaceModelKey(key) {
		AbortWithError(c, status, code, message)
		return
	}
	kind := "invalid_request_error"
	switch code {
	case "MOMO_MONTHLY_BUDGET_EXCEEDED":
		kind = "insufficient_quota"
		message = "This message would exceed your organization's monthly model budget. Contact the person who manages billing in OmniFlow."
	case "FUNDING_UNAVAILABLE":
		kind = "insufficient_quota"
		message = "This workspace cannot pay for this model. Check the workspace wallet balance and model access in OmniFlow."
	case "FUNDING_MODEL_LIMITS_UNAVAILABLE":
		message = "The cost of this message could not be verified. Try a text-only message or contact your workspace administrator."
	}
	c.AbortWithStatusJSON(status, gin.H{"error": gin.H{"message": message, "type": kind, "code": code}})
}
