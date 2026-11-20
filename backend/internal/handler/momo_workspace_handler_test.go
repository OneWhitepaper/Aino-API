package handler

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/server/middleware"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func momoRequest(t *testing.T, h *MomoWorkspaceHandler, method, target, body string, authenticated bool) *httptest.ResponseRecorder {
	t.Helper()
	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	c.Request = httptest.NewRequest(method, target, strings.NewReader(body))
	c.Request.Header.Set("Authorization", "Bearer fixture-account-jwt")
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

func TestMomoWorkspaceHiddenWhenNotConfigured(t *testing.T) {
	h := NewMomoWorkspaceHandler(nil, nil)
	w := momoRequest(t, h, http.MethodGet, "/api/v1/momo/workspace", "", true)
	require.Equal(t, http.StatusOK, w.Code)
	require.Equal(t, "no-store", w.Header().Get("Cache-Control"))
	var body map[string]any
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &body))
	require.Equal(t, map[string]any{"enabled": false}, body["data"])
	require.Equal(t, http.StatusNotFound, momoRequest(t, h, http.MethodPost, "/api/v1/momo/workspace", "{}", true).Code)
}

func TestMomoWorkspaceRefusesCustomerSettings(t *testing.T) {
	h := NewMomoWorkspaceHandler(nil, nil)
	for _, body := range []string{`{"user_id":7}`, `{"slug":"other"}`, `{"memory":"8G"}`, "null", "[]", "{}{}", "", strings.Repeat(" ", 1025) + "{}"} {
		w := momoRequest(t, h, http.MethodPost, "/api/v1/momo/workspace", body, true)
		require.Equal(t, http.StatusBadRequest, w.Code, body)
	}
	require.Equal(t, http.StatusBadRequest, momoRequest(t, h, http.MethodPost, "/api/v1/momo/workspace?user_id=7", "{}", true).Code)
	require.Equal(t, http.StatusUnauthorized, momoRequest(t, h, http.MethodPost, "/api/v1/momo/workspace", "{}", false).Code)
}
