package repository

import (
	"context"
	"database/sql"
	"errors"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/service"
)

const momoBudgetPayerSQL = `SELECT EXISTS(SELECT 1 FROM momo_organizations WHERE workspace_user_id=$1)`

func (r *teamFundingRepository) IsMomoBudgetPayer(ctx context.Context, user int64) (bool, error) {
	var exists bool
	err := r.db.QueryRowContext(ctx, momoBudgetPayerSQL, user).Scan(&exists)
	return exists, err
}

// The caller holds the payer's user row lock. The organization share lock
// serializes cap changes with admission; settlement and release use the same
// payer lock and can only reduce the amount counted for a hold.
func checkMomoMonthlyBudget(ctx context.Context, tx *sql.Tx, user int64, attributedAt time.Time, increment string) error {
	var budget string
	var active bool
	err := tx.QueryRowContext(ctx, `SELECT monthly_budget_usd::text,expires_at>clock_timestamp()
		FROM momo_organizations WHERE workspace_user_id=$1 FOR SHARE`, user).Scan(&budget, &active)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	if !active {
		return service.ErrFundingUnavailable
	}
	month := attributedAt.UTC()
	start := time.Date(month.Year(), month.Month(), 1, 0, 0, 0, 0, time.UTC)
	var within bool
	err = tx.QueryRowContext(ctx, `SELECT $2::numeric > 0 AND COALESCE(SUM(CASE
		WHEN status='settled' THEN settled_amount ELSE amount END),0) + $3::numeric <= $2::numeric
		FROM personal_funding_reservations
		WHERE member_user_id=$1 AND created_at >= $4 AND created_at < $5
		  AND status IN ('reserved','queued','dispatched','settled')`, user, budget, increment, start, start.AddDate(0, 1, 0)).Scan(&within)
	if err != nil {
		return err
	}
	if !within {
		return service.ErrMomoBudgetExceeded
	}
	return nil
}

func rejectMomoDirectUsageBilling(ctx context.Context, tx *sql.Tx, cmd *service.UsageBillingCommand) error {
	var dedicated bool
	err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM momo_organizations o
		WHERE o.workspace_user_id IN ($1,$2) OR o.workspace_user_id=(SELECT user_id FROM api_keys WHERE id=$3)
		OR o.workspace_user_id=(SELECT user_id FROM user_subscriptions WHERE id=$4))`,
		cmd.UserID, cmd.PayerUserID, cmd.APIKeyID, cmd.SubscriptionID).Scan(&dedicated)
	if err != nil {
		return err
	}
	if dedicated {
		return service.ErrFundingUnavailable
	}
	return nil
}
