package service

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/stretchr/testify/require"
)

const fixtureMomoSlug = "m-000000000000000000000001"

func TestMomoFleetReceivesOnlyScopedServerRequest(t *testing.T) {
	fleetToken := strings.Repeat("a", 43)
	model := &MomoFleetModel{ID: "fixture-catalog", Name: "fixture-model", Key: "fixture-runtime-key"}
	fleet := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.URL.RequestURI() != "/momo/workspace" ||
			r.Header.Get("Authorization") != "Bearer "+fleetToken || r.Header.Get("Cookie") != "" {
			t.Error("Fleet received a request outside the service contract")
		}
		var body struct {
			Slug   string
			Action string
			Model  *MomoFleetModel
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil || body.Model == nil || *body.Model != *model || body.Action != "ensure" || body.Slug != fixtureMomoSlug {
			t.Error("Fleet did not receive the expected workspace and model grant")
		}
		_, _ = w.Write([]byte(`{"workspace":{"slug":"` + fixtureMomoSlug + `","url":"https://` + fixtureMomoSlug + `.fixture.test","status":"running"},"reused":true,"ignored":"private"}`))
	}))
	t.Cleanup(fleet.Close)
	client := NewMomoFleetClient(&config.Config{Momo: config.MomoConfig{FleetOrigin: fleet.URL, FleetToken: fleetToken, WorkspaceDomain: "fixture.test", ModelID: "fixture-chat", ModelSigningKey: base64.RawURLEncoding.EncodeToString(make([]byte, 32))}})
	out, err := client.Operate(context.Background(), momoFleetRouteFixture(fleet.URL), "ensure", model)
	require.NoError(t, err)
	require.Equal(t, momoFleetRunningFixture(), out)
}

func TestMomoFleetRefusesRedirectAndOversizedReply(t *testing.T) {
	unexpected := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { t.Error("Fleet request followed a redirect") }))
	t.Cleanup(unexpected.Close)
	for _, fixture := range []struct {
		name  string
		write http.HandlerFunc
	}{
		{"redirect", func(w http.ResponseWriter, r *http.Request) {
			http.Redirect(w, r, unexpected.URL, http.StatusTemporaryRedirect)
		}},
		{"oversized", func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte(strings.Repeat(" ", 4097))) }},
		{"missing reuse", func(w http.ResponseWriter, _ *http.Request) {
			_, _ = w.Write([]byte(`{"workspace":{"slug":"` + fixtureMomoSlug + `","status":"running"}}`))
		}},
	} {
		t.Run(fixture.name, func(t *testing.T) {
			fleet := httptest.NewServer(fixture.write)
			t.Cleanup(fleet.Close)
			client := NewMomoFleetClient(&config.Config{Momo: config.MomoConfig{FleetOrigin: fleet.URL, FleetToken: strings.Repeat("a", 43), WorkspaceDomain: "fixture.test", ModelID: "fixture-chat", ModelSigningKey: base64.RawURLEncoding.EncodeToString(make([]byte, 32))}})
			_, err := client.Operate(context.Background(), momoFleetRouteFixture(fleet.URL), "status", nil)
			require.ErrorIs(t, err, ErrMomoFleetUnavailable)
		})
	}
}

func momoFleetRunningFixture() MomoFleetWorkspace {
	return MomoFleetWorkspace{Slug: fixtureMomoSlug, URL: "https://" + fixtureMomoSlug + ".fixture.test", Status: MomoWorkspaceRunning, Reused: true}
}

func momoFleetRouteFixture(origin string) *MomoWorkspace {
	return &MomoWorkspace{Slug: fixtureMomoSlug, FleetHostID: config.MomoLegacyFleetHostID, FleetOrigin: origin, FleetWorkspaceDomain: "fixture.test"}
}

func TestMomoFleetReplyMustMatchAssignedWorkspace(t *testing.T) {
	row := momoFleetRouteFixture("http://127.0.0.1:1")
	svc := &MomoWorkspaceService{fleet: NewMomoFleetClient(&config.Config{Momo: config.MomoConfig{
		FleetOrigin: row.FleetOrigin, FleetToken: strings.Repeat("a", 43), WorkspaceDomain: row.FleetWorkspaceDomain,
	}})}
	valid := momoFleetRunningFixture()
	require.True(t, svc.validReply(row, valid))
	for _, destination := range []string{"https://other.test", "http://" + fixtureMomoSlug + ".fixture.test", valid.URL + ":443", valid.URL + "/", valid.URL + "?x="} {
		wrong := valid
		wrong.URL = destination
		require.False(t, svc.validReply(row, wrong))
	}
	other := valid
	other.Slug = "m-" + strings.Repeat("3", 24)
	require.False(t, svc.validReply(row, other))
}
