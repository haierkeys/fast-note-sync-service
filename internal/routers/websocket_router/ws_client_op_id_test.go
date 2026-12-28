package websocket_router

import (
	"bytes"
	"context"
	stdjson "encoding/json"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/haierkeys/fast-note-sync-service/internal/app"
	"github.com/haierkeys/fast-note-sync-service/internal/domain"
	"github.com/haierkeys/fast-note-sync-service/internal/dto"
	v1 "github.com/haierkeys/fast-note-sync-service/internal/proto/v1"
	"github.com/haierkeys/fast-note-sync-service/internal/service"
	"github.com/haierkeys/fast-note-sync-service/internal/service/mocks"
	pkgapp "github.com/haierkeys/fast-note-sync-service/pkg/app"
	"github.com/haierkeys/fast-note-sync-service/pkg/code"
	pkgjson "github.com/haierkeys/fast-note-sync-service/pkg/json"
	"github.com/haierkeys/fast-note-sync-service/pkg/util"
	"github.com/lxzan/gws"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
	"go.uber.org/zap"
	"google.golang.org/protobuf/proto"
)

// requireJSONDataMap extracts the JSON response data as a generic map.
func requireJSONDataMap(t *testing.T, f capturedWSFrame) map[string]any {
	t.Helper()
	require.NotNil(t, f.Res, "frame %q must carry a JSON response", f.Action)
	data, ok := f.Res.Data.(map[string]any)
	require.True(t, ok, "expected JSON data map, got %T", f.Res.Data)
	return data
}

// TestClientOpID_MapperRoundTrip covers all 11 request DTOs and all 11 ACK DTOs across
// Protobuf and JSON (including legacy empty clientOpId behavior).
func TestClientOpID_MapperRoundTrip(t *testing.T) {
	const pbOp = "op-req-pb"
	const jsonOp = "op-req-json"

	type reqCase struct {
		name   string
		action string
		pb     proto.Message
		newDTO func() any
		getOp  func(any) string
	}
	reqCases := []reqCase{
		{
			"NoteModify", NoteReceiveModify,
			&v1.NoteModifyOrCreateRequest{Vault: "v1", Path: "a.md", PathHash: "ph", Context: "ctx", ClientOpId: pbOp},
			func() any { return &dto.NoteModifyOrCreateRequest{} },
			func(v any) string { return v.(*dto.NoteModifyOrCreateRequest).ClientOpID },
		},
		{
			"NoteDelete", NoteReceiveDelete,
			&v1.NoteDeleteRequest{Vault: "v1", Path: "a.md", PathHash: "ph", Context: "ctx", ClientOpId: pbOp},
			func() any { return &dto.NoteDeleteRequest{} },
			func(v any) string { return v.(*dto.NoteDeleteRequest).ClientOpID },
		},
		{
			"NoteRename", NoteReceiveRename,
			&v1.NoteRenameRequest{Vault: "v1", Path: "b.md", PathHash: "phb", OldPath: "a.md", OldPathHash: "pha", Context: "ctx", ClientOpId: pbOp},
			func() any { return &dto.NoteRenameRequest{} },
			func(v any) string { return v.(*dto.NoteRenameRequest).ClientOpID },
		},
		{
			"FileUploadCheck", FileReceiveUploadCheck,
			&v1.FileUploadCheckRequest{Vault: "v1", Path: "a.bin", PathHash: "ph", ContentHash: "ch", Size: 4, Ctime: 1, Mtime: 2, Context: "ctx", ClientOpId: pbOp},
			func() any { return &dto.FileUpdateCheckRequest{} },
			func(v any) string { return v.(*dto.FileUpdateCheckRequest).ClientOpID },
		},
		{
			"FileDelete", FileReceiveDelete,
			&v1.FileDeleteRequest{Vault: "v1", Path: "a.bin", PathHash: "ph", Context: "ctx", ClientOpId: pbOp},
			func() any { return &dto.FileDeleteRequest{} },
			func(v any) string { return v.(*dto.FileDeleteRequest).ClientOpID },
		},
		{
			"FileRename", FileReceiveRename,
			&v1.FileRenameRequest{Vault: "v1", Path: "b.bin", PathHash: "phb", OldPath: "a.bin", OldPathHash: "pha", Context: "ctx", ClientOpId: pbOp},
			func() any { return &dto.FileRenameRequest{} },
			func(v any) string { return v.(*dto.FileRenameRequest).ClientOpID },
		},
		{
			"SettingModify", SettingReceiveModify,
			&v1.SettingModifyOrCreateRequest{Vault: "v1", Path: "s.json", PathHash: "ph", Content: "{}", ContentHash: "ch", Ctime: 1, Mtime: 2, Context: "ctx", ClientOpId: pbOp},
			func() any { return &dto.SettingModifyOrCreateRequest{} },
			func(v any) string { return v.(*dto.SettingModifyOrCreateRequest).ClientOpID },
		},
		{
			"SettingDelete", SettingReceiveDelete,
			&v1.SettingDeleteRequest{Vault: "v1", Path: "s.json", PathHash: "ph", Context: "ctx", ClientOpId: pbOp},
			func() any { return &dto.SettingDeleteRequest{} },
			func(v any) string { return v.(*dto.SettingDeleteRequest).ClientOpID },
		},
		{
			"FolderCreate", FolderReceiveModify,
			&v1.FolderCreateRequest{Vault: "v1", Path: "dir", PathHash: "ph", Context: "ctx", ClientOpId: pbOp},
			func() any { return &dto.FolderCreateRequest{} },
			func(v any) string { return v.(*dto.FolderCreateRequest).ClientOpID },
		},
		{
			"FolderDelete", FolderReceiveDelete,
			&v1.FolderDeleteRequest{Vault: "v1", Path: "dir", PathHash: "ph", Context: "ctx", ClientOpId: pbOp},
			func() any { return &dto.FolderDeleteRequest{} },
			func(v any) string { return v.(*dto.FolderDeleteRequest).ClientOpID },
		},
		{
			"FolderRename", FolderReceiveRename,
			&v1.FolderRenameRequest{Vault: "v1", Path: "newdir", PathHash: "phn", OldPath: "olddir", OldPathHash: "pho", Context: "ctx", ClientOpId: pbOp},
			func() any { return &dto.FolderRenameRequest{} },
			func(v any) string { return v.(*dto.FolderRenameRequest).ClientOpID },
		},
	}

	for _, tc := range reqCases {
		t.Run("Request_"+tc.name, func(t *testing.T) {
			rawPB, err := proto.Marshal(tc.pb)
			require.NoError(t, err)
			dtoObj := tc.newDTO()
			ok, err := DeReceiveProtobufToDTO(tc.action, rawPB, dtoObj)
			require.NoError(t, err)
			require.True(t, ok)
			require.Equal(t, pbOp, tc.getOp(dtoObj), "protobuf request must map clientOpId into DTO")
			require.Equal(t, pbOp, ExtractClientOpID(true, tc.action, rawPB))

			// JSON DTO parsing via pkg/json accepts clientOpId and legacy payloads.
			jsonObj := tc.newDTO()
			require.NoError(t, pkgjson.Unmarshal([]byte(`{"vault":"v1","path":"a.md","clientOpId":"`+jsonOp+`"}`), jsonObj))
			require.Equal(t, jsonOp, tc.getOp(jsonObj), "JSON request must parse clientOpId")
			require.Equal(t, jsonOp, ExtractClientOpID(false, tc.action, []byte(`{"clientOpId":"`+jsonOp+`"}`)))

			legacy := tc.newDTO()
			require.NoError(t, pkgjson.Unmarshal([]byte(`{"vault":"v1","path":"a.md"}`), legacy))
			require.Empty(t, tc.getOp(legacy), "legacy JSON request without clientOpId must yield empty")
		})
	}

	type ackCase struct {
		name   string
		action WebSocketSendAction
		dto    func(op string) any
		decode func(t *testing.T, raw []byte) (path, op string)
	}
	ackCases := []ackCase{
		{
			"NoteModifyAck", NoteModifyAck,
			func(op string) any {
				return dto.NoteModifyAckMessage{LastTime: 1, Path: "p", PathHash: "ph", ClientOpID: op}
			},
			func(t *testing.T, raw []byte) (string, string) {
				var m v1.NoteModifyAckMessage
				require.NoError(t, proto.Unmarshal(raw, &m))
				return m.GetPath(), m.GetClientOpId()
			},
		},
		{
			"NoteRenameAck", NoteRenameAck,
			func(op string) any {
				return dto.NoteRenameAckMessage{LastTime: 1, Path: "p", PathHash: "ph", ClientOpID: op}
			},
			func(t *testing.T, raw []byte) (string, string) {
				var m v1.NoteRenameAckMessage
				require.NoError(t, proto.Unmarshal(raw, &m))
				return m.GetPath(), m.GetClientOpId()
			},
		},
		{
			"NoteDeleteAck", NoteDeleteAck,
			func(op string) any {
				return dto.NoteDeleteAckMessage{LastTime: 1, Path: "p", PathHash: "ph", ClientOpID: op}
			},
			func(t *testing.T, raw []byte) (string, string) {
				var m v1.NoteDeleteAckMessage
				require.NoError(t, proto.Unmarshal(raw, &m))
				return m.GetPath(), m.GetClientOpId()
			},
		},
		{
			"FileRenameAck", FileRenameAck,
			func(op string) any {
				return dto.FileRenameAckMessage{LastTime: 1, Path: "p", PathHash: "ph", ClientOpID: op}
			},
			func(t *testing.T, raw []byte) (string, string) {
				var m v1.FileRenameAckMessage
				require.NoError(t, proto.Unmarshal(raw, &m))
				return m.GetPath(), m.GetClientOpId()
			},
		},
		{
			"FileUploadAck", FileUploadAck,
			func(op string) any {
				return dto.FileUploadAckMessage{LastTime: 1, Path: "p", PathHash: "ph", ClientOpID: op}
			},
			func(t *testing.T, raw []byte) (string, string) {
				var m v1.FileUploadAckMessage
				require.NoError(t, proto.Unmarshal(raw, &m))
				return m.GetPath(), m.GetClientOpId()
			},
		},
		{
			"FileDeleteAck", FileDeleteAck,
			func(op string) any {
				return dto.FileDeleteAckMessage{LastTime: 1, Path: "p", PathHash: "ph", ClientOpID: op}
			},
			func(t *testing.T, raw []byte) (string, string) {
				var m v1.FileDeleteAckMessage
				require.NoError(t, proto.Unmarshal(raw, &m))
				return m.GetPath(), m.GetClientOpId()
			},
		},
		{
			"SettingModifyAck", SettingModifyAck,
			func(op string) any {
				return dto.SettingModifyAckMessage{LastTime: 1, Path: "p", PathHash: "ph", ClientOpID: op}
			},
			func(t *testing.T, raw []byte) (string, string) {
				var m v1.SettingModifyAckMessage
				require.NoError(t, proto.Unmarshal(raw, &m))
				return m.GetPath(), m.GetClientOpId()
			},
		},
		{
			"SettingDeleteAck", SettingDeleteAck,
			func(op string) any {
				return dto.SettingDeleteAckMessage{LastTime: 1, Path: "p", PathHash: "ph", ClientOpID: op}
			},
			func(t *testing.T, raw []byte) (string, string) {
				var m v1.SettingDeleteAckMessage
				require.NoError(t, proto.Unmarshal(raw, &m))
				return m.GetPath(), m.GetClientOpId()
			},
		},
		{
			"FolderModifyAck", FolderModifyAck,
			func(op string) any {
				return dto.FolderModifyAckMessage{LastTime: 1, Path: "p", PathHash: "ph", ClientOpID: op}
			},
			func(t *testing.T, raw []byte) (string, string) {
				var m v1.FolderModifyAckMessage
				require.NoError(t, proto.Unmarshal(raw, &m))
				return m.GetPath(), m.GetClientOpId()
			},
		},
		{
			"FolderRenameAck", FolderRenameAck,
			func(op string) any {
				return dto.FolderRenameAckMessage{LastTime: 1, Path: "p", PathHash: "ph", ClientOpID: op}
			},
			func(t *testing.T, raw []byte) (string, string) {
				var m v1.FolderRenameAckMessage
				require.NoError(t, proto.Unmarshal(raw, &m))
				return m.GetPath(), m.GetClientOpId()
			},
		},
		{
			"FolderDeleteAck", FolderDeleteAck,
			func(op string) any {
				return dto.FolderDeleteAckMessage{LastTime: 1, Path: "p", PathHash: "ph", ClientOpID: op}
			},
			func(t *testing.T, raw []byte) (string, string) {
				var m v1.FolderDeleteAckMessage
				require.NoError(t, proto.Unmarshal(raw, &m))
				return m.GetPath(), m.GetClientOpId()
			},
		},
	}

	decodeLayer := func(t *testing.T, frame []byte) (string, []byte) {
		t.Helper()
		require.True(t, len(frame) > 2 && frame[0] == 'p' && frame[1] == 'b')
		var env v1.WSMessage
		require.NoError(t, proto.Unmarshal(frame[2:], &env))
		var resp v1.WSResponse
		require.NoError(t, proto.Unmarshal(env.Data, &resp))
		return env.GetType(), resp.GetData()
	}

	for _, tc := range ackCases {
		t.Run("Ack_"+tc.name, func(t *testing.T) {
			const op = "op-ack"
			raw, err := EnSendDTOToProtobuf(tc.action, &pkgapp.Res{Code: 1, Status: true, Data: tc.dto(op)})
			require.NoError(t, err)
			actionType, payload := decodeLayer(t, raw)
			require.Equal(t, string(tc.action), actionType)
			path, gotOp := tc.decode(t, payload)
			require.Equal(t, "p", path)
			require.Equal(t, op, gotOp)

			// JSON ACK includes clientOpId when present and omits it when empty.
			withOp, err := stdjson.Marshal(tc.dto(op))
			require.NoError(t, err)
			require.Contains(t, string(withOp), `"clientOpId":"op-ack"`)
			legacy, err := stdjson.Marshal(tc.dto(""))
			require.NoError(t, err)
			require.NotContains(t, string(legacy), "clientOpId")

			// Protobuf error ACK metadata echoes clientOpId too.
			errRaw, err := EnSendDTOToProtobuf(tc.action, &pkgapp.Res{
				Code: code.ErrorInvalidParams.Code(), Status: false,
				Data: map[string]string{"path": "err.md", "clientOpId": "op-err"},
			})
			require.NoError(t, err)
			_, errPayload := decodeLayer(t, errRaw)
			errPath, errOp := tc.decode(t, errPayload)
			require.Equal(t, "err.md", errPath)
			require.Equal(t, "op-err", errOp)

			// Legacy protobuf success and error ACKs leave clientOpId empty.
			legacyRaw, err := EnSendDTOToProtobuf(tc.action, &pkgapp.Res{Code: 1, Status: true, Data: tc.dto("")})
			require.NoError(t, err)
			_, legacyPayload := decodeLayer(t, legacyRaw)
			_, legacyOp := tc.decode(t, legacyPayload)
			require.Empty(t, legacyOp)
			legacyErrRaw, err := EnSendDTOToProtobuf(tc.action, &pkgapp.Res{
				Code: code.ErrorInvalidParams.Code(), Status: false,
				Data: map[string]string{"path": "legacy.md"},
			})
			require.NoError(t, err)
			_, legacyErrPayload := decodeLayer(t, legacyErrRaw)
			legacyErrPath, legacyErrOp := tc.decode(t, legacyErrPayload)
			require.Equal(t, "legacy.md", legacyErrPath)
			require.Empty(t, legacyErrOp)
		})
	}
}

