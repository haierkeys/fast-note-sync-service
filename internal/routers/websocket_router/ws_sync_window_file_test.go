package websocket_router

import (
	"bufio"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/haierkeys/fast-note-sync-service/internal/app"
	"github.com/haierkeys/fast-note-sync-service/internal/dto"
	svcmocks "github.com/haierkeys/fast-note-sync-service/internal/service/mocks"
	pkgapp "github.com/haierkeys/fast-note-sync-service/pkg/app"
	"github.com/lxzan/gws"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
)

// 本文件覆盖 issue #536：FileSync 增量同步中，窗口外（服务端行 UpdatedTimestamp <=
// FileSyncRequest.LastTime）的附件即使与服务端存活行的 contentHash、mtime 完全一致，
// 也不应再被判定需要上传；以及 FileUploadCheck "无需更新"分支缺少 FileUploadAck
// 导致客户端并发名额被占住的问题。
//
// This file covers issue #536: in incremental FileSync, out-of-window attachments whose
// content hash and mtime fully match the server's alive row must no longer be requested
// for upload; and the FileUploadCheck "no update" branch must reply with FileUploadAck
// instead of leaving the client's reserved concurrency slot hanging.

var errFileSyncBoom = errors.New("boom")

// syncWindowFileEvents 在内存管道对端收集服务端下行消息。
type syncWindowFileEvents struct {
	gws.BuiltinEventHandler
	messages chan string
}

func (e *syncWindowFileEvents) OnMessage(_ *gws.Conn, msg *gws.Message) {
	defer msg.Close()
	e.messages <- msg.Data.String()
}

// syncWindowFileResponseWriter 把 net.Pipe 伪装成 gin 的 ResponseWriter，供
// WebsocketServer.Run 完成 WebSocket 升级握手。
type syncWindowFileResponseWriter struct {
	*httptest.ResponseRecorder
	conn net.Conn
}

func (w *syncWindowFileResponseWriter) Hijack() (net.Conn, *bufio.ReadWriter, error) {
	return w.conn, bufio.NewReadWriter(bufio.NewReader(w.conn), bufio.NewWriter(w.conn)), nil
}

// newSyncFilePeer 用内存管道驱动真实 WebSocket 收发，不监听端口。
func newSyncFilePeer(t *testing.T, testApp *app.App) (*pkgapp.WebsocketClient, <-chan string) {
	t.Helper()
	serverConn, peerConn := net.Pipe()
	t.Cleanup(func() { _ = serverConn.Close(); _ = peerConn.Close() })
	wss := pkgapp.NewWebsocketServer(pkgapp.WSConfig{PingWait: 60}, testApp)
	clients := make(chan *pkgapp.WebsocketClient, 1)
	wss.UseWithoutAuth("SyncFileFixture", func(c *pkgapp.WebsocketClient, _ *pkgapp.WebSocketMessage) {
		c.User = &pkgapp.UserEntity{UID: 1}
		clients <- c
	})
	upgradeDone := make(chan error, 1)
	go func() {
		req, err := http.ReadRequest(bufio.NewReader(serverConn))
		if err == nil {
			ctx, _ := gin.CreateTestContext(&syncWindowFileResponseWriter{httptest.NewRecorder(), serverConn})
			ctx.Request = req
			wss.Run()(ctx)
		}
		upgradeDone <- err
	}()
	events := &syncWindowFileEvents{messages: make(chan string, 16)}
	peer, _, err := gws.NewClientFromConn(events, &gws.ClientOption{Addr: "ws://sync.test/sync"}, peerConn)
	require.NoError(t, err)
	require.NoError(t, <-upgradeDone)
	go peer.ReadLoop()
	require.NoError(t, peer.WriteMessage(gws.OpcodeText, []byte("SyncFileFixture|{}")))
	select {
	case c := <-clients:
		t.Cleanup(func() {
			c.WsCancel()
			_ = peerConn.Close()
			_ = serverConn.Close()
			wss.WaitAllClosed(time.Second)
		})
		return c, events.messages
	case <-time.After(time.Second):
		t.Fatal("未取得测试客户端")
		return nil, nil
	}
}

func syncWindowFileMessage(t *testing.T, messages <-chan string, action string) map[string]any {
	t.Helper()
	select {
	case msg := <-messages:
		prefix, payload, ok := strings.Cut(msg, "|")
		require.True(t, ok)
		require.Equal(t, action, prefix)
		var res map[string]any
		require.NoError(t, json.Unmarshal([]byte(payload), &res))
		return res
	case <-time.After(time.Second):
		t.Fatalf("未收到 %s", action)
		return nil
	}
}

