package service

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"sync/atomic"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/tidwall/gjson"
	"github.com/tidwall/sjson"
)

const geminiImagesBridgeKey = "gemini_images_bridge"
const geminiImagesMaxInputs = 14
const geminiImagesMaxBodyBytes = 20 << 20

type geminiImagesBridge struct {
	request *OpenAIImagesRequest
	// Downloads belong to this request, so retrying account selection does not
	// fetch an edited URL again or change the authorized input.
	inputBody   []byte
	outputSizes []string
}

func IsGeminiImagesRequest(c *gin.Context) bool { return geminiImagesBridgeFromContext(c) != nil }

func geminiImagesBridgeFromContext(c *gin.Context) *geminiImagesBridge {
	if c == nil {
		return nil
	}
	value, _ := c.Get(geminiImagesBridgeKey)
	bridge, _ := value.(*geminiImagesBridge)
	return bridge
}

// PrepareGeminiImagesRequest keeps the desktop's Images API contract while
// constructing a single native Gemini image operation. Unknown model aliases
// are supported; authentication, group allowlists and mappings remain enforced
// by the existing gateway middleware and Gemini handler.
func PrepareGeminiImagesRequest(c *gin.Context, body []byte) (*OpenAIImagesRequest, []byte, error) {
	parsed, err := ParseGeminiImagesRequest(c, body)
	if err != nil {
		return nil, nil, err
	}
	parts := []any{map[string]any{"text": parsed.Prompt}}
	for _, upload := range parsed.Uploads {
		encoded, mimeType, err := geminiImagesInlineData(upload.Data)
		if err != nil {
			return nil, nil, err
		}
		parts = append(parts, map[string]any{"inlineData": map[string]any{"mimeType": mimeType, "data": encoded}})
	}
	for _, rawURL := range parsed.InputImageURLs {
		if strings.HasPrefix(strings.ToLower(rawURL), "data:") {
			header, payload, ok := strings.Cut(rawURL, ",")
			if !ok || !strings.HasSuffix(strings.ToLower(header), ";base64") {
				return nil, nil, errors.New("input image data URL must use base64")
			}
			data, err := base64.StdEncoding.DecodeString(payload)
			if err != nil {
				return nil, nil, errors.New("invalid input image data URL")
			}
			encoded, mimeType, err := geminiImagesInlineData(data)
			if err != nil {
				return nil, nil, err
			}
			parts = append(parts, map[string]any{"inlineData": map[string]any{"mimeType": mimeType, "data": encoded}})
		} else {
			// Resolved to validated inline bytes through the selected account's
			// proxy before dispatch. Never pass arbitrary file handles upstream.
			parts = append(parts, map[string]any{"fileData": map[string]any{"fileUri": rawURL}})
		}
	}
	imageConfig, err := geminiImagesSizeConfig(parsed.Size)
	if err != nil {
		return nil, nil, err
	}
	generation := map[string]any{"candidateCount": 1, "responseModalities": []string{"TEXT", "IMAGE"}}
	if len(imageConfig) > 0 {
		generation["imageConfig"] = imageConfig
	}
	native, err := json.Marshal(map[string]any{"contents": []any{map[string]any{"role": "user", "parts": parts}}, "generationConfig": generation})
	if err != nil {
		return nil, nil, err
	}
	if len(native) > geminiImagesMaxBodyBytes {
		return nil, nil, errors.New("Gemini image request exceeds the 20 MB inline limit")
	}
	c.Set(geminiImagesBridgeKey, &geminiImagesBridge{request: parsed})
	return parsed, native, nil
}

// ParseGeminiImagesRequest validates synchronous and asynchronous submissions
// without constructing an extra base64 body during task admission or moderation.
func ParseGeminiImagesRequest(c *gin.Context, body []byte) (*OpenAIImagesRequest, error) {
	parsed, err := parseImagesRequest(c, body, false)
	if err != nil {
		return nil, err
	}
	if err = ValidateGeminiImagesRequest(parsed); err != nil {
		return nil, err
	}
	// The shared Images parser historically truncates fractional JSON n values.
	// Native Gemini image calls authorize exactly one output, never a batch.
	if !parsed.Multipart {
		if n := gjson.GetBytes(body, "n"); n.Exists() && n.Raw != "1" {
			return nil, errors.New("Gemini Images API requires n=1")
		}
	}
	return parsed, nil
}

