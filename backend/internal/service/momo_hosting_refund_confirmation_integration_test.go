//go:build integration

package service_test

import (
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/Wei-Shaw/sub2api/ent/paymentauditlog"
	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/handler"
	adminhandler "github.com/Wei-Shaw/sub2api/internal/handler/admin"
	"github.com/Wei-Shaw/sub2api/internal/payment"
	"github.com/Wei-Shaw/sub2api/internal/repository"
	"github.com/Wei-Shaw/sub2api/internal/server/middleware"
	"github.com/Wei-Shaw/sub2api/internal/server/routes"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
)

func TestMomoHostingAdminConfirmsOriginalEasyPayRefund(t *testing.T) {
	rig := newPaymentIdempotencyRig(t)
	ctx := context.Background()
	_, err := rig.db.ExecContext(ctx, `INSERT INTO momo_workspaces (user_id, slug, pilot_admitted) VALUES ($1, 'm-0123456789abcdef01234567', TRUE)`, rig.userID)
	require.NoError(t, err)
	plan, err := rig.payments.PublishMomoHostingPlan(ctx, service.MomoHostingPlanInput{
		Code: "hosting-starter", Name: "MoMo Starter", Currency: "CNY", PriceMinor: 2500, TermDays: 30,
	})
	require.NoError(t, err)
	order, err := rig.payments.CreateOrder(ctx, service.CreateOrderRequest{
		UserID: rig.userID, ClientOrderID: uuid.NewString(), PaymentType: payment.TypeAlipay,
		OrderType: payment.OrderTypeMomoHosting, PlanID: plan.ID,
	})
	require.NoError(t, err)
	rig.queryReply = func(w http.ResponseWriter, req *http.Request) {
		_, _ = fmt.Fprintf(w, `{"code":1,"status":1,"money":"25.00","trade_no":"fixture","out_trade_no":%q}`, req.Form.Get("out_trade_no"))
	}
	notify := func() {
		require.Equal(t, http.StatusOK, rig.notify(order.OutTradeNo, "25.00", "fixture", "TRADE_SUCCESS", true).Code)
	}
	notify()
	active, err := rig.payments.MarkMomoHostingReady(ctx, rig.userID)
	require.NoError(t, err)
	require.Equal(t, service.MomoHostingActive, active.State)
	_, err = rig.client.PaymentProviderInstance.Update().SetRefundEnabled(true).Save(ctx)
	require.NoError(t, err)

	admin, err := rig.client.User.Create().SetEmail("finance@example.test").SetPasswordHash("fixture").SetRole(service.RoleAdmin).SetStatus(service.StatusActive).Save(ctx)
	require.NoError(t, err)
	settingsRepo := repository.NewSettingRepository(rig.client)
	settings := service.NewSettingService(settingsRepo, nil)
	_, err = settings.AcceptAdminCompliance(ctx, service.AdminComplianceAcceptInput{AdminUserID: admin.ID, Phrase: service.AdminComplianceAckPhraseEN, Language: "en"})
	require.NoError(t, err)
	const fixtureAdminKey = "fixture-admin-key"
	require.NoError(t, settingsRepo.Set(ctx, service.SettingKeyAdminAPIKey, fixtureAdminKey))
	users := repository.NewUserRepository(rig.client, rig.db)
	auth := service.NewAuthService(rig.client, users, nil, nil, &config.Config{JWT: config.JWTConfig{Secret: "fixture-token-secret-never-used-outside-this-test", ExpireHour: 1}}, settings, nil, nil, nil, nil, nil, nil, nil)
	userService := service.NewUserService(users, settingsRepo, nil, nil)
	jwt := func(id int64) string {
		u, err := userService.GetByID(ctx, id)
		require.NoError(t, err)
		token, err := auth.GenerateToken(ctx, u)
		require.NoError(t, err)
		return token
	}
	adminJWT, memberJWT := jwt(admin.ID), jwt(rig.userID)
	requestAudit := service.NewAuditLogService(repository.NewAuditLogRepository(rig.db), settings)
	requestAudit.Start()
	t.Cleanup(requestAudit.Stop)
	router := func() *gin.Engine {
		r := gin.New()
		routes.RegisterPaymentRoutes(r.Group("/api/v1"), handler.NewPaymentHandler(rig.payments, rig.cfg), handler.NewPaymentWebhookHandler(rig.payments, payment.NewRegistry()), adminhandler.NewPaymentHandler(rig.payments, rig.cfg),
			middleware.JWTAuthMiddleware(func(c *gin.Context) { c.Next() }), middleware.NewAdminAuthMiddleware(auth, userService, settings, nil),
			middleware.NewAuditLogMiddleware(requestAudit), settings, nil, nil)
		return r
	}
	r := router()
	orderPath := fmt.Sprintf("/api/v1/admin/payment/orders/%d", order.OrderID)
	request := func(method, path, body, token, key string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(method, path, strings.NewReader(body))
		if body != "" {
			req.Header.Set("Content-Type", "application/json")
		}
		if token != "" {
			req.Header.Set("Authorization", "Bearer "+token)
		}
		if key != "" {
			req.Header.Set("x-api-key", key)
		}
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		return w
	}
	post := func(action, body, token, key string) *httptest.ResponseRecorder {
		return request(http.MethodPost, orderPath+"/refund"+action, body, token, key)
	}
	evidence := map[string]any{
		"merchant_order": order.OutTradeNo, "merchant_id": "fixture", "merchant_trade": "fixture", "amount": "25.00",
		"reference": "receipt-25", "note": "Matched the settled full refund in the merchant portal.", "confirmed": true,
	}
	payload := func(field string, value any) string {
		data := make(map[string]any, len(evidence))
		for k, v := range evidence {
			data[k] = v
		}
		if field != "" {
			data[field] = value
		}
		encoded, err := json.Marshal(data)
		require.NoError(t, err)
		return string(encoded)
	}
	body := payload("", nil)
	resp := post("/confirm", body, adminJWT, "")
	require.Equal(t, http.StatusConflict, resp.Code, resp.Body.String())

	rig.loseRefundResponse.Store(true)
	resp = post("", `{"reason":"fixture","deduct_balance":true}`, adminJWT, "")
	require.Equal(t, http.StatusOK, resp.Code, resp.Body.String())
	require.Contains(t, resp.Body.String(), `"pending":true`)
	merchantAmount, exists := rig.merchantRefunds.Load(order.OutTradeNo)
	require.True(t, exists, "the fixture merchant accepted the original request before disconnecting")
	require.Equal(t, "25.00", merchantAmount)
	rig.restart()
	r = router()
	resp = post("/confirm", body, "", "")
	require.Equal(t, http.StatusUnauthorized, resp.Code, resp.Body.String())
	resp = post("/confirm", body, memberJWT, "")
	require.Equal(t, http.StatusForbidden, resp.Code, resp.Body.String())
	resp = post("/confirm", body, "", fixtureAdminKey)
	require.Equal(t, http.StatusForbidden, resp.Code, resp.Body.String())
	resp = post("/query", "", adminJWT, "")
	require.Equal(t, http.StatusBadRequest, resp.Code, resp.Body.String())
	require.Contains(t, resp.Body.String(), "REFUND_QUERY_UNSUPPORTED")
	resp = post("", `{"reason":"duplicate original attempt"}`, adminJWT, "")
	require.Equal(t, http.StatusBadRequest, resp.Code, resp.Body.String())

	for _, tc := range []struct {
		field string
		value any
	}{
		{"confirmed", false}, {"merchant_order", "different-order"}, {"merchant_id", "wrong-merchant"}, {"merchant_trade", "different-trade"},
		{"amount", "24.99"}, {"amount", "25.001"}, {"reference", "  "}, {"reference", "https://merchant.example/receipt?api_key=secret"},
		{"note", "  "}, {"note", "password=fixture-secret"},
	} {
		resp := post("/confirm", payload(tc.field, tc.value), adminJWT, "")
		require.Equal(t, http.StatusBadRequest, resp.Code, "%s: %s", tc.field, resp.Body.String())
		require.NotContains(t, resp.Body.String(), "fixture-secret")
	}
	pending, err := rig.client.PaymentOrder.Get(ctx, order.OrderID)
	require.NoError(t, err)
	resp = request(http.MethodGet, "/api/v1/admin/payment/orders", "", adminJWT, "")
	require.Equal(t, http.StatusOK, resp.Code, resp.Body.String())
	require.Contains(t, resp.Body.String(), `"manual_refund_confirmation":{"merchant_id":"fixture"}`)
	require.Contains(t, resp.Body.String(), `"payment_trade_no":"fixture"`)
	require.NotContains(t, resp.Body.String(), `"provider_snapshot"`)
	for _, provider := range []string{payment.TypeAlipay, payment.TypeWxpay} {
		snapshot := maps.Clone(pending.ProviderSnapshot)
		snapshot["provider_key"] = provider
		require.NoError(t, rig.client.PaymentOrder.UpdateOneID(order.OrderID).SetProviderSnapshot(snapshot).Exec(ctx))
		resp = request(http.MethodGet, orderPath, "", adminJWT, "")
		require.Equal(t, http.StatusOK, resp.Code, resp.Body.String())
		require.NotContains(t, resp.Body.String(), `"manual_refund_confirmation"`)
		resp = post("/confirm", body, adminJWT, "")
		require.Equal(t, http.StatusConflict, resp.Code, resp.Body.String())
		require.Contains(t, resp.Body.String(), "MOMO_HOSTING_REFUND_CONFIRMATION_UNAVAILABLE")
	}
	require.NoError(t, rig.client.PaymentOrder.UpdateOneID(order.OrderID).SetProviderSnapshot(pending.ProviderSnapshot).Exec(ctx))
	attempt, err := rig.client.PaymentAuditLog.Query().Where(
		paymentauditlog.OrderIDEQ(fmt.Sprint(order.OrderID)), paymentauditlog.ActionEQ("REFUND_PENDING"),
	).Only(ctx)
	require.NoError(t, err)
	require.NoError(t, rig.client.PaymentAuditLog.UpdateOneID(attempt.ID).SetAction("FIXTURE_REMOVED_PENDING").Exec(ctx))
	resp = post("/confirm", body, adminJWT, "")
	require.Equal(t, http.StatusConflict, resp.Code, resp.Body.String())
	require.Contains(t, resp.Body.String(), "MOMO_HOSTING_REFUND_ATTEMPT_MISSING")
	require.NoError(t, rig.client.PaymentAuditLog.UpdateOneID(attempt.ID).SetAction("REFUND_PENDING").Exec(ctx))
	pending, err = rig.client.PaymentOrder.Get(ctx, order.OrderID)
	require.NoError(t, err)
	require.Equal(t, service.OrderStatusRefundPending, pending.Status)
	unchanged, err := rig.payments.GetMomoHostingEntitlement(ctx, rig.userID)
	require.NoError(t, err)
	require.Equal(t, active, unchanged)
	var accessVersion int64
	require.NoError(t, rig.db.QueryRowContext(ctx, `SELECT access_version FROM momo_workspaces WHERE user_id=$1`, rig.userID).Scan(&accessVersion))

	queriesBeforeConfirmation := rig.queries.Load()
	observed := make(chan *httptest.ResponseRecorder, 2)
	var wait sync.WaitGroup
	for range 2 {
		wait.Go(func() { observed <- post("/confirm", body, adminJWT, "") })
	}
	wait.Wait()
	close(observed)
	var statuses []int
	for resp := range observed {
		statuses = append(statuses, resp.Code)
		if resp.Code == http.StatusOK {
			require.Contains(t, resp.Body.String(), `"success":true`)
		}
	}
	require.ElementsMatch(t, []int{http.StatusOK, http.StatusConflict}, statuses)
	require.Equal(t, queriesBeforeConfirmation, rig.queries.Load())
	notify()
	confirmed, err := rig.client.PaymentOrder.Get(ctx, order.OrderID)
	require.NoError(t, err)
	require.Equal(t, service.OrderStatusRefunded, confirmed.Status)
	require.Equal(t, pending.RefundReason, confirmed.RefundReason)
	entitlement, err := rig.payments.GetMomoHostingEntitlement(ctx, rig.userID)
	require.NoError(t, err)
	require.Equal(t, service.MomoHostingRevoked, entitlement.State)
	ledger, err := rig.payments.ListMomoHostingLedger(ctx, rig.userID, 0, 10)
	require.NoError(t, err)
	require.Len(t, ledger, 2)
	require.Equal(t, "refund", ledger[0].Kind)
	require.Equal(t, order.OrderID, ledger[0].OrderID)
	require.EqualValues(t, -2500, ledger[0].AmountMinor)
	audits, err := rig.payments.GetOrderAuditLogs(ctx, order.OrderID)
	require.NoError(t, err)
	var confirmations, successes int
	for _, audit := range audits {
		switch audit.Action {
		case "REFUND_SUCCESS":
			successes++
		case "MOMO_HOSTING_REFUND_CONFIRMED":
			confirmations++
			require.Equal(t, fmt.Sprintf("admin:%d", admin.ID), audit.Operator)
			require.JSONEq(t, fmt.Sprintf(`{"provider":"easypay","original_refund_id":%q,"merchant_order":%q,"merchant_id":"fixture","merchant_trade":"fixture","currency":"CNY","amount":"25.00","reference":"receipt-25","note":"Matched the settled full refund in the merchant portal."}`, order.OutTradeNo+"-refund-momo", order.OutTradeNo), audit.Detail)
		}
	}
	require.Equal(t, 1, confirmations)
	require.Equal(t, 1, successes)
	requestAudit.Stop()
	var audited, retainedEvidence int
	require.NoError(t, rig.db.QueryRowContext(ctx, `SELECT count(*), count(*) FILTER (WHERE request_body <> '<credential-bearing body omitted>')
		FROM audit_logs WHERE method = 'POST' AND path = '/api/v1/admin/payment/orders/:id/refund/confirm'`,
	).Scan(&audited, &retainedEvidence))
	require.Greater(t, audited, 1)
	require.Zero(t, retainedEvidence)
	var nextVersion int64
	var reconcile bool
	require.NoError(t, rig.db.QueryRowContext(ctx, `SELECT access_version, reconcile_at IS NOT NULL FROM momo_workspaces WHERE user_id=$1`, rig.userID).Scan(&nextVersion, &reconcile))
	require.Equal(t, accessVersion+1, nextVersion)
	require.True(t, reconcile)
	person, err := rig.client.User.Get(ctx, rig.userID)
	require.NoError(t, err)
	require.Zero(t, person.Balance)
	require.Zero(t, rig.client.UserSubscription.Query().CountX(ctx))
	require.EqualValues(t, 1, rig.refunds.Load())
}
