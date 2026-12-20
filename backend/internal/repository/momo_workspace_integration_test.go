//go:build integration

package repository_test

import (
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/handler"
	"github.com/Wei-Shaw/sub2api/internal/payment"
	"github.com/Wei-Shaw/sub2api/internal/repository"
	"github.com/Wei-Shaw/sub2api/internal/server/middleware"
	"github.com/Wei-Shaw/sub2api/internal/server/routes"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
)

type momoTestFleet struct {
	sync.Mutex
	token         string
	domain        string
	seen          map[string]string
	requests      []string
	dropEnsure    bool
	failSuspend   bool
	beforeEnsure  func()
	beforeResume  func()
	beforeSuspend func()
}

func (f *momoTestFleet) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	token, domain := f.token, f.domain
	if token == "" {
		token = strings.Repeat("f", 43)
	}
	if domain == "" {
		domain = "fixture.test"
	}
	if r.Method != http.MethodPost || r.URL.RequestURI() != "/momo/workspace" || r.Header.Get("Authorization") != "Bearer "+token || r.Header.Get("Cookie") != "" {
		w.WriteHeader(400)
		return
	}
	var req struct{ Slug, Action string }
	if json.NewDecoder(r.Body).Decode(&req) != nil {
		w.WriteHeader(400)
		return
	}
	f.Lock()
	f.requests = append(f.requests, req.Action+":"+req.Slug)
	if req.Action == "suspend" && f.failSuspend {
		f.failSuspend = false
		f.Unlock()
		w.WriteHeader(http.StatusServiceUnavailable)
		return
	}
	status, existed := f.seen[req.Slug]
	if !existed && req.Action != "ensure" {
		f.Unlock()
		w.WriteHeader(404)
		return
	}
	switch req.Action {
	case "ensure":
		if !existed {
			status = service.MomoWorkspaceRunning
		}
	case "suspend":
		status = service.MomoWorkspaceSuspended
	case "resume":
		status = service.MomoWorkspaceRunning
	}
	f.seen[req.Slug] = status
	drop := req.Action == "ensure" && f.dropEnsure
	if drop {
		f.dropEnsure = false
	}
	var before func()
	if req.Action == "ensure" {
		before = f.beforeEnsure
	} else if req.Action == "resume" {
		before = f.beforeResume
	} else if req.Action == "suspend" {
		before = f.beforeSuspend
	}
	f.Unlock()
	if before != nil {
		before()
	}
	if drop {
		conn, _, err := w.(http.Hijacker).Hijack()
		if err == nil {
			_ = conn.Close()
		}
		return
	}
	_ = json.NewEncoder(w).Encode(map[string]any{"reused": existed, "workspace": service.MomoFleetWorkspace{Slug: req.Slug, URL: "https://" + req.Slug + "." + domain, Status: status}})
}

func (f *momoTestFleet) calls() []string {
	f.Lock()
	defer f.Unlock()
	return append([]string(nil), f.requests...)
}

type momoIntegration struct {
	*phoneAuthFlowRig
	payments   *service.PaymentService
	workspaces *service.MomoWorkspaceService
	sessions   *service.MomoSessionService
	repo       *repository.MomoWorkspaceRepository
	fleet      *momoTestFleet
}

func newMomoIntegration(t *testing.T) *momoIntegration {
	t.Helper()
	return newMomoIntegrationWithTrial(t, 0)
}

func newMomoIntegrationWithTrial(t *testing.T, trialDays int) *momoIntegration {
	t.Helper()
	r := newPhoneAuthFlowRig(t)
	fleet := &momoTestFleet{seen: map[string]string{}}
	upstream := httptest.NewServer(fleet)
	t.Cleanup(upstream.Close)
	cfg := &config.Config{Momo: config.MomoConfig{FleetOrigin: upstream.URL, FleetToken: strings.Repeat("f", 43), WorkspaceDomain: "fixture.test", ModelID: "fixture-chat", ModelSigningKey: momoTestMaterial("fixture key"), TrialDays: trialDays}}
	p := service.NewPaymentService(r.client, nil, nil, nil, nil, nil, r.userRepo, nil, nil)
	repo := repository.NewMomoWorkspaceRepository(repository.GetIntegrationDB())
	workspaces := service.NewMomoWorkspaceService(repo, service.NewMomoFleetClient(cfg), p, nil, repository.NewLeaderLockCache(r.redis), cfg)
	sessions := service.NewMomoSessionService(repo, workspaces, r.auth)
	h := &handler.Handlers{Auth: &handler.AuthHandler{}, Setting: &handler.SettingHandler{}, MomoWorkspace: handler.NewMomoWorkspaceHandler(workspaces, sessions)}
	jwt := middleware.NewJWTAuthMiddleware(r.auth, r.users, r.settings, nil)
	audit := middleware.AuditLogMiddleware(func(c *gin.Context) { c.Next() })
	panel := middleware.NewPanelRateLimiter(r.redis, r.settings)
	routes.RegisterAuthRoutes(r.router.Group("/api/v1"), h, jwt, audit, r.redis, r.settings, panel)
	panelAPI := r.router.Group("/api/v1", gin.HandlerFunc(jwt))
	panelAPI.GET("/momo/workspace", h.MomoWorkspace.GetConfig)
	panelAPI.POST("/momo/workspace", h.MomoWorkspace.Open)
	panelAPI.POST("/momo/session/authorize", h.MomoWorkspace.Authorize)
	return &momoIntegration{phoneAuthFlowRig: r, payments: p, workspaces: workspaces, sessions: sessions, repo: repo, fleet: fleet}
}