// TestClientOpID_HandlersJSON_AllACKs verifies every JSON ACK path echoes clientOpId,
// including nil-guard, tombstone, conflict, and legacy no-clientOpId behavior.
func TestClientOpID_HandlersJSON_AllACKs(t *testing.T) {
	const uid int64 = 701
	mockNoteSvc := new(mocks.MockNoteService)
	mockFileSvc := new(mocks.MockFileService)
	mockSettingSvc := new(mocks.MockSettingService)
	mockFolderSvc := new(mocks.MockFolderService)
	mockVaultSvc := new(mocks.MockVaultService)

	mockNoteSvc.On("WithClient", mock.Anything, mock.Anything, mock.Anything).Return(mockNoteSvc)
	mockFileSvc.On("WithClient", mock.Anything, mock.Anything, mock.Anything).Return(mockFileSvc)
	mockSettingSvc.On("WithClient", mock.Anything, mock.Anything, mock.Anything).Return(mockSettingSvc)
	mockFolderSvc.On("WithClient", mock.Anything, mock.Anything, mock.Anything).Return(mockFolderSvc)
	mockVaultSvc.On("GetOrCreate", mock.Anything, uid, mock.Anything).Return(&domain.Vault{ID: 1}, nil)

	testApp := newTestAppWithServices(&app.Services{
		NoteService:    mockNoteSvc,
		FileService:    mockFileSvc,
		SettingService: mockSettingSvc,
		FolderService:  mockFolderSvc,
		VaultService:   mockVaultSvc,
	})
	noteH := NewNoteWSHandler(testApp)
	fileH := NewFileWSHandler(testApp)
	settingH := NewSettingWSHandler(testApp)
	folderH := NewFolderWSHandler(testApp)
	h := newTestWSHarness(t, uid, "p:ws c:* f:note_rw,file_rw,config_rw", "", false, 2)
	c := h.ServerConn

	// --- NoteModify success ---
	mockNoteSvc.On("UpdateCheckWithNote", mock.Anything, uid, mock.MatchedBy(func(r *dto.NoteUpdateCheckRequest) bool {
		return r.Path == "note-ok.md"
	})).Return("Create", (*domain.Note)(nil), (*dto.NoteDTO)(nil), nil).Once()
	mockNoteSvc.On("ModifyOrCreate", mock.Anything, uid, mock.MatchedBy(func(r *dto.NoteModifyOrCreateRequest) bool {
		return r.Path == "note-ok.md" && r.ClientOpID == "op-note-ok"
	}), true, mock.Anything).Return(true, &dto.NoteDTO{
		Path: "note-ok.md", PathHash: util.EncodeHash32("note-ok.md"), UpdatedTimestamp: 111,
	}, nil).Once()
	raw, _ := stdjson.Marshal(dto.NoteModifyOrCreateRequest{
		Vault: "v1", Path: "note-ok.md", PathHash: util.EncodeHash32("note-ok.md"),
		Content: "x", ContentHash: "ch", Ctime: 1, Mtime: 2, Context: "ctx-nm", ClientOpID: "op-note-ok",
	})
	noteH.NoteModify(c, &pkgapp.WebSocketMessage{Type: NoteReceiveModify, Data: raw})
	f := h.Capture.nextFrame(t, 2*time.Second)
	require.Equal(t, string(NoteModifyAck), f.Action)
	require.True(t, f.Res.Status)
	require.Equal(t, "op-note-ok", requireJSONDataMap(t, f)["clientOpId"])
	require.Equal(t, "note-ok.md", requireJSONDataMap(t, f)["path"])

	// --- NoteModify legacy client (no clientOpId) ---
	mockNoteSvc.On("UpdateCheckWithNote", mock.Anything, uid, mock.MatchedBy(func(r *dto.NoteUpdateCheckRequest) bool {
		return r.Path == "note-legacy.md"
	})).Return("Create", (*domain.Note)(nil), (*dto.NoteDTO)(nil), nil).Once()
	mockNoteSvc.On("ModifyOrCreate", mock.Anything, uid, mock.MatchedBy(func(r *dto.NoteModifyOrCreateRequest) bool {
		return r.Path == "note-legacy.md" && r.ClientOpID == ""
	}), true, mock.Anything).Return(true, &dto.NoteDTO{
		Path: "note-legacy.md", PathHash: util.EncodeHash32("note-legacy.md"), UpdatedTimestamp: 112,
	}, nil).Once()
	raw, _ = stdjson.Marshal(dto.NoteModifyOrCreateRequest{
		Vault: "v1", Path: "note-legacy.md", PathHash: util.EncodeHash32("note-legacy.md"),
		Content: "x", ContentHash: "ch", Ctime: 1, Mtime: 2, Context: "ctx-legacy",
	})
	noteH.NoteModify(c, &pkgapp.WebSocketMessage{Type: NoteReceiveModify, Data: raw})
	f = h.Capture.nextFrame(t, 2*time.Second)
	legacyData := requireJSONDataMap(t, f)
	require.NotContains(t, legacyData, "clientOpId", "legacy client ACK must not gain clientOpId key")
	rawLegacyResp, err := stdjson.Marshal(f.Res)
	require.NoError(t, err)
	require.NotContains(t, string(rawLegacyResp), "clientOpId")

	// --- NoteModify nil guard fallback ACK ---
	mockNoteSvc.On("UpdateCheckWithNote", mock.Anything, uid, mock.MatchedBy(func(r *dto.NoteUpdateCheckRequest) bool {
		return r.Path == "note-nil.md"
	})).Return("Create", &domain.Note{Path: "note-nil.md", PathHash: "ph-nil", UpdatedTimestamp: 999}, (*dto.NoteDTO)(nil), nil).Once()
	mockNoteSvc.On("ModifyOrCreate", mock.Anything, uid, mock.MatchedBy(func(r *dto.NoteModifyOrCreateRequest) bool {
		return r.Path == "note-nil.md"
	}), true, mock.Anything).Return(false, (*dto.NoteDTO)(nil), nil).Once()
	raw, _ = stdjson.Marshal(dto.NoteModifyOrCreateRequest{
		Vault: "v1", Path: "note-nil.md", PathHash: "ph-nil", Content: "x", ContentHash: "ch",
		Ctime: 1, Mtime: 2, Context: "ctx-nil", ClientOpID: "op-note-nil",
	})
	noteH.NoteModify(c, &pkgapp.WebSocketMessage{Type: NoteReceiveModify, Data: raw})
	f = h.Capture.nextFrame(t, 2*time.Second)
	require.Equal(t, string(NoteModifyAck), f.Action)
	require.Equal(t, "op-note-nil", requireJSONDataMap(t, f)["clientOpId"])

	// --- NoteModify tombstone branch ---
	mockNoteSvc.On("UpdateCheckWithNote", mock.Anything, uid, mock.MatchedBy(func(r *dto.NoteUpdateCheckRequest) bool {
		return r.Path == "note-tomb.md"
	})).Return("Create", (*domain.Note)(nil), (*dto.NoteDTO)(nil), nil).Once()
	mockNoteSvc.On("ModifyOrCreate", mock.Anything, uid, mock.MatchedBy(func(r *dto.NoteModifyOrCreateRequest) bool {
		return r.Path == "note-tomb.md"
	}), true, mock.Anything).Return(false, &dto.NoteDTO{
		Action: "delete", Path: "note-tomb.md", PathHash: "ph-tomb", UpdatedTimestamp: 888,
	}, nil).Once()
	raw, _ = stdjson.Marshal(dto.NoteModifyOrCreateRequest{
		Vault: "v1", Path: "note-tomb.md", PathHash: "ph-tomb", Content: "x", ContentHash: "ch",
		Ctime: 1, Mtime: 2, Context: "ctx-tomb", ClientOpID: "op-note-tomb",
	})
	noteH.NoteModify(c, &pkgapp.WebSocketMessage{Type: NoteReceiveModify, Data: raw})
	fAck := h.Capture.nextFrame(t, 2*time.Second)
	require.Equal(t, string(NoteModifyAck), fAck.Action)
	require.Equal(t, "op-note-tomb", requireJSONDataMap(t, fAck)["clientOpId"])
	fDel := h.Capture.nextFrame(t, 2*time.Second)
	require.Equal(t, string(NoteSyncDelete), fDel.Action)
	require.NotContains(t, requireJSONDataMap(t, fDel), "clientOpId", "tombstone NoteSyncDelete must not carry opId")

	// --- NoteModify conflict rejection response ---
	mockNoteSvc.On("UpdateCheckWithNote", mock.Anything, uid, mock.MatchedBy(func(r *dto.NoteUpdateCheckRequest) bool {
		return r.Path == "note-conflict.md"
	})).Return("Create", (*domain.Note)(nil), (*dto.NoteDTO)(nil), nil).Once()
	raw, _ = stdjson.Marshal(dto.NoteModifyOrCreateRequest{
		Vault: "v1", Path: "note-conflict.md", PathHash: "ph-cf", Content: "x", ContentHash: "ch",
		Ctime: 1, Mtime: 2, Context: "ctx-cf", IsConflictResolved: true, ClientOpID: "op-note-conflict",
	})
	noteH.NoteModify(c, &pkgapp.WebSocketMessage{Type: NoteReceiveModify, Data: raw})
	fConflict := h.Capture.nextFrame(t, 2*time.Second)
	require.Equal(t, string(NoteReceiveModify), fConflict.Action)
	require.False(t, fConflict.Res.Status)
	conflictData := requireJSONDataMap(t, fConflict)
	require.Equal(t, "op-note-conflict", conflictData["clientOpId"])
	require.Equal(t, "note-conflict.md", conflictData["path"])

	// --- NoteModify validation error with clientOpId ---
	raw, _ = stdjson.Marshal(dto.NoteModifyOrCreateRequest{
		Vault: "v1", Path: "note-invalid.md", PathHash: "ph-inv", Content: "x", ContentHash: "",
		Ctime: 1, Mtime: 2, Context: "ctx-inv", ClientOpID: "op-note-invalid",
	})
	noteH.NoteModify(c, &pkgapp.WebSocketMessage{Type: NoteReceiveModify, Data: raw})
	fInvalid := h.Capture.nextFrame(t, 2*time.Second)
	require.Equal(t, string(NoteReceiveModify), fInvalid.Action)
	require.Equal(t, "op-note-invalid", requireJSONDataMap(t, fInvalid)["clientOpId"])

	// --- NoteDelete ---
	mockNoteSvc.On("Delete", mock.Anything, uid, mock.MatchedBy(func(r *dto.NoteDeleteRequest) bool {
		return r.Path == "note-del.md" && r.ClientOpID == "op-note-del"
	})).Return(&dto.NoteDTO{Path: "note-del.md", PathHash: "ph-del", UpdatedTimestamp: 222}, nil).Once()
	raw, _ = stdjson.Marshal(dto.NoteDeleteRequest{Vault: "v1", Path: "note-del.md", PathHash: util.EncodeHash32("note-del.md"), Context: "ctx-nd", ClientOpID: "op-note-del"})
	noteH.NoteDelete(c, &pkgapp.WebSocketMessage{Type: NoteReceiveDelete, Data: raw})
	f = h.Capture.nextFrame(t, 2*time.Second)
	require.Equal(t, string(NoteDeleteAck), f.Action)
	require.Equal(t, "op-note-del", requireJSONDataMap(t, f)["clientOpId"])

	// --- NoteRename ---
	oldHash := util.EncodeHash32("note-old.md")
	newHash := util.EncodeHash32("note-new.md")
	mockNoteSvc.On("Rename", mock.Anything, uid, mock.MatchedBy(func(r *dto.NoteRenameRequest) bool {
		return r.Path == "note-new.md" && r.ClientOpID == "op-note-ren"
	})).Return(
		&dto.NoteDTO{Path: "note-old.md", PathHash: oldHash},
		&dto.NoteDTO{Path: "note-new.md", PathHash: newHash, UpdatedTimestamp: 333},
		nil,
	).Once()
	raw, _ = stdjson.Marshal(dto.NoteRenameRequest{Vault: "v1", Path: "note-new.md", PathHash: newHash, OldPath: "note-old.md", OldPathHash: oldHash, Context: "ctx-nr", ClientOpID: "op-note-ren"})
	noteH.NoteRename(c, &pkgapp.WebSocketMessage{Type: NoteReceiveRename, Data: raw})
	f = h.Capture.nextFrame(t, 2*time.Second)
	require.Equal(t, string(NoteRenameAck), f.Action)
	require.Equal(t, "op-note-ren", requireJSONDataMap(t, f)["clientOpId"])

	// --- FileUploadCheck no-op ACK ---
	fileHash := util.EncodeHash32("file-noop.bin")
	mockFileSvc.On("UploadCheck", mock.Anything, uid, mock.MatchedBy(func(r *dto.FileUpdateCheckRequest) bool {
		return r.Path == "file-noop.bin" && r.ClientOpID == "op-file-noop"
	})).Return("", &dto.FileDTO{Path: "file-noop.bin", PathHash: fileHash, UpdatedTimestamp: 444}, nil).Once()
	raw, _ = stdjson.Marshal(dto.FileUpdateCheckRequest{
		Vault: "v1", Path: "file-noop.bin", PathHash: fileHash, ContentHash: "ch",
		Size: 4, Ctime: 1, Mtime: 2, Context: "ctx-fu", ClientOpID: "op-file-noop",
	})
	fileH.FileUploadCheck(c, &pkgapp.WebSocketMessage{Type: FileReceiveUploadCheck, Data: raw})
	f = h.Capture.nextFrame(t, 2*time.Second)
	require.Equal(t, string(FileUploadAck), f.Action)
	require.Equal(t, "op-file-noop", requireJSONDataMap(t, f)["clientOpId"])

	// --- FileDelete ---
	mockFileSvc.On("Delete", mock.Anything, uid, mock.MatchedBy(func(r *dto.FileDeleteRequest) bool {
		return r.Path == "file-del.bin" && r.ClientOpID == "op-file-del"
	})).Return(&dto.FileDTO{Path: "file-del.bin", PathHash: util.EncodeHash32("file-del.bin"), UpdatedTimestamp: 555}, nil).Once()
	raw, _ = stdjson.Marshal(dto.FileDeleteRequest{Vault: "v1", Path: "file-del.bin", PathHash: util.EncodeHash32("file-del.bin"), Context: "ctx-fd", ClientOpID: "op-file-del"})
	fileH.FileDelete(c, &pkgapp.WebSocketMessage{Type: FileReceiveDelete, Data: raw})
	f = h.Capture.nextFrame(t, 2*time.Second)
	require.Equal(t, string(FileDeleteAck), f.Action)
	require.Equal(t, "op-file-del", requireJSONDataMap(t, f)["clientOpId"])

	// --- FileRename ---
	fileOldHash := util.EncodeHash32("file-old.bin")
	fileNewHash := util.EncodeHash32("file-new.bin")
	mockFileSvc.On("Rename", mock.Anything, uid, mock.MatchedBy(func(r *dto.FileRenameRequest) bool {
		return r.Path == "file-new.bin" && r.ClientOpID == "op-file-ren"
	})).Return(
		&dto.FileDTO{Path: "file-old.bin", PathHash: fileOldHash},
		&dto.FileDTO{Path: "file-new.bin", PathHash: fileNewHash, UpdatedTimestamp: 556},
		nil,
	).Once()
	raw, _ = stdjson.Marshal(dto.FileRenameRequest{Vault: "v1", Path: "file-new.bin", PathHash: fileNewHash, OldPath: "file-old.bin", OldPathHash: fileOldHash, Context: "ctx-fr", ClientOpID: "op-file-ren"})
	fileH.FileRename(c, &pkgapp.WebSocketMessage{Type: FileReceiveRename, Data: raw})
	f = h.Capture.nextFrame(t, 2*time.Second)
	require.Equal(t, string(FileRenameAck), f.Action)
	require.Equal(t, "op-file-ren", requireJSONDataMap(t, f)["clientOpId"])

	// --- SettingModify success ---
	setHash := util.EncodeHash32("setting-ok.json")
	mockSettingSvc.On("UpdateCheck", mock.Anything, uid, mock.MatchedBy(func(r *dto.SettingUpdateCheckRequest) bool {
		return r.Path == "setting-ok.json"
	})).Return("Create", (*dto.SettingDTO)(nil), nil).Once()
	mockSettingSvc.On("ModifyOrCreate", mock.Anything, uid, mock.MatchedBy(func(r *dto.SettingModifyOrCreateRequest) bool {
		return r.Path == "setting-ok.json" && r.ClientOpID == "op-set-ok"
	}), true).Return(true, &dto.SettingDTO{Path: "setting-ok.json", PathHash: setHash, UpdatedTimestamp: 661}, nil).Once()
	raw, _ = stdjson.Marshal(dto.SettingModifyOrCreateRequest{
		Vault: "v1", Path: "setting-ok.json", PathHash: setHash, Content: "{}", ContentHash: "ch",
		Ctime: 1, Mtime: 2, Context: "ctx-sm", ClientOpID: "op-set-ok",
	})
	settingH.SettingModify(c, &pkgapp.WebSocketMessage{Type: SettingReceiveModify, Data: raw})
	f = h.Capture.nextFrame(t, 2*time.Second)
	require.Equal(t, string(SettingModifyAck), f.Action)
	require.Equal(t, "op-set-ok", requireJSONDataMap(t, f)["clientOpId"])

	// --- SettingModify SuccessNoUpdate branch ---
	mockSettingSvc.On("UpdateCheck", mock.Anything, uid, mock.MatchedBy(func(r *dto.SettingUpdateCheckRequest) bool {
		return r.Path == "setting-noop.json"
	})).Return("", &dto.SettingDTO{Path: "setting-noop.json", PathHash: "sh-noop", UpdatedTimestamp: 777}, nil).Once()
	raw, _ = stdjson.Marshal(dto.SettingModifyOrCreateRequest{
		Vault: "v1", Path: "setting-noop.json", PathHash: "sh-noop", Content: "{}", ContentHash: "ch",
		Ctime: 1, Mtime: 2, Context: "ctx-sn", ClientOpID: "op-set-noop",
	})
	settingH.SettingModify(c, &pkgapp.WebSocketMessage{Type: SettingReceiveModify, Data: raw})
	f = h.Capture.nextFrame(t, 2*time.Second)
	require.Equal(t, string(SettingModifyAck), f.Action)
	require.Equal(t, code.SuccessNoUpdate.Code(), f.Res.Code)
	require.Equal(t, "op-set-noop", requireJSONDataMap(t, f)["clientOpId"])

	// --- SettingDelete ---
	mockSettingSvc.On("Delete", mock.Anything, uid, mock.MatchedBy(func(r *dto.SettingDeleteRequest) bool {
		return r.Path == "setting-del.json" && r.ClientOpID == "op-set-del"
	})).Return(&dto.SettingDTO{Path: "setting-del.json", PathHash: "sh-del", UpdatedTimestamp: 662}, nil).Once()
	raw, _ = stdjson.Marshal(dto.SettingDeleteRequest{Vault: "v1", Path: "setting-del.json", PathHash: "sh-del", Context: "ctx-sd", ClientOpID: "op-set-del"})
	settingH.SettingDelete(c, &pkgapp.WebSocketMessage{Type: SettingReceiveDelete, Data: raw})
	f = h.Capture.nextFrame(t, 2*time.Second)
	require.Equal(t, string(SettingDeleteAck), f.Action)
	require.Equal(t, "op-set-del", requireJSONDataMap(t, f)["clientOpId"])

	// --- FolderModify ---
	mockFolderSvc.On("UpdateOrCreate", mock.Anything, uid, mock.MatchedBy(func(r *dto.FolderCreateRequest) bool {
		return r.Path == "folder-ok" && r.ClientOpID == "op-folder-add"
	})).Return(&dto.FolderDTO{Path: "folder-ok", PathHash: "fh-ok", UpdatedTimestamp: 771}, nil).Once()
	raw, _ = stdjson.Marshal(dto.FolderCreateRequest{Vault: "v1", Path: "folder-ok", PathHash: "fh-ok", Context: "ctx-fa", ClientOpID: "op-folder-add"})
	folderH.FolderModify(c, &pkgapp.WebSocketMessage{Type: FolderReceiveModify, Data: raw})
	f = h.Capture.nextFrame(t, 2*time.Second)
	require.Equal(t, string(FolderModifyAck), f.Action)
	require.Equal(t, "op-folder-add", requireJSONDataMap(t, f)["clientOpId"])

	// --- FolderDelete ---
	mockFolderSvc.On("Delete", mock.Anything, uid, mock.MatchedBy(func(r *dto.FolderDeleteRequest) bool {
		return r.Path == "folder-del" && r.ClientOpID == "op-folder-del"
	})).Return(&dto.FolderDTO{Path: "folder-del", PathHash: "fh-del", UpdatedTimestamp: 772}, nil).Once()
	raw, _ = stdjson.Marshal(dto.FolderDeleteRequest{Vault: "v1", Path: "folder-del", PathHash: "fh-del", Context: "ctx-fd", ClientOpID: "op-folder-del"})
	folderH.FolderDelete(c, &pkgapp.WebSocketMessage{Type: FolderReceiveDelete, Data: raw})
	f = h.Capture.nextFrame(t, 2*time.Second)
	require.Equal(t, string(FolderDeleteAck), f.Action)
	require.Equal(t, "op-folder-del", requireJSONDataMap(t, f)["clientOpId"])

	// --- FolderRename ---
	mockFolderSvc.On("Rename", mock.Anything, uid, mock.MatchedBy(func(r *dto.FolderRenameRequest) bool {
		return r.Path == "folder-new" && r.ClientOpID == "op-folder-ren"
	})).Return(
		&dto.FolderDTO{Path: "folder-old", PathHash: "fh-old"},
		&dto.FolderDTO{Path: "folder-new", PathHash: "fh-new", UpdatedTimestamp: 773},
		nil,
	).Once()
	raw, _ = stdjson.Marshal(dto.FolderRenameRequest{Vault: "v1", Path: "folder-new", PathHash: "fh-new", OldPath: "folder-old", OldPathHash: "fh-old", Context: "ctx-fr", ClientOpID: "op-folder-ren"})
	folderH.FolderRename(c, &pkgapp.WebSocketMessage{Type: FolderReceiveRename, Data: raw})
	f = h.Capture.nextFrame(t, 2*time.Second)
	require.Equal(t, string(FolderRenameAck), f.Action)
	require.Equal(t, "op-folder-ren", requireJSONDataMap(t, f)["clientOpId"])

	mockNoteSvc.AssertExpectations(t)
	mockFileSvc.AssertExpectations(t)
	mockSettingSvc.AssertExpectations(t)
	mockFolderSvc.AssertExpectations(t)
}

