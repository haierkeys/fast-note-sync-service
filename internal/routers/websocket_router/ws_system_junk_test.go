package websocket_router

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/haierkeys/fast-note-sync-service/internal/app"
	"github.com/haierkeys/fast-note-sync-service/internal/dto"
	svcmocks "github.com/haierkeys/fast-note-sync-service/internal/service/mocks"
	pkgapp "github.com/haierkeys/fast-note-sync-service/pkg/app"
	"github.com/haierkeys/fast-note-sync-service/pkg/code"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
)

func boolPtr(b bool) *bool { return &b }

// newJunkTestApp builds a test App with optional services and SyncExcludeSystemJunk toggle.
// newJunkTestApp 构造带可选服务与 SyncExcludeSystemJunk 开关的测试 App。
func newJunkTestApp(t *testing.T, enabled bool, svcs *app.Services) *app.App {
	t.Helper()
	if svcs == nil {
		svcs = &app.Services{}
	}
	testApp := app.NewTestApp(svcs)
	testApp.Config().App.TempPath = t.TempDir()
	testApp.Config().App.SyncExcludeSystemJunk = boolPtr(enabled)
	return testApp
}

// mustWSMessage serializes payload as a WebSocketMessage for invoking handlers directly.
// mustWSMessage 将载荷序列化为 WebSocketMessage，便于直接调用处理器。
func mustWSMessage(t *testing.T, action string, payload any) *pkgapp.WebSocketMessage {
	t.Helper()
	b, err := json.Marshal(payload)
	require.NoError(t, err)
	return &pkgapp.WebSocketMessage{
		Type: action,
		Data: b,
	}
}

// requireNoMessage asserts no frame arrives on messages within a short window.
// requireNoMessage 断言短时间内 messages 通道不会收到任何消息。
func requireNoMessage(t *testing.T, messages <-chan string) {
	t.Helper()
	select {
	case msg := <-messages:
		t.Fatalf("unexpected message received: %s", msg)
	case <-time.After(60 * time.Millisecond):
	}
}

// TestSystemJunkFiltered_SwitchGatesEverything verifies the feature stays off unless explicitly enabled.
// TestSystemJunkFiltered_SwitchGatesEverything 验证未显式开启时过滤逻辑完全关闭。
func TestSystemJunkFiltered_SwitchGatesEverything(t *testing.T) {
	require.False(t, systemJunkFiltered(nil, ".DS_Store"))

	off := &app.AppConfig{}
	off.App.SyncExcludeSystemJunk = nil
	require.False(t, systemJunkFiltered(off, ".DS_Store"))

	off.App.SyncExcludeSystemJunk = boolPtr(false)
	require.False(t, systemJunkFiltered(off, ".DS_Store"))

	on := &app.AppConfig{}
	on.App.SyncExcludeSystemJunk = boolPtr(true)
	for _, p := range []string{".DS_Store", "a/b/Thumbs.db", "x/desktop.ini", "._a.md"} {
		require.True(t, systemJunkFiltered(on, p), "expected filtered: %q", p)
	}
	for _, p := range []string{".gitignore", ".obsidian/app.json", "my._notes.md", "notes.md", ""} {
		require.False(t, systemJunkFiltered(on, p), "expected allowed: %q", p)
	}
}

// TestSystemJunkHelpers_NilSafety verifies handler-level helpers do not panic on nil handler or nil App.
// TestSystemJunkHelpers_NilSafety 验证处理器层辅助方法在 nil handler 或 nil App 下不会 panic。
func TestSystemJunkHelpers_NilSafety(t *testing.T) {
	var nilHandler *WSHandler
	require.False(t, nilHandler.rejectsSystemJunk(".DS_Store"))
	require.True(t, nilHandler.requestUpload(".DS_Store"))
	nilHandler.logSystemJunkIgnored(nil, "NoteModify", ".DS_Store")

	empty := &WSHandler{}
	require.False(t, empty.rejectsSystemJunk(".DS_Store"))
	require.True(t, empty.requestUpload(".DS_Store"))
	empty.logSystemJunkIgnored(nil, "NoteModify", ".DS_Store")
}

