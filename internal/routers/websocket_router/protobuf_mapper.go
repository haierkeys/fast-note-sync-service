package websocket_router

import (
	"fmt"
	"strings"
	"unicode/utf8"

	"github.com/haierkeys/fast-note-sync-service/internal/dto"
	v1 "github.com/haierkeys/fast-note-sync-service/internal/proto/v1"
	pkgapp "github.com/haierkeys/fast-note-sync-service/pkg/app"
	"github.com/haierkeys/fast-note-sync-service/pkg/json"
	"go.uber.org/zap"
	"google.golang.org/protobuf/proto"
)

// Hook registrations
// 注册 Protobuf 相关的编解码钩子函数
func RegisterProtobufHooks(wss *pkgapp.WebsocketServer) {
	wss.EnvelopeDecoder = DeReceivePacket
	wss.ProtobufDecoder = DeReceiveProtobufToDTO
	wss.ProtobufEncoder = EnSendDTOToProtobuf
}

// DeReceivePacket unpacks the outer WSMessage packet
// DeReceivePacket 解包最外层的 WSMessage 网络数据包
func DeReceivePacket(data []byte) (WebSocketReceiveAction, []byte, error) {
	var env v1.WSMessage
	if err := proto.Unmarshal(data, &env); err != nil {
		return "", nil, err
	}
	return WebSocketReceiveAction(env.Type), env.Data, nil
}

// ExtractMsgMeta extracts protocol-agnostic routing/security metadata (vault, path, pathHash,
// oldPath, oldPathHash, context) from either Protobuf or JSON WebSocket payloads.
// ExtractMsgMeta 协议无关地从 Protobuf 或 JSON 载荷中提取元数据（vault、path、pathHash、oldPath、oldPathHash、context）。
func ExtractMsgMeta(useProtobuf bool, action string, data []byte) (vault, path, pathHash, oldPath, oldPathHash, msgCtx string, err error) {
	if !useProtobuf {
		if len(data) == 0 {
			return "", "", "", "", "", "", fmt.Errorf("empty payload for action %s", action)
		}
		var meta struct {
			Vault       string `json:"vault"`
			Path        string `json:"path"`
			PathHash    string `json:"pathHash"`
			OldPath     string `json:"oldPath"`
			OldPathHash string `json:"oldPathHash"`
			Context     string `json:"context"`
			Name        string `json:"name"`
		}
		if err = json.Unmarshal(data, &meta); err != nil {
			return "", "", "", "", "", "", err
		}
		p := meta.Path
		if p == "" {
			p = meta.Name
		}
		return meta.Vault, p, meta.PathHash, meta.OldPath, meta.OldPathHash, meta.Context, nil
	}

	switch action {
	case ClientReceiveInfo:
		var pbMsg v1.ClientInfoMessage
		if err = proto.Unmarshal(data, &pbMsg); err != nil {
			return "", "", "", "", "", "", err
		}
		return "", "", "", "", "", "", nil

	// 1. Note Messages
	case NoteReceiveSync:
		var pbMsg v1.NoteSyncRequest
		if err = proto.Unmarshal(data, &pbMsg); err != nil {
			return "", "", "", "", "", "", err
		}
		return pbMsg.Vault, "", "", "", "", pbMsg.Context, nil
	case NoteReceiveModify, NoteReceiveCommit, SettingReceiveCommit, FolderReceiveCommit, FileReceiveCommit:
		var pbMsg v1.NoteModifyOrCreateRequest
		if err = proto.Unmarshal(data, &pbMsg); err != nil {
			return "", "", "", "", "", "", err
		}
		return pbMsg.Vault, pbMsg.Path, pbMsg.PathHash, "", "", pbMsg.Context, nil
	case NoteReceiveCheck:
		var pbMsg v1.NoteUpdateCheckRequest
		if err = proto.Unmarshal(data, &pbMsg); err != nil {
			return "", "", "", "", "", "", err
		}
		return pbMsg.Vault, pbMsg.Path, pbMsg.PathHash, "", "", "", nil
	case FileReceiveCommitDelete, FileReceiveCommitRename, FolderReceiveCommitDelete, FolderReceiveCommitRename, SettingReceiveCommitDelete, NoteReceiveCommitDelete, NoteReceiveCommitRename:
		var p v1.StructureCommitRequest
		err = proto.Unmarshal(data, &p)
		return p.Vault, p.Path, "", p.OldPath, "", p.Context, err
	case NoteReceiveDelete:
		var pbMsg v1.NoteDeleteRequest
		if err = proto.Unmarshal(data, &pbMsg); err != nil {
			return "", "", "", "", "", "", err
		}
		return pbMsg.Vault, pbMsg.Path, pbMsg.PathHash, "", "", pbMsg.Context, nil
	case NoteReceiveRename:
		var pbMsg v1.NoteRenameRequest
		if err = proto.Unmarshal(data, &pbMsg); err != nil {
			return "", "", "", "", "", "", err
		}
		return pbMsg.Vault, pbMsg.Path, pbMsg.PathHash, pbMsg.OldPath, pbMsg.OldPathHash, pbMsg.Context, nil
	case NoteReceiveRePush:
		var pbMsg v1.NoteGetRequest
		if err = proto.Unmarshal(data, &pbMsg); err != nil {
			return "", "", "", "", "", "", err
		}
		return pbMsg.Vault, pbMsg.Path, pbMsg.PathHash, "", "", "", nil
	case NoteSyncPageAck:
		var pbMsg v1.NoteSyncPageAckRequest
		if err = proto.Unmarshal(data, &pbMsg); err != nil {
			return "", "", "", "", "", "", err
		}
		return pbMsg.Vault, "", "", "", "", pbMsg.Context, nil

	// 2. File Messages
	case FileReceiveSync:
		var pbMsg v1.FileSyncRequest
		if err = proto.Unmarshal(data, &pbMsg); err != nil {
			return "", "", "", "", "", "", err
		}
		return pbMsg.Vault, "", "", "", "", pbMsg.Context, nil
	case FileReceiveUploadCheck:
		var pbMsg v1.FileUploadCheckRequest
		if err = proto.Unmarshal(data, &pbMsg); err != nil {
			return "", "", "", "", "", "", err
		}
		return pbMsg.Vault, pbMsg.Path, pbMsg.PathHash, "", "", pbMsg.Context, nil
	case FileReceiveDelete:
		var pbMsg v1.FileDeleteRequest
		if err = proto.Unmarshal(data, &pbMsg); err != nil {
			return "", "", "", "", "", "", err
		}
		return pbMsg.Vault, pbMsg.Path, pbMsg.PathHash, "", "", pbMsg.Context, nil
	case FileReceiveRename:
		var pbMsg v1.FileRenameRequest
		if err = proto.Unmarshal(data, &pbMsg); err != nil {
			return "", "", "", "", "", "", err
		}
		return pbMsg.Vault, pbMsg.Path, pbMsg.PathHash, pbMsg.OldPath, pbMsg.OldPathHash, pbMsg.Context, nil
	case FileReceiveChunkDownload:
		var pbMsg v1.FileChunkDownloadRequest
		if err = proto.Unmarshal(data, &pbMsg); err != nil {
			return "", "", "", "", "", "", err
		}
		return pbMsg.Vault, pbMsg.Path, pbMsg.PathHash, "", "", pbMsg.Context, nil
	case FileReceiveRePush:
		var pbMsg v1.FileGetRequest
		if err = proto.Unmarshal(data, &pbMsg); err != nil {
			return "", "", "", "", "", "", err
		}
		return pbMsg.Vault, pbMsg.Path, pbMsg.PathHash, "", "", pbMsg.Context, nil
	case FileSyncPageAck:
		var pbMsg v1.FileSyncPageAckRequest
		if err = proto.Unmarshal(data, &pbMsg); err != nil {
			return "", "", "", "", "", "", err
		}
		return pbMsg.Vault, "", "", "", "", pbMsg.Context, nil

	// 3. Setting Messages
	case SettingReceiveSync:
		var pbMsg v1.SettingSyncRequest
		if err = proto.Unmarshal(data, &pbMsg); err != nil {
			return "", "", "", "", "", "", err
		}
		return pbMsg.Vault, "", "", "", "", pbMsg.Context, nil
	case SettingReceiveModify:
		var pbMsg v1.SettingModifyOrCreateRequest
		if err = proto.Unmarshal(data, &pbMsg); err != nil {
			return "", "", "", "", "", "", err
		}
		return pbMsg.Vault, pbMsg.Path, pbMsg.PathHash, "", "", pbMsg.Context, nil
	case SettingReceiveCheck:
		var pbMsg v1.SettingUpdateCheckRequest
		if err = proto.Unmarshal(data, &pbMsg); err != nil {
			return "", "", "", "", "", "", err
		}
		return pbMsg.Vault, pbMsg.Path, pbMsg.PathHash, "", "", "", nil
	case SettingReceiveDelete:
		var pbMsg v1.SettingDeleteRequest
		if err = proto.Unmarshal(data, &pbMsg); err != nil {
			return "", "", "", "", "", "", err
		}
		return pbMsg.Vault, pbMsg.Path, pbMsg.PathHash, "", "", pbMsg.Context, nil
	case SettingReceiveClear:
		var pbMsg v1.SettingClearRequest
		if err = proto.Unmarshal(data, &pbMsg); err != nil {
			return "", "", "", "", "", "", err
		}
		return pbMsg.Vault, "", "", "", "", "", nil
	case SettingReceiveRePush:
		var pbMsg v1.SettingGetRequest
		if err = proto.Unmarshal(data, &pbMsg); err != nil {
			return "", "", "", "", "", "", err
		}
		return pbMsg.Vault, pbMsg.Path, pbMsg.PathHash, "", "", "", nil
	case SettingSyncPageAck:
		var pbMsg v1.SettingSyncPageAckRequest
		if err = proto.Unmarshal(data, &pbMsg); err != nil {
			return "", "", "", "", "", "", err
		}
		return pbMsg.Vault, "", "", "", "", pbMsg.Context, nil

	// 4. Folder Messages
	case FolderReceiveSync:
		var pbMsg v1.FolderSyncRequest
		if err = proto.Unmarshal(data, &pbMsg); err != nil {
			return "", "", "", "", "", "", err
		}
		return pbMsg.Vault, "", "", "", "", pbMsg.Context, nil
	case FolderReceiveModify:
		var pbMsg v1.FolderCreateRequest
		if err = proto.Unmarshal(data, &pbMsg); err != nil {
			return "", "", "", "", "", "", err
		}
		return pbMsg.Vault, pbMsg.Path, pbMsg.PathHash, "", "", pbMsg.Context, nil
	case FolderReceiveDelete:
		var pbMsg v1.FolderDeleteRequest
		if err = proto.Unmarshal(data, &pbMsg); err != nil {
			return "", "", "", "", "", "", err
		}
		return pbMsg.Vault, pbMsg.Path, pbMsg.PathHash, "", "", pbMsg.Context, nil
	case FolderReceiveRename:
		var pbMsg v1.FolderRenameRequest
		if err = proto.Unmarshal(data, &pbMsg); err != nil {
			return "", "", "", "", "", "", err
		}
		return pbMsg.Vault, pbMsg.Path, pbMsg.PathHash, pbMsg.OldPath, pbMsg.OldPathHash, pbMsg.Context, nil
	case FolderSyncPageAck:
		var pbMsg v1.FolderSyncPageAckRequest
		if err = proto.Unmarshal(data, &pbMsg); err != nil {
			return "", "", "", "", "", "", err
		}
		return pbMsg.Vault, "", "", "", "", pbMsg.Context, nil
	case ResourceReceiveHeads:
		var meta struct {
			Vault   string `json:"vault"`
			Context string `json:"context"`
		}
		if err = json.Unmarshal(data, &meta); err != nil {
			return "", "", "", "", "", "", err
		}
		return meta.Vault, "", "", "", "", meta.Context, nil
	}

	return "", "", "", "", "", "", fmt.Errorf("unknown action: %s", action)
}

