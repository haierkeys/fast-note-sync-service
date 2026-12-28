package websocket_router

import (
	"errors"
	"testing"
	"time"

	"github.com/haierkeys/fast-note-sync-service/internal/app"
	"github.com/haierkeys/fast-note-sync-service/internal/dto"
	svcmocks "github.com/haierkeys/fast-note-sync-service/internal/service/mocks"
	pkgapp "github.com/haierkeys/fast-note-sync-service/pkg/app"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
)

// newFolderSyncTestApp builds a minimal App with mocked FolderService and VaultService.
// The mock WithClient returns itself so GetFolderService passes calls through to the mock.
// newFolderSyncTestApp 构造注入 mock FolderService 和 VaultService 的最小 App。
// mock 的 WithClient 返回自身，使 GetFolderService 透传到 mock。
func newFolderSyncTestApp(folderSvc *svcmocks.MockFolderService, vaultSvc *svcmocks.MockVaultService) *app.App {
	folderSvc.On("WithClient", mock.Anything, mock.Anything, mock.Anything).Return(folderSvc).Maybe()
	return app.NewTestApp(&app.Services{
		FolderService: folderSvc,
		VaultService:  vaultSvc,
	})
}

// assertNoOtherMessage verifies that no broadcast frame arrives on the peer channel.
// assertNoOtherMessage 断言对端通道未收到任何广播消息。
func assertNoOtherMessage(t *testing.T, messages <-chan string) {
	t.Helper()
	select {
	case msg := <-messages:
		t.Fatalf("unexpected broadcast message: %s", msg)
	case <-time.After(100 * time.Millisecond):
	}
}

// TestFolderSync_TombstoneNotRevivedByClientReport verifies that a stale client report
// for a server-deleted folder is skipped without calling UpdateOrCreate or broadcasting.
// TestFolderSync_TombstoneNotRevivedByClientReport 验证服务端已判定为陈旧复活的目录
// 在客户端上报时被跳过，不调用 UpdateOrCreate 也不向其他端广播。
func TestFolderSync_TombstoneNotRevivedByClientReport(t *testing.T) {
	folderSvc := new(svcmocks.MockFolderService)
	vaultSvc := new(svcmocks.MockVaultService)
	vaultSvc.On("GetOrCreate", mock.Anything, int64(1), "vault").Return(nil, nil)

	folderSvc.On("ListByUpdatedTimestamp", mock.Anything, int64(1), "vault", int64(0)).
		Return([]*dto.FolderDTO{}, nil)
	folderSvc.On("IsStaleRevive", mock.Anything, int64(1), "vault", "ghosthash", int64(1)).
		Return(true, nil)

	testApp := newFolderSyncTestApp(folderSvc, vaultSvc)
	h := NewFolderWSHandler(testApp)
	c, originMessages := newSyncDeletePeer(t, testApp)
	other, otherMessages := newSyncDeletePeer(t, testApp)
	c.UserClients = pkgapp.ConnStorage{nil: other}

	h.doFolderSync(c, &dto.FolderSyncRequest{
		Context: "ctx-1",
		Vault:   "vault",
		Folders: []dto.FolderSyncCheckRequest{
			{Path: "ghost", PathHash: "ghosthash", Mtime: 1},
		},
	})

	_ = syncDeleteMessage(t, originMessages, FolderSyncEnd)
	assertNoOtherMessage(t, otherMessages)
	folderSvc.AssertNotCalled(t, "UpdateOrCreate", mock.Anything, mock.Anything, mock.Anything)
	folderSvc.AssertExpectations(t)
}

