//go:build integration

package repository_test

import (
	"net/http/httptest"
	"net/url"
	"sync"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/repository"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/stretchr/testify/require"
)

func (r *momoIntegration) withFleetConfig(t *testing.T, cfg config.MomoConfig) *service.MomoWorkspaceService {
	t.Helper()
	require.NoError(t, cfg.Validate())
	runtime := &config.Config{Momo: cfg}
	return service.NewMomoWorkspaceService(r.repo, service.NewMomoFleetClient(runtime), r.payments, nil, repository.NewLeaderLockCache(r.redis), runtime)
}

func newMomoPlacementFleet(t *testing.T, id string, dropEnsure bool) (*momoTestFleet, config.MomoFleetHostConfig) {
	t.Helper()
	fleet := &momoTestFleet{token: momoTestMaterial(id), domain: id + ".fixture.test", seen: map[string]string{}, dropEnsure: dropEnsure}
	server := httptest.NewServer(fleet)
	t.Cleanup(server.Close)
	return fleet, config.MomoFleetHostConfig{ID: id, Origin: server.URL, Token: fleet.token, WorkspaceDomain: fleet.domain, Capacity: 1}
}

func TestMomoWorkspaceFleetConcurrentPlacementAndRecovery(t *testing.T) {
	r := newMomoIntegration(t)
	first, east := newMomoPlacementFleet(t, "east", true)
	second, west := newMomoPlacementFleet(t, "west", false)
	pool := config.MomoConfig{FleetHosts: []config.MomoFleetHostConfig{east, west}}
	svc := r.withFleetConfig(t, pool)
	otherReplica := r.withFleetConfig(t, pool)
	users := make([]*service.User, 3)
	for i := range users {
		users[i] = r.user(t, service.StatusActive, false)
		_, err := svc.Grant(r.ctx, users[i].ID)
		require.NoError(t, err)
		r.buyHosting(t, users[i])
	}

	start := make(chan struct{})
	errs := make([]error, len(users))
	var wg sync.WaitGroup
	for i := range users {
		wg.Go(func() {
			<-start
			serving := svc
			if i%2 == 1 {
				serving = otherReplica
			}
			_, errs[i] = serving.MakeReady(r.ctx, users[i].ID)
		})
	}
	close(start)
	wg.Wait()

	byHost := map[string]*service.MomoWorkspace{}
	for i, user := range users {
		row, err := r.repo.Get(r.ctx, user.ID)
		require.NoError(t, err)
		require.NotContains(t, byHost, row.FleetHostID)
		byHost[row.FleetHostID] = row
		hosting, err := r.payments.GetMomoHostingEntitlement(r.ctx, user.ID)
		require.NoError(t, err)
		switch row.FleetHostID {
		case east.ID:
			require.ErrorIs(t, errs[i], service.ErrMomoFleetUnavailable)
			require.Equal(t, service.MomoHostingPendingActivation, hosting.State)
		case west.ID:
			require.NoError(t, errs[i])
			require.Equal(t, service.MomoHostingActive, hosting.State)
		case "":
			require.ErrorIs(t, errs[i], service.ErrMomoFleetCapacity)
			require.Equal(t, service.MomoWorkspaceUnopened, row.Status)
			require.Equal(t, service.MomoHostingPendingActivation, hosting.State)
		default:
			t.Fatalf("unexpected Fleet placement: %q", row.FleetHostID)
		}
	}
	require.Len(t, byHost, 3)
	lost, started, waiting := byHost[east.ID], byHost[west.ID], byHost[""]
	require.Equal(t, []string{"ensure:" + lost.Slug}, first.calls())
	require.Equal(t, []string{"ensure:" + started.Slug}, second.calls())
	blocked, err := svc.CustomerConfig(r.ctx, waiting.UserID)
	require.NoError(t, err)
	require.True(t, blocked.WaitingForCapacity)
	admin, err := svc.AdminConfig(r.ctx, lost.UserID)
	require.NoError(t, err)
	require.Equal(t, east.ID, admin.FleetHostID)
	require.Equal(t, "unavailable", admin.FleetFailure)

	westOnly := r.withFleetConfig(t, config.MomoConfig{FleetHosts: []config.MomoFleetHostConfig{west}})
	_, err = westOnly.MakeReady(r.ctx, lost.UserID)
	require.ErrorIs(t, err, service.ErrMomoFleetUnavailable)
	require.Equal(t, []string{"ensure:" + started.Slug}, second.calls())
	rebound := east
	rebound.Origin = west.Origin
	wrongOrigin := r.withFleetConfig(t, config.MomoConfig{FleetHosts: []config.MomoFleetHostConfig{rebound}})
	_, err = wrongOrigin.MakeReady(r.ctx, lost.UserID)
	require.ErrorIs(t, err, service.ErrMomoFleetUnavailable)
	require.Equal(t, []string{"ensure:" + started.Slug}, second.calls())

	east.Drain = true
	restarted := r.withFleetConfig(t, config.MomoConfig{FleetHosts: []config.MomoFleetHostConfig{west, east}})
	view, err := restarted.MakeReady(r.ctx, lost.UserID)
	require.NoError(t, err)
	require.True(t, view.Reused)
	require.Equal(t, "https://"+lost.Slug+"."+east.WorkspaceDomain, view.Workspace.URL)
	_, err = restarted.AdminOperate(r.ctx, lost.UserID, "suspend")
	require.NoError(t, err)
	_, err = restarted.MakeReady(r.ctx, waiting.UserID)
	require.ErrorIs(t, err, service.ErrMomoFleetCapacity)
	_, err = restarted.AdminOperate(r.ctx, lost.UserID, "resume")
	require.NoError(t, err)
	require.Equal(t, []string{"ensure:" + lost.Slug, "ensure:" + lost.Slug, "suspend:" + lost.Slug, "resume:" + lost.Slug}, first.calls())
	require.Equal(t, []string{"ensure:" + started.Slug}, second.calls())

	west.Capacity++
	expanded := r.withFleetConfig(t, config.MomoConfig{FleetHosts: []config.MomoFleetHostConfig{east, west}})
	view, err = expanded.MakeReady(r.ctx, waiting.UserID)
	require.NoError(t, err)
	require.Equal(t, "https://"+waiting.Slug+"."+west.WorkspaceDomain, view.Workspace.URL)
	require.Equal(t, []string{"ensure:" + started.Slug, "ensure:" + waiting.Slug}, second.calls())
	recovered, err := expanded.CustomerConfig(r.ctx, waiting.UserID)
	require.NoError(t, err)
	require.False(t, recovered.WaitingForCapacity)
}