func (r *momoIntegration) user(t *testing.T, status string, totp bool) *service.User {
	t.Helper()
	u := r.phoneAuthFlowRig.user(t, status, totp)
	t.Cleanup(func() {
		db := repository.GetIntegrationDB()
		_, err := db.ExecContext(r.ctx, `DELETE FROM momo_hosting_accounts WHERE user_id=$1`, u.ID)
		require.NoError(t, err)
		_, err = db.ExecContext(r.ctx, `DELETE FROM momo_workspaces WHERE user_id=$1`, u.ID)
		require.NoError(t, err)
	})
	return u
}

type momoTestOrder struct {
	id       int64
	trade    string
	priceFen int64
}

func (r *momoIntegration) pendingHosting(t *testing.T, user *service.User) momoTestOrder {
	t.Helper()
	plan, err := r.payments.PublishMomoHostingPlan(r.ctx, service.MomoHostingPlanInput{Code: "m-" + strings.ReplaceAll(uuid.NewString(), "-", ""), Name: "Fixture hosting", Currency: "CNY", TermDays: 14, PriceMinor: 1200})
	require.NoError(t, err)
	outTradeNo := "fixture-" + uuid.NewString()
	order, err := r.client.PaymentOrder.Create().SetUserID(user.ID).SetUserEmail(user.Email).SetUserName("fixture").SetAmount(12).SetPayAmount(12).
		SetRechargeCode("").SetPaymentType(payment.TypeWxpay).SetPaymentTradeNo("").SetOrderType(payment.OrderTypeMomoHosting).SetStatus(service.OrderStatusPending).
		SetOutTradeNo(outTradeNo).SetExpiresAt(time.Now().Add(time.Hour)).SetClientIP("127.0.0.1").SetSrcHost("fixture.test").Save(r.ctx)
	require.NoError(t, err)
	db := repository.GetIntegrationDB()
	t.Cleanup(func() {
		for _, query := range []string{
			`DELETE FROM momo_hosting_ledger WHERE payment_order_id=$1`,
			`DELETE FROM momo_hosting_order_snapshots WHERE payment_order_id=$1`,
			`DELETE FROM payment_orders WHERE id=$1`,
		} {
			_, err := db.ExecContext(r.ctx, query, order.ID)
			require.NoError(t, err)
		}
		_, err := db.ExecContext(r.ctx, `DELETE FROM momo_hosting_plan_versions WHERE id=$1`, plan.ID)
		require.NoError(t, err)
	})
	_, err = db.ExecContext(r.ctx, `INSERT INTO momo_hosting_order_snapshots (payment_order_id, user_id, plan_version_id, plan_code, plan_version, plan_name, currency, price_minor, term_days,
		workspace_count, cpu_quota_percent, memory_mib, data_mib, export_request_days_after_stop)
		SELECT $1, $2, id, code, version, name, currency, price_minor, term_days,
		workspace_count, cpu_quota_percent, memory_mib, data_mib, export_request_days_after_stop FROM momo_hosting_plan_versions WHERE id=$3`, order.ID, user.ID, plan.ID)
	require.NoError(t, err)
	return momoTestOrder{id: order.ID, trade: outTradeNo, priceFen: plan.PriceMinor}
}

func (r *momoIntegration) confirmHosting(t *testing.T, order momoTestOrder) {
	t.Helper()
	notice := &payment.PaymentNotification{OrderID: order.trade, TradeNo: "paid-" + order.trade, Amount: float64(order.priceFen) / 100, Status: payment.NotificationStatusSuccess}
	require.NoError(t, r.payments.HandlePaymentNotification(r.ctx, notice, payment.TypeWxpay))
}

func (r *momoIntegration) buyHosting(t *testing.T, user *service.User) momoTestOrder {
	t.Helper()
	order := r.pendingHosting(t, user)
	r.confirmHosting(t, order)
	return order
}

