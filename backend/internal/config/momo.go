package config

import (
	"encoding/base64"
	"fmt"
	"net/netip"
	"net/url"
	"regexp"
	"strconv"
	"strings"

	"golang.org/x/net/http/httpguts"
)

type MomoConfig struct {
	FleetOrigin     string                `mapstructure:"fleet_origin"`
	FleetToken      string                `mapstructure:"fleet_token"`
	WorkspaceDomain string                `mapstructure:"workspace_domain"`
	FleetHosts      []MomoFleetHostConfig `mapstructure:"fleet_hosts"`
	ModelID         string                `mapstructure:"model_id"`
	ModelSigningKey string                `mapstructure:"model_signing_key"`
	TrialDays       int                   `mapstructure:"trial_days"`
}

type MomoFleetHostConfig struct {
	ID              string `mapstructure:"id"`
	Origin          string `mapstructure:"origin"`
	Token           string `mapstructure:"token"`
	WorkspaceDomain string `mapstructure:"workspace_domain"`
	Capacity        int    `mapstructure:"capacity"`
	Drain           bool   `mapstructure:"drain"`
}

const MomoLegacyFleetHostID = "legacy"

func (c MomoConfig) Enabled() bool {
	return len(c.FleetHosts) > 0 || c.FleetOrigin != "" && c.WorkspaceDomain != "" && c.FleetToken != ""
}

func (c MomoConfig) FleetPool() []MomoFleetHostConfig {
	if len(c.FleetHosts) > 0 || !c.Enabled() {
		return c.FleetHosts
	}
	return []MomoFleetHostConfig{{ID: MomoLegacyFleetHostID, Origin: c.FleetOrigin, Token: c.FleetToken, WorkspaceDomain: c.WorkspaceDomain}}
}

func (c MomoConfig) ModelEnabled() bool {
	return c.Enabled() && c.ModelID != "" && c.ModelSigningKey != ""
}

func (c *MomoConfig) Validate() error {
	if c.TrialDays < 0 || c.TrialDays > 30 {
		return fmt.Errorf("momo.trial_days must be between 0 and 30")
	}
	c.FleetOrigin = strings.TrimSpace(c.FleetOrigin)
	c.FleetToken = strings.TrimSpace(c.FleetToken)
	c.ModelID = strings.TrimSpace(c.ModelID)
	c.ModelSigningKey = strings.TrimSpace(c.ModelSigningKey)
	c.WorkspaceDomain = strings.ToLower(strings.TrimSpace(c.WorkspaceDomain))
	if c.ModelID != "" && !momoCatalogID.MatchString(c.ModelID) {
		return fmt.Errorf("momo.model_id must be a desktop catalog option ID")
	}
	if c.ModelSigningKey != "" {
		key, err := base64.RawURLEncoding.Strict().DecodeString(c.ModelSigningKey)
		if err != nil || len(key) != 32 || base64.RawURLEncoding.EncodeToString(key) != c.ModelSigningKey {
			return fmt.Errorf("momo.model_signing_key must be a separate 32-byte unpadded base64url secret")
		}
	}
	if len(c.FleetHosts) > 0 {
		if c.FleetOrigin != "" || c.FleetToken != "" || c.WorkspaceDomain != "" {
			return fmt.Errorf("set either momo.fleet_hosts or the single-host settings")
		}
		return c.validateFleetPool()
	}
	if c.ModelSigningKey != "" && c.ModelSigningKey == c.FleetToken {
		return fmt.Errorf("momo.model_signing_key must be separate from the Fleet credential")
	}
	if c.FleetToken != "" && !momoFleetToken.MatchString(c.FleetToken) {
		return fmt.Errorf("momo.fleet_token must be 32 to 128 base64url characters")
	}
	var err error
	if c.FleetOrigin, err = momoFleetOrigin(c.FleetOrigin, "momo.fleet_origin"); err != nil {
		return err
	}
	return validateMomoWorkspaceDomain(c.WorkspaceDomain, "momo.workspace_domain")
}