func TestMomoWorkspaceFleetLegacyPlacementKeepsOriginalRoute(t *testing.T) {
	r := newMomoIntegration(t)
	first, legacy := newMomoPlacementFleet(t, "legacy", false)
	second, east := newMomoPlacementFleet(t, "east", false)
	flat := r.withFleetConfig(t, config.MomoConfig{FleetOrigin: legacy.Origin, FleetToken: legacy.Token, WorkspaceDomain: legacy.WorkspaceDomain})
	user := r.user(t, service.StatusActive, false)
	created, err := flat.Grant(r.ctx, user.ID)
	require.NoError(t, err)
	r.buyHosting(t, user)
	slug := created.Workspace.Slug
	_, err = flat.MakeReady(r.ctx, user.ID)
	require.NoError(t, err)

	db := repository.GetIntegrationDB()
	_, err = db.ExecContext(r.ctx, `UPDATE momo_workspaces SET fleet_origin='', fleet_workspace_domain='' WHERE user_id=$1 AND fleet_host_id='legacy'`, user.ID)
	require.NoError(t, err)
	legacy.Drain = true
	pool := r.withFleetConfig(t, config.MomoConfig{FleetHosts: []config.MomoFleetHostConfig{east, legacy}})
	view, err := pool.MakeReady(r.ctx, user.ID)
	require.NoError(t, err)
	require.Equal(t, "https://"+slug+"."+legacy.WorkspaceDomain, view.Workspace.URL)
	require.True(t, view.Reused)
	row, err := r.repo.Get(r.ctx, user.ID)
	require.NoError(t, err)
	require.Equal(t, legacy.ID, row.FleetHostID)
	require.Equal(t, legacy.Origin, row.FleetOrigin)
	require.Equal(t, []string{"ensure:" + slug, "ensure:" + slug}, first.calls())
	require.Empty(t, second.calls())

	_, err = db.ExecContext(r.ctx, `UPDATE momo_workspaces SET fleet_origin='', fleet_workspace_domain='' WHERE user_id=$1`, user.ID)
	require.NoError(t, err)
	withoutLegacy := r.withFleetConfig(t, config.MomoConfig{FleetHosts: []config.MomoFleetHostConfig{east}})
	_, err = withoutLegacy.MakeReady(r.ctx, user.ID)
	require.ErrorIs(t, err, service.ErrMomoFleetUnavailable)
	require.Empty(t, second.calls())
}

