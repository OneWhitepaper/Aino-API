package service

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"time"
)

type MomoAdminContract struct {
	MomoOrganizationContract
	ID          int64 `json:"id"`
	PayerUserID int64 `json:"payer_user_id"`
}

type MomoModelCharge struct {
	ID        int64     `json:"id"`
	Operation string    `json:"operation"`
	Status    string    `json:"status"`
	Amount    string    `json:"charged_usd"`
	At        time.Time `json:"created_at"`
}

func momoContractDigest(spec MomoOrganizationContract) string {
	spec.ExpiresAt = spec.ExpiresAt.UTC()
	body, _ := json.Marshal(spec)
	sum := sha256.Sum256(body)
	return hex.EncodeToString(sum[:])
}

func (s *MomoOrganizationService) AdminContracts(ctx context.Context, account int64) ([]MomoAdminContract, error) {
	out := []MomoAdminContract{}
	if !s.Available() {
		return out, nil
	}
	rows, err := s.db.QueryContext(ctx, `SELECT o.id, o.workspace_user_id, m.user_id, o.name, o.seats, o.monthly_budget_usd::text, o.expires_at
		FROM momo_organizations o JOIN momo_organization_members m ON m.organization_id=o.id AND m.role='owner' AND m.removed_at IS NULL
		WHERE o.workspace_user_id=$1 OR m.user_id=$1 ORDER BY o.id DESC`, account)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var item MomoAdminContract
		if err := rows.Scan(&item.ID, &item.PayerUserID, &item.OwnerID, &item.Name, &item.Seats, &item.Budget, &item.ExpiresAt); err != nil {
			return nil, err
		}
		out = append(out, item)
	}
	return out, rows.Err()
}

const momoFundingRows = ` FROM momo_workspaces w JOIN api_keys k ON k.user_id=w.user_id
	AND k.desktop_credential_type='device' AND k.desktop_device_id=w.slug
	JOIN personal_funding_reservations r ON r.api_key_id=k.id AND r.member_user_id=w.user_id AND r.source='personal_balance' `

func (s *MomoOrganizationService) RecentModelCharges(ctx context.Context, account int64, before int64) ([]MomoModelCharge, error) {
	if !s.Available() {
		return nil, ErrMomoWorkspaceDisabled
	}
	rows, err := s.db.QueryContext(ctx, `SELECT r.id,r.request_id,r.status,r.settled_amount::text,r.created_at`+momoFundingRows+`
		WHERE w.user_id=$1 AND ($2::bigint=0 OR r.id<$2) ORDER BY r.id DESC LIMIT 25`, account, before)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []MomoModelCharge{}
	for rows.Next() {
		var item MomoModelCharge
		if err := rows.Scan(&item.ID, &item.Operation, &item.Status, &item.Amount, &item.At); err != nil {
			return nil, err
		}
		out = append(out, item)
	}
	return out, rows.Err()
}
