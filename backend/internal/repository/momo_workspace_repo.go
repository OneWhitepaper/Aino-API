package repository

import (
	"context"
	"database/sql"
	"errors"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/service"
)

const momoWorkspaceColumns = `user_id, slug, status, pilot_admitted, desired_suspended, billing_suspended, access_version, control_version, updated_at,
	trial_days, trial_started_at, fleet_host_id, fleet_origin, fleet_workspace_domain, fleet_failure`

const momoWorkspaceAccountLock = `hashtextextended('momo-workspace:' || $1::bigint::text,0)`

type MomoWorkspaceRepository struct{ db *sql.DB }

func NewMomoWorkspaceRepository(db *sql.DB) *MomoWorkspaceRepository {
	return &MomoWorkspaceRepository{db: db}
}

func scanMomoWorkspace(row interface{ Scan(...any) error }) (*service.MomoWorkspace, error) {
	workspace := &service.MomoWorkspace{}
	err := row.Scan(&workspace.UserID, &workspace.Slug, &workspace.Status, &workspace.Admitted, &workspace.DesiredSuspended, &workspace.BillingSuspended,
		&workspace.AccessVersion, &workspace.ControlVersion, &workspace.UpdatedAt, &workspace.TrialDays, &workspace.TrialStartedAt,
		&workspace.FleetHostID, &workspace.FleetOrigin, &workspace.FleetWorkspaceDomain, &workspace.FleetFailure)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, service.ErrMomoWorkspaceNotFound
	}
	if err != nil {
		return nil, err
	}
	return workspace, nil
}

func (r *MomoWorkspaceRepository) Get(ctx context.Context, id int64) (*service.MomoWorkspace, error) {
	return scanMomoWorkspace(r.db.QueryRowContext(ctx, `SELECT `+momoWorkspaceColumns+` FROM momo_workspaces WHERE user_id=$1`, id))
}

func (r *MomoWorkspaceRepository) WithAccount(ctx context.Context, id int64, action func(service.MomoWorkspaceAccount) error) error {
	if id <= 0 {
		return service.ErrMomoWorkspaceNotFound
	}
	tx, err := r.db.BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelReadCommitted})
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	if _, err := tx.ExecContext(ctx, `SELECT pg_advisory_xact_lock(`+momoWorkspaceAccountLock+`)`, id); err != nil {
		return err
	}
	if err := action(momoWorkspaceAccount{tx: tx, id: id}); err != nil {
		return err
	}
	return tx.Commit()
}

type momoWorkspaceAccount struct {
	tx *sql.Tx
	id int64
}

func (a momoWorkspaceAccount) Get(ctx context.Context) (*service.MomoWorkspace, error) {
	return scanMomoWorkspace(a.tx.QueryRowContext(ctx, `SELECT `+momoWorkspaceColumns+` FROM momo_workspaces WHERE user_id=$1 FOR UPDATE`, a.id))
}