func ValidateGeminiImagesRequest(p *OpenAIImagesRequest) error {
	if p == nil || !p.ExplicitModel || !IsSafeGeminiModelPathSegment(p.Model) {
		return errors.New("a valid Gemini image model is required")
	}
	if p.Prompt == "" {
		return errors.New("prompt is required")
	}
	if p.N != 1 {
		return errors.New("Gemini Images API requires n=1")
	}
	if p.Stream {
		return errors.New("Gemini Images API supports non-streaming requests; use async image tasks for long operations")
	}
	if p.ResponseFormat != "" && p.ResponseFormat != "b64_json" && p.ResponseFormat != "url" {
		return errors.New("response_format must be b64_json or url")
	}
	if p.HasMask || p.MarkupImageURL != "" || p.MarkupUpload != nil {
		return errors.New("Gemini image editing does not support masks or markup")
	}
	if p.Quality != "" && p.Quality != "auto" || p.Background != "" && p.Background != "auto" || p.OutputFormat != "" && p.OutputFormat != "png" || p.Complexity != "" || p.Moderation != "" && p.Moderation != "auto" || p.InputFidelity != "" || p.Style != "" || p.OutputCompression != nil || p.PartialImages != nil || p.FrameCount != nil || p.FrameDurationMS != nil || p.SVG != nil {
		return errors.New("this image option has no Gemini equivalent; use size to select image resolution")
	}
	if len(p.Uploads)+len(p.InputImageURLs) > geminiImagesMaxInputs {
		return fmt.Errorf("Gemini image editing supports at most %d input images", geminiImagesMaxInputs)
	}
	_, err := geminiImagesSizeConfig(p.Size)
	return err
}

func geminiImagesSizeConfig(size string) (map[string]string, error) {
	size = strings.ToLower(strings.TrimSpace(size))
	if size == "" || size == "auto" {
		return map[string]string{"imageSize": "1K"}, nil
	}
	if size == "1k" || size == "2k" || size == "4k" {
		return map[string]string{"imageSize": strings.ToUpper(size)}, nil
	}
	ratios := map[string]string{
		"1024x1024": "1:1", "1024x1536": "2:3", "1536x1024": "3:2",
		"1024x1792": "9:16", "1792x1024": "16:9",
		"2048x2048": "1:1", "4096x4096": "1:1",
	}
	ratio, ok := ratios[size]
	if !ok {
		return nil, errors.New("unsupported Gemini image size; use auto, 1K, 2K, 4K or a standard Images API size")
	}
	tier := "1K"
	if size == "2048x2048" {
		tier = "2K"
	}
	if size == "4096x4096" {
		tier = "4K"
	}
	return map[string]string{"aspectRatio": ratio, "imageSize": tier}, nil
}

func geminiImagesInlineData(data []byte) (string, string, error) {
	if len(data) == 0 || int64(len(data)) > openAIImageMaxDownloadBytes || !isBackfillImageContent(data) {
		return "", "", errors.New("image must be a PNG, JPEG, WebP or GIF within the image size limit")
	}
	encoded := base64.StdEncoding.EncodeToString(data)
	if detectOpenAIImageResultSize(encoded) == "" {
		return "", "", errors.New("image data has no valid dimensions")
	}
	return encoded, detectedImageContentType(data), nil
}

