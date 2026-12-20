package service

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	dbent "github.com/Wei-Shaw/sub2api/ent"
	"github.com/Wei-Shaw/sub2api/ent/paymentorder"
	"github.com/Wei-Shaw/sub2api/internal/payment"
	infraerrors "github.com/Wei-Shaw/sub2api/internal/pkg/errors"
	"github.com/shopspring/decimal"
)

const (
	MomoHostingPendingActivation = "pending_activation"
	MomoHostingActive            = "active"
	MomoHostingExpired           = "expired"
	MomoHostingRevoked           = "revoked"
)

var (
	momoHostingPlanCode   = regexp.MustCompile(`^[a-z][a-z0-9-]{0,39}$`)
	errMomoHostingPlan    = infraerrors.NotFound("MOMO_HOSTING_PLAN_NOT_AVAILABLE", "MoMo hosting plan is no longer for sale")
	errMomoHostingPartial = infraerrors.BadRequest("MOMO_HOSTING_FULL_REFUND_REQUIRED", "MoMo hosting orders can only be refunded in full")
)

type MomoHostingPlanInput struct {
	Code       string `json:"code"`
	Name       string `json:"name"`
	Currency   string `json:"currency"`
	PriceMinor int64  `json:"price_minor"`
	TermDays   int    `json:"term_days"`
}

type MomoHostingPlan struct {
	MomoHostingPlanInput
	MomoHostingServiceTerms
	ID        int64      `json:"id"`
	Version   int        `json:"version"`
	CreatedAt time.Time  `json:"created_at"`
	RetiredAt *time.Time `json:"retired_at,omitempty"`
}

type MomoHostingServiceTerms struct {
	WorkspaceCount             int `json:"workspace_count"`
	CPUQuotaPercent            int `json:"cpu_quota_percent"`
	MemoryMiB                  int `json:"memory_mib"`
	DataMiB                    int `json:"data_mib"`
	ExportRequestDaysAfterStop int `json:"export_request_days_after_stop"`
}

type MomoHostingEntitlement struct {
	State       string     `json:"state"`
	StartsAt    *time.Time `json:"starts_at,omitempty"`
	ExpiresAt   *time.Time `json:"expires_at,omitempty"`
	PendingDays int        `json:"pending_days"`
}

type MomoHostingLedgerEntry struct {
	MomoHostingServiceTerms
	ID          int64     `json:"id"`
	OrderID     int64     `json:"order_id"`
	UserID      int64     `json:"user_id"`
	Kind        string    `json:"kind"`
	Currency    string    `json:"currency"`
	AmountMinor int64     `json:"amount_minor"`
	OccurredAt  time.Time `json:"occurred_at"`
	PlanCode    string    `json:"plan_code"`
	PlanVersion int       `json:"plan_version"`
	PlanName    string    `json:"plan_name"`
	TermDays    int       `json:"term_days"`
}

const momoHostingServiceTermsColumns = "workspace_count, cpu_quota_percent, memory_mib, data_mib, export_request_days_after_stop"
const momoHostingPlanColumns = "id, code, version, name, currency, price_minor, term_days, created_at, retired_at, " + momoHostingServiceTermsColumns

func scanMomoHostingPlan(rows *sql.Rows) (MomoHostingPlan, error) {
	var p MomoHostingPlan
	err := rows.Scan(&p.ID, &p.Code, &p.Version, &p.Name, &p.Currency, &p.PriceMinor, &p.TermDays, &p.CreatedAt, &p.RetiredAt,
		&p.WorkspaceCount, &p.CPUQuotaPercent, &p.MemoryMiB, &p.DataMiB, &p.ExportRequestDaysAfterStop)
	return p, err
}

