package api_router

import (
	"context"
	"encoding/json"
	"net/http/httptest"
	"net/url"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/haierkeys/fast-note-sync-service/internal/app"
	"github.com/haierkeys/fast-note-sync-service/internal/config"
	"github.com/haierkeys/fast-note-sync-service/internal/dao"
	"github.com/haierkeys/fast-note-sync-service/internal/dto"
	"github.com/haierkeys/fast-note-sync-service/internal/model"
	"github.com/haierkeys/fast-note-sync-service/internal/service"
	"github.com/haierkeys/fast-note-sync-service/internal/service/mocks"
	pkgapp "github.com/haierkeys/fast-note-sync-service/pkg/app"
	"github.com/haierkeys/fast-note-sync-service/pkg/code"
	"github.com/haierkeys/fast-note-sync-service/pkg/util"
	"github.com/lxzan/gws"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
	"go.uber.org/zap"
	"gorm.io/driver/sqlite"
	"gorm.io/gorm"
)

type mirrorPeer struct {
	gws.BuiltinEventHandler
	messages chan string
}

func (p *mirrorPeer) OnMessage(_ *gws.Conn, msg *gws.Message) {
	defer msg.Close()
	p.messages <- msg.Data.String()
}

// Capture the wire action and payload delivered to a second device.
func connectMirrorFileReader(t *testing.T, wss *pkgapp.WebsocketServer) *mirrorPeer {
	t.Helper()
	ready := make(chan struct{})
	wss.UseWithoutAuth("MirrorFixture", func(c *pkgapp.WebsocketClient, _ *pkgapp.WebSocketMessage) {
		user := &pkgapp.UserEntity{UID: 1}
		user.ID = "1"
		c.User = user
		c.SetScope("f:file_r")
		c.SetVaults("v")
		wss.AddUserClient(c)
		close(ready)
	})
	router := gin.New()
	router.GET("/sync", wss.Run())
	srv := httptest.NewServer(router)
	t.Cleanup(srv.Close)
	peer := &mirrorPeer{messages: make(chan string, 8)}
	conn, _, err := gws.NewClient(peer, &gws.ClientOption{Addr: "ws" + strings.TrimPrefix(srv.URL, "http") + "/sync"})
	require.NoError(t, err)
	go conn.ReadLoop()
	t.Cleanup(func() {
		_ = conn.WriteClose(1000, nil)
		wss.WaitAllClosed(time.Second)
	})
	require.NoError(t, conn.WriteMessage(gws.OpcodeText, []byte("MirrorFixture|{}")))
	select {
	case <-ready:
		return peer
	case <-time.After(3 * time.Second):
		t.Fatal("mirror reader did not connect")
		return nil
	}
}

func (peer *mirrorPeer) assertFileUpdate(t *testing.T, p mirrorChange, revision string) {
	t.Helper()

	select {
	case msg := <-peer.messages:
		action, body, ok := strings.Cut(msg, "|")
		require.True(t, ok)
		require.Equal(t, "FileSyncUpdate", action)
		var response struct {
			Vault string
			Data  dto.FileSyncModifyMessage
		}
		require.NoError(t, json.Unmarshal([]byte(body), &response))
		require.Equal(t, "v", response.Vault)
		require.Equal(t, p.Path, response.Data.Path)
		require.Equal(t, util.EncodeHash32Bytes(p.Content), response.Data.ContentHash)
		require.Equal(t, int64(len(p.Content)), response.Data.Size)
		require.Equal(t, revision, response.Data.Revision)
	case <-time.After(3 * time.Second):
		t.Fatal("missing mirror file update")
	}
}

