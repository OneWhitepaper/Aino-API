package repository

import (
	"context"
	"database/sql"
	"errors"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/service"
)

const momoSessionWorkspaceEligible = `w.slug=$1 AND w.pilot_admitted AND NOT w.desired_suspended AND NOT w.billing_suspended AND w.status='running'`

const momoSessionOrganizationJoin = ` LEFT JOIN momo_organizations o ON o.workspace_user_id=w.user_id `

func (r *MomoWorkspaceRepository) ResolveMomoSessionWorkspace(ctx context.Context, actor int64, slug string) (int64, int64, error) {
	var workspace, version int64
	err := r.db.QueryRowContext(ctx, `SELECT w.user_id, coalesce(m.access_version,0) FROM momo_workspaces w `+momoSessionOrganizationJoin+`
		LEFT JOIN momo_organization_members m ON m.organization_id=o.id AND m.user_id=$2 AND m.removed_at IS NULL AND m.role<>'finance'
		WHERE `+momoSessionWorkspaceEligible+` AND (o.id IS NULL AND w.user_id=$2 OR o.expires_at>NOW() AND m.user_id=$2)`, slug, actor).Scan(&workspace, &version)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, 0, service.ErrMomoWorkspaceDenied
	}
	if err != nil {
		return 0, 0, service.ErrServiceUnavailable.WithCause(err)
	}
	return workspace, version, nil
}

func (r *MomoWorkspaceRepository) SaveMomoCode(ctx context.Context, slug string, code service.MomoSessionCode) error {
	res, err := r.db.ExecContext(ctx, `WITH eligible AS (
		SELECT w.user_id FROM momo_workspaces w `+momoSessionOrganizationJoin+`
		WHERE `+momoSessionWorkspaceEligible+` AND w.user_id=$2 AND w.access_version=$3 AND (
			o.id IS NULL AND w.user_id=$9 AND $10=0
			OR o.expires_at>NOW() AND EXISTS (SELECT 1 FROM momo_organization_members m WHERE m.organization_id=o.id
				AND m.user_id=$9 AND m.access_version=$10 AND m.removed_at IS NULL AND m.role<>'finance')
		) FOR UPDATE OF w
	), expired_codes AS (
		DELETE FROM momo_workspace_session_codes WHERE user_id=$2 AND expires_at<=NOW()
	), expired_sessions AS (
		DELETE FROM momo_workspace_sessions WHERE user_id=$2 AND expires_at<=NOW()
	)
	INSERT INTO momo_workspace_session_codes (code_hash, user_id, challenge, access_version, token_version, session_family, expires_at, actor_user_id, actor_membership_version)
	SELECT $4, user_id, $5, $3, $6, $7, $8, $9, $10 FROM eligible WHERE $8>NOW()`,
		slug, code.UserID, code.AccessVersion, code.Hash, code.Challenge, code.TokenVersion, code.Family, code.ExpiresAt, code.Actor(), code.ActorMembershipVersion)
	if err != nil {
		return service.ErrServiceUnavailable.WithCause(err)
	}
	rows, err := res.RowsAffected()
	if err != nil {
		return service.ErrServiceUnavailable.WithCause(err)
	}
	if rows != 1 {
		return service.ErrMomoSessionInvalid
	}
	return nil
}

// Legacy personal codes without actor fields belong to the original workspace account.
const momoSessionActorEligible = `(
	o.id IS NULL AND w.user_id=coalesce(s.actor_user_id,s.user_id) AND coalesce(s.actor_membership_version,0)=0
	OR o.expires_at>NOW() AND EXISTS (SELECT 1 FROM momo_organization_members m WHERE m.organization_id=o.id
		AND m.user_id=s.actor_user_id AND m.access_version=s.actor_membership_version AND m.removed_at IS NULL AND m.role<>'finance')
)`

const momoSessionBindingColumns = `s.user_id, coalesce(s.actor_user_id,s.user_id), coalesce(s.actor_membership_version,0), s.access_version, s.token_version, s.session_family, s.expires_at`

