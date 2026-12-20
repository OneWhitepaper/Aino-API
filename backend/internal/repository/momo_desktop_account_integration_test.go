//go:build integration

package repository_test

import (
	"bytes"
	"context"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	dbuser "github.com/Wei-Shaw/sub2api/ent/user"
	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/handler"
	"github.com/Wei-Shaw/sub2api/internal/repository"
	"github.com/Wei-Shaw/sub2api/internal/server/middleware"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
	"github.com/pquerna/otp/totp"
	"github.com/stretchr/testify/require"
)

func TestMomoDesktopAccountRealAuthContract(t *testing.T) {
	checkout := os.Getenv("MOMO_CHECKOUT")
	if checkout == "" {
		t.Skip("set MOMO_CHECKOUT to the MoMo source checkout")
	}
	checkout, err := filepath.Abs(checkout)
	require.NoError(t, err)
	require.FileExists(t, filepath.Join(checkout, "electron", "momo-account.mjs"))
	node, err := exec.LookPath("node")
	require.NoError(t, err)
	node, err = filepath.Abs(node)
	require.NoError(t, err)
	script, err := filepath.Abs(filepath.Join("testdata", "momo-desktop-account.mjs"))
	require.NoError(t, err)

	gin.SetMode(gin.TestMode)
	ctx := context.Background()
	db := repository.GetIntegrationDB()
	ent := repository.GetIntegrationEntClient()
	rdb := repository.GetIntegrationRedis()
	userRepo := repository.NewUserRepository(ent, db)
	settingRepo := repository.NewSettingRepository(ent)
	settingsValues := map[string]string{
		service.SettingKeyTotpEnabled: "true", service.SettingKeyBackendModeEnabled: "false",
		service.SettingKeyTurnstileEnabled: "false", service.SettingKeyTencentCaptchaEnabled: "false",
		service.SettingKeyAliyunCaptchaEnabled: "false", service.SettingKeySessionBindingEnabled: "false",
	}
	original := map[string]*string{}
	for key := range settingsValues {
		value, err := settingRepo.GetValue(ctx, key)
		if err == nil {
			original[key] = &value
		}
	}
	require.NoError(t, settingRepo.SetMultiple(ctx, settingsValues))
	t.Cleanup(func() {
		for key := range settingsValues {
			if value := original[key]; value != nil {
				require.NoError(t, settingRepo.Set(ctx, key, *value))
			} else {
				require.NoError(t, settingRepo.Delete(ctx, key))
			}
		}
	})
	cfg := &config.Config{
		JWT:  config.JWTConfig{Secret: "isolated-momo-auth-contract-secret", ExpireHour: 1, RefreshTokenExpireDays: 1},
		Totp: config.TotpConfig{EncryptionKey: strings.Repeat("a1", 32)},
	}
	settings := service.NewSettingService(settingRepo, cfg)
	auth := service.NewAuthService(ent, userRepo, repository.NewRedeemCodeRepository(ent), repository.NewRefreshTokenCache(rdb), cfg, settings, nil, nil, nil, nil, nil, nil, nil)
	users := service.NewUserService(userRepo, settingRepo, nil, nil)
	encryptor, err := repository.NewAESEncryptor(cfg)
	require.NoError(t, err)
	totpService := service.NewTotpService(userRepo, encryptor, repository.NewTotpCache(rdb), settings, nil, nil)
	authHandler := handler.NewAuthHandler(cfg, auth, users, settings, nil, nil, totpService, nil)
	password := "isolated-momo-contract-password"
	newUser := func(label, status string) *service.User {
		u := &service.User{Email: fmt.Sprintf("momo-%s-%d@fixture.test", label, time.Now().UnixNano()), Username: "MoMo fixture " + label, Role: service.RoleUser, Status: status, Balance: 37.5}
		require.NoError(t, u.SetPassword(password))
		require.NoError(t, userRepo.Create(ctx, u))
		t.Cleanup(func() {
			require.NoError(t, auth.RevokeAllUserTokens(ctx, u.ID))
			_, err := ent.User.Delete().Where(dbuser.IDEQ(u.ID)).Exec(ctx)
			require.NoError(t, err)
		})
		return u
	}
	plain := newUser("password", service.StatusActive)
	twoFactor := newUser("two-factor", service.StatusActive)
	disabled := newUser("disabled", service.StatusDisabled)
	key, err := totp.Generate(totp.GenerateOpts{Issuer: "MoMo isolated contract", AccountName: twoFactor.Email})
	require.NoError(t, err)
	encrypted, err := encryptor.Encrypt(key.Secret())
	require.NoError(t, err)
	_, err = ent.User.UpdateOneID(twoFactor.ID).SetTotpEnabled(true).SetTotpSecretEncrypted(encrypted).Save(ctx)
	require.NoError(t, err)

	var requestMu sync.Mutex
	requests := map[string]int{}
	router := gin.New()
	router.POST("/api/v1/auth/login", authHandler.Login)
	router.POST("/api/v1/auth/login/2fa", authHandler.Login2FA)
	router.POST("/api/v1/auth/refresh", authHandler.RefreshToken)
	router.POST("/api/v1/auth/logout", authHandler.Logout)
	router.GET("/api/v1/auth/me", gin.HandlerFunc(middleware.NewJWTAuthMiddleware(auth, users, settings, nil)), authHandler.GetCurrentUser)
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		requestMu.Lock()
		requests[req.Method+" "+req.URL.Path]++
		requestMu.Unlock()
		router.ServeHTTP(w, req)
	}))
	t.Cleanup(server.Close)

	dir := t.TempDir()
	cert := filepath.Join(dir, "auth.pem")
	require.NoError(t, os.WriteFile(cert, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: server.Certificate().Raw}), 0600))
	code, err := totp.GenerateCode(key.Secret(), time.Now())
	require.NoError(t, err)
	wrongCode := "000000"
	for totp.Validate(wrongCode, key.Secret()) {
		wrongCode = fmt.Sprintf("%06d", time.Now().UnixNano()%1000000)
	}
	fixture, err := json.Marshal(map[string]any{
		"password": password, "plain": plain.Email, "twoFactor": twoFactor.Email, "disabled": disabled.Email,
		"plainID": fmt.Sprint(plain.ID), "twoFactorID": fmt.Sprint(twoFactor.ID), "code": code, "wrongCode": wrongCode,
	})
	require.NoError(t, err)
	commandCtx, cancel := context.WithTimeout(ctx, 45*time.Second)
	defer cancel()
	cmd := exec.CommandContext(commandCtx, node, script, checkout, server.URL)
	cmd.Dir = dir
	cmd.Env = []string{"HOME=" + dir, "USERPROFILE=" + dir, "TMPDIR=" + dir, "NODE_EXTRA_CA_CERTS=" + cert, "PATH=" + filepath.Dir(node)}
	cmd.Stdin = bytes.NewReader(fixture)
	output, err := cmd.CombinedOutput()
	require.NoError(t, err, "%s", output)
	t.Log(strings.TrimSpace(string(output)))

	requestMu.Lock()
	defer requestMu.Unlock()
	for _, path := range []string{"POST /api/v1/auth/login", "POST /api/v1/auth/login/2fa", "POST /api/v1/auth/refresh", "POST /api/v1/auth/logout", "GET /api/v1/auth/me"} {
		require.Positive(t, requests[path], path)
	}
	require.Len(t, requests, 5, "desktop login must call only the five auth endpoints")
	var keys, credentials, workspaces int
	require.NoError(t, db.QueryRowContext(ctx, `SELECT count(*) FROM api_keys WHERE user_id IN ($1,$2,$3)`, plain.ID, twoFactor.ID, disabled.ID).Scan(&keys))
	require.NoError(t, db.QueryRowContext(ctx, `SELECT count(*) FROM desktop_model_credentials WHERE user_id IN ($1,$2,$3)`, plain.ID, twoFactor.ID, disabled.ID).Scan(&credentials))
	require.NoError(t, db.QueryRowContext(ctx, `SELECT count(*) FROM momo_workspaces WHERE user_id IN ($1,$2,$3)`, plain.ID, twoFactor.ID, disabled.ID).Scan(&workspaces))
	require.Zero(t, keys)
	require.Zero(t, credentials)
	require.Zero(t, workspaces)
	t.Log("actual AuthHandler + PostgreSQL + Redis: password, TOTP, rotation, restore, refresh-family revocation; no model keys or workspaces created")
}