func TestMomoWorkspaceConcurrentGrantAndProvisionRecoverAcceptedResponse(t *testing.T) {
	r := newMomoIntegration(t)
	user := r.user(t, service.StatusActive, false)
	pair, err := r.auth.GenerateTokenPair(r.ctx, user, "")
	require.NoError(t, err)
	get := func() *httptest.ResponseRecorder {
		return r.request("GET", "/api/v1/momo/workspace", "", pair.AccessToken)
	}
	require.JSONEq(t, `{"code":0,"message":"success","data":{"enabled":false}}`, get().Body.String())
	var slug string
	for range 4 {
		granted, err := r.workspaces.Grant(r.ctx, user.ID)
		require.NoError(t, err)
		if slug == "" {
			slug = granted.Workspace.Slug
		}
		require.Equal(t, slug, granted.Workspace.Slug)
	}
	require.Equal(t, 403, r.request("POST", "/api/v1/momo/workspace", `{}`, pair.AccessToken).Code)
	r.buyHosting(t, user)
	r.fleet.dropEnsure = true
	require.Equal(t, 503, r.request("POST", "/api/v1/momo/workspace", `{}`, pair.AccessToken).Code)
	const n = 4
	var wg sync.WaitGroup
	var results [n]*service.MomoWorkspaceView
	var errs [n]error
	for i := range n {
		wg.Add(1)
		go func() {
			defer wg.Done()
			results[i], errs[i] = r.workspaces.MakeReady(r.ctx, user.ID)
		}()
	}
	wg.Wait()
	for i, out := range results {
		require.NoError(t, errs[i])
		require.True(t, out.Reused)
		require.Equal(t, slug, out.Workspace.Slug)
		require.Equal(t, service.MomoWorkspaceRunning, out.Workspace.Status)
	}
	require.Len(t, r.fleet.seen, 1)
	require.Len(t, r.fleet.requests, n+1)
	require.NoError(t, r.workspaces.CheckHostingAccess(r.ctx, user.ID))
}

func momoTestMaterial(value string) string {
	bytes := sha256.Sum256([]byte(value))
	return base64.RawURLEncoding.EncodeToString(bytes[:])
}

func TestMomoSessionHTTPBindsBrowserAndRefreshFamilyAndNeverReplays(t *testing.T) {
	r := newMomoIntegration(t)
	user := r.user(t, service.StatusActive, false)
	other := r.user(t, service.StatusActive, false)
	pair, err := r.auth.GenerateTokenPair(r.ctx, user, "")
	require.NoError(t, err)
	otherPair, err := r.auth.GenerateTokenPair(r.ctx, other, "")
	require.NoError(t, err)
	grant, err := r.workspaces.Grant(r.ctx, user.ID)
	require.NoError(t, err)
	slug := grant.Workspace.Slug
	r.buyHosting(t, user)
	_, err = r.workspaces.MakeReady(r.ctx, user.ID)
	require.NoError(t, err)
	verifier, state := momoTestMaterial("verifier"), momoTestMaterial("state")
	authBody := fmt.Sprintf(`{"workspace":%q,"state":%q,"code_challenge":%q}`, slug, state, momoTestMaterial(verifier))
	authorize := func(token string) *httptest.ResponseRecorder {
		return r.request("POST", "/api/v1/momo/session/authorize", authBody, token)
	}
	require.Equal(t, 401, authorize("").Code)
	require.Equal(t, 403, authorize(otherPair.AccessToken).Code)
	makeCode := func() string {
		w := authorize(pair.AccessToken)
		require.Equal(t, 200, w.Code, w.Body.String())
		require.Equal(t, "no-store", w.Header().Get("Cache-Control"))
		var response struct{ Data struct{ Callback string } }
		require.NoError(t, json.Unmarshal(w.Body.Bytes(), &response))
		callback, err := url.Parse(response.Data.Callback)
		require.NoError(t, err)
		require.Equal(t, "https", callback.Scheme)
		require.Equal(t, slug+".fixture.test", callback.Host)
		require.Equal(t, "/api/auth/momo/callback", callback.Path)
		require.Equal(t, state, callback.Query().Get("state"))
		return callback.Query().Get("code")
	}
	code := makeCode()
	hash := sha256.Sum256([]byte(code))
	var stored string
	require.NoError(t, repository.GetIntegrationDB().QueryRowContext(r.ctx, `SELECT code_hash FROM momo_workspace_session_codes WHERE user_id=$1`, user.ID).Scan(&stored))
	require.Equal(t, hex.EncodeToString(hash[:]), stored)
	exchange := func(workspace, raw, verifier string) *httptest.ResponseRecorder {
		return r.request("POST", "/api/v1/momo/session/exchange", fmt.Sprintf(`{"workspace":%q,"code":%q,"code_verifier":%q}`, workspace, raw, verifier), "")
	}
	require.Equal(t, 401, exchange(slug, code, momoTestMaterial("wrong verifier")).Code)
	require.Equal(t, 401, exchange("m-"+strings.Repeat("0", 24), code, verifier).Code)
	var success *httptest.ResponseRecorder
	var attempts [6]*httptest.ResponseRecorder
	var wg sync.WaitGroup
	for i := range attempts {
		wg.Add(1)
		go func() { defer wg.Done(); attempts[i] = exchange(slug, code, verifier) }()
	}
	wg.Wait()
	for _, w := range attempts {
		if w.Code == 200 {
			require.Nil(t, success, "only one exchange may consume a code")
			success = w
		} else {
			require.Equal(t, 401, w.Code, w.Body.String())
		}
	}
	readSession := func(w *httptest.ResponseRecorder) string {
		require.NotNil(t, w)
		require.Equal(t, 200, w.Code, w.Body.String())
		var out struct{ Data service.MomoSessionExchange }
		require.NoError(t, json.Unmarshal(w.Body.Bytes(), &out))
		require.Equal(t, fmt.Sprint(user.ID), out.Data.AccountID)
		require.Greater(t, out.Data.ExpiresAt, time.Now().Unix())
		return out.Data.Session
	}
	session := readSession(success)
	check := func(workspace, secret string) int {
		return r.request("POST", "/api/v1/momo/session/check", fmt.Sprintf(`{"workspace":%q}`, workspace), secret).Code
	}
	require.Equal(t, 200, check(slug, session))
	require.Equal(t, 401, check(slug, pair.AccessToken))
	require.Equal(t, 401, check("m-"+strings.Repeat("0", 24), session))
	flight, release := make(chan struct{}), make(chan struct{})
	r.fleet.beforeSuspend = func() { close(flight); <-release }
	revoked := make(chan error, 1)
	go func() { _, err := r.workspaces.AdminOperate(r.ctx, user.ID, "revoke"); revoked <- err }()
	select {
	case <-flight:
	case <-time.After(3 * time.Second):
		close(release)
		t.Fatal("Fleet was not called to suspend the workspace")
	}
	unauthorizedWhileFleetWaits := check(slug, session)
	close(release)
	require.NoError(t, <-revoked)
	require.Equal(t, 401, unauthorizedWhileFleetWaits)
	_, err = r.workspaces.Grant(r.ctx, user.ID)
	require.NoError(t, err)
	_, err = r.workspaces.AdminOperate(r.ctx, user.ID, "resume")
	require.NoError(t, err)
	require.Equal(t, 401, check(slug, session))
	session = readSession(exchange(slug, makeCode(), verifier))
	require.Equal(t, 200, check(slug, session))
	claims, err := r.auth.ValidateToken(pair.AccessToken)
	require.NoError(t, err)
	require.NoError(t, r.auth.RevokeSessionFamily(r.ctx, claims.SessionID))
	require.Equal(t, 401, check(slug, session))
	require.Equal(t, 401, authorize(pair.AccessToken).Code)
}