// TestSystemJunk_WriteAndRenameReplySilentZeroAck verifies option B across all note/file/setting write, rename, and check handlers.
// TestSystemJunk_WriteAndRenameReplySilentZeroAck 验证方案 B：笔记/附件/配置写、改名与检查入口均静默处理且写/改名回 LastTime: 0 的 Ack。
func TestSystemJunk_WriteAndRenameReplySilentZeroAck(t *testing.T) {
	t.Run("NoteModify", func(t *testing.T) {
		noteSvc := new(svcmocks.MockNoteService)
		vaultSvc := new(svcmocks.MockVaultService)
		testApp := newJunkTestApp(t, true, &app.Services{NoteService: noteSvc, VaultService: vaultSvc})
		c, messages := newSyncFilePeer(t, testApp)

		NewNoteWSHandler(testApp).NoteModify(c, mustWSMessage(t, "NoteModify", map[string]any{
			"vault":       "v",
			"path":        "folder/.DS_Store",
			"pathHash":    "nh1",
			"content":     "junk",
			"contentHash": "ch1",
			"ctime":       int64(1700000000000),
			"mtime":       int64(1700000000000),
			"context":     "ctx-note",
		}))

		res := syncWindowFileMessage(t, messages, string(NoteModifyAck))
		require.Equal(t, float64(code.Success.Code()), res["code"])
		require.Equal(t, "v", res["vault"])
		require.Equal(t, "ctx-note", res["context"])
		data := res["data"].(map[string]any)
		require.Equal(t, float64(0), data["lastTime"])
		require.Equal(t, "folder/.DS_Store", data["path"])
		require.Equal(t, "nh1", data["pathHash"])
		noteSvc.AssertNotCalled(t, "UpdateCheckWithNote", mock.Anything, mock.Anything, mock.Anything)
		vaultSvc.AssertNotCalled(t, "GetOrCreate", mock.Anything, mock.Anything, mock.Anything)
	})

	t.Run("NoteRename_to_junk", func(t *testing.T) {
		noteSvc := new(svcmocks.MockNoteService)
		testApp := newJunkTestApp(t, true, &app.Services{NoteService: noteSvc})
		c, messages := newSyncFilePeer(t, testApp)

		NewNoteWSHandler(testApp).NoteRename(c, mustWSMessage(t, "NoteRename", map[string]any{
			"vault":       "v",
			"oldPath":     "old.md",
			"oldPathHash": "oh1",
			"path":        "dir/.DS_Store",
			"pathHash":    "nh2",
			"context":     "ctx-nren",
		}))

		res := syncWindowFileMessage(t, messages, string(NoteRenameAck))
		require.Equal(t, float64(code.Success.Code()), res["code"])
		require.Equal(t, "v", res["vault"])
		require.Equal(t, "ctx-nren", res["context"])
		data := res["data"].(map[string]any)
		require.Equal(t, float64(0), data["lastTime"])
		require.Equal(t, "dir/.DS_Store", data["path"])
		require.Equal(t, "nh2", data["pathHash"])
		noteSvc.AssertNotCalled(t, "Rename", mock.Anything, mock.Anything, mock.Anything)
	})

	t.Run("NoteModifyCheck", func(t *testing.T) {
		noteSvc := new(svcmocks.MockNoteService)
		vaultSvc := new(svcmocks.MockVaultService)
		testApp := newJunkTestApp(t, true, &app.Services{NoteService: noteSvc, VaultService: vaultSvc})
		c, messages := newSyncFilePeer(t, testApp)

		NewNoteWSHandler(testApp).NoteModifyCheck(c, mustWSMessage(t, "NoteModifyCheck", map[string]any{
			"vault":       "v",
			"path":        "._draft.md",
			"pathHash":    "nhc",
			"contentHash": "chc",
			"ctime":       int64(1700000000000),
			"mtime":       int64(1700000000000),
		}))

		requireNoMessage(t, messages)
		noteSvc.AssertNotCalled(t, "UpdateCheck", mock.Anything, mock.Anything, mock.Anything)
		vaultSvc.AssertNotCalled(t, "GetOrCreate", mock.Anything, mock.Anything, mock.Anything)
	})

	t.Run("FileUploadCheck", func(t *testing.T) {
		fileSvc := new(svcmocks.MockFileService)
		vaultSvc := new(svcmocks.MockVaultService)
		testApp := newJunkTestApp(t, true, &app.Services{FileService: fileSvc, VaultService: vaultSvc})
		c, messages := newSyncFilePeer(t, testApp)

		NewFileWSHandler(testApp).FileUploadCheck(c, mustWSMessage(t, "FileUploadCheck", map[string]any{
			"vault":       "v",
			"path":        "attachments/Thumbs.db",
			"pathHash":    "fh1",
			"contentHash": "fch1",
			"size":        int64(123),
			"ctime":       int64(1700000000000),
			"mtime":       int64(1700000000000),
			"context":     "ctx-file",
		}))

		res := syncWindowFileMessage(t, messages, string(FileUploadAck))
		require.Equal(t, float64(code.Success.Code()), res["code"])
		require.Equal(t, "v", res["vault"])
		require.Equal(t, "ctx-file", res["context"])
		data := res["data"].(map[string]any)
		require.Equal(t, float64(0), data["lastTime"])
		require.Equal(t, "attachments/Thumbs.db", data["path"])
		require.Equal(t, "fh1", data["pathHash"])
		require.Nil(t, c.Server.GetSessionByPathHash(c.User.ID, "fh1"))
		fileSvc.AssertNotCalled(t, "UploadCheck", mock.Anything, mock.Anything, mock.Anything)
		vaultSvc.AssertNotCalled(t, "GetOrCreate", mock.Anything, mock.Anything, mock.Anything)
	})

	t.Run("FileRename_to_junk", func(t *testing.T) {
		fileSvc := new(svcmocks.MockFileService)
		testApp := newJunkTestApp(t, true, &app.Services{FileService: fileSvc})
		c, messages := newSyncFilePeer(t, testApp)

		NewFileWSHandler(testApp).FileRename(c, mustWSMessage(t, "FileRename", map[string]any{
			"vault":       "v",
			"oldPath":     "a.png",
			"oldPathHash": "ofh",
			"path":        "a/._img.png",
			"pathHash":    "nfh",
			"context":     "ctx-fren",
		}))

		res := syncWindowFileMessage(t, messages, string(FileRenameAck))
		require.Equal(t, float64(code.Success.Code()), res["code"])
		require.Equal(t, "v", res["vault"])
		require.Equal(t, "ctx-fren", res["context"])
		data := res["data"].(map[string]any)
		require.Equal(t, float64(0), data["lastTime"])
		require.Equal(t, "a/._img.png", data["path"])
		require.Equal(t, "nfh", data["pathHash"])
		fileSvc.AssertNotCalled(t, "Rename", mock.Anything, mock.Anything, mock.Anything)
	})

	t.Run("SettingModify", func(t *testing.T) {
		settingSvc := new(svcmocks.MockSettingService)
		vaultSvc := new(svcmocks.MockVaultService)
		testApp := newJunkTestApp(t, true, &app.Services{SettingService: settingSvc, VaultService: vaultSvc})
		c, messages := newSyncFilePeer(t, testApp)

		NewSettingWSHandler(testApp).SettingModify(c, mustWSMessage(t, "SettingModify", map[string]any{
			"vault":       "v",
			"path":        ".obsidian/.DS_Store",
			"pathHash":    "sh1",
			"content":     "{}",
			"contentHash": "sch1",
			"ctime":       int64(1700000000000),
			"mtime":       int64(1700000000000),
			"context":     "ctx-set",
		}))

		res := syncWindowFileMessage(t, messages, string(SettingModifyAck))
		require.Equal(t, float64(code.Success.Code()), res["code"])
		require.Equal(t, "v", res["vault"])
		require.Equal(t, "ctx-set", res["context"])
		data := res["data"].(map[string]any)
		require.Equal(t, float64(0), data["lastTime"])
		require.Equal(t, ".obsidian/.DS_Store", data["path"])
		require.Equal(t, "sh1", data["pathHash"])
		settingSvc.AssertNotCalled(t, "UpdateCheck", mock.Anything, mock.Anything, mock.Anything)
		vaultSvc.AssertNotCalled(t, "GetOrCreate", mock.Anything, mock.Anything, mock.Anything)
	})

	t.Run("SettingModifyCheck", func(t *testing.T) {
		settingSvc := new(svcmocks.MockSettingService)
		vaultSvc := new(svcmocks.MockVaultService)
		testApp := newJunkTestApp(t, true, &app.Services{SettingService: settingSvc, VaultService: vaultSvc})
		c, messages := newSyncFilePeer(t, testApp)

		NewSettingWSHandler(testApp).SettingModifyCheck(c, mustWSMessage(t, "SettingModifyCheck", map[string]any{
			"vault":       "v",
			"path":        ".obsidian/.DS_Store",
			"pathHash":    "shc",
			"contentHash": "schc",
			"ctime":       int64(1700000000000),
			"mtime":       int64(1700000000000),
		}))

		requireNoMessage(t, messages)
		settingSvc.AssertNotCalled(t, "UpdateCheck", mock.Anything, mock.Anything, mock.Anything)
		vaultSvc.AssertNotCalled(t, "GetOrCreate", mock.Anything, mock.Anything, mock.Anything)
	})
}