func (s *GeminiMessagesCompatService) fetchGeminiImagesData(ctx context.Context, account *Account, rawURL string) (string, string, error) {
	// This helper performs a read-only GET, never inference. Do not let a result
	// download re-prepare an already dispatched funding reservation.
	ctx = context.WithValue(ctx, fundingDispatchKey{}, (*fundingDispatchGuard)(nil))
	downloader := &OpenAIGatewayService{cfg: s.cfg, httpUpstream: s.httpUpstream}
	encoded, err := downloader.fetchOpenAIImageURLBase64(ctx, account, rawURL)
	if err != nil {
		return "", "", err
	}
	data, err := base64.StdEncoding.DecodeString(encoded)
	if err != nil {
		return "", "", errors.New("invalid image encoding")
	}
	return geminiImagesInlineData(data)
}

func (s *GeminiMessagesCompatService) prepareGeminiImagesDispatch(ctx context.Context, c *gin.Context, account *Account, model string, body []byte) ([]byte, error) {
	bridge := geminiImagesBridgeFromContext(c)
	if bridge == nil {
		return body, nil
	}
	if bridge.inputBody != nil {
		body = bridge.inputBody
	} else {
		for index, part := range gjson.GetBytes(body, "contents.0.parts").Array() {
			rawURL := part.Get("fileData.fileUri").String()
			if rawURL == "" {
				continue
			}
			encoded, mimeType, err := s.fetchGeminiImagesData(ctx, account, rawURL)
			if err != nil {
				return nil, fmt.Errorf("could not read input image: %w", err)
			}
			body, err = sjson.SetBytes(body, fmt.Sprintf("contents.0.parts.%d", index), map[string]any{"inlineData": map[string]any{"mimeType": mimeType, "data": encoded}})
			if err != nil {
				return nil, err
			}
			if len(body) > geminiImagesMaxBodyBytes {
				return nil, errors.New("Gemini image request exceeds the 20 MB inline limit")
			}
		}
		if len(body) > geminiImagesMaxBodyBytes {
			return nil, errors.New("Gemini image request exceeds the 20 MB inline limit")
		}
		bridge.inputBody = body
	}
	// Flash Image 2.5 has a fixed native output resolution.
	if strings.Contains(strings.ToLower(model), "gemini-2.5-flash-image") {
		size := gjson.GetBytes(body, "generationConfig.imageConfig.imageSize").String()
		if size != "" && size != "1K" {
			return nil, errors.New("Gemini 2.5 Flash Image supports only 1K output")
		}
		body, _ = sjson.DeleteBytes(body, "generationConfig.imageConfig.imageSize")
	}
	if guard, _ := ctx.Value(fundingDispatchKey{}).(*fundingDispatchGuard); guard != nil && guard.plan != nil {
		plan := guard.plan
		if atomic.LoadUint32(&guard.count) != 0 || plan.Kind != FundingRequestImage || !plan.ImageEndpoint || plan.Count != 1 {
			return nil, fundingRequestInvalid("Gemini image bridge requires a single authorized Images API operation")
		}
		digest, err := geminiImagesBodyDigest(body)
		if err != nil {
			return nil, err
		}
		// The trusted adapter may expand validated remote images into base64.
		// The exact transformed payload is bound below, including all options.
		plan.BodyBytes = max(plan.BodyBytes, len(body)*2+65536)
		plan.GeminiImagesModel, plan.GeminiImagesBodySHA256 = model, digest
	}
	return body, nil
}

func geminiImagesBodyDigest(body []byte) (string, error) {
	var fields any
	if err := json.Unmarshal(body, &fields); err != nil {
		return "", err
	}
	normalized, err := json.Marshal(fields)
	if err != nil {
		return "", err
	}
	digest := sha256.Sum256(normalized)
	return hex.EncodeToString(digest[:]), nil
}

func validateGeminiImagesFunding(req *http.Request, fields map[string]any, plan *FundingRequestPlan, envelopeModel string) error {
	body, err := json.Marshal(fields)
	if err != nil {
		return fundingRequestInvalid("invalid Gemini image body")
	}
	digest, err := geminiImagesBodyDigest(body)
	if err != nil || digest != plan.GeminiImagesBodySHA256 {
		return fundingRequestInvalid("final Gemini image request differs from its authorized conversion")
	}
	model := strings.TrimPrefix(plan.GeminiImagesModel, "models/")
	path := req.URL.Path
	valid := strings.HasSuffix(path, "/models/"+model+":generateContent")
	if strings.HasSuffix(path, "/v1internal:streamGenerateContent") || strings.HasSuffix(path, "/v1internal:generateContent") {
		valid = envelopeModel == model
	}
	if !valid {
		return fundingRequestInvalid("final Gemini image model or action differs from its authorization")
	}
	return nil
}

