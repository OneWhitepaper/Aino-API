package service

import (
	"context"
	"errors"
	"regexp"
	"strconv"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/config"
	infraerrors "github.com/Wei-Shaw/sub2api/internal/pkg/errors"
)

const (
	MomoWorkspaceUnopened  = "unopened"
	MomoWorkspaceStarting  = "provisioning"
	MomoWorkspaceRunning   = "running"
	MomoWorkspaceSuspended = "suspended"
	MomoWorkspaceError     = "error"
)

const momoFleetDeadline = 90 * time.Second

const (
	momoFleetFailureCapacity    = "capacity"
	momoFleetFailureModel       = "model"
	momoFleetFailureUnavailable = "unavailable"
)

var (
	ErrMomoWorkspaceDisabled = infraerrors.NotFound("MOMO_WORKSPACE_DISABLED", "MoMo bot is not enabled.")
	ErrMomoWorkspaceNotFound = infraerrors.NotFound("MOMO_WORKSPACE_NOT_FOUND", "MoMo workspace was not found.")
	ErrMomoWorkspaceDenied   = infraerrors.Forbidden("MOMO_WORKSPACE_ACCESS_DENIED", "MoMo workspace access is unavailable for this account.")
	ErrMomoHostingRequired   = infraerrors.Forbidden("MOMO_HOSTING_REQUIRED", "An active MoMo hosting term is required.")
	ErrMomoFleetCapacity     = infraerrors.ServiceUnavailable("MOMO_FLEET_CAPACITY", "MoMo hosting is waiting for workspace capacity.")
	ErrMomoFleetUnavailable  = infraerrors.ServiceUnavailable("MOMO_FLEET_UNAVAILABLE", "MoMo workspace is temporarily unavailable. Try again or contact support.")
	ErrMomoWorkspaceBusy     = infraerrors.Conflict("MOMO_WORKSPACE_BUSY", "Another workspace operation is in progress. Check again in a moment.")
	ErrMomoWorkspaceState    = infraerrors.Conflict("MOMO_WORKSPACE_STATE", "This workspace cannot perform that operation in its current state.")
	momoSlug                 = regexp.MustCompile(`^m-[0-9a-f]{24}$`)
)

type MomoWorkspace struct {
	UserID               int64      `json:"-"`
	Slug                 string     `json:"slug"`
	URL                  string     `json:"url,omitempty"`
	Status               string     `json:"status"`
	Admitted             bool       `json:"-"`
	DesiredSuspended     bool       `json:"-"`
	BillingSuspended     bool       `json:"billing_suspended,omitempty"`
	AccessVersion        int64      `json:"-"`
	ControlVersion       int64      `json:"-"`
	UpdatedAt            time.Time  `json:"updated_at"`
	TrialDays            int        `json:"-"`
	TrialStartedAt       *time.Time `json:"-"`
	FleetHostID          string     `json:"-"`
	FleetOrigin          string     `json:"-"`
	FleetWorkspaceDomain string     `json:"-"`
	FleetFailure         string     `json:"-"`
}

func (w MomoWorkspace) accessible() bool {
	return w.Admitted && !w.DesiredSuspended && !w.BillingSuspended && w.Status == MomoWorkspaceRunning
}

type MomoWorkspaceView struct {
	Workspace *MomoWorkspace `json:"workspace"`
	Reused    bool           `json:"reused"`
}

type MomoWorkspaceConfigView struct {
	Enabled            bool                    `json:"enabled"`
	Workspace          *MomoWorkspace          `json:"workspace,omitempty"`
	Hosting            *MomoHostingEntitlement `json:"hosting,omitempty"`
	Trial              *MomoWorkspaceTrial     `json:"trial,omitempty"`
	WaitingForCapacity bool                    `json:"waiting_for_capacity,omitempty"`
}