func TestMomoWorkspaceDeactivationRevokesAccessAndQueuesStopAcrossReenable(t *testing.T) {
	r := newMomoIntegration(t)
	job := service.NewMomoWorkspaceReconciler(r.workspaces)
	user := r.user(t, service.StatusActive, false)
	grant, err := r.workspaces.Grant(r.ctx, user.ID)
	require.NoError(t, err)
	slug := grant.Workspace.Slug
	r.buyHosting(t, user)
	require.NoError(t, job.RunOnce(r.ctx))
	before, err := r.repo.Get(r.ctx, user.ID)
	require.NoError(t, err)
	pair, err := r.auth.GenerateTokenPair(r.ctx, user, "")
	require.NoError(t, err)
	verifier, state := momoTestMaterial("deactivation verifier"), momoTestMaterial("deactivation state")
	issue := func() string {
		t.Helper()
		callback, err := r.sessions.AuthorizeMomoSession(r.ctx, user.ID, pair.AccessToken, slug, state, momoTestMaterial(verifier))
		require.NoError(t, err)
		parsed, err := url.Parse(callback)
		require.NoError(t, err)
		return parsed.Query().Get("code")
	}
	active, err := r.sessions.ExchangeMomoSession(r.ctx, slug, issue(), verifier)
	require.NoError(t, err)
	unconsumed := issue()
	_, err = r.sessions.CheckMomoSession(r.ctx, slug, active.Session)
	require.NoError(t, err)
	user.Status = service.StatusDisabled
	require.NoError(t, r.userRepo.Update(r.ctx, user, service.UserUpdateFields{Status: true}))
	_, err = r.sessions.CheckMomoSession(r.ctx, slug, active.Session)
	require.ErrorIs(t, err, service.ErrMomoSessionInvalid)
	_, resumeDenied := r.workspaces.AdminOperate(r.ctx, user.ID, "resume")
	user.Status = service.StatusActive
	require.NoError(t, r.userRepo.Update(r.ctx, user, service.UserUpdateFields{Status: true}))

	_, err = r.sessions.CheckMomoSession(r.ctx, slug, active.Session)
	require.ErrorIs(t, err, service.ErrMomoSessionInvalid, "an account toggle cannot revive the old session")
	_, err = r.sessions.ExchangeMomoSession(r.ctx, slug, unconsumed, verifier)
	require.ErrorIs(t, err, service.ErrMomoSessionInvalid)
	require.ErrorIs(t, resumeDenied, service.ErrMomoWorkspaceDenied)
	require.ErrorIs(t, r.workspaces.CheckHostingAccess(r.ctx, user.ID), service.ErrMomoWorkspaceDenied)
	require.Equal(t, []string{"ensure:" + slug}, r.fleet.calls())
	require.NoError(t, job.RunOnce(r.ctx))
	require.Equal(t, []string{"ensure:" + slug, "suspend:" + slug}, r.fleet.calls())
	stopped, err := r.repo.Get(r.ctx, user.ID)
	require.NoError(t, err)
	require.True(t, stopped.DesiredSuspended)
	require.Equal(t, service.MomoWorkspaceSuspended, stopped.Status)
	require.Greater(t, stopped.ControlVersion, before.ControlVersion)
	require.Greater(t, stopped.AccessVersion, before.AccessVersion)

	resumed, err := r.workspaces.AdminOperate(r.ctx, user.ID, "resume")
	require.NoError(t, err)
	require.Equal(t, slug, resumed.Workspace.Slug)
	require.Equal(t, before.FleetHostID, resumed.Workspace.FleetHostID)
	require.False(t, resumed.Workspace.DesiredSuspended)
	require.Equal(t, service.MomoWorkspaceRunning, resumed.Workspace.Status)
	_, err = r.sessions.CheckMomoSession(r.ctx, slug, active.Session)
	require.ErrorIs(t, err, service.ErrMomoSessionInvalid)
	_, err = r.sessions.ExchangeMomoSession(r.ctx, slug, unconsumed, verifier)
	require.ErrorIs(t, err, service.ErrMomoSessionInvalid)
	newSession, err := r.sessions.ExchangeMomoSession(r.ctx, slug, issue(), verifier)
	require.NoError(t, err)
	_, err = r.sessions.CheckMomoSession(r.ctx, slug, newSession.Session)
	require.NoError(t, err)
}

