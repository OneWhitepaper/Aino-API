//go:build unit

package service

import (
	"bytes"
	"context"
	"encoding/base64"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
	"github.com/tidwall/sjson"
)

const bridgePNG = "iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAQAAAC1HAwCAAAAC0lEQVR42mP8/x8AAwMCAO+aWZkAAAAASUVORK5CYII="

func geminiBridgeContext(body, endpoint, contentType string) (*gin.Context, *httptest.ResponseRecorder) {
	rec := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(rec)
	c.Request = httptest.NewRequest(http.MethodPost, endpoint, strings.NewReader(body))
	c.Request.Header.Set("Content-Type", contentType)
	return c, rec
}

func TestGeminiImagesBridgeGenerationPreservesUsageAndBilling(t *testing.T) {
	body := `{"model":"gemini-3-pro-image-preview","prompt":"a banana","size":"1536x1024","n":1,"response_format":"b64_json"}`
	c, rec := geminiBridgeContext(body, "/v1/images/generations", "application/json")
	parsed, native, err := PrepareGeminiImagesRequest(c, []byte(body))
	require.NoError(t, err)
	require.Equal(t, "gemini-3-pro-image-preview", parsed.Model)
	require.Equal(t, "a banana", gjson.GetBytes(native, "contents.0.parts.0.text").String())
	require.Equal(t, "3:2", gjson.GetBytes(native, "generationConfig.imageConfig.aspectRatio").String())
	upstream := &geminiCompatHTTPUpstreamStub{response: &http.Response{StatusCode: 200, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(`{"modelVersion":"gemini-3-pro-image-preview","candidates":[{"content":{"parts":[{"thought":true,"inlineData":{"mimeType":"image/png","data":"` + bridgePNG + `"}},{"inlineData":{"mimeType":"image/png","data":"` + bridgePNG + `"}}]}}],"usageMetadata":{"promptTokenCount":7,"candidatesTokenCount":9}}`))}}
	svc := &GeminiMessagesCompatService{httpUpstream: upstream, cfg: &config.Config{}}
	result, err := svc.ForwardNative(c.Request.Context(), c, geminiPoolModeAPIKeyAccount(), parsed.Model, "generateContent", false, native)
	require.NoError(t, err)
	require.Equal(t, 1, upstream.calls)
	require.Equal(t, 1, result.ImageCount, "thought images must not be billed as delivered images")
	require.True(t, result.ImageEndpoint)
	require.Equal(t, 7, result.Usage.InputTokens)
	require.Equal(t, 9, result.Usage.OutputTokens)
	require.Equal(t, bridgePNG, gjson.Get(rec.Body.String(), "data.0.b64_json").String())
	require.Equal(t, "1x1", gjson.Get(rec.Body.String(), "data.0.size").String())
	require.False(t, gjson.Get(rec.Body.String(), "candidates").Exists())
}

func TestGeminiImagesBridgeEditsAcceptInlineAndMultipart(t *testing.T) {
	var multipartBody bytes.Buffer
	writer := multipart.NewWriter(&multipartBody)
	require.NoError(t, writer.WriteField("model", "gemini-3-pro-image-preview"))
	require.NoError(t, writer.WriteField("prompt", "make it blue"))
	part, err := writer.CreateFormFile("image[]", "input.png")
	require.NoError(t, err)
	png, err := base64.StdEncoding.DecodeString(bridgePNG)
	require.NoError(t, err)
	_, err = part.Write(png)
	require.NoError(t, err)
	require.NoError(t, writer.Close())
	for _, tt := range []struct{ body, contentType string }{
		{`{"model":"gemini-3-pro-image-preview","prompt":"make it blue","images":[{"image_url":"data:image/png;base64,` + bridgePNG + `"}]}`, "application/json"},
		{multipartBody.String(), writer.FormDataContentType()},
	} {
		c, _ := geminiBridgeContext(tt.body, "/v1/images/edits", tt.contentType)
		_, native, err := PrepareGeminiImagesRequest(c, []byte(tt.body))
		require.NoError(t, err)
		require.Equal(t, bridgePNG, gjson.GetBytes(native, "contents.0.parts.1.inlineData.data").String())
		require.Equal(t, "image/png", gjson.GetBytes(native, "contents.0.parts.1.inlineData.mimeType").String())
	}
}

