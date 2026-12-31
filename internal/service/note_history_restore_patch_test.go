// Package service_test contains black-box tests for the service layer.
// Package service_test 服务层的黑盒测试
package service_test

import (
	"context"
	"testing"

	"github.com/haierkeys/fast-note-sync-service/internal/domain"
	domainmocks "github.com/haierkeys/fast-note-sync-service/internal/domain/mocks"
	"github.com/haierkeys/fast-note-sync-service/internal/service"
	servicemocks "github.com/haierkeys/fast-note-sync-service/internal/service/mocks"
	"github.com/haierkeys/fast-note-sync-service/pkg/code"
	"github.com/sergi/go-diff/diffmatchpatch"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
	"go.uber.org/zap"
)

// restoreFixture 构造 RestoreFromHistory 黑盒测试所需的依赖桩与真实服务入口。
// restoreFixture builds the mock dependencies and a real service entry for RestoreFromHistory black-box tests.
func restoreFixture(t *testing.T, history *domain.NoteHistory, note *domain.Note) (service.NoteHistoryService, *domainmocks.MockNoteRepository) {
	t.Helper()
	noteRepo := new(domainmocks.MockNoteRepository)
	historyRepo := new(domainmocks.MockNoteHistoryRepository)

	historyRepo.On("GetByID", mock.Anything, history.ID, int64(9)).Return(history, nil)
	noteRepo.On("GetByID", mock.Anything, note.ID, int64(9)).Return(note, nil)

	// 恢复成功后的尾部流程（ProcessDelay 及异步通知）使用宽松桩，失败路径不会走到这里。
	// Loose stubs for the tail flow (ProcessDelay and async notifications) after a successful restore;
	// the failure paths never reach them.
	historyRepo.On("GetLatestVersion", mock.Anything, note.ID, int64(9)).Return(int64(2), nil).Maybe()
	historyRepo.On("Create", mock.Anything, mock.AnythingOfType("*domain.NoteHistory"), int64(9)).Return(&domain.NoteHistory{ID: 1}, nil).Maybe()
	noteRepo.On("UpdateSnapshot", mock.Anything, mock.Anything, mock.Anything, mock.Anything, mock.Anything, mock.Anything).Return(nil).Maybe()

	folderSvc := new(servicemocks.MockFolderService)
	noteSvc := new(servicemocks.MockNoteService)
	folderSvc.On("SyncResourceFID", mock.Anything, mock.Anything, mock.Anything, mock.Anything, mock.Anything).Return(nil).Maybe()
	noteSvc.On("CountSizeSum", mock.Anything, mock.Anything, mock.Anything).Return(nil).Maybe()
	noteSvc.On("UpdateNoteLinks", mock.Anything, mock.Anything, mock.Anything, mock.Anything, mock.Anything).Maybe()

	keepUnlimited := 0
	return service.NewNoteHistoryService(historyRepo, noteRepo, nil, nil, folderSvc, noteSvc, nil, nil, zap.NewNop(), &service.AppServiceConfig{HistoryKeepVersions: &keepUnlimited}), noteRepo
}

func TestNoteHistoryService_RestoreFromHistory_Patch(t *testing.T) {
	dmp := diffmatchpatch.New()
	makePatch := func(from, to string) string { return dmp.PatchToText(dmp.PatchMake(from, to)) }
	// 首段可用，下一段的上下文已丢失。确保失败用例确实走到部分应用，而不是解析失败。
	partial := "@@ -1,4 +1,7 @@\n-keep\n+changed\n@@ -99,7 +99,1 @@\n-missing\n+x\n"
	parts, err := dmp.PatchFromText(partial)
	require.NoError(t, err)
	_, applied := dmp.PatchApply(parts, "keep")
	require.Equal(t, []bool{true, false}, applied)
	for _, tc := range []struct {
		name, snapshot, patch, want string
		valid                       bool
	}{
		{"normal", "old body", makePatch("old body", "new body"), "new body", true},
		{"clear", "删除正文\n", makePatch("删除正文\n", ""), "", true},
		{"create", "", makePatch("", "新笔记"), "新笔记", true},
		{"snapshot only", "snapshot", "", "snapshot", true},
		{"missing snapshot and patch", "", "", "", false},
		{"invalid snapshot", "\xff\xfe", "", "", false},
		{"invalid patch", "abc", "not a patch", "", false},
		{"partial", "keep", partial, "", false},
		{"truncated replacement", "abc", "@@ -1,3 +1,3 @@\n-abc\n", "", false},
		{"header only", "", "@@ -0,0 +1 @@\n", "", false},
		{"wrong deletion", "a", makePatch("b", ""), "", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			note := &domain.Note{ID: 7, VaultID: 3, Path: "a.md", PathHash: "ha", Version: 2, Content: "live", Size: 4}
			history := &domain.NoteHistory{ID: 55, NoteID: 7, VaultID: 3, Version: 1, Content: tc.snapshot, DiffPatch: tc.patch}
			svc, repo := restoreFixture(t, history, note)
			repo.On("Update", mock.Anything, mock.AnythingOfType("*domain.Note"), int64(9)).Return(note, nil).Maybe()
			got, err := svc.RestoreFromHistory(context.Background(), 9, history.ID)
			if !tc.valid {
				require.ErrorIs(t, err, code.ErrorHistoryNotFound)
				repo.AssertNumberOfCalls(t, "Update", 0)
				require.Equal(t, "live", note.Content)
				return
			}
			require.NoError(t, err)
			require.NotNil(t, got)
			repo.AssertNumberOfCalls(t, "Update", 1)
			require.Equal(t, tc.want, note.Content)
			require.Equal(t, int64(len(tc.want)), note.Size)
		})
	}
}