// TestClientOpID_HandlersProtobuf_MainPaths verifies Protobuf main paths end-to-end
// (request decode -> ACK encode) and legacy empty clientOpId compatibility.
func TestClientOpID_HandlersProtobuf_MainPaths(t *testing.T) {
	const uid int64 = 702
	mockNoteSvc := new(mocks.MockNoteService)
	mockFileSvc := new(mocks.MockFileService)
	mockVaultSvc := new(mocks.MockVaultService)
	mockNoteSvc.On("WithClient", mock.Anything, mock.Anything, mock.Anything).Return(mockNoteSvc)
	mockFileSvc.On("WithClient", mock.Anything, mock.Anything, mock.Anything).Return(mockFileSvc)
	mockVaultSvc.On("GetOrCreate", mock.Anything, uid, mock.Anything).Return(&domain.Vault{ID: 1}, nil)

	testApp := newTestAppWithServices(&app.Services{
		NoteService:  mockNoteSvc,
		FileService:  mockFileSvc,
		VaultService: mockVaultSvc,
	})
	noteH := NewNoteWSHandler(testApp)
	fileH := NewFileWSHandler(testApp)
	h := newTestWSHarness(t, uid, "p:ws c:* f:note_rw,file_rw,config_rw", "", true, 2)
	c := h.ServerConn
	require.True(t, c.UseProtobuf())

	// --- Protobuf NoteModify success ---
	mockNoteSvc.On("UpdateCheckWithNote", mock.Anything, uid, mock.MatchedBy(func(r *dto.NoteUpdateCheckRequest) bool {
		return r.Path == "pb-note.md"
	})).Return("Create", (*domain.Note)(nil), (*dto.NoteDTO)(nil), nil).Once()
	mockNoteSvc.On("ModifyOrCreate", mock.Anything, uid, mock.MatchedBy(func(r *dto.NoteModifyOrCreateRequest) bool {
		return r.Path == "pb-note.md" && r.ClientOpID == "op-pb-note"
	}), true, mock.Anything).Return(true, &dto.NoteDTO{
		Path: "pb-note.md", PathHash: util.EncodeHash32("pb-note.md"), UpdatedTimestamp: 111,
	}, nil).Once()
	pbReq, err := proto.Marshal(&v1.NoteModifyOrCreateRequest{
		Vault: "v1", Path: "pb-note.md", PathHash: util.EncodeHash32("pb-note.md"),
		Content: "x", ContentHash: "ch", Ctime: 1, Mtime: 2, Context: "ctx-pb", ClientOpId: "op-pb-note",
	})
	require.NoError(t, err)
	noteH.NoteModify(c, &pkgapp.WebSocketMessage{Type: NoteReceiveModify, Data: pbReq})
	f := h.Capture.nextFrame(t, 2*time.Second)
	require.True(t, f.IsBinary)
	require.Equal(t, string(NoteModifyAck), f.Action)
	var noteAck v1.NoteModifyAckMessage
	require.NoError(t, proto.Unmarshal(f.PBResp.Data, &noteAck))
	require.Equal(t, "pb-note.md", noteAck.GetPath())
	require.Equal(t, "op-pb-note", noteAck.GetClientOpId())

	// --- Protobuf legacy NoteModify (no clientOpId) ---
	mockNoteSvc.On("UpdateCheckWithNote", mock.Anything, uid, mock.MatchedBy(func(r *dto.NoteUpdateCheckRequest) bool {
		return r.Path == "pb-legacy.md"
	})).Return("Create", (*domain.Note)(nil), (*dto.NoteDTO)(nil), nil).Once()
	mockNoteSvc.On("ModifyOrCreate", mock.Anything, uid, mock.MatchedBy(func(r *dto.NoteModifyOrCreateRequest) bool {
		return r.Path == "pb-legacy.md" && r.ClientOpID == ""
	}), true, mock.Anything).Return(true, &dto.NoteDTO{
		Path: "pb-legacy.md", PathHash: util.EncodeHash32("pb-legacy.md"), UpdatedTimestamp: 112,
	}, nil).Once()
	pbReq, err = proto.Marshal(&v1.NoteModifyOrCreateRequest{
		Vault: "v1", Path: "pb-legacy.md", PathHash: util.EncodeHash32("pb-legacy.md"),
		Content: "x", ContentHash: "ch", Ctime: 1, Mtime: 2, Context: "ctx-pb-legacy",
	})
	require.NoError(t, err)
	noteH.NoteModify(c, &pkgapp.WebSocketMessage{Type: NoteReceiveModify, Data: pbReq})
	f = h.Capture.nextFrame(t, 2*time.Second)
	var legacyAck v1.NoteModifyAckMessage
	require.NoError(t, proto.Unmarshal(f.PBResp.Data, &legacyAck))
	require.Equal(t, "pb-legacy.md", legacyAck.GetPath())
	require.Empty(t, legacyAck.GetClientOpId())

	// --- Protobuf FileUploadCheck no-op ACK ---
	pbFileHash := util.EncodeHash32("pb-file.bin")
	mockFileSvc.On("UploadCheck", mock.Anything, uid, mock.MatchedBy(func(r *dto.FileUpdateCheckRequest) bool {
		return r.Path == "pb-file.bin" && r.ClientOpID == "op-pb-file"
	})).Return("", &dto.FileDTO{Path: "pb-file.bin", PathHash: pbFileHash, UpdatedTimestamp: 445}, nil).Once()
	pbReq, err = proto.Marshal(&v1.FileUploadCheckRequest{
		Vault: "v1", Path: "pb-file.bin", PathHash: pbFileHash, ContentHash: "ch",
		Size: 4, Ctime: 1, Mtime: 2, Context: "ctx-pb-file", ClientOpId: "op-pb-file",
	})
	require.NoError(t, err)
	fileH.FileUploadCheck(c, &pkgapp.WebSocketMessage{Type: FileReceiveUploadCheck, Data: pbReq})
	f = h.Capture.nextFrame(t, 2*time.Second)
	require.True(t, f.IsBinary)
	require.Equal(t, string(FileUploadAck), f.Action)
	var fileAck v1.FileUploadAckMessage
	require.NoError(t, proto.Unmarshal(f.PBResp.Data, &fileAck))
	require.Equal(t, "pb-file.bin", fileAck.GetPath())
	require.Equal(t, "op-pb-file", fileAck.GetClientOpId())

	mockNoteSvc.AssertExpectations(t)
	mockFileSvc.AssertExpectations(t)
}