func TestGeminiImagesBridgeRejectsUnsupportedOrAmbiguousOptions(t *testing.T) {
	for _, extra := range []string{`,"n":2`, `,"n":1.5`, `,"stream":true`, `,"mask":{}`, `,"quality":"high"`, `,"size":"bogus"`, `,"output_format":"jpeg"`, `,"partial_images":2`} {
		t.Run(extra, func(t *testing.T) {
			body := `{"model":"gemini-3-pro-image-preview","prompt":"tree"` + extra + `}`
			c, _ := geminiBridgeContext(body, "/v1/images/generations", "application/json")
			_, _, err := PrepareGeminiImagesRequest(c, []byte(body))
			require.Error(t, err)
		})
	}
}

func TestGeminiImagesBridgeRejectsMissingOrInvalidResults(t *testing.T) {
	for name, response := range map[string]string{
		"text":         geminiImageResponse(`{"text":"cannot generate"}`),
		"blocked":      `{"promptFeedback":{"blockReason":"SAFETY"}}`,
		"invalid":      geminiImageResponse(`{"inlineData":{"mimeType":"image/png","data":"badbase64"}}`),
		"truncated":    geminiImageResponse(`{"inlineData":{"mimeType":"image/png","data":"` + geminiTestPNG + `"}}`),
		"thought only": geminiImageResponse(`{"thought":true,"inlineData":{"mimeType":"image/png","data":"` + bridgePNG + `"}}`),
	} {
		t.Run(name, func(t *testing.T) {
			body := `{"model":"gemini-3-pro-image-preview","prompt":"tree"}`
			c, rec := geminiBridgeContext(body, "/v1/images/generations", "application/json")
			parsed, native, err := PrepareGeminiImagesRequest(c, []byte(body))
			require.NoError(t, err)
			svc := &GeminiMessagesCompatService{cfg: &config.Config{}, httpUpstream: &geminiCompatHTTPUpstreamStub{response: &http.Response{StatusCode: 200, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(response))}}}
			result, err := svc.ForwardNative(context.Background(), c, geminiPoolModeAPIKeyAccount(), parsed.Model, "generateContent", false, native)
			require.Error(t, err)
			require.Nil(t, result, "an unusable image response must not be billed as a successful image")
			require.Equal(t, http.StatusBadGateway, rec.Code)
			require.NotEmpty(t, gjson.Get(rec.Body.String(), "error.message").String())
		})
	}
}

func TestGeminiImagesBridgeFundingBindsConvertedBodyAndModel(t *testing.T) {
	body := `{"model":"gemini-3-pro-image-preview","prompt":"tree"}`
	c, _ := geminiBridgeContext(body, "/v1/images/generations", "application/json")
	_, native, err := PrepareGeminiImagesRequest(c, []byte(body))
	require.NoError(t, err)
	plan := &FundingRequestPlan{Kind: FundingRequestImage, ImageEndpoint: true, Count: 1, Model: "gemini-3-pro-image-preview", BodyBytes: len(body)*2 + 65536}
	ctx := WithFundingDispatchGuard(c.Request.Context(), "image-operation", func(context.Context) error { return nil }, nil)
	guard := ctx.Value(fundingDispatchKey{}).(*fundingDispatchGuard)
	guard.plan = plan
	svc := &GeminiMessagesCompatService{}
	converted, err := svc.prepareGeminiImagesDispatch(ctx, c, geminiPoolModeAPIKeyAccount(), "gemini-3.1-flash-image-preview", native)
	require.NoError(t, err)
	request := func(path string, body []byte) *http.Request {
		req := httptest.NewRequest(http.MethodPost, path, bytes.NewReader(body)).WithContext(ctx)
		req.Header.Set("Content-Type", "application/json")
		return req
	}
	path := "/v1beta/models/gemini-3.1-flash-image-preview:generateContent"
	require.NoError(t, ValidateFundingDispatchRequest(request(path, converted)))
	altered, err := sjson.SetBytes(converted, "generationConfig.candidateCount", 2)
	require.NoError(t, err)
	require.Error(t, ValidateFundingDispatchRequest(request(path, altered)))
	require.Error(t, ValidateFundingDispatchRequest(request("/v1beta/models/other:generateContent", converted)))
	require.Error(t, ValidateFundingDispatchRequest(request("/v1beta/models/gemini-3.1-flash-image-preview:streamGenerateContent", converted)))
	wrapped := []byte(`{"model":"gemini-3.1-flash-image-preview","request":` + string(converted) + `}`)
	require.NoError(t, ValidateFundingDispatchRequest(request("/v1internal:streamGenerateContent", wrapped)))
	require.NoError(t, BeginFundingDispatch(ctx))
	require.Error(t, BeginFundingDispatch(ctx), "conversion must not authorize another inference dispatch")
	_, err = svc.prepareGeminiImagesDispatch(ctx, c, geminiPoolModeAPIKeyAccount(), "other", native)
	require.Error(t, err)
}

