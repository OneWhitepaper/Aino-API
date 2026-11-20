package middleware

import (
	"context"
	"net/http"
	"strings"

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
