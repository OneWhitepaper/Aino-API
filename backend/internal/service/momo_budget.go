package service

import (
	"context"
	"net/http"

	infraerrors "github.com/Wei-Shaw/sub2api/internal/pkg/errors"
)

var ErrMomoBudgetExceeded = infraerrors.New(http.StatusPaymentRequired, "MOMO_MONTHLY_BUDGET_EXCEEDED", "This request would exceed the MoMo organization's monthly model budget.")

type momoBudgetPayerReader interface {
	IsMomoBudgetPayer(context.Context, int64) (bool, error)
}
