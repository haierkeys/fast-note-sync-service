package websocket_router

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/haierkeys/fast-note-sync-service/internal/app"
	"github.com/haierkeys/fast-note-sync-service/internal/config"
	"github.com/haierkeys/fast-note-sync-service/internal/dao"
	"github.com/haierkeys/fast-note-sync-service/internal/domain"
	"github.com/haierkeys/fast-note-sync-service/internal/dto"
	"github.com/haierkeys/fast-note-sync-service/internal/model"
	v1 "github.com/haierkeys/fast-note-sync-service/internal/proto/v1"
	"github.com/haierkeys/fast-note-sync-service/internal/service"
	"github.com/haierkeys/fast-note-sync-service/internal/service/mocks"
	pkgapp "github.com/haierkeys/fast-note-sync-service/pkg/app"
	"github.com/haierkeys/fast-note-sync-service/pkg/util"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
	"go.uber.org/zap"
	"google.golang.org/protobuf/proto"
	"gorm.io/driver/sqlite"
	"gorm.io/gorm"
)

func TestResourceCommit(t *testing.T) {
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
	settings, folders, files := dao.NewSettingRepository(d), dao.NewFolderRepository(d), dao.NewFileRepository(d)
	a := newTestAppWithServices(&app.Services{
		NoteService:    service.NewNoteService(nil, dao.NewNoteRepository(d), nil, nil, nil, dao.NewUserShareRepository(d), nil, v, service.NewFolderService(dao.NewFolderRepository(d), dao.NewNoteRepository(d), dao.NewFileRepository(d), v, nil, nil, nil, nil), nil, nil, nil, nil),
		SettingService: service.NewSettingService(settings, v, nil, nil),
		FolderService:  service.NewFolderService(folders, nil, nil, v, nil, nil, nil, nil),
		FileService:    service.NewFileService(nil, files, nil, v, service.NewFolderService(dao.NewFolderRepository(d), dao.NewNoteRepository(d), dao.NewFileRepository(d), v, nil, nil, nil, nil), nil, nil, nil, nil),
	})
	a.Config().Server.RequireResourceCommit = true
	a.Config().Server.RequireNoteCommit = true
	require.NoError(t, mainDB.AutoMigrate(&model.User{}))
	require.NoError(t, mainDB.Create(&model.User{UID: 1}).Error)
	vdb := d.ResolveDB("user_vault_1")
	require.NoError(t, vdb.AutoMigrate(&model.Vault{}))
	require.NoError(t, vdb.Create(&model.Vault{ID: 9, Vault: "v"}).Error)
	t.Setenv("FNS_SYNC_JOURNAL_DIR", t.TempDir())
	h := newTestWSHarness(t, 1, "p:ws c:* f:file_rw", "v", false, 2)
	h.WSS.SetSyncOutbox(d)
	c := h.ServerConn
	send := func(action string, p dto.NoteModifyOrCreateRequest) capturedWSFrame {
		raw, err := json.Marshal(p)
		require.NoError(t, err)
		msg := &pkgapp.WebSocketMessage{Type: action, Data: raw}
		switch action {
		case NoteReceiveCommit:
			NewNoteWSHandler(a).NoteCommit(c, msg)
		case SettingReceiveCommit:
			NewSettingWSHandler(a).SettingCommit(c, msg)
		case FolderReceiveCommit:
			NewFolderWSHandler(a).FolderCommit(c, msg)
		case FileReceiveCommit:
			NewFileWSHandler(a).FileCommit(c, msg)
		}
		return h.Capture.nextFrame(t, time.Second)
	}
	p := dto.NoteModifyOrCreateRequest{Vault: "v", Path: ".obsidian/app.json", ClientOpID: "s1", Ctime: 1700000000000, Mtime: 1700000000000, BaseHash: "absent", Content: "{}"}
	p.ContentHash = util.EncodeHash32(p.Content)
	saved := send(SettingReceiveCommit, p)
	require.Equal(t, SettingCommitAck, saved.Action)
	require.True(t, saved.Res.Status)
	require.Equal(t, saved.Res.Data, send(SettingReceiveCommit, p).Res.Data)
	last := int64(requireJSONDataMap(t, saved)["lastTime"].(float64))
	p.BaseHash, err = domain.ReadNoteRevision(last, p.Mtime, strings.NewReader(p.Content))
	require.NoError(t, err)
	p.Content = "[]"
	p.ContentHash = util.EncodeHash32(p.Content)
	require.Equal(t, "OP_ID_REUSED", send(SettingReceiveCommit, p).Res.Details)
	p.ClientOpID = "s2"
	require.True(t, send(SettingReceiveCommit, p).Res.Status)
	p.ClientOpID = "s3"
	require.Equal(t, "REVISION_CHANGED", send(SettingReceiveCommit, p).Res.Details)
	stored, err := settings.GetByPathHash(ctx, util.EncodeHash32(p.Path), 9, 1)
	require.NoError(t, err)
	require.Equal(t, p.Content, stored.Content)

	p.Content, p.ContentHash, p.BaseHash = "", "", "absent"
	p.ClientOpID = "d1"
	p.Path = "docs/a"
	require.Equal(t, "REVISION_CHANGED", send(FolderReceiveCommit, p).Res.Details)
	p.ClientOpID = "d2"
	p.Path = "docs"
	saved = send(FolderReceiveCommit, p)
	require.True(t, saved.Res.Status)
	require.Equal(t, saved.Res.Data, send(FolderReceiveCommit, p).Res.Data)
	p.ClientOpID = "d3"
	p.Path = "docs/a"
	require.True(t, send(FolderReceiveCommit, p).Res.Status)
	sub, err := folders.GetByPathHash(ctx, util.EncodeHash32(p.Path), 9, 1)
	require.NoError(t, err)
	require.Positive(t, sub.FID)

	p.Path = "a.bin"
	p.ClientOpID = "f1"
	chunk := getChunkSizeFromConfig(a.Config())
	body := bytes.Repeat([]byte("x"), int(chunk+11))
	p.Content = fmt.Sprintf("%d:%x", len(body), sha256.Sum256(body))
	p.ContentHash = util.EncodeHash32Bytes(body)
	upload := func(b []byte) capturedWSFrame {
		start := send(FileReceiveCommit, p)
		require.Equal(t, FileUpload, start.Action)
		id := requireJSONDataMap(t, start)["sessionId"].(string)
		other := p
		other.ClientOpID = "competitor"
		require.Equal(t, "UPLOAD_IN_PROGRESS", send(FileReceiveCommit, other).Res.Details)
		retry := p
		retry.Context = "reconnected"
		require.Equal(t, id, requireJSONDataMap(t, send(FileReceiveCommit, retry))["sessionId"])
		wh := NewFileWSHandler(a)
		wh.FileUploadChunkBinary(c, makeBinaryChunkPacket(id, 1, b[chunk:]))
		wh.FileUploadChunkBinary(c, makeBinaryChunkPacket(id, 0, b[:chunk]))
		return h.Capture.nextFrame(t, time.Second)
	}
	bad := bytes.Clone(body)
	bad[0]++
	require.Equal(t, "ATTACHMENT_DIGEST_MISMATCH", upload(bad).Res.Details)
	saved = upload(body)
	require.Equal(t, FileCommitAck, saved.Action)
	require.True(t, saved.Res.Status)
	require.Equal(t, saved.Res.Data, send(FileReceiveCommit, p).Res.Data)
	file, err := files.GetByPathHash(ctx, util.EncodeHash32(p.Path), 9, 1)
	require.NoError(t, err)
	actual, err := os.ReadFile(file.SavePath)
	require.NoError(t, err)
	require.Equal(t, body, actual)
	structure := func(action, id, path, old, base string, ok bool) int64 {
		req := dto.StructureCommitRequest{Vault: "v", Path: path, OldPath: old, BaseHash: base, Context: "round4", ClientOpID: id}
		raw, e := json.Marshal(req)
		require.NoError(t, e)
		msg := &pkgapp.WebSocketMessage{Type: action, Data: raw}
		if strings.HasPrefix(action, "Note") {
			NewNoteWSHandler(a).NoteStructureCommit(c, msg)
		} else {
			NewWSHandler(a).ResourceStructureCommit(c, msg)
		}
		f := h.Capture.nextFrame(t, time.Second)
		require.Equal(t, resolveAckAction(action), f.Action)
		require.Equal(t, ok, f.Res.Status, "%+v", f.Res)
		data := requireJSONDataMap(t, f)
		require.Equal(t, id, data["clientOpId"])
		if !ok {
			return 0
		}
		return int64(data["lastTime"].(float64))
	}
	revision := func(last int64, content string) string {
		base, e := domain.ReadNoteRevision(last, p.Mtime, strings.NewReader(content))
		require.NoError(t, e)
		return base
	}
	base := revision(file.UpdatedTimestamp, string(body))
	moved := structure(FileReceiveCommitRename, "move1", "b.bin", "a.bin", base, true)
	require.Equal(t, moved, structure(FileReceiveCommitRename, "move1", "b.bin", "a.bin", base, true))
	b, err := files.GetByPathHash(ctx, util.EncodeHash32("b.bin"), 9, 1)
	require.NoError(t, err)
	actual, err = os.ReadFile(b.SavePath)
	require.NoError(t, err)
	require.Equal(t, body, actual)
	structure(FileReceiveCommitDelete, "drop1", "b.bin", "", base, false)
	structure(FileReceiveCommitDelete, "drop2", "b.bin", "", revision(moved, string(body)), true)
	structure(SettingReceiveCommitDelete, "drop3", stored.Path, "", revision(stored.UpdatedTimestamp, stored.Content), true)
	parent, err := folders.GetByPathHash(ctx, util.EncodeHash32("docs"), 9, 1)
	require.NoError(t, err)
	structure(FolderReceiveCommitDelete, "drop4", "docs", "", revision(parent.UpdatedTimestamp, ""), false)
	moved = structure(FolderReceiveCommitRename, "move2", "docs/b", "docs/a", revision(sub.UpdatedTimestamp, ""), true)
	structure(FolderReceiveCommitDelete, "drop5", "docs/b", "", revision(moved, ""), true)
	p.Path, p.Content, p.ContentHash, p.ClientOpID = "a.md", "note", util.EncodeHash32("note"), "n1"
	saved = send(NoteReceiveCommit, p)
	require.True(t, saved.Res.Status)
	base = revision(int64(requireJSONDataMap(t, saved)["lastTime"].(float64)), p.Content)
	moved = structure(NoteReceiveCommitRename, "move3", "b.md", "a.md", base, true)
	structure(NoteReceiveCommitDelete, "drop6", "b.md", "", revision(moved, p.Content), true)
	require.Equal(t, moved, structure(NoteReceiveCommitRename, "move3", "b.md", "a.md", base, true))
	for _, k := range []string{"user_1", "user_setting_1", "user_file_1", "user_folder_1"} {
		var pending int64
		require.NoError(t, d.ResolveDB(k).Model(&model.SyncOutbox{}).Count(&pending).Error)
		require.Zero(t, pending, k)
	}
}

