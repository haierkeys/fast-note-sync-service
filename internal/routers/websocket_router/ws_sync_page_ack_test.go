package websocket_router

import (
	"bufio"
	"bytes"
	"encoding/json"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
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

type syncPageAckEvents struct {
	gws.BuiltinEventHandler
	messages chan string
}

func (e *syncPageAckEvents) OnMessage(_ *gws.Conn, msg *gws.Message) {
	defer msg.Close()
	e.messages <- msg.Data.String()
}

type syncPageAckResponseWriter struct {
	*httptest.ResponseRecorder
	conn net.Conn
}

func (w *syncPageAckResponseWriter) Hijack() (net.Conn, *bufio.ReadWriter, error) {
	return w.conn, bufio.NewReadWriter(bufio.NewReader(w.conn), bufio.NewWriter(w.conn)), nil
}

// syncPageAckWriteHookConn 在服务端每次写出前回调，用来检查"某条消息写出时"的服务端状态。
type syncPageAckWriteHookConn struct {
	net.Conn
	onWrite func([]byte)
}

func (c *syncPageAckWriteHookConn) Write(b []byte) (int, error) {
	if c.onWrite != nil {
		c.onWrite(b)
	}
	return c.Conn.Write(b)
}

// newSyncPageAckPeer 用内存管道驱动真实 WebSocket 收发，不监听端口。
func newSyncPageAckPeer(t *testing.T, testApp *app.App, onServerWrite func([]byte)) (*pkgapp.WebsocketClient, <-chan string) {
	t.Helper()
	rawServerConn, peerConn := net.Pipe()
	var serverConn net.Conn = &syncPageAckWriteHookConn{Conn: rawServerConn, onWrite: onServerWrite}
	t.Cleanup(func() { _ = serverConn.Close(); _ = peerConn.Close() })
	wss := pkgapp.NewWebsocketServer(pkgapp.WSConfig{PingWait: 60}, testApp)
	clients := make(chan *pkgapp.WebsocketClient, 1)
	wss.UseWithoutAuth("SyncPageAckFixture", func(c *pkgapp.WebsocketClient, _ *pkgapp.WebSocketMessage) {
		c.User = &pkgapp.UserEntity{UID: 1}
		clients <- c
	})
	upgradeDone := make(chan error, 1)
	go func() {
		req, err := http.ReadRequest(bufio.NewReader(serverConn))
		if err == nil {
			ctx, _ := gin.CreateTestContext(&syncPageAckResponseWriter{httptest.NewRecorder(), serverConn})
			ctx.Request = req
			wss.Run()(ctx)
		}
		upgradeDone <- err
	}()
	events := &syncPageAckEvents{messages: make(chan string, 16)}
	peer, _, err := gws.NewClientFromConn(events, &gws.ClientOption{Addr: "ws://sync.test/sync"}, peerConn)
	require.NoError(t, err)
	require.NoError(t, <-upgradeDone)
	go peer.ReadLoop()
	require.NoError(t, peer.WriteMessage(gws.OpcodeText, []byte("SyncPageAckFixture|{}")))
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

// TestSyncDownloadDropStale 同一连接同一类型开始新一轮同步时，旧轮的下行条目必须被删除；
// 其他连接、其他类型、当前轮不受影响。
func TestSyncDownloadDropStale(t *testing.T) {
	connA := make(chan struct{})
	connB := make(chan struct{})
	entries := map[string]*syncDownloadEntry{
		"drop-old_note":   {Context: "drop-old", TypeName: "note", ConnDone: connA},
		"drop-new_note":   {Context: "drop-new", TypeName: "note", ConnDone: connA},
		"drop-old_file":   {Context: "drop-old", TypeName: "file", ConnDone: connA},
		"drop-other_note": {Context: "drop-other", TypeName: "note", ConnDone: connB},
		"drop-nil_note":   {Context: "drop-nil", TypeName: "note"},
	}
	for k, e := range entries {
		syncDownloadCacheMap.Store(k, e)
	}
	t.Cleanup(func() {
		for k := range entries {
			syncDownloadCacheMap.Delete(k)
		}
	})

	syncDownloadDropStale(connA, "note", "drop-new")

	if _, ok := syncDownloadCacheMap.Load("drop-old_note"); ok {
		t.Fatal("old round entry of the same connection and type must be dropped")
	}
	for _, k := range []string{"drop-new_note", "drop-old_file", "drop-other_note", "drop-nil_note"} {
		if _, ok := syncDownloadCacheMap.Load(k); !ok {
			t.Fatalf("entry %s must be kept", k)
		}
	}

	// 无连接信号时不做任何清理
	syncDownloadDropStale(nil, "note", "drop-new")
	if _, ok := syncDownloadCacheMap.Load("drop-nil_note"); !ok {
		t.Fatal("nil connection signal must not drop anything")
	}
}

// TestSyncPageAck_MissingEntry_SendsNoReply 分页缓存查不到时只能记日志并静默返回：
// 回一条 SyncEnd{LastTime:0} 会在多页窗口下覆盖客户端本轮的真实同步时间水位。
func TestSyncPageAck_MissingEntry_SendsNoReply(t *testing.T) {
	for _, kind := range []string{"note", "file", "folder", "setting"} {
		t.Run(kind, func(t *testing.T) {
			testApp := app.NewTestApp(&app.Services{})
			c, messages := newSyncPageAckPeer(t, testApp, nil)
			payload, err := json.Marshal(dto.SyncPageAckRequest{
				Context: "missing-" + kind, Vault: "vault", PageIndex: 0,
			})
			require.NoError(t, err)
			msg := &pkgapp.WebSocketMessage{Data: payload}
			switch kind {
			case "note":
				NewNoteWSHandler(testApp).NoteSyncPageAck(c, msg)
			case "file":
				NewFileWSHandler(testApp).FileSyncPageAck(c, msg)
			case "folder":
				NewFolderWSHandler(testApp).FolderSyncPageAck(c, msg)
			case "setting":
				NewSettingWSHandler(testApp).SettingSyncPageAck(c, msg)
			}
			select {
			case m := <-messages:
				t.Fatalf("找不到分页缓存时不应回包，实际收到 %s", m)
			case <-time.After(150 * time.Millisecond):
			}
		})
	}
}

// TestSyncEnd_PagedQueueRegisteredBeforeEnd 结束消息写出的那一刻，分页队列必须已经登记：
// 客户端收到结束消息会立刻回首个分页确认，并行处理下它可能先于登记被处理而被丢弃。
func TestSyncEnd_PagedQueueRegisteredBeforeEnd(t *testing.T) {
	for _, kind := range []string{"note", "file", "folder", "setting"} {
		t.Run(kind, func(t *testing.T) {
			noteSvc := new(svcmocks.MockNoteService)
			fileSvc := new(svcmocks.MockFileService)
			folderSvc := new(svcmocks.MockFolderService)
			settingSvc := new(svcmocks.MockSettingService)
			vaultSvc := new(svcmocks.MockVaultService)
			vaultSvc.On("GetOrCreate", mock.Anything, int64(1), "vault").Return(nil, nil)
			folderSvc.On("WithClient", "", "", "").Return(folderSvc)
			testApp := app.NewTestApp(&app.Services{
				NoteService:    noteSvc,
				FileService:    fileSvc,
				FolderService:  folderSvc,
				SettingService: settingSvc,
				VaultService:   vaultSvc,
			})
			syncContext := "end-order-" + kind
			endAction := map[string]string{
				"note":    NoteSyncEnd,
				"file":    FileSyncEnd,
				"folder":  FolderSyncEnd,
				"setting": SettingSyncEnd,
			}[kind]
			var sawEnd, registeredAtEnd atomic.Bool
			c, messages := newSyncPageAckPeer(t, testApp, func(b []byte) {
				if bytes.Contains(b, []byte(endAction+"|")) {
					sawEnd.Store(true)
					_, ok := syncDownloadGet(1, syncContext, kind)
					registeredAtEnd.Store(ok)
				}
			})
			t.Cleanup(func() { syncDownloadDelete(1, syncContext, kind) })

			switch kind {
			case "note":
				noteSvc.On("ListByLastTime", mock.Anything, int64(1), mock.Anything).
					Return([]*dto.NoteDTO{{Path: "pending", PathHash: "pending-hash", Action: "delete"}}, nil)
				NewNoteWSHandler(testApp).doNoteSync(c, &dto.NoteSyncRequest{Context: syncContext, Vault: "vault"})
			case "file":
				fileSvc.On("ListByLastTime", mock.Anything, int64(1), mock.Anything).
					Return([]*dto.FileDTO{{Path: "pending", PathHash: "pending-hash", Action: "delete"}}, nil)
				NewFileWSHandler(testApp).doFileSync(c, &dto.FileSyncRequest{Context: syncContext, Vault: "vault"})
			case "folder":
				folderSvc.On("ListByUpdatedTimestamp", mock.Anything, int64(1), "vault", int64(0)).
					Return([]*dto.FolderDTO{{Path: "pending", PathHash: "pending-hash", Action: "delete"}}, nil)
				NewFolderWSHandler(testApp).doFolderSync(c, &dto.FolderSyncRequest{Context: syncContext, Vault: "vault"})
			case "setting":
				settingSvc.On("Sync", mock.Anything, int64(1), mock.Anything).
					Return([]*dto.SettingDTO{{Path: "pending", PathHash: "pending-hash", Action: "delete"}}, nil)
				NewSettingWSHandler(testApp).doSettingSync(c, &dto.SettingSyncRequest{Context: syncContext, Vault: "vault"})
			}

			select {
			case msg := <-messages:
				prefix, _, ok := strings.Cut(msg, "|")
				require.True(t, ok)
				require.Equal(t, endAction, prefix)
			case <-time.After(time.Second):
				t.Fatalf("未收到 %s", endAction)
			}
			require.True(t, sawEnd.Load(), "未观察到结束消息写出")
			require.True(t, registeredAtEnd.Load(), "结束消息写出时分页队列尚未登记")
		})
	}
}