type MomoWorkspaceAccount interface {
	Get(context.Context) (*MomoWorkspace, error)
	Grant(context.Context, string) (*MomoWorkspace, error)
	GrantTrial(context.Context, int) (*MomoWorkspace, error)
	StartTrial(context.Context) error
	SetStatus(context.Context, string) error
	SetFleetFailure(context.Context, string) error
	BeginControl(context.Context, string) (*MomoWorkspace, error)
	ClearSuspension(context.Context) error
	SetBillingSuspended(context.Context, bool) error
	AssignFleet(context.Context, *MomoWorkspace, []MomoFleetCandidate) (*MomoWorkspace, error)
}

type MomoWorkspaceRepository interface {
	Get(context.Context, int64) (*MomoWorkspace, error)
	WithAccount(context.Context, int64, func(MomoWorkspaceAccount) error) error
}

type MomoWorkspaceAdminView struct {
	Enabled          bool                `json:"enabled"`
	Slug             string              `json:"slug,omitempty"`
	Status           string              `json:"status,omitempty"`
	Admitted         bool                `json:"admitted"`
	DesiredSuspended bool                `json:"desired_suspended"`
	BillingSuspended bool                `json:"billing_suspended"`
	Trial            *MomoWorkspaceTrial `json:"trial,omitempty"`
	TrialOfferDays   int                 `json:"trial_offer_days,omitempty"`
	FleetHostID      string              `json:"fleet_host_id,omitempty"`
	FleetFailure     string              `json:"fleet_failure,omitempty"`
}

type MomoFleetWorkspace struct {
	Slug   string `json:"slug"`
	URL    string `json:"url"`
	Status string `json:"status"`
	Reused bool   `json:"-"`
}

type MomoFleetModel struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	Key  string `json:"key"`
}

type momoHostingAccess interface {
	GetMomoHostingEntitlement(context.Context, int64) (*MomoHostingEntitlement, error)
	MarkMomoHostingReady(context.Context, int64, ...int64) (*MomoHostingEntitlement, error)
}

type momoWorkspaceModels interface {
	ForWorkspace(context.Context, int64, string) (*MomoFleetModel, error)
}

type MomoWorkspaceService struct {
	repo      MomoWorkspaceRepository
	fleet     *MomoFleetClient
	hosting   momoHostingAccess
	models    momoWorkspaceModels
	locks     LeaderLockCache
	trialDays int
}

func NewMomoWorkspaceService(repo MomoWorkspaceRepository, fleet *MomoFleetClient, hosting *PaymentService, models *MomoWorkspaceModelCredentials, locks LeaderLockCache, cfg *config.Config) *MomoWorkspaceService {
	if cfg == nil || !cfg.Momo.Enabled() {
		return &MomoWorkspaceService{}
	}
	s := &MomoWorkspaceService{repo: repo, fleet: fleet, hosting: hosting, locks: locks, trialDays: cfg.Momo.TrialDays}
	if models != nil {
		s.models = models
	}
	return s
}

func (s *MomoWorkspaceService) available() bool {
	return s != nil && s.repo != nil && s.fleet != nil && len(s.fleet.pool) > 0 && s.hosting != nil && s.locks != nil
}

func (s *MomoWorkspaceService) workspaceURLFor(slug, hostID, workspaceDomain string) string {
	if s.fleet == nil || !momoSlug.MatchString(slug) {
		return ""
	}
	host, ok := s.fleet.hosts[hostID]
	if !ok || host.WorkspaceDomain == "" || (workspaceDomain != host.WorkspaceDomain && (workspaceDomain != "" || hostID != config.MomoLegacyFleetHostID)) {
		return ""
	}
	return "https://" + slug + "." + host.WorkspaceDomain
}