func (s *PaymentService) PublishMomoHostingPlan(ctx context.Context, input MomoHostingPlanInput) (MomoHostingPlan, error) {
	input.Code = strings.TrimSpace(input.Code)
	input.Name = strings.TrimSpace(input.Name)
	input.Currency = strings.ToUpper(strings.TrimSpace(input.Currency))
	if !momoHostingPlanCode.MatchString(input.Code) || !utf8.ValidString(input.Name) || utf8.RuneCountInString(input.Name) > 100 || input.Name == "" || strings.ContainsRune(input.Name, 0) ||
		input.Currency != payment.DefaultPaymentCurrency || input.PriceMinor < 1 || input.PriceMinor > 100000000 || input.TermDays < 1 || input.TermDays > 366 {
		return MomoHostingPlan{}, infraerrors.BadRequest("INVALID_MOMO_HOSTING_PLAN", "invalid code, name, CNY price, or hosting term")
	}
	tx, err := s.entClient.Tx(ctx)
	if err != nil {
		return MomoHostingPlan{}, err
	}
	defer func() { _ = tx.Rollback() }()
	if _, err := tx.ExecContext(ctx, `SELECT pg_advisory_xact_lock(hashtextextended('momo_hosting_plan:' || $1, 0))`, input.Code); err != nil {
		return MomoHostingPlan{}, err
	}
	if _, err := tx.ExecContext(ctx, `UPDATE momo_hosting_plan_versions SET retired_at = NOW() WHERE code = $1 AND retired_at IS NULL`, input.Code); err != nil {
		return MomoHostingPlan{}, err
	}
	rows, err := tx.QueryContext(ctx, `INSERT INTO momo_hosting_plan_versions (code, version, name, currency, price_minor, term_days)
		VALUES ($1::varchar, (SELECT COALESCE(MAX(version), 0) + 1 FROM momo_hosting_plan_versions WHERE code = $1::varchar), $2, $3, $4, $5)
		RETURNING `+momoHostingPlanColumns, input.Code, input.Name, input.Currency, input.PriceMinor, input.TermDays)
	if err != nil {
		return MomoHostingPlan{}, err
	}
	if !rows.Next() {
		err := errors.Join(rows.Err(), rows.Close())
		if err != nil {
			return MomoHostingPlan{}, err
		}
		return MomoHostingPlan{}, errors.New("hosting plan publication returned no row")
	}
	plan, err := scanMomoHostingPlan(rows)
	if err := errors.Join(err, rows.Close()); err != nil {
		return MomoHostingPlan{}, err
	}
	return plan, tx.Commit()
}

func (s *PaymentService) RetireMomoHostingPlan(ctx context.Context, id int64) error {
	result, err := s.entClient.ExecContext(ctx, `UPDATE momo_hosting_plan_versions SET retired_at = COALESCE(retired_at, NOW()) WHERE id = $1`, id)
	if err != nil {
		return err
	}
	n, err := result.RowsAffected()
	if err == nil && n == 0 {
		return errMomoHostingPlan
	}
	return err
}

func (s *PaymentService) ListMomoHostingPlans(ctx context.Context, onlyForSale bool) ([]MomoHostingPlan, error) {
	rows, err := s.entClient.QueryContext(ctx, `SELECT `+momoHostingPlanColumns+` FROM momo_hosting_plan_versions
		WHERE (NOT $1 OR retired_at IS NULL) ORDER BY code, version DESC`, onlyForSale)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	plans := make([]MomoHostingPlan, 0)
	for rows.Next() {
		plan, err := scanMomoHostingPlan(rows)
		if err != nil {
			return nil, err
		}
		plans = append(plans, plan)
	}
	return plans, rows.Err()
}

func (s *PaymentService) loadMomoHostingPlan(ctx context.Context, id int64) (*MomoHostingPlan, error) {
	rows, err := s.entClient.QueryContext(ctx, `SELECT `+momoHostingPlanColumns+` FROM momo_hosting_plan_versions WHERE id = $1 AND retired_at IS NULL`, id)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	if !rows.Next() {
		if err := rows.Err(); err != nil {
			return nil, err
		}
		return nil, errMomoHostingPlan
	}
	p, err := scanMomoHostingPlan(rows)
	return &p, err
}

