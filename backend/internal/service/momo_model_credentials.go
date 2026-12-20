package service

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"fmt"
	"regexp"

	"github.com/Wei-Shaw/sub2api/internal/config"
	infraerrors "github.com/Wei-Shaw/sub2api/internal/pkg/errors"
)

const MomoModelKeyPrefix = "sk-momo-model-"

var ErrMomoModelUnavailable = infraerrors.ServiceUnavailable("MOMO_MODEL_UNAVAILABLE", "The configured MoMo chat model is unavailable to this workspace.")

var momoRequestModel = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._:/+-]{0,159}$`)

type MomoWorkspaceModelCredentials struct {
	workspaces MomoWorkspaceRepository
	devices    DesktopDeviceKeyRepository
	keys       *APIKeyService
	models     *DesktopModelService
	modelID    string
	signingKey []byte
}

func NewMomoWorkspaceModelCredentials(workspaces MomoWorkspaceRepository, devices DesktopDeviceKeyRepository, keys *APIKeyService, models *DesktopModelService, cfg *config.Config) *MomoWorkspaceModelCredentials {
	s := &MomoWorkspaceModelCredentials{workspaces: workspaces, devices: devices, keys: keys, models: models}
	if cfg != nil && cfg.Momo.ModelEnabled() {
		s.modelID = cfg.Momo.ModelID
		s.signingKey, _ = base64.RawURLEncoding.Strict().DecodeString(cfg.Momo.ModelSigningKey)
	}
	return s
}

// Versioned derivation lets the control plane recover a lost Fleet reply without storing a reusable plaintext key.
func momoModelSecret(signingKey []byte, modelID string, workspace MomoWorkspace, version int) string {
	mac := hmac.New(sha256.New, signingKey)
	_, _ = fmt.Fprintf(mac, "momo-model-v1\n%d\n%s\n%s\n%d\n%d", workspace.UserID, workspace.Slug, modelID, workspace.AccessVersion, version)
	return MomoModelKeyPrefix + base64.RawURLEncoding.EncodeToString(mac.Sum(nil))
}

func (s *MomoWorkspaceModelCredentials) ensure(ctx context.Context, workspace MomoWorkspace) (string, error) {
	for range 3 {
		row, err := s.devices.GetDeviceKey(ctx, workspace.UserID, workspace.Slug)
		if err != nil && !errors.Is(err, ErrDesktopDeviceKeyNotFound) {
			return "", err
		}
		version := 1
		var expected *int
		reauthorize := false
		if row != nil {
			if row.BillingPolicy != BillingPolicyBalanceOnly || !row.DesktopManaged {
				return "", ErrMomoWorkspaceDenied
			}
			existing := momoModelSecret(s.signingKey, s.modelID, workspace, row.DesktopKeyVersion)
			reauthorize = !row.IsActive() || row.DeletedAt != nil
			if !reauthorize && hmac.Equal([]byte(row.Key), []byte(HashDesktopDeviceSecret(existing))) {
				return existing, nil
			}
			expected = &row.DesktopKeyVersion
			version = *expected + 1
		}
		secret := momoModelSecret(s.signingKey, s.modelID, workspace, version)
		candidate := &APIKey{UserID: workspace.UserID, Key: HashDesktopDeviceSecret(secret), Name: "MoMo workspace", Status: StatusActive,
			DesktopManaged: true, DesktopApp: DesktopAppMoMo, DesktopCredentialType: DesktopCredentialTypeDevice, DesktopDeviceID: workspace.Slug,
			DesktopKeyVersion: version, KeyHashType: "sha256", BillingPolicy: BillingPolicyBalanceOnly}
		saved, changed, err := s.devices.EnsureDeviceKey(ctx, candidate, expected, expected != nil && !reauthorize, reauthorize)
		if errors.Is(err, ErrDesktopDeviceKeyVersion) || errors.Is(err, ErrDesktopDeviceKeyRevoked) {
			continue
		}
		if err != nil {
			return "", err
		}
		if saved == nil || saved.DesktopKeyVersion != version || !hmac.Equal([]byte(saved.Key), []byte(candidate.Key)) {
			continue
		}
		if changed && s.keys != nil {
			if row != nil {
				s.keys.InvalidateAuthCacheByStoredKey(ctx, row.Key, row.KeyHashType)
			}
			s.keys.InvalidateAuthCacheByStoredKey(ctx, saved.Key, saved.KeyHashType)
		}
		return secret, nil
	}
	return "", ErrMomoWorkspaceState
}

func (s *MomoWorkspaceModelCredentials) ForWorkspace(ctx context.Context, userID int64, slug string) (*MomoFleetModel, error) {
	if s == nil || s.models == nil || len(s.signingKey) != sha256.Size || s.modelID == "" {
		return nil, ErrMomoWorkspaceDisabled
	}
	workspace, err := s.workspaces.Get(ctx, userID)
	if err != nil {
		return nil, err
	}
	if workspace.Slug != slug || !workspace.Admitted {
		return nil, ErrMomoWorkspaceDenied
	}
	entries, err := s.models.buildRequestProjection(WithDesktopBillingPolicy(ctx, BillingPolicyBalanceOnly), userID, s.modelID)
	if err != nil {
		return nil, err
	}
	for _, entry := range entries {
		m := entry.Model
		if m.ID == s.modelID && m.State == "available" && m.APIMode == "chat_completions" && momoRequestModel.MatchString(m.Model) {
			secret, err := s.ensure(ctx, *workspace)
			if err != nil {
				return nil, err
			}
			return &MomoFleetModel{ID: m.ID, Name: m.Model, Key: secret}, nil
		}
	}
	return nil, ErrMomoModelUnavailable
}

func (s *MomoWorkspaceModelCredentials) check(ctx context.Context, key *APIKey, workspace MomoWorkspace) error {
	if !workspace.accessible() || key.UserID != workspace.UserID || key.DesktopDeviceID != workspace.Slug ||
		!key.DesktopManaged || key.BillingPolicy != BillingPolicyBalanceOnly || key.DesktopCredentialType != DesktopCredentialTypeDevice ||
		!hmac.Equal([]byte(key.Key), []byte(momoModelSecret(s.signingKey, s.modelID, workspace, key.DesktopKeyVersion))) {
		return ErrMomoWorkspaceDenied
	}
	// Device cache invalidation is asynchronous. Check the current hash and status before dispatch.
	row, err := s.devices.GetDeviceKey(ctx, key.UserID, workspace.Slug)
	if errors.Is(err, ErrDesktopDeviceKeyNotFound) {
		return ErrMomoWorkspaceDenied
	}
	if err != nil {
		return ErrServiceUnavailable
	}
	if row.ID != key.ID || row.DesktopKeyVersion != key.DesktopKeyVersion || !row.IsActive() || row.DeletedAt != nil ||
		!hmac.Equal([]byte(row.Key), []byte(HashDesktopDeviceSecret(key.Key))) {
		return ErrMomoWorkspaceDenied
	}
	return nil
}

func IsMomoWorkspaceModelKey(key *APIKey) bool {
	return key != nil && key.DesktopCredentialType == DesktopCredentialTypeDevice && momoSlug.MatchString(key.DesktopDeviceID)
}

func (s *MomoWorkspaceService) AuthorizeMomoModel(ctx context.Context, key *APIKey, modelID string) error {
	if !s.available() {
		return ErrMomoWorkspaceDisabled
	}
	models, ok := s.models.(*MomoWorkspaceModelCredentials)
	if !ok || len(models.signingKey) != sha256.Size || modelID != models.modelID || !IsMomoWorkspaceModelKey(key) {
		return ErrMomoWorkspaceDenied
	}
	workspace, err := s.repo.Get(ctx, key.UserID)
	if errors.Is(err, ErrMomoWorkspaceNotFound) {
		return ErrMomoWorkspaceDenied
	}
	if err != nil {
		return ErrServiceUnavailable
	}
	if err := models.check(ctx, key, *workspace); err != nil {
		return err
	}
	owner, err := models.keys.userRepo.GetByID(ctx, key.UserID)
	if errors.Is(err, ErrUserNotFound) || (err == nil && !owner.IsActive()) {
		return ErrMomoWorkspaceDenied
	}
	if err != nil {
		return ErrServiceUnavailable
	}
	_, err = s.activeHosting(ctx, key.UserID)
	return err
}