func TestGeminiImagesBridgeUnmarkedFundingCannotUseNativePath(t *testing.T) {
	plan := &FundingRequestPlan{Kind: FundingRequestImage, ImageEndpoint: true, Count: 1, Model: "gemini-3-pro-image-preview", BodyBytes: 65536}
	req := httptest.NewRequest(http.MethodPost, "/v1beta/models/gemini-3-pro-image-preview:generateContent", strings.NewReader(`{"contents":[{"parts":[{"text":"tree"}]}],"generationConfig":{"candidateCount":1,"responseModalities":["IMAGE"]}}`))
	req.Header.Set("Content-Type", "application/json")
	require.Error(t, validateFundingRequestPlan(req, plan), "an ordinary image plan is not proof of trusted conversion")
}

func TestGeminiImagesBridgeOAuthAggregatesNativeStream(t *testing.T) {
	body := `{"model":"gemini-3-pro-image-preview","prompt":"tree","response_format":"url"}`
	c, rec := geminiBridgeContext(body, "/v1/images/generations", "application/json")
	parsed, native, err := PrepareGeminiImagesRequest(c, []byte(body))
	require.NoError(t, err)
	response := `data: {"response":{"candidates":[{"content":{"parts":[{"inlineData":{"mimeType":"image/png","data":"` + bridgePNG + `"}}]},"finishReason":"STOP"}],"usageMetadata":{"promptTokenCount":7,"candidatesTokenCount":9}}}` + "\n\n"
	upstream := &geminiCompatHTTPUpstreamStub{response: &http.Response{StatusCode: 200, Header: http.Header{"Content-Type": []string{"text/event-stream"}}, Body: io.NopCloser(strings.NewReader(response))}}
	svc := &GeminiMessagesCompatService{httpUpstream: upstream, cfg: &config.Config{}, tokenProvider: &GeminiTokenProvider{}}
	account := &Account{ID: 1, Platform: PlatformGemini, Type: AccountTypeOAuth, Credentials: map[string]any{"access_token": "test-token", "project_id": "project"}}
	result, err := svc.ForwardNative(c.Request.Context(), c, account, parsed.Model, "generateContent", false, native)
	require.NoError(t, err)
	require.Equal(t, 1, result.ImageCount)
	require.Equal(t, "data:image/png;base64,"+bridgePNG, gjson.Get(rec.Body.String(), "data.0.url").String())
	require.Equal(t, 7, result.Usage.InputTokens)
}

type geminiBridgeDownloadStub struct {
	HTTPUpstream
	calls int
	req   *http.Request
	proxy string
}

func (u *geminiBridgeDownloadStub) Do(req *http.Request, proxy string, _ int64, _ int) (*http.Response, error) {
	u.calls++
	u.req, u.proxy = req, proxy
	data, _ := base64.StdEncoding.DecodeString(bridgePNG)
	return &http.Response{StatusCode: 200, Header: http.Header{}, Body: io.NopCloser(bytes.NewReader(data))}, nil
}

