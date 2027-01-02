package websocket_router

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"sync"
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
	"github.com/haierkeys/fast-note-sync-service/pkg/code"
	"github.com/haierkeys/fast-note-sync-service/pkg/util"
	"github.com/haierkeys/fast-note-sync-service/pkg/writequeue"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
	"go.uber.org/zap"
	"google.golang.org/protobuf/proto"
	"gorm.io/driver/sqlite"
	"gorm.io/gorm"
)

func setupVNextWSFixture(t *testing.T, uid int64, useProtobuf bool, scope, vaults string) (*app.App, *dao.Dao, *testWSHarness) {
	t.Helper()
	t.Chdir(t.TempDir())
	ctx := context.Background()
	require.NoError(t, os.MkdirAll("storage/database", 0755))
	cfg := &config.DatabaseConfig{Type: "sqlite", Path: "storage/database/test.db", EnableWriteQueue: util.Ptr(false)}
	mainDB, err := gorm.Open(sqlite.Open(cfg.Path), &gorm.Config{})
	require.NoError(t, err)
	d := dao.New(mainDB, ctx, dao.WithConfig(cfg), dao.WithUserDatabaseConfig(cfg), dao.WithLogger(zap.NewNop()), dao.WithBleveManager(dao.NewBleveManager(util.Ptr(false), nil, zap.NewNop())))
	t.Cleanup(func() { _ = d.CloseAll() })
	require.NoError(t, mainDB.AutoMigrate(&model.User{}))
	require.NoError(t, mainDB.Create(&model.User{UID: uid}).Error)
	vdb := d.ResolveDB(fmt.Sprintf("user_vault_%d", uid))
	require.NoError(t, vdb.AutoMigrate(&model.Vault{}))
	require.NoError(t, vdb.Create(&model.Vault{ID: 9, Vault: "v"}).Error)

	v := new(mocks.MockVaultService)
	v.On("MustGetID", mock.Anything, uid, "v").Return(int64(9), nil)
	v.On("GetOrCreate", mock.Anything, uid, "v").Return(&domain.Vault{ID: 9, Name: "v"}, nil)

	notes := dao.NewNoteRepository(d)
	settings := dao.NewSettingRepository(d)
	folders := dao.NewFolderRepository(d)
	files := dao.NewFileRepository(d)

	a := newTestAppWithServices(&app.Services{
		VaultService:   v,
		NoteService:    service.NewNoteService(nil, notes, nil, nil, nil, dao.NewUserShareRepository(d), nil, v, service.NewFolderService(dao.NewFolderRepository(d), dao.NewNoteRepository(d), dao.NewFileRepository(d), v, nil, nil, nil, nil), nil, nil, nil, nil),
		SettingService: service.NewSettingService(settings, v, nil, nil),
		FolderService:  service.NewFolderService(folders, nil, nil, v, nil, nil, nil, nil),
		FileService:    service.NewFileService(nil, files, nil, v, service.NewFolderService(dao.NewFolderRepository(d), dao.NewNoteRepository(d), dao.NewFileRepository(d), v, nil, nil, nil, nil), nil, nil, nil, nil),
	})
	a.Infra.Dao = d
	a.Config().Server.EnableCommitProtocol = util.Ptr(true)
	t.Setenv("FNS_SYNC_JOURNAL_DIR", t.TempDir())
	h := newTestWSHarness(t, uid, scope, vaults, useProtobuf, 2)
	h.WSS.SetSyncOutbox(d)
	return a, d, h
}

func decodeConflictPayload(t *testing.T, f capturedWSFrame, pb bool) map[string]any {
	t.Helper()
	if !pb {
		return requireJSONDataMap(t, f)
	}
	require.NotNil(t, f.PBResp)
	require.False(t, f.PBResp.Status)
	var m map[string]any
	require.NoError(t, json.Unmarshal(f.PBResp.Data, &m), "protobuf structured conflict error must carry JSON payload")
	return m
}

