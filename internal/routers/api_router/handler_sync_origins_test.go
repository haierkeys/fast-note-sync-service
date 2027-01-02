package api_router

import (
	"context"
	"strings"
	"testing"

	"github.com/haierkeys/fast-note-sync-service/internal/app"
	"github.com/haierkeys/fast-note-sync-service/internal/domain"
	domainmocks "github.com/haierkeys/fast-note-sync-service/internal/domain/mocks"
	"github.com/haierkeys/fast-note-sync-service/internal/service"
	svcmocks "github.com/haierkeys/fast-note-sync-service/internal/service/mocks"
	"github.com/haierkeys/fast-note-sync-service/pkg/code"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
)

func TestSyncOriginsRejectInvalidRequestsBeforeLookup(t *testing.T) {
	handler := NewSyncLogHandler(app.NewTestApp(&app.Services{}))
	for _, tc := range []struct {
		uid   int64
		query string
		want  int
	}{
		{0, "vault=A&hashes=1", code.ErrorNotUserAuthToken.Code()},
		{1, "vault=B&hashes=1", code.ErrorAuthTokenScopeRestricted.Code()},
		{1, "hashes=1", code.ErrorInvalidParams.Code()},
		{1, "vault=A", code.ErrorInvalidParams.Code()},
		{1, "vault=A&hashes=1,,3", code.ErrorInvalidParams.Code()},
		{1, "vault=A&hashes=abc", code.ErrorInvalidParams.Code()},
		{1, "vault=A&hashes=2147483648", code.ErrorInvalidParams.Code()},
		{1, "vault=A&hashes=" + strings.Repeat("1,", 96) + "1", code.ErrorInvalidParams.Code()},
	} {
		c, w := newVaultTestContext("GET", "/api/note/origins?"+tc.query, "", tc.uid)
		c.Set("vaults", "A")
		handler.Origins(domain.SyncLogTypeNote)(c)
		assertResponseCode(t, w, tc.want)
	}
}

func TestSyncOriginsUseAuthenticatedUserAndRouteKind(t *testing.T) {
	vaults := new(svcmocks.MockVaultService)
	vaults.On("MustGetID", mock.Anything, int64(7), "A").Return(int64(4), nil).Once()
	repo := new(domainmocks.MockSyncLogRepository)
	repo.On("LatestOrigins", mock.Anything, int64(7), int64(4), domain.SyncLogTypeSetting, []string{"-2147483648", "0", "2147483647"}).
		Return([]domain.SyncOrigin{{Path: "app.json", ClientName: "phone", Action: "modify"}}, nil).Once()
	logs := service.NewSyncLogService(repo, nil)
	defer logs.Shutdown(context.Background())
	handler := NewSyncLogHandler(app.NewTestApp(&app.Services{VaultService: vaults, SyncLogService: logs}))
	c, w := newVaultTestContext("GET", "/api/setting/origins?vault=A&hashes=-2147483648%2C0%2C2147483647&uid=3&vaultId=2&type=note", "", 7)
	c.Set("vaults", "A")
	handler.Origins(domain.SyncLogTypeSetting)(c)
	assertResponseCode(t, w, code.Success.Code())
	require.Equal(t, "no-store", w.Header().Get("Cache-Control"))
	require.Equal(t, map[string]any{"items": []any{map[string]any{
		"path": "app.json", "clientName": "phone", "action": "modify",
	}}}, decodeRes(t, w)["data"])
	vaults.AssertExpectations(t)
	repo.AssertExpectations(t)
}
