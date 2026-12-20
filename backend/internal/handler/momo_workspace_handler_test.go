package handler

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/server/middleware"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

type momoWorkspaceGrantsStub struct {
	issueError    error
	verifyError   error
	receivedToken string
}

func (s *momoWorkspaceGrantsStub) IssueMomoWorkspaceGrant(_ context.Context, token string, userID int64) (string, error) {
	s.receivedToken = token
	if token != "fixture-account-jwt" || userID != 42 {
		return "", service.ErrMomoWorkspaceGrantInvalid
	}
	return "fixture-workspace-grant", s.issueError
}
func (s *momoWorkspaceGrantsStub) VerifyMomoWorkspaceGrant(_ context.Context, token string) (int64, error) {
	s.receivedToken = token
	if token != "fixture-workspace-grant" {
		return 0, service.ErrMomoWorkspaceGrantInvalid
	}
	return 42, s.verifyError
}
func newMomoWorkspaceHandlerFixture(cfg *config.Config) *MomoWorkspaceHandler {
	h := NewMomoWorkspaceHandler(cfg, nil)
	h.grants = &momoWorkspaceGrantsStub{}
	return h
}

func momoRequest(t *testing.T, h *MomoWorkspaceHandler, method, target, body string, authenticated bool) *httptest.ResponseRecorder {
	t.Helper()
	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	c.Request = httptest.NewRequest(method, target, strings.NewReader(body))
	c.Request.Header.Set("Authorization", "Bearer fixture-account-jwt")
	c.Request.Header.Set("Content-Type", "application/json")
	if authenticated {
		c.Set(string(middleware.ContextKeyUser), middleware.AuthSubject{UserID: 42})
	}
	if method == http.MethodGet {
		h.GetConfig(c)
	} else {
		h.Open(c)
	}
	return w
}

func momoEnvelope(t *testing.T, w *httptest.ResponseRecorder) map[string]any {
	t.Helper()
	var body map[string]any
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &body))
	return body
}

func TestMomoWorkspaceDisabledWithoutBothOperatorSettings(t *testing.T) {
	for _, cfg := range []config.MomoConfig{{}, {FleetOrigin: "https://fleet.example.test"}, {WorkspaceDomain: "workspaces.example.test"}} {
		h := newMomoWorkspaceHandlerFixture(&config.Config{Momo: cfg})
		w := momoRequest(t, h, http.MethodGet, "/api/v1/momo/workspace", "", true)
		require.Equal(t, http.StatusOK, w.Code)
		require.Equal(t, map[string]any{"enabled": false}, momoEnvelope(t, w)["data"])
		require.Equal(t, http.StatusNotFound, momoRequest(t, h, http.MethodPost, "/api/v1/momo/workspace", "{}", true).Code)
	}
}

func TestMomoWorkspaceForwardsOnlyScopedGrantAndEmptyBody(t *testing.T) {
	for _, status := range []string{"running", "suspended"} {
		t.Run(status, func(t *testing.T) {
			calls := 0
			upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				calls++
				require.Equal(t, http.MethodPost, r.Method)
				require.Equal(t, "/aino/workspace", r.URL.RequestURI())
				require.Equal(t, "Bearer fixture-workspace-grant", r.Header.Get("Authorization"))
				require.Empty(t, r.Header.Get("Cookie"))
				body, err := io.ReadAll(r.Body)
				require.NoError(t, err)
				require.Equal(t, "{}", string(body))
				w.Header().Set("Content-Type", "application/json")
				_, _ = io.WriteString(w, `{"reused":true,"workspace":{"slug":"aino-u42","url":"https://aino-u42.workspaces.example.test","status":"`+status+`"},"internalPort":9000,"log":"private"}`)
			}))
			defer upstream.Close()
			h := newMomoWorkspaceHandlerFixture(&config.Config{Momo: config.MomoConfig{FleetOrigin: upstream.URL, WorkspaceDomain: "workspaces.example.test"}})
			w := momoRequest(t, h, http.MethodPost, "/api/v1/momo/workspace", "{}", true)
			require.Equal(t, http.StatusOK, w.Code, w.Body.String())
			require.Equal(t, "no-store", w.Header().Get("Cache-Control"))
			require.Equal(t, 1, calls)
			require.JSONEq(t, `{"reused":true,"workspace":{"slug":"aino-u42","url":"https://aino-u42.workspaces.example.test","status":"`+status+`"}}`, string(mustMomoJSON(t, momoEnvelope(t, w)["data"])))
		})
	}
}