func TestVNext_HybridCoexistence_ConflictSnapshot_TombstoneRecreate(t *testing.T) {
	for _, pb := range []bool{false, true} {
		mode := "json"
		if pb {
			mode = "protobuf"
		}
		t.Run(mode, func(t *testing.T) {
			a, d, h := setupVNextWSFixture(t, 81, pb, "p:ws c:* f:*", "v")
			c := h.ServerConn
			noteH := NewNoteWSHandler(a)
			settingH := NewSettingWSHandler(a)
			folderH := NewFolderWSHandler(a)
			fileH := NewFileWSHandler(a)
			baseH := NewWSHandler(a)

			marshalModify := func(req dto.NoteModifyOrCreateRequest) []byte {
				if pb {
					raw, err := proto.Marshal(&v1.NoteModifyOrCreateRequest{
						Vault: req.Vault, Path: req.Path, PathHash: req.PathHash, BaseHash: req.BaseHash,
						Content: req.Content, ContentHash: req.ContentHash, Ctime: req.Ctime, Mtime: req.Mtime,
						Context: req.Context, ClientOpId: req.ClientOpID,
					})
					require.NoError(t, err)
					return raw
				}
				raw, err := json.Marshal(req)
				require.NoError(t, err)
				return raw
			}
			marshalStructure := func(req dto.StructureCommitRequest) []byte {
				if pb {
					raw, err := proto.Marshal(&v1.StructureCommitRequest{
						Vault: req.Vault, Path: req.Path, OldPath: req.OldPath,
						BaseHash: req.BaseHash, TargetBaseHash: req.TargetBaseHash,
						Context: req.Context, ClientOpId: req.ClientOpID,
					})
					require.NoError(t, err)
					return raw
				}
				raw, err := json.Marshal(req)
				require.NoError(t, err)
				return raw
			}

			// 1. Hybrid mode: NoteCommit succeeds while RequireNoteCommit == false
			req := dto.NoteModifyOrCreateRequest{
				Vault: "v", Path: "hello.md", PathHash: util.EncodeHash32("hello.md"),
				BaseHash: "absent", Content: "v1-body", ContentHash: util.EncodeHash32("v1-body"),
				Ctime: 1700000000000, Mtime: 1700000000100, Context: "c1", ClientOpID: "op-n1",
			}
			noteH.NoteCommit(c, &pkgapp.WebSocketMessage{Type: NoteReceiveCommit, Data: marshalModify(req)})
			f := h.Capture.nextFrame(t, 2*time.Second)
			require.Equal(t, NoteCommitAck, f.Action)
			var rev1 string
			if pb {
				require.True(t, f.PBResp.Status)
				var ack v1.NoteModifyAckMessage
				require.NoError(t, proto.Unmarshal(f.PBResp.Data, &ack))
				require.Equal(t, "op-n1", ack.ClientOpId)
				require.True(t, strings.HasPrefix(ack.Revision, "sha256:"))
				rev1 = ack.Revision
			} else {
				require.True(t, f.Res.Status)
				m := requireJSONDataMap(t, f)
				require.Equal(t, "op-n1", m["clientOpId"])
				rev1, _ = m["revision"].(string)
				require.True(t, strings.HasPrefix(rev1, "sha256:"))
			}

			// 2. Idempotent replay echoes exact same revision
			noteH.NoteCommit(c, &pkgapp.WebSocketMessage{Type: NoteReceiveCommit, Data: marshalModify(req)})
			fReplay := h.Capture.nextFrame(t, 2*time.Second)
			if pb {
				var ack v1.NoteModifyAckMessage
				require.NoError(t, proto.Unmarshal(fReplay.PBResp.Data, &ack))
				require.Equal(t, rev1, ack.Revision)
			} else {
				require.Equal(t, rev1, requireJSONDataMap(t, fReplay)["revision"])
			}

			// 3. Hybrid coexistence: legacy NoteModify updates the note (not rejected since RequireNoteCommit=false)
			legacyReq := dto.NoteModifyOrCreateRequest{
				Vault: "v", Path: "hello.md", PathHash: util.EncodeHash32("hello.md"),
				Content: "v2-legacy", ContentHash: util.EncodeHash32("v2-legacy"),
				Ctime: 1700000000000, Mtime: 1700000000200, Context: "c-legacy", ClientOpID: "op-leg1",
			}
			noteH.NoteModify(c, &pkgapp.WebSocketMessage{Type: NoteReceiveModify, Data: marshalModify(legacyReq)})
			fLeg := h.Capture.nextFrame(t, 2*time.Second)
			require.Equal(t, string(NoteModifyAck), fLeg.Action)
			var rev2 string
			if pb {
				require.True(t, fLeg.PBResp.Status)
				var ack v1.NoteModifyAckMessage
				require.NoError(t, proto.Unmarshal(fLeg.PBResp.Data, &ack))
				rev2 = ack.Revision
			} else {
				require.True(t, fLeg.Res.Status)
				rev2, _ = requireJSONDataMap(t, fLeg)["revision"].(string)
			}
			require.NotEmpty(t, rev2)
			require.NotEqual(t, rev1, rev2)

			// 4. Stale vNext NoteCommit receives structured ConflictSnapshot with inline content & authoritative rev2
			staleReq := req
			staleReq.ClientOpID = "op-n2-stale"
			staleReq.BaseHash = rev1
			staleReq.Content = "v2-conflicting"
			staleReq.ContentHash = util.EncodeHash32(staleReq.Content)
			staleReq.Mtime = 1700000000300
			noteH.NoteCommit(c, &pkgapp.WebSocketMessage{Type: NoteReceiveCommit, Data: marshalModify(staleReq)})
			fConflict := h.Capture.nextFrame(t, 2*time.Second)
			require.Equal(t, NoteCommitAck, fConflict.Action)
			conflictPayload := decodeConflictPayload(t, fConflict, pb)
			require.Equal(t, "op-n2-stale", conflictPayload["clientOpId"])
			require.Equal(t, "REVISION_CHANGED", conflictPayload["reason"])
			snap, ok := conflictPayload["conflict"].(map[string]any)
			require.True(t, ok)
			require.Equal(t, "modified", snap["cause"])
			require.Equal(t, rev2, snap["revision"])
			require.Equal(t, "v2-legacy", snap["content"])
			require.Equal(t, true, snap["exists"])
			require.Equal(t, false, snap["deleted"])

			// 5. Delete note -> ACK returns deleted:<lastTime>; absent recreate rejected; deleted:<lastTime> recreate succeeds
			delReq := dto.StructureCommitRequest{Vault: "v", Path: "hello.md", BaseHash: rev2, Context: "c-del", ClientOpID: "op-del1"}
			noteH.NoteStructureCommit(c, &pkgapp.WebSocketMessage{Type: NoteReceiveCommitDelete, Data: marshalStructure(delReq)})
			fDel := h.Capture.nextFrame(t, 2*time.Second)
			require.Equal(t, NoteCommitDeleteAck, fDel.Action)
			var tombRev string
			if pb {
				require.True(t, fDel.PBResp.Status)
				var ack v1.NoteDeleteAckMessage
				require.NoError(t, proto.Unmarshal(fDel.PBResp.Data, &ack))
				tombRev = ack.Revision
			} else {
				require.True(t, fDel.Res.Status)
				tombRev, _ = requireJSONDataMap(t, fDel)["revision"].(string)
			}
			require.True(t, strings.HasPrefix(tombRev, "deleted:"))

			// 5a. Recreate with baseHash="absent" MUST fail with cause="deleted"
			recreateAbsent := req
			recreateAbsent.ClientOpID = "op-recreate-absent"
			recreateAbsent.BaseHash = "absent"
			noteH.NoteCommit(c, &pkgapp.WebSocketMessage{Type: NoteReceiveCommit, Data: marshalModify(recreateAbsent)})
			fTombErr := h.Capture.nextFrame(t, 2*time.Second)
			tombConflict := decodeConflictPayload(t, fTombErr, pb)["conflict"].(map[string]any)
			require.Equal(t, "deleted", tombConflict["cause"])
			require.Equal(t, tombRev, tombConflict["revision"])
			require.Equal(t, true, tombConflict["deleted"])

			// 5b. Recreate with baseHash=tombRev MUST succeed!
			recreateAck := req
			recreateAck.ClientOpID = "op-recreate-ok"
			recreateAck.BaseHash = tombRev
			recreateAck.Content = "v3-reborn"
			recreateAck.ContentHash = util.EncodeHash32("v3-reborn")
			recreateAck.Mtime = 1700000000400
			noteH.NoteCommit(c, &pkgapp.WebSocketMessage{Type: NoteReceiveCommit, Data: marshalModify(recreateAck)})
			fReborn := h.Capture.nextFrame(t, 2*time.Second)
			require.Equal(t, NoteCommitAck, fReborn.Action)
			var rev3 string
			if pb {
				require.True(t, fReborn.PBResp.Status)
				var ack v1.NoteModifyAckMessage
				require.NoError(t, proto.Unmarshal(fReborn.PBResp.Data, &ack))
				rev3 = ack.Revision
			} else {
				require.True(t, fReborn.Res.Status)
				rev3, _ = requireJSONDataMap(t, fReborn)["revision"].(string)
			}
			require.True(t, strings.HasPrefix(rev3, "sha256:"))

			// 6. Rename onto a tombstoned target using targetBaseHash="deleted:<ts>"
			targetNote := dto.NoteModifyOrCreateRequest{
				Vault: "v", Path: "dst.md", PathHash: util.EncodeHash32("dst.md"),
				BaseHash: "absent", Content: "old-dst", ContentHash: util.EncodeHash32("old-dst"),
				Ctime: 1700000000000, Mtime: 1700000000100, Context: "c-dst", ClientOpID: "op-dst-create",
			}
			noteH.NoteCommit(c, &pkgapp.WebSocketMessage{Type: NoteReceiveCommit, Data: marshalModify(targetNote)})
			fDst := h.Capture.nextFrame(t, 2*time.Second)
			var dstRev string
			if pb {
				var ack v1.NoteModifyAckMessage
				require.NoError(t, proto.Unmarshal(fDst.PBResp.Data, &ack))
				dstRev = ack.Revision
			} else {
				dstRev = requireJSONDataMap(t, fDst)["revision"].(string)
			}
			noteH.NoteStructureCommit(c, &pkgapp.WebSocketMessage{
				Type: NoteReceiveCommitDelete,
				Data: marshalStructure(dto.StructureCommitRequest{Vault: "v", Path: "dst.md", BaseHash: dstRev, ClientOpID: "op-dst-del"}),
			})
			fDstDel := h.Capture.nextFrame(t, 2*time.Second)
			var dstTombRev string
			if pb {
				var ack v1.NoteDeleteAckMessage
				require.NoError(t, proto.Unmarshal(fDstDel.PBResp.Data, &ack))
				dstTombRev = ack.Revision
			} else {
				dstTombRev = requireJSONDataMap(t, fDstDel)["revision"].(string)
			}
			// Rename without targetBaseHash -> target_exists
			noteH.NoteStructureCommit(c, &pkgapp.WebSocketMessage{
				Type: NoteReceiveCommitRename,
				Data: marshalStructure(dto.StructureCommitRequest{Vault: "v", Path: "dst.md", OldPath: "hello.md", BaseHash: rev3, ClientOpID: "op-ren-fail"}),
			})
			fRenFail := h.Capture.nextFrame(t, 2*time.Second)
			renConflict := decodeConflictPayload(t, fRenFail, pb)["conflict"].(map[string]any)
			require.Equal(t, "target_exists", renConflict["cause"])
			require.Equal(t, dstTombRev, renConflict["revision"])

			// Rename WITH targetBaseHash=dstTombRev -> succeeds
			noteH.NoteStructureCommit(c, &pkgapp.WebSocketMessage{
				Type: NoteReceiveCommitRename,
				Data: marshalStructure(dto.StructureCommitRequest{Vault: "v", Path: "dst.md", OldPath: "hello.md", BaseHash: rev3, TargetBaseHash: dstTombRev, ClientOpID: "op-ren-ok"}),
			})
			fRenOk := h.Capture.nextFrame(t, 2*time.Second)
			require.Equal(t, NoteCommitRenameAck, fRenOk.Action)
			var revDstFinal string
			if pb {
				require.True(t, fRenOk.PBResp.Status)
				var ack v1.NoteRenameAckMessage
				require.NoError(t, proto.Unmarshal(fRenOk.PBResp.Data, &ack))
				revDstFinal = ack.Revision
			} else {
				require.True(t, fRenOk.Res.Status)
				revDstFinal = requireJSONDataMap(t, fRenOk)["revision"].(string)
			}
			require.True(t, strings.HasPrefix(revDstFinal, "sha256:"))

			// 7. FileCommit fast-fail BEFORE upload when baseHash is stale
			body := []byte("attachment-bytes")
			fileReq := dto.NoteModifyOrCreateRequest{
				Vault: "v", Path: "img.bin", PathHash: util.EncodeHash32("img.bin"),
				BaseHash: "absent", Content: fmt.Sprintf("%d:%x", len(body), sha256.Sum256(body)),
				ContentHash: util.EncodeHash32Bytes(body), Ctime: 1700000000000, Mtime: 1700000000100,
				ClientOpID: "op-f1",
			}
			fileH.FileCommit(c, &pkgapp.WebSocketMessage{Type: FileReceiveCommit, Data: marshalModify(fileReq)})
			fUp := h.Capture.nextFrame(t, 2*time.Second)
			require.Equal(t, string(FileUpload), fUp.Action)
			var sessID string
			if pb {
				var up v1.FileSyncUploadMessage
				require.NoError(t, proto.Unmarshal(fUp.PBResp.Data, &up))
				sessID = up.SessionId
			} else {
				sessID = requireJSONDataMap(t, fUp)["sessionId"].(string)
			}
			fileH.FileUploadChunkBinary(c, makeBinaryChunkPacket(sessID, 0, body))
			fFileAck := h.Capture.nextFrame(t, 2*time.Second)
			require.Equal(t, FileCommitAck, fFileAck.Action)
			var fileRev string
			if pb {
				require.True(t, fFileAck.PBResp.Status)
				var ack v1.FileUploadAckMessage
				require.NoError(t, proto.Unmarshal(fFileAck.PBResp.Data, &ack))
				fileRev = ack.Revision
			} else {
				require.True(t, fFileAck.Res.Status)
				fileRev = requireJSONDataMap(t, fFileAck)["revision"].(string)
			}
			require.True(t, strings.HasPrefix(fileRev, "sha256:"))

			// Stale FileCommit with baseHash="absent" fails FAST with FileCommitAck (NO FileUpload session!)
			staleFile := fileReq
			staleFile.ClientOpID = "op-f2-stale"
			fileH.FileCommit(c, &pkgapp.WebSocketMessage{Type: FileReceiveCommit, Data: marshalModify(staleFile)})
			fFastFail := h.Capture.nextFrame(t, 2*time.Second)
			require.Equal(t, FileCommitAck, fFastFail.Action)
			fileConflict := decodeConflictPayload(t, fFastFail, pb)["conflict"].(map[string]any)
			require.Equal(t, "already_exists", fileConflict["cause"])
			require.Equal(t, fileRev, fileConflict["revision"])
			require.Equal(t, true, fileConflict["contentOmitted"])

			// 8. Setting + Folder tombstone recreation sanity
			setReq := dto.NoteModifyOrCreateRequest{
				Vault: "v", Path: ".obsidian/a.json", PathHash: util.EncodeHash32(".obsidian/a.json"),
				BaseHash: "absent", Content: `{"k":1}`, ContentHash: util.EncodeHash32(`{"k":1}`),
				Ctime: 1700000000000, Mtime: 1700000000100, ClientOpID: "op-s1",
			}
			settingH.SettingCommit(c, &pkgapp.WebSocketMessage{Type: SettingReceiveCommit, Data: marshalModify(setReq)})
			fS1 := h.Capture.nextFrame(t, 2*time.Second)
			var setRev string
			if pb {
				var ack v1.SettingModifyAckMessage
				require.NoError(t, proto.Unmarshal(fS1.PBResp.Data, &ack))
				setRev = ack.Revision
			} else {
				setRev = requireJSONDataMap(t, fS1)["revision"].(string)
			}
			require.True(t, strings.HasPrefix(setRev, "sha256:"))

			folderReq := dto.NoteModifyOrCreateRequest{
				Vault: "v", Path: "sub", PathHash: util.EncodeHash32("sub"),
				BaseHash: "absent", Ctime: 1700000000000, Mtime: 1700000000100, ClientOpID: "op-d1",
			}
			folderH.FolderCommit(c, &pkgapp.WebSocketMessage{Type: FolderReceiveCommit, Data: marshalModify(folderReq)})
			fD1 := h.Capture.nextFrame(t, 2*time.Second)
			var folderRev string
			if pb {
				var ack v1.FolderModifyAckMessage
				require.NoError(t, proto.Unmarshal(fD1.PBResp.Data, &ack))
				folderRev = ack.Revision
			} else {
				folderRev = requireJSONDataMap(t, fD1)["revision"].(string)
			}
			require.True(t, strings.HasPrefix(folderRev, "sha256:"))
			baseH.ResourceStructureCommit(c, &pkgapp.WebSocketMessage{
				Type: FolderReceiveCommitDelete,
				Data: marshalStructure(dto.StructureCommitRequest{Vault: "v", Path: "sub", BaseHash: folderRev, ClientOpID: "op-d-del"}),
			})
			fDDel := h.Capture.nextFrame(t, 2*time.Second)
			var folderTomb string
			if pb {
				var ack v1.FolderDeleteAckMessage
				require.NoError(t, proto.Unmarshal(fDDel.PBResp.Data, &ack))
				folderTomb = ack.Revision
			} else {
				folderTomb = requireJSONDataMap(t, fDDel)["revision"].(string)
			}
			require.True(t, strings.HasPrefix(folderTomb, "deleted:"))
			folderReq.BaseHash = folderTomb
			folderReq.ClientOpID = "op-d-reborn"
			folderH.FolderCommit(c, &pkgapp.WebSocketMessage{Type: FolderReceiveCommit, Data: marshalModify(folderReq)})
			fDReborn := h.Capture.nextFrame(t, 2*time.Second)
			if pb {
				require.True(t, fDReborn.PBResp.Status)
			} else {
				require.True(t, fDReborn.Res.Status)
			}

			// 9. ResourceHeads batch query across live + deleted + absent notes
			headsRaw, _ := json.Marshal(map[string]any{
				"vault":   "v",
				"kind":    "note",
				"paths":   []string{"dst.md", "hello.md", "never.md"},
				"context": "ctx-heads",
			})
			require.True(t, NewMessageInterceptor(a)(c, &pkgapp.WebSocketMessage{Type: ResourceReceiveHeads, Data: headsRaw}))
			baseH.ResourceHeads(c, &pkgapp.WebSocketMessage{Type: ResourceReceiveHeads, Data: headsRaw})
			fHeads := h.Capture.nextFrame(t, 2*time.Second)
			require.Equal(t, ResourceHeadsAck, fHeads.Action)
			var headsResp struct {
				Kind  string                `json:"kind"`
				Items []domain.ResourceHead `json:"items"`
			}
			if pb {
				require.True(t, fHeads.PBResp.Status)
				require.NoError(t, json.Unmarshal(fHeads.PBResp.Data, &headsResp))
			} else {
				require.True(t, fHeads.Res.Status)
				raw, err := json.Marshal(fHeads.Res.Data)
				require.NoError(t, err)
				require.NoError(t, json.Unmarshal(raw, &headsResp))
			}
			require.Equal(t, "note", headsResp.Kind)
			require.Len(t, headsResp.Items, 3)
			require.True(t, headsResp.Items[0].Exists)
			require.Equal(t, revDstFinal, headsResp.Items[0].Revision)
			require.False(t, headsResp.Items[1].Exists)
			require.True(t, headsResp.Items[1].Deleted)
			require.True(t, strings.HasPrefix(headsResp.Items[1].Revision, "deleted:"))
			require.False(t, headsResp.Items[2].Exists)
			require.False(t, headsResp.Items[2].Deleted)
			require.Equal(t, "absent", headsResp.Items[2].Revision)

			// 10. Receipt retention GC preserves outbox-referenced receipts and prunes old flushed receipts
			noteDB := d.ResolveDB("user_81")
			oldCutoff := time.Now().Add(time.Hour).UnixMilli()
			// Inject a synthetic outbox row referencing one receipt key to verify protection
			var oneReceipt model.OperationReceipt
			require.NoError(t, noteDB.First(&oneReceipt).Error)
			require.NoError(t, noteDB.Create(&model.SyncOutbox{
				VaultID: oneReceipt.VaultID, OperationKey: oneReceipt.OperationKey, Kind: "note", Stamp: oneReceipt.LastTime,
			}).Error)
			pruned, err := d.PruneExpiredReceipts(context.Background(), 81, oldCutoff)
			require.NoError(t, err)
			require.Positive(t, pruned)
			var stillProtected int64
			require.NoError(t, noteDB.Model(&model.OperationReceipt{}).Where("operation_key = ?", oneReceipt.OperationKey).Count(&stillProtected).Error)
			require.EqualValues(t, 1, stillProtected)
			require.NoError(t, noteDB.Where("operation_key = ?", oneReceipt.OperationKey).Delete(&model.SyncOutbox{}).Error)
		})
	}
}

