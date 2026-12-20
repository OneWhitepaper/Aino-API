package service

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"net/url"
	"regexp"
	"strconv"
	"time"

	infraerrors "github.com/Wei-Shaw/sub2api/internal/pkg/errors"
)

var (
	ErrMomoSessionInvalid = infraerrors.Unauthorized("MOMO_SESSION_INVALID", "MoMo authorization is invalid or expired.")
	momoVerifier          = regexp.MustCompile(`^[A-Za-z0-9._~-]{43,128}$`)
)

type MomoSessionBinding struct {
	UserID                 int64
	ActorUserID            int64
	ActorMembershipVersion int64
	AccessVersion          int64
	TokenVersion           int64
	Family                 string
	ExpiresAt              time.Time
}

func (b MomoSessionBinding) Actor() int64 {
	if b.ActorUserID > 0 {
		return b.ActorUserID
	}
	return b.UserID
}

type MomoSessionCode struct {
	MomoSessionBinding
	Hash      string
	Challenge string
}

type MomoSessionRepository interface {
	ResolveMomoSessionWorkspace(context.Context, int64, string) (int64, int64, error)
	SaveMomoCode(context.Context, string, MomoSessionCode) error
	ReadMomoCode(context.Context, string, string, string) (*MomoSessionCode, error)
	ConsumeMomoCode(context.Context, string, MomoSessionCode, string, time.Time) error
	ReadMomoSession(context.Context, string, string) (*MomoSessionBinding, error)
}

type MomoSessionExchange struct {
	AccountID string `json:"account_id"`
	Session   string `json:"session"`
	ExpiresAt int64  `json:"expires_at"`
}

type MomoSessionIdentity struct {
	UserID int64
}

type MomoSessionService struct {
	repo       MomoSessionRepository
	workspaces *MomoWorkspaceService
	auth       *AuthService
}

func NewMomoSessionService(repo MomoSessionRepository, workspaces *MomoWorkspaceService, auth *AuthService) *MomoSessionService {
	return &MomoSessionService{repo: repo, workspaces: workspaces, auth: auth}
}

func (s *MomoSessionService) available() bool {
	return s != nil && s.repo != nil && s.workspaces.available() && s.auth != nil && s.auth.userRepo != nil && s.auth.refreshTokenCache != nil
}

func validMomoCode(value string) bool {
	if len(value) != 43 {
		return false
	}
	bytes, err := base64.RawURLEncoding.Strict().DecodeString(value)
	return err == nil && len(bytes) == 32
}

func randomMomoCode() (string, error) {
	var raw [32]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return "", ErrServiceUnavailable
	}
	return base64.RawURLEncoding.EncodeToString(raw[:]), nil
}

func (s *MomoSessionService) parent(ctx context.Context, binding MomoSessionBinding) (time.Time, error) {
	if binding.Actor() <= 0 || binding.Family == "" || len(binding.Family) > 128 {
		return time.Time{}, ErrMomoSessionInvalid
	}
	user, err := s.auth.userRepo.GetByID(ctx, binding.Actor())
	if errors.Is(err, ErrUserNotFound) || (err == nil && (user == nil || !user.IsActive() || user.DeletedAt != nil || resolvedTokenVersion(user) != binding.TokenVersion)) {
		return time.Time{}, ErrMomoSessionInvalid
	}
	if err != nil {
		return time.Time{}, ErrServiceUnavailable
	}
	deadline, err := activeDesktopParent(ctx, s.auth.refreshTokenCache, user, binding.Family)
	if errors.Is(err, ErrDesktopCredentialRevoked) {
		return time.Time{}, ErrMomoSessionInvalid
	}
	return deadline, err
}

func momoExpiry(now time.Time, maxLifetime time.Duration, deadlines ...time.Time) time.Time {
	end := now.Add(maxLifetime)
	for _, deadline := range deadlines {
		if deadline.Before(end) {
			end = deadline
		}
	}
	return end.Truncate(time.Second)
}

