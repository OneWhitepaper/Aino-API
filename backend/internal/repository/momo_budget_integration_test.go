//go:build integration

package repository

import (
	"sync"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
)

type momoBudgetFixture struct {
	repo                           *teamFundingRepository
	payer, member, org, group, key int64
}

func newMomoBudgetFixture(t *testing.T, limit string) *momoBudgetFixture {
	t.Helper()
	ctx := t.Context()
	payer, member := teamFundingUser(t, 100), teamFundingUser(t, 50)
	slug := "m-" + uuid.New().String()[0:8] + uuid.New().String()[0:8] + uuid.New().String()[0:8]
	_, err := integrationDB.ExecContext(ctx, `INSERT INTO momo_workspaces(user_id,slug) VALUES($1,$2)`, payer.ID, slug)
	require.NoError(t, err)
	f := &momoBudgetFixture{repo: &teamFundingRepository{db: integrationDB}, payer: payer.ID, member: member.ID}
	t.Cleanup(func() {
		_, err := integrationDB.Exec(`DELETE FROM momo_organizations WHERE workspace_user_id=$1`, payer.ID)
		require.NoError(t, err)
		_, err = integrationDB.Exec(`DELETE FROM momo_workspaces WHERE user_id=$1`, payer.ID)
		require.NoError(t, err)
	})
	require.NoError(t, integrationDB.QueryRowContext(ctx, `INSERT INTO momo_organizations(workspace_user_id,name,seats,monthly_budget_usd,expires_at) VALUES ($1,'test organization',2,$2,NOW()+INTERVAL '1 month') RETURNING id`, payer.ID, limit).Scan(&f.org))
	_, err = integrationDB.ExecContext(ctx, `INSERT INTO momo_organization_members(organization_id,user_id,role) VALUES($1,$2,'owner')`, f.org, member.ID)
	require.NoError(t, err)
	f.group = teamFundingGroup(t, &service.Group{Name: "momo-budget-" + uuid.NewString(), Platform: service.PlatformOpenAI}).ID
	key := &service.APIKey{UserID: payer.ID, Key: "sk-momo-test-" + uuid.NewString(), Name: "MoMo model", Status: service.StatusActive, DesktopManaged: true, BillingPolicy: service.BillingPolicyBalanceOnly, GroupID: &f.group}
	require.NoError(t, NewAPIKeyRepository(testEntClient(t), integrationDB).Create(ctx, key))
	f.key = key.ID
	return f
}

func (f *momoBudgetFixture) command(amount string) *service.PersonalFundingReserveCommand {
	return &service.PersonalFundingReserveCommand{RequestID: uuid.NewString(), APIKeyID: f.key, MemberUserID: f.payer, GroupID: f.group, Source: service.FundingSourcePersonalBalance, Amount: amount}
}

func (f *momoBudgetFixture) balance(t *testing.T, user int64, expected string) {
	t.Helper()
	var balance string
	require.NoError(t, integrationDB.QueryRowContext(t.Context(), `SELECT balance::text FROM users WHERE id=$1`, user).Scan(&balance))
	require.Equal(t, expected, balance)
}

func TestMomoBudgetSerializesAcrossConcurrentRequests(t *testing.T) {
	f := newMomoBudgetFixture(t, "1.00000000")
	const parallel = 12
	start := make(chan struct{})
	var wg sync.WaitGroup
	errs := make(chan error, parallel)
	for range parallel {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			_, err := f.repo.ReservePersonalFunding(t.Context(), f.command("0.25000000"))
			errs <- err
		}()
	}
	close(start)
	wg.Wait()
	close(errs)
	var accepted int
	for err := range errs {
		if err == nil {
			accepted++
		}
	}
	require.Equal(t, 4, accepted)
	f.balance(t, f.payer, "99.00000000")
	f.balance(t, f.member, "50.00000000")
}