func mustMomoJSON(t *testing.T, value any) []byte {
	t.Helper()
	data, err := json.Marshal(value)
	require.NoError(t, err)
	return data
}

func TestMomoWorkspaceRefusesClientSettingsBeforeDispatch(t *testing.T) {
	calls := 0
	upstream := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { calls++ }))
	defer upstream.Close()
	h := newMomoWorkspaceHandlerFixture(&config.Config{Momo: config.MomoConfig{FleetOrigin: upstream.URL, WorkspaceDomain: "workspaces.example.test"}})
	for _, body := range []string{`{"ainoUserId":7}`, `{"slug":"other"}`, `{"memory":"8G"}`, "null", "[]", "{}{}", "", strings.Repeat(" ", 1025) + "{}"} {
		w := momoRequest(t, h, http.MethodPost, "/api/v1/momo/workspace", body, true)
		require.Contains(t, []int{http.StatusBadRequest, http.StatusRequestEntityTooLarge}, w.Code, body)
	}
	require.Equal(t, http.StatusBadRequest, momoRequest(t, h, http.MethodPost, "/api/v1/momo/workspace?user_id=7", "{}", true).Code)
	require.Equal(t, http.StatusUnauthorized, momoRequest(t, h, http.MethodPost, "/api/v1/momo/workspace", "{}", false).Code)
	require.Zero(t, calls)
}

func TestMomoWorkspaceRejectsUnexpectedNavigationAndDoesNotFollowRedirects(t *testing.T) {
	for _, destination := range []string{"https://evil.example.test", "https://aino-u43.workspaces.example.test", "http://aino-u42.workspaces.example.test", "https://aino-u42.workspaces.example.test:443", "https://user@aino-u42.workspaces.example.test", "https://aino-u42.workspaces.example.test/path", "https://aino-u42.workspaces.example.test/", "https://aino-u42.workspaces.example.test?", "https://aino-u42.workspaces.example.test#"} {
		t.Run(destination, func(t *testing.T) {
			upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				_ = json.NewEncoder(w).Encode(map[string]any{"reused": false, "workspace": map[string]any{"slug": "aino-u42", "url": destination, "status": "running"}})
			}))
			defer upstream.Close()
			h := newMomoWorkspaceHandlerFixture(&config.Config{Momo: config.MomoConfig{FleetOrigin: upstream.URL, WorkspaceDomain: "workspaces.example.test"}})
			require.Equal(t, http.StatusBadGateway, momoRequest(t, h, http.MethodPost, "/api/v1/momo/workspace", "{}", true).Code)
		})
	}
	redirected := 0
	destination := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { redirected++ }))
	defer destination.Close()
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, destination.URL, http.StatusTemporaryRedirect)
	}))
	defer upstream.Close()
	h := newMomoWorkspaceHandlerFixture(&config.Config{Momo: config.MomoConfig{FleetOrigin: upstream.URL, WorkspaceDomain: "workspaces.example.test"}})
	require.Equal(t, http.StatusBadGateway, momoRequest(t, h, http.MethodPost, "/api/v1/momo/workspace", "{}", true).Code)
	require.Zero(t, redirected)
}

