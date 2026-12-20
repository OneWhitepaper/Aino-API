//go:build integration

package service_test

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/payment"
	infraerrors "github.com/Wei-Shaw/sub2api/internal/pkg/errors"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
)

func TestMomoHostingPurchaseActivationRenewalAndRefund(t *testing.T) {
	rig := newPaymentIdempotencyRig(t)
	ctx := context.Background()
	var paidOrders sync.Map
	rig.queryReply = func(w http.ResponseWriter, req *http.Request) {
		merchant := req.Form.Get("out_trade_no")
		if paid, ok := paidOrders.Load(merchant); ok {
			_, _ = fmt.Fprintf(w, `{"code":1,"status":1,"money":%q,"trade_no":"fixture","out_trade_no":%q}`, paid, merchant)
			return
		}
		_, _ = w.Write([]byte(`{"code":1,"status":0}`))
	}
	notify := func(merchant, amount string) *httptest.ResponseRecorder {
		return rig.notify(merchant, amount, "fixture", "TRADE_SUCCESS", true)
	}
	plan, err := rig.payments.PublishMomoHostingPlan(ctx, service.MomoHostingPlanInput{
		Code: "hosting-starter", Name: "MoMo Starter", Currency: "CNY", PriceMinor: 2500, TermDays: 30,
	})
	require.NoError(t, err)
	firstTerms := service.MomoHostingServiceTerms{
		WorkspaceCount: 1, CPUQuotaPercent: 100, MemoryMiB: 1024, DataMiB: 4096, ExportRequestDaysAfterStop: 30,
	}
	require.Equal(t, firstTerms, plan.MomoHostingServiceTerms)
	request := service.CreateOrderRequest{
		UserID: rig.userID, ClientOrderID: uuid.NewString(), PaymentType: payment.TypeAlipay,
		OrderType: payment.OrderTypeMomoHosting, PlanID: plan.ID,
	}
	purchasable, err := rig.payments.MomoHostingPurchasable(ctx, rig.userID)
	require.NoError(t, err)
	require.False(t, purchasable)
	_, err = rig.payments.CreateOrder(ctx, request)
	require.Error(t, err)
	_, err = rig.db.ExecContext(ctx, `INSERT INTO momo_workspaces (user_id, slug, pilot_admitted) VALUES ($1, 'm-0123456789abcdef01234567', TRUE)`, rig.userID)
	require.NoError(t, err)
	initial, err := rig.payments.CreateOrder(ctx, request)
	require.NoError(t, err)
	require.Equal(t, 25.0, initial.PayAmount)
	duplicate, err := rig.payments.CreateOrder(ctx, request)
	require.NoError(t, err)
	require.Equal(t, initial.OrderID, duplicate.OrderID)
	require.EqualValues(t, 1, rig.creates.Load())
	unpaid, err := rig.payments.GetMomoHostingEntitlement(ctx, rig.userID)
	require.NoError(t, err)
	require.Nil(t, unpaid)

	nextPlan, err := rig.payments.PublishMomoHostingPlan(ctx, service.MomoHostingPlanInput{
		Code: "hosting-starter", Name: "MoMo Starter", Currency: "CNY", PriceMinor: 4100, TermDays: 10,
	})
	require.NoError(t, err)
	require.Equal(t, plan.Version+1, nextPlan.Version)
	require.Equal(t, firstTerms, nextPlan.MomoHostingServiceTerms)
	_, err = rig.db.ExecContext(ctx, `UPDATE momo_hosting_plan_versions
		SET cpu_quota_percent=200, memory_mib=2048, data_mib=8192, export_request_days_after_stop=45 WHERE id=$1`, nextPlan.ID)
	require.NoError(t, err)
	catalog, err := rig.payments.ListMomoHostingPlans(ctx, true)
	require.NoError(t, err)
	require.Len(t, catalog, 1)
	require.Equal(t, nextPlan.ID, catalog[0].ID)
	newTerms := service.MomoHostingServiceTerms{
		WorkspaceCount: 1, CPUQuotaPercent: 200, MemoryMiB: 2048, DataMiB: 8192, ExportRequestDaysAfterStop: 45,
	}
	require.Equal(t, newTerms, catalog[0].MomoHostingServiceTerms)
	retiredRequest := request
	retiredRequest.ClientOrderID = uuid.NewString()
	_, err = rig.payments.CreateOrder(ctx, retiredRequest)
	require.Equal(t, "MOMO_HOSTING_PLAN_NOT_AVAILABLE", infraerrors.Reason(err))
	_, err = rig.db.ExecContext(ctx, `UPDATE momo_workspaces SET pilot_admitted = FALSE WHERE user_id = $1`, rig.userID)
	require.NoError(t, err)
	recovered, err := rig.payments.CreateOrder(ctx, request)
	require.NoError(t, err)
	require.Equal(t, initial.OrderID, recovered.OrderID)
	require.EqualValues(t, 1, rig.creates.Load())

	require.Equal(t, http.StatusBadRequest, rig.notify(initial.OutTradeNo, "25.00", "fixture", "TRADE_SUCCESS", false).Code)
	require.Equal(t, http.StatusBadGateway, notify(initial.OutTradeNo, "25.00").Code)
	paidOrders.Store(initial.OutTradeNo, "24.99")
	require.Equal(t, http.StatusInternalServerError, notify(initial.OutTradeNo, "24.99").Code)
	stillUnpaid, err := rig.payments.GetMomoHostingEntitlement(ctx, rig.userID)
	require.NoError(t, err)
	require.Nil(t, stillUnpaid)
	paidOrders.Store(initial.OutTradeNo, "25.00")
	for range 2 {
		response := notify(initial.OutTradeNo, "25.00")
		require.Equal(t, http.StatusOK, response.Code, response.Body.String())
	}
	pending, err := rig.payments.GetMomoHostingEntitlement(ctx, rig.userID)
	require.NoError(t, err)
	require.NotNil(t, pending)
	require.Equal(t, "pending_activation", pending.State)
	require.Equal(t, 30, pending.PendingDays)
	require.Nil(t, pending.ExpiresAt)

	_, err = rig.db.ExecContext(ctx, `UPDATE momo_workspaces SET pilot_admitted = TRUE WHERE user_id = $1`, rig.userID)
	require.NoError(t, err)
	ready, err := rig.payments.MarkMomoHostingReady(ctx, rig.userID)
	require.NoError(t, err)
	require.Equal(t, "active", ready.State)
	require.WithinDuration(t, time.Now().Add(30*24*time.Hour), *ready.ExpiresAt, time.Minute)
	again, err := rig.payments.MarkMomoHostingReady(ctx, rig.userID)
	require.NoError(t, err)
	require.Equal(t, ready.ExpiresAt, again.ExpiresAt)

	request.ClientOrderID = uuid.NewString()
	request.PlanID = nextPlan.ID
	renewal, err := rig.payments.CreateOrder(ctx, request)
	require.NoError(t, err)
	paidOrders.Store(renewal.OutTradeNo, "41.00")
	var wait sync.WaitGroup
	callbacks := make(chan *httptest.ResponseRecorder, 2)
	for range 2 {
		wait.Go(func() { callbacks <- notify(renewal.OutTradeNo, "41.00") })
	}
	wait.Wait()
	close(callbacks)
	for response := range callbacks {
		require.Equal(t, http.StatusOK, response.Code, response.Body.String())
	}
	renewed, err := rig.payments.GetMomoHostingEntitlement(ctx, rig.userID)
	require.NoError(t, err)
	require.Equal(t, ready.ExpiresAt.Add(10*24*time.Hour), *renewed.ExpiresAt)

	_, err = rig.client.PaymentProviderInstance.Update().SetRefundEnabled(true).Save(ctx)
	require.NoError(t, err)
	_, _, err = rig.payments.PrepareRefund(ctx, renewal.OrderID, 1, "partial", false, true)
	require.Equal(t, "MOMO_HOSTING_FULL_REFUND_REQUIRED", infraerrors.Reason(err))
	refund, warning, err := rig.payments.PrepareRefund(ctx, renewal.OrderID, 0, "fixture", false, true)
	require.NoError(t, err)
	require.Nil(t, warning)
	result, err := rig.payments.ExecuteRefund(ctx, refund)
	require.NoError(t, err)
	require.True(t, result.Success)
	require.EqualValues(t, 1, rig.refunds.Load())
	amt, ok := rig.merchantRefunds.Load(renewal.OutTradeNo)
	require.True(t, ok)
	require.Equal(t, "41.00", amt)
	require.Equal(t, http.StatusOK, notify(renewal.OutTradeNo, "41.00").Code)
	refunded, err := rig.payments.GetMomoHostingEntitlement(ctx, rig.userID)
	require.NoError(t, err)
	require.Equal(t, ready.ExpiresAt, refunded.ExpiresAt)

	rig.loseRefundResponse.Store(true)
	refund, _, err = rig.payments.PrepareRefund(ctx, initial.OrderID, 0, "fixture", false, true)
	require.NoError(t, err)
	result, err = rig.payments.ExecuteRefund(ctx, refund)
	require.NoError(t, err)
	require.False(t, result.Success)
	require.True(t, result.Pending)
	require.NotEmpty(t, result.Warning)
	rig.restart()
	order, err := rig.client.PaymentOrder.Get(ctx, initial.OrderID)
	require.NoError(t, err)
	require.Equal(t, service.OrderStatusRefundPending, order.Status)
	_, _, err = rig.payments.PrepareRefund(ctx, initial.OrderID, 0, "duplicate", false, false)
	require.Equal(t, "INVALID_STATUS", infraerrors.Reason(err))
	_, err = rig.payments.ExecuteRefund(ctx, refund)
	require.Equal(t, "CONFLICT", infraerrors.Reason(err))
	_, err = rig.payments.QueryAndFinalizeRefund(ctx, initial.OrderID)
	require.Equal(t, "REFUND_QUERY_UNSUPPORTED", infraerrors.Reason(err))
	require.EqualValues(t, 2, rig.refunds.Load())
	require.Equal(t, http.StatusOK, notify(initial.OutTradeNo, "25.00").Code)
	unchanged, err := rig.payments.GetMomoHostingEntitlement(ctx, rig.userID)
	require.NoError(t, err)
	require.Equal(t, ready, unchanged)

	_, err = rig.db.ExecContext(ctx, `UPDATE momo_hosting_order_snapshots SET activated_at = NOW() - INTERVAL '31 days' WHERE payment_order_id = $1`, initial.OrderID)
	require.NoError(t, err)
	expired, err := rig.payments.GetMomoHostingEntitlement(ctx, rig.userID)
	require.NoError(t, err)
	require.Equal(t, service.MomoHostingExpired, expired.State)
	require.True(t, expired.ExpiresAt.Before(time.Now()))
	request.ClientOrderID = uuid.NewString()
	resumption, err := rig.payments.CreateOrder(ctx, request)
	require.NoError(t, err)
	paidOrders.Store(resumption.OutTradeNo, "41.00")
	require.Equal(t, http.StatusOK, notify(resumption.OutTradeNo, "41.00").Code)
	awaitingRestart, err := rig.payments.GetMomoHostingEntitlement(ctx, rig.userID)
	require.NoError(t, err)
	require.Equal(t, service.MomoHostingPendingActivation, awaitingRestart.State)
	require.Equal(t, 10, awaitingRestart.PendingDays)
	require.Equal(t, expired.ExpiresAt, awaitingRestart.ExpiresAt)
	resumed, err := rig.payments.MarkMomoHostingReady(ctx, rig.userID)
	require.NoError(t, err)
	require.Equal(t, service.MomoHostingActive, resumed.State)
	require.WithinDuration(t, time.Now().Add(10*24*time.Hour), *resumed.ExpiresAt, time.Minute)

	person, err := rig.client.User.Get(ctx, rig.userID)
	require.NoError(t, err)
	require.Zero(t, person.Balance)
	require.Zero(t, person.TotalRecharged)
	require.Zero(t, rig.client.UserSubscription.Query().CountX(ctx))
	ledger, err := rig.payments.ListMomoHostingLedger(ctx, rig.userID, 0, 10)
	require.NoError(t, err)
	require.Len(t, ledger, 4)
	require.Equal(t, "refund", ledger[1].Kind)
	require.EqualValues(t, -4100, ledger[1].AmountMinor)
	require.Equal(t, initial.OrderID, ledger[3].OrderID)
	require.Equal(t, plan.Version, ledger[3].PlanVersion)
	require.Equal(t, plan.TermDays, ledger[3].TermDays)
	require.Equal(t, firstTerms, ledger[3].MomoHostingServiceTerms)
	require.Equal(t, renewal.OrderID, ledger[1].OrderID)
	require.Equal(t, newTerms, ledger[1].MomoHostingServiceTerms)
}