func TestMomoWorkspaceSoftDeleteSupersedesInFlightStart(t *testing.T) {
	r := newMomoIntegration(t)
	user := r.user(t, service.StatusActive, false)
	granted, err := r.workspaces.Grant(r.ctx, user.ID)
	require.NoError(t, err)
	slug := granted.Workspace.Slug
	r.buyHosting(t, user)
	started, release := make(chan struct{}), make(chan struct{})
	releaseStart := sync.OnceFunc(func() { close(release) })
	defer releaseStart()
	r.fleet.beforeEnsure = func() { close(started); <-release }
	ensured := make(chan error, 1)
	go func() { _, err := r.workspaces.MakeReady(r.ctx, user.ID); ensured <- err }()
	select {
	case <-started:
	case <-time.After(3 * time.Second):
		t.Fatal("Fleet did not accept the workspace start")
	}
	require.NoError(t, r.userRepo.Delete(r.ctx, user.ID))
	releaseStart()
	require.ErrorIs(t, <-ensured, service.ErrMomoWorkspaceState)
	hosting, err := r.payments.GetMomoHostingEntitlement(r.ctx, user.ID)
	require.NoError(t, err)
	require.Equal(t, service.MomoHostingPendingActivation, hosting.State)
	require.ErrorIs(t, r.workspaces.CheckHostingAccess(r.ctx, user.ID), service.ErrMomoWorkspaceDenied)
	require.NoError(t, service.NewMomoWorkspaceReconciler(r.workspaces).RunOnce(r.ctx))
	require.Equal(t, []string{"ensure:" + slug, "suspend:" + slug}, r.fleet.calls())
	stopped, err := r.repo.Get(r.ctx, user.ID)
	require.NoError(t, err)
	require.Equal(t, service.MomoWorkspaceSuspended, stopped.Status)
	require.Equal(t, slug, stopped.Slug)
}