func TestMirrorReview(t *testing.T) {
	t.Chdir(t.TempDir())
	ctx := context.Background()
	require.NoError(t, os.MkdirAll("storage/database", 0755))
	cfg := &config.DatabaseConfig{Type: "sqlite", Path: "storage/database/test.db", EnableWriteQueue: util.Ptr(false)}
	mainDB, err := gorm.Open(sqlite.Open(cfg.Path), &gorm.Config{})
	require.NoError(t, err)
	d := dao.New(mainDB, ctx, dao.WithConfig(cfg), dao.WithUserDatabaseConfig(cfg), dao.WithLogger(zap.NewNop()), dao.WithBleveManager(dao.NewBleveManager(util.Ptr(false), nil, zap.NewNop())))
	t.Cleanup(func() { _ = d.CloseAll() })
	v := new(mocks.MockVaultService)
	v.On("MustGetID", mock.Anything, int64(1), "v").Return(int64(9), nil)
	folders, files := dao.NewFolderRepository(d), dao.NewFileRepository(d)
	a := app.NewTestApp(&app.Services{
		VaultService:  v,
		NoteService:   service.NewNoteService(nil, dao.NewNoteRepository(d), nil, nil, files, dao.NewUserShareRepository(d), nil, v, service.NewFolderService(dao.NewFolderRepository(d), dao.NewNoteRepository(d), dao.NewFileRepository(d), v, nil, nil, nil, nil), nil, nil, nil, nil),
		FolderService: service.NewFolderService(folders, nil, nil, v, nil, nil, nil, nil),
		FileService:   service.NewFileService(nil, files, nil, v, service.NewFolderService(dao.NewFolderRepository(d), dao.NewNoteRepository(d), dao.NewFileRepository(d), v, nil, nil, nil, nil), nil, nil, nil, nil),
	})
	a.Config().Server.RequireResourceCommit = true
	a.Config().Server.RequireNoteCommit = true
	require.NoError(t, mainDB.AutoMigrate(&model.User{}))
	require.NoError(t, mainDB.Create(&model.User{UID: 1}).Error)
	vdb := d.ResolveDB("user_vault_1")
	require.NoError(t, vdb.AutoMigrate(&model.Vault{}))
	require.NoError(t, vdb.Create(&model.Vault{ID: 9, Vault: "v"}).Error)
	t.Setenv("FNS_SYNC_JOURNAL_DIR", t.TempDir())

	a.Dao = d
	wss := pkgapp.NewWebsocketServer(pkgapp.WSConfig{PingWait: 60}, a)
	wss.SetSyncOutbox(d)
	h := NewHandlerWithWSS(a, wss)
	request := func(kind, query string, m *mirrorChange, success bool) []mirrorEntry {
		t.Helper()
		method, body := "GET", ""
		if m != nil {
			raw, err := json.Marshal(m)
			require.NoError(t, err)
			method, body = "POST", string(raw)
		}
		c, w := newNoteTestContext(method, "/api/"+kind+"/mirror?vault=v"+query, body, 1)
		c.Set("vaults", "v")
		h.Mirror(kind)(c)
		require.Equal(t, "no-store", w.Header().Get("Cache-Control"))
		var parsed struct {
			Code int `json:"code"`
			Data struct {
				Items     []mirrorEntry `json:"items"`
				Operation string        `json:"operationId"`
			} `json:"data"`
		}
		require.NoError(t, json.Unmarshal(w.Body.Bytes(), &parsed))
		require.Equal(t, success, parsed.Code == code.Success.Code(), w.Body.String())
		if m != nil && success {
			require.Equal(t, m.OperationID, parsed.Data.Operation)
		}
		return parsed.Data.Items
	}
	a.Config().Server.RequireNoteCommit = false
	request("note", "", nil, false)
	a.Config().Server.RequireNoteCommit = true
	for _, tc := range []struct {
		kind, path string
		body       []byte
	}{
		{"folder", "docs", []byte{}}, {"note", "a.md", []byte("中文👋")}, {"file", "b.bin", []byte{255, 0, 1}},
	} {
		t.Run(tc.kind, func(t *testing.T) {
			var peer *mirrorPeer
			if tc.kind == "file" {
				peer = connectMirrorFileReader(t, wss)
			}
			check := "&check=1&path=" + tc.path + "&revision="
			request(tc.kind, check+"absent", nil, true)
			p := mirrorChange{Path: tc.path, Op: "put", Base: "absent", OperationID: "create-" + tc.kind, Mtime: 1700000000000, Content: tc.body}
			request(tc.kind, "", &p, true)
			request(tc.kind, "", &p, true)
			request(tc.kind, check+"absent", nil, false)
			rows := request(tc.kind, "", nil, true)
			require.Len(t, rows, 1)
			first := rows[0].Revision
			if peer != nil {
				peer.assertFileUpdate(t, p, first)
			}
			require.True(t, strings.HasPrefix(first, "sha256:"))
			if tc.kind != "folder" {
				got := request(tc.kind, "&path="+tc.path+"&revision="+url.QueryEscape(first), nil, true)
				require.Equal(t, tc.body, got[0].Content)
				p.Base, p.OperationID, p.Content = first, "modify-"+tc.kind, []byte("updated")
				request(tc.kind, "", &p, true)
				request(tc.kind, "&path="+tc.path+"&revision="+url.QueryEscape(first), nil, false)
				request(tc.kind, "", &mirrorChange{Op: "delete", Path: tc.path, OperationID: "stale-" + tc.kind, Base: first}, false)
			}
			live := request(tc.kind, "", nil, true)
			require.Len(t, live, 1)
			if peer != nil {
				peer.assertFileUpdate(t, p, live[0].Revision)
			}
			del := mirrorChange{Op: "delete", Path: tc.path, OperationID: "del-" + tc.kind, Base: live[0].Revision}
			request(tc.kind, "", &del, true)
			deleted := request(tc.kind, "", nil, true)
			require.Len(t, deleted, 1)
			require.True(t, strings.HasPrefix(deleted[0].Revision, "deleted:"))
			request(tc.kind, check+"absent", nil, false)
			request(tc.kind, check+url.QueryEscape(deleted[0].Revision), nil, true)
			p.Base, p.OperationID = deleted[0].Revision, "restore-"+tc.kind
			request(tc.kind, "", &p, true)
		})
	}
}

func TestMirrorRejectsAmbiguousRequests(t *testing.T) {
	a := app.NewTestApp(&app.Services{})
	a.Config().Server.RequireNoteCommit = true
	a.Config().Server.RequireResourceCommit = true
	h := NewHandler(a)
	for _, raw := range []string{
		`{"op":"delete","path":"x.md","operationId":"x","base":"absent"}`,
		`{"op":"delete","path":".obsidian/x.md","operationId":"x","base":"sha256:x"}`,
		`{"op":"delete","path":"../x.md","operationId":"x","base":"sha256:x"}`,
		`{"op":"delete","path":"x.md","operationId":"x","base":"sha256:x","vault":"other"}`,
		`{"op":"put","path":"x.md","operationId":"x","base":"absent","mtime":1}`,
	} {
		c, w := newNoteTestContext("POST", "/api/note/mirror?vault=v", raw, 1)
		h.Mirror("note")(c)
		assertResponseCode(t, w, code.ErrorInvalidParams.Code())
	}
	c, w := newNoteTestContext("GET", "/api/note/mirror?vault=v", "", 1)
	c.Set("vaults", "other")
	h.Mirror("note")(c)
	assertResponseCode(t, w, code.ErrorAuthTokenScopeRestricted.Code())
}