func TestStrictWireContracts(t *testing.T) {
	for _, action := range []string{NoteReceiveCommitDelete, NoteReceiveCommitRename, FolderReceiveCommitDelete, FolderReceiveCommitRename, FileReceiveCommitDelete, FileReceiveCommitRename, SettingReceiveCommitDelete} {
		raw, err := proto.Marshal(&v1.StructureCommitRequest{Vault: "v", Path: "p", OldPath: "o", ClientOpId: "op", BaseHash: "b", Context: "c"})
		require.NoError(t, err)
		v, path, _, old, _, ctx, err := ExtractMsgMeta(true, action, raw)
		require.NoError(t, err)
		require.Equal(t, []string{"v", "p", "o", "c", "op"}, []string{v, path, old, ctx, ExtractClientOpID(true, action, raw)})
		var dest dto.StructureCommitRequest
		ok, err := DeReceiveProtobufToDTO(action, raw, &dest)
		require.NoError(t, err)
		require.True(t, ok)
		require.Equal(t, "b", dest.BaseHash)
		require.True(t, isVaultScopedAction(action))
		require.True(t, isCommitAction(action))
		require.True(t, strings.HasSuffix(resolveRBACFunction(action), "_w"))
		require.Equal(t, action+"Ack", resolveAckAction(action))
	}
}