func scanMomoSessionBinding(row *sql.Row, binding *service.MomoSessionBinding) error {
	return row.Scan(&binding.UserID, &binding.ActorUserID, &binding.ActorMembershipVersion, &binding.AccessVersion, &binding.TokenVersion, &binding.Family, &binding.ExpiresAt)
}

func (r *MomoWorkspaceRepository) ReadMomoCode(ctx context.Context, slug, hash, challenge string) (*service.MomoSessionCode, error) {
	code := &service.MomoSessionCode{Hash: hash, Challenge: challenge}
	err := scanMomoSessionBinding(r.db.QueryRowContext(ctx, `SELECT `+momoSessionBindingColumns+`
		FROM momo_workspace_session_codes s JOIN momo_workspaces w USING (user_id)`+momoSessionOrganizationJoin+`
		WHERE `+momoSessionWorkspaceEligible+` AND `+momoSessionActorEligible+`
		AND s.code_hash=$2 AND s.challenge=$3 AND s.expires_at>NOW() AND s.access_version=w.access_version`, slug, hash, challenge), &code.MomoSessionBinding)
	if err != nil {
		return nil, momoSessionRowsError(err)
	}
	return code, nil
}

func (r *MomoWorkspaceRepository) ConsumeMomoCode(ctx context.Context, slug string, code service.MomoSessionCode, sessionHash string, expires time.Time) error {
	var userID int64
	err := r.db.QueryRowContext(ctx, `WITH eligible AS (
		SELECT w.user_id, w.access_version, o.id AS org_id, o.expires_at AS org_expires FROM momo_workspaces w`+momoSessionOrganizationJoin+`
		WHERE `+momoSessionWorkspaceEligible+` AND w.user_id=$2 AND w.access_version=$3 FOR UPDATE OF w
	), consumed AS (
		DELETE FROM momo_workspace_session_codes c USING eligible w WHERE c.user_id=w.user_id AND c.access_version=w.access_version
		AND c.code_hash=$4 AND c.challenge=$5 AND c.expires_at>NOW() AND $7::timestamptz>NOW() AND (
			w.org_id IS NULL AND w.user_id=coalesce(c.actor_user_id,c.user_id) AND coalesce(c.actor_membership_version,0)=0
			OR w.org_expires>NOW() AND EXISTS (SELECT 1 FROM momo_organization_members m WHERE m.organization_id=w.org_id
				AND m.user_id=c.actor_user_id AND m.access_version=c.actor_membership_version AND m.removed_at IS NULL AND m.role<>'finance')
		) RETURNING c.user_id, c.access_version, c.token_version, c.session_family, c.actor_user_id, c.actor_membership_version
	)
	INSERT INTO momo_workspace_sessions (session_hash, user_id, access_version, token_version, session_family, expires_at, actor_user_id, actor_membership_version)
	SELECT $6, user_id, access_version, token_version, session_family, $7, actor_user_id, actor_membership_version FROM consumed RETURNING user_id`,
		slug, code.UserID, code.AccessVersion, code.Hash, code.Challenge, sessionHash, expires).Scan(&userID)
	return momoSessionRowsError(err)
}

func (r *MomoWorkspaceRepository) ReadMomoSession(ctx context.Context, slug, hash string) (*service.MomoSessionBinding, error) {
	binding := &service.MomoSessionBinding{}
	err := scanMomoSessionBinding(r.db.QueryRowContext(ctx, `SELECT `+momoSessionBindingColumns+`
		FROM momo_workspace_sessions s JOIN momo_workspaces w USING (user_id)`+momoSessionOrganizationJoin+`
		WHERE `+momoSessionWorkspaceEligible+` AND `+momoSessionActorEligible+`
		AND s.session_hash=$2 AND s.expires_at>NOW() AND s.access_version=w.access_version`, slug, hash), binding)
	if err != nil {
		return nil, momoSessionRowsError(err)
	}
	return binding, nil
}

func momoSessionRowsError(err error) error {
	if errors.Is(err, sql.ErrNoRows) {
		return service.ErrMomoSessionInvalid
	}
	if err != nil {
		return service.ErrServiceUnavailable.WithCause(err)
	}
	return nil
}
