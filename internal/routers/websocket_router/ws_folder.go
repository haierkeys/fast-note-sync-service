package websocket_router

import (
	"errors"

	"github.com/haierkeys/fast-note-sync-service/internal/app"
	"github.com/haierkeys/fast-note-sync-service/internal/dto"
	"github.com/haierkeys/fast-note-sync-service/internal/synccursor"
	pkgapp "github.com/haierkeys/fast-note-sync-service/pkg/app"
	"github.com/haierkeys/fast-note-sync-service/pkg/code"
	logpkg "github.com/haierkeys/fast-note-sync-service/pkg/logger"
	"github.com/haierkeys/fast-note-sync-service/pkg/safego"
	"go.uber.org/zap"
)

type FolderWSHandler struct {
	*WSHandler
}

func NewFolderWSHandler(a *app.App) *FolderWSHandler {
	return &FolderWSHandler{WSHandler: NewWSHandler(a)}
}

// FolderSync handles folder synchronization
func (h *FolderWSHandler) FolderSync(c *pkgapp.WebsocketClient, msg *pkgapp.WebSocketMessage) {
	params := &dto.FolderSyncRequest{}
	valid, errs := c.BindAndValidWithAction(msg.Type, msg.Data, params)
	if !valid {
		h.respondErrorWithData(c, code.ErrorInvalidParams.WithDetails(errs.ErrorsToString()), errs, errs.MapsToString(), "websocket_router.folder.FolderSync.BindAndValid", msg)
		return
	}
	if cfg := h.App.Config(); cfg != nil && cfg.Server.RequireResourceCommit && params.Direction != syncPull {
		c.ToResponse(code.ErrorInvalidParams.WithDetails("STRICT_SYNC_READ_ONLY").WithContext(params.Context).WithVault(params.Vault), msg.Type)
		return
	}

	// 分批协议：totalBatches > 1 时归集到缓存，集齐后统一执行差量同步
	// Batch protocol: accumulate into cache when totalBatches > 1, then run diff sync when all collected
	entry, created, ok := beginSyncBatch(c, params.Context, "folder",
		syncBatchScope{vault: params.Vault, direction: params.Direction, lastTime: params.LastTime}, params.BatchIndex, params.TotalBatches)
	if !ok {
		return
	}
	if entry != nil {
		uid := c.User.UID
		if created {
			h.App.Logger().Debug("websocket_router.folder.FolderSync: created new batch cache entry",
				zap.String(logpkg.FieldTraceID, c.TraceID),
				zap.String("context", params.Context),
				zap.Int("batchIndex", params.BatchIndex),
				zap.Int("totalBatches", params.TotalBatches))
		}

		items := make([]interface{}, len(params.Folders))
		for i, f := range params.Folders {
			items[i] = f
		}
		delItems := make([]interface{}, len(params.DelFolders))
		for i, df := range params.DelFolders {
			delItems[i] = df
		}
		missingItems := make([]interface{}, len(params.MissingFolders))
		for i, mf := range params.MissingFolders {
			missingItems[i] = mf
		}

		ready, rawItems, rawDelItems, rawMissingItems := entry.collectBatch(
			uid, params.Context, "folder", params.BatchIndex, items, delItems, missingItems,
		)

		// 无条件先回 BatchAck（含集齐的最后一批）
		c.ToResponse(code.Success.WithData(map[string]interface{}{
			"context":    params.Context,
			"batchIndex": params.BatchIndex,
		}).WithVault(params.Vault).WithContext(params.Context), FolderSyncBatchAck)

		if !ready {
			return
		}

		allFolders := make([]dto.FolderSyncCheckRequest, 0, len(rawItems))
		for _, item := range rawItems {
			allFolders = append(allFolders, item.(dto.FolderSyncCheckRequest))
		}
		params.Folders = allFolders

		allDelFolders := make([]dto.FolderSyncDelFolder, 0, len(rawDelItems))
		for _, item := range rawDelItems {
			allDelFolders = append(allDelFolders, item.(dto.FolderSyncDelFolder))
		}
		params.DelFolders = allDelFolders

		allMissingFolders := make([]dto.FolderSyncDelFolder, 0, len(rawMissingItems))
		for _, item := range rawMissingItems {
			allMissingFolders = append(allMissingFolders, item.(dto.FolderSyncDelFolder))
		}
		params.MissingFolders = allMissingFolders
	}

	h.doFolderSync(c, params)
}

