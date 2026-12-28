// Package service_test contains black-box tests for the service layer.
// Package service_test 服务层的黑盒测试
package service_test

// gate-ok: B1 本文件判据全部由 testify 的 require/assert 提供（Go 判定模式表未收录 testify 形态 ⇒ 误判为无判据，实为 100% 有判据的回归测试）

import (
	"context"
	"testing"

	"github.com/haierkeys/fast-note-sync-service/internal/domain"
	domainmocks "github.com/haierkeys/fast-note-sync-service/internal/domain/mocks"
	"github.com/haierkeys/fast-note-sync-service/internal/dto"
	"github.com/haierkeys/fast-note-sync-service/internal/service"
	servicemocks "github.com/haierkeys/fast-note-sync-service/internal/service/mocks"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

// ---------------------------------------------------------------------------
// 回归测试：删除操作必须幂等
//
// 背景：客户端在快速创建-删除竞争下会重复发送删除请求；服务端对"已删除"
// （note: GetByPathHashIncludeRecycle 过滤 action='delete'）与"不存在"
// （file: 直接透传 gorm.ErrRecordNotFound）的记录返回错误，而客户端仅在
// 收到删除确认后才清理本地哈希，收到错误不清理 → 本地状态残留 → 每次同步
// 重发 → 无限循环。
//
// 修复：Delete 对"记录不存在"与"已是删除状态"都返回成功（幂等），
// 并用请求参数构造返回 DTO（确认消息的 path/pathHash 必须可被客户端匹配）。
// ---------------------------------------------------------------------------

// TestNoteService_Delete_AlreadyDeleted_IsIdempotent 验证重复删除已删除的笔记返回成功。
// 修复前：GetByPathHashIncludeRecycle(isRecycle=false) 过滤 delete → ErrRecordNotFound → 430。
func TestNoteService_Delete_AlreadyDeleted_IsIdempotent(t *testing.T) {
	noteRepo := new(domainmocks.MockNoteRepository)
	vaultSvc := new(servicemocks.MockVaultService)
	vaultSvc.On("MustGetID", mock.Anything, int64(1), "vault").Return(int64(1), nil)

	deletedNote := &domain.Note{
		ID:               42,
		VaultID:          1,
		Action:           domain.NoteActionDelete,
		Path:             "a.md",
		PathHash:         "h1",
		UpdatedTimestamp: 1000,
	}
	// 修复前代码路径：查询过滤 delete → 找不到
	noteRepo.On("GetByPathHashIncludeRecycle", mock.Anything, "h1", int64(1), int64(1), false).
		Return(nil, gorm.ErrRecordNotFound).Maybe()
	// 修复后代码路径：不过滤 action → 找到已删除记录
	noteRepo.On("GetAllByPathHash", mock.Anything, "h1", int64(1), int64(1)).
		Return(deletedNote, nil).Maybe()

	svc := service.NewNoteService(nil, noteRepo, nil, nil, nil, nil, nil, vaultSvc, nil, nil, nil, nil, nil)
	got, err := svc.Delete(context.Background(), 1, &dto.NoteDeleteRequest{
		Vault: "vault", Path: "a.md", PathHash: "h1",
	})

	require.NoError(t, err, "Bug: 重复删除已删除的笔记应幂等成功，但返回了错误（客户端会无限重试）")
	require.NotNil(t, got, "Bug: 幂等删除应返回非空 DTO（客户端 Ack 匹配需要 path）")
	assert.Equal(t, "a.md", got.Path)
	assert.Equal(t, "h1", got.PathHash)
	// 已删除记录不应被重复写库
	noteRepo.AssertNotCalled(t, "UpdateDelete", mock.Anything, mock.Anything, mock.Anything)
	assert.True(t, got.Unchanged, "Bug: 已删除记录的重复删除必须标记 Unchanged，WS 调用方据此不广播")
}

// TestNoteService_Delete_RecordNotFound_IsIdempotent 验证删除不存在的笔记返回成功。
// 场景：客户端"创建后秒删"，删除请求先于上传完成送达 → 服务端从未有该记录。
func TestNoteService_Delete_RecordNotFound_IsIdempotent(t *testing.T) {
	noteRepo := new(domainmocks.MockNoteRepository)
	vaultSvc := new(servicemocks.MockVaultService)
	vaultSvc.On("MustGetID", mock.Anything, int64(1), "vault").Return(int64(1), nil)

	noteRepo.On("GetByPathHashIncludeRecycle", mock.Anything, "h1", int64(1), int64(1), false).
		Return(nil, gorm.ErrRecordNotFound).Maybe()
	noteRepo.On("GetAllByPathHash", mock.Anything, "h1", int64(1), int64(1)).
		Return(nil, gorm.ErrRecordNotFound).Maybe()

	svc := service.NewNoteService(nil, noteRepo, nil, nil, nil, nil, nil, vaultSvc, nil, nil, nil, nil, nil)
	got, err := svc.Delete(context.Background(), 1, &dto.NoteDeleteRequest{
		Vault: "vault", Path: "a.md", PathHash: "h1",
	})

	require.NoError(t, err, "Bug: 删除不存在的笔记应幂等成功（时序竞争下删除先于上传），但返回了错误")
	require.NotNil(t, got, "Bug: 幂等删除应返回用请求参数构造的 DTO")
	assert.Equal(t, "a.md", got.Path, "幂等返回的 path 必须来自请求参数（客户端按 path 匹配 pending）")
	assert.Equal(t, "h1", got.PathHash)
	assert.True(t, got.Unchanged, "Bug: 删除不存在的记录必须标记 Unchanged，WS 调用方据此不广播")
}

// TestNoteService_Delete_ActiveNote_MarksDeleted 基线：活跃笔记仍走正常删除流程。
func TestNoteService_Delete_ActiveNote_MarksDeleted(t *testing.T) {
	noteRepo := new(domainmocks.MockNoteRepository)
	shareRepo := new(domainmocks.MockUserShareRepository)
	vaultSvc := new(servicemocks.MockVaultService)
	vaultSvc.On("MustGetID", mock.Anything, int64(1), "vault").Return(int64(1), nil)

	activeNote := &domain.Note{
		ID:       42,
		VaultID:  1,
		Action:   domain.NoteActionCreate,
		Path:     "a.md",
		PathHash: "h1",
	}
	noteRepo.On("GetAllByPathHash", mock.Anything, "h1", int64(1), int64(1)).Return(activeNote, nil)
	noteRepo.On("GetByPathHashIncludeRecycle", mock.Anything, "h1", int64(1), int64(1), false).
		Return(activeNote, nil).Maybe()
	noteRepo.On("UpdateDelete", mock.Anything, mock.AnythingOfType("*domain.Note"), int64(1)).Return(nil)
	shareRepo.On("UpdateStatusByRes", mock.Anything, int64(1), "note", int64(42), domain.UserShareStatusRevoked).Return(nil)

	svc := service.NewNoteService(nil, noteRepo, nil, nil, nil, shareRepo, nil, vaultSvc, nil, nil, nil, nil, nil)
	got, err := svc.Delete(context.Background(), 1, &dto.NoteDeleteRequest{
		Vault: "vault", Path: "a.md", PathHash: "h1",
	})

	require.NoError(t, err)
	require.NotNil(t, got)
	assert.Equal(t, string(domain.NoteActionDelete), got.Action, "活跃笔记删除后 action 应为 delete")
	assert.False(t, got.Unchanged, "真实删除必须广播，不得标记 Unchanged")
	noteRepo.AssertCalled(t, "UpdateDelete", mock.Anything, mock.AnythingOfType("*domain.Note"), int64(1))
}

// TestFileService_Delete_RecordNotFound_IsIdempotent 验证删除不存在的文件返回成功。
// 修复前：fileService.Delete 直接透传 gorm.ErrRecordNotFound → 客户端收到 "record not found"。
func TestFileService_Delete_RecordNotFound_IsIdempotent(t *testing.T) {
	fileRepo := new(domainmocks.MockFileRepository)
	vaultSvc := new(servicemocks.MockVaultService)
	vaultSvc.On("MustGetID", mock.Anything, int64(1), "vault").Return(int64(1), nil)

	fileRepo.On("GetByPathHash", mock.Anything, "h2", int64(1), int64(1)).
		Return(nil, gorm.ErrRecordNotFound)

	svc := service.NewFileService(nil, fileRepo, nil, vaultSvc, nil, nil, nil, nil, nil)
	got, err := svc.Delete(context.Background(), 1, &dto.FileDeleteRequest{
		Vault: "vault", Path: "b.png", PathHash: "h2",
	})

	require.NoError(t, err, "Bug: 删除不存在的文件应幂等成功，但返回了错误（客户端会无限重试）")
	require.NotNil(t, got, "Bug: 幂等删除应返回用请求参数构造的 DTO")
	assert.Equal(t, "b.png", got.Path)
	assert.Equal(t, "h2", got.PathHash)
	assert.True(t, got.Unchanged, "Bug: 删除不存在的文件必须标记 Unchanged，WS 调用方据此不广播")
}

// TestFileService_Delete_AlreadyDeleted_IsIdempotent 验证重复删除已删除的文件返回成功。
func TestFileService_Delete_AlreadyDeleted_IsIdempotent(t *testing.T) {
	fileRepo := new(domainmocks.MockFileRepository)
	vaultSvc := new(servicemocks.MockVaultService)
	vaultSvc.On("MustGetID", mock.Anything, int64(1), "vault").Return(int64(1), nil)

	deletedFile := &domain.File{
		ID:       7,
		VaultID:  1,
		Action:   domain.FileActionDelete,
		Path:     "b.png",
		PathHash: "h2",
	}
	fileRepo.On("GetByPathHash", mock.Anything, "h2", int64(1), int64(1)).Return(deletedFile, nil)
	// 修复前路径会重复写库（Update 被调用）；定义为 Maybe 使失败表现为断言失败而非 mock panic
	fileRepo.On("Update", mock.Anything, mock.AnythingOfType("*domain.File"), int64(1)).
		Return(deletedFile, nil).Maybe()

	svc := service.NewFileService(nil, fileRepo, nil, vaultSvc, nil, nil, nil, nil, nil)
	got, err := svc.Delete(context.Background(), 1, &dto.FileDeleteRequest{
		Vault: "vault", Path: "b.png", PathHash: "h2",
	})

	require.NoError(t, err, "Bug: 重复删除已删除的文件应幂等成功")
	require.NotNil(t, got)
	assert.Equal(t, "b.png", got.Path)
	fileRepo.AssertNotCalled(t, "Update", mock.Anything, mock.Anything, mock.Anything)
	assert.True(t, got.Unchanged, "Bug: 已删除文件的重复删除必须标记 Unchanged，WS 调用方据此不广播")
}

// TestFileService_Delete_ActiveFile_NotUnchanged 基线：活跃文件真实删除不标记 Unchanged（需要广播）。
func TestFileService_Delete_ActiveFile_NotUnchanged(t *testing.T) {
	fileRepo := new(domainmocks.MockFileRepository)
	vaultSvc := new(servicemocks.MockVaultService)
	vaultSvc.On("MustGetID", mock.Anything, int64(1), "vault").Return(int64(1), nil)
	vaultSvc.On("UpdateFileStats", mock.Anything, mock.Anything, mock.Anything, mock.Anything, mock.Anything).Return(nil).Maybe()

	activeFile := &domain.File{ID: 7, VaultID: 1, Action: domain.FileActionCreate, Path: "b.png", PathHash: "h2"}
	deleted := *activeFile
	deleted.Action = domain.FileActionDelete
	fileRepo.On("GetByPathHash", mock.Anything, "h2", int64(1), int64(1)).Return(activeFile, nil)
	fileRepo.On("Update", mock.Anything, mock.AnythingOfType("*domain.File"), int64(1)).Return(&deleted, nil)
	fileRepo.On("CountSizeSum", mock.Anything, int64(1), int64(1)).Return(&domain.CountSizeResult{}, nil).Maybe()

	svc := service.NewFileService(nil, fileRepo, nil, vaultSvc, nil, nil, nil, nil, nil)
	got, err := svc.Delete(context.Background(), 1, &dto.FileDeleteRequest{
		Vault: "vault", Path: "b.png", PathHash: "h2",
	})

	require.NoError(t, err)
	require.NotNil(t, got)
	assert.False(t, got.Unchanged, "真实删除必须广播，不得标记 Unchanged")
}

// TestSettingService_Delete_RecordNotFound_IsIdempotent 验证删除不存在的配置返回成功且标记 Unchanged。
func TestSettingService_Delete_RecordNotFound_IsIdempotent(t *testing.T) {
	settingRepo := new(domainmocks.MockSettingRepository)
	vaultSvc := new(servicemocks.MockVaultService)
	vaultSvc.On("MustGetID", mock.Anything, int64(1), "vault").Return(int64(1), nil)
	settingRepo.On("GetByPathHash", mock.Anything, "sh1", int64(1), int64(1)).
		Return(nil, gorm.ErrRecordNotFound)

	svc := service.NewSettingService(settingRepo, vaultSvc, nil, nil)
	got, err := svc.Delete(context.Background(), 1, &dto.SettingDeleteRequest{
		Vault: "vault", Path: "theme", PathHash: "sh1",
	})

	require.NoError(t, err, "Bug: 删除不存在的配置应幂等成功")
	require.NotNil(t, got)
	assert.Equal(t, "theme", got.Path)
	assert.Equal(t, "sh1", got.PathHash)
	assert.True(t, got.Unchanged, "删除不存在的配置必须标记 Unchanged，调用方据此不广播")
}

// TestSettingService_Delete_AlreadyDeleted_IsIdempotent 验证重复删除已删除配置不写库且标记 Unchanged。
func TestSettingService_Delete_AlreadyDeleted_IsIdempotent(t *testing.T) {
	settingRepo := new(domainmocks.MockSettingRepository)
	vaultSvc := new(servicemocks.MockVaultService)
	vaultSvc.On("MustGetID", mock.Anything, int64(1), "vault").Return(int64(1), nil)

	deletedSetting := &domain.Setting{
		ID: 11, VaultID: 1, Action: domain.SettingActionDelete,
		Path: "theme", PathHash: "sh1", UpdatedTimestamp: 1000,
	}
	settingRepo.On("GetByPathHash", mock.Anything, "sh1", int64(1), int64(1)).Return(deletedSetting, nil)
	settingRepo.On("Update", mock.Anything, mock.AnythingOfType("*domain.Setting"), int64(1)).
		Return(deletedSetting, nil).Maybe()

	svc := service.NewSettingService(settingRepo, vaultSvc, nil, nil)
	got, err := svc.Delete(context.Background(), 1, &dto.SettingDeleteRequest{
		Vault: "vault", Path: "theme", PathHash: "sh1",
	})

	require.NoError(t, err)
	require.NotNil(t, got)
	assert.Equal(t, "theme", got.Path)
	assert.Equal(t, domain.SettingActionDelete, domain.SettingAction(got.Action))
	assert.True(t, got.Unchanged, "已删除配置的重复删除必须标记 Unchanged，调用方据此不广播")
	settingRepo.AssertNotCalled(t, "Update", mock.Anything, mock.Anything, mock.Anything)
}

// TestSettingService_Delete_ActiveSetting_NotUnchanged 基线：活跃配置真实删除不标记 Unchanged。
func TestSettingService_Delete_ActiveSetting_NotUnchanged(t *testing.T) {
	settingRepo := new(domainmocks.MockSettingRepository)
	vaultSvc := new(servicemocks.MockVaultService)
	vaultSvc.On("MustGetID", mock.Anything, int64(1), "vault").Return(int64(1), nil)

	activeSetting := &domain.Setting{
		ID: 11, VaultID: 1, Action: domain.SettingActionCreate,
		Path: "theme", PathHash: "sh1",
	}
	settingRepo.On("GetByPathHash", mock.Anything, "sh1", int64(1), int64(1)).Return(activeSetting, nil)
	settingRepo.On("Update", mock.Anything, mock.AnythingOfType("*domain.Setting"), int64(1)).
		Return(activeSetting, nil)

	svc := service.NewSettingService(settingRepo, vaultSvc, nil, nil)
	got, err := svc.Delete(context.Background(), 1, &dto.SettingDeleteRequest{
		Vault: "vault", Path: "theme", PathHash: "sh1",
	})

	require.NoError(t, err)
	require.NotNil(t, got)
	assert.False(t, got.Unchanged, "真实删除必须广播，不得标记 Unchanged")
	settingRepo.AssertCalled(t, "Update", mock.Anything, mock.AnythingOfType("*domain.Setting"), int64(1))
}

// ---------------------------------------------------------------------------
// 目录（folder）删除幂等：2026-10-14 补齐
//
// 背景：note/file 幂等化上线后，服务端仍在持续报
//   websocket_router.folder.FolderDelete.Delete {"error": "Folder does not exist"}
//   （长期持续，且是运维巡检里 FNS 日志告警的来源）。
// 根因：folderService.Delete 对 gorm.ErrRecordNotFound 直接返回 445，而 WS 层出错时
//   **不发 FolderDeleteAck** —— 客户端删的是"服务端从未登记过"的目录（目录在客户端
//   未运行期间创建，或创建-删除落在客户端延迟窗口内被合并），于是这次删除永远拿不到确认。
// 修复：与 note/file 同一套语义——记录不存在 ⇒ 用请求参数构造成功 DTO；
//   已是删除状态 ⇒ 不重复写库直接返回。
// ---------------------------------------------------------------------------

// TestFolderService_Delete_RecordNotFound_IsIdempotent 验证删除服务端不存在的目录返回成功。
// 修复前：返回 code.ErrorFolderNotFound(445) → WS 层 respondError，无 Ack、日志持续 ERROR。
func TestFolderService_Delete_RecordNotFound_IsIdempotent(t *testing.T) {
	folderRepo := new(domainmocks.MockFolderRepository)
	vaultSvc := new(servicemocks.MockVaultService)
	vaultSvc.On("MustGetID", mock.Anything, int64(1), "vault").Return(int64(1), nil)

	folderRepo.On("GetByPathHash", mock.Anything, "h3", int64(1), int64(1)).
		Return(nil, gorm.ErrRecordNotFound)

	svc := service.NewFolderService(folderRepo, nil, nil, vaultSvc, nil, nil, nil, nil)
	got, err := svc.Delete(context.Background(), 1, &dto.FolderDeleteRequest{
		Vault: "vault", Path: "Projects/Sub", PathHash: "h3",
	})

	require.NoError(t, err, "Bug: 删除服务端不存在的目录应幂等成功，否则该删除永远拿不到 FolderDeleteAck")
	require.NotNil(t, got, "Bug: 幂等删除应返回用请求参数构造的 DTO")
	assert.Equal(t, "Projects/Sub", got.Path, "幂等返回的 path 必须来自请求参数（客户端按 path 匹配 pending）")
	assert.Equal(t, "h3", got.PathHash)
	assert.True(t, got.Unchanged, "删除不存在的目录必须标记 Unchanged，调用方据此不广播")
	folderRepo.AssertNotCalled(t, "Update", mock.Anything, mock.Anything, mock.Anything)
}

// TestFolderService_Delete_AlreadyDeleted_IsIdempotent 验证重复删除已删除的目录返回成功且不重复写库。
func TestFolderService_Delete_AlreadyDeleted_IsIdempotent(t *testing.T) {
	folderRepo := new(domainmocks.MockFolderRepository)
	vaultSvc := new(servicemocks.MockVaultService)
	vaultSvc.On("MustGetID", mock.Anything, int64(1), "vault").Return(int64(1), nil)

	deletedFolder := &domain.Folder{
		ID:               9,
		VaultID:          1,
		Action:           domain.FolderActionDelete,
		Path:             "Projects/Sub",
		PathHash:         "h3",
		UpdatedTimestamp: 1000,
	}
	folderRepo.On("GetByPathHash", mock.Anything, "h3", int64(1), int64(1)).Return(deletedFolder, nil)
	// 修复前路径会重复写库（Update 被调用）；定义为 Maybe 使失败表现为断言失败而非 mock panic
	folderRepo.On("Update", mock.Anything, mock.AnythingOfType("*domain.Folder"), int64(1)).
		Return(deletedFolder, nil).Maybe()

	svc := service.NewFolderService(folderRepo, nil, nil, vaultSvc, nil, nil, nil, nil)
	got, err := svc.Delete(context.Background(), 1, &dto.FolderDeleteRequest{
		Vault: "vault", Path: "Projects/Sub", PathHash: "h3",
	})

	require.NoError(t, err, "Bug: 重复删除已删除的目录应幂等成功")
	require.NotNil(t, got)
	assert.Equal(t, "Projects/Sub", got.Path)
	assert.True(t, got.Unchanged, "已删除目录的重复删除必须标记 Unchanged，调用方据此不广播")
	folderRepo.AssertNotCalled(t, "Update", mock.Anything, mock.Anything, mock.Anything)
}

// TestFolderService_Delete_ActiveFolder_MarksDeleted 基线：活跃目录仍走正常删除流程（写库 + 记 sync_log）。
func TestFolderService_Delete_ActiveFolder_MarksDeleted(t *testing.T) {
	folderRepo := new(domainmocks.MockFolderRepository)
	vaultSvc := new(servicemocks.MockVaultService)
	vaultSvc.On("MustGetID", mock.Anything, int64(1), "vault").Return(int64(1), nil)

	activeFolder := &domain.Folder{
		ID:       9,
		VaultID:  1,
		Action:   domain.FolderActionCreate,
		Path:     "Projects/Sub",
		PathHash: "h3",
	}
	folderRepo.On("GetByPathHash", mock.Anything, "h3", int64(1), int64(1)).Return(activeFolder, nil)
	folderRepo.On("Update", mock.Anything, mock.AnythingOfType("*domain.Folder"), int64(1)).
		Return(activeFolder, nil)

	svc := service.NewFolderService(folderRepo, nil, nil, vaultSvc, nil, nil, nil, nil)
	got, err := svc.Delete(context.Background(), 1, &dto.FolderDeleteRequest{
		Vault: "vault", Path: "Projects/Sub", PathHash: "h3",
	})

	require.NoError(t, err)
	require.NotNil(t, got)
	assert.Equal(t, string(domain.FolderActionDelete), got.Action, "活跃目录删除后 action 应为 delete")
	assert.False(t, got.Unchanged, "真实删除必须广播，不得标记 Unchanged")
	folderRepo.AssertCalled(t, "Update", mock.Anything, mock.AnythingOfType("*domain.Folder"), int64(1))
}
