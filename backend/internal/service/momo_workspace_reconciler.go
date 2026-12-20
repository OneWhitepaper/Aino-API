package service

import (
	"context"
	"errors"
	"log/slog"
	"sync"
	"time"
)

const (
	momoWorkspaceReconcileInterval = 30 * time.Second
	momoWorkspaceReconcileBatch    = 4
	momoWorkspaceReconcileRetry    = 2 * time.Minute
)

type MomoWorkspaceReconcileClaim struct {
	UserID  int64
	Version int64
}

type momoWorkspaceReconcileRepo interface {
	ClaimMomoWorkspaceReconcile(context.Context, int) ([]MomoWorkspaceReconcileClaim, error)
	FinishMomoWorkspaceReconcile(context.Context, MomoWorkspaceReconcileClaim, *time.Time) error
}

type MomoWorkspaceReconciler struct {
	workspaces *MomoWorkspaceService
	repo       momoWorkspaceReconcileRepo
	cancel     context.CancelFunc
	done       chan struct{}
}

func NewMomoWorkspaceReconciler(workspaces *MomoWorkspaceService) *MomoWorkspaceReconciler {
	job := &MomoWorkspaceReconciler{workspaces: workspaces}
	if workspaces != nil {
		job.repo, _ = workspaces.repo.(momoWorkspaceReconcileRepo)
	}
	return job
}

func (job *MomoWorkspaceReconciler) Start() {
	if job == nil || !job.workspaces.available() || job.repo == nil || job.cancel != nil {
		return
	}
	ctx, cancel := context.WithCancel(context.Background())
	job.cancel = cancel
	job.done = make(chan struct{})
	go func() {
		defer close(job.done)
		ticker := time.NewTicker(momoWorkspaceReconcileInterval)
		defer ticker.Stop()
		for {
			if err := job.RunOnce(ctx); err != nil && ctx.Err() == nil {
				slog.Warn("MoMo workspace reconciliation failed", "error", err)
			}
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
			}
		}
	}()
}

func (job *MomoWorkspaceReconciler) Stop() {
	if job == nil || job.cancel == nil {
		return
	}
	job.cancel()
	<-job.done
}

func (job *MomoWorkspaceReconciler) RunOnce(ctx context.Context) error {
	if job == nil || job.repo == nil || !job.workspaces.available() {
		return nil
	}
	claimCtx, cancelClaim := context.WithTimeout(ctx, 5*time.Second)
	claims, err := job.repo.ClaimMomoWorkspaceReconcile(claimCtx, momoWorkspaceReconcileBatch)
	cancelClaim()
	if err != nil {
		return err
	}
	var wg sync.WaitGroup
	for _, claim := range claims {
		wg.Go(func() {
			wake, err := job.workspaces.reconcile(ctx, claim.UserID)
			if err != nil && ctx.Err() == nil {
				if !errors.Is(err, ErrMomoWorkspaceBusy) && !errors.Is(err, ErrMomoWorkspaceState) && !errors.Is(err, ErrMomoHostingRequired) && !errors.Is(err, ErrMomoFleetCapacity) {
					slog.Warn("MoMo workspace reconciliation deferred", "account_id", claim.UserID, "error", err)
				}
				wake = momoWorkspaceWakeAfter(momoWorkspaceReconcileRetry)
			}
			finish, cancelFinish := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
			defer cancelFinish()
			if ctx.Err() != nil {
				wake = momoWorkspaceWakeAfter(0)
			}
			if err := job.repo.FinishMomoWorkspaceReconcile(finish, claim, wake); err != nil && ctx.Err() == nil {
				slog.Warn("MoMo workspace reconciliation could not record next check", "account_id", claim.UserID, "error", err)
			}
		})
	}
	wg.Wait()
	return nil
}

func momoWorkspaceWakeAfter(delay time.Duration) *time.Time {
	at := time.Now().Add(delay)
	return &at
}

func momoHostingCanStart(hosting *MomoHostingEntitlement) bool {
	if hosting == nil {
		return false
	}
	return hosting.State == MomoHostingPendingActivation || hosting.State == MomoHostingActive && hosting.ExpiresAt != nil && hosting.ExpiresAt.After(time.Now())
}

func (s *MomoWorkspaceService) reconcile(ctx context.Context, userID int64) (*time.Time, error) {
	var wake *time.Time
	err := s.withFleetOperation(ctx, userID, func(ctx context.Context) error {
		row, err := s.repo.Get(ctx, userID)
		if errors.Is(err, ErrMomoWorkspaceNotFound) {
			return nil
		}
		if err != nil {
			return err
		}
		if !row.Admitted || row.DesiredSuspended {
			return s.stopReconciledWorkspace(ctx, row, false)
		}
		hosting, _, err := s.hostingForWorkspace(ctx, row)
		if err != nil {
			return ErrServiceUnavailable
		}
		if !momoHostingCanStart(hosting) {
			return s.stopReconciledWorkspace(ctx, row, true)
		}
		view, err := s.operateFleet(ctx, row, "ensure")
		if err != nil {
			return err
		}
		if view.Workspace.Status == MomoWorkspaceSuspended && !view.Workspace.BillingSuspended {
			wake = hosting.ExpiresAt
			return nil
		}
		if view.Workspace.Status != MomoWorkspaceRunning || view.Workspace.URL == "" {
			wake = momoWorkspaceWakeAfter(momoWorkspaceReconcileInterval)
			return nil
		}
		hosting, _, err = s.hostingForWorkspace(ctx, view.Workspace)
		if err != nil {
			return ErrServiceUnavailable
		}
		if hosting != nil && hosting.State == MomoHostingActive {
			wake = hosting.ExpiresAt
		} else {
			wake = momoWorkspaceWakeAfter(0)
		}
		return nil
	})
	return wake, err
}

func (s *MomoWorkspaceService) stopReconciledWorkspace(ctx context.Context, row *MomoWorkspace, billing bool) error {
	if row.Status == MomoWorkspaceUnopened {
		return nil
	}
	if row.Status == MomoWorkspaceSuspended {
		if !billing || row.BillingSuspended {
			return nil
		}
		_, err := s.saveFleetStatus(ctx, row, row.Status, false, true, true)
		return err
	}
	if billing {
		if _, err := s.saveFleetStatus(ctx, row, row.Status, false, true, true); err != nil {
			return err
		}
		marked := *row
		marked.BillingSuspended = true
		row = &marked
	}
	placed, err := s.fleetPlacement(ctx, row)
	if err != nil {
		return s.recordFleetPlacementFailure(ctx, row, err)
	}
	row = placed
	fleet, err := s.fleet.Operate(ctx, row, "suspend", nil)
	if errors.Is(err, ErrMomoWorkspaceNotFound) {
		_, err = s.saveFleetStatus(ctx, row, MomoWorkspaceUnopened, false, true, false)
		return err
	}
	if err != nil || !s.validReply(row, fleet) || fleet.Status != MomoWorkspaceSuspended {
		return s.recordFleetFailure(ctx, row, row.Status, momoFleetFailureUnavailable, ErrMomoFleetUnavailable)
	}
	_, err = s.saveFleetStatus(ctx, row, fleet.Status, false, fleet.Reused, row.BillingSuspended || billing)
	return err
}