// newSyncFileTestApp 构造仅注入文件/仓库服务的测试 App，默认无 file_w 权限之外的特殊配置。
func newSyncFileTestApp(t *testing.T, fileSvc *svcmocks.MockFileService) *app.App {
	t.Helper()
	vaultSvc := new(svcmocks.MockVaultService)
	vaultSvc.On("GetOrCreate", mock.Anything, int64(1), "v").Return(nil, nil).Maybe()
	testApp := app.NewTestApp(&app.Services{FileService: fileSvc, VaultService: vaultSvc})
	testApp.Config().App.TempPath = t.TempDir()
	return testApp
}

// 服务端存活行与客户端上报完全一致时，窗口外条目静默跳过：needUploadCount=0，
// 且不创建分片上传会话（issue #536 的最小复现场景）。
func TestFileSync_OutOfWindowIdenticalSkipsUpload(t *testing.T) {
	f := new(svcmocks.MockFileService)
	f.On("WithClient", mock.Anything, mock.Anything, mock.Anything).Return(f).Maybe()
	f.On("ListByLastTime", mock.Anything, int64(1), mock.Anything).
		Return([]*dto.FileDTO{}, nil)
	f.On("GetPathsMetaBatch", mock.Anything, int64(1), "v", mock.Anything).
		Return(map[string]*dto.FileDTO{"a.md": {
			Path:             "a.md",
			PathHash:         "h",
			ContentHash:      "same",
			Mtime:            1700000000000,
			Action:           "create",
			UpdatedTimestamp: 1700000000000,
		}}, nil).Once()

	testApp := newSyncFileTestApp(t, f)
	c, messages := newSyncFilePeer(t, testApp)
	ctx := t.Name()
	t.Cleanup(func() { syncDownloadDelete(1, ctx, "file") })

	NewFileWSHandler(testApp).doFileSync(c, &dto.FileSyncRequest{
		Vault: "v", Context: ctx, LastTime: 1,
		Files: []dto.FileSyncCheckRequest{{
			Path: "a.md", PathHash: "h", ContentHash: "same",
			Mtime: 1700000000000, Ctime: 1700000000000, Size: 3,
		}},
	})

	counts := syncWindowFileMessage(t, messages, FileSyncEnd)["data"].(map[string]any)
	require.Equal(t, float64(0), counts["needUploadCount"])
	require.Equal(t, float64(0), counts["needModifyCount"])
	require.Equal(t, float64(0), counts["needSyncMtimeCount"])
	require.Equal(t, float64(0), counts["needDeleteCount"])
	require.Nil(t, c.Server.GetSessionByPathHash(c.User.ID, "h"), "跳过的条目不得创建上传会话")
	f.AssertExpectations(t)
}

// 窗口外条目的其余判定保持不变：mtime 不同、内容哈希不同、墓碑、服务端没有，
// 一律照旧要求上传（needUploadCount=1）。
func TestFileSync_OutOfWindowOtherVerdictsUnchanged(t *testing.T) {
	cases := []struct {
		name        string
		serverRow   *dto.FileDTO
		clientHash  string
		clientMtime int64
	}{
		{"mtime_differs", &dto.FileDTO{Path: "a.md", PathHash: "h", ContentHash: "same", Mtime: 1700000000000, Action: "create"}, "same", 1700000000001},
		{"hash_differs", &dto.FileDTO{Path: "a.md", PathHash: "h", ContentHash: "server", Mtime: 1700000000000, Action: "create"}, "client", 1700000000000},
		{"tombstone", &dto.FileDTO{Path: "a.md", PathHash: "h", ContentHash: "same", Mtime: 1700000000000, Action: "delete"}, "same", 1700000000000},
		{"missing_on_server", nil, "same", 1700000000000},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			f := new(svcmocks.MockFileService)
			f.On("WithClient", mock.Anything, mock.Anything, mock.Anything).Return(f).Maybe()
			f.On("ListByLastTime", mock.Anything, int64(1), mock.Anything).
				Return([]*dto.FileDTO{}, nil)
			metaBatch := map[string]*dto.FileDTO{}
			if tc.serverRow != nil {
				metaBatch["a.md"] = tc.serverRow
			}
			f.On("GetPathsMetaBatch", mock.Anything, int64(1), "v", mock.Anything).
				Return(metaBatch, nil).Once()

			testApp := newSyncFileTestApp(t, f)
			c, messages := newSyncFilePeer(t, testApp)
			ctx := t.Name()
			t.Cleanup(func() { syncDownloadDelete(1, ctx, "file") })

			NewFileWSHandler(testApp).doFileSync(c, &dto.FileSyncRequest{
				Vault: "v", Context: ctx, LastTime: 1,
				Files: []dto.FileSyncCheckRequest{{
					Path: "a.md", PathHash: "h", ContentHash: tc.clientHash,
					Mtime: tc.clientMtime, Ctime: 1700000000000, Size: 3,
				}},
			})

			counts := syncWindowFileMessage(t, messages, FileSyncEnd)["data"].(map[string]any)
			require.Equal(t, float64(1), counts["needUploadCount"])
			f.AssertExpectations(t)
		})
	}
}