// TestSystemJunk_RenameFromJunkToNormalAllowed verifies renaming a junk entry to a normal name is not blocked.
// TestSystemJunk_RenameFromJunkToNormalAllowed 验证将垃圾文件名改回正常名称不会被拦截。
func TestSystemJunk_RenameFromJunkToNormalAllowed(t *testing.T) {
	t.Run("NoteRename", func(t *testing.T) {
		noteSvc := new(svcmocks.MockNoteService)
		noteSvc.On("WithClient", mock.Anything, mock.Anything, mock.Anything).Return(noteSvc).Maybe()
		noteSvc.On("Rename", mock.Anything, int64(1), mock.Anything).Return(
			&dto.NoteDTO{Path: ".DS_Store", PathHash: "oh"},
			&dto.NoteDTO{Path: "normal.md", PathHash: "nh", UpdatedTimestamp: 12345},
			nil,
		).Once()

		testApp := newJunkTestApp(t, true, &app.Services{NoteService: noteSvc})
		c, messages := newSyncFilePeer(t, testApp)

		NewNoteWSHandler(testApp).NoteRename(c, mustWSMessage(t, "NoteRename", map[string]any{
			"vault":       "v",
			"oldPath":     ".DS_Store",
			"oldPathHash": "oh",
			"path":        "normal.md",
			"pathHash":    "nh",
		}))

		res := syncWindowFileMessage(t, messages, string(NoteRenameAck))
		require.Equal(t, float64(12345), res["data"].(map[string]any)["lastTime"])
		noteSvc.AssertExpectations(t)
	})

	t.Run("FileRename", func(t *testing.T) {
		fileSvc := new(svcmocks.MockFileService)
		fileSvc.On("WithClient", mock.Anything, mock.Anything, mock.Anything).Return(fileSvc).Maybe()
		fileSvc.On("Rename", mock.Anything, int64(1), mock.Anything).Return(
			&dto.FileDTO{Path: "Thumbs.db", PathHash: "oh"},
			&dto.FileDTO{Path: "normal.png", PathHash: "nh", UpdatedTimestamp: 23456},
			nil,
		).Once()

		testApp := newJunkTestApp(t, true, &app.Services{FileService: fileSvc})
		c, messages := newSyncFilePeer(t, testApp)

		NewFileWSHandler(testApp).FileRename(c, mustWSMessage(t, "FileRename", map[string]any{
			"vault":       "v",
			"oldPath":     "Thumbs.db",
			"oldPathHash": "oh",
			"path":        "normal.png",
			"pathHash":    "nh",
		}))

		res := syncWindowFileMessage(t, messages, string(FileRenameAck))
		require.Equal(t, float64(23456), res["data"].(map[string]any)["lastTime"])
		fileSvc.AssertExpectations(t)
	})
}