func TestMomoWorkspaceTimeoutAllowsSameAccountToRetryAcceptedProvisioning(t *testing.T) {
	var calls atomic.Int32
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		require.Equal(t, "Bearer fixture-workspace-grant", r.Header.Get("Authorization"))
		if calls.Add(1) == 1 {
			select {
			case <-r.Context().Done():
			case <-time.After(200 * time.Millisecond):
			}
			return
		}
		_, _ = io.WriteString(w, `{"reused":true,"workspace":{"slug":"aino-u42","url":"https://aino-u42.workspaces.example.test","status":"running"}}`)
	}))
	defer upstream.Close()
	h := newMomoWorkspaceHandlerFixture(&config.Config{Momo: config.MomoConfig{FleetOrigin: upstream.URL, WorkspaceDomain: "workspaces.example.test"}})
	require.Equal(t, 90*time.Second, h.client.Timeout)
	h.client.Timeout = 20 * time.Millisecond
	w := momoRequest(t, h, http.MethodPost, "/api/v1/momo/workspace", "{}", true)
	require.Equal(t, http.StatusBadGateway, w.Code)
	require.NotContains(t, w.Body.String(), "fixture-account-jwt")
	h.client.Timeout = time.Second
	w = momoRequest(t, h, http.MethodPost, "/api/v1/momo/workspace", "{}", true)
	require.Equal(t, http.StatusOK, w.Code)
	require.Equal(t, true, momoEnvelope(t, w)["data"].(map[string]any)["reused"])
	require.Equal(t, int32(2), calls.Load())
}

func TestMomoWorkspaceVerificationAcceptsOnlyGrantAndEmptyRequestWithoutPanelContext(t *testing.T) {
	h := newMomoWorkspaceHandlerFixture(&config.Config{Momo: config.MomoConfig{FleetOrigin: "https://fleet.fixture.test", WorkspaceDomain: "workspaces.example.test"}})
	verify := func(target, body, token string) *httptest.ResponseRecorder {
		w := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(w)
		c.Request = httptest.NewRequest(http.MethodPost, target, strings.NewReader(body))
		c.Request.Header.Set("Authorization", "Bearer "+token)
		h.Verify(c)
		return w
	}
	w := verify("/api/v1/momo/workspace/verify", "{}", "fixture-workspace-grant")
	require.Equal(t, http.StatusOK, w.Code)
	require.Equal(t, "no-store", w.Header().Get("Cache-Control"))
	require.Equal(t, map[string]any{"id": float64(42)}, momoEnvelope(t, w)["data"])
	require.NotContains(t, w.Body.String(), "grant")
	require.Equal(t, http.StatusUnauthorized, verify("/api/v1/momo/workspace/verify", "{}", "fixture-account-jwt").Code)
	require.Equal(t, http.StatusBadRequest, verify("/api/v1/momo/workspace/verify?user_id=7", "{}", "fixture-workspace-grant").Code)
	require.Equal(t, http.StatusBadRequest, verify("/api/v1/momo/workspace/verify", `{"id":7}`, "fixture-workspace-grant").Code)
	h.grants.(*momoWorkspaceGrantsStub).verifyError = service.ErrServiceUnavailable
	require.Equal(t, http.StatusServiceUnavailable, verify("/api/v1/momo/workspace/verify", "{}", "fixture-workspace-grant").Code)
	h.config.WorkspaceDomain = ""
	require.Equal(t, http.StatusNotFound, verify("/api/v1/momo/workspace/verify", "{}", "fixture-workspace-grant").Code)
}

func TestMomoWorkspaceGrantFailureDoesNotDispatchBrowserJWT(t *testing.T) {
	calls := 0
	upstream := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { calls++ }))
	defer upstream.Close()
	h := newMomoWorkspaceHandlerFixture(&config.Config{Momo: config.MomoConfig{FleetOrigin: upstream.URL, WorkspaceDomain: "workspaces.example.test"}})
	h.grants.(*momoWorkspaceGrantsStub).issueError = service.ErrMomoWorkspaceGrantInvalid
	w := momoRequest(t, h, http.MethodPost, "/api/v1/momo/workspace", "{}", true)
	require.Equal(t, http.StatusUnauthorized, w.Code)
	require.Zero(t, calls)
	require.NotContains(t, w.Body.String(), "fixture-account-jwt")
}
