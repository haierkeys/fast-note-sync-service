package websocket_router

import (
	"strings"

	"github.com/haierkeys/fast-note-sync-service/internal/app"
	"github.com/haierkeys/fast-note-sync-service/internal/dto"
	pkgapp "github.com/haierkeys/fast-note-sync-service/pkg/app"
	"github.com/haierkeys/fast-note-sync-service/pkg/code"
	"github.com/haierkeys/fast-note-sync-service/pkg/util"
	"go.uber.org/zap"
	"go.uber.org/zap/zapcore"
)

// NewMessageInterceptor 创建 WebSocket 业务消息前置拦截器，依次执行认证、Vault 和 RBAC 检查。
// NewMessageInterceptor creates a WebSocket business message pre-handler interceptor
// that sequentially enforces auth, vault access, and RBAC checks.
func NewMessageInterceptor(appContainer *app.App) func(*pkgapp.WebsocketClient, *pkgapp.WebSocketMessage) bool {
	var logger *zap.Logger
	if appContainer != nil {
		logger = appContainer.Logger()
	}
	if logger == nil {
		logger = zap.NewNop()
	}
	return func(c *pkgapp.WebsocketClient, msg *pkgapp.WebSocketMessage) bool {
		if !checkAuth(c, msg, logger) {
			return false
		}
		if !checkVersionGate(appContainer, c, msg, logger) {
			return false
		}
		if !checkVaultAccess(c, msg, logger) {
			return false
		}
		if !checkRBAC(appContainer, c, msg, logger) {
			return false
		}
		return allowLegacyAction(appContainer, c, msg)
	}
}

// checkVersionGate blocks any sync or write message from a client rejected by the minimum version gate.
func checkVersionGate(appContainer *app.App, c *pkgapp.WebsocketClient, msg *pkgapp.WebSocketMessage, logger interface {
	Warn(string, ...zapcore.Field)
}) bool {
	gateErr := c.VersionBlockedError()
	if gateErr == nil && appContainer != nil {
		policy := appContainer.SyncProtocolPolicy()
		if policy.MinClientVersion != "" || policy.MinProtocolVersion > 0 {
			clientType := c.ClientType()
			if clientType == "" {
				clientType = "obsidianPlugin"
			}
			gateErr = pkgapp.CheckVersionGate(policy, appContainer.Version().Version, clientType, c.ClientVersion(), c.ProtoVersion, true)
			if gateErr != nil {
				c.SetVersionBlocked(gateErr)
			}
		}
	}
	if gateErr == nil {
		return true
	}
	logger.Warn("WS OnMessage rejected by version gate",
		zap.String("Type", msg.Type),
		zap.String("uid", c.UserID()),
		zap.String("reason", gateErr.Reason))
	vault, path, _, _, _, msgCtx, _ := ExtractMsgMeta(c.UseProtobuf(), msg.Type, msg.Data)
	payload := map[string]any{
		"reason":                gateErr.Reason,
		"minClientVersion":      gateErr.MinClientVersion,
		"minProtocolVersion":    gateErr.MinProtocolVersion,
		"clientVersion":         gateErr.ClientVersion,
		"clientProtocolVersion": gateErr.ClientProtocolVersion,
		"serverVersion":         gateErr.ServerVersion,
		"upgradeRequired":       true,
	}
	if path != "" {
		payload["path"] = path
	}
	resp := code.ErrorClientVersionTooOld.WithDetails(gateErr.Reason).WithData(payload)
	if vault != "" {
		resp = resp.WithVault(vault)
	}
	if msgCtx != "" {
		resp = resp.WithContext(msgCtx)
	}
	if path != "" {
		resp = resp.WithPath(path)
	}
	if clientOpID := ExtractClientOpID(c.UseProtobuf(), msg.Type, msg.Data); clientOpID != "" {
		resp = resp.WithClientOpID(clientOpID)
	}
	c.ToResponse(resp, resolveAckAction(msg.Type))
	return false
}

