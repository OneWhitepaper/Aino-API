package config

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func TestMomoConfigIsOperatorOptIn(t *testing.T) {
	for _, cfg := range []MomoConfig{{}, {FleetOrigin: "https://fleet.example.test"}, {WorkspaceDomain: "workspaces.example.test"}} {
		require.NoError(t, cfg.Validate())
		require.False(t, cfg.Enabled())
	}
	cfg := MomoConfig{FleetOrigin: " HTTPS://Fleet.Example.TEST:8443 ", WorkspaceDomain: " Workspaces.Example.TEST "}
	require.NoError(t, cfg.Validate())
	require.Equal(t, "https://fleet.example.test:8443", cfg.FleetOrigin)
	require.Equal(t, "workspaces.example.test", cfg.WorkspaceDomain)
	require.True(t, cfg.Enabled())
}

func TestMomoConfigRejectsUnsafeOriginsAndDomains(t *testing.T) {
	for _, origin := range []string{"/fleet", "http://fleet.example.test", "https://user:secret@fleet.example.test", "https://fleet.example.test/aino/workspace", "https://fleet.example.test/", "https://fleet.example.test?", "https://fleet.example.test#", "https://*.example.test", "https://fleet.example.test:0", "http://10.0.0.1"} {
		t.Run(origin, func(t *testing.T) {
			cfg := MomoConfig{FleetOrigin: origin, WorkspaceDomain: "workspaces.example.test"}
			require.ErrorContains(t, cfg.Validate(), "momo.fleet_origin")
		})
	}
	for _, domain := range []string{"https://workspaces.example.test", "*.example.test", "example.test/path", "example.test:443", "user@example.test", "example.test.", "-example.test", "example..test", "127.0.0.1"} {
		t.Run(domain, func(t *testing.T) {
			cfg := MomoConfig{FleetOrigin: "https://fleet.example.test", WorkspaceDomain: domain}
			require.ErrorContains(t, cfg.Validate(), "momo.workspace_domain")
		})
	}
	for _, origin := range []string{"http://localhost:8080", "http://127.0.0.1:8080", "http://[::1]:8080"} {
		cfg := MomoConfig{FleetOrigin: origin, WorkspaceDomain: "workspaces.fixture.test"}
		require.NoError(t, cfg.Validate())
	}
}

func TestLoadMomoConfigFromEnvironment(t *testing.T) {
	resetViperWithJWTSecret(t)
	t.Setenv("MOMO_FLEET_ORIGIN", "https://fleet.example.test")
	t.Setenv("MOMO_WORKSPACE_DOMAIN", "workspaces.example.test")
	cfg, err := Load()
	require.NoError(t, err)
	require.True(t, cfg.Momo.Enabled())
	require.Equal(t, "https://fleet.example.test", cfg.Momo.FleetOrigin)
	require.Equal(t, "workspaces.example.test", cfg.Momo.WorkspaceDomain)
}
