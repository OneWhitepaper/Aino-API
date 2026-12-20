package service

import (
	"context"
	"database/sql"
	"encoding/csv"
	"encoding/json"
	"errors"
	"io"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	infraerrors "github.com/Wei-Shaw/sub2api/internal/pkg/errors"
	"github.com/google/uuid"
)

var (
	ErrMomoOrganizationDenied = infraerrors.Forbidden("MOMO_ORGANIZATION_DENIED", "This organization action is not allowed for this account.")
	ErrMomoOrganizationInput  = infraerrors.BadRequest("INVALID_MOMO_ORGANIZATION", "The organization name, seats, budget, account or expiry is invalid.")
	ErrMomoOrganizationSeats  = infraerrors.Conflict("MOMO_ORGANIZATION_SEATS", "There are no seats available in this organization.")
	ErrMomoInviteInvalid      = infraerrors.NotFound("MOMO_INVITATION_INVALID", "The invitation is unavailable or expired.")
)

// The dashboard uses the same UTC month and live reservation states as admission.
// Held amounts are not charges; an uncertain provider result still consumes budget.
type MomoBudgetOverview struct {
	Month   string `json:"month"`
	Limit   string `json:"limit_usd"`
	Settled string `json:"settled_usd"`
	Held    string `json:"held_usd"`
	Status  string `json:"status"`
}

type MomoOrganization struct {
	Budget             *MomoBudgetOverview `json:"current_budget,omitempty"`
	WaitingForCapacity bool                `json:"waiting_for_capacity,omitempty"`
	ID                 int64               `json:"id"`
	Name               string              `json:"name"`
	Role               string              `json:"role,omitempty"`
	Seats              int                 `json:"seats"`
	WorkspaceSlug      string              `json:"workspace_slug,omitempty"`
	WorkspaceURL       string              `json:"workspace_url,omitempty"`
	WorkspaceState     string              `json:"workspace_status,omitempty"`
	ExpiresAt          time.Time           `json:"expires_at"`
}

type MomoOrganizationContract struct {
	OwnerID   int64     `json:"owner_id"`
	Name      string    `json:"name"`
	Seats     int       `json:"seats"`
	Budget    string    `json:"monthly_budget_usd"`
	ExpiresAt time.Time `json:"expires_at"`
}

type MomoOrganizationMember struct {
	UserID int64  `json:"user_id"`
	Name   string `json:"name"`
	Role   string `json:"role"`
}

type MomoOrganizationInvite struct {
	ID             int64     `json:"id"`
	OrganizationID int64     `json:"organization_id"`
	Organization   string    `json:"organization"`
	Role           string    `json:"role"`
	ExpiresAt      time.Time `json:"expires_at"`
}

type MomoOrganizationService struct {
	db         *sql.DB
	workspaces *MomoWorkspaceService
}

func NewMomoOrganizationService(db *sql.DB, workspaces *MomoWorkspaceService) *MomoOrganizationService {
	return &MomoOrganizationService{db: db, workspaces: workspaces}
}

func (s *MomoOrganizationService) Available() bool {
	return s != nil && s.db != nil && s.workspaces.available()
}