// isVaultScopedAction reports whether msgType is a business action that carries a Vault field
// and must therefore pass strict fail-closed vault access validation when the token is vault-restricted.
func isVaultScopedAction(msgType string) bool {
	switch msgType {
	case ResourceReceiveHeads, NoteReceiveSync, NoteReceiveCommitDelete, NoteReceiveCommitRename, SettingReceiveCommitDelete, SettingReceiveCommit, FileReceiveCommitDelete, FileReceiveCommitRename, FileReceiveCommit, FolderReceiveCommitDelete, FolderReceiveCommitRename, FolderReceiveCommit, NoteReceiveModify, NoteReceiveCommit, NoteReceiveDelete, NoteReceiveRename, NoteReceiveRePush, NoteReceiveCheck, NoteSyncPageAck,
		FolderReceiveSync, FolderReceiveModify, FolderReceiveDelete, FolderReceiveRename, FolderSyncPageAck,
		FileReceiveSync, FileReceiveUploadCheck, FileReceiveDelete, FileReceiveRename, FileReceiveChunkDownload, FileReceiveRePush, FileSyncPageAck,
		SettingReceiveSync, SettingReceiveModify, SettingReceiveDelete, SettingReceiveCheck, SettingReceiveClear, SettingReceiveRePush, SettingSyncPageAck:
		return true
	}
	return false
}

// resolveAckAction maps a receive action to its accurate Ack/response action name.
// resolveAckAction 按 msg.Type 查表映射准确的 Ack 动作名。
func resolveAckAction(msgType string) string {
	switch msgType {
	case FileReceiveCommitDelete:
		return FileCommitDeleteAck
	case FileReceiveCommitRename:
		return FileCommitRenameAck
	case FolderReceiveCommitDelete:
		return FolderCommitDeleteAck
	case FolderReceiveCommitRename:
		return FolderCommitRenameAck
	case SettingReceiveCommitDelete:
		return SettingCommitDeleteAck
	case NoteReceiveCommitDelete:
		return NoteCommitDeleteAck
	case NoteReceiveCommitRename:
		return NoteCommitRenameAck
	case SettingReceiveCommit:
		return SettingCommitAck
	case FileReceiveCommit:
		return FileCommitAck
	case FolderReceiveCommit:
		return FolderCommitAck
	case NoteReceiveCommit:
		return NoteCommitAck
	case NoteReceiveModify:
		return string(NoteModifyAck)
	case NoteReceiveDelete:
		return string(NoteDeleteAck)
	case NoteReceiveRename:
		return string(NoteRenameAck)
	case FolderReceiveModify:
		return string(FolderModifyAck)
	case FolderReceiveDelete:
		return string(FolderDeleteAck)
	case FolderReceiveRename:
		return string(FolderRenameAck)
	case FileReceiveUploadCheck:
		return string(FileUploadAck)
	case FileReceiveDelete:
		return string(FileDeleteAck)
	case FileReceiveRename:
		return string(FileRenameAck)
	case SettingReceiveModify:
		return string(SettingModifyAck)
	case SettingReceiveDelete:
		return string(SettingDeleteAck)
	case ResourceReceiveHeads:
		return ResourceHeadsAck
	default:
		return msgType
	}
}

// checkAuth 验证用户是否已完成身份认证。
// checkAuth verifies that the client has a valid authenticated user session.
func checkAuth(c *pkgapp.WebsocketClient, msg *pkgapp.WebSocketMessage, logger interface {
	Warn(string, ...zapcore.Field)
}) bool {
	if c.UserID() == "Guest" {
		logger.Warn("WS User not authenticated",
			zap.String("msgType", msg.Type),
			zap.String("traceId", c.TraceID))
		_, path, _, _, _, _, _ := ExtractMsgMeta(c.UseProtobuf(), msg.Type, msg.Data)
		resp := code.ErrorNotUserAuthToken
		if path != "" {
			resp = resp.WithPath(path)
		}
		if clientOpID := ExtractClientOpID(c.UseProtobuf(), msg.Type, msg.Data); clientOpID != "" {
			resp = resp.WithClientOpID(clientOpID)
		}
		if isCommitAction(msg.Type) {
			c.ToResponse(resp, resolveAckAction(msg.Type))
		} else {
			c.ToResponse(resp)
		}
		return false
	}
	return true
}