// convertGeminiImagesResponse runs before committing the downstream response
// and before returning a successful ForwardResult to the usage recorder.
func (s *GeminiMessagesCompatService) convertGeminiImagesResponse(ctx context.Context, c *gin.Context, account *Account, body []byte) ([]byte, error) {
	bridge := geminiImagesBridgeFromContext(c)
	if bridge == nil {
		return body, nil
	}
	var images []map[string]any
	bridge.outputSizes = nil
	for _, candidate := range gjson.GetBytes(body, "candidates").Array() {
		finish := candidate.Get("finishReason").String()
		if finish != "" && finish != "STOP" {
			continue
		}
		for _, part := range candidate.Get("content.parts").Array() {
			if part.Get("thought").Bool() {
				continue
			}
			var encoded, mimeType string
			for _, key := range []string{"inlineData", "inline_data", "fileData", "file_data"} {
				image := part.Get(key)
				declared := image.Get("mimeType").String()
				if declared == "" {
					declared = image.Get("mime_type").String()
				}
				if !strings.HasPrefix(strings.ToLower(declared), "image/") {
					continue
				}
				if strings.HasPrefix(key, "inline") {
					data, err := base64.StdEncoding.DecodeString(image.Get("data").String())
					if err != nil {
						return nil, errors.New("upstream returned invalid image encoding")
					}
					encoded, mimeType, err = geminiImagesInlineData(data)
					if err != nil {
						return nil, errors.New("upstream returned invalid image data")
					}
				} else {
					rawURL := image.Get("fileUri").String()
					if rawURL == "" {
						rawURL = image.Get("file_uri").String()
					}
					var err error
					encoded, mimeType, err = s.fetchGeminiImagesData(ctx, account, rawURL)
					if err != nil {
						return nil, errors.New("could not retrieve upstream image result")
					}
				}
				break
			}
			if encoded == "" {
				continue
			}
			image := map[string]any{"b64_json": encoded}
			if bridge.request.ResponseFormat == "url" {
				image["url"] = "data:" + mimeType + ";base64," + encoded
			}
			if size := detectOpenAIImageResultSize(encoded); size != "" {
				image["size"] = size
				bridge.outputSizes = append(bridge.outputSizes, size)
			}
			images = append(images, image)
		}
	}
	if len(images) == 0 {
		return nil, errors.New("upstream did not return a usable image; the request may have been blocked")
	}
	if len(images) > bridge.request.N {
		return nil, errors.New("upstream returned more images than requested")
	}
	if counter := geminiImageOutputCounterFromContext(c); counter != nil {
		counter.count = len(images)
	}
	response := map[string]any{"created": time.Now().Unix(), "data": images, "model": bridge.request.Model}
	if usage := extractGeminiUsage(body); usage != nil {
		response["usage"] = map[string]any{"input_tokens": usage.InputTokens, "output_tokens": usage.OutputTokens, "total_tokens": usage.InputTokens + usage.OutputTokens}
	}
	return json.Marshal(response)
}

func (s *GeminiMessagesCompatService) writeNativeImageCompatibleResponse(c *gin.Context, account *Account, status int, contentType string, body []byte) error {
	if IsGeminiImagesRequest(c) {
		c.Writer.Header().Del("Content-Length")
		c.Writer.Header().Del("Content-Encoding")
		converted, err := s.convertGeminiImagesResponse(c.Request.Context(), c, account, body)
		if err != nil {
			return s.writeGoogleError(c, http.StatusBadGateway, err.Error())
		}
		body, contentType = converted, "application/json"
	}
	c.Data(status, contentType, body)
	return nil
}
