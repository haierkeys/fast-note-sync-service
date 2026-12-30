package routers

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/creasty/defaults"
	"github.com/gin-gonic/gin"
	"github.com/go-playground/locales/en"
	ut "github.com/go-playground/universal-translator"
	"github.com/haierkeys/fast-note-sync-service/internal/app"
	"github.com/haierkeys/fast-note-sync-service/internal/domain"
	"github.com/haierkeys/fast-note-sync-service/internal/service"
	pkgapp "github.com/haierkeys/fast-note-sync-service/pkg/app"
	"github.com/haierkeys/fast-note-sync-service/pkg/code"
	"github.com/stretchr/testify/require"
)

type upgradeRouteTokens struct {
	service.TokenService
}

func (s *upgradeRouteTokens) GetActiveToken(_ context.Context, uid int64, tokenID int64) (*domain.AuthToken, error) {
	return &domain.AuthToken{ID: tokenID, UID: uid, IssueType: 1, ClientType: "webgui", Scope: "p:* c:* f:*"}, nil
}

func (s *upgradeRouteTokens) RecordAccessLog(context.Context, *domain.AuthTokenLog) error {
	return nil
}

func TestUpgradeRoutesAuthAndAdminPolicy(t *testing.T) {
	gin.SetMode(gin.TestMode)
	a := app.NewTestApp(&app.Services{TokenService: &upgradeRouteTokens{}})
	a.Repositories = &app.Repositories{}
	require.NoError(t, defaults.Set(a.Config()))
	a.Config().User.AdminUID = 1
	a.Config().Security.AuthTokenKey = "test-key"
	wss := pkgapp.NewWebsocketServer(pkgapp.WSConfig{}, a)
	r := gin.New()
	locale := en.New()
	registerAPIRoutes(r, a, wss, ut.New(locale, locale))

	tm := pkgapp.NewTokenManager(pkgapp.TokenConfig{SecretKey: "test-key"})
	adminToken, err := tm.Generate(1, "admin", "", 1, "")
	require.NoError(t, err)
	nonAdminToken, err := tm.Generate(2, "user", "", 2, "")
	require.NoError(t, err)

	for _, tc := range []struct {
		name   string
		method string
		path   string
		token  string
		want   int
	}{
		{"unauthenticated status", http.MethodGet, "/api/admin/upgrade/status", "", code.ErrorNotUserAuthToken.Code()},
		{"unauthenticated cancel", http.MethodPost, "/api/admin/upgrade/cancel?id=stale", "", code.ErrorNotUserAuthToken.Code()},
		{"non-admin status", http.MethodGet, "/api/admin/upgrade/status", nonAdminToken, code.ErrorUserIsNotAdmin.Code()},
		{"non-admin cancel", http.MethodPost, "/api/admin/upgrade/cancel?id=stale", nonAdminToken, code.ErrorUserIsNotAdmin.Code()},
		{"admin status", http.MethodGet, "/api/admin/upgrade/status", adminToken, code.Success.Code()},
		{"admin cancel stale", http.MethodPost, "/api/admin/upgrade/cancel?id=stale", adminToken, code.Failed.Code()},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w := httptest.NewRecorder()
			req := httptest.NewRequest(tc.method, tc.path, nil)
			req.Header.Set("X-Client", "WebGUI")
			if tc.token != "" {
				req.Header.Set("Authorization", "Bearer "+tc.token)
			}
			r.ServeHTTP(w, req)
			require.Equal(t, http.StatusOK, w.Code)
			var res pkgapp.Res
			require.NoError(t, json.Unmarshal(w.Body.Bytes(), &res))
			require.Equal(t, tc.want, res.Code, w.Body.String())
			if tc.token != "" {
				require.Equal(t, "no-store", w.Header().Get("Cache-Control"))
			}
		})
	}
}
