package service

import (
	"context"
	"regexp"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	dbent "github.com/Wei-Shaw/sub2api/ent"
	"github.com/Wei-Shaw/sub2api/internal/payment"
	infraerrors "github.com/Wei-Shaw/sub2api/internal/pkg/errors"
	"github.com/Wei-Shaw/sub2api/internal/util/logredact"
)

var (
	momoRefundReference = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{2,79}$`)
	momoRefundAmount    = regexp.MustCompile(`^[0-9]{1,9}(\.[0-9]{1,2})?$`)
)

type MomoHostingRefundConfirmationDetails struct {
	MerchantID string `json:"merchant_id"`
}

type MomoHostingRefundConfirmationInput struct {
	MerchantOrder string `json:"merchant_order"`
	MerchantID    string `json:"merchant_id"`
	MerchantTrade string `json:"merchant_trade"`
	Amount        string `json:"amount"`
	Reference     string `json:"reference"`
	Note          string `json:"note"`
	Confirmed     bool   `json:"confirmed"`
}

func MomoHostingRefundConfirmationForOrder(o *dbent.PaymentOrder) *MomoHostingRefundConfirmationDetails {
	if o == nil || o.OrderType != payment.OrderTypeMomoHosting || o.Status != OrderStatusRefundPending ||
		o.PaidAt == nil || o.CompletedAt == nil || o.OutTradeNo == "" || o.PaymentTradeNo == "" ||
		o.Amount <= 0 || o.RefundAmount != o.Amount || o.PayAmount <= 0 {
		return nil
	}
	snapshot := psOrderProviderSnapshot(o)
	if snapshot == nil || snapshot.ProviderKey != payment.TypeEasyPay || snapshot.ProviderInstanceID == "" || snapshot.MerchantID == "" ||
		snapshot.ProviderInstanceID != psStringValue(o.ProviderInstanceID) || PaymentOrderCurrency(o) != payment.DefaultPaymentCurrency {
		return nil
	}
	return &MomoHostingRefundConfirmationDetails{MerchantID: snapshot.MerchantID}
}

func (s *PaymentService) ConfirmMomoHostingRefund(ctx context.Context, orderID, adminID int64, input MomoHostingRefundConfirmationInput) (*RefundResult, error) {
	if adminID <= 0 {
		return nil, infraerrors.Forbidden("MOMO_HOSTING_REFUND_ADMIN_REQUIRED", "sign in with an administrator account to record a refund confirmation")
	}
	order, err := s.GetOrderByID(ctx, orderID)
	if err != nil {
		return nil, err
	}
	target := MomoHostingRefundConfirmationForOrder(order)
	if target == nil {
		return nil, infraerrors.Conflict("MOMO_HOSTING_REFUND_CONFIRMATION_UNAVAILABLE", "only an original pending EasyPay hosting refund can be confirmed manually")
	}
	input.Note = strings.TrimSpace(input.Note)
	input.Reference = strings.TrimSpace(input.Reference)
	amount := strings.TrimSpace(input.Amount)
	currency := PaymentOrderCurrency(order)
	expectedAmount := formatGatewayRefundAmount(order.PayAmount, order)
	if !input.Confirmed || strings.TrimSpace(input.MerchantOrder) != order.OutTradeNo ||
		strings.TrimSpace(input.MerchantTrade) != order.PaymentTradeNo || strings.TrimSpace(input.MerchantID) != target.MerchantID ||
		!matchingMomoHostingRefundAmount(amount, expectedAmount, currency) || !momoRefundReference.MatchString(input.Reference) || !validMomoHostingRefundNote(input.Note) {
		return nil, infraerrors.BadRequest("MOMO_HOSTING_REFUND_CONFIRMATION_INVALID", "provide the matching merchant order, trade and full refunded amount, a non-sensitive reference and a note")
	}
	pending, err := s.latestRefundPendingDetail(ctx, orderID)
	if err != nil {
		return nil, err
	}
	if pending.RefundID != momoHostingRefundRequestID(order) || pending.RefundAmount != order.RefundAmount ||
		!pending.DeductionHeld || pending.DeductionType != payment.DeductionTypeNone ||
		pending.BalanceDeducted != 0 || pending.SubDaysDeducted != 0 || pending.SubscriptionID != 0 {
		return nil, infraerrors.Conflict("MOMO_HOSTING_REFUND_ATTEMPT_MISSING", "the original full hosting refund attempt could not be verified")
	}
	plan := s.refundFinalizePlan(order)
	pending.applyTo(plan)
	plan.momoHostingConfirmation = &momoHostingRefundConfirmation{
		operator: "admin:" + strconv.FormatInt(adminID, 10),
		detail: map[string]any{
			"provider": payment.TypeEasyPay, "original_refund_id": pending.RefundID,
			"merchant_order": order.OutTradeNo, "merchant_id": target.MerchantID, "merchant_trade": order.PaymentTradeNo,
			"currency": currency, "amount": expectedAmount, "reference": input.Reference, "note": input.Note,
		},
	}
	return s.finalizePendingRefundSuccess(ctx, plan)
}

type momoHostingRefundConfirmation struct {
	operator string
	detail   map[string]any
}

func matchingMomoHostingRefundAmount(amount, expected, currency string) bool {
	if !momoRefundAmount.MatchString(amount) {
		return false
	}
	observed, err := payment.AmountToMinorUnit(amount, currency)
	if err != nil {
		return false
	}
	original, err := payment.AmountToMinorUnit(expected, currency)
	return err == nil && observed == original
}

func validMomoHostingRefundNote(note string) bool {
	return note != "" && utf8.ValidString(note) && utf8.RuneCountInString(note) <= 400 &&
		strings.IndexFunc(note, func(r rune) bool { return unicode.IsControl(r) && r != '\n' }) < 0 &&
		logredact.RedactText(note, "api_key", "secret", "pkey", "authorization", "private_key", "token") == note
}