// checkVaultAccess 针对活跃 WebSocket 连接校验笔记库访问权限限制（支持 JSON 与 Protobuf，严格 fail-closed）。
// checkVaultAccess validates that the requested vault is within the client's allowed scope.
// For vault-restricted tokens on vault-scoped actions, any decode error or empty vault is strictly rejected (fail-closed, #458).
func checkVaultAccess(c *pkgapp.WebsocketClient, msg *pkgapp.WebSocketMessage, logger interface {
	Warn(string, ...zapcore.Field)
}) bool {
	allowedVaults := c.GetVaults()
	if allowedVaults == "" {
		return true
	}
	if !isVaultScopedAction(msg.Type) {
		return true
	}

	vault, path, _, _, _, msgCtx, err := ExtractMsgMeta(c.UseProtobuf(), msg.Type, msg.Data)
	if err == nil && vault != "" && util.VerifyVaultAccess(allowedVaults, vault) {
		return true
	}
	resp := code.ErrorAuthTokenScopeRestricted
	if path != "" {
		resp = resp.WithPath(path)
	}
	if msgCtx != "" {
		resp = resp.WithContext(msgCtx)
	}
	if clientOpID := ExtractClientOpID(c.UseProtobuf(), msg.Type, msg.Data); clientOpID != "" {
		resp = resp.WithClientOpID(clientOpID)
	}
	if err != nil || vault == "" {
		logger.Warn("WS OnMessage Vault Missing or Parse Failed",
			zap.String("Type", msg.Type),
			zap.String("uid", c.UserID()),
			zap.Bool("useProtobuf", c.UseProtobuf()),
			zap.Error(err))
		c.ToResponse(resp.WithDetails("Vault access restricted: vault is required"), resolveAckAction(msg.Type))
		return false
	}

	logger.Warn("WS OnMessage Vault Restricted",
		zap.String("Type", msg.Type),
		zap.String("uid", c.UserID()),
		zap.String("vault", vault))
	c.ToResponse(resp.WithDetails("Vault access restricted: "+vault).WithVault(vault), resolveAckAction(msg.Type))
	return false
}

// checkRBAC 将操作映射到 RBAC 权限功能点并校验客户端权限，权限不足时触发回滚。
// checkRBAC maps the message type to an RBAC function and verifies the client's scope.
// On denial it delegates to handlePermissionDenied for client-side rollback.
func checkRBAC(appContainer *app.App, c *pkgapp.WebsocketClient, msg *pkgapp.WebSocketMessage, logger interface {
	Warn(string, ...zapcore.Field)
	Info(string, ...zapcore.Field)
	Debug(string, ...zapcore.Field)
}) bool {
	function := resolveRBACFunction(msg.Type)
	if function == "" {
		return true // 无需权限检查的消息类型，直接放行 / message type requires no RBAC check
	}
	if pkgapp.VerifyPermissions(c.GetScope(), "ws", c.ClientType(), function) {
		return true
	}
	logger.Warn("WS OnMessage Permission Denied",
		zap.String("Type", msg.Type),
		zap.String("uid", c.UserID()),
		zap.String("function", function))
	return handlePermissionDenied(appContainer, c, msg, function, logger)
}

// resolveRBACFunction 将 WebSocket 消息类型映射到 RBAC 功能点字符串。
// resolveRBACFunction maps a WebSocket message type to its corresponding RBAC function key.
// Returns an empty string if no permission check is required for the given type.
func resolveRBACFunction(msgType string) string {
	switch msgType {
	case NoteReceiveSync, NoteReceiveCheck, NoteReceiveRePush, NoteSyncPageAck, FolderReceiveSync, FolderSyncPageAck:
		return "note_r"
	case NoteReceiveCommitDelete, NoteReceiveCommitRename, FolderReceiveCommitDelete, FolderReceiveCommitRename, FolderReceiveCommit, NoteReceiveModify, NoteReceiveCommit, NoteReceiveDelete, NoteReceiveRename, FolderReceiveModify, FolderReceiveDelete, FolderReceiveRename:
		return "note_w"
	case FileReceiveChunkDownload, FileReceiveRePush, FileReceiveSync, FileSyncPageAck:
		return "file_r"
	case FileReceiveCommitDelete, FileReceiveCommitRename, FileReceiveCommit, FileReceiveUploadCheck, FileReceiveDelete, FileReceiveRename:
		return "file_w"
	case SettingReceiveSync, SettingReceiveCheck, SettingReceiveRePush, SettingSyncPageAck:
		return "config_r"
	case SettingReceiveCommitDelete, SettingReceiveCommit, SettingReceiveModify, SettingReceiveDelete, SettingReceiveClear:
		return "config_w"
	}
	return ""
}

