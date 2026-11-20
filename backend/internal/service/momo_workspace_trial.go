package service

import (
	"context"
	"time"

	infraerrors "github.com/Wei-Shaw/sub2api/internal/pkg/errors"
)

var ErrMomoTrialUnavailable = infraerrors.Conflict("MOMO_TRIAL_UNAVAILABLE", "A MoMo hosting trial is not available for this account.")

type MomoWorkspaceTrial struct {
	Days      int        `json:"days"`
	ExpiresAt *time.Time `json:"expires_at,omitempty"`
}

func (w MomoWorkspace) trial() *MomoWorkspaceTrial {
	if w.TrialDays == 0 {
		return nil
	}
	trial := &MomoWorkspaceTrial{Days: w.TrialDays}
	if w.TrialStartedAt != nil {
		end := w.TrialStartedAt.Add(time.Duration(w.TrialDays) * 24 * time.Hour)
		trial.ExpiresAt = &end
	}
	return trial
}

func (w MomoWorkspace) trialEntitlement(now time.Time) *MomoHostingEntitlement {
	trial := w.trial()
	if trial == nil {
		return nil
	}
	if trial.ExpiresAt == nil {
		return &MomoHostingEntitlement{State: MomoHostingPendingActivation, PendingDays: trial.Days}
	}
	state := MomoHostingExpired
	if trial.ExpiresAt.After(now) {
		state = MomoHostingActive
	}
	return &MomoHostingEntitlement{State: state, StartsAt: w.TrialStartedAt, ExpiresAt: trial.ExpiresAt}
}

func (s *MomoWorkspaceService) hostingForWorkspace(ctx context.Context, row *MomoWorkspace) (*MomoHostingEntitlement, *MomoWorkspaceTrial, error) {
	paid, err := s.hosting.GetMomoHostingEntitlement(ctx, row.UserID)
	if err != nil || paid != nil {
		return paid, nil, err
	}
	return row.trialEntitlement(time.Now()), row.trial(), nil
}

func (s *MomoWorkspaceService) GrantTrial(ctx context.Context, userID int64) (*MomoWorkspaceView, error) {
	if !s.available() {
		return nil, ErrMomoWorkspaceDisabled
	}
	if s.trialDays == 0 {
		return nil, ErrMomoTrialUnavailable
	}
	return s.grant(ctx, userID, s.trialDays)
}