// TestClientOpID_InterceptorEchoesBothProtocols verifies vault/permission interception error
// ACKs echo clientOpId in JSON and Protobuf, while compensating messages never leak it.
func TestClientOpID_InterceptorEchoesBothProtocols(t *testing.T) {
	// --- JSON vault-scope rejection ---
	h := newTestWSHarness(t, 703, "p:ws c:* f:note_r", "vault-a", false, 2)
	c := h.ServerConn
	require.False(t, checkVaultAccess(c, &pkgapp.WebSocketMessage{
		Type: FileReceiveUploadCheck,
		Data: []byte(`{"vault":"vault-b","path":"image.jpg","context":"ctx-v","clientOpId":"op-vault-json"}`),
	}, zap.NewNop()))
	f := h.Capture.nextFrame(t, 2*time.Second)
	require.Equal(t, string(FileUploadAck), f.Action)
	require.Equal(t, code.ErrorAuthTokenScopeRestricted.Code(), f.Res.Code)
	require.Equal(t, "op-vault-json", requireJSONDataMap(t, f)["clientOpId"])
	require.Equal(t, "image.jpg", requireJSONDataMap(t, f)["path"])

	// Legacy JSON vault rejection keeps the exact path-only data map.
	require.False(t, checkVaultAccess(c, &pkgapp.WebSocketMessage{
		Type: FileReceiveUploadCheck,
		Data: []byte(`{"vault":"vault-b","path":"legacy.jpg","context":"ctx-v"}`),
	}, zap.NewNop()))
	legacyFrame := h.Capture.nextFrame(t, 2*time.Second)
	require.Equal(t, map[string]any{"path": "legacy.jpg"}, legacyFrame.Res.Data)

	// --- JSON permission denial (does not leak opId into compensating NoteSyncModify) ---
	mockNoteSvc := new(mocks.MockNoteService)
	mockNoteSvc.On("WithClient", mock.Anything, mock.Anything, mock.Anything).Return(mockNoteSvc)
	mockNoteSvc.On("Get", mock.Anything, int64(704), mock.MatchedBy(func(r *dto.NoteGetRequest) bool {
		return r.Path == "doc.md"
	})).Return(&dto.NoteDTO{
		Path: "doc.md", PathHash: "ph-doc", Content: "server", ContentHash: "sh-doc",
		Ctime: 1, Mtime: 2, UpdatedTimestamp: 1234,
	}, nil).Once()
	appContainer := newTestAppWithServices(&app.Services{NoteService: mockNoteSvc})
	interceptor := NewMessageInterceptor(appContainer)
	hRBAC := newTestWSHarness(t, 704, "p:ws c:* f:note_r", "", false, 2)
	cRBAC := hRBAC.ServerConn
	raw, _ := stdjson.Marshal(dto.NoteModifyOrCreateRequest{
		Vault: "v1", Path: "doc.md", PathHash: "ph-doc", Context: "ctx-rbac", ClientOpID: "op-rbac-json",
	})
	require.False(t, interceptor(cRBAC, &pkgapp.WebSocketMessage{Type: NoteReceiveModify, Data: raw}))
	fAck := hRBAC.Capture.nextFrame(t, 2*time.Second)
	require.Equal(t, string(NoteModifyAck), fAck.Action)
	require.False(t, fAck.Res.Status)
	require.Equal(t, "op-rbac-json", requireJSONDataMap(t, fAck)["clientOpId"])
	require.Equal(t, "doc.md", requireJSONDataMap(t, fAck)["path"])
	fRePush := hRBAC.Capture.nextFrame(t, 2*time.Second)
	require.Equal(t, string(NoteSyncModify), fRePush.Action)
	require.NotContains(t, requireJSONDataMap(t, fRePush), "clientOpId")
	rawRePush, err := stdjson.Marshal(fRePush.Res)
	require.NoError(t, err)
	require.NotContains(t, string(rawRePush), "op-rbac-json")
	mockNoteSvc.AssertExpectations(t)

	// --- Protobuf vault-scope rejection ---
	hPB := newTestWSHarness(t, 705, "p:ws c:* f:note_rw", "vault-a", true, 2)
	cPB := hPB.ServerConn
	pbReq, err := proto.Marshal(&v1.NoteModifyOrCreateRequest{
		Vault: "vault-b", Path: "secret.md", PathHash: "ph-s", Context: "ctx-pb-v", ClientOpId: "op-vault-pb",
	})
	require.NoError(t, err)
	require.False(t, checkVaultAccess(cPB, &pkgapp.WebSocketMessage{Type: NoteReceiveModify, Data: pbReq}, zap.NewNop()))
	fPB := hPB.Capture.nextFrame(t, 2*time.Second)
	require.True(t, fPB.IsBinary)
	require.Equal(t, string(NoteModifyAck), fPB.Action)
	var deniedAck v1.NoteModifyAckMessage
	require.NoError(t, proto.Unmarshal(fPB.PBResp.Data, &deniedAck))
	require.Equal(t, "secret.md", deniedAck.GetPath())
	require.Equal(t, "op-vault-pb", deniedAck.GetClientOpId())

	// Legacy Protobuf rejection leaves clientOpId empty.
	pbLegacy, err := proto.Marshal(&v1.NoteModifyOrCreateRequest{
		Vault: "vault-b", Path: "legacy-secret.md", PathHash: "ph-ls", Context: "ctx-pb-l",
	})
	require.NoError(t, err)
	require.False(t, checkVaultAccess(cPB, &pkgapp.WebSocketMessage{Type: NoteReceiveModify, Data: pbLegacy}, zap.NewNop()))
	fPBLegacy := hPB.Capture.nextFrame(t, 2*time.Second)
	var legacyDenied v1.NoteModifyAckMessage
	require.NoError(t, proto.Unmarshal(fPBLegacy.PBResp.Data, &legacyDenied))
	require.Equal(t, "legacy-secret.md", legacyDenied.GetPath())
	require.Empty(t, legacyDenied.GetClientOpId())

	// --- Protobuf permission denial (error ACK echoes; NoteSyncModify re-push does not) ---
	mockNoteSvcPB := new(mocks.MockNoteService)
	mockNoteSvcPB.On("WithClient", mock.Anything, mock.Anything, mock.Anything).Return(mockNoteSvcPB)
	mockNoteSvcPB.On("Get", mock.Anything, int64(706), mock.MatchedBy(func(r *dto.NoteGetRequest) bool {
		return r.Path == "doc.md"
	})).Return(&dto.NoteDTO{
		Path: "doc.md", PathHash: "ph-doc", Content: "server", ContentHash: "sh-doc",
		Ctime: 1, Mtime: 2, UpdatedTimestamp: 1234,
	}, nil).Once()
	appContainerPB := newTestAppWithServices(&app.Services{NoteService: mockNoteSvcPB})
	interceptorPB := NewMessageInterceptor(appContainerPB)
	hRBACPB := newTestWSHarness(t, 706, "p:ws c:* f:note_r", "", true, 2)
	cRBACPB := hRBACPB.ServerConn
	pbReq, err = proto.Marshal(&v1.NoteModifyOrCreateRequest{
		Vault: "v1", Path: "doc.md", PathHash: "ph-doc", Context: "ctx-rbac-pb", ClientOpId: "op-rbac-pb",
	})
	require.NoError(t, err)
	require.False(t, interceptorPB(cRBACPB, &pkgapp.WebSocketMessage{Type: NoteReceiveModify, Data: pbReq}))
	fPBAck := hRBACPB.Capture.nextFrame(t, 2*time.Second)
	require.Equal(t, string(NoteModifyAck), fPBAck.Action)
	require.False(t, fPBAck.PBResp.Status)
	var rbacDenied v1.NoteModifyAckMessage
	require.NoError(t, proto.Unmarshal(fPBAck.PBResp.Data, &rbacDenied))
	require.Equal(t, "op-rbac-pb", rbacDenied.GetClientOpId())
	require.Equal(t, "doc.md", rbacDenied.GetPath())
	fPBMod := hRBACPB.Capture.nextFrame(t, 2*time.Second)
	require.Equal(t, string(NoteSyncModify), fPBMod.Action)
	require.False(t, bytes.Contains(fPBMod.Raw, []byte("op-rbac-pb")), "compensating NoteSyncModify must not carry clientOpId")
	require.False(t, bytes.Contains(fPBMod.PBResp.Data, []byte("op-rbac-pb")))
	mockNoteSvcPB.AssertExpectations(t)
}