// TestSystemJunk_AckProtobufEncode verifies all 5 silent Ack payloads encode cleanly under Protobuf.
// TestSystemJunk_AckProtobufEncode 验证全部 5 种静默 Ack 载荷（LastTime: 0）均可正常编码为 Protobuf。
func TestSystemJunk_AckProtobufEncode(t *testing.T) {
	cases := []struct {
		action WebSocketSendAction
		data   any
	}{
		{NoteModifyAck, dto.NoteModifyAckMessage{Path: "a/.DS_Store", PathHash: "h1"}},
		{NoteRenameAck, dto.NoteRenameAckMessage{Path: "a/.DS_Store", PathHash: "h2"}},
		{FileUploadAck, dto.FileUploadAckMessage{Path: "a/Thumbs.db", PathHash: "h3"}},
		{FileRenameAck, dto.FileRenameAckMessage{Path: "a/._img.png", PathHash: "h4"}},
		{SettingModifyAck, dto.SettingModifyAckMessage{Path: ".obsidian/.DS_Store", PathHash: "h5"}},
	}
	for _, tc := range cases {
		t.Run(string(tc.action), func(t *testing.T) {
			encoded, err := EnSendDTOToProtobuf(tc.action, &pkgapp.Res{
				Code:    code.Success.Code(),
				Status:  code.Success.Status(),
				Message: code.Success.MsgIn("zh_cn"),
				Vault:   "v",
				Context: "ctx",
				Data:    tc.data,
			})
			require.NoError(t, err)
			require.NotEmpty(t, encoded)
		})
	}
}

