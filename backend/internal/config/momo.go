package config

import (
	"fmt"
	"net/netip"
	"net/url"
	"regexp"
	"strconv"
	"strings"

	"golang.org/x/net/http/httpguts"
)

// MomoConfig enables customer provisioning only when both operator destinations are set.
type MomoConfig struct {
	FleetOrigin     string `mapstructure:"fleet_origin"`
	WorkspaceDomain string `mapstructure:"workspace_domain"`
}

func (c MomoConfig) Enabled() bool { return c.FleetOrigin != "" && c.WorkspaceDomain != "" }

func (c *MomoConfig) Validate() error {
	c.FleetOrigin = strings.TrimSpace(c.FleetOrigin)
	c.WorkspaceDomain = strings.ToLower(strings.TrimSpace(c.WorkspaceDomain))
	if c.FleetOrigin != "" {
		u, err := url.Parse(c.FleetOrigin)
		if err != nil {
			return fmt.Errorf("momo.fleet_origin invalid: %w", err)
		}
		if !u.IsAbs() || u.Hostname() == "" || !httpguts.ValidHostHeader(u.Host) || strings.ContainsAny(u.Host, "*%") || u.User != nil || u.Path != "" || u.RawQuery != "" || u.ForceQuery || strings.Contains(c.FleetOrigin, "#") {
			return fmt.Errorf("momo.fleet_origin must be an origin without credentials, path, query or fragment")
		}
		if port := u.Port(); port != "" {
			n, err := strconv.Atoi(port)
			if err != nil || n < 1 || n > 65535 {
				return fmt.Errorf("momo.fleet_origin must have a valid port")
			}
		}
		u.Scheme, u.Host = strings.ToLower(u.Scheme), strings.ToLower(u.Host)
		addr, _ := netip.ParseAddr(u.Hostname())
		local := u.Hostname() == "localhost" || addr.IsLoopback()
		if u.Scheme != "https" && (u.Scheme != "http" || !local) {
			return fmt.Errorf("momo.fleet_origin must use HTTPS; HTTP is allowed only for loopback fixtures")
		}
		c.FleetOrigin = u.String()
	}
	if c.WorkspaceDomain != "" {
		if len(c.WorkspaceDomain) > 253 {
			return fmt.Errorf("momo.workspace_domain must be a DNS domain")
		}
		if _, err := netip.ParseAddr(c.WorkspaceDomain); err == nil {
			return fmt.Errorf("momo.workspace_domain must be a DNS domain")
		}
		for _, label := range strings.Split(c.WorkspaceDomain, ".") {
			if !momoDomainLabel.MatchString(label) {
				return fmt.Errorf("momo.workspace_domain must be a DNS domain without wildcards, paths or ports")
			}
		}
	}
	return nil
}

var momoDomainLabel = regexp.MustCompile(`^[a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?$`)
