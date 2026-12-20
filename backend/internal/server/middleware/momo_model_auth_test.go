package middleware

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
)

type momoModelAccessFunc func(context.Context, *service.APIKey, string) error

func (a momoModelAccessFunc) AuthorizeMomoModel(ctx context.Context, key *service.APIKey, modelID string) error {
	return a(ctx, key, modelID)
}

func TestMomoModelRequestScope(t *testing.T) {
	key := &service.APIKey{Key: service.MomoModelKeyPrefix + strings.Repeat("a", 43), DesktopCredentialType: service.DesktopCredentialTypeDevice, DesktopDeviceID: "m-" + strings.Repeat("a", 24)}
	for _, test := range []struct {
		name, path, model, operation string
		policy                       error
		status                       int
		checked                      bool
	}{
		{"allowed", "/v1/chat/completions", "selected", uuid.NewString(), nil, 200, true},
		{"denied by current entitlement", "/v1/chat/completions", "selected", uuid.NewString(), service.ErrMomoHostingRequired, 403, true},
		{"missing operation", "/v1/chat/completions", "selected", "", nil, 400, false},
		{"missing model", "/v1/chat/completions", "", uuid.NewString(), nil, 400, false},
		{"image", "/v1/images/generations", "selected", uuid.NewString(), nil, 403, false},
		{"alias", "/chat/completions", "selected", uuid.NewString(), nil, 403, false},
	} {
		t.Run(test.name, func(t *testing.T) {
			w := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(w)
			c.Request = httptest.NewRequest(http.MethodPost, test.path, nil)
			if test.model != "" {
				c.Request.Header.Set("X-Aino-Model-ID", test.model)
			}
			if test.operation != "" {
				c.Request.Header.Set("X-Aino-Operation-ID", test.operation)
			}
			checked := false
			authorizer := momoModelAccessFunc(func(_ context.Context, authKey *service.APIKey, id string) error {
				checked = true
				require.Same(t, key, authKey)
				require.Equal(t, test.model, id)
				return test.policy
			})
			require.Equal(t, test.status == 200, enforceMomoModel(c, key, authorizer))
			require.Equal(t, test.status, w.Code)
			require.Equal(t, test.checked, checked)
		})
	}
}
