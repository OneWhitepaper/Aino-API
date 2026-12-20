package service

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"errors"
	"time"

	infraerrors "github.com/Wei-Shaw/sub2api/internal/pkg/errors"
	"github.com/golang-jwt/jwt/v5"
)

var (
	ErrMomoWorkspaceGrantInvalid = infraerrors.Unauthorized("MOMO_WORKSPACE_GRANT_INVALID", "MoMo bot authorization is invalid or expired.")
	ErrMomoWorkspaceDisabled     = infraerrors.NotFound("MOMO_WORKSPACE_DISABLED", "MoMo bot is not enabled.")
)

const momoWorkspaceGrantPurpose = "momo_workspace_open"
const momoWorkspaceGrantIssuer = "aino:momo-workspace"
const momoWorkspaceGrantType = "momo-workspace-grant+jwt"

type momoWorkspaceGrantClaims struct {
	UserID       int64  `json:"user_id"`
	TokenVersion int64  `json:"token_version"`
	SessionID    string `json:"sid"`
	Purpose      string `json:"purpose"`
	jwt.RegisteredClaims
}

func (s *AuthService) momoWorkspaceGrantKey() []byte {
	mac := hmac.New(sha256.New, []byte(s.cfg.JWT.Secret))
	_, _ = mac.Write([]byte("aino:momo_workspace_open:signing-key:v1"))
	return mac.Sum(nil)
}

func (s *AuthService) momoWorkspaceGrantEnabled() error {
	if s == nil || s.cfg == nil || !s.cfg.Momo.Enabled() {
		return ErrMomoWorkspaceDisabled
	}
	if s.cfg.JWT.Secret == "" || s.userRepo == nil || s.refreshTokenCache == nil {
		return ErrServiceUnavailable
	}
	return nil
}

func (s *AuthService) momoWorkspaceGrantParent(ctx context.Context, userID, tokenVersion int64, family string) (time.Time, error) {
	if userID <= 0 || family == "" || len(family) > 128 {
		return time.Time{}, ErrMomoWorkspaceGrantInvalid
	}
	user, err := s.userRepo.GetByID(ctx, userID)
	if errors.Is(err, ErrUserNotFound) || (err == nil && (user == nil || !user.IsActive() || user.DeletedAt != nil || resolvedTokenVersion(user) != tokenVersion)) {
		return time.Time{}, ErrMomoWorkspaceGrantInvalid
	}
	if err != nil {
		return time.Time{}, ErrServiceUnavailable
	}
	deadline, err := activeDesktopParent(ctx, s.refreshTokenCache, user, family)
	if errors.Is(err, ErrDesktopCredentialRevoked) {
		return time.Time{}, ErrMomoWorkspaceGrantInvalid
	}
	return deadline, err
}

func (s *AuthService) IssueMomoWorkspaceGrant(ctx context.Context, panelToken string, authenticatedUserID int64) (string, error) {
	if err := s.momoWorkspaceGrantEnabled(); err != nil {
		return "", err
	}
	panel, err := s.ValidateToken(panelToken)
	if err != nil || panel.UserID != authenticatedUserID || panel.ExpiresAt == nil {
		return "", ErrMomoWorkspaceGrantInvalid
	}
	deadline, err := s.momoWorkspaceGrantParent(ctx, panel.UserID, panel.TokenVersion, panel.SessionID)
	if err != nil {
		return "", err
	}
	now := time.Now()
	expires := now.Add(time.Minute)
	for _, limit := range []time.Time{panel.ExpiresAt.Time, deadline} {
		if limit.Before(expires) {
			expires = limit
		}
	}
	if !expires.Truncate(time.Second).After(now) {
		return "", ErrMomoWorkspaceGrantInvalid
	}
	id, err := randomHexString(16)
	if err != nil {
		return "", ErrServiceUnavailable
	}
	claims := &momoWorkspaceGrantClaims{
		UserID: panel.UserID, TokenVersion: panel.TokenVersion, SessionID: panel.SessionID, Purpose: momoWorkspaceGrantPurpose,
		RegisteredClaims: jwt.RegisteredClaims{
			Issuer: momoWorkspaceGrantIssuer, Audience: jwt.ClaimStrings{s.cfg.Momo.FleetOrigin}, ID: id,
			IssuedAt: jwt.NewNumericDate(now), NotBefore: jwt.NewNumericDate(now), ExpiresAt: jwt.NewNumericDate(expires),
		},
	}
	token := jwt.NewWithClaims(jwt.SigningMethodHS256, claims)
	token.Header["typ"] = momoWorkspaceGrantType
	return token.SignedString(s.momoWorkspaceGrantKey())
}

func (s *AuthService) VerifyMomoWorkspaceGrant(ctx context.Context, raw string) (int64, error) {
	if err := s.momoWorkspaceGrantEnabled(); err != nil {
		return 0, err
	}
	if raw == "" || len(raw) > maxTokenLength {
		return 0, ErrMomoWorkspaceGrantInvalid
	}
	claims := &momoWorkspaceGrantClaims{}
	token, err := jwt.ParseWithClaims(raw, claims, func(*jwt.Token) (any, error) {
		return s.momoWorkspaceGrantKey(), nil
	}, jwt.WithValidMethods([]string{jwt.SigningMethodHS256.Name}), jwt.WithExpirationRequired(), jwt.WithIssuedAt(), jwt.WithIssuer(momoWorkspaceGrantIssuer), jwt.WithAudience(s.cfg.Momo.FleetOrigin))
	if err != nil || !token.Valid || token.Header["typ"] != momoWorkspaceGrantType || claims.Purpose != momoWorkspaceGrantPurpose || claims.IssuedAt == nil || claims.ExpiresAt == nil || claims.ID == "" || len(claims.Audience) != 1 || claims.Audience[0] != s.cfg.Momo.FleetOrigin || claims.ExpiresAt.Sub(claims.IssuedAt.Time) > time.Minute || !claims.ExpiresAt.After(claims.IssuedAt.Time) {
		return 0, ErrMomoWorkspaceGrantInvalid
	}
	if _, err := s.momoWorkspaceGrantParent(ctx, claims.UserID, claims.TokenVersion, claims.SessionID); err != nil {
		return 0, err
	}
	return claims.UserID, nil
}
