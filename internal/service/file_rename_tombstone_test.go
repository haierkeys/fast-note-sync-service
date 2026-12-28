// Package service_test contains black-box tests for the service layer.
// Package service_test 服务层的黑盒测试
package service_test

import (
	"context"
	"errors"
	"testing"

	"github.com/haierkeys/fast-note-sync-service/internal/domain"
	domainmocks "github.com/haierkeys/fast-note-sync-service/internal/domain/mocks"
	"github.com/haierkeys/fast-note-sync-service/internal/dto"
	"github.com/haierkeys/fast-note-sync-service/internal/service"
	servicemocks "github.com/haierkeys/fast-note-sync-service/internal/service/mocks"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

// ---------------------------------------------------------------------------
// 回归测试：目录移动/反复移动场景下 fileService.Rename 的墓碑行优先级（#312）
//
// 背景：目录移动时客户端为每个子附件发 FileRename；服务端 Rename 在旧路径写
// action=delete + rename=1 的墓碑行、在新路径写活跃行。反复移动后同一 path_hash
// 常同时存在墓碑行与活跃行，而 GetByPathHash 是无 ORDER BY 的 First()，命中哪行
// 不确定。命中墓碑行时其陈旧 ContentHash/SavePath/Size 会被复制进新路径行，
// 新行指向错误内容，其它端下载到张冠李戴的附件。
// ---------------------------------------------------------------------------

func fileTombstoneFixture() *domain.File {
	return &domain.File{
		ID:               41,
		VaultID:          1,
		Action:           domain.FileActionDelete,
		Rename:           1,
		Path:             "测试1/image/a.png",
		PathHash:         "oldh",
		ContentHash:      "stalehash",
		SavePath:         "files/41.dat",
		Size:             999,
		Ctime:            100,
		Mtime:            100,
		UpdatedTimestamp: 1000,
	}
}

func fileLiveRowFixture() *domain.File {
	return &domain.File{
		ID:               42,
		VaultID:          1,
		Action:           domain.FileActionCreate,
		Path:             "测试1/image/a.png",
		PathHash:         "oldh",
		ContentHash:      "realhash",
		SavePath:         "files/42.dat",
		Size:             5,
		Ctime:            200,
		Mtime:            200,
		UpdatedTimestamp: 2000,
	}
}

// TestFileService_Rename_PrefersLiveRowOverTombstone（#312 根因）
// 旧路径同时存在墓碑行与活跃行时，Rename 必须作用于活跃行；
// 修复前 GetByPathHash 无序 First 可能命中墓碑行，把墓碑行的陈旧
// ContentHash/SavePath/Size 复制进新路径行。
func TestFileService_Rename_PrefersLiveRowOverTombstone(t *testing.T) {
	fileRepo := new(domainmocks.MockFileRepository)
	vaultSvc := new(servicemocks.MockVaultService)
	folderSvc := new(servicemocks.MockFolderService)

	vaultSvc.On("MustGetID", mock.Anything, int64(1), "vault").Return(int64(1), nil)
	// 新路径无记录
	fileRepo.On("GetByPathHash", mock.Anything, "newh", int64(1), int64(1)).
		Return(nil, gorm.ErrRecordNotFound)
	// 旧路径：First 命中墓碑行
	fileRepo.On("GetByPathHash", mock.Anything, "oldh", int64(1), int64(1)).
		Return(fileTombstoneFixture(), nil)
	// 回退：列出全部行，服务层必须从中挑活跃行
	fileRepo.On("ListByPathHash", mock.Anything, "oldh", int64(1), int64(1)).
		Return([]*domain.File{fileTombstoneFixture(), fileLiveRowFixture()}, nil)

	folderSvc.On("EnsurePathFID", mock.Anything, int64(1), int64(1), mock.Anything).Return(int64(0), nil).Maybe()
	folderSvc.On("CleanupEmptyAncestors", mock.Anything, int64(1), int64(1), mock.Anything).Return(nil).Maybe()
	folderSvc.On("SyncResourceFID", mock.Anything, mock.Anything, mock.Anything, mock.Anything, mock.Anything).Return(nil).Maybe()

	var updatedOld, createdNew *domain.File
	fileRepo.On("Update", mock.Anything, mock.MatchedBy(func(f *domain.File) bool {
		updatedOld = f
		return f.ID == 42 // 必须作用于活跃行
	}), int64(1)).Return(fileLiveRowFixture(), nil)
	created := &domain.File{ID: 50, VaultID: 1, Action: domain.FileActionCreate, Path: "image/a.png", PathHash: "newh", ContentHash: "realhash", SavePath: "files/42.dat", Size: 5}
	fileRepo.On("Create", mock.Anything, mock.MatchedBy(func(f *domain.File) bool {
		createdNew = f
		return f.ContentHash == "realhash" && f.Size == 5
	}), int64(1)).Return(created, nil)

	svc := service.NewFileService(nil, fileRepo, nil, vaultSvc, folderSvc, nil, nil, nil, nil)

	_, _, err := svc.Rename(context.Background(), 1, &dto.FileRenameRequest{
		Vault:       "vault",
		OldPath:     "测试1/image/a.png",
		OldPathHash: "oldh",
		Path:        "image/a.png",
		PathHash:    "newh",
	})

	require.NoError(t, err, "Bug: 墓碑行与活跃行并存时 rename 必须成功")
	require.NotNil(t, updatedOld, "旧路径行必须被标记删除")
	require.Equal(t, domain.FileActionDelete, updatedOld.Action)
	require.NotNil(t, createdNew, "新路径行必须被创建")
	require.Equal(t, "realhash", createdNew.ContentHash,
		"Bug: 新行必须携带活跃行的 ContentHash，修复前可能复制墓碑行的陈旧内容（#312）")
	require.Equal(t, "files/42.dat", createdNew.SavePath,
		"Bug: 新行必须携带活跃行的 SavePath，修复前可能指向墓碑行内容（#312）")
	require.Equal(t, int64(5), createdNew.Size,
		"Bug: 新行必须携带活跃行的 Size，修复前可能复制墓碑行的陈旧大小（#312）")
}

// TestFileService_Rename_TombstoneListErrorAborts
// 命中墓碑行后列出同一路径全部行失败时，应返回数据库查询错误并中止，
// 不得继续把不确定的行写入新路径。
func TestFileService_Rename_TombstoneListErrorAborts(t *testing.T) {
	fileRepo := new(domainmocks.MockFileRepository)
	vaultSvc := new(servicemocks.MockVaultService)
	folderSvc := new(servicemocks.MockFolderService)

	vaultSvc.On("MustGetID", mock.Anything, int64(1), "vault").Return(int64(1), nil)
	fileRepo.On("GetByPathHash", mock.Anything, "newh", int64(1), int64(1)).
		Return(nil, gorm.ErrRecordNotFound)
	fileRepo.On("GetByPathHash", mock.Anything, "oldh", int64(1), int64(1)).
		Return(fileTombstoneFixture(), nil)
	fileRepo.On("ListByPathHash", mock.Anything, "oldh", int64(1), int64(1)).
		Return(nil, errors.New("db lookup failed"))

	svc := service.NewFileService(nil, fileRepo, nil, vaultSvc, folderSvc, nil, nil, nil, nil)

	_, _, err := svc.Rename(context.Background(), 1, &dto.FileRenameRequest{
		Vault:       "vault",
		OldPath:     "测试1/image/a.png",
		OldPathHash: "oldh",
		Path:        "image/a.png",
		PathHash:    "newh",
	})

	require.Error(t, err, "墓碑回退查询失败必须返回错误")
	fileRepo.AssertNotCalled(t, "Update", mock.Anything, mock.Anything, mock.Anything)
	fileRepo.AssertNotCalled(t, "Create", mock.Anything, mock.Anything, mock.Anything)
	folderSvc.AssertNotCalled(t, "EnsurePathFID", mock.Anything, mock.Anything, mock.Anything, mock.Anything)
}

// TestFileService_Rename_ActiveOldRowSkipsFallback
// 正常活跃旧行不应触发墓碑回退查询，保持原有 rename 行为。
func TestFileService_Rename_ActiveOldRowSkipsFallback(t *testing.T) {
	fileRepo := new(domainmocks.MockFileRepository)
	vaultSvc := new(servicemocks.MockVaultService)
	folderSvc := new(servicemocks.MockFolderService)

	vaultSvc.On("MustGetID", mock.Anything, int64(1), "vault").Return(int64(1), nil)
	fileRepo.On("GetByPathHash", mock.Anything, "newh", int64(1), int64(1)).
		Return(nil, gorm.ErrRecordNotFound)
	fileRepo.On("GetByPathHash", mock.Anything, "oldh", int64(1), int64(1)).
		Return(fileLiveRowFixture(), nil)

	folderSvc.On("EnsurePathFID", mock.Anything, int64(1), int64(1), mock.Anything).Return(int64(0), nil).Maybe()
	folderSvc.On("CleanupEmptyAncestors", mock.Anything, int64(1), int64(1), mock.Anything).Return(nil).Maybe()
	folderSvc.On("SyncResourceFID", mock.Anything, mock.Anything, mock.Anything, mock.Anything, mock.Anything).Return(nil).Maybe()

	fileRepo.On("Update", mock.Anything, mock.AnythingOfType("*domain.File"), int64(1)).
		Return(fileLiveRowFixture(), nil)
	fileRepo.On("Create", mock.Anything, mock.AnythingOfType("*domain.File"), int64(1)).
		Return(&domain.File{ID: 51, VaultID: 1, Action: domain.FileActionCreate, Path: "image/a.png", PathHash: "newh"}, nil)

	svc := service.NewFileService(nil, fileRepo, nil, vaultSvc, folderSvc, nil, nil, nil, nil)

	_, _, err := svc.Rename(context.Background(), 1, &dto.FileRenameRequest{
		Vault:       "vault",
		OldPath:     "测试1/image/a.png",
		OldPathHash: "oldh",
		Path:        "image/a.png",
		PathHash:    "newh",
	})

	require.NoError(t, err)
	fileRepo.AssertNotCalled(t, "ListByPathHash", mock.Anything, mock.Anything, mock.Anything, mock.Anything)
}