func TestStrictUploadSessionRace(t *testing.T) {
	t.Chdir(t.TempDir())
	a := newTestAppWithServices(&app.Services{})
	a.Config().Server.RequireResourceCommit = true
	h := newTestWSHarness(t, 19, "p:ws c:* f:file_w", "v", false, 2)
	wh := NewFileWSHandler(a)
	type result struct {
		session *FileUploadBinaryChunkSession
		err     error
	}
	results := make(chan result, 12)
	start := make(chan struct{})
	for i := 0; i < cap(results); i++ {
		go func() {
			<-start
			p := &dto.NoteModifyOrCreateRequest{Vault: "v", Path: "a.bin", ClientOpID: "same"}
			s, err := wh.handleFileUploadSessionCreate(h.ServerConn, "v", "a.bin", "hash", "42", 4, 1, 2, "ctx", "same", p)
			results <- result{s, err}
		}()
	}
	close(start)
	var session *FileUploadBinaryChunkSession
	for i := 0; i < cap(results); i++ {
		r := <-results
		require.NoError(t, r.err)
		if session != nil {
			require.Same(t, session, r.session)
		}
		session = r.session
	}
	session.abortCompletion(h.ServerConn)
}

func TestStrictLegacyGate(t *testing.T) {
	a := newTestAppWithServices(&app.Services{})
	a.Config().Server.RequireResourceCommit = true
	a.Config().Server.RequireNoteCommit = true
	h := newTestWSHarness(t, 20, "p:ws c:* f:*", "v", false, 2)
	raw := []byte("{\"vault\":\"v\",\"path\":\"doc\",\"clientOpId\":\"gate\"}")
	for _, act := range []string{NoteReceiveDelete, NoteReceiveRename, SettingReceiveModify, SettingReceiveDelete, SettingReceiveClear, FileReceiveUploadCheck, FileReceiveDelete, FileReceiveRename, FolderReceiveModify, FolderReceiveDelete, FolderReceiveRename} {
		require.False(t, allowLegacyAction(a, h.ServerConn, &pkgapp.WebSocketMessage{Type: act, Data: raw}))
		frame := h.Capture.nextFrame(t, time.Second)
		require.False(t, frame.Res.Status)
		require.Equal(t, "COMMIT_REQUIRED", frame.Res.Details)
	}
}