func TestGeminiImagesBridgeRemoteEditUsesSafeDownloadWithoutSpendingDispatch(t *testing.T) {
	body := `{"model":"banana-alias","prompt":"tree","images":[{"image_url":"https://cdn.example.com/input.png"}]}`
	c, _ := geminiBridgeContext(body, "/v1/images/edits", "application/json")
	_, native, err := PrepareGeminiImagesRequest(c, []byte(body))
	require.NoError(t, err)
	upstream := &geminiBridgeDownloadStub{}
	cfg := &config.Config{}
	svc := &GeminiMessagesCompatService{cfg: cfg, httpUpstream: upstream}
	account := geminiPoolModeAPIKeyAccount()
	proxyID := int64(3)
	account.ProxyID, account.Proxy = &proxyID, &Proxy{Protocol: "http", Host: "127.0.0.1", Port: 7890}
	ctx := WithFundingDispatchGuard(c.Request.Context(), "image-edit", func(context.Context) error { return nil }, nil)
	guard := ctx.Value(fundingDispatchKey{}).(*fundingDispatchGuard)
	guard.plan = &FundingRequestPlan{Kind: FundingRequestImage, ImageEndpoint: true, Model: "banana-alias", Count: 1}
	converted, err := svc.prepareGeminiImagesDispatch(ctx, c, account, "gemini-3-pro-image-preview", native)
	require.NoError(t, err)
	require.Equal(t, bridgePNG, gjson.GetBytes(converted, "contents.0.parts.1.inlineData.data").String())
	require.Equal(t, http.MethodGet, upstream.req.Method)
	require.True(t, HTTPUpstreamPublicHostsOnly(upstream.req.Context()))
	require.Equal(t, "http://127.0.0.1:7890", upstream.proxy)
	require.Empty(t, upstream.req.Header.Get("Authorization"))
	require.Empty(t, upstream.req.Header.Get("x-goog-api-key"))
	require.Zero(t, guard.count)
	require.GreaterOrEqual(t, guard.plan.BodyBytes, len(converted))
	_, err = svc.prepareGeminiImagesDispatch(ctx, c, account, "gemini-3-pro-image-preview", native)
	require.NoError(t, err)
	require.Equal(t, 1, upstream.calls, "an account retry must reuse exactly the same validated input bytes")
}

func TestGeminiImagesBridgeRemoteEditRejectsPrivateDestination(t *testing.T) {
	for _, url := range []string{"http://127.0.0.1/private", "http://169.254.169.254/metadata", "file:///etc/passwd"} {
		body := `{"model":"banana-alias","prompt":"tree","images":[{"image_url":"` + url + `"}]}`
		c, _ := geminiBridgeContext(body, "/v1/images/edits", "application/json")
		_, native, err := PrepareGeminiImagesRequest(c, []byte(body))
		require.NoError(t, err)
		upstream := &geminiBridgeDownloadStub{}
		svc := &GeminiMessagesCompatService{cfg: &config.Config{}, httpUpstream: upstream}
		_, err = svc.prepareGeminiImagesDispatch(c.Request.Context(), c, geminiPoolModeAPIKeyAccount(), "banana-alias", native)
		require.Error(t, err)
		require.Zero(t, upstream.calls)
	}
}

func TestGeminiImagesBridgeTokenFundingUsesFinalNativeModelBounds(t *testing.T) {
	account := fundingEnvelopeAccount("gemini-3-pro-image-preview", UpstreamModelMetadata{ContextWindow: 100000, MaxOutputTokens: 20000, OutputModalities: []string{"image"}})
	plan := &FundingRequestPlan{Kind: FundingRequestImage, Model: "banana-alias", ImageEndpoint: true, ImageTokenPricing: true, NeedsModelBounds: true, FullContext: true, Count: 1, GeminiImagesModel: "gemini-3-pro-image-preview", GeminiImagesBodySHA256: "trusted-conversion"}
	require.NoError(t, applyFundingAccountEnvelope(context.Background(), account, plan))
	require.True(t, plan.ProviderBound)
	require.Equal(t, 100000, plan.InputTokens)
	require.Equal(t, 20000, plan.OutputTokens)
}
