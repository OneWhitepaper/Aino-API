package routes

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/handler"
	"github.com/Wei-Shaw/sub2api/internal/server/middleware"
	"github.com/gin-gonic/gin"
	"github.com/redis/go-redis/v9"
	"github.com/stretchr/testify/require"
)

func TestMomoWorkspaceRoutesInheritAuthenticationAndLimitProvisioning(t *testing.T) {
	router := gin.New()
	limited := 0
	group := router.Group("/api/v1")
	group.Use(func(c *gin.Context) {
		if c.GetHeader("Authorization") != "Bearer fixture-account-jwt" {
			c.AbortWithStatus(http.StatusUnauthorized)
			return
		}
		c.Set(string(middleware.ContextKeyUser), middleware.AuthSubject{UserID: 42})
	})
	registerMomoWorkspaceRoutes(group, handler.NewMomoWorkspaceHandler(nil, nil), func(*gin.Context) { limited++ })
	for _, method := range []string{http.MethodGet, http.MethodPost} {
		w := httptest.NewRecorder()
		router.ServeHTTP(w, httptest.NewRequest(method, "/api/v1/momo/workspace", strings.NewReader("{}")))
		require.Equal(t, http.StatusUnauthorized, w.Code)
		request := httptest.NewRequest(method, "/api/v1/momo/workspace", strings.NewReader("{}"))
		request.Header.Set("Authorization", "Bearer fixture-account-jwt")
		w = httptest.NewRecorder()
		router.ServeHTTP(w, request)
		if method == http.MethodGet {
			require.Equal(t, http.StatusOK, w.Code)
		} else {
			require.Equal(t, http.StatusNotFound, w.Code)
		}
	}
	require.Equal(t, 1, limited)
}

func TestMomoWorkspaceSessionRoutesFailsClosedWhenAnonymousLimiterIsUnavailable(t *testing.T) {
	rdb := redis.NewClient(&redis.Options{Addr: "127.0.0.1:1", DialTimeout: 20 * time.Millisecond, ReadTimeout: 20 * time.Millisecond, WriteTimeout: 20 * time.Millisecond, MaxRetries: -1})
	t.Cleanup(func() { _ = rdb.Close() })
	router := gin.New()
	RegisterAuthRoutes(router.Group("/api/v1"), &handler.Handlers{
		Auth: &handler.AuthHandler{}, Setting: &handler.SettingHandler{},
		MomoWorkspace: handler.NewMomoWorkspaceHandler(nil, nil),
	}, middleware.JWTAuthMiddleware(func(c *gin.Context) { c.AbortWithStatus(http.StatusTeapot) }), middleware.AuditLogMiddleware(func(c *gin.Context) { c.Next() }), rdb, nil, nil)
	for _, path := range []string{"/momo/session/exchange", "/momo/session/check"} {
		w := httptest.NewRecorder()
		router.ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/api/v1"+path, strings.NewReader("{}")))
		require.Equal(t, http.StatusTooManyRequests, w.Code)
		require.Contains(t, w.Body.String(), "rate limit exceeded")
	}
	w := httptest.NewRecorder()
	router.ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/api/v1/momo/workspace/verify", strings.NewReader("{}")))
	require.Equal(t, http.StatusNotFound, w.Code)
}