func (s *MomoOrganizationService) Create(ctx context.Context, operation string, spec MomoOrganizationContract) (*MomoOrganization, int64, error) {
	if !s.Available() {
		return nil, 0, ErrMomoWorkspaceDisabled
	}
	spec.Name = strings.TrimSpace(spec.Name)
	budget, err := ParseTeamFundingAmount(spec.Budget)
	if err != nil || spec.OwnerID <= 0 || !utf8.ValidString(spec.Name) || len(spec.Name) == 0 || utf8.RuneCountInString(spec.Name) > 100 ||
		spec.Seats < 1 || spec.Seats > 500 || !spec.ExpiresAt.After(time.Now()) || spec.ExpiresAt.After(time.Now().AddDate(5, 0, 0)) {
		return nil, 0, ErrMomoOrganizationInput
	}
	parsed, err := uuid.Parse(operation)
	if err != nil || parsed.Version() != 4 || parsed.String() != operation {
		return nil, 0, ErrMomoOrganizationInput
	}
	spec.Budget = budget.StringFixed(8)
	digest := momoContractDigest(spec)
	random, err := randomHexString(12)
	if err != nil {
		return nil, 0, ErrServiceUnavailable
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, 0, err
	}
	defer func() { _ = tx.Rollback() }()
	if _, err := tx.ExecContext(ctx, `SELECT pg_advisory_xact_lock(hashtextextended('momo-contract:' || $1::text,0))`, operation); err != nil {
		return nil, 0, err
	}
	var existing MomoOrganization
	var priorPayer int64
	var priorDigest string
	err = tx.QueryRowContext(ctx, `SELECT o.id,o.workspace_user_id,o.name,o.seats,o.expires_at,w.slug,w.status,o.creation_digest
		FROM momo_organizations o JOIN momo_workspaces w ON w.user_id=o.workspace_user_id WHERE o.creation_key=$1`, operation).
		Scan(&existing.ID, &priorPayer, &existing.Name, &existing.Seats, &existing.ExpiresAt, &existing.WorkspaceSlug, &existing.WorkspaceState, &priorDigest)
	if err == nil {
		if digest != priorDigest {
			return nil, 0, ErrMomoOrganizationInput
		}
		return &existing, priorPayer, nil
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return nil, 0, err
	}
	var owner int64
	if err := tx.QueryRowContext(ctx, `SELECT id FROM users WHERE id=$1 AND status='active' AND deleted_at IS NULL AND role<>$2`, spec.OwnerID, RoleMomoWorkspacePayer).Scan(&owner); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, 0, ErrMomoOrganizationInput
		}
		return nil, 0, err
	}
	var payer int64
	if err := tx.QueryRowContext(ctx, `INSERT INTO users(email,password_hash,role,status,username,balance_notify_enabled)
		VALUES ($1,'!',$2,'active',$3,FALSE) RETURNING id`, "momo-"+random+momoWorkspacePayerEmailDomain, RoleMomoWorkspacePayer, "MoMo · "+boundedMomoName(spec.Name)).Scan(&payer); err != nil {
		return nil, 0, err
	}
	result := &MomoOrganization{Name: spec.Name, Seats: spec.Seats, ExpiresAt: spec.ExpiresAt, WorkspaceSlug: "m-" + random, WorkspaceState: MomoWorkspaceUnopened}
	if _, err := tx.ExecContext(ctx, `INSERT INTO momo_workspaces(user_id,slug,pilot_admitted,reconcile_at) VALUES ($1,$2,TRUE,NOW())`, payer, result.WorkspaceSlug); err != nil {
		return nil, 0, err
	}
	if err := tx.QueryRowContext(ctx, `INSERT INTO momo_organizations(workspace_user_id,name,seats,monthly_budget_usd,expires_at,creation_key,creation_digest)
		VALUES ($1,$2,$3,$4,$5,$6,$7) RETURNING id`, payer, spec.Name, spec.Seats, spec.Budget, spec.ExpiresAt, operation, digest).Scan(&result.ID); err != nil {
		return nil, 0, err
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO momo_organization_members(organization_id,user_id,role) VALUES ($1,$2,'owner')`, result.ID, owner); err != nil {
		return nil, 0, err
	}
	if err := tx.Commit(); err != nil {
		return nil, 0, err
	}
	return result, payer, nil
}

func (s *MomoOrganizationService) UpdateContract(ctx context.Context, org int64, spec MomoOrganizationContract) error {
	spec.Name = strings.TrimSpace(spec.Name)
	budget, err := ParseTeamFundingAmount(spec.Budget)
	if err != nil || !utf8.ValidString(spec.Name) || len(spec.Name) == 0 || utf8.RuneCountInString(spec.Name) > 100 ||
		spec.Seats < 1 || spec.Seats > 500 || !spec.ExpiresAt.After(time.Now()) || spec.ExpiresAt.After(time.Now().AddDate(5, 0, 0)) {
		return ErrMomoOrganizationInput
	}
	return s.edit(ctx, org, func(tx *sql.Tx, _ int, end time.Time) error {
		var count int
		if err := tx.QueryRowContext(ctx, `SELECT count(*) FROM momo_organization_members WHERE organization_id=$1 AND removed_at IS NULL`, org).Scan(&count); err != nil {
			return err
		}
		if count > spec.Seats {
			return ErrMomoOrganizationSeats
		}
		if _, err := tx.ExecContext(ctx, `UPDATE momo_organizations SET name=$2,seats=$3,monthly_budget_usd=$4,expires_at=$5 WHERE id=$1`, org, spec.Name, spec.Seats, budget.StringFixed(8), spec.ExpiresAt); err != nil {
			return err
		}
		_, err := tx.ExecContext(ctx, `UPDATE momo_workspaces w SET reconcile_at=NOW(),reconcile_version=reconcile_version+1,
			access_version=access_version+CASE WHEN $2::timestamptz<=NOW() THEN 1 ELSE 0 END
			FROM momo_organizations o WHERE o.id=$1 AND w.user_id=o.workspace_user_id`, org, end)
		return err
	})
}

func boundedMomoName(name string) string {
	letters := []rune(name)
	if len(letters) > 90 {
		return string(letters[:90])
	}
	return name
}

func (s *MomoOrganizationService) List(ctx context.Context, userID int64) ([]MomoOrganization, error) {
	out := []MomoOrganization{}
	if !s.Available() {
		return out, nil
	}
	now := time.Now().UTC()
	month := time.Date(now.Year(), now.Month(), 1, 0, 0, 0, 0, time.UTC)
	rows, err := s.db.QueryContext(ctx, `SELECT o.id,o.name,m.role,o.seats,w.slug,w.status,o.expires_at,
 w.fleet_host_id,w.fleet_workspace_domain,w.pilot_admitted AND NOT w.desired_suspended AND NOT w.billing_suspended,
 w.fleet_failure='capacity' AND w.pilot_admitted AND NOT w.desired_suspended AND o.expires_at>NOW(),
 CASE WHEN m.role IN ('owner','finance') THEN (
    SELECT json_build_object('month',$4::text,'limit_usd',o.monthly_budget_usd::text,'settled_usd',s.settled::text,'held_usd',s.held::text,
      'status',CASE WHEN s.settled+s.held >= o.monthly_budget_usd THEN 'exhausted'
                    WHEN s.settled+s.held >= o.monthly_budget_usd*0.8 THEN 'warning' ELSE 'normal' END)
    FROM (SELECT COALESCE(sum(r.settled_amount) FILTER (WHERE r.status='settled'),0)::numeric(20,8) AS settled,
      COALESCE(sum(r.amount) FILTER (WHERE r.status IN ('reserved','queued','dispatched')),0)::numeric(20,8) AS held
      FROM personal_funding_reservations r WHERE r.member_user_id=o.workspace_user_id AND r.created_at >= $2 AND r.created_at < $3) s
 ) END
 FROM momo_organization_members m JOIN momo_organizations o ON o.id=m.organization_id
 JOIN momo_workspaces w ON w.user_id=o.workspace_user_id
 WHERE m.user_id=$1 AND m.removed_at IS NULL ORDER BY o.id`, userID, month, month.AddDate(0, 1, 0), month.Format("2006-01"))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var item MomoOrganization
		var hostID, workspaceDomain string
		var available bool
		var overview []byte
		if err := rows.Scan(&item.ID, &item.Name, &item.Role, &item.Seats, &item.WorkspaceSlug, &item.WorkspaceState, &item.ExpiresAt,
			&hostID, &workspaceDomain, &available, &item.WaitingForCapacity, &overview); err != nil {
			return nil, err
		}
		if len(overview) > 0 {
			if err := json.Unmarshal(overview, &item.Budget); err != nil {
				return nil, err
			}
		}
		if available && item.Role != "finance" && item.WorkspaceState == MomoWorkspaceRunning && item.ExpiresAt.After(time.Now()) {
			item.WorkspaceURL = s.workspaces.workspaceURLFor(item.WorkspaceSlug, hostID, workspaceDomain)
		}
		out = append(out, item)
	}
	return out, rows.Err()
}

func (s *MomoOrganizationService) memberRole(ctx context.Context, db interface {
	QueryRowContext(context.Context, string, ...any) *sql.Row
}, org, user int64) (string, error) {
	if !s.Available() {
		return "", ErrMomoWorkspaceDisabled
	}
	var role string
	err := db.QueryRowContext(ctx, `SELECT m.role FROM momo_organization_members m JOIN users u ON u.id=m.user_id
		WHERE m.organization_id=$1 AND m.user_id=$2 AND m.removed_at IS NULL AND u.status='active' AND u.deleted_at IS NULL`, org, user).Scan(&role)
	if errors.Is(err, sql.ErrNoRows) {
		return "", ErrMomoOrganizationDenied
	}
	return role, err
}

func (s *MomoOrganizationService) Open(ctx context.Context, org, actor int64) (*MomoWorkspaceView, error) {
	if !s.Available() {
		return nil, ErrMomoWorkspaceDisabled
	}
	var payer int64
	if err := s.db.QueryRowContext(ctx, `SELECT o.workspace_user_id FROM momo_organizations o
		JOIN momo_organization_members m ON m.organization_id=o.id JOIN users u ON u.id=m.user_id
		WHERE o.id=$1 AND o.expires_at>NOW() AND m.user_id=$2 AND m.removed_at IS NULL AND m.role IN ('owner','admin')
		AND u.status='active' AND u.deleted_at IS NULL`, org, actor).Scan(&payer); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, ErrMomoOrganizationDenied
		}
		return nil, err
	}
	return s.workspaces.MakeReady(ctx, payer)
}

func (s *MomoOrganizationService) Members(ctx context.Context, org, actor int64) ([]MomoOrganizationMember, error) {
	role, err := s.memberRole(ctx, s.db, org, actor)
	if err != nil {
		return nil, err
	}
	if role != "owner" && role != "admin" {
		return nil, ErrMomoOrganizationDenied
	}
	rows, err := s.db.QueryContext(ctx, `SELECT m.user_id,coalesce(nullif(u.username,''),u.email),m.role FROM momo_organization_members m
		JOIN users u ON u.id=m.user_id WHERE m.organization_id=$1 AND m.removed_at IS NULL ORDER BY m.user_id`, org)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	members := []MomoOrganizationMember{}
	for rows.Next() {
		var member MomoOrganizationMember
		if err := rows.Scan(&member.UserID, &member.Name, &member.Role); err != nil {
			return nil, err
		}
		members = append(members, member)
	}
	return members, rows.Err()
}

func (s *MomoOrganizationService) edit(ctx context.Context, org int64, apply func(*sql.Tx, int, time.Time) error) error {
	if !s.Available() {
		return ErrMomoWorkspaceDisabled
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	var seats int
	var end time.Time
	if err := tx.QueryRowContext(ctx, `SELECT seats,expires_at FROM momo_organizations WHERE id=$1 FOR UPDATE`, org).Scan(&seats, &end); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return ErrMomoOrganizationDenied
		}
		return err
	}
	if err := apply(tx, seats, end); err != nil {
		return err
	}
	return tx.Commit()
}

func (s *MomoOrganizationService) Invite(ctx context.Context, org, actor, user int64, role string) error {
	if user <= 0 || actor == user || (role != "member" && role != "finance" && role != "admin") {
		return ErrMomoOrganizationInput
	}
	return s.edit(ctx, org, func(tx *sql.Tx, _ int, end time.Time) error {
		by, err := s.memberRole(ctx, tx, org, actor)
		if err != nil {
			return err
		}
		if by != "owner" && (by != "admin" || role != "member") || !end.After(time.Now()) {
			return ErrMomoOrganizationDenied
		}
		var exists bool
		if err := tx.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM users u WHERE u.id=$2 AND u.status='active' AND u.deleted_at IS NULL
			AND NOT EXISTS (SELECT 1 FROM momo_organization_members m WHERE m.organization_id=$1 AND m.user_id=u.id AND m.removed_at IS NULL)
			AND NOT EXISTS (SELECT 1 FROM momo_organizations o WHERE o.workspace_user_id=u.id))`, org, user).Scan(&exists); err != nil {
			return err
		}
		if !exists {
			return ErrMomoOrganizationInput
		}
		if _, err := tx.ExecContext(ctx, `UPDATE momo_organization_invites SET revoked_at=NOW() WHERE organization_id=$1 AND user_id=$2 AND accepted_at IS NULL AND revoked_at IS NULL`, org, user); err != nil {
			return err
		}
		_, err = tx.ExecContext(ctx, `INSERT INTO momo_organization_invites(organization_id,user_id,role,invited_by,expires_at) VALUES ($1,$2,$3,$4,$5)`, org, user, role, actor, earlierMomoTime(end, time.Now().Add(7*24*time.Hour)))
		return err
	})
}