func (s *PaymentService) MomoHostingPurchasable(ctx context.Context, userID int64) (bool, error) {
	rows, err := s.entClient.QueryContext(ctx, `SELECT EXISTS (SELECT 1 FROM momo_workspaces
		WHERE user_id = $1 AND pilot_admitted AND NOT desired_suspended)`, userID)
	if err != nil {
		return false, err
	}
	defer rows.Close()
	if !rows.Next() {
		if err := rows.Err(); err != nil {
			return false, err
		}
		return false, errors.New("workspace admission lookup returned no row")
	}
	var purchasable bool
	err = rows.Scan(&purchasable)
	return purchasable, err
}

func (s *PaymentService) validateMomoHostingOrder(ctx context.Context, req CreateOrderRequest) (*MomoHostingPlan, error) {
	purchasable, err := s.MomoHostingPurchasable(ctx, req.UserID)
	if err != nil {
		return nil, err
	}
	if !purchasable {
		return nil, ErrMomoWorkspaceDenied
	}
	return s.loadMomoHostingPlan(ctx, req.PlanID)
}

func momoHostingOrderAmounts(plan *MomoHostingPlan, currency string) (*paymentOrderAmounts, error) {
	if currency != plan.Currency {
		return nil, infraerrors.BadRequest("MOMO_HOSTING_CURRENCY_MISMATCH", "choose a payment method in the plan's currency")
	}
	price := decimal.New(plan.PriceMinor, -2)
	amount := price.InexactFloat64()
	return &paymentOrderAmounts{credit: amount, limit: amount, pay: amount, payText: price.StringFixed(2), currency: currency}, nil
}

func insertMomoHostingOrderSnapshot(ctx context.Context, tx *dbent.Tx, userID, orderID int64, plan *MomoHostingPlan) error {
	rows, err := tx.QueryContext(ctx, `SELECT user_id FROM momo_workspaces WHERE user_id = $1 AND pilot_admitted
		AND NOT desired_suspended FOR SHARE`, userID)
	if err != nil {
		return err
	}
	admitted := rows.Next()
	if err := errors.Join(rows.Err(), rows.Close()); err != nil {
		return err
	}
	if !admitted {
		return ErrMomoWorkspaceDenied
	}
	result, err := tx.ExecContext(ctx, `INSERT INTO momo_hosting_order_snapshots (payment_order_id, user_id, plan_version_id, plan_code, plan_version, plan_name, currency, price_minor, term_days, `+momoHostingServiceTermsColumns+`)
		SELECT $1, $2, id, code, version, name, currency, price_minor, term_days, `+momoHostingServiceTermsColumns+` FROM momo_hosting_plan_versions
		WHERE id = $3 AND retired_at IS NULL FOR SHARE`, orderID, userID, plan.ID)
	if err != nil {
		return err
	}
	n, err := result.RowsAffected()
	if err == nil && n != 1 {
		return errMomoHostingPlan
	}
	return err
}

func momoHostingOrderName(ctx context.Context, client *dbent.Client, orderID int64) (string, error) {
	rows, err := client.QueryContext(ctx, `SELECT plan_name FROM momo_hosting_order_snapshots WHERE payment_order_id = $1`, orderID)
	if err != nil {
		return "", err
	}
	defer rows.Close()
	if !rows.Next() {
		if err := rows.Err(); err != nil {
			return "", err
		}
		return "", errors.New("hosting checkout has no order snapshot")
	}
	var name string
	err = rows.Scan(&name)
	return name, err
}

func lockMomoHostingAccount(ctx context.Context, tx *dbent.Tx, userID int64) error {
	if _, err := tx.ExecContext(ctx, `INSERT INTO momo_hosting_accounts (user_id) VALUES ($1) ON CONFLICT DO NOTHING`, userID); err != nil {
		return err
	}
	_, err := tx.ExecContext(ctx, `SELECT user_id FROM momo_hosting_accounts WHERE user_id = $1 FOR UPDATE`, userID)
	return err
}

type momoHostingTerm struct {
	days        int
	activatedAt *time.Time
	refunded    bool
}

