package websocket_router

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/haierkeys/fast-note-sync-service/internal/domain"
	"github.com/haierkeys/fast-note-sync-service/internal/dto"
	v1 "github.com/haierkeys/fast-note-sync-service/internal/proto/v1"
	pkgapp "github.com/haierkeys/fast-note-sync-service/pkg/app"
	"github.com/haierkeys/fast-note-sync-service/pkg/util"
	"github.com/lxzan/gws"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/proto"
)

func connectTestPeer(t *testing.T, h *testWSHarness, uid int64, useProtobuf bool) *captureClientHandler {
	t.Helper()
	wsURL := "ws" + strings.TrimPrefix(h.HTTPServer.URL, "http") + "/ws?client=obsidianPlugin&clientName=PeerDevice&clientVersion=2.4.1"
	if useProtobuf {
		wsURL += "&protocol=protobuf&pv=3&pb=1"
	} else {
		wsURL += "&pv=3&pb=0"
	}
	capH := newCaptureClientHandler()
	conn, _, err := gws.NewClient(capH, &gws.ClientOption{Addr: wsURL, RequestHeader: http.Header{}})
	require.NoError(t, err)
	go conn.ReadLoop()

	tm := pkgapp.NewTokenManager(pkgapp.TokenConfig{
		SecretKey: "test-secret",
		Issuer:    "test",
		Expiry:    time.Hour,
	})
	tok, err := tm.Generate(uid, "peer", "127.0.0.1", 2, "nonce-peer")
	require.NoError(t, err)
	require.NoError(t, conn.WriteMessage(gws.OpcodeText, []byte("Authorization|"+tok)))
	authFrame := capH.nextFrame(t, 3*time.Second)
	require.Equal(t, "Authorization", authFrame.Action)

	t.Cleanup(func() {
		_ = conn.NetConn().Close()
	})
	return capH
}

func queryResourceHead(t *testing.T, baseH *WSHandler, h *testWSHarness, pb bool, kind, path string) domain.ResourceHead {
	t.Helper()
	raw, err := json.Marshal(map[string]any{
		"vault":   "v",
		"kind":    kind,
		"paths":   []string{path},
		"context": "ctx-head-" + kind,
	})
	require.NoError(t, err)
	baseH.ResourceHeads(h.ServerConn, &pkgapp.WebSocketMessage{Type: ResourceReceiveHeads, Data: raw})
	f := h.Capture.nextFrame(t, 2*time.Second)
	require.Equal(t, ResourceHeadsAck, f.Action)

	var resp struct {
		Kind  string                `json:"kind"`
		Items []domain.ResourceHead `json:"items"`
	}
	if pb {
		require.NotNil(t, f.PBResp)
		require.True(t, f.PBResp.Status)
		require.NoError(t, json.Unmarshal(f.PBResp.Data, &resp))
	} else {
		require.NotNil(t, f.Res)
		require.True(t, f.Res.Status)
		b, err := json.Marshal(f.Res.Data)
		require.NoError(t, err)
		require.NoError(t, json.Unmarshal(b, &resp))
	}
	require.Len(t, resp.Items, 1)
	return resp.Items[0]
}

func waitActionFrame(t *testing.T, capH *captureClientHandler, action string) capturedWSFrame {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		f := capH.nextFrame(t, time.Until(deadline))
		if f.Action == action {
			return f
		}
	}
	t.Fatalf("timed out waiting for frame action %q", action)
	return capturedWSFrame{}
}

