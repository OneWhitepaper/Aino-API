//go:build unit

package handler

import (
	"context"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

const handlerBridgePNG = "iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAQAAAC1HAwCAAAAC0lEQVR42mP8/x8AAwMCAO+aWZkAAAAASUVORK5CYII="

type geminiImagesHandlerUpstream struct {
	service.HTTPUpstream
	calls    int
	req      *http.Request
	body     []byte
	response string
}

func (u *geminiImagesHandlerUpstream) Do(req *http.Request, _ string, _ int64, _ int) (*http.Response, error) {
	u.calls++
	u.req = req
	u.body, _ = io.ReadAll(req.Body)
	return &http.Response{StatusCode: http.StatusOK, Header: http.Header{"Content-Type": []string{"application/json"}}, Body: io.NopCloser(strings.NewReader(u.response))}, nil
}

func newGeminiImagesHandlerEnv(t *testing.T) (*cachedBillingEnv, *geminiImagesHandlerUpstream) {
	t.Helper()
	env := newCachedBillingEnv(t, 500, 900)
	price := 0.04
	env.group.AllowImageGeneration, env.group.ImageCountBilling = true, true
	env.group.ImagePrice1K = &price
	env.group.RateMultiplier = 2
	env.accounts[900].Credentials["model_mapping"] = map[string]any{"banana-alias": "gemini-3-pro-image-preview"}
	up := &geminiImagesHandlerUpstream{response: `{"candidates":[{"content":{"parts":[{"inlineData":{"mimeType":"image/png","data":"` + handlerBridgePNG + `"}}]},"finishReason":"STOP"}],"usageMetadata":{"promptTokenCount":7,"candidatesTokenCount":9}}`}
	env.h.geminiCompatService = service.NewGeminiMessagesCompatService(&cachedBillingAccountRepo{accounts: env.accounts}, nil, nil, nil, nil, nil, up, nil, &config.Config{})
	return env, up
}

func TestGeminiImagesHandlerKeepsDesktopContractAndBillsGroupPrice(t *testing.T) {
	env, up := newGeminiImagesHandlerEnv(t)
	rec := env.serve(http.MethodPost, "/v1/images/generations", `{"model":"banana-alias","prompt":"tree","response_format":"b64_json"}`, nil, func(c *gin.Context) {
		c.Request.Header.Set("Content-Type", "application/json")
		env.h.GeminiImages(c)
	})
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	require.Equal(t, handlerBridgePNG, gjson.Get(rec.Body.String(), "data.0.b64_json").String())
	require.Equal(t, "banana-alias", gjson.Get(rec.Body.String(), "model").String())
	require.Equal(t, 1, up.calls)
	require.Contains(t, up.req.URL.Path, "gemini-3-pro-image-preview:generateContent")
	require.Equal(t, "tree", gjson.GetBytes(up.body, "contents.0.parts.0.text").String())
	require.Equal(t, []float64{0.04}, env.waitForUsage(t, 1))
	usage := env.usage.first()
	require.InDelta(t, 0.08, usage.ActualCost, 1e-9)
	require.Equal(t, EndpointImagesGenerations, *usage.InboundEndpoint)
	require.Equal(t, EndpointGeminiModels, *usage.UpstreamEndpoint)
	require.Equal(t, 1, usage.ImageCount)
}

func TestGeminiImagesHandlerDoesNotBillBlockedImage(t *testing.T) {
	env, up := newGeminiImagesHandlerEnv(t)
	up.response = `{"promptFeedback":{"blockReason":"SAFETY"}}`
	rec := env.serve(http.MethodPost, "/v1/images/generations", `{"model":"banana-alias","prompt":"tree"}`, nil, env.h.GeminiImages)
	require.Equal(t, http.StatusBadGateway, rec.Code, rec.Body.String())
	require.Equal(t, 1, up.calls)
	require.Empty(t, env.usage.totals())
}

func TestGeminiImagesHandlerPreservesImagePermission(t *testing.T) {
	env, up := newGeminiImagesHandlerEnv(t)
	env.group.AllowImageGeneration = false
	rec := env.serve(http.MethodPost, "/v1/images/generations", `{"model":"banana-alias","prompt":"tree"}`, nil, env.h.GeminiImages)
	require.Equal(t, http.StatusForbidden, rec.Code)
	require.Zero(t, up.calls)
	require.Empty(t, env.usage.totals())
}

func TestGeminiImagesAsyncTaskCompletesAndBillsOnce(t *testing.T) {
	env, up := newGeminiImagesHandlerEnv(t)
	store := &asyncImageMemoryStore{tasks: make(map[string]*service.ImageTaskRecord)}
	tasks := service.NewImageTaskServiceWithUploader(store, nil, time.Hour, time.Minute)
	async := ProvideAsyncImageHandler(tasks, nil, env.h)
	rec := env.serve(http.MethodPost, "/v1/images/generations/async", `{"model":"banana-alias","prompt":"tree","quality":"auto"}`, nil, func(c *gin.Context) {
		c.Request.Header.Set("Content-Type", "application/json")
		async.Submit(c)
	})
	require.Equal(t, http.StatusAccepted, rec.Code, rec.Body.String())
	taskID := gjson.Get(rec.Body.String(), "id").String()
	require.NotEmpty(t, taskID)
	require.Eventually(t, func() bool {
		task, err := tasks.Get(context.Background(), service.ImageTaskOwner{UserID: env.apiKey.UserID, APIKeyID: env.apiKey.ID}, taskID)
		return err == nil && task.Status == service.ImageTaskStatusCompleted
	}, time.Second, 10*time.Millisecond)
	task, err := tasks.Get(context.Background(), service.ImageTaskOwner{UserID: env.apiKey.UserID, APIKeyID: env.apiKey.ID}, taskID)
	require.NoError(t, err)
	require.Equal(t, handlerBridgePNG, gjson.GetBytes(task.Result, "data.0.b64_json").String())
	require.Equal(t, []float64{0.04}, env.usage.totals())
	require.Equal(t, 1, up.calls)
}

func TestGeminiImagesAsyncRejectsUnsupportedOptionsBeforeCreatingTask(t *testing.T) {
	env, up := newGeminiImagesHandlerEnv(t)
	store := &asyncImageMemoryStore{tasks: make(map[string]*service.ImageTaskRecord)}
	async := ProvideAsyncImageHandler(service.NewImageTaskServiceWithUploader(store, nil, time.Hour, time.Minute), nil, env.h)
	rec := env.serve(http.MethodPost, "/v1/images/generations/async", `{"model":"banana-alias","prompt":"tree","n":2}`, nil, async.Submit)
	require.Equal(t, http.StatusBadRequest, rec.Code)
	require.Empty(t, store.tasks)
	require.Zero(t, up.calls)
}