func earlierMomoTime(a, b time.Time) time.Time {
	if a.Before(b) {
		return a
	}
	return b
}

func (s *MomoOrganizationService) Invites(ctx context.Context, actor int64) ([]MomoOrganizationInvite, error) {
	out := []MomoOrganizationInvite{}
	if !s.Available() {
		return out, nil
	}
	rows, err := s.db.QueryContext(ctx, `SELECT i.id,o.id,o.name,i.role,i.expires_at FROM momo_organization_invites i JOIN momo_organizations o ON o.id=i.organization_id
		WHERE i.user_id=$1 AND i.accepted_at IS NULL AND i.revoked_at IS NULL AND i.expires_at>NOW() AND o.expires_at>NOW() ORDER BY i.id`, actor)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var item MomoOrganizationInvite
		if err := rows.Scan(&item.ID, &item.OrganizationID, &item.Organization, &item.Role, &item.ExpiresAt); err != nil {
			return nil, err
		}
		out = append(out, item)
	}
	return out, rows.Err()
}

func (s *MomoOrganizationService) Accept(ctx context.Context, org, invite, actor int64) error {
	return s.edit(ctx, org, func(tx *sql.Tx, seats int, end time.Time) error {
		if !end.After(time.Now()) {
			return ErrMomoInviteInvalid
		}
		var role string
		if err := tx.QueryRowContext(ctx, `SELECT role FROM momo_organization_invites WHERE id=$1 AND organization_id=$2 AND user_id=$3
			AND accepted_at IS NULL AND revoked_at IS NULL AND expires_at>NOW()`, invite, org, actor).Scan(&role); err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				return ErrMomoInviteInvalid
			}
			return err
		}
		var count int
		if err := tx.QueryRowContext(ctx, `SELECT count(*) FROM momo_organization_members WHERE organization_id=$1 AND removed_at IS NULL`, org).Scan(&count); err != nil {
			return err
		}
		if count >= seats {
			return ErrMomoOrganizationSeats
		}
		result, err := tx.ExecContext(ctx, `INSERT INTO momo_organization_members(organization_id,user_id,role)
			SELECT $1,id,$3 FROM users WHERE id=$2 AND status='active' AND deleted_at IS NULL
			ON CONFLICT (organization_id,user_id) DO UPDATE SET role=EXCLUDED.role,removed_at=NULL,access_version=momo_organization_members.access_version+1
			WHERE momo_organization_members.removed_at IS NOT NULL`, org, actor, role)
		if err != nil {
			return err
		}
		if n, _ := result.RowsAffected(); n != 1 {
			return ErrMomoInviteInvalid
		}
		_, err = tx.ExecContext(ctx, `UPDATE momo_organization_invites SET accepted_at=NOW() WHERE id=$1`, invite)
		return err
	})
}