func TestCanonicalRevisionMatchesResourceHeads_AcrossAllSyncAndBroadcastPaths(t *testing.T) {
	for _, pb := range []bool{false, true} {
		mode := "json"
		if pb {
			mode = "protobuf"
		}
		t.Run(mode, func(t *testing.T) {
			const uid int64 = 91
			a, _, h := setupVNextWSFixture(t, uid, pb, "p:ws c:* f:*", "v")
			peer := connectTestPeer(t, h, uid, pb)
			c := h.ServerConn

			baseH := NewWSHandler(a)
			settingH := NewSettingWSHandler(a)
			fileH := NewFileWSHandler(a)
			folderH := NewFolderWSHandler(a)
			noteH := NewNoteWSHandler(a)

			encodePageAck := func(kind, ctxName string) []byte {
				if pb {
					var m proto.Message
					switch kind {
					case "setting":
						m = &v1.SettingSyncPageAckRequest{Vault: "v", Context: ctxName, PageIndex: -1}
					case "file":
						m = &v1.FileSyncPageAckRequest{Vault: "v", Context: ctxName, PageIndex: -1}
					case "note":
						m = &v1.NoteSyncPageAckRequest{Vault: "v", Context: ctxName, PageIndex: -1}
					default:
						t.Fatalf("unsupported page ack kind %q", kind)
					}
					b, err := proto.Marshal(m)
					require.NoError(t, err)
					return b
				}
				b, err := json.Marshal(dto.SyncPageAckRequest{Vault: "v", Context: ctxName, PageIndex: -1})
				require.NoError(t, err)
				return b
			}

			// =========================================================================
			// 1. SettingSync (Cover + newer-server + SettingSyncMtime) & SettingDeleteAck
			// =========================================================================
			settingPath := ".obsidian/app.json"
			settingPathHash := util.EncodeHash32(settingPath)
			settingContent := `{"tabSize":4,"text":"同步✨"}`
			settingContentHash := util.EncodeHash32(settingContent)
			var setModRaw []byte
			if pb {
				var err error
				setModRaw, err = proto.Marshal(&v1.SettingModifyOrCreateRequest{
					Vault: "v", Path: settingPath, PathHash: settingPathHash,
					Content: settingContent, ContentHash: settingContentHash,
					Ctime: 1700000001000, Mtime: 1700000002000, Context: "s-mod", ClientOpId: "op-s-mod",
				})
				require.NoError(t, err)
			} else {
				var err error
				setModRaw, err = json.Marshal(dto.SettingModifyOrCreateRequest{
					Vault: "v", Path: settingPath, PathHash: settingPathHash,
					Content: settingContent, ContentHash: settingContentHash,
					Ctime: 1700000001000, Mtime: 1700000002000, Context: "s-mod", ClientOpID: "op-s-mod",
				})
				require.NoError(t, err)
			}
			settingH.SettingModify(c, &pkgapp.WebSocketMessage{Type: SettingReceiveModify, Data: setModRaw})
			fSetAck := waitActionFrame(t, h.Capture, string(SettingModifyAck))
			fSetBcast := waitActionFrame(t, peer, string(SettingSyncModify))
			setHead := queryResourceHead(t, baseH, h, pb, "setting", settingPath)
			require.True(t, setHead.Exists)
			require.Equal(t, util.EncodeHash32Bytes([]byte(settingContent)), setHead.ByteHash)
			require.True(t, strings.HasPrefix(setHead.Revision, "sha256:"))

			extractSettingModifyRev := func(f capturedWSFrame) string {
				if pb {
					var m v1.SettingSyncModifyMessage
					require.NoError(t, proto.Unmarshal(f.PBResp.Data, &m))
					return m.Revision
				}
				return requireJSONDataMap(t, f)["revision"].(string)
			}
			if pb {
				var ack v1.SettingModifyAckMessage
				require.NoError(t, proto.Unmarshal(fSetAck.PBResp.Data, &ack))
				require.Equal(t, setHead.Revision, ack.Revision)
			} else {
				require.Equal(t, setHead.Revision, requireJSONDataMap(t, fSetAck)["revision"])
			}
			require.Equal(t, setHead.Revision, extractSettingModifyRev(fSetBcast))

			// 1a. SettingSync with Cover: true (exercises ws_setting.go params.Cover branch in both JSON & Protobuf output)
			settingH.doSettingSync(c, &dto.SettingSyncRequest{
				Vault:   "v",
				Context: "s-cover",
				Cover:   true,
				Settings: []dto.SettingSyncCheckRequest{{
					Path:        settingPath,
					PathHash:    settingPathHash,
					ContentHash: util.EncodeHash32(`{"tabSize":2}`),
					Mtime:       1700000009000, // newer client mtime overridden by Cover=true
				}},
			})
			_ = waitActionFrame(t, h.Capture, string(SettingSyncEnd))
			settingH.SettingSyncPageAck(c, &pkgapp.WebSocketMessage{Type: SettingSyncPageAck, Data: encodePageAck("setting", "s-cover")})
			fCoverMod := waitActionFrame(t, h.Capture, string(SettingSyncModify))
			require.Equal(t, setHead.Revision, extractSettingModifyRev(fCoverMod))

			// 1b. SettingSync newer-server branch (s.ContentHash != cSetting.ContentHash && s.Mtime >= cSetting.Mtime)
			var setSyncNewerRaw []byte
			if pb {
				var err error
				setSyncNewerRaw, err = proto.Marshal(&v1.SettingSyncRequest{
					Vault: "v", Context: "s-newer", LastTime: 0,
					Settings: []*v1.SettingSyncCheckRequest{{
						Path:        settingPath,
						PathHash:    settingPathHash,
						ContentHash: util.EncodeHash32(`{"tabSize":1}`),
						Mtime:       1700000001500, // older than server mtime 1700000002000
					}},
				})
				require.NoError(t, err)
			} else {
				var err error
				setSyncNewerRaw, err = json.Marshal(dto.SettingSyncRequest{
					Vault: "v", Context: "s-newer", LastTime: 0,
					Settings: []dto.SettingSyncCheckRequest{{
						Path:        settingPath,
						PathHash:    settingPathHash,
						ContentHash: util.EncodeHash32(`{"tabSize":1}`),
						Mtime:       1700000001500,
					}},
				})
				require.NoError(t, err)
			}
			settingH.SettingSync(c, &pkgapp.WebSocketMessage{Type: SettingReceiveSync, Data: setSyncNewerRaw})
			_ = waitActionFrame(t, h.Capture, string(SettingSyncEnd))
			settingH.SettingSyncPageAck(c, &pkgapp.WebSocketMessage{Type: SettingSyncPageAck, Data: encodePageAck("setting", "s-newer")})
			fNewerMod := waitActionFrame(t, h.Capture, string(SettingSyncModify))
			require.Equal(t, setHead.Revision, extractSettingModifyRev(fNewerMod))

			// 1c. SettingSync mtime-only branch (same contentHash, different mtime -> SettingSyncMtime)
			settingH.doSettingSync(c, &dto.SettingSyncRequest{
				Vault:   "v",
				Context: "s-mtime",
				Settings: []dto.SettingSyncCheckRequest{{
					Path:        settingPath,
					PathHash:    settingPathHash,
					ContentHash: settingContentHash,
					Mtime:       1700000001000,
				}},
			})
			_ = waitActionFrame(t, h.Capture, string(SettingSyncEnd))
			settingH.SettingSyncPageAck(c, &pkgapp.WebSocketMessage{Type: SettingSyncPageAck, Data: encodePageAck("setting", "s-mtime")})
			fSetMtime := waitActionFrame(t, h.Capture, string(SettingSyncMtime))
			if pb {
				var m v1.SettingSyncMtimeMessage
				require.NoError(t, proto.Unmarshal(fSetMtime.PBResp.Data, &m))
				require.Equal(t, setHead.Revision, m.Revision)
			} else {
				require.Equal(t, setHead.Revision, requireJSONDataMap(t, fSetMtime)["revision"])
			}

			// 1d. SettingDelete ACK carries tombstone revision matching ResourceHeads
			var setDelRaw []byte
			if pb {
				var err error
				setDelRaw, err = proto.Marshal(&v1.SettingDeleteRequest{
					Vault: "v", Path: settingPath, PathHash: settingPathHash, Context: "s-del", ClientOpId: "op-s-del",
				})
				require.NoError(t, err)
			} else {
				var err error
				setDelRaw, err = json.Marshal(dto.SettingDeleteRequest{
					Vault: "v", Path: settingPath, PathHash: settingPathHash, Context: "s-del", ClientOpID: "op-s-del",
				})
				require.NoError(t, err)
			}
			settingH.SettingDelete(c, &pkgapp.WebSocketMessage{Type: SettingReceiveDelete, Data: setDelRaw})
			fSetDelAck := waitActionFrame(t, h.Capture, string(SettingDeleteAck))
			_ = waitActionFrame(t, peer, string(SettingSyncDelete))
			setDelHead := queryResourceHead(t, baseH, h, pb, "setting", settingPath)
			require.True(t, setDelHead.Deleted)
			require.True(t, strings.HasPrefix(setDelHead.Revision, "deleted:"))
			if pb {
				var ack v1.SettingDeleteAckMessage
				require.NoError(t, proto.Unmarshal(fSetDelAck.PBResp.Data, &ack))
				require.Equal(t, setDelHead.Revision, ack.Revision)
			} else {
				require.Equal(t, setDelHead.Revision, requireJSONDataMap(t, fSetDelAck)["revision"])
			}

			// =========================================================================
			// 2. FileUploadChunkBinary (ACK & broadcast) + FileSync (server-only, newer-server,
			//    MissingFiles, FileSyncMtime) + FileRePush + FileRename + FileDelete
			// =========================================================================
			filePath := "assets/photo.bin"
			filePathHash := util.EncodeHash32(filePath)
			fileBody := []byte("hello-canonical-attachment-bytes-v1")
			fileContentHash := util.EncodeHash32Bytes(fileBody)
			var fCheckRaw []byte
			if pb {
				var err error
				fCheckRaw, err = proto.Marshal(&v1.FileUploadCheckRequest{
					Vault: "v", Path: filePath, PathHash: filePathHash, ContentHash: fileContentHash,
					Size: int64(len(fileBody)), Ctime: 1700000010000, Mtime: 1700000012000,
					Context: "f-up", ClientOpId: "op-f-up",
				})
				require.NoError(t, err)
			} else {
				var err error
				fCheckRaw, err = json.Marshal(dto.FileUpdateCheckRequest{
					Vault: "v", Path: filePath, PathHash: filePathHash, ContentHash: fileContentHash,
					Size: int64(len(fileBody)), Ctime: 1700000010000, Mtime: 1700000012000,
					Context: "f-up", ClientOpID: "op-f-up",
				})
				require.NoError(t, err)
			}
			fileH.FileUploadCheck(c, &pkgapp.WebSocketMessage{Type: FileReceiveUploadCheck, Data: fCheckRaw})
			fUpReady := waitActionFrame(t, h.Capture, string(FileUpload))
			var sessionID string
			if pb {
				var m v1.FileSyncUploadMessage
				require.NoError(t, proto.Unmarshal(fUpReady.PBResp.Data, &m))
				sessionID = m.SessionId
			} else {
				sessionID = requireJSONDataMap(t, fUpReady)["sessionId"].(string)
			}
			fileH.FileUploadChunkBinary(c, makeBinaryChunkPacket(sessionID, 0, fileBody))
			fUpAck := waitActionFrame(t, h.Capture, string(FileUploadAck))
			fUpBcast := waitActionFrame(t, peer, string(FileSyncUpdate))

			fileHead := queryResourceHead(t, baseH, h, pb, "file", filePath)
			require.True(t, fileHead.Exists)
			require.True(t, strings.HasPrefix(fileHead.Revision, "sha256:"))

			extractFileUpdateRev := func(f capturedWSFrame) string {
				if pb {
					var m v1.FileSyncModifyMessage
					require.NoError(t, proto.Unmarshal(f.PBResp.Data, &m))
					return m.Revision
				}
				return requireJSONDataMap(t, f)["revision"].(string)
			}
			if pb {
				var ack v1.FileUploadAckMessage
				require.NoError(t, proto.Unmarshal(fUpAck.PBResp.Data, &ack))
				require.Equal(t, fileHead.Revision, ack.Revision)
			} else {
				require.Equal(t, fileHead.Revision, requireJSONDataMap(t, fUpAck)["revision"])
			}
			require.Equal(t, fileHead.Revision, extractFileUpdateRev(fUpBcast))

			// 2a. FileSync server-only file branch
			var fSyncServerOnly []byte
			if pb {
				var err error
				fSyncServerOnly, err = proto.Marshal(&v1.FileSyncRequest{Vault: "v", Context: "f-srvonly", LastTime: 0})
				require.NoError(t, err)
			} else {
				var err error
				fSyncServerOnly, err = json.Marshal(dto.FileSyncRequest{Vault: "v", Context: "f-srvonly", LastTime: 0})
				require.NoError(t, err)
			}
			fileH.FileSync(c, &pkgapp.WebSocketMessage{Type: FileReceiveSync, Data: fSyncServerOnly})
			_ = waitActionFrame(t, h.Capture, string(FileSyncEnd))
			fileH.FileSyncPageAck(c, &pkgapp.WebSocketMessage{Type: FileSyncPageAck, Data: encodePageAck("file", "f-srvonly")})
			fSyncSrvFrame := waitActionFrame(t, h.Capture, string(FileSyncUpdate))
			require.Equal(t, fileHead.Revision, extractFileUpdateRev(fSyncSrvFrame))

			// 2b. FileSync newer-server branch (file.Mtime > cFile.Mtime && file.ContentHash != cFile.ContentHash)
			var fSyncNewer []byte
			if pb {
				var err error
				fSyncNewer, err = proto.Marshal(&v1.FileSyncRequest{
					Vault: "v", Context: "f-newer", LastTime: 0,
					Files: []*v1.FileSyncCheckRequest{{
						Path: filePath, PathHash: filePathHash,
						ContentHash: util.EncodeHash32Bytes([]byte("older-client-bytes")),
						Size:        18, Ctime: 1700000010000, Mtime: 1700000011000,
					}},
				})
				require.NoError(t, err)
			} else {
				var err error
				fSyncNewer, err = json.Marshal(dto.FileSyncRequest{
					Vault: "v", Context: "f-newer", LastTime: 0,
					Files: []dto.FileSyncCheckRequest{{
						Path: filePath, PathHash: filePathHash,
						ContentHash: util.EncodeHash32Bytes([]byte("older-client-bytes")),
						Size:        18, Ctime: 1700000010000, Mtime: 1700000011000,
					}},
				})
				require.NoError(t, err)
			}
			fileH.FileSync(c, &pkgapp.WebSocketMessage{Type: FileReceiveSync, Data: fSyncNewer})
			_ = waitActionFrame(t, h.Capture, string(FileSyncEnd))
			fileH.FileSyncPageAck(c, &pkgapp.WebSocketMessage{Type: FileSyncPageAck, Data: encodePageAck("file", "f-newer")})
			fSyncNewerFrame := waitActionFrame(t, h.Capture, string(FileSyncUpdate))
			require.Equal(t, fileHead.Revision, extractFileUpdateRev(fSyncNewerFrame))

			// 2c. FileSync MissingFiles branch (incremental LastTime > server LastTime)
			var fSyncMissing []byte
			if pb {
				var err error
				fSyncMissing, err = proto.Marshal(&v1.FileSyncRequest{
					Vault: "v", Context: "f-missing", LastTime: fileHead.LastTime + 60000,
					MissingFiles: []*v1.FileSyncDelFile{{Path: filePath, PathHash: filePathHash}},
				})
				require.NoError(t, err)
			} else {
				var err error
				fSyncMissing, err = json.Marshal(dto.FileSyncRequest{
					Vault: "v", Context: "f-missing", LastTime: fileHead.LastTime + 60000,
					MissingFiles: []dto.FileSyncDelFile{{Path: filePath, PathHash: filePathHash}},
				})
				require.NoError(t, err)
			}
			fileH.FileSync(c, &pkgapp.WebSocketMessage{Type: FileReceiveSync, Data: fSyncMissing})
			_ = waitActionFrame(t, h.Capture, string(FileSyncEnd))
			fileH.FileSyncPageAck(c, &pkgapp.WebSocketMessage{Type: FileSyncPageAck, Data: encodePageAck("file", "f-missing")})
			fSyncMissingFrame := waitActionFrame(t, h.Capture, string(FileSyncUpdate))
			require.Equal(t, fileHead.Revision, extractFileUpdateRev(fSyncMissingFrame))

			// 2d. FileSync FileSyncMtime branch (same contentHash, older client mtime)
			fileH.doFileSync(c, &dto.FileSyncRequest{
				Vault: "v", Context: "f-mtime", LastTime: 0,
				Files: []dto.FileSyncCheckRequest{{
					Path: filePath, PathHash: filePathHash, ContentHash: fileContentHash,
					Size: int64(len(fileBody)), Ctime: 1700000010000, Mtime: 1700000011000,
				}},
			})
			_ = waitActionFrame(t, h.Capture, string(FileSyncEnd))
			fileH.FileSyncPageAck(c, &pkgapp.WebSocketMessage{Type: FileSyncPageAck, Data: encodePageAck("file", "f-mtime")})
			fSyncMtimeFrame := waitActionFrame(t, h.Capture, string(FileSyncMtime))
			if pb {
				var m v1.FileSyncMtimeMessage
				require.NoError(t, proto.Unmarshal(fSyncMtimeFrame.PBResp.Data, &m))
				require.Equal(t, fileHead.Revision, m.Revision)
			} else {
				require.Equal(t, fileHead.Revision, requireJSONDataMap(t, fSyncMtimeFrame)["revision"])
			}

			// 2e. FileRePush branch
			var fRePushRaw []byte
			if pb {
				var err error
				fRePushRaw, err = proto.Marshal(&v1.FileGetRequest{Vault: "v", Path: filePath, PathHash: filePathHash})
				require.NoError(t, err)
			} else {
				var err error
				fRePushRaw, err = json.Marshal(dto.FileGetRequest{Vault: "v", Path: filePath, PathHash: filePathHash})
				require.NoError(t, err)
			}
			fileH.FileRePush(c, &pkgapp.WebSocketMessage{Type: FileReceiveRePush, Data: fRePushRaw})
			fRePushFrame := waitActionFrame(t, h.Capture, string(FileSyncUpdate))
			require.Equal(t, fileHead.Revision, extractFileUpdateRev(fRePushFrame))

			// 2f. FileRename ACK + FileSyncRename broadcast
			filePath2 := "assets/photo-renamed.bin"
			filePath2Hash := util.EncodeHash32(filePath2)
			var fRenRaw []byte
			if pb {
				var err error
				fRenRaw, err = proto.Marshal(&v1.FileRenameRequest{
					Vault: "v", Path: filePath2, PathHash: filePath2Hash,
					OldPath: filePath, OldPathHash: filePathHash, Context: "f-ren", ClientOpId: "op-f-ren",
				})
				require.NoError(t, err)
			} else {
				var err error
				fRenRaw, err = json.Marshal(dto.FileRenameRequest{
					Vault: "v", Path: filePath2, PathHash: filePath2Hash,
					OldPath: filePath, OldPathHash: filePathHash, Context: "f-ren", ClientOpID: "op-f-ren",
				})
				require.NoError(t, err)
			}
			fileH.FileRename(c, &pkgapp.WebSocketMessage{Type: FileReceiveRename, Data: fRenRaw})
			fRenAck := waitActionFrame(t, h.Capture, string(FileRenameAck))
			fRenBcast := waitActionFrame(t, peer, string(FileSyncRename))
			fileHead2 := queryResourceHead(t, baseH, h, pb, "file", filePath2)
			require.True(t, fileHead2.Exists)
			if pb {
				var ack v1.FileRenameAckMessage
				require.NoError(t, proto.Unmarshal(fRenAck.PBResp.Data, &ack))
				require.Equal(t, fileHead2.Revision, ack.Revision)
				var bcast v1.FileSyncRenameMessage
				require.NoError(t, proto.Unmarshal(fRenBcast.PBResp.Data, &bcast))
				require.Equal(t, fileHead2.Revision, bcast.Revision)
			} else {
				require.Equal(t, fileHead2.Revision, requireJSONDataMap(t, fRenAck)["revision"])
				require.Equal(t, fileHead2.Revision, requireJSONDataMap(t, fRenBcast)["revision"])
			}

			// 2g. FileDelete ACK carries tombstone revision matching ResourceHeads
			var fDelRaw []byte
			if pb {
				var err error
				fDelRaw, err = proto.Marshal(&v1.FileDeleteRequest{
					Vault: "v", Path: filePath2, PathHash: filePath2Hash, Context: "f-del", ClientOpId: "op-f-del",
				})
				require.NoError(t, err)
			} else {
				var err error
				fDelRaw, err = json.Marshal(dto.FileDeleteRequest{
					Vault: "v", Path: filePath2, PathHash: filePath2Hash, Context: "f-del", ClientOpID: "op-f-del",
				})
				require.NoError(t, err)
			}
			fileH.FileDelete(c, &pkgapp.WebSocketMessage{Type: FileReceiveDelete, Data: fDelRaw})
			fDelAck := waitActionFrame(t, h.Capture, string(FileDeleteAck))
			_ = waitActionFrame(t, peer, string(FileSyncDelete))
			fileDelHead := queryResourceHead(t, baseH, h, pb, "file", filePath2)
			require.True(t, fileDelHead.Deleted)
			if pb {
				var ack v1.FileDeleteAckMessage
				require.NoError(t, proto.Unmarshal(fDelAck.PBResp.Data, &ack))
				require.Equal(t, fileDelHead.Revision, ack.Revision)
			} else {
				require.Equal(t, fileDelHead.Revision, requireJSONDataMap(t, fDelAck)["revision"])
			}

			// =========================================================================
			// 3. FolderSync create broadcast + FolderRename (oldFolder == nil & existing) + FolderDeleteAck
			// =========================================================================
			extractFolderModRev := func(f capturedWSFrame) string {
				if pb {
					var m v1.FolderSyncModifyMessage
					require.NoError(t, proto.Unmarshal(f.PBResp.Data, &m))
					return m.Revision
				}
				return requireJSONDataMap(t, f)["revision"].(string)
			}

			// 3a. FolderSync creates client-only folder and broadcasts FolderSyncModify with canonical Revision
			folderSyncPath := "projects/alpha"
			folderSyncHash := util.EncodeHash32(folderSyncPath)
			var dirSyncRaw []byte
			if pb {
				var err error
				dirSyncRaw, err = proto.Marshal(&v1.FolderSyncRequest{
					Vault: "v", Context: "d-sync", LastTime: 0,
					Folders: []*v1.FolderSyncCheckRequest{{Path: folderSyncPath, PathHash: folderSyncHash}},
				})
				require.NoError(t, err)
			} else {
				var err error
				dirSyncRaw, err = json.Marshal(dto.FolderSyncRequest{
					Vault: "v", Context: "d-sync", LastTime: 0,
					Folders: []dto.FolderSyncCheckRequest{{Path: folderSyncPath, PathHash: folderSyncHash}},
				})
				require.NoError(t, err)
			}
			folderH.FolderSync(c, &pkgapp.WebSocketMessage{Type: FolderReceiveSync, Data: dirSyncRaw})
			_ = waitActionFrame(t, h.Capture, string(FolderSyncEnd))
			fDirSyncBcast := waitActionFrame(t, peer, string(FolderSyncModify))
			dirSyncHead := queryResourceHead(t, baseH, h, pb, "folder", folderSyncPath)
			require.True(t, dirSyncHead.Exists)
			require.True(t, strings.HasPrefix(dirSyncHead.Revision, "sha256:"))
			require.Equal(t, dirSyncHead.Revision, extractFolderModRev(fDirSyncBcast))

			// 3b. FolderRename when oldFolder == nil broadcasts FolderSyncModify + returns FolderRenameAck with Revision
			folderRenNewPath := "projects/created-via-rename"
			folderRenNewHash := util.EncodeHash32(folderRenNewPath)
			var dirRenCreateRaw []byte
			if pb {
				var err error
				dirRenCreateRaw, err = proto.Marshal(&v1.FolderRenameRequest{
					Vault: "v", Path: folderRenNewPath, PathHash: folderRenNewHash,
					OldPath: "projects/nonexistent-old", OldPathHash: util.EncodeHash32("projects/nonexistent-old"),
					Context: "d-ren-new", ClientOpId: "op-d-ren-new",
				})
				require.NoError(t, err)
			} else {
				var err error
				dirRenCreateRaw, err = json.Marshal(dto.FolderRenameRequest{
					Vault: "v", Path: folderRenNewPath, PathHash: folderRenNewHash,
					OldPath: "projects/nonexistent-old", OldPathHash: util.EncodeHash32("projects/nonexistent-old"),
					Context: "d-ren-new", ClientOpID: "op-d-ren-new",
				})
				require.NoError(t, err)
			}
			folderH.FolderRename(c, &pkgapp.WebSocketMessage{Type: FolderReceiveRename, Data: dirRenCreateRaw})
			fDirRenCreateAck := waitActionFrame(t, h.Capture, string(FolderRenameAck))
			fDirRenCreateBcast := waitActionFrame(t, peer, string(FolderSyncModify))
			dirRenCreateHead := queryResourceHead(t, baseH, h, pb, "folder", folderRenNewPath)
			require.True(t, dirRenCreateHead.Exists)
			if pb {
				var ack v1.FolderRenameAckMessage
				require.NoError(t, proto.Unmarshal(fDirRenCreateAck.PBResp.Data, &ack))
				require.Equal(t, dirRenCreateHead.Revision, ack.Revision)
			} else {
				require.Equal(t, dirRenCreateHead.Revision, requireJSONDataMap(t, fDirRenCreateAck)["revision"])
			}
			require.Equal(t, dirRenCreateHead.Revision, extractFolderModRev(fDirRenCreateBcast))

			// 3c. FolderRename existing folder -> FolderRenameAck + FolderSyncRename broadcast carry Revision
			folderRenTarget := "projects/renamed-final"
			folderRenTargetHash := util.EncodeHash32(folderRenTarget)
			var dirRenRaw []byte
			if pb {
				var err error
				dirRenRaw, err = proto.Marshal(&v1.FolderRenameRequest{
					Vault: "v", Path: folderRenTarget, PathHash: folderRenTargetHash,
					OldPath: folderRenNewPath, OldPathHash: folderRenNewHash,
					Context: "d-ren", ClientOpId: "op-d-ren",
				})
				require.NoError(t, err)
			} else {
				var err error
				dirRenRaw, err = json.Marshal(dto.FolderRenameRequest{
					Vault: "v", Path: folderRenTarget, PathHash: folderRenTargetHash,
					OldPath: folderRenNewPath, OldPathHash: folderRenNewHash,
					Context: "d-ren", ClientOpID: "op-d-ren",
				})
				require.NoError(t, err)
			}
			folderH.FolderRename(c, &pkgapp.WebSocketMessage{Type: FolderReceiveRename, Data: dirRenRaw})
			fDirRenAck := waitActionFrame(t, h.Capture, string(FolderRenameAck))
			fDirRenBcast := waitActionFrame(t, peer, string(FolderSyncRename))
			dirRenHead := queryResourceHead(t, baseH, h, pb, "folder", folderRenTarget)
			require.True(t, dirRenHead.Exists)
			if pb {
				var ack v1.FolderRenameAckMessage
				require.NoError(t, proto.Unmarshal(fDirRenAck.PBResp.Data, &ack))
				require.Equal(t, dirRenHead.Revision, ack.Revision)
				var bcast v1.FolderSyncRenameMessage
				require.NoError(t, proto.Unmarshal(fDirRenBcast.PBResp.Data, &bcast))
				require.Equal(t, dirRenHead.Revision, bcast.Revision)
			} else {
				require.Equal(t, dirRenHead.Revision, requireJSONDataMap(t, fDirRenAck)["revision"])
				require.Equal(t, dirRenHead.Revision, requireJSONDataMap(t, fDirRenBcast)["revision"])
			}

			// 3d. FolderDelete ACK carries exact DB tombstone revision matching ResourceHeads
			var dirDelRaw []byte
			if pb {
				var err error
				dirDelRaw, err = proto.Marshal(&v1.FolderDeleteRequest{
					Vault: "v", Path: folderRenTarget, PathHash: folderRenTargetHash,
					Context: "d-del", ClientOpId: "op-d-del",
				})
				require.NoError(t, err)
			} else {
				var err error
				dirDelRaw, err = json.Marshal(dto.FolderDeleteRequest{
					Vault: "v", Path: folderRenTarget, PathHash: folderRenTargetHash,
					Context: "d-del", ClientOpID: "op-d-del",
				})
				require.NoError(t, err)
			}
			folderH.FolderDelete(c, &pkgapp.WebSocketMessage{Type: FolderReceiveDelete, Data: dirDelRaw})
			fDirDelAck := waitActionFrame(t, h.Capture, string(FolderDeleteAck))
			_ = waitActionFrame(t, peer, string(FolderSyncDelete))
			dirDelHead := queryResourceHead(t, baseH, h, pb, "folder", folderRenTarget)
			require.True(t, dirDelHead.Deleted)
			if pb {
				var ack v1.FolderDeleteAckMessage
				require.NoError(t, proto.Unmarshal(fDirDelAck.PBResp.Data, &ack))
				require.Equal(t, dirDelHead.Revision, ack.Revision)
			} else {
				require.Equal(t, dirDelHead.Revision, requireJSONDataMap(t, fDirDelAck)["revision"])
			}

			// =========================================================================
			// 4. NoteSync (NoteSyncMtime) + NoteRename (ACK & broadcast) + NoteDeleteAck
			// =========================================================================
			notePath := "notes/alpha.md"
			notePathHash := util.EncodeHash32(notePath)
			noteBody := "# Canonical Note\nHello world"
			noteContentHash := util.EncodeHash32(noteBody)
			var noteModRaw []byte
			if pb {
				var err error
				noteModRaw, err = proto.Marshal(&v1.NoteModifyOrCreateRequest{
					Vault: "v", Path: notePath, PathHash: notePathHash,
					Content: noteBody, ContentHash: noteContentHash,
					Ctime: 1700000020000, Mtime: 1700000022000, Context: "n-mod", ClientOpId: "op-n-mod",
				})
				require.NoError(t, err)
			} else {
				var err error
				noteModRaw, err = json.Marshal(dto.NoteModifyOrCreateRequest{
					Vault: "v", Path: notePath, PathHash: notePathHash,
					Content: noteBody, ContentHash: noteContentHash,
					Ctime: 1700000020000, Mtime: 1700000022000, Context: "n-mod", ClientOpID: "op-n-mod",
				})
				require.NoError(t, err)
			}
			noteH.NoteModify(c, &pkgapp.WebSocketMessage{Type: NoteReceiveModify, Data: noteModRaw})
			_ = waitActionFrame(t, h.Capture, string(NoteModifyAck))
			_ = waitActionFrame(t, peer, string(NoteSyncModify))
			noteHead := queryResourceHead(t, baseH, h, pb, "note", notePath)
			require.True(t, noteHead.Exists)

			// 4a. NoteSync mtime-only branch -> NoteSyncMtime carries canonical Revision
			noteH.doNoteSync(c, &dto.NoteSyncRequest{
				Vault: "v", Context: "n-mtime", LastTime: 0,
				Notes: []dto.NoteSyncCheckRequest{{
					Path: notePath, PathHash: notePathHash, ContentHash: noteContentHash, Mtime: 1700000021000,
				}},
			})
			_ = waitActionFrame(t, h.Capture, string(NoteSyncEnd))
			noteH.NoteSyncPageAck(c, &pkgapp.WebSocketMessage{Type: NoteSyncPageAck, Data: encodePageAck("note", "n-mtime")})
			fNoteMtime := waitActionFrame(t, h.Capture, string(NoteSyncMtime))
			if pb {
				var m v1.NoteSyncMtimeMessage
				require.NoError(t, proto.Unmarshal(fNoteMtime.PBResp.Data, &m))
				require.Equal(t, noteHead.Revision, m.Revision)
			} else {
				require.Equal(t, noteHead.Revision, requireJSONDataMap(t, fNoteMtime)["revision"])
			}

			// 4b. NoteRename ACK + NoteSyncRename broadcast carry canonical Revision
			notePath2 := "notes/beta.md"
			notePath2Hash := util.EncodeHash32(notePath2)
			var noteRenRaw []byte
			if pb {
				var err error
				noteRenRaw, err = proto.Marshal(&v1.NoteRenameRequest{
					Vault: "v", Path: notePath2, PathHash: notePath2Hash,
					OldPath: notePath, OldPathHash: notePathHash, Context: "n-ren", ClientOpId: "op-n-ren",
				})
				require.NoError(t, err)
			} else {
				var err error
				noteRenRaw, err = json.Marshal(dto.NoteRenameRequest{
					Vault: "v", Path: notePath2, PathHash: notePath2Hash,
					OldPath: notePath, OldPathHash: notePathHash, Context: "n-ren", ClientOpID: "op-n-ren",
				})
				require.NoError(t, err)
			}
			noteH.NoteRename(c, &pkgapp.WebSocketMessage{Type: NoteReceiveRename, Data: noteRenRaw})
			fNoteRenAck := waitActionFrame(t, h.Capture, string(NoteRenameAck))
			fNoteRenBcast := waitActionFrame(t, peer, string(NoteSyncRename))
			noteHead2 := queryResourceHead(t, baseH, h, pb, "note", notePath2)
			require.True(t, noteHead2.Exists)
			if pb {
				var ack v1.NoteRenameAckMessage
				require.NoError(t, proto.Unmarshal(fNoteRenAck.PBResp.Data, &ack))
				require.Equal(t, noteHead2.Revision, ack.Revision)
				var bcast v1.NoteSyncRenameMessage
				require.NoError(t, proto.Unmarshal(fNoteRenBcast.PBResp.Data, &bcast))
				require.Equal(t, noteHead2.Revision, bcast.Revision)
			} else {
				require.Equal(t, noteHead2.Revision, requireJSONDataMap(t, fNoteRenAck)["revision"])
				require.Equal(t, noteHead2.Revision, requireJSONDataMap(t, fNoteRenBcast)["revision"])
			}

			// 4c. NoteDelete ACK carries tombstone revision matching ResourceHeads
			var noteDelRaw []byte
			if pb {
				var err error
				noteDelRaw, err = proto.Marshal(&v1.NoteDeleteRequest{
					Vault: "v", Path: notePath2, PathHash: notePath2Hash, Context: "n-del", ClientOpId: "op-n-del",
				})
				require.NoError(t, err)
			} else {
				var err error
				noteDelRaw, err = json.Marshal(dto.NoteDeleteRequest{
					Vault: "v", Path: notePath2, PathHash: notePath2Hash, Context: "n-del", ClientOpID: "op-n-del",
				})
				require.NoError(t, err)
			}
			noteH.NoteDelete(c, &pkgapp.WebSocketMessage{Type: NoteReceiveDelete, Data: noteDelRaw})
			fNoteDelAck := waitActionFrame(t, h.Capture, string(NoteDeleteAck))
			_ = waitActionFrame(t, peer, string(NoteSyncDelete))
			noteDelHead := queryResourceHead(t, baseH, h, pb, "note", notePath2)
			require.True(t, noteDelHead.Deleted)
			if pb {
				var ack v1.NoteDeleteAckMessage
				require.NoError(t, proto.Unmarshal(fNoteDelAck.PBResp.Data, &ack))
				require.Equal(t, noteDelHead.Revision, ack.Revision)
			} else {
				require.Equal(t, noteDelHead.Revision, requireJSONDataMap(t, fNoteDelAck)["revision"])
			}
		})
	}
}

func TestV3PullTombstonePolicy(t *testing.T) {
	require.False(t, skipSyncTombstone(3, "round", true, false))
	require.True(t, skipSyncTombstone(3, "mirror-v1-pull:round", true, false))
	require.True(t, skipSyncTombstone(2, "round", true, false))
	require.True(t, skipSyncTombstone(3, "round", false, true))
}