// doFolderSync 执行文件夹差量同步核心逻辑（原 FolderSync 函数体）
// doFolderSync runs the core folder differential sync logic
func (h *FolderWSHandler) doFolderSync(c *pkgapp.WebsocketClient, params *dto.FolderSyncRequest) {
	syncDownloadDropStale(connDoneChan(c), "folder", params.Context)
	ctx := c.Context()
	uid := c.User.UID
	pullOnly, pushOnly := params.Direction == syncPull, params.Direction == syncPush

	// Normalize all incoming paths (#451)
	for i := range params.Folders {
		params.Folders[i].Path, params.Folders[i].PathHash = normalizePathAndHash(params.Folders[i].Path, params.Folders[i].PathHash)
	}
	for i := range params.DelFolders {
		params.DelFolders[i].Path, params.DelFolders[i].PathHash = normalizePathAndHash(params.DelFolders[i].Path, params.DelFolders[i].PathHash)
	}
	for i := range params.MissingFolders {
		params.MissingFolders[i].Path, params.MissingFolders[i].PathHash = normalizePathAndHash(params.MissingFolders[i].Path, params.MissingFolders[i].PathHash)
	}

	// A pull only reads existing vaults. 拉取只读取已有仓库。
	if !pullOnly {
		if _, err := h.App.VaultService.GetOrCreate(ctx, uid, params.Vault); err != nil {
			h.respondErrorWithMeta(c, code.ErrorVaultNotFound, err, "FolderSync.ResolveVault", FolderReceiveSync, params.Vault, params.Context, "")
			return
		}
	}

	folderSvc := h.App.GetFolderService(c.ClientType(), c.ClientName(), c.ClientVersion())

	cFolders := make(map[string]dto.FolderSyncCheckRequest, len(params.Folders))
	cFoldersKeys := make(map[string]struct{}, len(params.Folders))
	if len(params.Folders) > 0 {
		for _, f := range params.Folders {
			cFolders[f.PathHash] = f
			cFoldersKeys[f.PathHash] = struct{}{}
		}
	}

	var messageQueue []dto.WSQueuedMessage
	var needModifyCount int64
	var needDeleteCount int64
	cDelFoldersKeys := make(map[string]struct{})

	hasWritePermission := pkgapp.VerifyPermissions(c.GetScope(), "ws", c.ClientType(), "note_w")

	// Handle deleted folders from client
	if pullOnly || pushOnly {
		for _, folder := range params.DelFolders {
			cDelFoldersKeys[folder.PathHash] = struct{}{}
			delete(cFoldersKeys, folder.PathHash)
		}
	} else if len(params.DelFolders) > 0 {
		if !hasWritePermission {
			h.App.Logger().Warn("websocket_router.folder.FolderSync: permission denied for deletion batch",
				zap.String(logpkg.FieldTraceID, c.TraceID),
				zap.Int64(logpkg.FieldUID, uid),
				zap.Int("count", len(params.DelFolders)))
		} else {
			for _, delFolder := range params.DelFolders {
				// Check if folder exists before deleting
				checkFolder, err := folderSvc.Get(ctx, uid, &dto.FolderGetRequest{
					Vault:    params.Vault,
					PathHash: delFolder.PathHash,
				})

				if err != nil && !errors.Is(err, code.ErrorFolderNotFound) {
					h.respondErrorWithMeta(c, code.ErrorFolderDeleteFailed, err, "FolderSync.CheckDelete", FolderReceiveSync, params.Vault, params.Context, delFolder.Path)
					return
				}
				if err == nil && checkFolder != nil && checkFolder.Action != "delete" {
					delParams := &dto.FolderDeleteRequest{
						Vault:    params.Vault,
						Path:     delFolder.Path,
						PathHash: delFolder.PathHash,
					}
					folder, err := folderSvc.Delete(ctx, uid, delParams)
					if err != nil {
						h.respondErrorWithMeta(c, code.ErrorFolderDeleteFailed, err, "FolderSync.Delete", FolderReceiveSync, params.Vault, params.Context, delFolder.Path)
						return
					}
					cDelFoldersKeys[delFolder.PathHash] = struct{}{}

					// Broadcast deletion to other clients asynchronously (copy message value)
					if folder.Unchanged {
						continue
					}
					delMsg := dto.FolderSyncDeleteMessage{
						Path:             folder.Path,
						PathHash:         folder.PathHash,
						Ctime:            folder.Ctime,
						Mtime:            folder.Mtime,
						UpdatedTimestamp: folder.UpdatedTimestamp,
					}
					vaultName := params.Vault
					safego.Go(h.App.Logger(), func() {
						c.BroadcastResponse(code.Success.WithData(delMsg).WithVault(vaultName), true, FolderSyncDelete)
					})
				} else {
					// Record exclusion only; do NOT broadcast blind delete with UpdatedTimestamp: 0 (#514)
					h.App.Logger().Debug("websocket_router.folder.FolderSync: deleted folder not found or already deleted on server, skipping blind delete broadcast",
						zap.String(logpkg.FieldTraceID, c.TraceID),
						zap.String("pathHash", delFolder.PathHash))
					cDelFoldersKeys[delFolder.PathHash] = struct{}{}
				}
			}
		}
	}

	// Handle missing folders on client
	if !pushOnly && params.LastTime > 0 && len(params.MissingFolders) > 0 {
		for _, missingFolder := range params.MissingFolders {
			if _, excluded := cDelFoldersKeys[missingFolder.PathHash]; pullOnly && excluded {
				continue
			}
			folder, err := folderSvc.Get(ctx, uid, &dto.FolderGetRequest{
				Vault:    params.Vault,
				Path:     missingFolder.Path,
				PathHash: missingFolder.PathHash,
			})
			if err != nil {
				if errors.Is(err, code.ErrorFolderNotFound) {
					continue
				}
				h.respondErrorWithMeta(c, code.ErrorFolderGetFailed, err, "FolderSync.GetMissing", FolderReceiveSync, params.Vault, params.Context, missingFolder.Path)
				return
			}
			if folder != nil && folder.Action != "delete" {
				messageQueue = append(messageQueue, dto.WSQueuedMessage{
					Context: params.Context,
					Action:  FolderSyncModify,
					Data: dto.FolderSyncModifyMessage{
						Path:             folder.Path,
						PathHash:         folder.PathHash,
						Ctime:            folder.Ctime,
						Mtime:            folder.Mtime,
						UpdatedTimestamp: folder.UpdatedTimestamp,
						Revision:         computeTextRevision(folder.UpdatedTimestamp, folder.Mtime, ""),
					},
				})
				needModifyCount++
				cDelFoldersKeys[folder.PathHash] = struct{}{}
			}
		}
	}

	// Record sync start time before querying to avoid missing writes that occur during query processing.
	syncStartTime := synccursor.BeforeRead(c.User.UID)

	// Push must see older tombstones before creating local-only folders.
	// 推送时必须对照历史墓碑，避免重建已删除的目录。
	since := params.LastTime
	if pushOnly {
		since = 0
	}
	list, err := folderSvc.ListByUpdatedTimestamp(ctx, uid, params.Vault, since)
	if err != nil {
		h.respondErrorWithMeta(c, code.ErrorFolderListFailed, err, "websocket_router.folder.FolderSync.ListByUpdatedTimestamp", FolderReceiveSync, params.Vault, params.Context, "")
		return
	}

	for _, folder := range list {
		if _, ok := cDelFoldersKeys[folder.PathHash]; ok {
			continue
		}

		if folder.Action == "delete" {
			_, clientHas := cFolders[folder.PathHash]
			if clientHas {
				delete(cFoldersKeys, folder.PathHash)
			}
			// Full sync (LastTime == 0): only emit FolderSyncDelete for folders actually present on the client (#471)
			if skipSyncTombstone(c.ProtoVersion, params.Context, pullOnly, pushOnly) || (c.ProtoVersion >= 2 && params.LastTime == 0 && !clientHas) {
				continue
			}
			messageQueue = append(messageQueue, dto.WSQueuedMessage{
				Context: params.Context,
				Action:  FolderSyncDelete,
				Data: dto.FolderSyncDeleteMessage{
					Path:             folder.Path,
					PathHash:         folder.PathHash,
					Ctime:            folder.Ctime,
					Mtime:            folder.Mtime,
					UpdatedTimestamp: folder.UpdatedTimestamp,
				},
			})
			needDeleteCount++
		} else {
			delete(cFoldersKeys, folder.PathHash)
			_, exists := cFolders[folder.PathHash]
			if !exists && !pushOnly {
				messageQueue = append(messageQueue, dto.WSQueuedMessage{
					Context: params.Context,
					Action:  FolderSyncModify,
					Data: dto.FolderSyncModifyMessage{
						Path:             folder.Path,
						PathHash:         folder.PathHash,
						Ctime:            folder.Ctime,
						Mtime:            folder.Mtime,
						UpdatedTimestamp: folder.UpdatedTimestamp,
						Revision:         computeTextRevision(folder.UpdatedTimestamp, folder.Mtime, ""),
					},
				})
				needModifyCount++
			}
		}
	}

	if !pullOnly && len(cFoldersKeys) > 0 {
		if !hasWritePermission {
			h.App.Logger().Warn("websocket_router.folder.FolderSync: permission denied for folder creation",
				zap.String(logpkg.FieldTraceID, c.TraceID),
				zap.Int64(logpkg.FieldUID, uid),
				zap.Int("count", len(cFoldersKeys)))
		} else {
			for pathHash := range cFoldersKeys {
				folder := cFolders[pathHash]

				// 墓碑闸门：服务端已删除的目录不得被客户端陈旧上报复活
				// （增量窗口外的旧墓碑不在 list 中，必须单独查询）。
				// Tombstone gate: client-reported folders must not revive server-side deletions
				// (old tombstones fall outside the incremental window, so check explicitly).
				stale, err := folderSvc.IsStaleRevive(ctx, uid, params.Vault, folder.PathHash, folder.Mtime)
				if err != nil {
					h.App.Logger().Warn("websocket_router.folder.FolderSync.IsStaleRevive failed, skip folder",
						zap.String(logpkg.FieldTraceID, c.TraceID),
						zap.String(logpkg.FieldPath, folder.Path),
						zap.Error(err))
					continue
				}
				if stale {
					h.App.Logger().Debug("websocket_router.folder.FolderSync.skipDeletedFolder",
						zap.String(logpkg.FieldTraceID, c.TraceID),
						zap.String(logpkg.FieldPath, folder.Path))
					continue
				}

				newFolder, err := folderSvc.UpdateOrCreate(ctx, uid, &dto.FolderCreateRequest{
					Vault:    params.Vault,
					Path:     folder.Path,
					PathHash: folder.PathHash,
				})
				if err != nil {
					h.respondErrorWithMeta(c, code.ErrorFolderModifyOrCreateFailed, err, "FolderSync.UpdateOrCreate", FolderReceiveSync, params.Vault, params.Context, folder.Path)
					return
				}
				modMsg := dto.FolderSyncModifyMessage{
					Path:             newFolder.Path,
					PathHash:         newFolder.PathHash,
					Ctime:            newFolder.Ctime,
					Mtime:            newFolder.Mtime,
					UpdatedTimestamp: newFolder.UpdatedTimestamp,
					Revision:         computeTextRevision(newFolder.UpdatedTimestamp, newFolder.Mtime, ""),
				}
				vaultName := params.Vault
				safego.Go(h.App.Logger(), func() {
					c.BroadcastResponse(code.Success.WithData(modMsg).WithVault(vaultName), true, FolderSyncModify)
				})
			}
		}
	}

	// Store paginated download entry BEFORE sending FolderSyncEnd to eliminate TOCTOU race (#498)
	if len(messageQueue) > 0 {
		pageSize := h.App.Config().App.SyncDownChunkNum
		if pageSize <= 0 {
			pageSize = 50 // 默认值防呆
		}
		window := 0
		if c.ProtoVersion >= 2 {
			window = h.App.Config().App.PipelineWindowDownClamped()
		}
		entry := &syncDownloadEntry{
			UID:          uid,
			Context:      params.Context,
			TypeName:     "folder",
			Vault:        params.Vault,
			MessageQueue: messageQueue,
			PageSize:     pageSize,
			Window:       window,
			ConnDone:     connDoneChan(c),
		}
		syncDownloadStore(uid, params.Context, "folder", entry)
	}

	// Send FolderSyncEnd message
	c.ToResponse(code.Success.WithData(dto.FolderSyncEndMessage{
		LastTime:        syncStartTime,
		NeedModifyCount: needModifyCount,
		NeedDeleteCount: needDeleteCount,
	}).WithVault(params.Vault).WithContext(params.Context), FolderSyncEnd)
}