func TestVNext_InterceptorVersionGateAndResourceHeadsRBAC(t *testing.T) {
	a, _, h := setupVNextWSFixture(t, 82, false, "p:ws c:* f:note_r", "v")
	c := h.ServerConn
	baseH := NewWSHandler(a)

	// RBAC: note_r token cannot query ResourceHeads for kind=file
	fileHeadsRaw, _ := json.Marshal(map[string]any{"vault": "v", "kind": "file", "paths": []string{"a.bin"}, "context": "ctx-rbac"})
	baseH.ResourceHeads(c, &pkgapp.WebSocketMessage{Type: ResourceReceiveHeads, Data: fileHeadsRaw})
	fDenied := h.Capture.nextFrame(t, 2*time.Second)
	require.Equal(t, ResourceHeadsAck, fDenied.Action)
	require.False(t, fDenied.Res.Status)
	require.Equal(t, code.ErrorAuthTokenScopeRestricted.Code(), fDenied.Res.Code)

	// Interceptor rejects version-gated client BEFORE any write
	a.Config().Server.MinClientVersion = "3.3.0"
	interceptor := NewMessageInterceptor(a)
	rawNote, _ := json.Marshal(dto.NoteModifyOrCreateRequest{Vault: "v", Path: "x.md", ClientOpID: "op-blocked", Context: "ctx-b"})
	require.False(t, interceptor(c, &pkgapp.WebSocketMessage{Type: NoteReceiveCommit, Data: rawNote}))
	fGate := h.Capture.nextFrame(t, 2*time.Second)
	require.Equal(t, NoteCommitAck, fGate.Action)
	require.False(t, fGate.Res.Status)
	require.Equal(t, code.ErrorClientVersionTooOld.Code(), fGate.Res.Code)
	require.Equal(t, "CLIENT_VERSION_TOO_OLD", fGate.Res.Details)
	m := requireJSONDataMap(t, fGate)
	require.Equal(t, "op-blocked", m["clientOpId"])
	require.Equal(t, true, m["upgradeRequired"])
	require.Equal(t, "3.3.0", m["minClientVersion"])
}

