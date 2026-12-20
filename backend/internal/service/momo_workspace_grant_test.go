//go:build unit

package service

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/golang-jwt/jwt/v5"
	"github.com/stretchr/testify/require"
)

type momoGrantUsers struct {
	UserRepository
	user *User
	err  error
}

func (r *momoGrantUsers) GetByID(context.Context, int64) (*User, error) { return r.user, r.err }

type momoGrantSessions struct {
	RefreshTokenCache
	deadline time.Time
	err      error
	userID   int64
	family   string
}

func (c *momoGrantSessions) ActiveFamilyDeadline(_ context.Context, userID int64, family string) (time.Time, error) {
	c.userID, c.family = userID, family
	return c.deadline, c.err
}

func newMomoGrantFixture(t *testing.T) (*AuthService, *momoGrantUsers, *momoGrantSessions, string) {
	t.Helper()
	cfg := &config.Config{Momo: config.MomoConfig{FleetOrigin: "https://fleet.fixture.test", WorkspaceDomain: "workspaces.fixture.test"}}
	cfg.JWT.Secret = "fixture-secret-for-workspace-grant-isolation"
	cfg.JWT.AccessTokenExpireMinutes = 30
	users := &momoGrantUsers{user: &User{ID: 42, Status: StatusActive, Email: "fixture@phone-flow.test", PasswordHash: "fixture-hash"}}
	sessions := &momoGrantSessions{deadline: time.Now().Add(time.Hour)}
	s := &AuthService{cfg: cfg, userRepo: users, refreshTokenCache: sessions}
	panel, err := s.generateAccessToken(users.user, "fixture-session-family", "fixture-binding-hash", time.Now())
	require.NoError(t, err)
	return s, users, sessions, panel
}

func TestMomoWorkspaceGrantIsShortLivedScopedAndDistinctFromPanelJWT(t *testing.T) {
	s, _, sessions, panel := newMomoGrantFixture(t)
	grant, err := s.IssueMomoWorkspaceGrant(context.Background(), panel, 42)
	require.NoError(t, err)
	require.NotEqual(t, panel, grant)
	_, err = s.ValidateToken(grant)
	require.Error(t, err)
	_, err = s.VerifyMomoWorkspaceGrant(context.Background(), panel)
	require.ErrorIs(t, err, ErrMomoWorkspaceGrantInvalid)
	id, err := s.VerifyMomoWorkspaceGrant(context.Background(), grant)
	require.NoError(t, err)
	require.Equal(t, int64(42), id)
	require.Equal(t, int64(42), sessions.userID)
	require.Equal(t, "fixture-session-family", sessions.family)
	claims := jwt.MapClaims{}
	_, _, err = jwt.NewParser().ParseUnverified(grant, claims)
	require.NoError(t, err)
	require.Equal(t, "momo_workspace_open", claims["purpose"])
	require.Equal(t, []any{"https://fleet.fixture.test"}, claims["aud"])
	require.LessOrEqual(t, claims["exp"].(float64)-claims["iat"].(float64), float64(60))
}

func TestMomoWorkspaceGrantCannotOutlivePanelJWTOrParentSession(t *testing.T) {
	for _, lifetime := range []time.Duration{10 * time.Second, 2 * time.Minute} {
		s, _, sessions, panel := newMomoGrantFixture(t)
		claims, err := s.ValidateToken(panel)
		require.NoError(t, err)
		claims.ExpiresAt = jwt.NewNumericDate(time.Now().Add(lifetime))
		panel, err = jwt.NewWithClaims(jwt.SigningMethodHS256, claims).SignedString([]byte(s.cfg.JWT.Secret))
		require.NoError(t, err)
		sessions.deadline = time.Now().Add(15 * time.Second)
		grant, err := s.IssueMomoWorkspaceGrant(context.Background(), panel, 42)
		require.NoError(t, err)
		decoded := jwt.MapClaims{}
		_, _, err = jwt.NewParser().ParseUnverified(grant, decoded)
		require.NoError(t, err)
		expiry := time.Unix(int64(decoded["exp"].(float64)), 0)
		require.False(t, expiry.After(claims.ExpiresAt.Time))
		require.False(t, expiry.After(sessions.deadline))
	}
}

func TestMomoWorkspaceGrantRejectsRevocationIdentityChangesAndDisabledConfig(t *testing.T) {
	for _, change := range []string{"revoked", "inactive", "deleted", "password", "domain", "disabled", "redis"} {
		t.Run(change, func(t *testing.T) {
			s, users, sessions, panel := newMomoGrantFixture(t)
			grant, err := s.IssueMomoWorkspaceGrant(context.Background(), panel, 42)
			require.NoError(t, err)
			switch change {
			case "revoked":
				sessions.deadline = time.Time{}
			case "inactive":
				users.user.Status = "disabled"
			case "deleted":
				now := time.Now()
				users.user.DeletedAt = &now
			case "password":
				users.user.PasswordHash = "changed"
			case "domain":
				s.cfg.Momo.FleetOrigin = "https://other-fleet.fixture.test"
			case "disabled":
				s.cfg.Momo.WorkspaceDomain = ""
			case "redis":
				sessions.err = errors.New("isolated unavailable cache")
			}
			_, err = s.VerifyMomoWorkspaceGrant(context.Background(), grant)
			require.Error(t, err)
			_, err = s.IssueMomoWorkspaceGrant(context.Background(), panel, 42)
			if change != "domain" {
				require.Error(t, err)
			}
		})
	}
}

func TestMomoWorkspaceGrantRejectsWrongPurposeExpiredMalformedAndDifferentUser(t *testing.T) {
	s, _, _, panel := newMomoGrantFixture(t)
	_, err := s.IssueMomoWorkspaceGrant(context.Background(), panel, 43)
	require.ErrorIs(t, err, ErrMomoWorkspaceGrantInvalid)
	grant, err := s.IssueMomoWorkspaceGrant(context.Background(), panel, 42)
	require.NoError(t, err)
	for _, kind := range []string{"purpose", "expired", "issuer", "audience", "missing-exp", "long-lived", "type"} {
		claims := jwt.MapClaims{}
		_, _, err = jwt.NewParser().ParseUnverified(grant, claims)
		require.NoError(t, err)
		switch kind {
		case "purpose":
			claims["purpose"] = "other"
		case "expired":
			claims["exp"] = time.Now().Add(-time.Minute).Unix()
		case "issuer":
			claims["iss"] = "other"
		case "audience":
			claims["aud"] = []string{"https://other-fleet.fixture.test"}
		case "missing-exp":
			delete(claims, "exp")
		case "long-lived":
			claims["exp"] = time.Now().Add(time.Hour).Unix()
		}
		token := jwt.NewWithClaims(jwt.SigningMethodHS256, claims)
		token.Header["typ"] = "momo-workspace-grant+jwt"
		if kind == "type" {
			token.Header["typ"] = "JWT"
		}
		raw, err := token.SignedString(s.momoWorkspaceGrantKey())
		require.NoError(t, err)
		_, err = s.VerifyMomoWorkspaceGrant(context.Background(), raw)
		require.ErrorIs(t, err, ErrMomoWorkspaceGrantInvalid, kind)
	}
	for _, raw := range []string{"", "malformed", grant + "x"} {
		_, err = s.VerifyMomoWorkspaceGrant(context.Background(), raw)
		require.ErrorIs(t, err, ErrMomoWorkspaceGrantInvalid)
	}
}