// TestClientOpID_FileUploadDelayedAckAndTombstone verifies clientOpId survives
// FileUploadCheck -> upload session -> delayed FileUploadAck, including tombstone ACK.
func TestClientOpID_FileUploadDelayedAckAndTombstone(t *testing.T) {
	const uid int64 = 707
	tempDir := t.TempDir()
	mockFileSvc := new(mocks.MockFileService)
	mockVaultSvc := new(mocks.MockVaultService)
	mockFileSvc.On("WithClient", mock.Anything, mock.Anything, mock.Anything).Return(mockFileSvc)
	mockVaultSvc.On("GetOrCreate", mock.Anything, uid, mock.Anything).Return(&domain.Vault{ID: 1}, nil)

	pathHash := util.EncodeHash32("tomb.bin")
	mockFileSvc.On("UploadCheck", mock.Anything, uid, mock.MatchedBy(func(r *dto.FileUpdateCheckRequest) bool {
		return r.Path == "tomb.bin" && r.ClientOpID == "op-upload-tomb"
	})).Return("Create", (*dto.FileDTO)(nil), nil).Once()
	mockFileSvc.On("UploadComplete", mock.Anything, uid, mock.MatchedBy(func(r *dto.FileUpdateRequest) bool {
		return r.Path == "tomb.bin"
	})).Return(true, &dto.FileDTO{
		Action: "delete", Path: "tomb.bin", PathHash: pathHash, UpdatedTimestamp: 999,
	}, nil).Once()

	testApp := newTestAppWithServices(&app.Services{
		FileService:  mockFileSvc,
		VaultService: mockVaultSvc,
	})
	testApp.Config().App.TempPath = tempDir
	fileH := NewFileWSHandler(testApp)
	h := newTestWSHarness(t, uid, "p:ws c:* f:file_rw", "", false, 2)
	c := h.ServerConn

	raw, _ := stdjson.Marshal(dto.FileUpdateCheckRequest{
		Vault: "v1", Path: "tomb.bin", PathHash: pathHash, ContentHash: "ch-tomb",
		Size: 4, Ctime: 1, Mtime: 2, Context: "ctx-up-tomb", ClientOpID: "op-upload-tomb",
	})
	fileH.FileUploadCheck(c, &pkgapp.WebSocketMessage{Type: FileReceiveUploadCheck, Data: raw})
	uploadFrame := h.Capture.nextFrame(t, 2*time.Second)
	require.Equal(t, string(FileUpload), uploadFrame.Action)
	sessionID, ok := requireJSONDataMap(t, uploadFrame)["sessionId"].(string)
	require.True(t, ok)
	require.NotEmpty(t, sessionID)

	sessRaw := c.Server.GetSession(c.UserID(), sessionID)
	require.NotNil(t, sessRaw)
	sess := sessRaw.(*FileUploadBinaryChunkSession)
	sess.mu.Lock()
	require.Equal(t, "op-upload-tomb", sess.ClientOpID)
	sess.mu.Unlock()

	fileH.FileUploadChunkBinary(c, makeBinaryChunkPacket(sessionID, 0, []byte("data")))
	fAck := h.Capture.nextFrame(t, 2*time.Second)
	require.Equal(t, string(FileUploadAck), fAck.Action)
	ackData := requireJSONDataMap(t, fAck)
	require.Equal(t, "tomb.bin", ackData["path"])
	require.Equal(t, "op-upload-tomb", ackData["clientOpId"])
	fDelete := h.Capture.nextFrame(t, 2*time.Second)
	require.Equal(t, string(FileSyncDelete), fDelete.Action)
	require.NotContains(t, requireJSONDataMap(t, fDelete), "clientOpId")
	require.Nil(t, c.Server.GetSession(c.UserID(), sessionID))
	mockFileSvc.AssertExpectations(t)
}