func (s *MomoOrganizationService) Remove(ctx context.Context, org, actor, user int64) error {
	return s.edit(ctx, org, func(tx *sql.Tx, _ int, _ time.Time) error {
		role, err := s.memberRole(ctx, tx, org, actor)
		if err != nil {
			return err
		}
		if role != "owner" && role != "admin" {
			return ErrMomoOrganizationDenied
		}
		result, err := tx.ExecContext(ctx, `UPDATE momo_organization_members SET removed_at=NOW(),access_version=access_version+1
			WHERE organization_id=$1 AND user_id=$2 AND removed_at IS NULL AND role<>'owner' AND ($3='owner' OR role='member')`, org, user, role)
		if err != nil {
			return err
		}
		if n, _ := result.RowsAffected(); n == 0 {
			return ErrMomoOrganizationDenied
		}
		_, err = tx.ExecContext(ctx, `UPDATE momo_organization_invites SET revoked_at=NOW() WHERE organization_id=$1 AND user_id=$2 AND accepted_at IS NULL AND revoked_at IS NULL`, org, user)
		return err
	})
}

func (s *MomoOrganizationService) ExportBilling(ctx context.Context, out io.Writer, org, actor int64, month time.Time) error {
	role, err := s.memberRole(ctx, s.db, org, actor)
	if err != nil {
		return err
	}
	if role != "owner" && role != "finance" {
		return ErrMomoOrganizationDenied
	}
	rows, err := s.db.QueryContext(ctx, `SELECT r.id,r.request_id,r.created_at,r.settled_amount::text`+momoFundingRows+` JOIN momo_organizations o ON o.workspace_user_id=w.user_id
		WHERE o.id=$1 AND r.status='settled' AND r.created_at >= $2 AND r.created_at < $3 ORDER BY r.created_at,r.id LIMIT 100001`, org, month, month.AddDate(0, 1, 0))
	if err != nil {
		return err
	}
	defer rows.Close()
	writer := csv.NewWriter(out)
	if err := writer.Write([]string{"settlement_id", "operation", "created_at_utc", "charged_usd"}); err != nil {
		return err
	}
	count := 0
	for rows.Next() {
		count++
		if count > 100000 {
			return infraerrors.BadRequest("MOMO_BILLING_EXPORT_LIMIT", "This export exceeds 100000 rows.")
		}
		var id int64
		var at time.Time
		var cost, operation string
		if err := rows.Scan(&id, &operation, &at, &cost); err != nil {
			return err
		}
		if err := writer.Write([]string{strconv.FormatInt(id, 10), operation, at.UTC().Format(time.RFC3339), cost}); err != nil {
			return err
		}
	}
	writer.Flush()
	if err := writer.Error(); err != nil {
		return err
	}
	return rows.Err()
}
