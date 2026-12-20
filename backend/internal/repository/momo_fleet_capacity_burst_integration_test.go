//go:build integration

package repository_test

import (
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/stretchr/testify/require"
)

func TestMomoWorkspaceFleetCapacityBurst(t *testing.T) {
	const customers, requestsPerCustomer = 40, 2
	r := newMomoIntegration(t)
	eastFleet, east := newMomoPlacementFleet(t, "burst-east", false)
	westFleet, west := newMomoPlacementFleet(t, "burst-west", false)
	east.Capacity, west.Capacity = 12, 18
	pool := config.MomoConfig{FleetHosts: []config.MomoFleetHostConfig{east, west}}
	replicas := [requestsPerCustomer]*service.MomoWorkspaceService{r.withFleetConfig(t, pool), r.withFleetConfig(t, pool)}
	type openResult struct {
		view    *service.MomoWorkspaceView
		err     error
		latency time.Duration
	}
	type customer struct {
		id, orderID int64
		slug        string
		results     [requestsPerCustomer]openResult
	}
	cohort := make([]customer, customers)
	for i := range cohort {
		user := r.user(t, service.StatusActive, false)
		view, err := replicas[0].Grant(r.ctx, user.ID)
		require.NoError(t, err)
		order := r.buyHosting(t, user)
		cohort[i] = customer{id: user.ID, slug: view.Workspace.Slug, orderID: order.id}
	}

	start := make(chan struct{})
	var pending sync.WaitGroup
	for i := range cohort {
		for retry, replica := range replicas {
			pending.Go(func() {
				<-start
				began := time.Now()
				view, err := replica.MakeReady(r.ctx, cohort[i].id)
				cohort[i].results[retry] = openResult{view: view, err: err, latency: time.Since(began)}
			})
		}
	}
	burstStart := time.Now()
	close(start)
	pending.Wait()
	burstDuration := time.Since(burstStart)

	hosts := map[string]config.MomoFleetHostConfig{east.ID: east, west.ID: west}
	assigned := map[string]map[string]bool{east.ID: {}, west.ID: {}}
	latencies := make([]time.Duration, 0, customers*requestsPerCustomer)
	var opened, reused, denied, waiting int
	for _, c := range cohort {
		row, err := r.repo.Get(r.ctx, c.id)
		require.NoError(t, err)
		require.Equal(t, c.slug, row.Slug)
		hosting, err := r.payments.GetMomoHostingEntitlement(r.ctx, c.id)
		require.NoError(t, err)
		require.NotNil(t, hosting)
		ledger, err := r.payments.ListMomoHostingLedger(r.ctx, c.id, 0, 10)
		require.NoError(t, err)
		require.Len(t, ledger, 1)
		require.Equal(t, c.orderID, ledger[0].OrderID)
		require.Equal(t, "purchase", ledger[0].Kind)
		if row.FleetHostID == "" {
			waiting++
			require.Equal(t, service.MomoWorkspaceUnopened, row.Status)
			require.Equal(t, service.MomoHostingPendingActivation, hosting.State)
			require.Nil(t, hosting.StartsAt)
			for _, got := range c.results {
				require.ErrorIs(t, got.err, service.ErrMomoFleetCapacity)
				require.Nil(t, got.view)
				latencies = append(latencies, got.latency)
				denied++
			}
			continue
		}

		host, ok := hosts[row.FleetHostID]
		require.True(t, ok, "unexpected Fleet host %q", row.FleetHostID)
		require.NotContains(t, assigned[host.ID], c.slug)
		assigned[host.ID][c.slug] = true
		require.Equal(t, service.MomoWorkspaceRunning, row.Status)
		require.Equal(t, service.MomoHostingActive, hosting.State)
		require.Zero(t, hosting.PendingDays)
		require.NotNil(t, hosting.StartsAt)
		require.NotNil(t, hosting.ExpiresAt)
		require.Equal(t, 14*24*time.Hour, hosting.ExpiresAt.Sub(*hosting.StartsAt))
		var fresh int
		for _, got := range c.results {
			require.NoError(t, got.err)
			require.NotNil(t, got.view)
			require.Equal(t, c.slug, got.view.Workspace.Slug)
			require.Equal(t, "https://"+c.slug+"."+host.WorkspaceDomain, got.view.Workspace.URL)
			latencies = append(latencies, got.latency)
			if got.view.Reused {
				reused++
			} else {
				fresh++
				opened++
			}
		}
		require.Equal(t, 1, fresh, "only one request should create the workspace for %q", c.slug)
	}

	verifyFleet := func(host config.MomoFleetHostConfig, fleet *momoTestFleet) int {
		t.Helper()
		calls := fleet.calls()
		targets := map[string]bool{}
		for slug := range assigned[host.ID] {
			targets["ensure:"+slug] = true
		}
		seen := map[string]bool{}
		for _, call := range calls {
			seen[call] = true
		}
		require.Equal(t, targets, seen)
		require.Len(t, assigned[host.ID], host.Capacity)
		return len(calls)
	}
	eastRequests := verifyFleet(east, eastFleet)
	westRequests := verifyFleet(west, westFleet)
	capacity := east.Capacity + west.Capacity
	require.Equal(t, capacity, opened)
	require.Equal(t, capacity, reused)
	require.Equal(t, customers-capacity, waiting)
	require.Equal(t, waiting*requestsPerCustomer, denied)

	slices.Sort(latencies)
	percentile := func(p int) time.Duration { return latencies[(p*len(latencies)+99)/100-1] }
	t.Logf("customers=%d requests=%d opened=%d reused=%d waiting=%d capacity_denials=%d east=%d/%d (%d ensure calls) west=%d/%d (%d ensure calls) p50=%s p95=%s burst=%s",
		customers, len(latencies), opened, reused, waiting, denied, len(assigned[east.ID]), east.Capacity, eastRequests,
		len(assigned[west.ID]), west.Capacity, westRequests, percentile(50).Round(time.Millisecond), percentile(95).Round(time.Millisecond), burstDuration.Round(time.Millisecond))
}