// handlePermissionDenied 在权限拒绝后向客户端发送错误响应，并对写操作触发回滚同步。
// handlePermissionDenied sends an error response and, for write operations,
// triggers a compensating action (rename-back or re-push) to keep the client consistent.
// Always returns false to halt message processing.
func handlePermissionDenied(appContainer *app.App, c *pkgapp.WebsocketClient, msg *pkgapp.WebSocketMessage, function string, logger interface {
	Info(string, ...zapcore.Field)
	Debug(string, ...zapcore.Field)
}) bool {
	vault, path, _, _, _, msgCtx, _ := ExtractMsgMeta(c.UseProtobuf(), msg.Type, msg.Data)
	resPath := resolveResourcePath(c.UseProtobuf(), msg)
	resp := code.ErrorAuthTokenScopeRestricted.WithDetails("Permission denied: " + resPath)
	if vault != "" {
		resp = resp.WithVault(vault)
	}
	if msgCtx != "" {
		resp = resp.WithContext(msgCtx)
	}
	if path != "" {
		resp = resp.WithPath(path)
	}
	if clientOpID := ExtractClientOpID(c.UseProtobuf(), msg.Type, msg.Data); clientOpID != "" {
		resp = resp.WithClientOpID(clientOpID)
	}
	c.ToResponse(resp, resolveAckAction(msg.Type))

	if isCommitAction(msg.Type) || !strings.HasSuffix(function, "_w") {
		return false
	}

	// 写操作：优先尝试重命名回滚，失败则触发重推
	// Write operations: attempt rename-rollback first, fall back to re-push
	if strings.HasSuffix(msg.Type, "Rename") && rollbackRename(c, msg, function, logger) {
		return false
	}
	triggerRePush(appContainer, c, msg, function, logger)
	return false
}

// resolveResourcePath 从消息数据中提取资源路径用于错误描述（兼容 JSON 与 Protobuf），若无则回退到消息类型。
// resolveResourcePath extracts a human-readable resource identifier from message data (JSON or Protobuf),
// falling back to the message type when no path/name is present.
func resolveResourcePath(useProtobuf bool, msg *pkgapp.WebSocketMessage) string {
	_, path, _, _, _, _, err := ExtractMsgMeta(useProtobuf, msg.Type, msg.Data)
	if err == nil && path != "" {
		return path
	}
	return msg.Type
}

// rollbackRename 对重命名操作发送反向重命名消息，使客户端回退到原始路径（兼容 JSON 与 Protobuf）。
// rollbackRename sends a compensating rename message so the client reverts to the original path.
// Returns true if the rollback message was successfully dispatched.
func rollbackRename(c *pkgapp.WebsocketClient, msg *pkgapp.WebSocketMessage, function string, logger interface {
	Info(string, ...zapcore.Field)
}) bool {
	vault, newPath, newPathHash, oldPath, oldPathHash, msgCtx, err := ExtractMsgMeta(c.UseProtobuf(), msg.Type, msg.Data)
	if err != nil || newPath == "" || oldPath == "" {
		return false
	}

	syncRenameAction := resolveSyncRenameAction(function, msg.Type)
	if syncRenameAction == "" {
		return false
	}

	rollbackData := map[string]interface{}{
		"path":        oldPath,
		"pathHash":    oldPathHash,
		"oldPath":     newPath,
		"oldPathHash": newPathHash,
	}
	resp := code.Success.WithData(rollbackData).WithVault(vault)
	if msgCtx != "" {
		resp = resp.WithContext(msgCtx)
	}
	c.ToResponse(resp, syncRenameAction)
	// 重命名回滚后无需再触发 RePush / No subsequent re-push needed after rename rollback
	return true
}

// resolveSyncRenameAction 根据 RBAC 功能点和消息类型确定用于回滚的同步重命名动作名称。
// resolveSyncRenameAction returns the compensating sync-rename action name for a given function and message type.
func resolveSyncRenameAction(function, msgType string) string {
	switch function {
	case "note_w":
		if strings.Contains(msgType, "Folder") {
			return FolderSyncRename
		}
		return NoteSyncRename
	case "file_w":
		return FileSyncRename
	}
	return ""
}