// TestVNext_ConcurrentNoteAndSettingCommits_NoSQLiteBusy reproduces Bug #3:
// parallel WS workers firing concurrent NoteCommit + SettingCommit + FlushSyncJournal
// with the default SQLite write queue enabled must return 100% success ACKs with zero
// SQLITE_BUSY (5) or SQLITE_BUSY_SNAPSHOT (517) failures.
func TestVNext_ConcurrentNoteAndSettingCommits_NoSQLiteBusy(t *testing.T) {
	t.Chdir(t.TempDir())
	ctx := context.Background()
	const uid int64 = 83
	require.NoError(t, os.MkdirAll("storage/database", 0755))

	cfg := &config.DatabaseConfig{
		Type:             "sqlite",
		Path:             "storage/database/db.sqlite3",
		EnableWriteQueue: util.Ptr(true),
	}
	mainDB, err := dao.NewEngine(*cfg, zap.NewNop())
	require.NoError(t, err)
	wqCfg := writequeue.Config{QueueCapacity: 1000, WriteTimeout: 30 * time.Second, IdleTimeout: 10 * time.Minute}
	wqm := writequeue.New(&wqCfg, zap.NewNop())
	d := dao.New(mainDB, ctx,
		dao.WithConfig(cfg),
		dao.WithLogger(zap.NewNop()),
		dao.WithWriteQueueManager(wqm),
		dao.WithBleveManager(dao.NewBleveManager(util.Ptr(false), nil, zap.NewNop())),
	)
	t.Cleanup(func() {
		shutCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		_ = wqm.Shutdown(shutCtx)
		cancel()
		_ = d.CloseAll()
	})
	require.NoError(t, mainDB.AutoMigrate(&model.User{}))
	require.NoError(t, mainDB.Create(&model.User{UID: uid}).Error)
	vdb := d.ResolveDB(fmt.Sprintf("user_vault_%d", uid))
	require.NoError(t, vdb.AutoMigrate(&model.Vault{}))
	require.NoError(t, vdb.Create(&model.Vault{ID: 9, Vault: "v"}).Error)

	v := new(mocks.MockVaultService)
	v.On("MustGetID", mock.Anything, uid, "v").Return(int64(9), nil)
	v.On("GetOrCreate", mock.Anything, uid, "v").Return(&domain.Vault{ID: 9, Name: "v"}, nil)

	a := newTestAppWithServices(&app.Services{
		VaultService:   v,
		NoteService:    service.NewNoteService(nil, dao.NewNoteRepository(d), nil, nil, nil, dao.NewUserShareRepository(d), nil, v, service.NewFolderService(dao.NewFolderRepository(d), dao.NewNoteRepository(d), dao.NewFileRepository(d), v, nil, nil, nil, nil), nil, nil, nil, nil),
		SettingService: service.NewSettingService(dao.NewSettingRepository(d), v, nil, nil),
		FolderService:  service.NewFolderService(dao.NewFolderRepository(d), nil, nil, v, nil, nil, nil, nil),
		FileService:    service.NewFileService(nil, dao.NewFileRepository(d), nil, v, service.NewFolderService(dao.NewFolderRepository(d), dao.NewNoteRepository(d), dao.NewFileRepository(d), v, nil, nil, nil, nil), nil, nil, nil, nil),
	})
	a.Infra.Dao = d
	a.Config().Server.EnableCommitProtocol = util.Ptr(true)
	t.Setenv("FNS_SYNC_JOURNAL_DIR", t.TempDir())
	h := newTestWSHarness(t, uid, "p:ws c:* f:note_rw,setting_rw,folder_rw,file_rw", "v", false, 2)
	h.WSS.SetSyncOutbox(d)

	noteH := NewNoteWSHandler(a)
	settingH := NewSettingWSHandler(a)

	const noteCount = 25
	const settingCount = 10
	const total = noteCount + settingCount

	start := make(chan struct{})
	var wg sync.WaitGroup

	for i := 0; i < noteCount; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			<-start
			body := fmt.Sprintf("concurrent note body #%d", idx)
			raw, err := json.Marshal(dto.NoteModifyOrCreateRequest{
				Vault:       "v",
				Path:        fmt.Sprintf("concurrent/note-%02d.md", idx),
				Content:     body,
				ContentHash: util.EncodeHash32(body),
				Ctime:       1700000000000 + int64(idx),
				Mtime:       1700000000000 + int64(idx),
				BaseHash:    "absent",
				ClientOpID:  fmt.Sprintf("ws-note-op-%02d", idx),
				Context:     fmt.Sprintf("ctx-n-%02d", idx),
			})
			require.NoError(t, err)
			noteH.NoteCommit(h.ServerConn, &pkgapp.WebSocketMessage{Type: NoteReceiveCommit, Data: raw})
		}(i)
	}

	for i := 0; i < settingCount; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			<-start
			body := fmt.Sprintf(`{"s":%d}`, idx)
			raw, err := json.Marshal(dto.NoteModifyOrCreateRequest{
				Vault:       "v",
				Path:        fmt.Sprintf(".obsidian/concurrent-%02d.json", idx),
				Content:     body,
				ContentHash: util.EncodeHash32(body),
				Ctime:       1700000000000 + int64(idx),
				Mtime:       1700000000000 + int64(idx),
				BaseHash:    "absent",
				ClientOpID:  fmt.Sprintf("ws-setting-op-%02d", idx),
				Context:     fmt.Sprintf("ctx-s-%02d", idx),
			})
			require.NoError(t, err)
			settingH.SettingCommit(h.ServerConn, &pkgapp.WebSocketMessage{Type: SettingReceiveCommit, Data: raw})
		}(i)
	}

	close(start)
	wg.Wait()

	acks := 0
	for acks < total {
		f := h.Capture.nextFrame(t, 5*time.Second)
		if f.Action != NoteCommitAck && f.Action != SettingCommitAck {
			continue
		}
		require.True(t, f.Res.Status, "expected success ACK for %s, got code=%d msg=%s details=%s", f.Action, f.Res.Code, f.Res.Message, f.Res.Details)
		acks++
	}
	require.Equal(t, total, acks)
}