func (s *MomoWorkspaceService) view(row *MomoWorkspace, reused bool) *MomoWorkspaceView {
	copy := *row
	if copy.DesiredSuspended || (!copy.Admitted && copy.Status != MomoWorkspaceUnopened) {
		copy.Status = MomoWorkspaceSuspended
		copy.BillingSuspended = false
	}
	if copy.Status == MomoWorkspaceRunning && !copy.BillingSuspended {
		copy.URL = s.workspaceURLFor(copy.Slug, copy.FleetHostID, copy.FleetWorkspaceDomain)
	}
	return &MomoWorkspaceView{Workspace: &copy, Reused: reused}
}

func (s *MomoWorkspaceService) CustomerConfig(ctx context.Context, userID int64) (*MomoWorkspaceConfigView, error) {
	if !s.available() {
		return &MomoWorkspaceConfigView{}, nil
	}
	row, err := s.repo.Get(ctx, userID)
	if errors.Is(err, ErrMomoWorkspaceNotFound) || (err == nil && !row.Admitted) {
		return &MomoWorkspaceConfigView{}, nil
	}
	if err != nil {
		return nil, err
	}
	hosting, trial, err := s.hostingForWorkspace(ctx, row)
	if err != nil {
		return nil, err
	}
	workspace := s.view(row, true).Workspace
	if hosting == nil || hosting.State != MomoHostingActive {
		workspace.URL = ""
	}
	return &MomoWorkspaceConfigView{Enabled: true, Workspace: workspace, Hosting: hosting, Trial: trial,
		WaitingForCapacity: !row.DesiredSuspended && row.FleetFailure == momoFleetFailureCapacity && momoHostingCanStart(hosting)}, nil
}

func (s *MomoWorkspaceService) AdminConfig(ctx context.Context, userID int64) (*MomoWorkspaceAdminView, error) {
	view := &MomoWorkspaceAdminView{Enabled: s.available()}
	if !view.Enabled {
		return view, nil
	}
	row, err := s.repo.Get(ctx, userID)
	if errors.Is(err, ErrMomoWorkspaceNotFound) {
		view.TrialOfferDays = s.trialDays
		return view, nil
	}
	if err != nil {
		return nil, err
	}
	view.Slug, view.Status = row.Slug, row.Status
	view.Admitted, view.DesiredSuspended, view.BillingSuspended = row.Admitted, row.DesiredSuspended, row.BillingSuspended
	view.FleetHostID, view.FleetFailure = row.FleetHostID, row.FleetFailure
	if s.trialDays > 0 || row.TrialDays > 0 {
		paid, err := s.hosting.GetMomoHostingEntitlement(ctx, userID)
		if err != nil {
			return nil, err
		}
		if paid == nil {
			view.Trial = row.trial()
			if view.Trial == nil && !row.DesiredSuspended {
				view.TrialOfferDays = s.trialDays
			}
		}
	}
	return view, nil
}

func (s *MomoWorkspaceService) activeHosting(ctx context.Context, userID int64) (*MomoHostingEntitlement, error) {
	row, err := s.repo.Get(ctx, userID)
	if errors.Is(err, ErrMomoWorkspaceNotFound) {
		return nil, ErrMomoHostingRequired
	}
	if err != nil {
		return nil, ErrServiceUnavailable
	}
	hosting, _, err := s.hostingForWorkspace(ctx, row)
	if err != nil {
		return nil, ErrServiceUnavailable
	}
	if hosting == nil || hosting.State != MomoHostingActive || hosting.ExpiresAt == nil || !hosting.ExpiresAt.After(time.Now()) {
		return nil, ErrMomoHostingRequired
	}
	return hosting, nil
}

func (s *MomoWorkspaceService) CheckHostingAccess(ctx context.Context, userID int64) error {
	if !s.available() {
		return ErrMomoWorkspaceDisabled
	}
	row, err := s.repo.Get(ctx, userID)
	if errors.Is(err, ErrMomoWorkspaceNotFound) || (err == nil && !row.accessible()) {
		return ErrMomoWorkspaceDenied
	}
	if err != nil {
		return ErrServiceUnavailable
	}
	_, err = s.activeHosting(ctx, userID)
	return err
}