// FolderSyncPageAck handles WebSocket messages for client page ACK
// FolderSyncPageAck 处理客户端发来的分页下载 ACK 消息
func (h *FolderWSHandler) FolderSyncPageAck(c *pkgapp.WebsocketClient, msg *pkgapp.WebSocketMessage) {
	params := &dto.SyncPageAckRequest{}
	valid, errs := c.BindAndValidWithAction(msg.Type, msg.Data, params)
	if !valid {
		h.respondErrorWithData(c, code.ErrorInvalidParams.WithDetails(errs.ErrorsToString()), errs, errs.MapsToString(), "websocket_router.folder.FolderSyncPageAck.BindAndValid", msg)
		return
	}

	entry, ok := syncDownloadGet(c.User.UID, params.Context, "folder")
	if !ok {
		handleSyncPageAckNotFound(h.App.Logger(), "FolderSyncPageAck", c.TraceID, params.Context)
		return
	}

	handlePageAck(c, entry, params.PageIndex, "folder", h.App.Logger(), c.TraceID)
}

// FolderModify handles folder modification/creation
func (h *FolderWSHandler) FolderModify(c *pkgapp.WebsocketClient, msg *pkgapp.WebSocketMessage) {
	params := &dto.FolderCreateRequest{}
	valid, errs := c.BindAndValidWithAction(msg.Type, msg.Data, params)
	if !valid {
		h.respondErrorWithData(c, code.ErrorInvalidParams.WithDetails(errs.ErrorsToString()), errs, errs.MapsToString(), "websocket_router.folder.FolderModify.BindAndValid", msg)
		return
	}
	if !validateClientOpID(c, msg, params.ClientOpID, params.Vault, params.Context, params.Path) {
		return
	}
	params.Path, params.PathHash = normalizePathAndHash(params.Path, params.PathHash)

	uid := c.User.UID
	folder, err := h.App.GetFolderService(c.ClientType(), c.ClientName(), c.ClientVersion()).UpdateOrCreate(c.Context(), uid, params)
	if err != nil {
		h.respondError(c, code.ErrorFolderModifyOrCreateFailed, err, "websocket_router.folder.FolderModify.UpdateOrCreate", msg)
		return
	}

	folderRev := computeTextRevision(folder.UpdatedTimestamp, folder.Mtime, "")
	c.ToResponse(code.Success.WithData(dto.FolderModifyAckMessage{
		LastTime:   folder.UpdatedTimestamp,
		Path:       folder.Path,
		PathHash:   folder.PathHash,
		ClientOpID: params.ClientOpID,
		Revision:   folderRev,
	}).WithVault(params.Vault).WithContext(params.Context), string(FolderModifyAck))
	c.BroadcastResponse(code.Success.WithData(
		dto.FolderSyncModifyMessage{
			Path:             folder.Path,
			PathHash:         folder.PathHash,
			Ctime:            folder.Ctime,
			Mtime:            folder.Mtime,
			UpdatedTimestamp: folder.UpdatedTimestamp,
			Revision:         folderRev,
		},
	).WithVault(params.Vault), true, FolderSyncModify)
}