// ExtractClientOpID extracts the optional clientOpId from a JSON or Protobuf request
// payload (used by error/interceptor ACK paths that only carry routing metadata).
// Values exceeding maxClientOpIDBytes (128 bytes) are dropped to prevent echo amplification.
// ExtractClientOpID 从 JSON 或 Protobuf 请求载荷中提取可选的 clientOpId
// （用于仅携带路由元数据的错误/拦截 ACK 路径）；超过 128 字节的值将被丢弃以防回显放大。
func ExtractClientOpID(useProtobuf bool, action string, data []byte) string {
	id := extractRawClientOpID(useProtobuf, action, data)
	if len(id) > maxClientOpIDBytes {
		return ""
	}
	return id
}

func extractRawClientOpID(useProtobuf bool, action string, data []byte) string {
	if len(data) == 0 {
		return ""
	}
	if !useProtobuf {
		var meta struct {
			ClientOpID string `json:"clientOpId"`
		}
		if err := json.Unmarshal(data, &meta); err != nil {
			return ""
		}
		return meta.ClientOpID
	}
	switch action {
	case NoteReceiveModify, NoteReceiveCommit, SettingReceiveCommit, FolderReceiveCommit, FileReceiveCommit:
		var pbMsg v1.NoteModifyOrCreateRequest
		if err := proto.Unmarshal(data, &pbMsg); err == nil {
			return pbMsg.GetClientOpId()
		}
	case FileReceiveCommitDelete, FileReceiveCommitRename, FolderReceiveCommitDelete, FolderReceiveCommitRename, SettingReceiveCommitDelete, NoteReceiveCommitDelete, NoteReceiveCommitRename:
		var p v1.StructureCommitRequest
		if proto.Unmarshal(data, &p) == nil {
			return p.ClientOpId
		}
	case NoteReceiveDelete:
		var pbMsg v1.NoteDeleteRequest
		if err := proto.Unmarshal(data, &pbMsg); err == nil {
			return pbMsg.GetClientOpId()
		}
	case NoteReceiveRename:
		var pbMsg v1.NoteRenameRequest
		if err := proto.Unmarshal(data, &pbMsg); err == nil {
			return pbMsg.GetClientOpId()
		}
	case FileReceiveUploadCheck:
		var pbMsg v1.FileUploadCheckRequest
		if err := proto.Unmarshal(data, &pbMsg); err == nil {
			return pbMsg.GetClientOpId()
		}
	case FileReceiveDelete:
		var pbMsg v1.FileDeleteRequest
		if err := proto.Unmarshal(data, &pbMsg); err == nil {
			return pbMsg.GetClientOpId()
		}
	case FileReceiveRename:
		var pbMsg v1.FileRenameRequest
		if err := proto.Unmarshal(data, &pbMsg); err == nil {
			return pbMsg.GetClientOpId()
		}
	case SettingReceiveModify:
		var pbMsg v1.SettingModifyOrCreateRequest
		if err := proto.Unmarshal(data, &pbMsg); err == nil {
			return pbMsg.GetClientOpId()
		}
	case SettingReceiveDelete:
		var pbMsg v1.SettingDeleteRequest
		if err := proto.Unmarshal(data, &pbMsg); err == nil {
			return pbMsg.GetClientOpId()
		}
	case FolderReceiveModify:
		var pbMsg v1.FolderCreateRequest
		if err := proto.Unmarshal(data, &pbMsg); err == nil {
			return pbMsg.GetClientOpId()
		}
	case FolderReceiveDelete:
		var pbMsg v1.FolderDeleteRequest
		if err := proto.Unmarshal(data, &pbMsg); err == nil {
			return pbMsg.GetClientOpId()
		}
	case FolderReceiveRename:
		var pbMsg v1.FolderRenameRequest
		if err := proto.Unmarshal(data, &pbMsg); err == nil {
			return pbMsg.GetClientOpId()
		}
	}
	return ""
}