func (s *MomoWorkspaceService) Grant(ctx context.Context, userID int64) (*MomoWorkspaceView, error) {
	return s.grant(ctx, userID, 0)
}

func (s *MomoWorkspaceService) grant(ctx context.Context, userID int64, trialDays int) (*MomoWorkspaceView, error) {
	if !s.available() {
		return nil, ErrMomoWorkspaceDisabled
	}
	slug, err := randomHexString(12)
	if err != nil {
		return nil, ErrServiceUnavailable
	}
	var row *MomoWorkspace
	if err := s.repo.WithAccount(ctx, userID, func(account MomoWorkspaceAccount) error {
		var err error
		row, err = account.Grant(ctx, "m-"+slug)
		if err == nil && trialDays > 0 {
			row, err = account.GrantTrial(ctx, trialDays)
		}
		return err
	}); err != nil {
		return nil, err
	}
	return s.view(row, true), nil
}

func (s *MomoWorkspaceService) MakeReady(ctx context.Context, userID int64) (*MomoWorkspaceView, error) {
	view, err := s.control(ctx, userID, "ensure")
	if errors.Is(err, ErrMomoWorkspaceNotFound) {
		return nil, ErrMomoWorkspaceDenied
	}
	return view, err
}

func (s *MomoWorkspaceService) AdminOperate(ctx context.Context, userID int64, action string) (*MomoWorkspaceView, error) {
	switch action {
	case "status", "suspend", "resume", "revoke":
		return s.control(ctx, userID, action)
	default:
		return nil, ErrMomoWorkspaceState
	}
}

func (s *MomoWorkspaceService) control(ctx context.Context, userID int64, action string) (*MomoWorkspaceView, error) {
	if !s.available() {
		return nil, ErrMomoWorkspaceDisabled
	}
	var intent *MomoWorkspace
	if action == "suspend" || action == "revoke" || action == "resume" {
		if err := s.repo.WithAccount(ctx, userID, func(account MomoWorkspaceAccount) error {
			var err error
			intent, err = account.BeginControl(ctx, action)
			return err
		}); err != nil {
			return nil, err
		}
	}
	var view *MomoWorkspaceView
	err := s.withFleetOperation(ctx, userID, func(ctx context.Context) error {
		row, err := s.repo.Get(ctx, userID)
		if err != nil {
			return err
		}
		if intent != nil && intent.ControlVersion != row.ControlVersion {
			return ErrMomoWorkspaceState
		}
		view, err = s.operateFleet(ctx, row, action)
		return err
	})
	if err != nil {
		return nil, err
	}
	return view, nil
}