// TestClientOpID_FileUploadCompensatingRename verifies the delayed FileUploadAck after a
// compensating rename keeps the upload's clientOpId, while FileRenameAck keeps the rename's.
func TestClientOpID_FileUploadCompensatingRename(t *testing.T) {
	const uid int64 = 708
	tempDir := t.TempDir()
	mockFileSvc := new(mocks.MockFileService)
	mockVaultSvc := new(mocks.MockVaultService)
	mockFileSvc.On("WithClient", mock.Anything, mock.Anything, mock.Anything).Return(mockFileSvc)
	mockVaultSvc.On("GetOrCreate", mock.Anything, uid, mock.Anything).Return(&domain.Vault{ID: 1}, nil)

	oldHash := util.EncodeHash32("old.png")
	newHash := util.EncodeHash32("new.png")
	inUploadComplete := make(chan struct{})
	releaseUploadComplete := make(chan struct{})

	mockFileSvc.On("UploadComplete", mock.Anything, uid, mock.MatchedBy(func(r *dto.FileUpdateRequest) bool {
		return r.Vault == "vault-a" && r.Path == "old.png"
	})).Run(func(args mock.Arguments) {
		close(inUploadComplete)
		<-releaseUploadComplete
	}).Return(true, &dto.FileDTO{
		Path: "old.png", PathHash: oldHash, ContentHash: "ch1", Size: 4, UpdatedTimestamp: 1000,
	}, nil).Once()

	// FileRename handler arrives while UploadComplete is in flight: DB record not committed yet.
	mockFileSvc.On("Rename", mock.Anything, uid, mock.MatchedBy(func(r *dto.FileRenameRequest) bool {
		return r.Vault == "vault-a" && r.OldPath == "old.png" && r.Path == "new.png"
	})).Return((*dto.FileDTO)(nil), (*dto.FileDTO)(nil), code.ErrorFileNotFound).Once()

	// Compensating Rename triggered by UploadComplete succeeds.
	var compensatingCalled atomic.Bool
	mockFileSvc.On("Rename", mock.Anything, uid, mock.MatchedBy(func(r *dto.FileRenameRequest) bool {
		return r.Vault == "vault-a" && r.OldPath == "old.png" && r.Path == "new.png"
	})).Run(func(args mock.Arguments) {
		compensatingCalled.Store(true)
	}).Return(
		&dto.FileDTO{Path: "old.png", PathHash: oldHash},
		&dto.FileDTO{Path: "new.png", PathHash: newHash, ContentHash: "ch1", Size: 4, UpdatedTimestamp: 2000},
		nil,
	).Once()

	testApp := newTestAppWithServices(&app.Services{
		FileService:  mockFileSvc,
		VaultService: mockVaultSvc,
	})
	fileH := NewFileWSHandler(testApp)
	h := newTestWSHarness(t, uid, "p:ws c:* f:file_rw", "", false, 2)
	c := h.ServerConn

	sessID := uuid.New().String()
	sess := &FileUploadBinaryChunkSession{
		ID:             sessID,
		Vault:          "vault-a",
		Path:           "old.png",
		PathHash:       oldHash,
		ContentHash:    "ch1",
		Size:           4,
		ChunkSize:      4,
		TotalChunks:    1,
		SavePath:       filepath.Join(tempDir, "old.tmp"),
		CreatedAt:      time.Now(),
		inflightChunks: make(map[uint32]struct{}),
		uploadedChunks: make(map[uint32]struct{}),
		Context:        "ctx-up-comp",
		ClientOpID:     "op-upload-comp",
	}
	c.Server.SetSession(c.UserID(), sessID, sess)

	uploadDone := make(chan struct{})
	go func() {
		defer close(uploadDone)
		fileH.FileUploadChunkBinary(c, makeBinaryChunkPacket(sessID, 0, []byte("data")))
	}()
	<-inUploadComplete

	rawRename, _ := stdjson.Marshal(dto.FileRenameRequest{
		Vault: "vault-a", Path: "new.png", PathHash: newHash,
		OldPath: "old.png", OldPathHash: oldHash, Context: "ctx-rn", ClientOpID: "op-rename",
	})
	fileH.FileRename(c, &pkgapp.WebSocketMessage{Type: FileReceiveRename, Data: rawRename})
	fRenameAck := h.Capture.nextFrame(t, 2*time.Second)
	require.Equal(t, string(FileRenameAck), fRenameAck.Action)
	renameData := requireJSONDataMap(t, fRenameAck)
	require.Equal(t, "new.png", renameData["path"])
	require.Equal(t, "op-rename", renameData["clientOpId"])

	close(releaseUploadComplete)
	<-uploadDone
	require.True(t, compensatingCalled.Load(), "UploadComplete must run compensating Rename")

	fUploadAck := h.Capture.nextFrame(t, 2*time.Second)
	require.Equal(t, string(FileUploadAck), fUploadAck.Action)
	uploadData := requireJSONDataMap(t, fUploadAck)
	require.Equal(t, "new.png", uploadData["path"])
	require.Equal(t, "op-upload-comp", uploadData["clientOpId"], "delayed ACK must keep upload clientOpId, not rename's")
	require.NotEqual(t, "op-rename", uploadData["clientOpId"])

	mockFileSvc.AssertExpectations(t)
}