// DeReceiveProtobufToDTO maps protobuf message data to target DTO object
// DeReceiveProtobufToDTO 将接收到的 Protobuf 消息数据映射到目标 DTO 对象
func DeReceiveProtobufToDTO(action WebSocketReceiveAction, data []byte, obj any) (bool, error) {
	switch action {
	// "ClientInfo"
	case ClientReceiveInfo:
		var pbMsg v1.ClientInfoMessage
		if err := proto.Unmarshal(data, &pbMsg); err != nil {
			return false, err
		}
		if dest, ok := obj.(*pkgapp.ClientInfoMessage); ok {
			dest.Name = pbMsg.Name
			dest.Version = pbMsg.Version
			dest.Type = pbMsg.Type
			dest.IsDesktop = pbMsg.IsDesktop
			dest.IsMobile = pbMsg.IsMobile
			dest.IsPhone = pbMsg.IsPhone
			dest.IsTablet = pbMsg.IsTablet
			dest.IsMacOS = pbMsg.IsMacOS
			dest.IsWin = pbMsg.IsWin
			dest.IsLinux = pbMsg.IsLinux
			dest.OfflineSyncStrategy = pbMsg.OfflineSyncStrategy
			dest.Protobuf = pbMsg.Protobuf
			return true, nil
		}
		return false, fmt.Errorf("unexpected target type %T for action %s", obj, action)

	// 1. Note Messages
	// "NoteSync"
	case NoteReceiveSync:
		var pbMsg v1.NoteSyncRequest
		if err := proto.Unmarshal(data, &pbMsg); err != nil {
			return false, err
		}
		if dest, ok := obj.(*dto.NoteSyncRequest); ok {
			dest.Direction = pbMsg.Direction
			dest.Context = pbMsg.Context
			dest.Vault = pbMsg.Vault
			dest.LastTime = pbMsg.LastTime
			dest.BatchIndex = int(pbMsg.BatchIndex)
			dest.TotalBatches = int(pbMsg.TotalBatches)
			dest.Notes = make([]dto.NoteSyncCheckRequest, len(pbMsg.Notes))
			for i, v := range pbMsg.Notes {
				dest.Notes[i] = dto.NoteSyncCheckRequest{
					Path:        v.Path,
					PathHash:    v.PathHash,
					ContentHash: v.ContentHash,
					Mtime:       v.Mtime,
					Ctime:       v.Ctime,
				}
			}
			dest.DelNotes = make([]dto.NoteSyncDelNote, len(pbMsg.DelNotes))
			for i, v := range pbMsg.DelNotes {
				dest.DelNotes[i] = dto.NoteSyncDelNote{
					Path:     v.Path,
					PathHash: v.PathHash,
				}
			}
			dest.MissingNotes = make([]dto.NoteSyncDelNote, len(pbMsg.MissingNotes))
			for i, v := range pbMsg.MissingNotes {
				dest.MissingNotes[i] = dto.NoteSyncDelNote{
					Path:     v.Path,
					PathHash: v.PathHash,
				}
			}
			return true, nil
		}
		return false, fmt.Errorf("unexpected target type %T for action %s", obj, action)
	// "NoteModify"
	case NoteReceiveModify, NoteReceiveCommit, SettingReceiveCommit, FolderReceiveCommit, FileReceiveCommit:
		var pbMsg v1.NoteModifyOrCreateRequest
		if err := proto.Unmarshal(data, &pbMsg); err != nil {
			return false, err
		}
		if dest, ok := obj.(*dto.NoteModifyOrCreateRequest); ok {
			dest.Vault = pbMsg.Vault
			dest.Path = pbMsg.Path
			dest.PathHash = pbMsg.PathHash
			dest.BaseHash = pbMsg.BaseHash
			dest.BaseHashMissing = pbMsg.BaseHashMissing
			dest.Content = pbMsg.Content
			dest.ContentHash = pbMsg.ContentHash
			dest.Ctime = pbMsg.Ctime
			dest.Mtime = pbMsg.Mtime
			dest.CreateOnly = pbMsg.CreateOnly
			dest.Context = pbMsg.Context
			dest.ClientOpID = pbMsg.ClientOpId
			dest.IsConflictResolved = pbMsg.IsConflictResolved
			return true, nil
		}
		return false, fmt.Errorf("unexpected target type %T for action %s", obj, action)
	// "NoteCheck"
	case NoteReceiveCheck:
		var pbMsg v1.NoteUpdateCheckRequest
		if err := proto.Unmarshal(data, &pbMsg); err != nil {
			return false, err
		}
		if dest, ok := obj.(*dto.NoteUpdateCheckRequest); ok {
			dest.Vault = pbMsg.Vault
			dest.Path = pbMsg.Path
			dest.PathHash = pbMsg.PathHash
			dest.ContentHash = pbMsg.ContentHash
			dest.Ctime = pbMsg.Ctime
			dest.Mtime = pbMsg.Mtime
			return true, nil
		}
		return false, fmt.Errorf("unexpected target type %T for action %s", obj, action)
	// "NoteDelete"
	case FileReceiveCommitDelete, FileReceiveCommitRename, FolderReceiveCommitDelete, FolderReceiveCommitRename, SettingReceiveCommitDelete, NoteReceiveCommitDelete, NoteReceiveCommitRename:
		var p v1.StructureCommitRequest
		if err := proto.Unmarshal(data, &p); err != nil {
			return false, err
		}
		dest, ok := obj.(*dto.StructureCommitRequest)
		if !ok {
			return false, fmt.Errorf("invalid structure request type %T", obj)
		}
		*dest = dto.StructureCommitRequest{Vault: p.Vault, Path: p.Path, OldPath: p.OldPath, BaseHash: p.BaseHash, TargetBaseHash: p.TargetBaseHash, ClientOpID: p.ClientOpId, Context: p.Context}
		return true, nil
	case NoteReceiveDelete:
		var pbMsg v1.NoteDeleteRequest
		if err := proto.Unmarshal(data, &pbMsg); err != nil {
			return false, err
		}
		if dest, ok := obj.(*dto.NoteDeleteRequest); ok {
			dest.Vault = pbMsg.Vault
			dest.Path = pbMsg.Path
			dest.PathHash = pbMsg.PathHash
			dest.Context = pbMsg.Context
			dest.ClientOpID = pbMsg.ClientOpId
			return true, nil
		}
		return false, fmt.Errorf("unexpected target type %T for action %s", obj, action)
	// "NoteRename"
	case NoteReceiveRename:
		var pbMsg v1.NoteRenameRequest
		if err := proto.Unmarshal(data, &pbMsg); err != nil {
			return false, err
		}
		if dest, ok := obj.(*dto.NoteRenameRequest); ok {
			dest.Vault = pbMsg.Vault
			dest.Path = pbMsg.Path
			dest.PathHash = pbMsg.PathHash
			dest.OldPath = pbMsg.OldPath
			dest.OldPathHash = pbMsg.OldPathHash
			dest.Context = pbMsg.Context
			dest.ClientOpID = pbMsg.ClientOpId
			return true, nil
		}
		return false, fmt.Errorf("unexpected target type %T for action %s", obj, action)
	// "NoteRePush"
	case NoteReceiveRePush:
		var pbMsg v1.NoteGetRequest
		if err := proto.Unmarshal(data, &pbMsg); err != nil {
			return false, err
		}
		if dest, ok := obj.(*dto.NoteGetRequest); ok {
			dest.Vault = pbMsg.Vault
			dest.Path = pbMsg.Path
			dest.PathHash = pbMsg.PathHash
			dest.IsRecycle = pbMsg.IsRecycle
			return true, nil
		}
		return false, fmt.Errorf("unexpected target type %T for action %s", obj, action)

	// 2. File Messages
	// "FileSync"
	case FileReceiveSync:
		var pbMsg v1.FileSyncRequest
		if err := proto.Unmarshal(data, &pbMsg); err != nil {
			return false, err
		}
		if dest, ok := obj.(*dto.FileSyncRequest); ok {
			dest.Direction = pbMsg.Direction
			dest.Context = pbMsg.Context
			dest.Vault = pbMsg.Vault
			dest.LastTime = pbMsg.LastTime
			dest.BatchIndex = int(pbMsg.BatchIndex)
			dest.TotalBatches = int(pbMsg.TotalBatches)
			dest.Files = make([]dto.FileSyncCheckRequest, len(pbMsg.Files))
			for i, v := range pbMsg.Files {
				dest.Files[i] = dto.FileSyncCheckRequest{
					Path:        v.Path,
					PathHash:    v.PathHash,
					ContentHash: v.ContentHash,
					Size:        v.Size,
					Mtime:       v.Mtime,
					Ctime:       v.Ctime,
				}
			}
			dest.DelFiles = make([]dto.FileSyncDelFile, len(pbMsg.DelFiles))
			for i, v := range pbMsg.DelFiles {
				dest.DelFiles[i] = dto.FileSyncDelFile{
					Path:     v.Path,
					PathHash: v.PathHash,
				}
			}
			dest.MissingFiles = make([]dto.FileSyncDelFile, len(pbMsg.MissingFiles))
			for i, v := range pbMsg.MissingFiles {
				dest.MissingFiles[i] = dto.FileSyncDelFile{
					Path:     v.Path,
					PathHash: v.PathHash,
				}
			}
			return true, nil
		}
		return false, fmt.Errorf("unexpected target type %T for action %s", obj, action)
	// "FileUploadCheck"
	case FileReceiveUploadCheck:
		var pbMsg v1.FileUploadCheckRequest
		if err := proto.Unmarshal(data, &pbMsg); err != nil {
			return false, err
		}
		if dest, ok := obj.(*dto.FileUpdateCheckRequest); ok {
			dest.Vault = pbMsg.Vault
			dest.Path = pbMsg.Path
			dest.PathHash = pbMsg.PathHash
			dest.ContentHash = pbMsg.ContentHash
			dest.Size = pbMsg.Size
			dest.Ctime = pbMsg.Ctime
			dest.Mtime = pbMsg.Mtime
			dest.Context = pbMsg.Context
			dest.ClientOpID = pbMsg.ClientOpId
			return true, nil
		}
		return false, fmt.Errorf("unexpected target type %T for action %s", obj, action)
	// "FileDelete"
	case FileReceiveDelete:
		var pbMsg v1.FileDeleteRequest
		if err := proto.Unmarshal(data, &pbMsg); err != nil {
			return false, err
		}
		if dest, ok := obj.(*dto.FileDeleteRequest); ok {
			dest.Vault = pbMsg.Vault
			dest.Path = pbMsg.Path
			dest.PathHash = pbMsg.PathHash
			dest.Context = pbMsg.Context
			dest.ClientOpID = pbMsg.ClientOpId
			return true, nil
		}
		return false, fmt.Errorf("unexpected target type %T for action %s", obj, action)
	// "FileRename"
	case FileReceiveRename:
		var pbMsg v1.FileRenameRequest
		if err := proto.Unmarshal(data, &pbMsg); err != nil {
			return false, err
		}
		if dest, ok := obj.(*dto.FileRenameRequest); ok {
			dest.Vault = pbMsg.Vault
			dest.Path = pbMsg.Path
			dest.PathHash = pbMsg.PathHash
			dest.OldPath = pbMsg.OldPath
			dest.OldPathHash = pbMsg.OldPathHash
			dest.Context = pbMsg.Context
			dest.ClientOpID = pbMsg.ClientOpId
			return true, nil
		}
		return false, fmt.Errorf("unexpected target type %T for action %s", obj, action)
	// "FileChunkDownload"
	case FileReceiveChunkDownload:
		var pbMsg v1.FileChunkDownloadRequest
		if err := proto.Unmarshal(data, &pbMsg); err != nil {
			return false, err
		}
		if dest, ok := obj.(*dto.FileGetRequest); ok {
			dest.Vault = pbMsg.Vault
			dest.Path = pbMsg.Path
			dest.PathHash = pbMsg.PathHash
			dest.Context = pbMsg.Context
			return true, nil
		}
		return false, fmt.Errorf("unexpected target type %T for action %s", obj, action)
	// "FileRePush"
	case FileReceiveRePush:
		var pbMsg v1.FileGetRequest
		if err := proto.Unmarshal(data, &pbMsg); err != nil {
			return false, err
		}
		if dest, ok := obj.(*dto.FileGetRequest); ok {
			dest.Vault = pbMsg.Vault
			dest.Path = pbMsg.Path
			dest.PathHash = pbMsg.PathHash
			dest.Context = pbMsg.Context
			return true, nil
		}
		return false, fmt.Errorf("unexpected target type %T for action %s", obj, action)

	// 3. Setting Messages
	// "SettingSync"
	case SettingReceiveSync:
		var pbMsg v1.SettingSyncRequest
		if err := proto.Unmarshal(data, &pbMsg); err != nil {
			return false, err
		}
		if dest, ok := obj.(*dto.SettingSyncRequest); ok {
			dest.Context = pbMsg.Context
			dest.Vault = pbMsg.Vault
			dest.LastTime = pbMsg.LastTime
			dest.BatchIndex = int(pbMsg.BatchIndex)
			dest.TotalBatches = int(pbMsg.TotalBatches)
			dest.Settings = make([]dto.SettingSyncCheckRequest, len(pbMsg.Settings))
			for i, v := range pbMsg.Settings {
				dest.Settings[i] = dto.SettingSyncCheckRequest{
					Path:        v.Path,
					PathHash:    v.PathHash,
					ContentHash: v.ContentHash,
					Mtime:       v.Mtime,
				}
			}
			dest.DelSettings = make([]dto.SettingSyncDelSetting, len(pbMsg.DelSettings))
			for i, v := range pbMsg.DelSettings {
				dest.DelSettings[i] = dto.SettingSyncDelSetting{
					Path:     v.Path,
					PathHash: v.PathHash,
				}
			}
			dest.MissingSettings = make([]dto.SettingSyncDelSetting, len(pbMsg.MissingSettings))
			for i, v := range pbMsg.MissingSettings {
				dest.MissingSettings[i] = dto.SettingSyncDelSetting{
					Path:     v.Path,
					PathHash: v.PathHash,
				}
			}
			return true, nil
		}
		return false, fmt.Errorf("unexpected target type %T for action %s", obj, action)
	// "SettingModify"
	case SettingReceiveModify:
		var pbMsg v1.SettingModifyOrCreateRequest
		if err := proto.Unmarshal(data, &pbMsg); err != nil {
			return false, err
		}
		if dest, ok := obj.(*dto.SettingModifyOrCreateRequest); ok {
			dest.Vault = pbMsg.Vault
			dest.Path = pbMsg.Path
			dest.PathHash = pbMsg.PathHash
			dest.Content = pbMsg.Content
			dest.ContentHash = pbMsg.ContentHash
			dest.Ctime = pbMsg.Ctime
			dest.Mtime = pbMsg.Mtime
			dest.Context = pbMsg.Context
			dest.ClientOpID = pbMsg.ClientOpId
			return true, nil
		}
		return false, fmt.Errorf("unexpected target type %T for action %s", obj, action)
	// "SettingCheck"
	case SettingReceiveCheck:
		var pbMsg v1.SettingUpdateCheckRequest
		if err := proto.Unmarshal(data, &pbMsg); err != nil {
			return false, err
		}
		if dest, ok := obj.(*dto.SettingUpdateCheckRequest); ok {
			dest.Vault = pbMsg.Vault
			dest.Path = pbMsg.Path
			dest.PathHash = pbMsg.PathHash
			dest.ContentHash = pbMsg.ContentHash
			dest.Ctime = pbMsg.Ctime
			dest.Mtime = pbMsg.Mtime
			return true, nil
		}
		return false, fmt.Errorf("unexpected target type %T for action %s", obj, action)
	// "SettingDelete"
	case SettingReceiveDelete:
		var pbMsg v1.SettingDeleteRequest
		if err := proto.Unmarshal(data, &pbMsg); err != nil {
			return false, err
		}
		if dest, ok := obj.(*dto.SettingDeleteRequest); ok {
			dest.Vault = pbMsg.Vault
			dest.Path = pbMsg.Path
			dest.PathHash = pbMsg.PathHash
			dest.Context = pbMsg.Context
			dest.ClientOpID = pbMsg.ClientOpId
			return true, nil
		}
		return false, fmt.Errorf("unexpected target type %T for action %s", obj, action)
	// "SettingClear"
	case SettingReceiveClear:
		var pbMsg v1.SettingClearRequest
		if err := proto.Unmarshal(data, &pbMsg); err != nil {
			return false, err
		}
		if dest, ok := obj.(*dto.SettingClearRequest); ok {
			dest.Vault = pbMsg.Vault
			return true, nil
		}
		return false, fmt.Errorf("unexpected target type %T for action %s", obj, action)
	// "SettingRePush"
	case SettingReceiveRePush:
		var pbMsg v1.SettingGetRequest
		if err := proto.Unmarshal(data, &pbMsg); err != nil {
			return false, err
		}
		if dest, ok := obj.(*dto.SettingGetRequest); ok {
			dest.Vault = pbMsg.Vault
			dest.Path = pbMsg.Path
			dest.PathHash = pbMsg.PathHash
			return true, nil
		}
		return false, fmt.Errorf("unexpected target type %T for action %s", obj, action)
	// "FolderSync"
	case FolderReceiveSync:
		var pbMsg v1.FolderSyncRequest
		if err := proto.Unmarshal(data, &pbMsg); err != nil {
			return false, err
		}
		if dest, ok := obj.(*dto.FolderSyncRequest); ok {
			dest.Direction = pbMsg.Direction
			dest.Context = pbMsg.Context
			dest.Vault = pbMsg.Vault
			dest.LastTime = pbMsg.LastTime
			dest.BatchIndex = int(pbMsg.BatchIndex)
			dest.TotalBatches = int(pbMsg.TotalBatches)
			dest.Folders = make([]dto.FolderSyncCheckRequest, len(pbMsg.Folders))
			for i, f := range pbMsg.Folders {
				dest.Folders[i] = dto.FolderSyncCheckRequest{
					Path:     f.Path,
					PathHash: f.PathHash,
					Mtime:    f.Mtime,
				}
			}
			dest.DelFolders = make([]dto.FolderSyncDelFolder, len(pbMsg.DelFolders))
			for i, f := range pbMsg.DelFolders {
				dest.DelFolders[i] = dto.FolderSyncDelFolder{
					Path:     f.Path,
					PathHash: f.PathHash,
				}
			}
			dest.MissingFolders = make([]dto.FolderSyncDelFolder, len(pbMsg.MissingFolders))
			for i, f := range pbMsg.MissingFolders {
				dest.MissingFolders[i] = dto.FolderSyncDelFolder{
					Path:     f.Path,
					PathHash: f.PathHash,
				}
			}
			return true, nil
		}
		return false, fmt.Errorf("unexpected target type %T for action %s", obj, action)
	// "FolderModify"
	case FolderReceiveModify:
		var pbMsg v1.FolderCreateRequest
		if err := proto.Unmarshal(data, &pbMsg); err != nil {
			return false, err
		}
		if dest, ok := obj.(*dto.FolderCreateRequest); ok {
			dest.Vault = pbMsg.Vault
			dest.Path = pbMsg.Path
			dest.PathHash = pbMsg.PathHash
			dest.Context = pbMsg.Context
			dest.ClientOpID = pbMsg.ClientOpId
			return true, nil
		}
		return false, fmt.Errorf("unexpected target type %T for action %s", obj, action)
	// "FolderDelete"
	case FolderReceiveDelete:
		var pbMsg v1.FolderDeleteRequest
		if err := proto.Unmarshal(data, &pbMsg); err != nil {
			return false, err
		}
		if dest, ok := obj.(*dto.FolderDeleteRequest); ok {
			dest.Vault = pbMsg.Vault
			dest.Path = pbMsg.Path
			dest.PathHash = pbMsg.PathHash
			dest.Context = pbMsg.Context
			dest.ClientOpID = pbMsg.ClientOpId
			return true, nil
		}
		return false, fmt.Errorf("unexpected target type %T for action %s", obj, action)
	// "FolderRename"
	case FolderReceiveRename:
		var pbMsg v1.FolderRenameRequest
		if err := proto.Unmarshal(data, &pbMsg); err != nil {
			return false, err
		}
		if dest, ok := obj.(*dto.FolderRenameRequest); ok {
			dest.Vault = pbMsg.Vault
			dest.Path = pbMsg.Path
			dest.PathHash = pbMsg.PathHash
			dest.OldPath = pbMsg.OldPath
			dest.OldPathHash = pbMsg.OldPathHash
			dest.Context = pbMsg.Context
			dest.ClientOpID = pbMsg.ClientOpId
			return true, nil
		}
		return false, fmt.Errorf("unexpected target type %T for action %s", obj, action)
	case NoteSyncPageAck:
		var pbMsg v1.NoteSyncPageAckRequest
		if err := proto.Unmarshal(data, &pbMsg); err != nil {
			return false, err
		}
		if dest, ok := obj.(*dto.SyncPageAckRequest); ok {
			dest.Context = pbMsg.Context
			dest.Vault = pbMsg.Vault
			dest.PageIndex = int(pbMsg.PageIndex)
			return true, nil
		}
		return false, fmt.Errorf("unexpected target type %T for action %s", obj, action)
	case FileSyncPageAck:
		var pbMsg v1.FileSyncPageAckRequest
		if err := proto.Unmarshal(data, &pbMsg); err != nil {
			return false, err
		}
		if dest, ok := obj.(*dto.SyncPageAckRequest); ok {
			dest.Context = pbMsg.Context
			dest.Vault = pbMsg.Vault
			dest.PageIndex = int(pbMsg.PageIndex)
			return true, nil
		}
		return false, fmt.Errorf("unexpected target type %T for action %s", obj, action)
	case SettingSyncPageAck:
		var pbMsg v1.SettingSyncPageAckRequest
		if err := proto.Unmarshal(data, &pbMsg); err != nil {
			return false, err
		}
		if dest, ok := obj.(*dto.SyncPageAckRequest); ok {
			dest.Context = pbMsg.Context
			dest.Vault = pbMsg.Vault
			dest.PageIndex = int(pbMsg.PageIndex)
			return true, nil
		}
		return false, fmt.Errorf("unexpected target type %T for action %s", obj, action)
	case FolderSyncPageAck:
		var pbMsg v1.FolderSyncPageAckRequest
		if err := proto.Unmarshal(data, &pbMsg); err != nil {
			return false, err
		}
		if dest, ok := obj.(*dto.SyncPageAckRequest); ok {
			dest.Context = pbMsg.Context
			dest.Vault = pbMsg.Vault
			dest.PageIndex = int(pbMsg.PageIndex)
			return true, nil
		}
		return false, fmt.Errorf("unexpected target type %T for action %s", obj, action)
	case ResourceReceiveHeads:
		// JSON-encoded payload inside both text and protobuf envelopes; fall back to JSON unmarshal.
		return false, nil
	}
	return false, fmt.Errorf("unknown action: %s", action)
}

