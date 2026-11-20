//go:build integration

package repository_test

import (
	"bytes"
	"net/url"
	"strconv"
	"sync"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/repository"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
)

func TestMomoOrganizationSeatsFinanceAndSessionRevocation(t *testing.T) {
	r := newMomoIntegration(t)
	owner := r.user(t, service.StatusActive, false)
	finance := r.user(t, service.StatusActive, false)
	candidates := []*service.User{r.user(t, service.StatusActive, false), r.user(t, service.StatusActive, false)}
	outsider := r.user(t, service.StatusActive, false)
	db := repository.GetIntegrationDB()
	_, fleet := newMomoPlacementFleet(t, "company", false)
	workspaces := r.withFleetConfig(t, config.MomoConfig{FleetHosts: []config.MomoFleetHostConfig{fleet}})
	sessions := service.NewMomoSessionService(r.repo, workspaces, r.auth)
	orgs := service.NewMomoOrganizationService(db, workspaces)
	contract := service.MomoOrganizationContract{OwnerID: owner.ID, Name: "Fixture company", Seats: 3, Budget: "15.50", ExpiresAt: time.Now().Add(24 * time.Hour)}
	operation := uuid.NewString()
	org, payer, err := orgs.Create(r.ctx, operation, contract)
	require.NoError(t, err)
	require.NotEqual(t, owner.ID, payer)
	t.Cleanup(func() {
		_, err := db.ExecContext(r.ctx, `DELETE FROM momo_organizations WHERE id=$1`, org.ID)
		require.NoError(t, err)
		_, err = db.ExecContext(r.ctx, `DELETE FROM momo_hosting_accounts WHERE user_id=$1`, payer)
		require.NoError(t, err)
		_, err = db.ExecContext(r.ctx, `DELETE FROM momo_workspaces WHERE user_id=$1`, payer)
		require.NoError(t, err)
		_, err = db.ExecContext(r.ctx, `DELETE FROM users WHERE id=$1`, payer)
		require.NoError(t, err)
	})
	recovered, recoveredPayer, err := orgs.Create(r.ctx, operation, contract)
	require.NoError(t, err)
	require.Equal(t, org.ID, recovered.ID)
	require.Equal(t, payer, recoveredPayer)
	different := contract
	different.Name += " changed"
	_, _, err = orgs.Create(r.ctx, operation, different)
	require.ErrorIs(t, err, service.ErrMomoOrganizationInput)
	contracts, err := orgs.AdminContracts(r.ctx, owner.ID)
	require.NoError(t, err)
	require.Len(t, contracts, 1)
	require.Equal(t, payer, contracts[0].PayerUserID)
	account, err := r.userRepo.GetByID(r.ctx, payer)
	require.NoError(t, err)
	require.True(t, account.IsWorkspacePayer())
	_, _, err = r.auth.LoginOrRegisterOAuth(r.ctx, account.Email, "fixture")
	require.ErrorIs(t, err, service.ErrEmailReserved)
	_, _, err = r.auth.LoginOrRegisterOAuthWithTokenPair(r.ctx, account.Email, "fixture", "", "", "oidc")
	require.ErrorIs(t, err, service.ErrEmailReserved)
	_, err = r.auth.GenerateTokenPair(r.ctx, account, "")
	require.ErrorIs(t, err, service.ErrInvalidCredentials)

	invite := func(userID int64, role string) service.MomoOrganizationInvite {
		t.Helper()
		require.NoError(t, orgs.Invite(r.ctx, org.ID, owner.ID, userID, role))
		invites, err := orgs.Invites(r.ctx, userID)
		require.NoError(t, err)
		require.Len(t, invites, 1)
		return invites[0]
	}
	financeInvite := invite(finance.ID, "finance")
	require.ErrorIs(t, orgs.Accept(r.ctx, org.ID, financeInvite.ID, outsider.ID), service.ErrMomoInviteInvalid)
	require.NoError(t, orgs.Accept(r.ctx, org.ID, financeInvite.ID, finance.ID))
	first := invite(candidates[0].ID, "member")
	second := invite(candidates[1].ID, "member")
	start := make(chan struct{})
	var wg sync.WaitGroup
	var accepted [2]error
	for i, entry := range []service.MomoOrganizationInvite{first, second} {
		wg.Go(func() { <-start; accepted[i] = orgs.Accept(r.ctx, org.ID, entry.ID, candidates[i].ID) })
	}
	close(start)
	wg.Wait()
	winner, loser := 0, 1
	if accepted[0] != nil {
		winner, loser = 1, 0
	}
	require.NoError(t, accepted[winner])
	require.ErrorIs(t, accepted[loser], service.ErrMomoOrganizationSeats)
	member := candidates[winner]
	members, err := orgs.Members(r.ctx, org.ID, owner.ID)
	require.NoError(t, err)
	require.Len(t, members, contract.Seats)
	_, err = orgs.Members(r.ctx, org.ID, finance.ID)
	require.ErrorIs(t, err, service.ErrMomoOrganizationDenied)
	_, err = orgs.Open(r.ctx, org.ID, finance.ID)
	require.ErrorIs(t, err, service.ErrMomoOrganizationDenied)
	_, err = db.ExecContext(r.ctx, `UPDATE momo_workspaces SET fleet_failure='capacity' WHERE user_id=$1`, payer)
	require.NoError(t, err)
	pending, err := orgs.List(r.ctx, owner.ID)
	require.NoError(t, err)
	require.Len(t, pending, 1)
	require.True(t, pending[0].WaitingForCapacity)
	view, err := orgs.Open(r.ctx, org.ID, owner.ID)
	require.NoError(t, err)
	require.Equal(t, org.WorkspaceSlug, view.Workspace.Slug)
	require.Equal(t, service.MomoWorkspaceRunning, view.Workspace.Status)
	memberOrgs, err := orgs.List(r.ctx, member.ID)
	require.NoError(t, err)
	require.Len(t, memberOrgs, 1)
	require.Equal(t, "https://"+org.WorkspaceSlug+"."+fleet.WorkspaceDomain, memberOrgs[0].WorkspaceURL)
	financeOrgs, err := orgs.List(r.ctx, finance.ID)
	require.NoError(t, err)
	require.Len(t, financeOrgs, 1)
	require.Empty(t, financeOrgs[0].WorkspaceURL)
	require.False(t, memberOrgs[0].WaitingForCapacity)
	require.Nil(t, memberOrgs[0].Budget)
	require.NotNil(t, financeOrgs[0].Budget)
	require.Equal(t, "15.50000000", financeOrgs[0].Budget.Limit)

	verifier := momoTestMaterial("org verifier")
	state, challenge := momoTestMaterial("org state"), momoTestMaterial(verifier)
	code := func(pair *service.TokenPair, userID int64) (string, error) {
		t.Helper()
		callback, err := sessions.AuthorizeMomoSession(r.ctx, userID, pair.AccessToken, org.WorkspaceSlug, state, challenge)
		if err != nil {
			return "", err
		}
		parsed, err := url.Parse(callback)
		require.NoError(t, err)
		require.Equal(t, org.WorkspaceSlug+"."+fleet.WorkspaceDomain, parsed.Host)
		return parsed.Query().Get("code"), nil
	}
	financePair, err := r.auth.GenerateTokenPair(r.ctx, finance, "")
	require.NoError(t, err)
	_, err = code(financePair, finance.ID)
	require.ErrorIs(t, err, service.ErrMomoWorkspaceDenied)
	var bill bytes.Buffer
	require.NoError(t, orgs.ExportBilling(r.ctx, &bill, org.ID, finance.ID, time.Now().UTC().Truncate(24*time.Hour)))
	require.Contains(t, bill.String(), "settlement_id,operation,created_at_utc,charged_usd")
	require.ErrorIs(t, orgs.ExportBilling(r.ctx, &bill, org.ID, member.ID, time.Now()), service.ErrMomoOrganizationDenied)

	memberPair, err := r.auth.GenerateTokenPair(r.ctx, member, "")
	require.NoError(t, err)
	issued, err := code(memberPair, member.ID)
	require.NoError(t, err)
	session, err := sessions.ExchangeMomoSession(r.ctx, org.WorkspaceSlug, issued, verifier)
	require.NoError(t, err)
	require.Equal(t, strconv.FormatInt(member.ID, 10), session.AccountID)
	identity, err := sessions.CheckMomoSession(r.ctx, org.WorkspaceSlug, session.Session)
	require.NoError(t, err)
	require.Equal(t, member.ID, identity.UserID)
	unconsumed, err := code(memberPair, member.ID)
	require.NoError(t, err)
	require.NoError(t, orgs.Remove(r.ctx, org.ID, owner.ID, member.ID))
	_, err = sessions.CheckMomoSession(r.ctx, org.WorkspaceSlug, session.Session)
	require.ErrorIs(t, err, service.ErrMomoSessionInvalid)
	_, err = sessions.ExchangeMomoSession(r.ctx, org.WorkspaceSlug, unconsumed, verifier)
	require.ErrorIs(t, err, service.ErrMomoSessionInvalid)
	rejoined := invite(member.ID, "member")
	require.NoError(t, orgs.Accept(r.ctx, org.ID, rejoined.ID, member.ID))
	_, err = sessions.CheckMomoSession(r.ctx, org.WorkspaceSlug, session.Session)
	require.ErrorIs(t, err, service.ErrMomoSessionInvalid)
	_, err = sessions.ExchangeMomoSession(r.ctx, org.WorkspaceSlug, unconsumed, verifier)
	require.ErrorIs(t, err, service.ErrMomoSessionInvalid)
	newCode, err := code(memberPair, member.ID)
	require.NoError(t, err)
	memberSession, err := sessions.ExchangeMomoSession(r.ctx, org.WorkspaceSlug, newCode, verifier)
	require.NoError(t, err)
	memberUnconsumed, err := code(memberPair, member.ID)
	require.NoError(t, err)
	ownerPair, err := r.auth.GenerateTokenPair(r.ctx, owner, "")
	require.NoError(t, err)
	ownerCode, err := code(ownerPair, owner.ID)
	require.NoError(t, err)
	ownerSession, err := sessions.ExchangeMomoSession(r.ctx, org.WorkspaceSlug, ownerCode, verifier)
	require.NoError(t, err)
	member.Status = service.StatusDisabled
	require.NoError(t, r.userRepo.Update(r.ctx, member, service.UserUpdateFields{Status: true}))
	_, err = sessions.CheckMomoSession(r.ctx, org.WorkspaceSlug, memberSession.Session)
	require.ErrorIs(t, err, service.ErrMomoSessionInvalid)
	_, err = sessions.CheckMomoSession(r.ctx, org.WorkspaceSlug, ownerSession.Session)
	require.NoError(t, err)
	member.Status = service.StatusActive
	require.NoError(t, r.userRepo.Update(r.ctx, member, service.UserUpdateFields{Status: true}))
	_, err = sessions.CheckMomoSession(r.ctx, org.WorkspaceSlug, memberSession.Session)
	require.ErrorIs(t, err, service.ErrMomoSessionInvalid)
	_, err = sessions.ExchangeMomoSession(r.ctx, org.WorkspaceSlug, memberUnconsumed, verifier)
	require.ErrorIs(t, err, service.ErrMomoSessionInvalid)
	job := service.NewMomoWorkspaceReconciler(workspaces)
	require.NoError(t, job.RunOnce(r.ctx))
	_, err = sessions.CheckMomoSession(r.ctx, org.WorkspaceSlug, ownerSession.Session)
	require.NoError(t, err)
	newCode, err = code(memberPair, member.ID)
	require.NoError(t, err)
	beforeExpiry, err := sessions.ExchangeMomoSession(r.ctx, org.WorkspaceSlug, newCode, verifier)
	require.NoError(t, err)

	_, err = db.ExecContext(r.ctx, `UPDATE momo_organizations SET expires_at=NOW()-INTERVAL '1 minute' WHERE id=$1`, org.ID)
	require.NoError(t, err)
	_, err = sessions.CheckMomoSession(r.ctx, org.WorkspaceSlug, beforeExpiry.Session)
	require.ErrorIs(t, err, service.ErrMomoSessionInvalid)
	_, err = orgs.Open(r.ctx, org.ID, owner.ID)
	require.ErrorIs(t, err, service.ErrMomoOrganizationDenied)
	_, err = db.ExecContext(r.ctx, `UPDATE momo_workspaces SET reconcile_at=NOW() WHERE user_id=$1`, payer)
	require.NoError(t, err)
	require.NoError(t, job.RunOnce(r.ctx))
	stopped, err := r.repo.Get(r.ctx, payer)
	require.NoError(t, err)
	require.Equal(t, service.MomoWorkspaceSuspended, stopped.Status)
	require.NoError(t, orgs.UpdateContract(r.ctx, org.ID, contract))
	require.NoError(t, job.RunOnce(r.ctx))
	restored, err := r.repo.Get(r.ctx, payer)
	require.NoError(t, err)
	require.Equal(t, service.MomoWorkspaceRunning, restored.Status)
	require.Equal(t, org.WorkspaceSlug, restored.Slug)
	_, err = sessions.CheckMomoSession(r.ctx, org.WorkspaceSlug, beforeExpiry.Session)
	require.ErrorIs(t, err, service.ErrMomoSessionInvalid)
	_, err = code(memberPair, member.ID)
	require.NoError(t, err)
}