func TestMomoBudgetReleasesSettlesReplaysAndResizes(t *testing.T) {
	ctx := t.Context()
	f := newMomoBudgetFixture(t, "10")
	first := f.command("7")
	a, err := f.repo.ReservePersonalFunding(ctx, first)
	require.NoError(t, err)
	second := f.command("3")
	b, err := f.repo.ReservePersonalFunding(ctx, second)
	require.NoError(t, err)
	duplicate, err := f.repo.ReservePersonalFunding(ctx, first)
	require.NoError(t, err)
	require.Equal(t, a.ID, duplicate.ID)
	require.Error(t, f.repo.ResizeFundingReservation(ctx, a.ID, f.payer, f.key, first.RequestID, false, "7.00000001"))
	require.NoError(t, f.repo.ReleasePersonalFunding(ctx, b.ID, f.payer))
	require.NoError(t, f.repo.ResizeFundingReservation(ctx, a.ID, f.payer, f.key, first.RequestID, false, "10"))
	require.NoError(t, f.repo.MarkPersonalFundingDispatched(ctx, a.ID, f.payer))
	_, err = f.repo.ReservePersonalFunding(ctx, f.command("0.01"))
	require.Error(t, err)
	billing := NewUsageBillingRepository(nil, integrationDB)
	cmd := &service.UsageBillingCommand{RequestID: first.RequestID, APIKeyID: f.key, UserID: f.payer, PayerUserID: f.payer, PersonalFundingReservationID: a.ID, FundingSource: first.Source, FundingCost: 6}
	result, err := billing.Apply(ctx, cmd)
	require.NoError(t, err)
	require.True(t, result.Applied)
	result, err = billing.Apply(ctx, cmd)
	require.NoError(t, err)
	require.False(t, result.Applied)
	f.balance(t, f.payer, "94.00000000")
	_, err = f.repo.ReservePersonalFunding(ctx, f.command("4.00000001"))
	require.Error(t, err)
	_, err = f.repo.ReservePersonalFunding(ctx, f.command("4"))
	require.NoError(t, err)
	f.balance(t, f.payer, "90.00000000")
	f.balance(t, f.member, "50.00000000")
}

func TestMomoBudgetUsesUTCReservationMonth(t *testing.T) {
	ctx := t.Context()
	f := newMomoBudgetFixture(t, "10")
	previous := f.command("8")
	prior, err := f.repo.ReservePersonalFunding(ctx, previous)
	require.NoError(t, err)
	var monthStart time.Time
	require.NoError(t, integrationDB.QueryRowContext(ctx, `SELECT date_trunc('month',NOW() AT TIME ZONE 'UTC') AT TIME ZONE 'UTC'`).Scan(&monthStart))
	_, err = integrationDB.ExecContext(ctx, `UPDATE personal_funding_reservations SET created_at=$2 WHERE id=$1`, prior.ID, monthStart.Add(-time.Microsecond))
	require.NoError(t, err)
	current := f.command("10")
	_, err = f.repo.ReservePersonalFunding(ctx, current)
	require.NoError(t, err)
	require.Error(t, f.repo.ResizeFundingReservation(ctx, prior.ID, f.payer, f.key, previous.RequestID, false, "10.00000001"))
	require.NoError(t, f.repo.ResizeFundingReservation(ctx, prior.ID, f.payer, f.key, previous.RequestID, false, "10"))
	require.NoError(t, f.repo.MarkPersonalFundingDispatched(ctx, prior.ID, f.payer))
	billing := NewUsageBillingRepository(nil, integrationDB)
	settled, err := billing.Apply(ctx, &service.UsageBillingCommand{RequestID: previous.RequestID, APIKeyID: f.key, UserID: f.payer, PayerUserID: f.payer, PersonalFundingReservationID: prior.ID, FundingSource: previous.Source, FundingCost: 1})
	require.NoError(t, err)
	require.Equal(t, "1.00000000", settled.FundingChargedAmount)
	_, err = f.repo.ReservePersonalFunding(ctx, f.command("0.01"))
	require.Error(t, err)
	f.balance(t, f.payer, "89.00000000")
}

func TestMomoBudgetRejectsDirectDebitAndChangedPayer(t *testing.T) {
	f := newMomoBudgetFixture(t, "1")
	billing := NewUsageBillingRepository(nil, integrationDB)
	for _, payer := range []int64{f.payer, f.member} {
		_, err := billing.Apply(t.Context(), &service.UsageBillingCommand{RequestID: uuid.NewString(), APIKeyID: f.key, UserID: f.payer, PayerUserID: payer, BalanceCost: 2})
		require.ErrorIs(t, err, service.ErrFundingUnavailable)
	}
	f.balance(t, f.payer, "100.00000000")
	f.balance(t, f.member, "50.00000000")
}
