package config

import (
	"encoding/base64"
	"strings"
	"testing"

	"github.com/spf13/viper"
	"github.com/stretchr/testify/require"
)

var modelFixtureKey = base64.RawURLEncoding.EncodeToString([]byte(strings.Repeat("s", 32)))

func TestMomoConfigIsOperatorOptIn(t *testing.T) {
	for _, cfg := range []MomoConfig{{}, {FleetOrigin: "https://fleet.example.test"}, {WorkspaceDomain: "workspaces.example.test"}} {
		require.NoError(t, cfg.Validate())
		require.False(t, cfg.Enabled())
	}
	cfg := MomoConfig{FleetOrigin: " HTTPS://Fleet.Example.TEST:8443 ", WorkspaceDomain: " Workspaces.Example.TEST ", FleetToken: strings.Repeat("x", 43), ModelID: "pilot-chat", ModelSigningKey: modelFixtureKey}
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
	t.Setenv("MOMO_FLEET_TOKEN", strings.Repeat("x", 43))
	t.Setenv("MOMO_FLEET_ORIGIN", "https://fleet.example.test")
	t.Setenv("MOMO_WORKSPACE_DOMAIN", "workspaces.example.test")
	t.Setenv("MOMO_MODEL_ID", "pilot-chat")
	t.Setenv("MOMO_MODEL_SIGNING_KEY", modelFixtureKey)
	t.Setenv("MOMO_TRIAL_DAYS", "3")
	cfg, err := Load()
	require.NoError(t, err)
	require.Equal(t, 3, cfg.Momo.TrialDays)
	require.True(t, cfg.Momo.Enabled())
	require.Equal(t, "https://fleet.example.test", cfg.Momo.FleetOrigin)
	require.Equal(t, "workspaces.example.test", cfg.Momo.WorkspaceDomain)
}

func TestLoadMomoFleetPoolFromYAML(t *testing.T) {
	resetViperWithJWTSecret(t)
	viper.SetConfigType("yaml")
	require.NoError(t, viper.ReadConfig(strings.NewReader(`
momo:
  fleet_hosts:
    - id: west
      origin: HTTPS://Fleet-West.Example.test
      token: wooooooooooooooooooooooooooooooooooooooooo
      workspace_domain: West.Workspaces.Example.test
      capacity: 9
    - id: legacy
      origin: https://fleet-legacy.example.test
      token: leeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeee
      workspace_domain: workspaces.example.test
      capacity: 12
      drain: true
`)))
	cfg, err := Load()
	require.NoError(t, err)
	require.True(t, cfg.Momo.Enabled())
	require.Len(t, cfg.Momo.FleetHosts, 2)
	require.Equal(t, "https://fleet-west.example.test", cfg.Momo.FleetHosts[0].Origin)
	require.Equal(t, "west.workspaces.example.test", cfg.Momo.FleetHosts[0].WorkspaceDomain)
	require.Equal(t, 9, cfg.Momo.FleetHosts[0].Capacity)
	require.Equal(t, MomoLegacyFleetHostID, cfg.Momo.FleetHosts[1].ID)
	require.True(t, cfg.Momo.FleetHosts[1].Drain)
}

func TestMomoFleetPoolRejectsAmbiguousAndUnsafeRoutes(t *testing.T) {
	west := MomoFleetHostConfig{ID: "west", Origin: "https://fleet-west.example.test", Token: strings.Repeat("w", 43), WorkspaceDomain: "west.fixture.test", Capacity: 1}
	east := MomoFleetHostConfig{ID: "east", Origin: "https://fleet-east.example.test", Token: strings.Repeat("e", 43), WorkspaceDomain: "east.fixture.test", Capacity: 2}
	for name, change := range map[string]func(*MomoConfig){
		"legacy config mixed with pool": func(c *MomoConfig) { c.FleetToken = west.Token },
		"host ID reused":                func(c *MomoConfig) { c.FleetHosts[1].ID = west.ID },
		"host origin reused":            func(c *MomoConfig) { c.FleetHosts[1].Origin = west.Origin },
		"workspace domain reused":       func(c *MomoConfig) { c.FleetHosts[1].WorkspaceDomain = west.WorkspaceDomain },
		"Fleet credential reused":       func(c *MomoConfig) { c.FleetHosts[1].Token = west.Token },
		"model signing key reused":      func(c *MomoConfig) { c.FleetHosts[1].Token, c.ModelSigningKey = modelFixtureKey, modelFixtureKey },
		"out of range capacity":         func(c *MomoConfig) { c.FleetHosts[1].Capacity = 513 },
		"invalid origin":                func(c *MomoConfig) { c.FleetHosts[1].Origin = "https://user:secret@east.fixture.test" },
	} {
		t.Run(name, func(t *testing.T) {
			cfg := MomoConfig{FleetHosts: []MomoFleetHostConfig{west, east}}
			change(&cfg)
			err := cfg.Validate()
			require.Error(t, err)
			require.NotContains(t, err.Error(), "secret@")
		})
	}
}