func momoHostingEntitlementAt(terms []momoHostingTerm, now time.Time) *MomoHostingEntitlement {
	if len(terms) == 0 {
		return nil
	}
	out := &MomoHostingEntitlement{State: MomoHostingRevoked}
	var starts, expires time.Time
	for _, term := range terms {
		if term.refunded {
			continue
		}
		if term.activatedAt == nil {
			out.PendingDays += term.days
			continue
		}
		start := *term.activatedAt
		if expires.Before(start) {
			starts = start
		} else {
			start = expires
		}
		expires = start.Add(time.Duration(term.days) * 24 * time.Hour)
	}
	switch {
	case !expires.IsZero() && now.Before(expires):
		out.State = MomoHostingActive
	case out.PendingDays > 0:
		out.State = MomoHostingPendingActivation
	case !expires.IsZero():
		out.State = MomoHostingExpired
	}
	if !expires.IsZero() {
		out.StartsAt, out.ExpiresAt = &starts, &expires
	}
	return out
}

func readMomoHostingEntitlement(ctx context.Context, client *dbent.Client, userID int64, now time.Time) (*MomoHostingEntitlement, error) {
	rows, err := client.QueryContext(ctx, `SELECT o.term_days, o.activated_at, (refund.id IS NOT NULL)
		FROM momo_hosting_order_snapshots o
		JOIN momo_hosting_ledger purchase ON purchase.payment_order_id = o.payment_order_id AND purchase.kind = 'purchase'
		LEFT JOIN momo_hosting_ledger refund ON refund.payment_order_id = o.payment_order_id AND refund.kind = 'refund'
		WHERE o.user_id = $1 ORDER BY o.activated_at NULLS LAST, o.payment_order_id`, userID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var terms []momoHostingTerm
	for rows.Next() {
		var term momoHostingTerm
		if err := rows.Scan(&term.days, &term.activatedAt, &term.refunded); err != nil {
			return nil, err
		}
		terms = append(terms, term)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return momoHostingEntitlementAt(terms, now), nil
}

func readMomoOrganizationEntitlement(ctx context.Context, client *dbent.Client, userID int64, now time.Time) (*MomoHostingEntitlement, error) {
	rows, err := client.QueryContext(ctx, `SELECT created_at,expires_at FROM momo_organizations WHERE workspace_user_id=$1`, userID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	if !rows.Next() {
		return nil, rows.Err()
	}
	var start, end time.Time
	if err := rows.Scan(&start, &end); err != nil {
		return nil, err
	}
	state := MomoHostingActive
	if !end.After(now) {
		state = MomoHostingExpired
	}
	return &MomoHostingEntitlement{State: state, StartsAt: &start, ExpiresAt: &end}, nil
}

func (s *PaymentService) GetMomoHostingEntitlement(ctx context.Context, userID int64) (*MomoHostingEntitlement, error) {
	now := time.Now().UTC()
	if organization, err := readMomoOrganizationEntitlement(ctx, s.entClient, userID, now); organization != nil || err != nil {
		return organization, err
	}
	return readMomoHostingEntitlement(ctx, s.entClient, userID, now)
}

func (s *PaymentService) MarkMomoHostingReady(ctx context.Context, userID int64, expectedControlVersion ...int64) (*MomoHostingEntitlement, error) {
	tx, err := s.entClient.Tx(ctx)
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback() }()
	if err := lockMomoHostingAccount(ctx, tx, userID); err != nil {
		return nil, err
	}
	if len(expectedControlVersion) > 0 {
		rows, err := tx.QueryContext(ctx, `SELECT user_id FROM momo_workspaces
			WHERE user_id=$1 AND pilot_admitted AND control_version=$2 FOR UPDATE`, userID, expectedControlVersion[0])
		if err != nil {
			return nil, err
		}
		matched := rows.Next()
		if err := errors.Join(rows.Err(), rows.Close()); err != nil {
			return nil, err
		}
		if !matched {
			return nil, ErrMomoWorkspaceState
		}
	}
	now := time.Now().UTC()
	if organization, err := readMomoOrganizationEntitlement(ctx, tx.Client(), userID, now); organization != nil || err != nil {
		if err != nil {
			return nil, err
		}
		return organization, tx.Commit()
	}
	_, err = tx.ExecContext(ctx, `UPDATE momo_hosting_order_snapshots o SET activated_at = $2
		WHERE o.user_id = $1 AND o.activated_at IS NULL
		AND EXISTS (SELECT 1 FROM momo_hosting_ledger WHERE payment_order_id = o.payment_order_id AND kind = 'purchase')
		AND NOT EXISTS (SELECT 1 FROM momo_hosting_ledger WHERE payment_order_id = o.payment_order_id AND kind = 'refund')`, userID, now)
	if err != nil {
		return nil, err
	}
	entitlement, err := readMomoHostingEntitlement(ctx, tx.Client(), userID, now)
	if err != nil {
		return nil, err
	}
	return entitlement, tx.Commit()
}

func (s *PaymentService) fulfillMomoHostingOrder(ctx context.Context, order *dbent.PaymentOrder) error {
	tx, err := s.entClient.Tx(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	if err := lockMomoHostingAccount(ctx, tx, order.UserID); err != nil {
		return err
	}
	now := time.Now().UTC()
	updated, err := tx.PaymentOrder.Update().Where(paymentorder.IDEQ(order.ID), paymentorder.OrderTypeEQ(payment.OrderTypeMomoHosting),
		paymentorder.PaidAtNotNil(), paymentorder.StatusIn(OrderStatusPaid, OrderStatusFailed)).SetStatus(OrderStatusCompleted).
		SetCompletedAt(now).ClearFailedAt().ClearFailedReason().Save(ctx)
	if err != nil || updated == 0 {
		return err
	}
	entitlement, err := readMomoHostingEntitlement(ctx, tx.Client(), order.UserID, now)
	if err != nil {
		return err
	}
	if entitlement != nil && entitlement.State == MomoHostingActive {
		if _, err := tx.ExecContext(ctx, `UPDATE momo_hosting_order_snapshots SET activated_at = $2 WHERE payment_order_id = $1 AND activated_at IS NULL`, order.ID, now); err != nil {
			return err
		}
	}
	n, err := insertMomoHostingLedgerEvent(ctx, tx.Client(), order.ID, "purchase")
	if err != nil {
		return err
	}
	if n != 1 {
		return errors.New("paid hosting order has no matching snapshot")
	}
	if _, err := tx.PaymentAuditLog.Create().SetOrderID(strconv.FormatInt(order.ID, 10)).SetAction("MOMO_HOSTING_PURCHASE").SetDetail("{}").SetOperator("system").Save(ctx); err != nil {
		return err
	}
	return tx.Commit()
}

func insertMomoHostingLedgerEvent(ctx context.Context, client *dbent.Client, orderID int64, kind string) (int64, error) {
	result, err := client.ExecContext(ctx, `INSERT INTO momo_hosting_ledger (payment_order_id, user_id, kind, currency, amount_minor)
		SELECT o.payment_order_id, o.user_id, $2::varchar, o.currency, CASE WHEN $2::varchar = 'refund' THEN -o.price_minor ELSE o.price_minor END
		FROM momo_hosting_order_snapshots o JOIN payment_orders p ON p.id = o.payment_order_id
		WHERE o.payment_order_id = $1 AND p.user_id = o.user_id AND p.order_type = 'momo_hosting' AND p.pay_amount * 100 = o.price_minor
		AND ($2::varchar = 'purchase' OR EXISTS (SELECT 1 FROM momo_hosting_ledger WHERE payment_order_id = $1 AND kind = 'purchase'))
		ON CONFLICT (payment_order_id, kind) DO NOTHING`, orderID, kind)
	if err != nil {
		return 0, err
	}
	return result.RowsAffected()
}

func (s *PaymentService) ListMomoHostingLedger(ctx context.Context, userID, beforeID int64, limit int) ([]MomoHostingLedgerEntry, error) {
	if userID < 0 || beforeID < 0 || limit < 1 || limit > 100 {
		return nil, infraerrors.BadRequest("INVALID_MOMO_HOSTING_LEDGER_QUERY", "invalid user, cursor or ledger page size")
	}
	rows, err := s.entClient.QueryContext(ctx, `SELECT l.id, l.payment_order_id, l.user_id, l.kind, l.currency, l.amount_minor, l.occurred_at,
		o.plan_code, o.plan_version, o.plan_name, o.term_days, `+momoHostingServiceTermsColumns+` FROM momo_hosting_ledger l
		JOIN momo_hosting_order_snapshots o ON o.payment_order_id = l.payment_order_id
		WHERE ($1 = 0 OR l.user_id = $1) AND ($2 = 0 OR l.id < $2) ORDER BY l.id DESC LIMIT $3`, userID, beforeID, limit)
	if err != nil {
		return nil, fmt.Errorf("list MoMo hosting ledger: %w", err)
	}
	defer rows.Close()
	entries := make([]MomoHostingLedgerEntry, 0)
	for rows.Next() {
		var entry MomoHostingLedgerEntry
		if err := rows.Scan(&entry.ID, &entry.OrderID, &entry.UserID, &entry.Kind, &entry.Currency, &entry.AmountMinor, &entry.OccurredAt,
			&entry.PlanCode, &entry.PlanVersion, &entry.PlanName, &entry.TermDays,
			&entry.WorkspaceCount, &entry.CPUQuotaPercent, &entry.MemoryMiB, &entry.DataMiB, &entry.ExportRequestDaysAfterStop); err != nil {
			return nil, err
		}
		entries = append(entries, entry)
	}
	return entries, rows.Err()
}

func momoHostingRefundRequestID(order *dbent.PaymentOrder) string {
	return order.OutTradeNo + "-refund-momo"
}

func (s *PaymentService) executeMomoHostingRefund(ctx context.Context, plan *RefundPlan) (*RefundResult, error) {
	if plan.RefundAmount != plan.Order.Amount || plan.GatewayAmount != plan.Order.PayAmount || strings.TrimSpace(plan.Order.PaymentTradeNo) == "" {
		return nil, errMomoHostingPartial
	}
	plan.DeductionType = payment.DeductionTypeNone
	plan.BalanceToDeduct, plan.SubDaysToDeduct = 0, 0
	if err := s.claimMomoHostingRefund(ctx, plan); err != nil {
		return nil, err
	}
	response, err := s.gwRefund(ctx, plan)
	if err != nil {
		return &RefundResult{Pending: true, Warning: "refund delivery is unknown; check the original request before taking further action"}, nil
	}
	switch response.Status {
	case payment.ProviderStatusSuccess, payment.ProviderStatusRefunded:
		return s.finalizePendingRefundSuccess(ctx, plan)
	default:
		return &RefundResult{Pending: true, Warning: "gateway refund is still pending confirmation"}, nil
	}
}

func (s *PaymentService) claimMomoHostingRefund(ctx context.Context, plan *RefundPlan) error {
	tx, err := s.entClient.Tx(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	claimed, err := tx.PaymentOrder.Update().Where(paymentorder.IDEQ(plan.OrderID),
		paymentorder.OrderTypeEQ(payment.OrderTypeMomoHosting), paymentorder.StatusEQ(OrderStatusCompleted)).
		SetStatus(OrderStatusRefundPending).SetRefundAmount(plan.RefundAmount).SetRefundReason(plan.Reason).
		SetForceRefund(plan.Force).ClearRefundAt().ClearFailedAt().ClearFailedReason().Save(ctx)
	if err != nil {
		return err
	}
	if claimed != 1 {
		return infraerrors.Conflict("CONFLICT", "original refund is already pending or complete")
	}
	if err := createPaymentAuditLogTx(ctx, tx.Client(), plan.OrderID, "REFUND_PENDING", map[string]any{
		"refundID": momoHostingRefundRequestID(plan.Order), "refundAmount": plan.RefundAmount, "reason": plan.Reason,
		"force": plan.Force, "deductionHeld": true, "deductionType": payment.DeductionTypeNone,
	}); err != nil {
		return err
	}
	return tx.Commit()
}