// Error ACKs share the success schema's path (and optional clientOpId) fields. Generic errors
// and extra fields such as sessionID use the client's JSON fallback inside WSResponse.data.
// 错误 ACK 复用对应消息的 path（以及可选 clientOpId）字段。通用错误及额外字段通过客户端支持的 JSON 编码传递。
func encodeErrorMetadata(action WebSocketSendAction, data map[string]string) ([]byte, error) {
	path := sanitizeUTF8(data["path"])
	clientOpID := sanitizeUTF8(data["clientOpId"])
	// Only encode as a typed ACK when the metadata contains path/clientOpId alone.
	// 仅当元数据只包含 path/clientOpId 时编码为对应 ACK 消息。
	onlyPathOrOpID := true
	for k := range data {
		if k != "path" && k != "clientOpId" {
			onlyPathOrOpID = false
			break
		}
	}
	if onlyPathOrOpID && (path != "" || clientOpID != "") {
		switch action {
		case NoteModifyAck, NoteCommitAck:
			return proto.Marshal(&v1.NoteModifyAckMessage{Path: path, ClientOpId: clientOpID})
		case NoteDeleteAck, NoteCommitDeleteAck:
			return proto.Marshal(&v1.NoteDeleteAckMessage{Path: path, ClientOpId: clientOpID})
		case NoteRenameAck, NoteCommitRenameAck:
			return proto.Marshal(&v1.NoteRenameAckMessage{Path: path, ClientOpId: clientOpID})
		case FileUploadAck, FileCommitAck:
			return proto.Marshal(&v1.FileUploadAckMessage{Path: path, ClientOpId: clientOpID})
		case FileDeleteAck, FileCommitDeleteAck:
			return proto.Marshal(&v1.FileDeleteAckMessage{Path: path, ClientOpId: clientOpID})
		case FileRenameAck, FileCommitRenameAck:
			return proto.Marshal(&v1.FileRenameAckMessage{Path: path, ClientOpId: clientOpID})
		case FolderModifyAck, FolderCommitAck:
			return proto.Marshal(&v1.FolderModifyAckMessage{Path: path, ClientOpId: clientOpID})
		case FolderDeleteAck, FolderCommitDeleteAck:
			return proto.Marshal(&v1.FolderDeleteAckMessage{Path: path, ClientOpId: clientOpID})
		case FolderRenameAck, FolderCommitRenameAck:
			return proto.Marshal(&v1.FolderRenameAckMessage{Path: path, ClientOpId: clientOpID})
		case SettingModifyAck, SettingCommitAck:
			return proto.Marshal(&v1.SettingModifyAckMessage{Path: path, ClientOpId: clientOpID})
		case SettingDeleteAck, SettingCommitDeleteAck:
			return proto.Marshal(&v1.SettingDeleteAckMessage{Path: path, ClientOpId: clientOpID})
		}
	}
	return json.Marshal(data)
}