func (a momoWorkspaceAccount) AssignFleet(ctx context.Context, before *service.MomoWorkspace, candidates []service.MomoFleetCandidate) (*service.MomoWorkspace, error) {
	row, err := a.Get(ctx)
	if err != nil {
		return nil, err
	}
	if row.ControlVersion != before.ControlVersion || row.Slug != before.Slug {
		return nil, service.ErrMomoWorkspaceState
	}
	if row.FleetOrigin != "" {
		return row, nil
	}
	if _, err := a.tx.ExecContext(ctx, `SELECT pg_advisory_xact_lock(hashtextextended('momo-fleet-placement',0))`); err != nil {
		return nil, err
	}
	pinned := row.FleetHostID != ""
	for _, candidate := range candidates {
		if pinned && row.FleetHostID != candidate.ID || !pinned && candidate.Drain {
			continue
		}
		var used int64
		var routeChanged bool
		if err := a.tx.QueryRowContext(ctx, `SELECT COUNT(*) FILTER (WHERE fleet_host_id=$1), COALESCE(BOOL_OR(
			fleet_host_id<>$1 OR (fleet_origin<>'' AND (fleet_origin<>$2 OR fleet_workspace_domain<>$3))), FALSE)
			FROM momo_workspaces WHERE fleet_host_id<>'' AND (fleet_host_id=$1 OR fleet_origin=$2 OR fleet_workspace_domain=$3)`,
			candidate.ID, candidate.Origin, candidate.WorkspaceDomain).Scan(&used, &routeChanged); err != nil {
			return nil, err
		}
		if routeChanged || !pinned && !hasMomoFleetCapacity(candidate, used) {
			continue
		}
		return scanMomoWorkspace(a.tx.QueryRowContext(ctx, `UPDATE momo_workspaces SET
			fleet_host_id=$2, fleet_origin=$3, fleet_workspace_domain=$4, updated_at=NOW()
			WHERE user_id=$1 RETURNING `+momoWorkspaceColumns, a.id, candidate.ID, candidate.Origin, candidate.WorkspaceDomain))
	}
	if pinned {
		return nil, service.ErrMomoFleetUnavailable
	}
	return nil, service.ErrMomoFleetCapacity
}

func hasMomoFleetCapacity(candidate service.MomoFleetCandidate, used int64) bool {
	if candidate.ID == config.MomoLegacyFleetHostID && candidate.Capacity == 0 {
		return true
	}
	return used < int64(candidate.Capacity)
}

func (a momoWorkspaceAccount) Grant(ctx context.Context, slug string) (*service.MomoWorkspace, error) {
	return scanMomoWorkspace(a.tx.QueryRowContext(ctx, `INSERT INTO momo_workspaces (user_id, slug, pilot_admitted)
		SELECT id,$2,TRUE FROM users WHERE id=$1 AND deleted_at IS NULL AND status='active' FOR SHARE
		ON CONFLICT (user_id) DO UPDATE SET pilot_admitted=TRUE, updated_at=NOW(),
			reconcile_at=NOW(), reconcile_version=momo_workspaces.reconcile_version+1
		RETURNING `+momoWorkspaceColumns, a.id, slug))
}

func (a momoWorkspaceAccount) GrantTrial(ctx context.Context, days int) (*service.MomoWorkspace, error) {
	row, err := scanMomoWorkspace(a.tx.QueryRowContext(ctx, `UPDATE momo_workspaces SET
		trial_days=$2, updated_at=NOW(), reconcile_at=NOW(), reconcile_version=reconcile_version+1
		WHERE user_id=$1 AND trial_days=0 AND pilot_admitted AND NOT desired_suspended
		AND NOT EXISTS (SELECT 1 FROM momo_hosting_ledger WHERE user_id=$1 AND kind='purchase')
		AND NOT EXISTS (SELECT 1 FROM momo_organizations WHERE workspace_user_id=$1)
		RETURNING `+momoWorkspaceColumns, a.id, days))
	if errors.Is(err, service.ErrMomoWorkspaceNotFound) {
		return nil, service.ErrMomoTrialUnavailable
	}
	return row, err
}

func (a momoWorkspaceAccount) StartTrial(ctx context.Context) error {
	_, err := a.tx.ExecContext(ctx, `UPDATE momo_workspaces SET trial_started_at=NOW(), updated_at=NOW()
		WHERE user_id=$1 AND trial_days>0 AND trial_started_at IS NULL
		AND NOT EXISTS (SELECT 1 FROM momo_hosting_ledger WHERE user_id=$1 AND kind='purchase')
		AND NOT EXISTS (SELECT 1 FROM momo_organizations WHERE workspace_user_id=$1)`, a.id)
	return err
}

func (a momoWorkspaceAccount) SetStatus(ctx context.Context, status string) error {
	_, err := a.tx.ExecContext(ctx, `UPDATE momo_workspaces SET status=$2, updated_at=NOW(),
		access_version=access_version+CASE WHEN status='running' AND $2<>'running' THEN 1 ELSE 0 END
		WHERE user_id=$1 AND status<>$2`, a.id, status)
	return err
}