// TestFileSync_SystemJunkSkippedWithoutBatchQuery verifies incremental FileSync skips junk paths
// before calling GetPathsMetaBatch, suppresses client-newer junk uploads, and still delivers server-newer junk.
// TestFileSync_SystemJunkSkippedWithoutBatchQuery 验证增量 FileSync 开启过滤后不会把垃圾路径传给
// GetPathsMetaBatch、不要求上传客户端较新的垃圾文件，且仍正常下发服务端较新的存量垃圾文件。
func TestFileSync_SystemJunkSkippedWithoutBatchQuery(t *testing.T) {
	f := new(svcmocks.MockFileService)
	f.On("WithClient", mock.Anything, mock.Anything, mock.Anything).Return(f).Maybe()
	f.On("ListByLastTime", mock.Anything, int64(1), mock.Anything).
		Return([]*dto.FileDTO{
			{
				Path:        "server-newer/.DS_Store",
				PathHash:    "h-server-newer",
				ContentHash: "server-hash",
				Mtime:       2000,
				Action:      "modify",
			},
			{
				Path:        "client-newer/desktop.ini",
				PathHash:    "h-client-newer",
				ContentHash: "server-old-hash",
				Mtime:       1000,
				Action:      "modify",
			},
		}, nil).Once()

	testApp := newSyncFileTestApp(t, f)
	testApp.Config().App.SyncExcludeSystemJunk = boolPtr(true)
	c, messages := newSyncFilePeer(t, testApp)
	ctx := t.Name()
	t.Cleanup(func() { syncDownloadDelete(1, ctx, "file") })

	NewFileWSHandler(testApp).doFileSync(c, &dto.FileSyncRequest{
		Vault: "v", Context: ctx, LastTime: 1,
		Files: []dto.FileSyncCheckRequest{
			{Path: "only-client/.DS_Store", PathHash: "h-only-1", ContentHash: "c1", Mtime: 1000, Ctime: 1000, Size: 10},
			{Path: "only-client/._a.png", PathHash: "h-only-2", ContentHash: "c2", Mtime: 1000, Ctime: 1000, Size: 10},
			{Path: "server-newer/.DS_Store", PathHash: "h-server-newer", ContentHash: "client-old-hash", Mtime: 1000, Ctime: 1000, Size: 10},
			{Path: "client-newer/desktop.ini", PathHash: "h-client-newer", ContentHash: "client-new-hash", Mtime: 2000, Ctime: 1000, Size: 10},
		},
	})

	counts := syncWindowFileMessage(t, messages, FileSyncEnd)["data"].(map[string]any)
	require.Equal(t, float64(0), counts["needUploadCount"])
	require.Equal(t, float64(1), counts["needModifyCount"])
	require.Equal(t, float64(0), counts["needSyncMtimeCount"])
	require.Equal(t, float64(0), counts["needDeleteCount"])
	require.Nil(t, c.Server.GetSessionByPathHash(c.User.ID, "h-only-1"))
	require.Nil(t, c.Server.GetSessionByPathHash(c.User.ID, "h-client-newer"))
	f.AssertNotCalled(t, "GetPathsMetaBatch", mock.Anything, mock.Anything, mock.Anything, mock.Anything)
	f.AssertExpectations(t)
}