func TestMomoWorkspaceStaleEnsureCannotUndoSuspend(t *testing.T) {
	r := newMomoIntegration(t)
	user := r.user(t, service.StatusActive, false)
	_, err := r.workspaces.Grant(r.ctx, user.ID)
	require.NoError(t, err)
	r.buyHosting(t, user)
	started, release := make(chan struct{}), make(chan struct{})
	r.fleet.beforeEnsure = func() { close(started); <-release }
	ensured, suspended := make(chan error, 1), make(chan error, 1)
	go func() { _, err := r.workspaces.MakeReady(r.ctx, user.ID); ensured <- err }()
	select {
	case <-started:
	case <-time.After(3 * time.Second):
		close(release)
		t.Fatal("Fleet never accepted ensure")
	}
	go func() { _, err := r.workspaces.AdminOperate(r.ctx, user.ID, "suspend"); suspended <- err }()
	ok := false
	for until := time.Now().Add(2 * time.Second); time.Now().Before(until); {
		row, err := r.repo.Get(r.ctx, user.ID)
		if err == nil && row.DesiredSuspended {
			ok = true
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	close(release)
	require.True(t, ok, "suspension intent must be visible while Fleet is busy")
	require.ErrorIs(t, <-ensured, service.ErrMomoWorkspaceState)
	require.NoError(t, <-suspended)
	row, err := r.repo.Get(r.ctx, user.ID)
	require.NoError(t, err)
	require.Equal(t, service.MomoWorkspaceSuspended, row.Status)
	require.ErrorIs(t, r.workspaces.CheckHostingAccess(r.ctx, user.ID), service.ErrMomoWorkspaceDenied)
	hosting, err := r.payments.GetMomoHostingEntitlement(r.ctx, user.ID)
	require.NoError(t, err)
	require.Equal(t, service.MomoHostingPendingActivation, hosting.State, "a superseded Fleet start must not start the paid term")
}

func TestMomoWorkspaceReconcilesConfirmedHostingAndRetriesExpiry(t *testing.T) {
	r := newMomoIntegration(t)
	job := service.NewMomoWorkspaceReconciler(r.workspaces)
	user := r.user(t, service.StatusActive, false)
	grant, err := r.workspaces.Grant(r.ctx, user.ID)
	require.NoError(t, err)
	slug := grant.Workspace.Slug
	db := repository.GetIntegrationDB()
	assertWorkspace := func(status string, billing, manual bool) {
		t.Helper()
		row, err := r.repo.Get(r.ctx, user.ID)
		require.NoError(t, err)
		require.Equal(t, slug, row.Slug)
		require.Equal(t, status, row.Status)
		require.Equal(t, billing, row.BillingSuspended)
		require.Equal(t, manual, row.DesiredSuspended)
	}
	forceDue := func() {
		t.Helper()
		_, err := db.ExecContext(r.ctx, `UPDATE momo_workspaces SET reconcile_at=NOW() WHERE user_id=$1`, user.ID)
		require.NoError(t, err)
	}
	expire := func(order momoTestOrder, days int) {
		t.Helper()
		_, err := db.ExecContext(r.ctx, `UPDATE momo_hosting_order_snapshots SET activated_at=NOW()-($2 * INTERVAL '1 day') WHERE payment_order_id=$1`, order.id, days)
		require.NoError(t, err)
		forceDue()
	}

	require.NoError(t, job.RunOnce(r.ctx))
	require.Empty(t, r.fleet.requests)
	initial := r.buyHosting(t, user)
	hosting, err := r.payments.GetMomoHostingEntitlement(r.ctx, user.ID)
	require.NoError(t, err)
	require.Equal(t, service.MomoHostingPendingActivation, hosting.State)
	require.NoError(t, job.RunOnce(r.ctx))
	assertWorkspace(service.MomoWorkspaceRunning, false, false)
	require.Equal(t, []string{"ensure:" + slug}, r.fleet.requests)
	hosting, err = r.payments.GetMomoHostingEntitlement(r.ctx, user.ID)
	require.NoError(t, err)
	require.Equal(t, service.MomoHostingActive, hosting.State)
	var due time.Time
	require.NoError(t, db.QueryRowContext(r.ctx, `SELECT reconcile_at FROM momo_workspaces WHERE user_id=$1`, user.ID).Scan(&due))
	require.WithinDuration(t, *hosting.ExpiresAt, due, time.Millisecond)

	expire(initial, 50)
	config, err := r.workspaces.CustomerConfig(r.ctx, user.ID)
	require.NoError(t, err)
	require.Empty(t, config.Workspace.URL)
	require.Equal(t, service.MomoHostingExpired, config.Hosting.State)
	require.ErrorIs(t, r.workspaces.CheckHostingAccess(r.ctx, user.ID), service.ErrMomoHostingRequired)
	r.fleet.failSuspend = true
	require.NoError(t, job.RunOnce(r.ctx))
	assertWorkspace(service.MomoWorkspaceRunning, true, false)
	require.ErrorIs(t, r.workspaces.CheckHostingAccess(r.ctx, user.ID), service.ErrMomoWorkspaceDenied)
	require.NoError(t, db.QueryRowContext(r.ctx, `SELECT reconcile_at FROM momo_workspaces WHERE user_id=$1`, user.ID).Scan(&due))
	require.Greater(t, time.Until(due), time.Minute)
	forceDue()
	require.NoError(t, job.RunOnce(r.ctx))
	assertWorkspace(service.MomoWorkspaceSuspended, true, false)
	canBuy, err := r.payments.MomoHostingPurchasable(r.ctx, user.ID)
	require.NoError(t, err)
	require.True(t, canBuy)

	renewal := r.buyHosting(t, user)
	require.NoError(t, job.RunOnce(r.ctx))
	assertWorkspace(service.MomoWorkspaceRunning, false, false)
	require.Equal(t, []string{"ensure:" + slug, "suspend:" + slug, "suspend:" + slug, "resume:" + slug}, r.fleet.requests)

	expire(renewal, 30)
	pending := r.pendingHosting(t, user)
	_, err = r.workspaces.AdminOperate(r.ctx, user.ID, "suspend")
	require.NoError(t, err)
	r.confirmHosting(t, pending)
	require.NoError(t, job.RunOnce(r.ctx))
	assertWorkspace(service.MomoWorkspaceSuspended, false, true)
	canBuy, err = r.payments.MomoHostingPurchasable(r.ctx, user.ID)
	require.NoError(t, err)
	require.False(t, canBuy)
	hosting, err = r.payments.GetMomoHostingEntitlement(r.ctx, user.ID)
	require.NoError(t, err)
	require.Equal(t, service.MomoHostingPendingActivation, hosting.State)
	require.Equal(t, "suspend:"+slug, r.fleet.requests[len(r.fleet.requests)-1])
	_, err = r.workspaces.AdminOperate(r.ctx, user.ID, "resume")
	require.NoError(t, err)
	assertWorkspace(service.MomoWorkspaceRunning, false, false)

	expire(pending, 15)
	_, err = r.workspaces.AdminOperate(r.ctx, user.ID, "suspend")
	require.NoError(t, err)
	_, err = r.workspaces.AdminOperate(r.ctx, user.ID, "resume")
	require.NoError(t, err)
	assertWorkspace(service.MomoWorkspaceSuspended, true, false)
	canBuy, err = r.payments.MomoHostingPurchasable(r.ctx, user.ID)
	require.NoError(t, err)
	require.True(t, canBuy)
	r.fleet.Lock()
	delete(r.fleet.seen, slug)
	r.fleet.Unlock()
	r.buyHosting(t, user)
	require.NoError(t, job.RunOnce(r.ctx))
	assertWorkspace(service.MomoWorkspaceRunning, false, false)
	require.Equal(t, []string{"resume:" + slug, "ensure:" + slug}, r.fleet.requests[len(r.fleet.requests)-2:])
}

func TestMomoSessionRefundCannotReviveAfterImmediateRepurchase(t *testing.T) {
	r := newMomoIntegration(t)
	job := service.NewMomoWorkspaceReconciler(r.workspaces)
	user := r.user(t, service.StatusActive, false)
	grant, err := r.workspaces.Grant(r.ctx, user.ID)
	require.NoError(t, err)
	slug := grant.Workspace.Slug
	original := r.buyHosting(t, user)
	require.NoError(t, job.RunOnce(r.ctx))
	pair, err := r.auth.GenerateTokenPair(r.ctx, user, "")
	require.NoError(t, err)
	newSession := func() string {
		t.Helper()
		verifier := momoTestMaterial("verifier")
		callback, err := r.sessions.AuthorizeMomoSession(r.ctx, user.ID, pair.AccessToken, slug, momoTestMaterial("state"), momoTestMaterial(verifier))
		require.NoError(t, err)
		u, err := url.Parse(callback)
		require.NoError(t, err)
		out, err := r.sessions.ExchangeMomoSession(r.ctx, slug, u.Query().Get("code"), verifier)
		require.NoError(t, err)
		return out.Session
	}
	session := newSession()
	_, err = r.sessions.CheckMomoSession(r.ctx, slug, session)
	require.NoError(t, err)
	r.recordConfirmedRefund(t, user, original)
	_, err = r.sessions.CheckMomoSession(r.ctx, slug, session)
	require.ErrorIs(t, err, service.ErrMomoSessionInvalid)
	require.ErrorIs(t, r.workspaces.CheckHostingAccess(r.ctx, user.ID), service.ErrMomoHostingRequired)
	r.buyHosting(t, user)
	require.NoError(t, job.RunOnce(r.ctx))
	require.NoError(t, r.workspaces.CheckHostingAccess(r.ctx, user.ID))
	_, err = r.sessions.CheckMomoSession(r.ctx, slug, session)
	require.ErrorIs(t, err, service.ErrMomoSessionInvalid)
	_, err = r.sessions.CheckMomoSession(r.ctx, slug, newSession())
	require.NoError(t, err)
	require.Equal(t, []string{"ensure:" + slug, "ensure:" + slug}, r.fleet.requests)
}

func (r *momoIntegration) recordConfirmedRefund(t *testing.T, user *service.User, order momoTestOrder) {
	t.Helper()
	_, err := repository.GetIntegrationDB().ExecContext(r.ctx, `INSERT INTO momo_hosting_ledger (payment_order_id,user_id,kind,currency,amount_minor) VALUES ($1,$2,'refund','CNY',$3)`, order.id, user.ID, -order.priceFen)
	require.NoError(t, err)
}

func TestMomoWorkspaceStopsLateFleetResumeAfterRefund(t *testing.T) {
	r := newMomoIntegration(t)
	job := service.NewMomoWorkspaceReconciler(r.workspaces)
	user := r.user(t, service.StatusActive, false)
	grant, err := r.workspaces.Grant(r.ctx, user.ID)
	require.NoError(t, err)
	slug := grant.Workspace.Slug
	initial := r.buyHosting(t, user)
	require.NoError(t, job.RunOnce(r.ctx))
	r.recordConfirmedRefund(t, user, initial)
	require.NoError(t, job.RunOnce(r.ctx))
	row, err := r.repo.Get(r.ctx, user.ID)
	require.NoError(t, err)
	require.Equal(t, service.MomoWorkspaceSuspended, row.Status)

	renewal := r.buyHosting(t, user)
	started, release := make(chan struct{}), make(chan struct{})
	released := sync.OnceFunc(func() { close(release) })
	defer released()
	r.fleet.beforeResume = func() { close(started); <-release }
	resumed := make(chan error, 1)
	go func() { resumed <- job.RunOnce(r.ctx) }()
	select {
	case <-started:
	case <-time.After(3 * time.Second):
		t.Fatal("Fleet did not start the requested resume")
	}
	r.recordConfirmedRefund(t, user, renewal)
	released()
	require.NoError(t, <-resumed)
	require.NoError(t, job.RunOnce(r.ctx))
	require.Equal(t, []string{"ensure:" + slug, "suspend:" + slug, "resume:" + slug, "suspend:" + slug}, r.fleet.requests)
	require.Equal(t, service.MomoWorkspaceSuspended, r.fleet.seen[slug])
}

func TestMomoWorkspaceTrialStartsOnlyAfterFleetReadyAndExpires(t *testing.T) {
	r := newMomoIntegrationWithTrial(t, 3)
	job := service.NewMomoWorkspaceReconciler(r.workspaces)
	user := r.user(t, service.StatusActive, false)
	view, err := r.workspaces.GrantTrial(r.ctx, user.ID)
	require.NoError(t, err)
	slug := view.Workspace.Slug
	_, err = r.workspaces.GrantTrial(r.ctx, user.ID)
	require.ErrorIs(t, err, service.ErrMomoTrialUnavailable)
	r.fleet.dropEnsure = true
	require.NoError(t, job.RunOnce(r.ctx))
	config, err := r.workspaces.CustomerConfig(r.ctx, user.ID)
	require.NoError(t, err)
	require.NotNil(t, config.Trial)
	require.Equal(t, 3, config.Trial.Days)
	require.Nil(t, config.Trial.ExpiresAt)
	require.Equal(t, service.MomoHostingPendingActivation, config.Hosting.State)
	require.Empty(t, config.Workspace.URL)

	db := repository.GetIntegrationDB()
	forceDue := func() {
		t.Helper()
		_, err := db.ExecContext(r.ctx, `UPDATE momo_workspaces SET reconcile_at=NOW() WHERE user_id=$1`, user.ID)
		require.NoError(t, err)
	}
	forceDue()
	require.NoError(t, job.RunOnce(r.ctx))
	config, err = r.workspaces.CustomerConfig(r.ctx, user.ID)
	require.NoError(t, err)
	require.NotNil(t, config.Trial.ExpiresAt)
	require.WithinDuration(t, time.Now().Add(3*24*time.Hour), *config.Trial.ExpiresAt, 5*time.Second)
	require.Equal(t, service.MomoHostingActive, config.Hosting.State)
	require.Equal(t, "https://"+slug+".fixture.test", config.Workspace.URL)
	forceDue()
	require.NoError(t, job.RunOnce(r.ctx))
	unchanged, err := r.workspaces.CustomerConfig(r.ctx, user.ID)
	require.NoError(t, err)
	require.Equal(t, config.Trial.ExpiresAt, unchanged.Trial.ExpiresAt)
	require.NoError(t, r.workspaces.CheckHostingAccess(r.ctx, user.ID))
	paid, err := r.payments.GetMomoHostingEntitlement(r.ctx, user.ID)
	require.NoError(t, err)
	require.Nil(t, paid, "trial access must not create a paid entitlement")

	_, err = db.ExecContext(r.ctx, `UPDATE momo_workspaces SET trial_started_at=NOW()-INTERVAL '4 days', reconcile_at=NOW() WHERE user_id=$1`, user.ID)
	require.NoError(t, err)
	require.ErrorIs(t, r.workspaces.CheckHostingAccess(r.ctx, user.ID), service.ErrMomoHostingRequired)
	require.NoError(t, job.RunOnce(r.ctx))
	row, err := r.repo.Get(r.ctx, user.ID)
	require.NoError(t, err)
	require.True(t, row.BillingSuspended)
	require.Equal(t, service.MomoWorkspaceSuspended, row.Status)
	require.Equal(t, service.MomoWorkspaceSuspended, r.fleet.seen[slug])
	_, err = r.workspaces.GrantTrial(r.ctx, user.ID)
	require.ErrorIs(t, err, service.ErrMomoTrialUnavailable)

	r.buyHosting(t, user)
	require.NoError(t, job.RunOnce(r.ctx))
	config, err = r.workspaces.CustomerConfig(r.ctx, user.ID)
	require.NoError(t, err)
	require.Nil(t, config.Trial)
	require.Equal(t, service.MomoHostingActive, config.Hosting.State)
	require.Equal(t, slug, config.Workspace.Slug)
	require.NoError(t, r.workspaces.CheckHostingAccess(r.ctx, user.ID))
}