func (s *MomoSessionService) AuthorizeMomoSession(ctx context.Context, userID int64, token, slug, state, challenge string) (string, error) {
	if !s.available() {
		return "", ErrMomoWorkspaceDisabled
	}
	if !momoSlug.MatchString(slug) || !validMomoCode(state) || !validMomoCode(challenge) {
		return "", infraerrors.BadRequest("INVALID_MOMO_AUTHORIZATION", "MoMo sign-in request is invalid.")
	}
	claims, err := s.auth.ValidateToken(token)
	if err != nil || claims.UserID != userID || claims.ExpiresAt == nil {
		return "", ErrMomoSessionInvalid
	}
	workspaceUserID, membershipVersion, err := s.repo.ResolveMomoSessionWorkspace(ctx, userID, slug)
	if err != nil {
		return "", err
	}
	row, err := s.workspaces.repo.Get(ctx, workspaceUserID)
	if errors.Is(err, ErrMomoWorkspaceNotFound) || (err == nil && (row.Slug != slug || !row.accessible())) {
		return "", ErrMomoWorkspaceDenied
	}
	if err != nil {
		return "", ErrServiceUnavailable
	}
	hosting, err := s.workspaces.activeHosting(ctx, workspaceUserID)
	if err != nil {
		return "", err
	}
	binding := MomoSessionBinding{UserID: workspaceUserID, ActorUserID: userID, ActorMembershipVersion: membershipVersion, AccessVersion: row.AccessVersion, TokenVersion: claims.TokenVersion, Family: claims.SessionID}
	parent, err := s.parent(ctx, binding)
	if err != nil {
		return "", err
	}
	now := time.Now()
	binding.ExpiresAt = momoExpiry(now, 2*time.Minute, parent, claims.ExpiresAt.Time, *hosting.ExpiresAt)
	if !binding.ExpiresAt.After(now) {
		return "", ErrMomoSessionInvalid
	}
	workspaceURL := s.workspaces.workspaceURLFor(slug, row.FleetHostID, row.FleetWorkspaceDomain)
	if workspaceURL == "" {
		return "", ErrMomoFleetUnavailable
	}
	code, err := randomMomoCode()
	if err != nil {
		return "", err
	}
	if err := s.repo.SaveMomoCode(ctx, slug, MomoSessionCode{MomoSessionBinding: binding, Hash: hashToken(code), Challenge: challenge}); err != nil {
		return "", err
	}
	query := url.Values{"code": {code}, "state": {state}}
	return workspaceURL + "/api/auth/momo/callback?" + query.Encode(), nil
}

func (s *MomoSessionService) ExchangeMomoSession(ctx context.Context, slug, code, verifier string) (*MomoSessionExchange, error) {
	if !s.available() {
		return nil, ErrMomoWorkspaceDisabled
	}
	if !momoSlug.MatchString(slug) || !validMomoCode(code) || !momoVerifier.MatchString(verifier) {
		return nil, ErrMomoSessionInvalid
	}
	hashed := sha256.Sum256([]byte(verifier))
	challenge := base64.RawURLEncoding.EncodeToString(hashed[:])
	grant, err := s.repo.ReadMomoCode(ctx, slug, hashToken(code), challenge)
	if err != nil {
		return nil, err
	}
	parent, err := s.parent(ctx, grant.MomoSessionBinding)
	if err != nil {
		return nil, err
	}
	hosting, err := s.workspaces.activeHosting(ctx, grant.UserID)
	if err != nil {
		return nil, err
	}
	now := time.Now()
	expires := momoExpiry(now, 12*time.Hour, parent, *hosting.ExpiresAt)
	if !expires.After(now) {
		return nil, ErrMomoSessionInvalid
	}
	session, err := randomMomoCode()
	if err != nil {
		return nil, err
	}
	if err := s.repo.ConsumeMomoCode(ctx, slug, *grant, hashToken(session), expires); err != nil {
		return nil, err
	}
	return &MomoSessionExchange{AccountID: strconv.FormatInt(grant.Actor(), 10), Session: session, ExpiresAt: expires.Unix()}, nil
}

func (s *MomoSessionService) CheckMomoSession(ctx context.Context, slug, session string) (*MomoSessionIdentity, error) {
	if !s.available() {
		return nil, ErrMomoWorkspaceDisabled
	}
	if !momoSlug.MatchString(slug) || !validMomoCode(session) {
		return nil, ErrMomoSessionInvalid
	}
	binding, err := s.repo.ReadMomoSession(ctx, slug, hashToken(session))
	if err != nil {
		return nil, err
	}
	if _, err := s.parent(ctx, *binding); err != nil {
		return nil, err
	}
	if _, err := s.workspaces.activeHosting(ctx, binding.UserID); err != nil {
		return nil, err
	}
	row, err := s.workspaces.repo.Get(ctx, binding.UserID)
	if errors.Is(err, ErrMomoWorkspaceNotFound) || (err == nil && (!row.accessible() || row.AccessVersion != binding.AccessVersion)) {
		return nil, ErrMomoSessionInvalid
	}
	if err != nil {
		return nil, ErrServiceUnavailable
	}
	return &MomoSessionIdentity{UserID: binding.Actor()}, nil
}