// lastTime=0（全量同步）时不做额外批量查询，窗口外一致条目仍照旧要求上传，行为不变。
func TestFileSync_LastTimeZeroNoBatchQueryUnchanged(t *testing.T) {
	f := new(svcmocks.MockFileService)
	f.On("WithClient", mock.Anything, mock.Anything, mock.Anything).Return(f).Maybe()
	f.On("ListByLastTime", mock.Anything, int64(1), mock.Anything).
		Return([]*dto.FileDTO{}, nil)

	testApp := newSyncFileTestApp(t, f)
	c, messages := newSyncFilePeer(t, testApp)
	ctx := t.Name()
	t.Cleanup(func() { syncDownloadDelete(1, ctx, "file") })

	NewFileWSHandler(testApp).doFileSync(c, &dto.FileSyncRequest{
		Vault: "v", Context: ctx, LastTime: 0,
		Files: []dto.FileSyncCheckRequest{{
			Path: "a.md", PathHash: "h", ContentHash: "same",
			Mtime: 1700000000000, Ctime: 1700000000000, Size: 3,
		}},
	})

	counts := syncWindowFileMessage(t, messages, FileSyncEnd)["data"].(map[string]any)
	require.Equal(t, float64(1), counts["needUploadCount"])
	// lastTime == 0 不触发批量查询。
	f.AssertNotCalled(t, "GetPathsMetaBatch", mock.Anything, int64(1), "v", mock.Anything)
	f.AssertExpectations(t)
}

// 批量查询失败时退回原有判定：当作服务端没有，照旧要求上传并记警告。
func TestFileSync_BatchQueryErrorFallsBackToUpload(t *testing.T) {
	f := new(svcmocks.MockFileService)
	f.On("WithClient", mock.Anything, mock.Anything, mock.Anything).Return(f).Maybe()
	f.On("ListByLastTime", mock.Anything, int64(1), mock.Anything).
		Return([]*dto.FileDTO{}, nil)
	f.On("GetPathsMetaBatch", mock.Anything, int64(1), "v", mock.Anything).
		Return(nil, errFileSyncBoom).Once()

	testApp := newSyncFileTestApp(t, f)
	c, messages := newSyncFilePeer(t, testApp)
	ctx := t.Name()
	t.Cleanup(func() { syncDownloadDelete(1, ctx, "file") })

	NewFileWSHandler(testApp).doFileSync(c, &dto.FileSyncRequest{
		Vault: "v", Context: ctx, LastTime: 1,
		Files: []dto.FileSyncCheckRequest{{
			Path: "a.md", PathHash: "h", ContentHash: "same",
			Mtime: 1700000000000, Ctime: 1700000000000, Size: 3,
		}},
	})

	counts := syncWindowFileMessage(t, messages, FileSyncEnd)["data"].(map[string]any)
	require.Equal(t, float64(1), counts["needUploadCount"])
	f.AssertExpectations(t)
}

// 令牌没有 file_w 时，被跳过的条目不打无权限警告，也不产生任何下行消息。
func TestFileSync_SkippedEntryNoWarningWithoutFileWrite(t *testing.T) {
	f := new(svcmocks.MockFileService)
	f.On("WithClient", mock.Anything, mock.Anything, mock.Anything).Return(f).Maybe()
	f.On("ListByLastTime", mock.Anything, int64(1), mock.Anything).
		Return([]*dto.FileDTO{}, nil)
	f.On("GetPathsMetaBatch", mock.Anything, int64(1), "v", mock.Anything).
		Return(map[string]*dto.FileDTO{"a.md": {
			Path: "a.md", PathHash: "h", ContentHash: "same",
			Mtime: 1700000000000, Action: "create",
		}}, nil).Once()

	testApp := newSyncFileTestApp(t, f)
	c, messages := newSyncFilePeer(t, testApp)
	// 只授予附件读权限，无 file_w。
	c.Scope = "p:ws f:file_r"
	ctx := t.Name()
	t.Cleanup(func() { syncDownloadDelete(1, ctx, "file") })

	NewFileWSHandler(testApp).doFileSync(c, &dto.FileSyncRequest{
		Vault: "v", Context: ctx, LastTime: 1,
		Files: []dto.FileSyncCheckRequest{{
			Path: "a.md", PathHash: "h", ContentHash: "same",
			Mtime: 1700000000000, Ctime: 1700000000000, Size: 3,
		}},
	})

	counts := syncWindowFileMessage(t, messages, FileSyncEnd)["data"].(map[string]any)
	require.Equal(t, float64(0), counts["needUploadCount"])
	select {
	case msg := <-messages:
		t.Fatalf("跳过的条目无 file_w 时不应产生额外下行消息，收到 %s", msg)
	default:
	}
	f.AssertExpectations(t)
}

