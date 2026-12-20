package service

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"

	"github.com/Wei-Shaw/sub2api/internal/config"
)

type MomoFleetClient struct {
	hosts  map[string]config.MomoFleetHostConfig
	pool   []MomoFleetCandidate
	client *http.Client
}

type MomoFleetCandidate struct {
	ID              string
	Origin          string
	WorkspaceDomain string
	Capacity        int
	Drain           bool
}

func NewMomoFleetClient(cfg *config.Config) *MomoFleetClient {
	if cfg == nil || !cfg.Momo.Enabled() {
		return &MomoFleetClient{}
	}
	fleet := &MomoFleetClient{hosts: make(map[string]config.MomoFleetHostConfig), client: &http.Client{
		Timeout:       momoFleetDeadline,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}}
	for _, host := range cfg.Momo.FleetPool() {
		fleet.hosts[host.ID] = host
		fleet.pool = append(fleet.pool, MomoFleetCandidate{
			ID: host.ID, Origin: host.Origin, WorkspaceDomain: host.WorkspaceDomain, Capacity: host.Capacity, Drain: host.Drain,
		})
	}
	return fleet
}

func (client *MomoFleetClient) Operate(ctx context.Context, row *MomoWorkspace, action string, model *MomoFleetModel) (MomoFleetWorkspace, error) {
	if client == nil || row == nil || client.client == nil || !momoSlug.MatchString(row.Slug) {
		return MomoFleetWorkspace{}, ErrMomoFleetUnavailable
	}
	host, ok := client.hosts[row.FleetHostID]
	if !ok || row.FleetOrigin != host.Origin || row.FleetWorkspaceDomain != host.WorkspaceDomain || host.Token == "" {
		return MomoFleetWorkspace{}, ErrMomoFleetUnavailable
	}
	switch action {
	case "ensure", "resume":
	case "status", "suspend":
		if model != nil {
			return MomoFleetWorkspace{}, ErrMomoFleetUnavailable
		}
	default:
		return MomoFleetWorkspace{}, ErrMomoFleetUnavailable
	}
	body, err := json.Marshal(struct {
		Slug   string          `json:"slug"`
		Action string          `json:"action"`
		Model  *MomoFleetModel `json:"model,omitempty"`
	}{row.Slug, action, model})
	if err != nil {
		return MomoFleetWorkspace{}, ErrMomoFleetUnavailable
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, host.Origin+"/momo/workspace", bytes.NewReader(body))
	if err != nil {
		return MomoFleetWorkspace{}, ErrMomoFleetUnavailable
	}
	req.Header.Set("Authorization", "Bearer "+host.Token)
	req.Header.Set("Content-Type", "application/json")
	reply, err := client.client.Do(req)
	if err != nil {
		return MomoFleetWorkspace{}, ErrMomoFleetUnavailable
	}
	defer reply.Body.Close()
	if reply.StatusCode == http.StatusNotFound {
		return MomoFleetWorkspace{}, ErrMomoWorkspaceNotFound
	}
	if reply.StatusCode != http.StatusOK {
		return MomoFleetWorkspace{}, ErrMomoFleetUnavailable
	}
	data, err := io.ReadAll(io.LimitReader(reply.Body, 4097))
	if err != nil || len(data) > 4096 {
		return MomoFleetWorkspace{}, ErrMomoFleetUnavailable
	}
	var result struct {
		Workspace MomoFleetWorkspace `json:"workspace"`
		Reused    *bool              `json:"reused"`
	}
	if json.Unmarshal(data, &result) != nil || result.Reused == nil {
		return MomoFleetWorkspace{}, ErrMomoFleetUnavailable
	}
	result.Workspace.Reused = *result.Reused
	return result.Workspace, nil
}