// EnSendDTOToProtobuf serializes the Res struct to Protobuf WSResponse and wraps it in WSMessage
// EnSendDTOToProtobuf 将要发送的 DTO 响应体序列化为 Protobuf 的 WSResponse 格式，并封装进 WSMessage 外壳中
func EnSendDTOToProtobuf(action WebSocketSendAction, res *pkgapp.Res) ([]byte, error) {
	var innerData []byte
	var err error

	vault := formatString(res.Vault)
	msgPath := formatString(res.Path)
	if msgPath == "" && res.Data != nil {
		msgPath = extractPathFromData(res.Data)
	}

	if res.Data != nil {
		if metadata, ok := res.Data.(map[string]string); ok && !res.Status {
			innerData, err = encodeErrorMetadata(action, metadata)
		} else if !res.Status && isStructuredErrorPayload(res.Data) {
			innerData, err = json.Marshal(res.Data)
		} else {
			innerData, err = enSendDataPayload(action, res.Data)
		}
		if err != nil {
			zap.L().Error("EnSendDTOToProtobuf: payload encode failed",
				zap.String("action", string(action)),
				zap.String("vault", vault),
				zap.String("path", msgPath),
				zap.Error(err))
			return nil, fmt.Errorf("protobuf payload encode failed (action=%s, vault=%s, path=%s): %w", action, vault, msgPath, err)
		}
	}

	var pageIndex int32
	if pi, ok := res.PageIndex.(int); ok {
		pageIndex = int32(pi)
	}

	wsResp := &v1.WSResponse{
		Code:      int32(res.Code),
		Status:    res.Status,
		Message:   formatString(res.Message),
		Data:      innerData,
		Details:   formatString(res.Details),
		Vault:     vault,
		Context:   formatString(res.Context),
		PageIndex: pageIndex,
	}

	wsRespBytes, err := proto.Marshal(wsResp)
	if err != nil {
		zap.L().Error("EnSendDTOToProtobuf: WSResponse marshal failed",
			zap.String("action", string(action)),
			zap.String("vault", vault),
			zap.String("path", msgPath),
			zap.Error(err))
		return nil, fmt.Errorf("protobuf WSResponse marshal failed (action=%s, vault=%s, path=%s): %w", action, vault, msgPath, err)
	}

	envelope := &v1.WSMessage{
		Type: sanitizeUTF8(string(action)),
		Data: wsRespBytes,
	}

	envelopeBytes, err := proto.Marshal(envelope)
	if err != nil {
		zap.L().Error("EnSendDTOToProtobuf: WSMessage marshal failed",
			zap.String("action", string(action)),
			zap.String("vault", vault),
			zap.String("path", msgPath),
			zap.Error(err))
		return nil, fmt.Errorf("protobuf WSMessage marshal failed (action=%s, vault=%s, path=%s): %w", action, vault, msgPath, err)
	}

	// Prepend "pb" prefix to the serialized protobuf packet
	// 为序列化后的 Protobuf 报文添加 "pb" 前缀
	result := make([]byte, 2+len(envelopeBytes))
	result[0] = 'p'
	result[1] = 'b'
	copy(result[2:], envelopeBytes)
	return result, nil
}