func uploadCheckMsg(context string) *pkgapp.WebSocketMessage {
	payload, _ := json.Marshal(map[string]any{
		"vault": "v", "path": "images/pic.png", "pathHash": "ph", "contentHash": "ch",
		"size": 12, "ctime": 1700000000000, "mtime": 1700000000000, "context": context,
	})
	return &pkgapp.WebSocketMessage{Type: "FileUploadCheck", Data: payload}
}

// FileUploadCheck "无需更新"分支必须回 FileUploadAck（LastTime 留 0）：默认配置
// is-return-sussess=false 下 SuccessNoUpdate 什么都不回，官方插件发检查前占用的
// 并发名额只有收到 FileUpload/FileSyncMtime/FileUploadAck 才释放，不回包会整轮不收尾。
func TestFileUploadCheck_NoUpdateSendsAck(t *testing.T) {
	t.Run("no update acks exactly once with lastTime 0", func(t *testing.T) {
		f := new(svcmocks.MockFileService)
		// 服务端已有同样内容（UpdateCheck 走 default 的条件），DTO 路径故意与客户端不同，
		// 证明 ack 里的 path 用客户端上报的原样路径（插件按它释放并发名额）。
		f.On("UploadCheck", mock.Anything, int64(1), mock.Anything).
			Return("", &dto.FileDTO{Path: "server-side-path.png", PathHash: "other-hash", ContentHash: "ch", Mtime: 1700000000000}, nil).Once()
		testApp := newSyncFileTestApp(t, f)
		c, messages := newSyncFilePeer(t, testApp)
		NewFileWSHandler(testApp).FileUploadCheck(c, uploadCheckMsg("ctx-ack"))

		res := syncWindowFileMessage(t, messages, FileUploadAck)
		require.Equal(t, float64(1), res["code"])
		require.Equal(t, "v", res["vault"])
		require.Equal(t, "ctx-ack", res["context"])
		data := res["data"].(map[string]any)
		require.Equal(t, "images/pic.png", data["path"])
		require.Equal(t, "ph", data["pathHash"])
		require.Zero(t, data["lastTime"])

		// 恰好一条：不得再有任何消息。
		select {
		case extra := <-messages:
			t.Fatalf("无需更新应只回一条 FileUploadAck，多收到：%s", extra)
		default:
		}
		f.AssertExpectations(t)
	})

	t.Run("nil fileSvc keeps old behavior", func(t *testing.T) {
		f := new(svcmocks.MockFileService)
		f.On("UploadCheck", mock.Anything, int64(1), mock.Anything).
			Return("", nil, nil).Once()
		testApp := newSyncFileTestApp(t, f)
		c, messages := newSyncFilePeer(t, testApp)
		NewFileWSHandler(testApp).FileUploadCheck(c, uploadCheckMsg("ctx-nil"))

		select {
		case msg := <-messages:
			t.Fatalf("fileSvc 为 nil 应保持原行为（不发包），实际收到：%s", msg)
		default:
		}
		f.AssertExpectations(t)
	})
}

// FileUploadCheck 的其余模式不受影响：UpdateMtime 仍回 FileSyncMtime，
// Create / UpdateContent 仍回 FileUpload（带会话号）。
func TestFileUploadCheck_OtherModesUnchanged(t *testing.T) {
	for _, mode := range []string{"Create", "UpdateContent", "UpdateMtime"} {
		t.Run(mode, func(t *testing.T) {
			f := new(svcmocks.MockFileService)
			f.On("UploadCheck", mock.Anything, int64(1), mock.Anything).
				Return(mode, &dto.FileDTO{
					Path: "images/pic.png", PathHash: "ph", ContentHash: "ch",
					Ctime: 1700000000000, Mtime: 1700000000000, UpdatedTimestamp: 42,
				}, nil).Once()
			testApp := newSyncFileTestApp(t, f)
			c, messages := newSyncFilePeer(t, testApp)
			NewFileWSHandler(testApp).FileUploadCheck(c, uploadCheckMsg("ctx-"+mode))

			wantAction := "FileUpload"
			if mode == "UpdateMtime" {
				wantAction = "FileSyncMtime"
			}
			res := syncWindowFileMessage(t, messages, wantAction)
			data := res["data"].(map[string]any)
			if mode == "UpdateMtime" {
				require.Equal(t, float64(1700000000000), data["mtime"])
				require.Equal(t, float64(42), data["lastTime"])
			} else {
				require.NotEmpty(t, data["sessionId"])
				require.Equal(t, "ph", data["pathHash"])
			}
			select {
			case extra := <-messages:
				t.Fatalf("%s 应只回一条 %s，多收到：%s", mode, wantAction, extra)
			default:
			}
			f.AssertExpectations(t)
		})
	}
}