func (c *MomoConfig) validateFleetPool() error {
	if len(c.FleetHosts) > 32 {
		return fmt.Errorf("momo.fleet_hosts may contain at most 32 hosts")
	}
	ids, origins, domains, tokens := map[string]bool{}, map[string]bool{}, map[string]bool{}, map[string]bool{}
	for i := range c.FleetHosts {
		h := &c.FleetHosts[i]
		field := fmt.Sprintf("momo.fleet_hosts[%d]", i)
		h.ID = strings.TrimSpace(h.ID)
		h.Origin = strings.TrimSpace(h.Origin)
		h.Token = strings.TrimSpace(h.Token)
		h.WorkspaceDomain = strings.ToLower(strings.TrimSpace(h.WorkspaceDomain))
		if !momoDomainLabel.MatchString(h.ID) {
			return fmt.Errorf("%s.id must be a lowercase DNS label", field)
		}
		if h.Origin == "" || h.WorkspaceDomain == "" || h.Capacity < 1 || h.Capacity > 512 {
			return fmt.Errorf("%s requires origin, workspace_domain and capacity between 1 and 512", field)
		}
		if !momoFleetToken.MatchString(h.Token) || h.Token == c.ModelSigningKey {
			return fmt.Errorf("%s.token must be a separate Fleet credential of 32 to 128 base64url characters", field)
		}
		var err error
		if h.Origin, err = momoFleetOrigin(h.Origin, field+".origin"); err != nil {
			return err
		}
		if err := validateMomoWorkspaceDomain(h.WorkspaceDomain, field+".workspace_domain"); err != nil {
			return err
		}
		if ids[h.ID] || origins[h.Origin] || domains[h.WorkspaceDomain] || tokens[h.Token] {
			return fmt.Errorf("%s must have a distinct ID, origin, domain and credential", field)
		}
		ids[h.ID], origins[h.Origin], domains[h.WorkspaceDomain], tokens[h.Token] = true, true, true, true
	}
	return nil
}

func momoFleetOrigin(origin, field string) (string, error) {
	if origin != "" {
		u, err := url.Parse(origin)
		if err != nil {
			return "", fmt.Errorf("%s is not a valid origin", field)
		}
		if !u.IsAbs() || u.Hostname() == "" || len(u.Hostname()) > 253 || !httpguts.ValidHostHeader(u.Host) || strings.ContainsAny(u.Host, "*%") || u.User != nil || u.Path != "" || u.RawQuery != "" || u.ForceQuery || strings.Contains(origin, "#") {
			return "", fmt.Errorf("%s must be an origin without credentials, path, query or fragment", field)
		}
		if port := u.Port(); port != "" {
			n, err := strconv.Atoi(port)
			if err != nil || n < 1 || n > 65535 {
				return "", fmt.Errorf("%s must have a valid port", field)
			}
		}
		u.Scheme, u.Host = strings.ToLower(u.Scheme), strings.ToLower(u.Host)
		addr, _ := netip.ParseAddr(u.Hostname())
		local := u.Hostname() == "localhost" || addr.IsLoopback()
		if u.Scheme != "https" && (u.Scheme != "http" || !local) {
			return "", fmt.Errorf("%s must use HTTPS; HTTP is allowed only for loopback fixtures", field)
		}
		return u.String(), nil
	}
	return "", nil
}

func validateMomoWorkspaceDomain(domain, field string) error {
	if domain != "" {
		if len(domain) > 226 {
			return fmt.Errorf("%s must be a DNS domain", field)
		}
		if _, err := netip.ParseAddr(domain); err == nil {
			return fmt.Errorf("%s must be a DNS domain", field)
		}
		for _, label := range strings.Split(domain, ".") {
			if !momoDomainLabel.MatchString(label) {
				return fmt.Errorf("%s must be a DNS domain without wildcards, paths or ports", field)
			}
		}
	}
	return nil
}

var momoCatalogID = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,127}$`)

var momoFleetToken = regexp.MustCompile(`^[A-Za-z0-9_-]{32,128}$`)

var momoDomainLabel = regexp.MustCompile(`^[a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?$`)