// triggerRePush 对写操作权限拒绝后直接查询服务端状态并下发 *SyncModify/*SyncDelete 补偿消息，
// 保证客户端数据一致性（兼容 JSON 与 Protobuf，且正确区分 Folder 与 Note）。
// triggerRePush queries the authoritative server state directly and sends the corresponding
// *SyncModify/*SyncDelete compensating message after a write operation is denied.
func triggerRePush(appContainer *app.App, c *pkgapp.WebsocketClient, msg *pkgapp.WebSocketMessage, function string, logger interface {
	Info(string, ...zapcore.Field)
	Debug(string, ...zapcore.Field)
}) {
	if appContainer == nil || c == nil || c.User == nil {
		return
	}
	if msg.Type == SettingReceiveClear {
		return
	}

	vault, path, pathHash, _, _, msgCtx, err := ExtractMsgMeta(c.UseProtobuf(), msg.Type, msg.Data)
	if err != nil || vault == "" || (path == "" && pathHash == "") {
		logger.Debug("WS Trigger RePush skipped: unable to extract vault/path metadata",
			zap.String("msgType", msg.Type),
			zap.String("uid", c.UserID()),
			zap.Error(err))
		return
	}

	path, pathHash = normalizePathAndHash(path, pathHash)
	ctx := c.Context()
	uid := c.User.UID

	withMeta := func(resp *code.Code) *code.Code {
		resp = resp.WithVault(vault)
		if msgCtx != "" {
			resp = resp.WithContext(msgCtx)
		}
		return resp
	}

	switch {
	case function == "note_w" && strings.HasPrefix(msg.Type, "Folder"):
		if appContainer.FolderService == nil {
			return
		}
		logger.Info("WS Trigger RePush on permission denied",
			zap.String("resource", "folder"),
			zap.String("uid", c.UserID()),
			zap.String("vault", vault),
			zap.String("path", path))
		folderSvc := appContainer.GetFolderService(c.ClientType(), c.ClientName(), c.ClientVersion())
		folder, getErr := folderSvc.Get(ctx, uid, &dto.FolderGetRequest{
			Vault:    vault,
			Path:     path,
			PathHash: pathHash,
		})
		if getErr == nil && folder != nil && folder.Action != "delete" {
			c.ToResponse(withMeta(code.Success.WithData(dto.FolderSyncModifyMessage{
				Path:             folder.Path,
				PathHash:         folder.PathHash,
				Ctime:            folder.Ctime,
				Mtime:            folder.Mtime,
				UpdatedTimestamp: folder.UpdatedTimestamp,
				Revision:         computeTextRevision(folder.UpdatedTimestamp, folder.Mtime, ""),
			})), FolderSyncModify)
		} else {
			c.ToResponse(withMeta(code.Success.WithData(dto.FolderSyncDeleteMessage{
				Path:     path,
				PathHash: pathHash,
			})), FolderSyncDelete)
		}

	case function == "note_w":
		if appContainer.NoteService == nil {
			return
		}
		logger.Info("WS Trigger RePush on permission denied",
			zap.String("resource", "note"),
			zap.String("uid", c.UserID()),
			zap.String("vault", vault),
			zap.String("path", path))
		noteSvc := appContainer.GetNoteService(c.ClientType(), c.ClientName(), c.ClientVersion())
		note, getErr := noteSvc.Get(ctx, uid, &dto.NoteGetRequest{
			Vault:    vault,
			Path:     path,
			PathHash: pathHash,
		})
		if getErr == nil && note != nil && note.Action != "delete" {
			c.ToResponse(withMeta(code.Success.WithData(dto.NoteSyncModifyMessage{
				Path:             note.Path,
				PathHash:         note.PathHash,
				Content:          note.Content,
				ContentHash:      note.ContentHash,
				Ctime:            note.Ctime,
				Mtime:            note.Mtime,
				UpdatedTimestamp: note.UpdatedTimestamp,
				Revision:         computeNoteDTORevision(appContainer, uid, note),
			})), NoteSyncModify)
		} else {
			c.ToResponse(withMeta(code.Success.WithData(dto.NoteSyncDeleteMessage{
				Path:     path,
				PathHash: pathHash,
			})), NoteSyncDelete)
		}

	case function == "file_w":
		if appContainer.FileService == nil {
			return
		}
		logger.Info("WS Trigger RePush on permission denied",
			zap.String("resource", "file"),
			zap.String("uid", c.UserID()),
			zap.String("vault", vault),
			zap.String("path", path))
		fileSvc := appContainer.GetFileService(c.ClientType(), c.ClientName(), c.ClientVersion())
		file, getErr := fileSvc.Get(ctx, uid, &dto.FileGetRequest{
			Vault:    vault,
			Path:     path,
			PathHash: pathHash,
		})
		if getErr == nil && file != nil && file.Action != "delete" {
			c.ToResponse(withMeta(code.Success.WithData(dto.FileSyncModifyMessage{
				Path:             file.Path,
				PathHash:         file.PathHash,
				ContentHash:      file.ContentHash,
				Size:             file.Size,
				Ctime:            file.Ctime,
				Mtime:            file.Mtime,
				UpdatedTimestamp: file.UpdatedTimestamp,
				Revision:         computeFileDTORevision(appContainer, uid, file),
			})), FileSyncUpdate)
		} else {
			c.ToResponse(withMeta(code.Success.WithData(dto.FileSyncDeleteMessage{
				Path:     path,
				PathHash: pathHash,
			})), FileSyncDelete)
		}

	case function == "config_w":
		if appContainer.SettingService == nil {
			return
		}
		logger.Info("WS Trigger RePush on permission denied",
			zap.String("resource", "setting"),
			zap.String("uid", c.UserID()),
			zap.String("vault", vault),
			zap.String("path", path))
		settingSvc := appContainer.GetSettingService(c.ClientType(), c.ClientName(), c.ClientVersion())
		setting, getErr := settingSvc.Get(ctx, uid, &dto.SettingGetRequest{
			Vault:    vault,
			Path:     path,
			PathHash: pathHash,
		})
		if getErr == nil && setting != nil && setting.Action != "delete" {
			c.ToResponse(withMeta(code.Success.WithData(dto.SettingSyncModifyMessage{
				Vault:            vault,
				Path:             setting.Path,
				PathHash:         setting.PathHash,
				Content:          setting.Content,
				ContentHash:      setting.ContentHash,
				Ctime:            setting.Ctime,
				Mtime:            setting.Mtime,
				UpdatedTimestamp: setting.UpdatedTimestamp,
				Revision:         computeTextRevision(setting.UpdatedTimestamp, setting.Mtime, setting.Content),
			})), SettingSyncModify)
		} else {
			c.ToResponse(withMeta(code.Success.WithData(dto.SettingSyncDeleteMessage{
				Path:     path,
				PathHash: pathHash,
			})), SettingSyncDelete)
		}
	}
}

