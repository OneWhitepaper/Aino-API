package handler

import (
	"bytes"
	"io"
	"net/http"

	pkghttputil "github.com/Wei-Shaw/sub2api/internal/pkg/httputil"
	middleware "github.com/Wei-Shaw/sub2api/internal/server/middleware"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
)

// GeminiImages adapts the existing desktop Images API to the native Gemini
// gateway, retaining its account selection, model mappings and usage billing.
func (h *GatewayHandler) GeminiImages(c *gin.Context) {
	key, ok := middleware.GetAPIKeyFromContext(c)
	if !ok || key == nil {
		imageTaskJSONError(c, http.StatusUnauthorized, "authentication_error", "Invalid API key")
		return
	}
	if !service.GroupAllowsImageGeneration(key.Group) {
		imageTaskJSONError(c, http.StatusForbidden, "permission_error", service.ImageGenerationPermissionMessage())
		return
	}
	if h.geminiCompatService == nil {
		imageTaskJSONError(c, http.StatusServiceUnavailable, "api_error", "Gemini image gateway is unavailable")
		return
	}
	body, err := pkghttputil.ReadRequestBodyWithPrealloc(c.Request)
	if err != nil {
		reqLog := requestLogger(c, "handler.gemini.images")
		if handleRequestBodyReadError(c, reqLog, err) {
			return
		}
		status, message := requestBodyReadFailure(reqLog, c.Request, err)
		imageTaskJSONError(c, status, "invalid_request_error", message)
		return
	}
	parsed, native, err := service.PrepareGeminiImagesRequest(c, body)
	if err != nil {
		imageTaskJSONError(c, http.StatusBadRequest, "invalid_request_error", err.Error())
		return
	}
	c.Set(ctxKeyInboundEndpoint, GetInboundEndpoint(c))
	setActualUpstreamEndpoint(c, EndpointGeminiModels)
	originalBody, originalType, originalLength, originalParams := c.Request.Body, c.Request.Header.Get("Content-Type"), c.Request.ContentLength, c.Params
	defer func() {
		c.Request.Body, c.Request.ContentLength, c.Params = originalBody, originalLength, originalParams
		c.Request.Header.Set("Content-Type", originalType)
	}()
	c.Request.Body = io.NopCloser(bytes.NewReader(native))
	c.Request.ContentLength = int64(len(native))
	c.Request.Header.Set("Content-Type", "application/json")
	c.Params = append(gin.Params(nil), c.Params...)
	c.Params = append(c.Params, gin.Param{Key: "modelAction", Value: "/" + parsed.Model + ":generateContent"})
	h.GeminiV1BetaModels(c)
}