// enSendDataPayload serializes data payload by action type.
// For known Protobuf actions, both value and pointer DTO types are supported; a type mismatch
// returns an explicit error instead of silently marshaling JSON into a Protobuf bytes field (#436).
// All string fields are sanitized to valid UTF-8 to prevent proto3 marshal failures (#448).
func enSendDataPayload(action WebSocketSendAction, data any) ([]byte, error) {
	switch action {
	case NoteSyncPage:
		src, ok := asValueOrPtr[dto.SyncPageMessage](data)
		if !ok {
			return nil, payloadTypeMismatchErr(action, data)
		}
		pbMsg := &v1.NoteSyncPageMessage{
			PageIndex:  int32(src.PageIndex),
			PageSize:   int32(src.PageSize),
			TotalCount: int32(src.TotalCount),
			IsLast:     src.IsLast,
		}
		return proto.Marshal(pbMsg)
	case FileSyncPage:
		src, ok := asValueOrPtr[dto.SyncPageMessage](data)
		if !ok {
			return nil, payloadTypeMismatchErr(action, data)
		}
		pbMsg := &v1.FileSyncPageMessage{
			PageIndex:  int32(src.PageIndex),
			PageSize:   int32(src.PageSize),
			TotalCount: int32(src.TotalCount),
			IsLast:     src.IsLast,
		}
		return proto.Marshal(pbMsg)
	case SettingSyncPage:
		src, ok := asValueOrPtr[dto.SyncPageMessage](data)
		if !ok {
			return nil, payloadTypeMismatchErr(action, data)
		}
		pbMsg := &v1.SettingSyncPageMessage{
			PageIndex:  int32(src.PageIndex),
			PageSize:   int32(src.PageSize),
			TotalCount: int32(src.TotalCount),
			IsLast:     src.IsLast,
		}
		return proto.Marshal(pbMsg)
	case FolderSyncPage:
		src, ok := asValueOrPtr[dto.SyncPageMessage](data)
		if !ok {
			return nil, payloadTypeMismatchErr(action, data)
		}
		pbMsg := &v1.FolderSyncPageMessage{
			PageIndex:  int32(src.PageIndex),
			PageSize:   int32(src.PageSize),
			TotalCount: int32(src.TotalCount),
			IsLast:     src.IsLast,
		}
		return proto.Marshal(pbMsg)

	// "ClientInfo"
	case ClientInfo:
		src, ok := asValueOrPtr[pkgapp.CheckVersionInfo](data)
		if !ok {
			return nil, payloadTypeMismatchErr(action, data)
		}
		pbMsg := &v1.CheckVersionInfo{
			GithubAvailable:                  src.GithubAvailable,
			VersionIsNew:                     src.VersionIsNew,
			VersionNewName:                   sanitizeUTF8(src.VersionNewName),
			VersionNewLink:                   sanitizeUTF8(src.VersionNewLink),
			VersionNewChangelog:              sanitizeUTF8(src.VersionNewChangelog),
			VersionNewChangelogContent:       sanitizeUTF8(src.VersionNewChangelogContent),
			PluginVersionIsNew:               src.PluginVersionIsNew,
			PluginVersionNewName:             sanitizeUTF8(src.PluginVersionNewName),
			PluginVersionNewLink:             sanitizeUTF8(src.PluginVersionNewLink),
			PluginVersionNewChangelog:        sanitizeUTF8(src.PluginVersionNewChangelog),
			PluginVersionNewChangelogContent: sanitizeUTF8(src.PluginVersionNewChangelogContent),
			SyncUpChunkNum:                   int32(src.SyncUpChunkNum),
			SyncDownChunkNum:                 int32(src.SyncDownChunkNum),
			PipelineWindowUp:                 int32(src.PipelineWindowUp),
			PipelineWindowDown:               int32(src.PipelineWindowDown),
		}
		pbMsg.VersionHistory = make([]*v1.HistoricalVersion, len(src.VersionHistory))
		for i, v := range src.VersionHistory {
			pbMsg.VersionHistory[i] = &v1.HistoricalVersion{
				Version:          sanitizeUTF8(v.Version),
				ChangelogContent: sanitizeUTF8(v.ChangelogContent),
			}
		}
		pbMsg.PluginVersionHistory = make([]*v1.HistoricalVersion, len(src.PluginVersionHistory))
		for i, v := range src.PluginVersionHistory {
			pbMsg.PluginVersionHistory[i] = &v1.HistoricalVersion{
				Version:          sanitizeUTF8(v.Version),
				ChangelogContent: sanitizeUTF8(v.ChangelogContent),
			}
		}
		return proto.Marshal(pbMsg)

	// 1. Note responses
	case NoteSyncModify:
		src, ok := asValueOrPtr[dto.NoteSyncModifyMessage](data)
		if !ok {
			return nil, payloadTypeMismatchErr(action, data)
		}
		pbMsg := &v1.NoteSyncModifyMessage{
			Path:        sanitizeUTF8(src.Path),
			PathHash:    sanitizeUTF8(src.PathHash),
			Content:     sanitizeUTF8(src.Content),
			ContentHash: sanitizeUTF8(src.ContentHash),
			Ctime:       src.Ctime,
			Mtime:       src.Mtime,
			LastTime:    src.UpdatedTimestamp,
			Revision:    sanitizeUTF8(src.Revision),
		}
		return proto.Marshal(pbMsg)
	case NoteSyncDelete:
		src, ok := asValueOrPtr[dto.NoteSyncDeleteMessage](data)
		if !ok {
			return nil, payloadTypeMismatchErr(action, data)
		}
		pbMsg := &v1.NoteSyncDeleteMessage{
			Path:     sanitizeUTF8(src.Path),
			PathHash: sanitizeUTF8(src.PathHash),
			Ctime:    src.Ctime,
			Mtime:    src.Mtime,
			Size:     src.Size,
			LastTime: src.UpdatedTimestamp,
		}
		return proto.Marshal(pbMsg)
	case NoteSyncRename:
		if src, ok := asValueOrPtr[dto.NoteSyncRenameMessage](data); ok {
			pbMsg := &v1.NoteSyncRenameMessage{
				Path:        sanitizeUTF8(src.Path),
				PathHash:    sanitizeUTF8(src.PathHash),
				ContentHash: sanitizeUTF8(src.ContentHash),
				Ctime:       src.Ctime,
				Mtime:       src.Mtime,
				Size:        src.Size,
				OldPath:     sanitizeUTF8(src.OldPath),
				OldPathHash: sanitizeUTF8(src.OldPathHash),
				LastTime:    src.UpdatedTimestamp,
				Revision:    sanitizeUTF8(src.Revision),
			}
			return proto.Marshal(pbMsg)
		}
		if m, ok := data.(map[string]any); ok {
			pbMsg := &v1.NoteSyncRenameMessage{
				Path:        formatString(m["path"]),
				PathHash:    formatString(m["pathHash"]),
				OldPath:     formatString(m["oldPath"]),
				OldPathHash: formatString(m["oldPathHash"]),
				Revision:    formatString(m["revision"]),
			}
			return proto.Marshal(pbMsg)
		}
		return nil, payloadTypeMismatchErr(action, data)
	case NoteSyncMtime:
		src, ok := asValueOrPtr[dto.NoteSyncMtimeMessage](data)
		if !ok {
			return nil, payloadTypeMismatchErr(action, data)
		}
		pbMsg := &v1.NoteSyncMtimeMessage{
			Path:     sanitizeUTF8(src.Path),
			Ctime:    src.Ctime,
			Mtime:    src.Mtime,
			LastTime: src.UpdatedTimestamp,
			Revision: sanitizeUTF8(src.Revision),
		}
		return proto.Marshal(pbMsg)
	case NoteSyncEnd:
		src, ok := asValueOrPtr[dto.NoteSyncEndMessage](data)
		if !ok {
			return nil, payloadTypeMismatchErr(action, data)
		}
		pbMsg := &v1.NoteSyncEndMessage{
			LastTime:           src.LastTime,
			NeedUploadCount:    src.NeedUploadCount,
			NeedModifyCount:    src.NeedModifyCount,
			NeedSyncMtimeCount: src.NeedSyncMtimeCount,
			NeedDeleteCount:    src.NeedDeleteCount,
		}
		return proto.Marshal(pbMsg)
	case NoteSyncNeedPush:
		pbMsg := &v1.NoteSyncNeedPushMessage{}
		if src, ok := asValueOrPtr[dto.NoteSyncNeedPushMessage](data); ok {
			pbMsg.Path = sanitizeUTF8(src.Path)
			pbMsg.PathHash = sanitizeUTF8(src.PathHash)
			return proto.Marshal(pbMsg)
		}
		if srcMap, ok := data.(map[string]any); ok {
			pbMsg.Path = formatString(srcMap["path"])
			pbMsg.PathHash = formatString(srcMap["pathHash"])
			pbMsg.ServerContent = formatString(srcMap["serverContent"])
			pbMsg.BaseContent = formatString(srcMap["baseContent"])
			pbMsg.ServerHash = formatString(srcMap["serverHash"])
			return proto.Marshal(pbMsg)
		}
		return nil, payloadTypeMismatchErr(action, data)
	case NoteModifyAck, NoteCommitAck:
		src, ok := asValueOrPtr[dto.NoteModifyAckMessage](data)
		if !ok {
			return nil, payloadTypeMismatchErr(action, data)
		}
		pbMsg := &v1.NoteModifyAckMessage{
			LastTime:   src.LastTime,
			Path:       sanitizeUTF8(src.Path),
			PathHash:   sanitizeUTF8(src.PathHash),
			ClientOpId: sanitizeUTF8(src.ClientOpID),
			Revision:   sanitizeUTF8(src.Revision),
		}
		return proto.Marshal(pbMsg)
	case NoteRenameAck, NoteCommitRenameAck:
		src, ok := asValueOrPtr[dto.NoteRenameAckMessage](data)
		if !ok {
			return nil, payloadTypeMismatchErr(action, data)
		}
		pbMsg := &v1.NoteRenameAckMessage{
			LastTime:   src.LastTime,
			Path:       sanitizeUTF8(src.Path),
			PathHash:   sanitizeUTF8(src.PathHash),
			ClientOpId: sanitizeUTF8(src.ClientOpID),
			Revision:   sanitizeUTF8(src.Revision),
		}
		return proto.Marshal(pbMsg)
	case NoteDeleteAck, NoteCommitDeleteAck:
		src, ok := asValueOrPtr[dto.NoteDeleteAckMessage](data)
		if !ok {
			return nil, payloadTypeMismatchErr(action, data)
		}
		pbMsg := &v1.NoteDeleteAckMessage{
			LastTime:   src.LastTime,
			Path:       sanitizeUTF8(src.Path),
			PathHash:   sanitizeUTF8(src.PathHash),
			ClientOpId: sanitizeUTF8(src.ClientOpID),
			Revision:   sanitizeUTF8(src.Revision),
		}
		return proto.Marshal(pbMsg)

	// 2. File responses
	case FileSyncUpdate:
		src, ok := asValueOrPtr[dto.FileSyncModifyMessage](data)
		if !ok {
			return nil, payloadTypeMismatchErr(action, data)
		}
		pbMsg := &v1.FileSyncModifyMessage{
			Path:        sanitizeUTF8(src.Path),
			PathHash:    sanitizeUTF8(src.PathHash),
			ContentHash: sanitizeUTF8(src.ContentHash),
			Size:        src.Size,
			Ctime:       src.Ctime,
			Mtime:       src.Mtime,
			LastTime:    src.UpdatedTimestamp,
			Revision:    sanitizeUTF8(src.Revision),
		}
		return proto.Marshal(pbMsg)
	case FileSyncDelete:
		src, ok := asValueOrPtr[dto.FileSyncDeleteMessage](data)
		if !ok {
			return nil, payloadTypeMismatchErr(action, data)
		}
		pbMsg := &v1.FileSyncDeleteMessage{
			Path:     sanitizeUTF8(src.Path),
			PathHash: sanitizeUTF8(src.PathHash),
			Ctime:    src.Ctime,
			Mtime:    src.Mtime,
			Size:     src.Size,
			LastTime: src.UpdatedTimestamp,
		}
		return proto.Marshal(pbMsg)
	case FileSyncRename:
		if src, ok := asValueOrPtr[dto.FileSyncRenameMessage](data); ok {
			pbMsg := &v1.FileSyncRenameMessage{
				Path:        sanitizeUTF8(src.Path),
				PathHash:    sanitizeUTF8(src.PathHash),
				ContentHash: sanitizeUTF8(src.ContentHash),
				Ctime:       src.Ctime,
				Mtime:       src.Mtime,
				Size:        src.Size,
				LastTime:    src.UpdatedTimestamp,
				OldPath:     sanitizeUTF8(src.OldPath),
				OldPathHash: sanitizeUTF8(src.OldPathHash),
				Revision:    sanitizeUTF8(src.Revision),
			}
			return proto.Marshal(pbMsg)
		}
		if m, ok := data.(map[string]any); ok {
			pbMsg := &v1.FileSyncRenameMessage{
				Path:        formatString(m["path"]),
				PathHash:    formatString(m["pathHash"]),
				OldPath:     formatString(m["oldPath"]),
				OldPathHash: formatString(m["oldPathHash"]),
				Revision:    formatString(m["revision"]),
			}
			return proto.Marshal(pbMsg)
		}
		return nil, payloadTypeMismatchErr(action, data)
	case FileSyncMtime:
		src, ok := asValueOrPtr[dto.FileSyncMtimeMessage](data)
		if !ok {
			return nil, payloadTypeMismatchErr(action, data)
		}
		pbMsg := &v1.FileSyncMtimeMessage{
			Path:     sanitizeUTF8(src.Path),
			Ctime:    src.Ctime,
			Mtime:    src.Mtime,
			LastTime: src.UpdatedTimestamp,
			Revision: sanitizeUTF8(src.Revision),
		}
		return proto.Marshal(pbMsg)
	case FileSyncEnd:
		src, ok := asValueOrPtr[dto.FileSyncEndMessage](data)
		if !ok {
			return nil, payloadTypeMismatchErr(action, data)
		}
		pbMsg := &v1.FileSyncEndMessage{
			LastTime:           src.LastTime,
			NeedUploadCount:    src.NeedUploadCount,
			NeedModifyCount:    src.NeedModifyCount,
			NeedSyncMtimeCount: src.NeedSyncMtimeCount,
			NeedDeleteCount:    src.NeedDeleteCount,
		}
		return proto.Marshal(pbMsg)
	case FileUpload:
		src, ok := asValueOrPtr[dto.FileSyncUploadMessage](data)
		if !ok {
			return nil, payloadTypeMismatchErr(action, data)
		}
		pbMsg := &v1.FileSyncUploadMessage{
			Path:      sanitizeUTF8(src.Path),
			PathHash:  sanitizeUTF8(src.PathHash),
			SessionId: sanitizeUTF8(src.SessionID),
			ChunkSize: src.ChunkSize,
		}
		return proto.Marshal(pbMsg)
	case FileSyncChunkDownload:
		src, ok := asValueOrPtr[dto.FileSyncDownloadMessage](data)
		if !ok {
			return nil, payloadTypeMismatchErr(action, data)
		}
		pbMsg := &v1.FileSyncDownloadMessage{
			Path:        sanitizeUTF8(src.Path),
			ContentHash: sanitizeUTF8(src.ContentHash),
			Ctime:       src.Ctime,
			Mtime:       src.Mtime,
			SessionId:   sanitizeUTF8(src.SessionID),
			ChunkSize:   src.ChunkSize,
			TotalChunks: src.TotalChunks,
			Size:        src.Size,
		}
		return proto.Marshal(pbMsg)
	case FileRenameAck, FileCommitRenameAck:
		src, ok := asValueOrPtr[dto.FileRenameAckMessage](data)
		if !ok {
			return nil, payloadTypeMismatchErr(action, data)
		}
		pbMsg := &v1.FileRenameAckMessage{
			LastTime:   src.LastTime,
			Path:       sanitizeUTF8(src.Path),
			PathHash:   sanitizeUTF8(src.PathHash),
			ClientOpId: sanitizeUTF8(src.ClientOpID),
			Revision:   sanitizeUTF8(src.Revision),
		}
		return proto.Marshal(pbMsg)
	case FileUploadAck, FileCommitAck:
		src, ok := asValueOrPtr[dto.FileUploadAckMessage](data)
		if !ok {
			return nil, payloadTypeMismatchErr(action, data)
		}
		pbMsg := &v1.FileUploadAckMessage{
			LastTime:   src.LastTime,
			Path:       sanitizeUTF8(src.Path),
			PathHash:   sanitizeUTF8(src.PathHash),
			ClientOpId: sanitizeUTF8(src.ClientOpID),
			Revision:   sanitizeUTF8(src.Revision),
		}
		return proto.Marshal(pbMsg)
	case FileDeleteAck, FileCommitDeleteAck:
		src, ok := asValueOrPtr[dto.FileDeleteAckMessage](data)
		if !ok {
			return nil, payloadTypeMismatchErr(action, data)
		}
		pbMsg := &v1.FileDeleteAckMessage{
			LastTime:   src.LastTime,
			Path:       sanitizeUTF8(src.Path),
			PathHash:   sanitizeUTF8(src.PathHash),
			ClientOpId: sanitizeUTF8(src.ClientOpID),
			Revision:   sanitizeUTF8(src.Revision),
		}
		return proto.Marshal(pbMsg)

	// 3. Setting responses
	case SettingSyncModify:
		src, ok := asValueOrPtr[dto.SettingSyncModifyMessage](data)
		if !ok {
			return nil, payloadTypeMismatchErr(action, data)
		}
		pbMsg := &v1.SettingSyncModifyMessage{
			Vault:       sanitizeUTF8(src.Vault),
			Path:        sanitizeUTF8(src.Path),
			PathHash:    sanitizeUTF8(src.PathHash),
			Content:     sanitizeUTF8(src.Content),
			ContentHash: sanitizeUTF8(src.ContentHash),
			Ctime:       src.Ctime,
			Mtime:       src.Mtime,
			LastTime:    src.UpdatedTimestamp,
			Revision:    sanitizeUTF8(src.Revision),
		}
		return proto.Marshal(pbMsg)
	case SettingSyncDelete:
		src, ok := asValueOrPtr[dto.SettingSyncDeleteMessage](data)
		if !ok {
			return nil, payloadTypeMismatchErr(action, data)
		}
		pbMsg := &v1.SettingSyncDeleteMessage{
			Path:     sanitizeUTF8(src.Path),
			PathHash: sanitizeUTF8(src.PathHash),
			Ctime:    src.Ctime,
			Mtime:    src.Mtime,
			LastTime: src.UpdatedTimestamp,
		}
		return proto.Marshal(pbMsg)
	case SettingSyncMtime:
		src, ok := asValueOrPtr[dto.SettingSyncMtimeMessage](data)
		if !ok {
			return nil, payloadTypeMismatchErr(action, data)
		}
		pbMsg := &v1.SettingSyncMtimeMessage{
			Path:     sanitizeUTF8(src.Path),
			Ctime:    src.Ctime,
			Mtime:    src.Mtime,
			LastTime: src.UpdatedTimestamp,
			Revision: sanitizeUTF8(src.Revision),
		}
		return proto.Marshal(pbMsg)
	case SettingSyncEnd:
		src, ok := asValueOrPtr[dto.SettingSyncEndMessage](data)
		if !ok {
			return nil, payloadTypeMismatchErr(action, data)
		}
		pbMsg := &v1.SettingSyncEndMessage{
			LastTime:           src.LastTime,
			NeedUploadCount:    src.NeedUploadCount,
			NeedModifyCount:    src.NeedModifyCount,
			NeedSyncMtimeCount: src.NeedSyncMtimeCount,
			NeedDeleteCount:    src.NeedDeleteCount,
		}
		return proto.Marshal(pbMsg)
	case SettingSyncNeedUpload:
		src, ok := asValueOrPtr[dto.SettingSyncNeedUploadMessage](data)
		if !ok {
			return nil, payloadTypeMismatchErr(action, data)
		}
		pbMsg := &v1.SettingSyncNeedUploadMessage{
			Path: sanitizeUTF8(src.Path),
		}
		return proto.Marshal(pbMsg)
	case SettingSyncClear:
		return []byte{}, nil
	case SettingModifyAck, SettingCommitAck:
		src, ok := asValueOrPtr[dto.SettingModifyAckMessage](data)
		if !ok {
			return nil, payloadTypeMismatchErr(action, data)
		}
		pbMsg := &v1.SettingModifyAckMessage{
			LastTime:   src.LastTime,
			Path:       sanitizeUTF8(src.Path),
			PathHash:   sanitizeUTF8(src.PathHash),
			ClientOpId: sanitizeUTF8(src.ClientOpID),
			Revision:   sanitizeUTF8(src.Revision),
		}
		return proto.Marshal(pbMsg)
	case SettingDeleteAck, SettingCommitDeleteAck:
		src, ok := asValueOrPtr[dto.SettingDeleteAckMessage](data)
		if !ok {
			return nil, payloadTypeMismatchErr(action, data)
		}
		pbMsg := &v1.SettingDeleteAckMessage{
			LastTime:   src.LastTime,
			Path:       sanitizeUTF8(src.Path),
			PathHash:   sanitizeUTF8(src.PathHash),
			ClientOpId: sanitizeUTF8(src.ClientOpID),
			Revision:   sanitizeUTF8(src.Revision),
		}
		return proto.Marshal(pbMsg)

	// 4. Folder responses
	case FolderSyncModify:
		src, ok := asValueOrPtr[dto.FolderSyncModifyMessage](data)
		if !ok {
			return nil, payloadTypeMismatchErr(action, data)
		}
		pbMsg := &v1.FolderSyncModifyMessage{
			Path:     sanitizeUTF8(src.Path),
			PathHash: sanitizeUTF8(src.PathHash),
			Ctime:    src.Ctime,
			Mtime:    src.Mtime,
			LastTime: src.UpdatedTimestamp,
			Revision: sanitizeUTF8(src.Revision),
		}
		return proto.Marshal(pbMsg)
	case FolderSyncDelete:
		src, ok := asValueOrPtr[dto.FolderSyncDeleteMessage](data)
		if !ok {
			return nil, payloadTypeMismatchErr(action, data)
		}
		pbMsg := &v1.FolderSyncDeleteMessage{
			Path:     sanitizeUTF8(src.Path),
			PathHash: sanitizeUTF8(src.PathHash),
			Ctime:    src.Ctime,
			Mtime:    src.Mtime,
			LastTime: src.UpdatedTimestamp,
		}
		return proto.Marshal(pbMsg)
	case FolderSyncRename:
		if src, ok := asValueOrPtr[dto.FolderSyncRenameMessage](data); ok {
			pbMsg := &v1.FolderSyncRenameMessage{
				Path:        sanitizeUTF8(src.Path),
				PathHash:    sanitizeUTF8(src.PathHash),
				Ctime:       src.Ctime,
				Mtime:       src.Mtime,
				OldPath:     sanitizeUTF8(src.OldPath),
				OldPathHash: sanitizeUTF8(src.OldPathHash),
				LastTime:    src.UpdatedTimestamp,
				Revision:    sanitizeUTF8(src.Revision),
			}
			return proto.Marshal(pbMsg)
		}
		if m, ok := data.(map[string]any); ok {
			pbMsg := &v1.FolderSyncRenameMessage{
				Path:        formatString(m["path"]),
				PathHash:    formatString(m["pathHash"]),
				OldPath:     formatString(m["oldPath"]),
				OldPathHash: formatString(m["oldPathHash"]),
				Revision:    formatString(m["revision"]),
			}
			return proto.Marshal(pbMsg)
		}
		return nil, payloadTypeMismatchErr(action, data)
	case FolderSyncEnd:
		src, ok := asValueOrPtr[dto.FolderSyncEndMessage](data)
		if !ok {
			return nil, payloadTypeMismatchErr(action, data)
		}
		pbMsg := &v1.FolderSyncEndMessage{
			LastTime:        src.LastTime,
			NeedModifyCount: src.NeedModifyCount,
			NeedDeleteCount: src.NeedDeleteCount,
		}
		return proto.Marshal(pbMsg)
	case FolderModifyAck, FolderCommitAck:
		src, ok := asValueOrPtr[dto.FolderModifyAckMessage](data)
		if !ok {
			return nil, payloadTypeMismatchErr(action, data)
		}
		pbMsg := &v1.FolderModifyAckMessage{
			LastTime:   src.LastTime,
			Path:       sanitizeUTF8(src.Path),
			PathHash:   sanitizeUTF8(src.PathHash),
			ClientOpId: sanitizeUTF8(src.ClientOpID),
			Revision:   sanitizeUTF8(src.Revision),
		}
		return proto.Marshal(pbMsg)
	case FolderDeleteAck, FolderCommitDeleteAck:
		src, ok := asValueOrPtr[dto.FolderDeleteAckMessage](data)
		if !ok {
			return nil, payloadTypeMismatchErr(action, data)
		}
		pbMsg := &v1.FolderDeleteAckMessage{
			LastTime:   src.LastTime,
			Path:       sanitizeUTF8(src.Path),
			PathHash:   sanitizeUTF8(src.PathHash),
			ClientOpId: sanitizeUTF8(src.ClientOpID),
			Revision:   sanitizeUTF8(src.Revision),
		}
		return proto.Marshal(pbMsg)
	case FolderRenameAck, FolderCommitRenameAck:
		src, ok := asValueOrPtr[dto.FolderRenameAckMessage](data)
		if !ok {
			return nil, payloadTypeMismatchErr(action, data)
		}
		pbMsg := &v1.FolderRenameAckMessage{
			LastTime:   src.LastTime,
			Path:       sanitizeUTF8(src.Path),
			PathHash:   sanitizeUTF8(src.PathHash),
			ClientOpId: sanitizeUTF8(src.ClientOpID),
			Revision:   sanitizeUTF8(src.Revision),
		}
		return proto.Marshal(pbMsg)

	// Actions without dedicated protobuf schemas (e.g. *SyncBatchAck, ResourceHeadsAck, receive-action validation errors)
	// serialize data as JSON inside WSResponse.data.
	default:
		return json.Marshal(data)
	}
}