func isCommitAction(action string) bool {
	switch action {
	case NoteReceiveCommit, NoteReceiveCommitDelete, NoteReceiveCommitRename, FileReceiveCommitDelete, FileReceiveCommitRename, FileReceiveCommit, SettingReceiveCommitDelete, SettingReceiveCommit, FolderReceiveCommitDelete, FolderReceiveCommitRename, FolderReceiveCommit:
		return true
	}
	return false
}

func allowLegacyAction(a *app.App, c *pkgapp.WebsocketClient, msg *pkgapp.WebSocketMessage) bool {
	if a == nil || a.Config() == nil {
		return true
	}
	cfg := a.Config().Server
	switch msg.Type {
	case NoteReceiveDelete, NoteReceiveRename:
		if !cfg.RequireNoteCommit {
			return true
		}
	case FileReceiveUploadCheck, SettingReceiveModify, FolderReceiveModify, FileReceiveDelete, FileReceiveRename, FolderReceiveDelete, FolderReceiveRename, SettingReceiveDelete, SettingReceiveClear:
		if !cfg.RequireResourceCommit {
			return true
		}
	default:
		return true
	}
	vault, path, _, _, _, ctx, _ := ExtractMsgMeta(c.UseProtobuf(), msg.Type, msg.Data)
	c.ToResponse(code.ErrorInvalidParams.WithVault(vault).WithPath(path).WithContext(ctx).WithClientOpID(ExtractClientOpID(c.UseProtobuf(), msg.Type, msg.Data)).WithDetails("COMMIT_REQUIRED"), resolveAckAction(msg.Type))
	return false
}