func TestMomoSessionNamedFleetCallbackUsesAssignedDomain(t *testing.T) {
	r := newMomoIntegration(t)
	_, east := newMomoPlacementFleet(t, "east", false)
	_, west := newMomoPlacementFleet(t, "west", false)
	workspaces := r.withFleetConfig(t, config.MomoConfig{FleetHosts: []config.MomoFleetHostConfig{east, west}})
	user := r.user(t, service.StatusActive, false)
	grant, err := workspaces.Grant(r.ctx, user.ID)
	require.NoError(t, err)
	slug := grant.Workspace.Slug
	r.buyHosting(t, user)
	view, err := workspaces.MakeReady(r.ctx, user.ID)
	require.NoError(t, err)
	require.Equal(t, "https://"+slug+"."+east.WorkspaceDomain, view.Workspace.URL)
	pair, err := r.auth.GenerateTokenPair(r.ctx, user, "")
	require.NoError(t, err)
	state, verifier := momoTestMaterial("named Fleet state"), momoTestMaterial("named Fleet verifier")

	westOnly := r.withFleetConfig(t, config.MomoConfig{FleetHosts: []config.MomoFleetHostConfig{west}})
	missingHost := service.NewMomoSessionService(r.repo, westOnly, r.auth)
	_, err = missingHost.AuthorizeMomoSession(r.ctx, user.ID, pair.AccessToken, slug, state, momoTestMaterial(verifier))
	require.ErrorIs(t, err, service.ErrMomoFleetUnavailable)
	var savedCodes int
	require.NoError(t, repository.GetIntegrationDB().QueryRowContext(r.ctx, `SELECT count(*) FROM momo_workspace_session_codes WHERE user_id=$1`, user.ID).Scan(&savedCodes))
	require.Zero(t, savedCodes)

	reordered := r.withFleetConfig(t, config.MomoConfig{FleetHosts: []config.MomoFleetHostConfig{west, east}})
	sessions := service.NewMomoSessionService(r.repo, reordered, r.auth)
	callback, err := sessions.AuthorizeMomoSession(r.ctx, user.ID, pair.AccessToken, slug, state, momoTestMaterial(verifier))
	require.NoError(t, err)
	parsed, err := url.Parse(callback)
	require.NoError(t, err)
	require.Equal(t, "https", parsed.Scheme)
	require.Equal(t, slug+"."+east.WorkspaceDomain, parsed.Host)
	require.Equal(t, "/api/auth/momo/callback", parsed.Path)
	require.Equal(t, state, parsed.Query().Get("state"))
	_, err = sessions.ExchangeMomoSession(r.ctx, slug, parsed.Query().Get("code"), verifier)
	require.NoError(t, err)
}