func isStructuredErrorPayload(data any) bool {
	switch data.(type) {
	case map[string]any, *pkgapp.VersionGateError, pkgapp.VersionGateError:
		return true
	}
	return false
}

func asValueOrPtr[T any](data any) (T, bool) {
	if v, ok := data.(T); ok {
		return v, true
	}
	if p, ok := data.(*T); ok && p != nil {
		return *p, true
	}
	var zero T
	return zero, false
}

func payloadTypeMismatchErr(action WebSocketSendAction, data any) error {
	return fmt.Errorf("protobuf payload type mismatch for action %s: got %T", action, data)
}

func sanitizeUTF8(s string) string {
	if utf8.ValidString(s) {
		return s
	}
	return strings.ToValidUTF8(s, "\uFFFD")
}

func formatString(v any) string {
	if v == nil {
		return ""
	}
	if str, ok := v.(string); ok {
		return sanitizeUTF8(str)
	}
	return sanitizeUTF8(fmt.Sprintf("%v", v))
}

func extractPathFromData(data any) string {
	switch d := data.(type) {
	case dto.NoteSyncModifyMessage:
		return d.Path
	case *dto.NoteSyncModifyMessage:
		if d != nil {
			return d.Path
		}
	case dto.NoteSyncDeleteMessage:
		return d.Path
	case *dto.NoteSyncDeleteMessage:
		if d != nil {
			return d.Path
		}
	case dto.NoteSyncRenameMessage:
		return d.Path
	case *dto.NoteSyncRenameMessage:
		if d != nil {
			return d.Path
		}
	case dto.FileSyncModifyMessage:
		return d.Path
	case *dto.FileSyncModifyMessage:
		if d != nil {
			return d.Path
		}
	case dto.FileSyncDeleteMessage:
		return d.Path
	case *dto.FileSyncDeleteMessage:
		if d != nil {
			return d.Path
		}
	case dto.SettingSyncModifyMessage:
		return d.Path
	case *dto.SettingSyncModifyMessage:
		if d != nil {
			return d.Path
		}
	case dto.FolderSyncModifyMessage:
		return d.Path
	case *dto.FolderSyncModifyMessage:
		if d != nil {
			return d.Path
		}
	case map[string]any:
		return formatString(d["path"])
	case map[string]string:
		return sanitizeUTF8(d["path"])
	}
	return ""
}
