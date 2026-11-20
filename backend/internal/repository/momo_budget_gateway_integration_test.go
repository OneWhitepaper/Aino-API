//go:build integration

package repository_test

import (
	"bytes"
	"encoding/csv"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/handler"
	"github.com/Wei-Shaw/sub2api/internal/repository"
	"github.com/Wei-Shaw/sub2api/internal/server/middleware"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"github.com/shopspring/decimal"
	"github.com/stretchr/testify/require"
)

type momoBudgetGatewayFixture struct {
	*desktopModelRig
	payerID, memberID, organizationID int64
	workspace                         *service.MomoWorkspaceService
	credential                        *service.MomoFleetModel
	router                            *gin.Engine
	upstreamCalls, outputCap          atomic.Int64
}

func newMomoBudgetGatewayFixture(t *testing.T) *momoBudgetGatewayFixture {
	t.Helper()
	r := newDesktopModelRig(t)
	f := &momoBudgetGatewayFixture{desktopModelRig: r, router: gin.New()}
	db := repository.GetIntegrationDB()
	payer, member := r.user(t, service.StatusActive, false), r.user(t, service.StatusActive, false)
	f.payerID, f.memberID = payer.ID, member.ID
	t.Cleanup(func() { repository.CleanupFundingIntegrationUsers(t, payer.ID, member.ID) })
	_, err := db.ExecContext(r.ctx, `UPDATE users SET balance=100 WHERE id=$1 OR id=$2`, payer.ID, member.ID)
	require.NoError(t, err)
	slug := "m-" + strings.ReplaceAll(uuid.NewString(), "-", "")[:24]
	_, err = db.ExecContext(r.ctx, `INSERT INTO momo_workspaces(user_id,slug,pilot_admitted,status) VALUES($1,$2,TRUE,'running')`, payer.ID, slug)
	require.NoError(t, err)
	t.Cleanup(func() {
		_, err := db.Exec(`DELETE FROM momo_organizations WHERE workspace_user_id=$1`, payer.ID)
		require.NoError(t, err)
		_, err = db.Exec(`DELETE FROM momo_workspaces WHERE user_id=$1`, payer.ID)
		require.NoError(t, err)
	})
	require.NoError(t, db.QueryRowContext(r.ctx, `INSERT INTO momo_organizations(workspace_user_id,name,seats,monthly_budget_usd,expires_at) VALUES($1,'Budget fixture',1,1,NOW()+INTERVAL '1 month') RETURNING id`, payer.ID).Scan(&f.organizationID))
	_, err = db.ExecContext(r.ctx, `INSERT INTO momo_organization_members(organization_id,user_id,role) VALUES($1,$2,'owner')`, f.organizationID, member.ID)
	require.NoError(t, err)

	group := r.group(t, false)
	group.RateMultiplier = 1
	const model = "fixture-momo-budget-chat"
	input, output := 2e-6, 6e-6
	group.ModelPricing = []service.ChannelModelPricing{{Models: []string{model}, InputPrice: &input, OutputPrice: &output}}
	require.NoError(t, r.groups.Update(r.ctx, group))
	require.NoError(t, r.userRepo.AddGroupToAllowedGroups(r.ctx, payer.ID, group.ID))
	entry := desktopEntry("budget-model", group.ID)
	entry.Model, entry.APIMode = model, "chat_completions"
	r.catalog(t, []service.DesktopModelEntry{entry}, entry.ID)
	funding := service.NewTeamFundingService(repository.NewTeamFundingRepository(r.client, db))
	r.keys.SetTeamFundingService(funding)
	r.keys.SetFundingPricing(r.billing, r.pricing)

	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		f.upstreamCalls.Add(1)
		if req.Method != http.MethodPost || req.URL.Path != "/v1/chat/completions" || req.Header.Get("Authorization") != "Bearer fixture-upstream-key" {
			http.Error(w, "unexpected fixture upstream request", http.StatusBadRequest)
			return
		}
		var body struct {
			Model               string `json:"model"`
			Stream              bool   `json:"stream"`
			MaxTokens           int64  `json:"max_tokens"`
			MaxCompletionTokens int64  `json:"max_completion_tokens"`
		}
		if err := json.NewDecoder(req.Body).Decode(&body); err != nil || body.Model != model {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		f.outputCap.Store(max(body.MaxTokens, body.MaxCompletionTokens))
		w.Header().Set("x-request-id", "fixture-momo-"+uuid.NewString())
		if body.Stream {
			w.Header().Set("Content-Type", "text/event-stream")
			_, _ = fmt.Fprintf(w, "data: {\"id\":\"chatcmpl_fixture\",\"object\":\"chat.completion.chunk\",\"model\":%q,\"choices\":[{\"index\":0,\"delta\":{\"role\":\"assistant\",\"content\":\"fixture\"},\"finish_reason\":null}]}\n\n", model)
			_, _ = fmt.Fprintf(w, "data: {\"id\":\"chatcmpl_fixture\",\"object\":\"chat.completion.chunk\",\"model\":%q,\"choices\":[{\"index\":0,\"delta\":{},\"finish_reason\":\"stop\"}]}\n\n", model)
			_, _ = fmt.Fprintf(w, "data: {\"id\":\"chatcmpl_fixture\",\"object\":\"chat.completion.chunk\",\"model\":%q,\"choices\":[],\"usage\":{\"prompt_tokens\":10,\"completion_tokens\":5,\"total_tokens\":15}}\n\ndata: [DONE]\n\n", model)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"id":"chatcmpl_fixture","object":"chat.completion","model":"`+model+`","choices":[{"index":0,"message":{"role":"assistant","content":"fixture"},"finish_reason":"stop"}],"usage":{"prompt_tokens":10,"completion_tokens":5,"total_tokens":15}}`)
	}))
	t.Cleanup(upstream.Close)
	cfg := &config.Config{RunMode: config.RunModeStandard}
	cfg.Default.RateMultiplier = 1
	cfg.Security.URLAllowlist.AllowPrivateHosts = true
	cfg.Security.URLAllowlist.AllowInsecureHTTP = true
	cfg.Momo = config.MomoConfig{FleetOrigin: upstream.URL, FleetToken: strings.Repeat("f", 43), WorkspaceDomain: "fixture.test", ModelID: entry.ID, ModelSigningKey: momoTestMaterial("budget model key")}
	workspaceRepo := repository.NewMomoWorkspaceRepository(db)
	credentials := service.NewMomoWorkspaceModelCredentials(workspaceRepo, repository.NewDesktopDeviceKeyRepository(r.client), r.keys, r.models, cfg)
	payments := service.NewPaymentService(r.client, nil, nil, nil, nil, nil, r.userRepo, nil, nil)
	f.workspace = service.NewMomoWorkspaceService(workspaceRepo, service.NewMomoFleetClient(cfg), payments, credentials, repository.NewLeaderLockCache(r.redis), cfg)
	f.credential, err = credentials.ForWorkspace(r.ctx, payer.ID, slug)
	require.NoError(t, err)
	stored, err := repository.NewDesktopDeviceKeyRepository(r.client).GetDeviceKey(r.ctx, payer.ID, slug)
	require.NoError(t, err)
	require.Equal(t, service.DesktopAppMoMo, stored.DesktopApp)
	require.Equal(t, "MoMo workspace", stored.Name)
	require.Equal(t, service.BillingPolicyBalanceOnly, stored.BillingPolicy)
	billingCache := service.NewBillingCacheService(nil, r.userRepo, r.subs, nil, nil, r.rates, cfg, nil)
	billingCache.SetTeamFundingService(funding)
	t.Cleanup(billingCache.Stop)
	accounts := repository.NewAccountRepository(r.client, db, nil)
	account := &service.Account{Name: "momo-budget-upstream-fixture", Platform: service.PlatformOpenAI, Type: service.AccountTypeAPIKey,
		Status: service.StatusActive, Schedulable: true, Concurrency: 5, Credentials: map[string]any{"base_url": upstream.URL, "api_key": "fixture-upstream-key"},
		Extra: map[string]any{"openai_responses_mode": "force_chat_completions"}}
	require.NoError(t, accounts.Create(r.ctx, account))
	t.Cleanup(func() { _ = accounts.Delete(r.ctx, account.ID) })
	require.NoError(t, accounts.BindGroups(r.ctx, account.ID, []int64{group.ID}))
	concurrency := service.NewConcurrencyService(repository.NewConcurrencyCache(r.redis, 1, 60))
	gateway := service.NewOpenAIGatewayService(accounts, repository.NewUsageLogRepository(r.client, db), repository.NewUsageBillingRepository(r.client, db),
		r.userRepo, r.subs, r.rates, repository.NewGatewayCache(r.redis), cfg, nil, concurrency, r.billing, nil, billingCache,
		repository.ProvideHTTPUpstream(cfg, accounts), &service.DeferredService{}, nil, nil, r.pricing, nil, nil, r.settings, nil)
	h := handler.NewOpenAIGatewayHandler(gateway, concurrency, billingCache, r.keys, nil, nil, nil, nil, cfg)
	f.router.POST("/v1/chat/completions", gin.HandlerFunc(middleware.ProvideWorkspaceAPIKeyAuthMiddleware(r.keys, nil, cfg, r.models, nil, f.workspace)),
		middleware.GroupModelAllowlist(), h.ChatCompletions)
	return f
}

func TestMomoBudgetChatRejectsPaidRequestsBeforeLoopbackUpstream(t *testing.T) {
	r := newMomoBudgetGatewayFixture(t)
	db := repository.GetIntegrationDB()
	payer, member, org := r.payerID, r.memberID, r.organizationID
	model := r.credential.Name
	dispatch := func(body, operation string) *httptest.ResponseRecorder {
		request := httptest.NewRequest(http.MethodPost, "/v1/chat/completions", strings.NewReader(body))
		request.Header.Set("Content-Type", "application/json")
		request.Header.Set("Authorization", "Bearer "+r.credential.Key)
		request.Header.Set("X-Aino-Model-ID", r.credential.ID)
		request.Header.Set("X-Aino-Operation-ID", operation)
		response := httptest.NewRecorder()
		r.router.ServeHTTP(response, request)
		return response
	}
	valid := `{"model":"` + model + `","messages":[{"role":"user","content":"hello"}]}`
	unbounded := `{"model":"` + model + `","messages":[{"role":"user","content":[{"type":"image_url","image_url":{"url":"https://invalid.fixture.test/photo.png"}}]}]}`
	rejected := dispatch(unbounded, uuid.NewString())
	require.Equal(t, http.StatusServiceUnavailable, rejected.Code, rejected.Body.String())
	require.Contains(t, rejected.Body.String(), "FUNDING_MODEL_LIMITS_UNAVAILABLE")
	require.Zero(t, r.upstreamCalls.Load())
	op := uuid.NewString()
	first := dispatch(valid, op)
	require.Equal(t, http.StatusOK, first.Code, first.Body.String())
	require.EqualValues(t, 1, r.upstreamCalls.Load())
	require.EqualValues(t, 4096, r.outputCap.Load())
	var settlementID int64
	var held, charged, status, requestID string
	var createdAt time.Time
	require.NoError(t, db.QueryRowContext(r.ctx, `SELECT id, amount::text, settled_amount::text, status, request_id, created_at
		FROM personal_funding_reservations WHERE member_user_id=$1`, payer).Scan(&settlementID, &held, &charged, &status, &requestID, &createdAt))
	require.Equal(t, "settled", status)
	require.Equal(t, "0.00005000", charged)
	require.True(t, decimal.RequireFromString(held).GreaterThan(decimal.RequireFromString(charged)))

	organizations := service.NewMomoOrganizationService(db, r.workspace)
	charges, err := organizations.RecentModelCharges(r.ctx, payer, 0)
	require.NoError(t, err)
	require.Len(t, charges, 1)
	require.Equal(t, settlementID, charges[0].ID)
	require.Equal(t, requestID, charges[0].Operation)
	require.Equal(t, status, charges[0].Status)
	require.Equal(t, charged, charges[0].Amount)

	createdAt = createdAt.UTC()
	month := time.Date(createdAt.Year(), createdAt.Month(), 1, 0, 0, 0, 0, time.UTC)
	var export bytes.Buffer
	require.NoError(t, organizations.ExportBilling(r.ctx, &export, org, member, month))
	records, err := csv.NewReader(&export).ReadAll()
	require.NoError(t, err)
	require.Equal(t, [][]string{
		{"settlement_id", "operation", "created_at_utc", "charged_usd"},
		{strconv.FormatInt(settlementID, 10), requestID, createdAt.Format(time.RFC3339), charged},
	}, records)

	replay := dispatch(valid, op)
	require.Equal(t, http.StatusConflict, replay.Code, replay.Body.String())
	require.EqualValues(t, 1, r.upstreamCalls.Load())
	_, err = db.ExecContext(r.ctx, `UPDATE momo_organizations SET monthly_budget_usd=$2::numeric WHERE id=$1`, org, held)
	require.NoError(t, err)
	second := dispatch(valid, uuid.NewString())
	require.Equal(t, http.StatusPaymentRequired, second.Code, second.Body.String())
	var refusal struct {
		Error struct{ Type, Code, Message string }
	}
	require.NoError(t, json.Unmarshal(second.Body.Bytes(), &refusal))
	require.Equal(t, "insufficient_quota", refusal.Error.Type)
	require.Equal(t, "MOMO_MONTHLY_BUDGET_EXCEEDED", refusal.Error.Code)
	require.Contains(t, refusal.Error.Message, "monthly model budget")
	require.EqualValues(t, 1, r.upstreamCalls.Load())
	for user, expected := range map[int64]string{payer: decimal.NewFromInt(100).Sub(decimal.RequireFromString(charged)).StringFixed(8), member: "100.00000000"} {
		var amount string
		require.NoError(t, db.QueryRowContext(r.ctx, `SELECT balance::text FROM users WHERE id=$1`, user).Scan(&amount))
		require.Equal(t, expected, amount)
	}
	_, err = db.ExecContext(r.ctx, `UPDATE momo_organizations SET monthly_budget_usd=1 WHERE id=$1`, org)
	require.NoError(t, err)
	_, err = db.ExecContext(r.ctx, `UPDATE users SET balance=0 WHERE id=$1`, payer)
	require.NoError(t, err)
	empty := dispatch(valid, uuid.NewString())
	require.Equal(t, http.StatusForbidden, empty.Code, empty.Body.String())
	require.Contains(t, empty.Body.String(), "FUNDING_UNAVAILABLE")
	_, err = db.ExecContext(r.ctx, `UPDATE users SET balance=100 WHERE id=$1`, payer)
	require.NoError(t, err)
	_, err = db.ExecContext(r.ctx, `UPDATE momo_workspaces SET status='suspended' WHERE user_id=$1`, payer)
	require.NoError(t, err)
	suspended := dispatch(valid, uuid.NewString())
	require.Equal(t, http.StatusForbidden, suspended.Code, suspended.Body.String())
	require.Contains(t, suspended.Body.String(), "MOMO_WORKSPACE_ACCESS_DENIED")
	_, err = db.ExecContext(r.ctx, `UPDATE momo_workspaces SET status='running' WHERE user_id=$1`, payer)
	require.NoError(t, err)
	_, err = db.ExecContext(r.ctx, `UPDATE momo_organizations SET expires_at=clock_timestamp() WHERE id=$1`, org)
	require.NoError(t, err)
	expired := dispatch(valid, uuid.NewString())
	require.GreaterOrEqual(t, expired.Code, 400, expired.Body.String())
	require.Contains(t, expired.Body.String(), "MOMO_HOSTING_REQUIRED")
	require.EqualValues(t, 1, r.upstreamCalls.Load())
	var rows int
	require.NoError(t, db.QueryRowContext(r.ctx, `SELECT count(*) FROM personal_funding_reservations WHERE member_user_id=$1`, payer).Scan(&rows))
	require.Equal(t, 1, rows)
	var amount string
	require.NoError(t, db.QueryRowContext(r.ctx, `SELECT balance::text FROM users WHERE id=$1`, member).Scan(&amount))
	require.Equal(t, "100.00000000", amount)
}

func TestMomoBudgetDashboardWarnsOnHoldsAndCurrentMonthSettlements(t *testing.T) {
	f := newMomoBudgetGatewayFixture(t)
	db := repository.GetIntegrationDB()
	var keyID int64
	require.NoError(t, db.QueryRowContext(f.ctx, `SELECT id FROM api_keys WHERE user_id=$1 AND desktop_app='momo'`, f.payerID).Scan(&keyID))
	now := time.Now().UTC()
	month := time.Date(now.Year(), now.Month(), 1, 0, 0, 0, 0, time.UTC)
	add := func(status, amount, settled string, when time.Time) {
		t.Helper()
		_, err := db.ExecContext(f.ctx, `INSERT INTO personal_funding_reservations(request_id,api_key_id,member_user_id,source,status,amount,settled_amount,created_at) VALUES($1,$2,$3,'personal_balance',$4,$5,$6,$7)`, uuid.NewString(), keyID, f.payerID, status, amount, settled, when)
		require.NoError(t, err)
	}
	s := service.NewMomoOrganizationService(db, f.workspace)
	check := func(status, settled, held string) {
		t.Helper()
		orgs, err := s.List(f.ctx, f.memberID)
		require.NoError(t, err)
		require.Len(t, orgs, 1)
		require.Equal(t, &service.MomoBudgetOverview{Month: month.Format("2006-01"), Limit: "1.00000000", Settled: settled, Held: held, Status: status}, orgs[0].Budget)
	}
	add("settled", "1", "1", month.Add(-time.Second))
	add("released", "1", "0", month)
	add("settled", "1", "0.4", month)
	check("normal", "0.40000000", "0.00000000")
	add("dispatched", "0.4", "0", month)
	check("warning", "0.40000000", "0.40000000")
	add("reserved", "0.2", "0", month)
	check("exhausted", "0.40000000", "0.60000000")
}
