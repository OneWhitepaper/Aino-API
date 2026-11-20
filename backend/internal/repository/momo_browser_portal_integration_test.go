//go:build integration

package repository_test

import (
	"net/http"
	"net/http/httputil"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/handler"
	"github.com/Wei-Shaw/sub2api/internal/server/middleware"
	"github.com/gin-gonic/gin"
)

// Serve the two release renderers on separate origins. Chrome resolves only this
// fixture's workspace and the portal loopback; no public ingress or providers.
func momoBrowserPortal(t *testing.T, f *momoBudgetGatewayFixture, slug, portFile, dist string) http.Handler {
	t.Helper()
	auth := handler.NewAuthHandler(nil, f.auth, f.users, f.settings, nil, nil, nil, nil)
	jwt := gin.HandlerFunc(middleware.NewJWTAuthMiddleware(f.auth, f.users, f.settings, nil))
	f.router.POST("/api/v1/auth/login", auth.Login)
	f.router.GET("/api/v1/auth/me", jwt, auth.GetCurrentUser)
	f.router.GET("/api/v1/settings/public", handler.NewSettingHandler(f.settings, "fixture").GetPublicSettings)
	f.router.GET("/setup/status", func(c *gin.Context) { c.JSON(200, gin.H{"code": 0, "data": gin.H{"needs_setup": false}}) })
	static := http.FileServer(http.Dir(dist))
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Host == slug+".fixture.test" {
			contents, err := os.ReadFile(portFile)
			port, convErr := strconv.Atoi(strings.TrimSpace(string(contents)))
			if err != nil || convErr != nil || port < 1024 || port > 65535 {
				http.Error(w, "workspace not ready", 503)
				return
			}
			dest := &url.URL{Scheme: "http", Host: "127.0.0.1:" + strconv.Itoa(port)}
			proxy := &httputil.ReverseProxy{Rewrite: func(p *httputil.ProxyRequest) {
				p.SetURL(dest)
				p.Out.Host = p.In.Host
				p.Out.Header.Set("X-Forwarded-Proto", "https")
			}}
			proxy.ServeHTTP(w, r)
			return
		}
		if !strings.HasPrefix(r.Host, "127.0.0.1:") {
			http.NotFound(w, r)
			return
		}
		switch {
		case strings.HasPrefix(r.URL.Path, "/api/") || r.URL.Path == "/v1/chat/completions" || r.URL.Path == "/setup/status":
			f.router.ServeHTTP(w, r)
		case r.Method != http.MethodGet && r.Method != http.MethodHead:
			w.WriteHeader(http.StatusMethodNotAllowed)
		case strings.HasPrefix(r.URL.Path, "/assets/") || filepath.Ext(r.URL.Path) != "":
			static.ServeHTTP(w, r)
		default:
			http.ServeFile(w, r, filepath.Join(dist, "index.html"))
		}
	})
}