func (s *MomoWorkspaceService) operateFleet(ctx context.Context, row *MomoWorkspace, action string) (*MomoWorkspaceView, error) {
	userID := row.UserID
	var err error
	op := action
	if action == "ensure" || action == "resume" {
		if !row.Admitted {
			return nil, ErrMomoWorkspaceDenied
		}
		if action == "ensure" && row.DesiredSuspended {
			return s.view(row, true), nil
		}
		if action == "resume" && row.Status == MomoWorkspaceUnopened {
			return s.saveFleetStatus(ctx, row, MomoWorkspaceUnopened, true, true, false)
		}
		hosting, _, err := s.hostingForWorkspace(ctx, row)
		if err != nil {
			return nil, ErrServiceUnavailable
		}
		if !momoHostingCanStart(hosting) {
			if action == "resume" {
				if err := s.stopReconciledWorkspace(ctx, row, true); err != nil {
					return nil, err
				}
				current, err := s.repo.Get(ctx, userID)
				if err != nil {
					return nil, err
				}
				return s.saveFleetStatus(ctx, row, current.Status, true, true, current.BillingSuspended)
			}
			return nil, ErrMomoHostingRequired
		}
		if action == "ensure" && row.Status != MomoWorkspaceUnopened && row.BillingSuspended {
			op = "resume"
		}
	} else if row.Status == MomoWorkspaceUnopened {
		return s.view(row, true), nil
	}
	if action == "revoke" {
		op = "suspend"
	}
	placed, err := s.fleetPlacement(ctx, row)
	if err != nil {
		return nil, s.recordFleetPlacementFailure(ctx, row, err)
	}
	row = placed
	var model *MomoFleetModel
	if op == "ensure" || op == "resume" {
		if s.models != nil {
			model, err = s.models.ForWorkspace(ctx, userID, row.Slug)
			if err != nil {
				return nil, s.recordFleetFailure(ctx, row, row.Status, momoFleetFailureModel, err)
			}
		}
	}
	if (op == "ensure" || op == "resume") && row.Status != MomoWorkspaceRunning {
		if _, err := s.saveFleetStatus(ctx, row, MomoWorkspaceStarting, false, true, row.BillingSuspended); err != nil {
			return nil, err
		}
	}
	fleet, err := s.fleet.Operate(ctx, row, op, model)
	if errors.Is(err, ErrMomoWorkspaceNotFound) && action == "ensure" && op == "resume" {
		fresh, err := s.saveFleetStatus(ctx, row, MomoWorkspaceUnopened, false, true, false)
		if err != nil {
			return nil, err
		}
		return s.operateFleet(ctx, fresh.Workspace, action)
	}
	if errors.Is(err, ErrMomoWorkspaceNotFound) && op != "ensure" {
		return s.saveFleetStatus(ctx, row, MomoWorkspaceUnopened, action == "resume", true, false)
	}
	if err != nil || !s.validReply(row, fleet) || op == "suspend" && fleet.Status != MomoWorkspaceSuspended {
		status := row.Status
		if op == "ensure" || (op == "status" && row.Status == MomoWorkspaceRunning) {
			status = MomoWorkspaceError
		} else if op == "resume" && row.Status != MomoWorkspaceRunning {
			status = MomoWorkspaceStarting
		}
		return nil, s.recordFleetFailure(ctx, row, status, momoFleetFailureUnavailable, ErrMomoFleetUnavailable)
	}
	running := fleet.Status == MomoWorkspaceRunning && (action == "ensure" || action == "resume")
	startTrial := false
	if running {
		hosting, err := s.hosting.MarkMomoHostingReady(ctx, userID, row.ControlVersion)
		if errors.Is(err, ErrMomoWorkspaceState) {
			return nil, err
		}
		if err != nil {
			return nil, ErrServiceUnavailable
		}
		startTrial = hosting == nil && momoHostingCanStart(row.trialEntitlement(time.Now()))
		if !startTrial && (hosting == nil || hosting.State != MomoHostingActive) {
			return nil, ErrMomoHostingRequired
		}
	}
	return s.recordFleetResult(ctx, row, momoFleetResult{
		status: fleet.Status, resume: action == "resume" && running, reused: fleet.Reused,
		billingSuspended: row.BillingSuspended && !running, startTrial: startTrial,
	})
}

func (s *MomoWorkspaceService) withFleetOperation(ctx context.Context, userID int64, operation func(context.Context) error) error {
	wait, cancelWait := context.WithTimeout(ctx, 5*time.Second)
	defer cancelWait()
	owner, err := randomHexString(16)
	if err != nil {
		return ErrServiceUnavailable
	}
	key := "momo-workspace-fleet:" + strconv.FormatInt(userID, 10)
	ticker := time.NewTicker(125 * time.Millisecond)
	defer ticker.Stop()
	for {
		acquired, err := s.locks.TryAcquireLeaderLock(wait, key, owner, 2*time.Minute)
		if err != nil {
			return ErrServiceUnavailable
		}
		if acquired {
			break
		}
		select {
		case <-wait.Done():
			return ErrMomoWorkspaceBusy
		case <-ticker.C:
		}
	}
	defer func() {
		ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		defer cancel()
		_ = s.locks.ReleaseLeaderLock(ctx, key, owner)
	}()
	bounded, cancel := context.WithTimeout(ctx, momoFleetDeadline+10*time.Second)
	defer cancel()
	return operation(bounded)
}

