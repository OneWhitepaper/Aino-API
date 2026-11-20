//go:build integration

package repository_test

import (
	"bytes"
	"context"
	"encoding/csv"
	"encoding/pem"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/handler"
	"github.com/Wei-Shaw/sub2api/internal/repository"
	"github.com/Wei-Shaw/sub2api/internal/server/middleware"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func TestMomoBudgetRuntimeSettlesOrganizationCharge(t *testing.T) {
	checkout := os.Getenv("MOMO_CHECKOUT")
	if checkout == "" {
		t.Skip("set MOMO_CHECKOUT to a MoMo source checkout with its dependencies installed")
	}
	checkout, err := filepath.Abs(checkout)
	require.NoError(t, err)
	require.FileExists(t, filepath.Join(checkout, "server", "index.ts"))
	node, err := exec.LookPath("node")
	require.NoError(t, err)
	node, err = filepath.Abs(node)
	require.NoError(t, err)
	script, err := filepath.Abs(filepath.Join("testdata", "momo-runtime-turn.mjs"))
	require.NoError(t, err)

	f := newMomoBudgetGatewayFixture(t)
	db := repository.GetIntegrationDB()
	var slug string
	require.NoError(t, db.QueryRowContext(f.ctx, `UPDATE momo_workspaces SET fleet_host_id=$2 WHERE user_id=$1 RETURNING slug`,
		f.payerID, config.MomoLegacyFleetHostID).Scan(&slug))
	member, err := f.userRepo.GetByID(f.ctx, f.memberID)
	require.NoError(t, err)
	tokens, err := f.auth.GenerateTokenPair(f.ctx, member, "")
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, f.auth.RevokeRefreshToken(f.ctx, tokens.RefreshToken)) })

	sessions := service.NewMomoSessionService(repository.NewMomoWorkspaceRepository(db), f.workspace, f.auth)
	signIn := handler.NewMomoWorkspaceHandler(f.workspace, sessions)
	f.router.POST("/api/v1/momo/session/authorize", gin.HandlerFunc(middleware.NewJWTAuthMiddleware(f.auth, f.users, f.settings, nil)), signIn.Authorize)
	f.router.POST("/api/v1/momo/session/exchange", signIn.Exchange)
	f.router.POST("/api/v1/momo/session/check", signIn.Check)
	portal := httptest.NewTLSServer(f.router)
	t.Cleanup(portal.Close)
	dir := t.TempDir()
	cert := filepath.Join(dir, "portal.pem")
	require.NoError(t, os.WriteFile(cert, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: portal.Certificate().Raw}), 0600))
	ctx, cancel := context.WithTimeout(f.ctx, 45*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, node, "--experimental-strip-types", script, checkout, portal.URL)
	cmd.Cancel = func() error { return cmd.Process.Signal(syscall.SIGTERM) }
	cmd.WaitDelay = 10 * time.Second
	cmd.Dir = dir
	cmd.Env = []string{
		"HOME=" + dir, "USERPROFILE=" + dir, "TMPDIR=" + dir, "OMB_DATA_DIR=" + dir,
		"NODE_EXTRA_CA_CERTS=" + cert, "PATH=" + filepath.Dir(node),
		"MOMO_WORKSPACE_SLUG=" + slug, "MOMO_PANEL_TOKEN=" + tokens.AccessToken,
		"MOMO_MODEL_ID=" + f.credential.ID, "MOMO_MODEL_NAME=" + f.credential.Name, "MOMO_MODEL_KEY=" + f.credential.Key,
	}
	output, err := cmd.CombinedOutput()
	require.NoError(t, err, "%s", output)
	t.Log(strings.TrimSpace(string(output)))
	require.EqualValues(t, 1, f.upstreamCalls.Load())
	require.EqualValues(t, 4096, f.outputCap.Load())

	organizations := service.NewMomoOrganizationService(db, f.workspace)
	charges, err := organizations.RecentModelCharges(f.ctx, f.payerID, 0)
	require.NoError(t, err)
	require.Len(t, charges, 1)
	require.Equal(t, "settled", charges[0].Status)
	require.Equal(t, "0.00005000", charges[0].Amount)
	var usageRows int
	require.NoError(t, db.QueryRowContext(f.ctx, `SELECT count(*) FROM usage_logs
		WHERE user_id=$1 AND stream AND input_tokens=10 AND output_tokens=5 AND settlement_status='settled'`, f.payerID).Scan(&usageRows))
	require.Equal(t, 1, usageRows)
	charge := charges[0]
	chargedAt := charge.At.UTC()
	month := time.Date(chargedAt.Year(), chargedAt.Month(), 1, 0, 0, 0, 0, time.UTC)
	var export bytes.Buffer
	require.NoError(t, organizations.ExportBilling(f.ctx, &export, f.organizationID, member.ID, month))
	rows, err := csv.NewReader(&export).ReadAll()
	require.NoError(t, err)
	require.Equal(t, [][]string{
		{"settlement_id", "operation", "created_at_utc", "charged_usd"},
		{strconv.FormatInt(charge.ID, 10), charge.Operation, chargedAt.Format(time.RFC3339), charge.Amount},
	}, rows)
	for user, expected := range map[int64]string{f.payerID: "99.99995000", f.memberID: "100.00000000"} {
		var amount string
		require.NoError(t, db.QueryRowContext(f.ctx, `SELECT balance::text FROM users WHERE id=$1`, user).Scan(&amount))
		require.Equal(t, expected, amount)
	}
	t.Logf("one SSE call capped at %d tokens; organization ledger and CSV agree on $%s; member balance unchanged", f.outputCap.Load(), charge.Amount)
}
