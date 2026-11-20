package service

import (
	"context"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

const testMomoModelSlug = "m-0123456789abcdef01234567"

func TestMomoModelSecretIsBoundToWorkspaceAndVersions(t *testing.T) {
	signingKey := []byte(strings.Repeat("s", 32))
	base := MomoWorkspace{UserID: 7, Slug: testMomoModelSlug, AccessVersion: 1}
	original := momoModelSecret(signingKey, "chat-a", base, 1)
	require.Regexp(t, `^sk-momo-model-[A-Za-z0-9_-]{43}$`, original)
	require.Equal(t, original, momoModelSecret(signingKey, "chat-a", base, 1))
	require.NotEqual(t, original, momoModelSecret(signingKey, "chat-b", base, 1))
	require.NotEqual(t, original, momoModelSecret(signingKey, "chat-a", base, 2))
	for _, changed := range []MomoWorkspace{
		{UserID: 8, Slug: testMomoModelSlug, AccessVersion: 1},
		{UserID: 7, Slug: "m-" + strings.Repeat("a", 24), AccessVersion: 1},
		{UserID: 7, Slug: testMomoModelSlug, AccessVersion: 2},
	} {
		require.NotEqual(t, original, momoModelSecret(signingKey, "chat-a", changed, 1))
	}
}

type momoModelTestKeys struct {
	DesktopDeviceKeyRepository
	row *APIKey
}

func (r *momoModelTestKeys) GetDeviceKey(context.Context, int64, string) (*APIKey, error) {
	if r.row == nil {
		return nil, ErrDesktopDeviceKeyNotFound
	}
	return r.row, nil
}

func (r *momoModelTestKeys) EnsureDeviceKey(_ context.Context, candidate *APIKey, prior *int, rotate, reauthorize bool) (*APIKey, bool, error) {
	if r.row == nil {
		copy := *candidate
		copy.ID = 12
		r.row = &copy
	} else if rotate || reauthorize {
		if *prior != r.row.DesktopKeyVersion {
			return nil, false, ErrDesktopDeviceKeyVersion
		}
		copy := *r.row
		copy.Key, copy.Status, copy.DeletedAt = candidate.Key, StatusActive, nil
		copy.DesktopKeyVersion++
		r.row = &copy
	}
	return r.row, true, nil
}

func TestMomoModelCredentialRetryAndRevocation(t *testing.T) {
	repo := &momoModelTestKeys{}
	s := &MomoWorkspaceModelCredentials{devices: repo, signingKey: []byte(strings.Repeat("s", 32)), modelID: "chat-a"}
	workspace := MomoWorkspace{UserID: 7, Slug: testMomoModelSlug, AccessVersion: 1, Admitted: true, Status: MomoWorkspaceRunning}
	initial, err := s.ensure(t.Context(), workspace)
	require.NoError(t, err)
	cached := *repo.row
	cached.Key = initial
	require.NoError(t, s.check(t.Context(), &cached, workspace))
	retry, err := s.ensure(t.Context(), workspace)
	require.NoError(t, err)
	require.Equal(t, initial, retry)
	workspace.AccessVersion++
	require.ErrorIs(t, s.check(t.Context(), &cached, workspace), ErrMomoWorkspaceDenied)
	replacement, err := s.ensure(t.Context(), workspace)
	require.NoError(t, err)
	require.NotEqual(t, initial, replacement)
	require.Equal(t, cached.ID, repo.row.ID)
	require.Equal(t, cached.DesktopKeyVersion+1, repo.row.DesktopKeyVersion)
	require.ErrorIs(t, s.check(t.Context(), &cached, workspace), ErrMomoWorkspaceDenied)

	fresh := *repo.row
	fresh.Key = replacement
	require.NoError(t, s.check(t.Context(), &fresh, workspace))
	repo.row.Status = StatusAPIKeyDisabled
	require.ErrorIs(t, s.check(t.Context(), &fresh, workspace), ErrMomoWorkspaceDenied)
}