// FolderDelete handles folder deletion
// 删除
func (h *FolderWSHandler) FolderDelete(c *pkgapp.WebsocketClient, msg *pkgapp.WebSocketMessage) {
	params := &dto.FolderDeleteRequest{}
	valid, errs := c.BindAndValidWithAction(msg.Type, msg.Data, params)
	if !valid {
		h.respondErrorWithData(c, code.ErrorInvalidParams.WithDetails(errs.ErrorsToString()), errs, errs.MapsToString(), "websocket_router.folder.FolderDelete.BindAndValid", msg)
		return
	}
	if !validateClientOpID(c, msg, params.ClientOpID, params.Vault, params.Context, params.Path) {
		return
	}
	params.Path, params.PathHash = normalizePathAndHash(params.Path, params.PathHash)

	uid := c.User.UID
	folder, err := h.App.GetFolderService(c.ClientType(), c.ClientName(), c.ClientVersion()).Delete(c.Context(), uid, params)
	if err != nil {
		h.respondError(c, code.ErrorFolderDeleteFailed, err, "websocket_router.folder.FolderDelete.Delete", msg)
		return
	}

	c.ToResponse(code.Success.WithData(dto.FolderDeleteAckMessage{
		LastTime:   folder.UpdatedTimestamp,
		Path:       folder.Path,
		PathHash:   folder.PathHash,
		ClientOpID: params.ClientOpID,
		Revision:   computeTombstoneRevision(folder.UpdatedTimestamp),
	}).WithVault(params.Vault).WithContext(params.Context), string(FolderDeleteAck))
	// 记录不存在或已删除（幂等重复删除）：只回 Ack，不广播，避免向其他设备重复下发删除
	if folder.Unchanged {
		return
	}
	c.BroadcastResponse(code.Success.WithData(
		dto.FolderSyncDeleteMessage{
			Path:             folder.Path,
			PathHash:         folder.PathHash,
			Ctime:            folder.Ctime,
			Mtime:            folder.Mtime,
			UpdatedTimestamp: folder.UpdatedTimestamp,
		},
	).WithVault(params.Vault), true, FolderSyncDelete)
}