// TestFolderSync_TombstoneCheckErrorSkipsRevive verifies that when IsStaleRevive returns
// an error, doFolderSync skips the folder conservatively instead of calling UpdateOrCreate
// and broadcasting FolderSyncModify.
// TestFolderSync_TombstoneCheckErrorSkipsRevive 验证 IsStaleRevive 查询出错时，
// doFolderSync 保守跳过该目录，不调用 UpdateOrCreate 也不广播 FolderSyncModify。
func TestFolderSync_TombstoneCheckErrorSkipsRevive(t *testing.T) {
	folderSvc := new(svcmocks.MockFolderService)
	vaultSvc := new(svcmocks.MockVaultService)
	vaultSvc.On("GetOrCreate", mock.Anything, int64(1), "vault").Return(nil, nil)

	folderSvc.On("ListByUpdatedTimestamp", mock.Anything, int64(1), "vault", int64(0)).
		Return([]*dto.FolderDTO{}, nil)
	folderSvc.On("IsStaleRevive", mock.Anything, int64(1), "vault", "ghosthash", int64(1)).
		Return(false, errors.New("db lookup failed"))

	testApp := newFolderSyncTestApp(folderSvc, vaultSvc)
	h := NewFolderWSHandler(testApp)
	c, originMessages := newSyncDeletePeer(t, testApp)
	other, otherMessages := newSyncDeletePeer(t, testApp)
	c.UserClients = pkgapp.ConnStorage{nil: other}

	h.doFolderSync(c, &dto.FolderSyncRequest{
		Context: "ctx-1",
		Vault:   "vault",
		Folders: []dto.FolderSyncCheckRequest{
			{Path: "ghost", PathHash: "ghosthash", Mtime: 1},
		},
	})

	_ = syncDeleteMessage(t, originMessages, FolderSyncEnd)
	assertNoOtherMessage(t, otherMessages)
	folderSvc.AssertNotCalled(t, "UpdateOrCreate", mock.Anything, mock.Anything, mock.Anything,
		"IsStaleRevive error must skip folder instead of reviving tombstone")
	folderSvc.AssertExpectations(t)
}

// TestFolderSync_FreshFolderStillCreated verifies that a non-stale folder report still
// calls UpdateOrCreate and broadcasts FolderSyncModify to other connected clients.
// TestFolderSync_FreshFolderStillCreated 验证非陈旧目录上报仍照常调用 UpdateOrCreate
// 并向其他已连接客户端广播 FolderSyncModify。
func TestFolderSync_FreshFolderStillCreated(t *testing.T) {
	folderSvc := new(svcmocks.MockFolderService)
	vaultSvc := new(svcmocks.MockVaultService)
	vaultSvc.On("GetOrCreate", mock.Anything, int64(1), "vault").Return(nil, nil)

	folderSvc.On("ListByUpdatedTimestamp", mock.Anything, int64(1), "vault", int64(0)).
		Return([]*dto.FolderDTO{}, nil)
	folderSvc.On("IsStaleRevive", mock.Anything, int64(1), "vault", "okhash", int64(1)).
		Return(false, nil)
	folderSvc.On("UpdateOrCreate", mock.Anything, int64(1), mock.AnythingOfType("*dto.FolderCreateRequest")).
		Return(&dto.FolderDTO{Path: "ok", PathHash: "okhash"}, nil)

	testApp := newFolderSyncTestApp(folderSvc, vaultSvc)
	h := NewFolderWSHandler(testApp)
	c, originMessages := newSyncDeletePeer(t, testApp)
	other, otherMessages := newSyncDeletePeer(t, testApp)
	c.UserClients = pkgapp.ConnStorage{nil: other}

	h.doFolderSync(c, &dto.FolderSyncRequest{
		Context: "ctx-2",
		Vault:   "vault",
		Folders: []dto.FolderSyncCheckRequest{
			{Path: "ok", PathHash: "okhash", Mtime: 1},
		},
	})

	_ = syncDeleteMessage(t, originMessages, FolderSyncEnd)
	broadcast := syncDeleteMessage(t, otherMessages, FolderSyncModify)
	data, ok := broadcast["data"].(map[string]any)
	require.True(t, ok)
	require.Equal(t, "ok", data["path"])
	require.Equal(t, "okhash", data["pathHash"])
	folderSvc.AssertCalled(t, "UpdateOrCreate", mock.Anything, int64(1), mock.AnythingOfType("*dto.FolderCreateRequest"))
	folderSvc.AssertExpectations(t)
}