func (a momoWorkspaceAccount) SetFleetFailure(ctx context.Context, failure string) error {
	_, err := a.tx.ExecContext(ctx, `UPDATE momo_workspaces SET fleet_failure=$2, updated_at=NOW()
		WHERE user_id=$1 AND fleet_failure<>$2`, a.id, failure)
	return err
}

func (a momoWorkspaceAccount) BeginControl(ctx context.Context, action string) (*service.MomoWorkspace, error) {
	if action == "resume" {
		var id int64
		err := a.tx.QueryRowContext(ctx, `SELECT id FROM users WHERE id=$1 AND deleted_at IS NULL AND status='active' FOR SHARE`, a.id).Scan(&id)
		if errors.Is(err, sql.ErrNoRows) {
			return nil, service.ErrMomoWorkspaceDenied
		}
		if err != nil {
			return nil, err
		}
	}
	return scanMomoWorkspace(a.tx.QueryRowContext(ctx, `UPDATE momo_workspaces SET
		pilot_admitted=pilot_admitted AND $2<>'revoke',
		desired_suspended=desired_suspended OR $2 IN ('suspend','revoke'),
		access_version=access_version+CASE WHEN $2 IN ('suspend','revoke') AND (pilot_admitted AND NOT desired_suspended) THEN 1 ELSE 0 END,
		control_version=control_version+1, updated_at=NOW(), reconcile_at=NOW(), reconcile_version=reconcile_version+1
		WHERE user_id=$1 AND ($2<>'resume' OR pilot_admitted)
		RETURNING `+momoWorkspaceColumns, a.id, action))
}

func (a momoWorkspaceAccount) ClearSuspension(ctx context.Context) error {
	_, err := a.tx.ExecContext(ctx, `UPDATE momo_workspaces SET desired_suspended=FALSE, updated_at=NOW(),
		reconcile_at=NOW(), reconcile_version=reconcile_version+1
		WHERE user_id=$1 AND pilot_admitted AND desired_suspended`, a.id)
	return err
}

func (a momoWorkspaceAccount) SetBillingSuspended(ctx context.Context, suspended bool) error {
	_, err := a.tx.ExecContext(ctx, `UPDATE momo_workspaces SET billing_suspended=$2, updated_at=NOW(),
		access_version=access_version+CASE WHEN $2 THEN 1 ELSE 0 END
		WHERE user_id=$1 AND billing_suspended<>$2`, a.id, suspended)
	return err
}

func (r *MomoWorkspaceRepository) ClaimMomoWorkspaceReconcile(ctx context.Context, limit int) ([]service.MomoWorkspaceReconcileClaim, error) {
	rows, err := r.db.QueryContext(ctx, `WITH due AS (
		SELECT user_id FROM momo_workspaces WHERE reconcile_at <= NOW()
		ORDER BY reconcile_at,user_id LIMIT $1 FOR UPDATE SKIP LOCKED
	) UPDATE momo_workspaces w SET reconcile_at=NOW()+INTERVAL '3 minutes', reconcile_version=reconcile_version+1
	FROM due WHERE w.user_id=due.user_id RETURNING w.user_id,w.reconcile_version`, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var claims []service.MomoWorkspaceReconcileClaim
	for rows.Next() {
		var claim service.MomoWorkspaceReconcileClaim
		if err := rows.Scan(&claim.UserID, &claim.Version); err != nil {
			return nil, err
		}
		claims = append(claims, claim)
	}
	return claims, rows.Err()
}

func (r *MomoWorkspaceRepository) FinishMomoWorkspaceReconcile(ctx context.Context, claim service.MomoWorkspaceReconcileClaim, at *time.Time) error {
	_, err := r.db.ExecContext(ctx, `UPDATE momo_workspaces SET reconcile_at=$3 WHERE user_id=$1 AND reconcile_version=$2`, claim.UserID, claim.Version, at)
	return err
}