// FolderRename handles folder renaming
// 重命名文件夹
func (h *FolderWSHandler) FolderRename(c *pkgapp.WebsocketClient, msg *pkgapp.WebSocketMessage) {
	params := &dto.FolderRenameRequest{}
	valid, errs := c.BindAndValidWithAction(msg.Type, msg.Data, params)
	if !valid {
		h.respondErrorWithData(c, code.ErrorInvalidParams.WithDetails(errs.ErrorsToString()), errs, errs.MapsToString(), "websocket_router.folder.FolderRename.BindAndValid", msg)
		return
	}
	if !validateClientOpID(c, msg, params.ClientOpID, params.Vault, params.Context, params.Path) {
		return
	}
	params.Path, params.PathHash = normalizePathAndHash(params.Path, params.PathHash)
	params.OldPath, params.OldPathHash = normalizePathAndHash(params.OldPath, params.OldPathHash)

	uid := c.User.UID
	folderSvc := h.App.GetFolderService(c.ClientType(), c.ClientName(), c.ClientVersion())
	oldFolder, newFolder, err := folderSvc.Rename(c.Context(), uid, params)
	if err != nil {
		h.respondError(c, code.ErrorFolderRenameFailed, err, "websocket_router.folder.FolderRename.Rename", msg)
		return
	}

	folderRev := computeTextRevision(newFolder.UpdatedTimestamp, newFolder.Mtime, "")
	c.ToResponse(code.Success.WithData(dto.FolderRenameAckMessage{
		LastTime:   newFolder.UpdatedTimestamp,
		Path:       newFolder.Path,
		PathHash:   newFolder.PathHash,
		ClientOpID: params.ClientOpID,
		Revision:   folderRev,
	}).WithVault(params.Vault).WithContext(params.Context), string(FolderRenameAck))

	// 如果 oldFolder 为空，说明是新增文件夹
	if oldFolder == nil {
		c.BroadcastResponse(code.Success.WithData(
			dto.FolderSyncModifyMessage{
				Path:             newFolder.Path,
				PathHash:         newFolder.PathHash,
				Ctime:            newFolder.Ctime,
				Mtime:            newFolder.Mtime,
				UpdatedTimestamp: newFolder.UpdatedTimestamp,
				Revision:         folderRev,
			},
		).WithVault(params.Vault), true, FolderSyncModify)
		return
	}

	c.BroadcastResponse(code.Success.WithData(dto.FolderSyncRenameMessage{
		Path:             newFolder.Path,
		PathHash:         newFolder.PathHash,
		Ctime:            newFolder.Ctime,
		Mtime:            newFolder.Mtime,
		OldPath:          oldFolder.Path,
		OldPathHash:      oldFolder.PathHash,
		UpdatedTimestamp: newFolder.UpdatedTimestamp,
		Revision:         folderRev,
	}).WithVault(params.Vault), true, FolderSyncRename)
}