// TestClientOpID_RejectsOversizedOver128Bytes verifies the 128-byte cap on clientOpId
// across ExtractClientOpID (JSON and Protobuf) and all 11 WebSocket resource handlers.
func TestClientOpID_RejectsOversizedOver128Bytes(t *testing.T) {
	exact128 := strings.Repeat("a", maxClientOpIDBytes)
	over129 := strings.Repeat("b", maxClientOpIDBytes+1)

	// 1. ExtractClientOpID accepts 128 bytes and drops >128 bytes in both JSON and Protobuf.
	pbCases := []struct {
		action string
		okMsg  proto.Message
		badMsg proto.Message
	}{
		{NoteReceiveModify, &v1.NoteModifyOrCreateRequest{ClientOpId: exact128}, &v1.NoteModifyOrCreateRequest{ClientOpId: over129}},
		{NoteReceiveDelete, &v1.NoteDeleteRequest{ClientOpId: exact128}, &v1.NoteDeleteRequest{ClientOpId: over129}},
		{NoteReceiveRename, &v1.NoteRenameRequest{ClientOpId: exact128}, &v1.NoteRenameRequest{ClientOpId: over129}},
		{FileReceiveUploadCheck, &v1.FileUploadCheckRequest{ClientOpId: exact128}, &v1.FileUploadCheckRequest{ClientOpId: over129}},
		{FileReceiveDelete, &v1.FileDeleteRequest{ClientOpId: exact128}, &v1.FileDeleteRequest{ClientOpId: over129}},
		{FileReceiveRename, &v1.FileRenameRequest{ClientOpId: exact128}, &v1.FileRenameRequest{ClientOpId: over129}},
		{SettingReceiveModify, &v1.SettingModifyOrCreateRequest{ClientOpId: exact128}, &v1.SettingModifyOrCreateRequest{ClientOpId: over129}},
		{SettingReceiveDelete, &v1.SettingDeleteRequest{ClientOpId: exact128}, &v1.SettingDeleteRequest{ClientOpId: over129}},
		{FolderReceiveModify, &v1.FolderCreateRequest{ClientOpId: exact128}, &v1.FolderCreateRequest{ClientOpId: over129}},
		{FolderReceiveDelete, &v1.FolderDeleteRequest{ClientOpId: exact128}, &v1.FolderDeleteRequest{ClientOpId: over129}},
		{FolderReceiveRename, &v1.FolderRenameRequest{ClientOpId: exact128}, &v1.FolderRenameRequest{ClientOpId: over129}},
	}
	for _, tc := range pbCases {
		okPB, err := proto.Marshal(tc.okMsg)
		require.NoError(t, err)
		badPB, err := proto.Marshal(tc.badMsg)
		require.NoError(t, err)
		require.Equal(t, exact128, ExtractClientOpID(true, tc.action, okPB))
		require.Empty(t, ExtractClientOpID(true, tc.action, badPB), "ExtractClientOpID(pb,%s) must drop >128B clientOpId", tc.action)
		require.Equal(t, exact128, ExtractClientOpID(false, tc.action, []byte(`{"clientOpId":"`+exact128+`"}`)))
		require.Empty(t, ExtractClientOpID(false, tc.action, []byte(`{"clientOpId":"`+over129+`"}`)), "ExtractClientOpID(json,%s) must drop >128B clientOpId", tc.action)
	}

	// 2. All 11 WS resource handlers reject >128B clientOpId with ErrorInvalidParams
	//    without calling services, creating upload sessions, or echoing the oversized value.
	const uid int64 = 709
	mockNoteSvc := new(mocks.MockNoteService)
	mockFileSvc := new(mocks.MockFileService)
	mockSettingSvc := new(mocks.MockSettingService)
	mockFolderSvc := new(mocks.MockFolderService)
	mockVaultSvc := new(mocks.MockVaultService)

	testApp := newTestAppWithServices(&app.Services{
		NoteService:    mockNoteSvc,
		FileService:    mockFileSvc,
		SettingService: mockSettingSvc,
		FolderService:  mockFolderSvc,
		VaultService:   mockVaultSvc,
	})
	noteH := NewNoteWSHandler(testApp)
	fileH := NewFileWSHandler(testApp)
	settingH := NewSettingWSHandler(testApp)
	folderH := NewFolderWSHandler(testApp)
	h := newTestWSHarness(t, uid, "p:ws c:* f:note_rw,file_rw,config_rw", "", false, 2)
	c := h.ServerConn

	mustMarshal := func(v any) []byte {
		b, err := stdjson.Marshal(v)
		require.NoError(t, err)
		return b
	}

	ph := util.EncodeHash32("p.md")
	oph := util.EncodeHash32("old.md")
	handlerCases := []struct {
		name   string
		action string
		call   func()
	}{
		{
			"NoteModify", NoteReceiveModify,
			func() {
				noteH.NoteModify(c, &pkgapp.WebSocketMessage{
					Type: NoteReceiveModify,
					Data: mustMarshal(dto.NoteModifyOrCreateRequest{
						Vault: "v1", Path: "p.md", PathHash: ph, Content: "x", ContentHash: "ch",
						Ctime: 1, Mtime: 2, Context: "ctx", ClientOpID: over129,
					}),
				})
			},
		},
		{
			"NoteDelete", NoteReceiveDelete,
			func() {
				noteH.NoteDelete(c, &pkgapp.WebSocketMessage{
					Type: NoteReceiveDelete,
					Data: mustMarshal(dto.NoteDeleteRequest{Vault: "v1", Path: "p.md", PathHash: ph, Context: "ctx", ClientOpID: over129}),
				})
			},
		},
		{
			"NoteRename", NoteReceiveRename,
			func() {
				noteH.NoteRename(c, &pkgapp.WebSocketMessage{
					Type: NoteReceiveRename,
					Data: mustMarshal(dto.NoteRenameRequest{Vault: "v1", Path: "p.md", PathHash: ph, OldPath: "old.md", OldPathHash: oph, Context: "ctx", ClientOpID: over129}),
				})
			},
		},
		{
			"FileUploadCheck", FileReceiveUploadCheck,
			func() {
				fileH.FileUploadCheck(c, &pkgapp.WebSocketMessage{
					Type: FileReceiveUploadCheck,
					Data: mustMarshal(dto.FileUpdateCheckRequest{
						Vault: "v1", Path: "p.bin", PathHash: ph, ContentHash: "ch", Size: 4,
						Ctime: 1, Mtime: 2, Context: "ctx", ClientOpID: over129,
					}),
				})
			},
		},
		{
			"FileDelete", FileReceiveDelete,
			func() {
				fileH.FileDelete(c, &pkgapp.WebSocketMessage{
					Type: FileReceiveDelete,
					Data: mustMarshal(dto.FileDeleteRequest{Vault: "v1", Path: "p.bin", PathHash: ph, Context: "ctx", ClientOpID: over129}),
				})
			},
		},
		{
			"FileRename", FileReceiveRename,
			func() {
				fileH.FileRename(c, &pkgapp.WebSocketMessage{
					Type: FileReceiveRename,
					Data: mustMarshal(dto.FileRenameRequest{Vault: "v1", Path: "p.bin", PathHash: ph, OldPath: "old.bin", OldPathHash: oph, Context: "ctx", ClientOpID: over129}),
				})
			},
		},
		{
			"SettingModify", SettingReceiveModify,
			func() {
				settingH.SettingModify(c, &pkgapp.WebSocketMessage{
					Type: SettingReceiveModify,
					Data: mustMarshal(dto.SettingModifyOrCreateRequest{
						Vault: "v1", Path: "s.json", PathHash: ph, Content: "{}", ContentHash: "ch",
						Ctime: 1, Mtime: 2, Context: "ctx", ClientOpID: over129,
					}),
				})
			},
		},
		{
			"SettingDelete", SettingReceiveDelete,
			func() {
				settingH.SettingDelete(c, &pkgapp.WebSocketMessage{
					Type: SettingReceiveDelete,
					Data: mustMarshal(dto.SettingDeleteRequest{Vault: "v1", Path: "s.json", PathHash: ph, Context: "ctx", ClientOpID: over129}),
				})
			},
		},
		{
			"FolderModify", FolderReceiveModify,
			func() {
				folderH.FolderModify(c, &pkgapp.WebSocketMessage{
					Type: FolderReceiveModify,
					Data: mustMarshal(dto.FolderCreateRequest{Vault: "v1", Path: "dir", PathHash: ph, Context: "ctx", ClientOpID: over129}),
				})
			},
		},
		{
			"FolderDelete", FolderReceiveDelete,
			func() {
				folderH.FolderDelete(c, &pkgapp.WebSocketMessage{
					Type: FolderReceiveDelete,
					Data: mustMarshal(dto.FolderDeleteRequest{Vault: "v1", Path: "dir", PathHash: ph, Context: "ctx", ClientOpID: over129}),
				})
			},
		},
		{
			"FolderRename", FolderReceiveRename,
			func() {
				folderH.FolderRename(c, &pkgapp.WebSocketMessage{
					Type: FolderReceiveRename,
					Data: mustMarshal(dto.FolderRenameRequest{Vault: "v1", Path: "dir2", PathHash: ph, OldPath: "dir1", OldPathHash: oph, Context: "ctx", ClientOpID: over129}),
				})
			},
		},
	}

	for _, tc := range handlerCases {
		t.Run("Handler_"+tc.name, func(t *testing.T) {
			tc.call()
			f := h.Capture.nextFrame(t, 2*time.Second)
			require.Equal(t, tc.action, f.Action)
			require.False(t, f.Res.Status)
			require.Equal(t, code.ErrorInvalidParams.Code(), f.Res.Code)
			require.Contains(t, f.Res.Details, "clientOpId exceeds 128 bytes")
			require.NotContains(t, string(f.Raw), over129, "oversized clientOpId must never be echoed")
		})
	}

	// No session may have been created by the rejected FileUploadCheck.
	require.Nil(t, c.Server.GetSessionByVaultAndPathHash(c.UserID(), "v1", ph))
	// None of the mocked services may have been invoked.
	mockNoteSvc.AssertExpectations(t)
	mockFileSvc.AssertExpectations(t)
	mockSettingSvc.AssertExpectations(t)
	mockFolderSvc.AssertExpectations(t)
	mockVaultSvc.AssertExpectations(t)
}

// TestFileUploadChunkBinary_StaleReviveConcurrentRename_RaceFree exercises the concurrent
// FileRename + UploadComplete -> ErrorStaleReviveRejected path under -race.
func TestFileUploadChunkBinary_StaleReviveConcurrentRename_RaceFree(t *testing.T) {
	const uid int64 = 710
	tempDir := t.TempDir()
	mockFileSvc := new(mocks.MockFileService)
	mockVaultSvc := new(mocks.MockVaultService)
	mockFileSvc.On("WithClient", mock.Anything, mock.Anything, mock.Anything).Return(mockFileSvc)
	mockVaultSvc.On("GetOrCreate", mock.Anything, uid, mock.Anything).Return(&domain.Vault{ID: 1}, nil)

	oldHash := util.EncodeHash32("stale-old.png")
	newHash := util.EncodeHash32("stale-new.png")
	inUploadComplete := make(chan struct{})
	releaseUploadComplete := make(chan struct{})

	mockFileSvc.On("UploadComplete", mock.Anything, uid, mock.MatchedBy(func(r *dto.FileUpdateRequest) bool {
		return r.Vault == "vault-a" && r.Path == "stale-old.png"
	})).Run(func(args mock.Arguments) {
		close(inUploadComplete)
		<-releaseUploadComplete
	}).Return(false, (*dto.FileDTO)(nil), code.ErrorStaleReviveRejected).Once()

	mockFileSvc.On("Rename", mock.Anything, uid, mock.MatchedBy(func(r *dto.FileRenameRequest) bool {
		return r.Vault == "vault-a" && r.OldPath == "stale-old.png" && r.Path == "stale-new.png"
	})).Return((*dto.FileDTO)(nil), (*dto.FileDTO)(nil), code.ErrorFileNotFound).Once()

	testApp := newTestAppWithServices(&app.Services{
		FileService:  mockFileSvc,
		VaultService: mockVaultSvc,
	})
	fileH := NewFileWSHandler(testApp)
	h := newTestWSHarness(t, uid, "p:ws c:* f:file_rw", "", false, 2)
	c := h.ServerConn

	sessID := uuid.New().String()
	sess := &FileUploadBinaryChunkSession{
		ID:             sessID,
		Vault:          "vault-a",
		Path:           "stale-old.png",
		PathHash:       oldHash,
		ContentHash:    "ch-stale",
		Size:           4,
		ChunkSize:      4,
		TotalChunks:    1,
		SavePath:       filepath.Join(tempDir, "stale.tmp"),
		CreatedAt:      time.Now(),
		inflightChunks: make(map[uint32]struct{}),
		uploadedChunks: make(map[uint32]struct{}),
		Context:        "ctx-stale",
		ClientOpID:     "op-stale-upload",
	}
	c.Server.SetSession(c.UserID(), sessID, sess)

	uploadDone := make(chan struct{})
	go func() {
		defer close(uploadDone)
		fileH.FileUploadChunkBinary(c, makeBinaryChunkPacket(sessID, 0, []byte("data")))
	}()
	<-inUploadComplete

	// Concurrently rename the in-flight session while UploadComplete is active and about to hit ErrorStaleReviveRejected.
	rawRename, _ := stdjson.Marshal(dto.FileRenameRequest{
		Vault: "vault-a", Path: "stale-new.png", PathHash: newHash,
		OldPath: "stale-old.png", OldPathHash: oldHash, Context: "ctx-rn", ClientOpID: "op-stale-ren",
	})
	var renameWG sync.WaitGroup
	renameWG.Add(1)
	go func() {
		defer renameWG.Done()
		fileH.FileRename(c, &pkgapp.WebSocketMessage{Type: FileReceiveRename, Data: rawRename})
	}()
	// Keep the upload session alive until FileRename has processed it.
	renameWG.Wait()
	close(releaseUploadComplete)
	<-uploadDone

	// Drain the 3 frames (FileRenameAck, FileUploadAck, FileSyncDelete) in any arrival order.
	frames := map[string]capturedWSFrame{}
	for i := 0; i < 3; i++ {
		f := h.Capture.nextFrame(t, 2*time.Second)
		frames[f.Action] = f
	}
	require.Contains(t, frames, string(FileRenameAck))
	require.Contains(t, frames, string(FileUploadAck))
	require.Contains(t, frames, string(FileSyncDelete))
	require.Equal(t, "op-stale-upload", requireJSONDataMap(t, frames[string(FileUploadAck)])["clientOpId"])
	require.Nil(t, c.Server.GetSession(c.UserID(), sessID))
	mockFileSvc.AssertExpectations(t)
}