type momoFleetResult struct {
	status           string
	resume           bool
	reused           bool
	billingSuspended bool
	startTrial       bool
	failure          string
}

func (s *MomoWorkspaceService) saveFleetStatus(ctx context.Context, before *MomoWorkspace, status string, resume, reused, billingSuspended bool) (*MomoWorkspaceView, error) {
	return s.recordFleetResult(ctx, before, momoFleetResult{status: status, resume: resume, reused: reused, billingSuspended: billingSuspended})
}

func (s *MomoWorkspaceService) recordFleetPlacementFailure(ctx context.Context, row *MomoWorkspace, err error) error {
	switch {
	case errors.Is(err, ErrMomoFleetCapacity):
		return s.recordFleetFailure(ctx, row, row.Status, momoFleetFailureCapacity, err)
	case errors.Is(err, ErrMomoFleetUnavailable):
		return s.recordFleetFailure(ctx, row, row.Status, momoFleetFailureUnavailable, err)
	default:
		return err
	}
}

func (s *MomoWorkspaceService) recordFleetFailure(ctx context.Context, row *MomoWorkspace, status, failure string, cause error) error {
	if _, err := s.recordFleetResult(ctx, row, momoFleetResult{status: status, billingSuspended: row.BillingSuspended, failure: failure}); err != nil {
		return err
	}
	return cause
}

func (s *MomoWorkspaceService) recordFleetResult(ctx context.Context, before *MomoWorkspace, result momoFleetResult) (*MomoWorkspaceView, error) {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()
	var after *MomoWorkspace
	err := s.repo.WithAccount(ctx, before.UserID, func(account MomoWorkspaceAccount) error {
		row, err := account.Get(ctx)
		if err != nil {
			return err
		}
		if row.ControlVersion != before.ControlVersion {
			return ErrMomoWorkspaceState
		}
		if err := account.SetStatus(ctx, result.status); err != nil {
			return err
		}
		if err := account.SetFleetFailure(ctx, result.failure); err != nil {
			return err
		}
		if err := account.SetBillingSuspended(ctx, result.billingSuspended); err != nil {
			return err
		}
		if result.resume {
			if err := account.ClearSuspension(ctx); err != nil {
				return err
			}
		}
		if result.startTrial {
			if err := account.StartTrial(ctx); err != nil {
				return err
			}
		}
		after, err = account.Get(ctx)
		return err
	})
	if err != nil {
		return nil, err
	}
	return s.view(after, result.reused), nil
}

func (s *MomoWorkspaceService) fleetPlacement(ctx context.Context, row *MomoWorkspace) (*MomoWorkspace, error) {
	if row.FleetOrigin != "" {
		return row, nil
	}
	var assigned *MomoWorkspace
	err := s.repo.WithAccount(ctx, row.UserID, func(account MomoWorkspaceAccount) error {
		var err error
		assigned, err = account.AssignFleet(ctx, row, s.fleet.pool)
		return err
	})
	return assigned, err
}

func (s *MomoWorkspaceService) validReply(row *MomoWorkspace, reply MomoFleetWorkspace) bool {
	expected := s.workspaceURLFor(row.Slug, row.FleetHostID, row.FleetWorkspaceDomain)
	if expected == "" || reply.Slug != row.Slug || reply.URL != expected {
		return false
	}
	switch reply.Status {
	case MomoWorkspaceStarting, MomoWorkspaceRunning, MomoWorkspaceSuspended, MomoWorkspaceError:
		return true
	}
	return false
}