type recordedSyncLog struct {
	logType       domain.SyncLogType
	action        domain.SyncLogAction
	changedFields string
}

type stubSyncLogService struct {
	mu      sync.Mutex
	entries []recordedSyncLog
}

var _ service.SyncLogService = (*stubSyncLogService)(nil)

func (s *stubSyncLogService) Log(_ int64, _ int64, logType domain.SyncLogType, action domain.SyncLogAction, changedFields, _, _, _, _, _ string, _ int64) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.entries = append(s.entries, recordedSyncLog{
		logType:       logType,
		action:        action,
		changedFields: changedFields,
	})
}

func (s *stubSyncLogService) List(context.Context, int64, int64, string, string, int, int) ([]*dto.SyncLogDTO, int64, error) {
	return nil, 0, nil
}

func (s *stubSyncLogService) CleanupByTime(context.Context, int64) error { return nil }
func (s *stubSyncLogService) Shutdown(context.Context) error             { return nil }

// TestNoteSync_SyncLogRecordsNoteTypeNotDirection verifies NoteSync sync_start audit logs
// use domain.SyncLogTypeNote (never "pull"/"push") and preserve direction in changedFields.
func TestNoteSync_SyncLogRecordsNoteTypeNotDirection(t *testing.T) {
	const uid int64 = 711
	mockNoteSvc := new(mocks.MockNoteService)
	mockVaultSvc := new(mocks.MockVaultService)
	syncLogStub := &stubSyncLogService{}

	mockNoteSvc.On("WithClient", mock.Anything, mock.Anything, mock.Anything).Return(mockNoteSvc)
	mockVaultSvc.On("GetByName", mock.Anything, uid, "v1").Return(&domain.Vault{ID: 42, Name: "v1"}, nil).Once()
	mockVaultSvc.On("GetOrCreate", mock.Anything, uid, "v1").Return(&domain.Vault{ID: 42, Name: "v1"}, nil).Once()
	mockNoteSvc.On("ListByLastTime", mock.Anything, uid, mock.Anything).Return([]*dto.NoteDTO{}, nil).Times(2)

	testApp := newTestAppWithServices(&app.Services{
		NoteService:    mockNoteSvc,
		VaultService:   mockVaultSvc,
		SyncLogService: syncLogStub,
	})
	noteH := NewNoteWSHandler(testApp)
	h := newTestWSHarness(t, uid, "p:ws c:* f:note_rw", "", false, 2)
	c := h.ServerConn

	noteH.doNoteSync(c, &dto.NoteSyncRequest{Vault: "v1", Context: "ctx-pull", Direction: syncPull})
	_ = h.Capture.nextFrame(t, 2*time.Second)

	noteH.doNoteSync(c, &dto.NoteSyncRequest{Vault: "v1", Context: "ctx-push", Direction: syncPush})
	_ = h.Capture.nextFrame(t, 2*time.Second)

	syncLogStub.mu.Lock()
	entries := append([]recordedSyncLog(nil), syncLogStub.entries...)
	syncLogStub.mu.Unlock()

	require.Len(t, entries, 2)
	require.Equal(t, domain.SyncLogTypeNote, entries[0].logType)
	require.Equal(t, domain.SyncLogActionSyncStart, entries[0].action)
	require.Equal(t, syncPull, entries[0].changedFields)

	require.Equal(t, domain.SyncLogTypeNote, entries[1].logType)
	require.Equal(t, domain.SyncLogActionSyncStart, entries[1].action)
	require.Equal(t, syncPush, entries[1].changedFields)

	mockNoteSvc.AssertExpectations(t)
	mockVaultSvc.AssertExpectations(t)
}

// TestMirrorPushContextDoesNotBypassConflictOrTombstone verifies that an arbitrary
// "mirror-v1-push:" context prefix cannot bypass manualMerge conflict protection or
// tombstone anti-resurrection checks in NoteModify or FileUploadChunkBinary.
func TestMirrorPushContextDoesNotBypassConflictOrTombstone(t *testing.T) {
	const uid int64 = 712
	mockNoteSvc := new(mocks.MockNoteService)
	mockFileSvc := new(mocks.MockFileService)
	mockVaultSvc := new(mocks.MockVaultService)
	mockNoteSvc.On("WithClient", mock.Anything, mock.Anything, mock.Anything).Return(mockNoteSvc)
	mockFileSvc.On("WithClient", mock.Anything, mock.Anything, mock.Anything).Return(mockFileSvc)
	mockVaultSvc.On("GetOrCreate", mock.Anything, uid, mock.Anything).Return(&domain.Vault{ID: 1}, nil)

	testApp := newTestAppWithServices(&app.Services{
		NoteService:  mockNoteSvc,
		FileService:  mockFileSvc,
		VaultService: mockVaultSvc,
	})
	noteH := NewNoteWSHandler(testApp)
	fileH := NewFileWSHandler(testApp)
	h := newTestWSHarness(t, uid, "p:ws c:* f:note_rw,file_rw", "", false, 2)
	c := h.ServerConn
	require.NoError(t, h.ClientConn.WriteMessage(gws.OpcodeText, []byte(`ClientInfo|{"name":"TestMac","version":"2.4.1","type":"obsidianPlugin","offlineSyncStrategy":"manualMerge"}`)))
	_ = h.Capture.nextFrame(t, 2*time.Second)
	require.Equal(t, "manualMerge", c.OfflineSyncStrategy())

	// 1. manualMerge conflict protection must NOT be bypassed by context "mirror-v1-push:...".
	phConflict := util.EncodeHash32("protected.md")
	mockNoteSvc.On("UpdateCheckWithNote", mock.Anything, uid, mock.MatchedBy(func(r *dto.NoteUpdateCheckRequest) bool {
		return r.Path == "protected.md"
	})).Return("UpdateContent", (*domain.Note)(nil), &dto.NoteDTO{
		ID: 55, Path: "protected.md", PathHash: phConflict, Content: "server-v2", ContentHash: "hash-server-v2",
	}, nil).Once()

	rawConflict, _ := stdjson.Marshal(dto.NoteModifyOrCreateRequest{
		Vault: "v1", Path: "protected.md", PathHash: phConflict,
		Content: "client-v2", ContentHash: "hash-client-v2", BaseHash: "hash-old", BaseHashMissing: true,
		Ctime: 1, Mtime: 2, Context: "mirror-v1-push:attempt", ClientOpID: "op-mirror-conflict",
	})
	noteH.NoteModify(c, &pkgapp.WebSocketMessage{Type: NoteReceiveModify, Data: rawConflict})
	fConflict := h.Capture.nextFrame(t, 2*time.Second)
	require.Equal(t, string(NoteSyncNeedPush), fConflict.Action)
	require.Equal(t, code.ErrorSyncConflict.Code(), fConflict.Res.Code)

	// 2. Delete updateMode must NOT be rewritten to Create by "mirror-v1-push:...".
	phDeleted := util.EncodeHash32("deleted.md")
	mockNoteSvc.On("UpdateCheckWithNote", mock.Anything, uid, mock.MatchedBy(func(r *dto.NoteUpdateCheckRequest) bool {
		return r.Path == "deleted.md"
	})).Return("Delete", (*domain.Note)(nil), &dto.NoteDTO{
		ID: 56, Action: "delete", Path: "deleted.md", PathHash: phDeleted, UpdatedTimestamp: 777,
	}, nil).Once()

	rawDeleted, _ := stdjson.Marshal(dto.NoteModifyOrCreateRequest{
		Vault: "v1", Path: "deleted.md", PathHash: phDeleted,
		Content: "revive", ContentHash: "hash-revive",
		Ctime: 1, Mtime: 2, Context: "mirror-v1-push:revive", ClientOpID: "op-mirror-revive",
	})
	noteH.NoteModify(c, &pkgapp.WebSocketMessage{Type: NoteReceiveModify, Data: rawDeleted})
	fAck := h.Capture.nextFrame(t, 2*time.Second)
	require.Equal(t, string(NoteModifyAck), fAck.Action)
	// ModifyOrCreate must NOT have been called!

	// 3. FileUploadChunkBinary with "mirror-v1-push:..." must still call UploadComplete (not UpdateOrCreate(..., false)).
	tempDir := t.TempDir()
	phFile := util.EncodeHash32("guarded.bin")
	mockFileSvc.On("UploadComplete", mock.Anything, uid, mock.MatchedBy(func(r *dto.FileUpdateRequest) bool {
		return r.Path == "guarded.bin"
	})).Return(false, (*dto.FileDTO)(nil), code.ErrorStaleReviveRejected).Once()

	sessID := uuid.New().String()
	c.Server.SetSession(c.UserID(), sessID, &FileUploadBinaryChunkSession{
		ID:             sessID,
		Vault:          "v1",
		Path:           "guarded.bin",
		PathHash:       phFile,
		ContentHash:    "ch-g",
		Size:           4,
		ChunkSize:      4,
		TotalChunks:    1,
		SavePath:       filepath.Join(tempDir, "guarded.tmp"),
		CreatedAt:      time.Now(),
		inflightChunks: make(map[uint32]struct{}),
		uploadedChunks: make(map[uint32]struct{}),
		Context:        "mirror-v1-push:file-revive",
		ClientOpID:     "op-mirror-file",
	})
	fileH.FileUploadChunkBinary(c, makeBinaryChunkPacket(sessID, 0, []byte("data")))
	fUpAck := h.Capture.nextFrame(t, 2*time.Second)
	require.Equal(t, string(FileUploadAck), fUpAck.Action)
	fDel := h.Capture.nextFrame(t, 2*time.Second)
	require.Equal(t, string(FileSyncDelete), fDel.Action)

	mockNoteSvc.AssertExpectations(t)
	mockFileSvc.AssertExpectations(t)
}
