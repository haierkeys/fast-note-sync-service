package websocket_router

import (
	"errors"

	"github.com/haierkeys/fast-note-sync-service/internal/app"
	"github.com/haierkeys/fast-note-sync-service/internal/dto"
	"github.com/haierkeys/fast-note-sync-service/internal/synccursor"
	pkgapp "github.com/haierkeys/fast-note-sync-service/pkg/app"
	"github.com/haierkeys/fast-note-sync-service/pkg/code"
	"github.com/haierkeys/fast-note-sync-service/pkg/convert"
	"github.com/haierkeys/fast-note-sync-service/pkg/logger"
	"github.com/haierkeys/fast-note-sync-service/pkg/safego"
	"github.com/haierkeys/fast-note-sync-service/pkg/util"
	"go.uber.org/zap"
)

// SettingWSHandler WebSocket setting handler
// SettingWSHandler WebSocket 配置处理器
// Uses App Container to inject dependencies
// 使用 App Container 注入依赖
type SettingWSHandler struct {
	*WSHandler
}

// NewSettingWSHandler creates SettingWSHandler instance
// NewSettingWSHandler 创建 SettingWSHandler 实例
func NewSettingWSHandler(a *app.App) *SettingWSHandler {
	return &SettingWSHandler{
		WSHandler: NewWSHandler(a),
	}
}

// SettingModify handles setting modification messages
// SettingModify 处理配置修改消息
func (h *SettingWSHandler) SettingModify(c *pkgapp.WebsocketClient, msg *pkgapp.WebSocketMessage) {
	params := &dto.SettingModifyOrCreateRequest{}
	valid, errs := c.BindAndValidWithAction(msg.Type, msg.Data, params)
	if !valid {
		h.respondErrorWithData(c, code.ErrorInvalidParams.WithDetails(errs.ErrorsToString()), errs, errs.MapsToString(), "websocket_router.setting.SettingModify.BindAndValid", msg)
		return
	}
	if !validateClientOpID(c, msg, params.ClientOpID, params.Vault, params.Context, params.Path) {
		return
	}
	params.Path, params.PathHash = normalizePathAndHash(params.Path, params.PathHash)

	// Silently ignore OS junk files with LastTime: 0 Ack without advancing the sync cursor.
	// 静默忽略系统垃圾文件并回 LastTime: 0 的 Ack，不推进同步游标。
	if h.rejectsSystemJunk(params.Path) {
		h.logSystemJunkIgnored(c, "SettingModify", params.Path)
		c.ToResponse(code.Success.WithData(dto.SettingModifyAckMessage{
			ClientOpID: params.ClientOpID,
			Path:       params.Path,
			PathHash:   params.PathHash,
		}).WithVault(params.Vault).WithContext(params.Context), string(SettingModifyAck))
		return
	}

	ctx := c.Context()

	pkgapp.NoteModifyLog(c.TraceID, c.User.UID, "SettingModify", params.Path, params.Vault)

	h.App.VaultService.GetOrCreate(ctx, c.User.UID, params.Vault)

	settingSvc := h.App.GetSettingService(c.ClientType(), c.ClientName(), c.ClientVersion())

	checkParams := convert.StructAssign(params, &dto.SettingUpdateCheckRequest{}).(*dto.SettingUpdateCheckRequest)
	updateMode, settingCheck, err := settingSvc.UpdateCheck(ctx, c.User.UID, checkParams)
	if err != nil {
		h.respondError(c, code.ErrorSettingModifyOrCreateFailed, err, "websocket_router.setting.SettingModify.UpdateCheck", msg)
		return
	}

	switch updateMode {
	case "UpdateContent", "Create":
		_, setting, err := settingSvc.ModifyOrCreate(ctx, c.User.UID, params, true)
		if err != nil {
			h.respondError(c, code.ErrorSettingModifyOrCreateFailed, err, "websocket_router.setting.SettingModify.ModifyOrCreate", msg)
			return
		}

		settingRev := computeTextRevision(setting.UpdatedTimestamp, setting.Mtime, setting.Content)
		c.ToResponse(code.Success.WithData(dto.SettingModifyAckMessage{
			LastTime:   setting.UpdatedTimestamp,
			Path:       setting.Path,
			PathHash:   setting.PathHash,
			ClientOpID: params.ClientOpID,
			Revision:   settingRev,
		}).WithVault(params.Vault).WithContext(params.Context), string(SettingModifyAck))
		c.BroadcastResponse(code.Success.WithData(
			dto.SettingSyncModifyMessage{
				Vault:            params.Vault,
				Path:             setting.Path,
				PathHash:         setting.PathHash,
				Content:          setting.Content,
				ContentHash:      setting.ContentHash,
				Ctime:            setting.Ctime,
				Mtime:            setting.Mtime,
				UpdatedTimestamp: setting.UpdatedTimestamp,
				Revision:         settingRev,
			},
		).WithVault(params.Vault), true, SettingSyncModify)
		return

	case "UpdateMtime":
		if settingCheck == nil {
			c.ToResponse(code.SuccessNoUpdate.WithData(dto.SettingModifyAckMessage{
				LastTime:   params.Mtime,
				Path:       params.Path,
				PathHash:   params.PathHash,
				ClientOpID: params.ClientOpID,
			}).WithVault(params.Vault).WithContext(params.Context), string(SettingModifyAck))
			return
		}
		c.ToResponse(code.Success.WithData(dto.SettingModifyAckMessage{
			LastTime:   settingCheck.UpdatedTimestamp,
			Path:       settingCheck.Path,
			PathHash:   settingCheck.PathHash,
			ClientOpID: params.ClientOpID,
			Revision:   computeTextRevision(settingCheck.UpdatedTimestamp, settingCheck.Mtime, settingCheck.Content),
		}).WithVault(params.Vault).WithContext(params.Context), string(SettingModifyAck))
		return
	default:
		// Use server's settingCheck.UpdatedTimestamp rather than client's params.Mtime
		lastTime := params.Mtime
		var settingRev string
		if settingCheck != nil {
			lastTime = settingCheck.UpdatedTimestamp
			if checkParams.Mtime <= settingCheck.Mtime {
				settingRev = computeTextRevision(settingCheck.UpdatedTimestamp, settingCheck.Mtime, settingCheck.Content)
			}
		}
		c.ToResponse(code.SuccessNoUpdate.WithData(dto.SettingModifyAckMessage{
			LastTime:   lastTime,
			Path:       params.Path,
			PathHash:   params.PathHash,
			ClientOpID: params.ClientOpID,
			Revision:   settingRev,
		}).WithVault(params.Vault).WithContext(params.Context), string(SettingModifyAck))
		return
	}
}

// SettingModifyCheck checks the necessity of setting modification
// SettingModifyCheck 检查配置修改必要性
func (h *SettingWSHandler) SettingModifyCheck(c *pkgapp.WebsocketClient, msg *pkgapp.WebSocketMessage) {
	params := &dto.SettingUpdateCheckRequest{}
	valid, errs := c.BindAndValidWithAction(msg.Type, msg.Data, params)
	if !valid {
		h.respondErrorWithData(c, code.ErrorInvalidParams.WithDetails(errs.ErrorsToString()), errs, errs.MapsToString(), "websocket_router.setting.SettingModifyCheck.BindAndValid", msg)
		return
	}
	params.Path, params.PathHash = normalizePathAndHash(params.Path, params.PathHash)
	msgCtx, _, _ := extractMsgMeta(c.UseProtobuf(), msg.Type, msg.Data)
	withMeta := func(resp *code.Code) *code.Code {
		resp = resp.WithVault(params.Vault)
		if msgCtx != "" {
			resp = resp.WithContext(msgCtx)
		}
		return resp
	}

	// Silently return SuccessNoUpdate for OS junk files instead of asking the client to upload.
	// 对系统垃圾文件静默返回 SuccessNoUpdate，不要求客户端上传。
	if h.rejectsSystemJunk(params.Path) {
		h.logSystemJunkIgnored(c, "SettingModifyCheck", params.Path)
		c.ToResponse(code.SuccessNoUpdate.WithVault(params.Vault))
		return
	}

	ctx := c.Context()

	pkgapp.NoteModifyLog(c.TraceID, c.User.UID, "SettingModifyCheck", params.Path, params.Vault)

	h.App.VaultService.GetOrCreate(ctx, c.User.UID, params.Vault)

	settingSvc := h.App.GetSettingService(c.ClientType(), c.ClientName(), c.ClientVersion())

	updateMode, settingCheck, err := settingSvc.UpdateCheck(ctx, c.User.UID, params)
	if err != nil {
		h.respondError(c, code.ErrorSettingUpdateCheckFailed, err, "websocket_router.setting.SettingModifyCheck.UpdateCheck", msg)
		return
	}

	switch updateMode {
	case "UpdateContent", "Create":
		// Use params.Path instead of settingCheck (which is nil on Create, #504)
		c.ToResponse(withMeta(code.Success.WithData(
			dto.SettingSyncNeedUploadMessage{
				Path: params.Path,
			},
		)), SettingSyncNeedUpload)
		return
	case "UpdateMtime":
		if settingCheck == nil {
			c.ToResponse(withMeta(code.SuccessNoUpdate))
			return
		}
		c.ToResponse(withMeta(code.Success.WithData(
			dto.SettingSyncMtimeMessage{
				Path:             settingCheck.Path,
				Ctime:            settingCheck.Ctime,
				Mtime:            settingCheck.Mtime,
				UpdatedTimestamp: settingCheck.UpdatedTimestamp,
				Revision:         computeTextRevision(settingCheck.UpdatedTimestamp, settingCheck.Mtime, settingCheck.Content),
			},
		)), SettingSyncMtime)
		return
	default:
		c.ToResponse(withMeta(code.SuccessNoUpdate))
		return
	}
}

// SettingDelete handles setting deletion messages
// SettingDelete 处理配置删除消息
func (h *SettingWSHandler) SettingDelete(c *pkgapp.WebsocketClient, msg *pkgapp.WebSocketMessage) {
	params := &dto.SettingDeleteRequest{}
	valid, errs := c.BindAndValidWithAction(msg.Type, msg.Data, params)
	if !valid {
		h.respondErrorWithData(c, code.ErrorInvalidParams.WithDetails(errs.ErrorsToString()), errs, errs.MapsToString(), "websocket_router.setting.SettingDelete.BindAndValid", msg)
		return
	}
	if !validateClientOpID(c, msg, params.ClientOpID, params.Vault, params.Context, params.Path) {
		return
	}
	params.Path, params.PathHash = normalizePathAndHash(params.Path, params.PathHash)

	ctx := c.Context()

	pkgapp.NoteModifyLog(c.TraceID, c.User.UID, "SettingDelete", params.Path, params.Vault)

	h.App.VaultService.GetOrCreate(ctx, c.User.UID, params.Vault)

	settingSvc := h.App.GetSettingService(c.ClientType(), c.ClientName(), c.ClientVersion())

	setting, err := settingSvc.Delete(ctx, c.User.UID, params)
	if err != nil {
		h.respondError(c, code.ErrorSettingDeleteFailed, err, "websocket_router.setting.SettingDelete.Delete", msg)
		return
	}

	settingDelRev := computeTombstoneRevision(setting.UpdatedTimestamp)
	c.ToResponse(code.Success.WithData(dto.SettingDeleteAckMessage{
		LastTime:   setting.UpdatedTimestamp,
		Path:       setting.Path,
		PathHash:   setting.PathHash,
		ClientOpID: params.ClientOpID,
		Revision:   settingDelRev,
	}).WithVault(params.Vault).WithContext(params.Context), string(SettingDeleteAck))
	// 记录不存在或已删除（幂等重复删除）：只回 Ack，不广播，避免向其他设备重复下发删除
	if setting.Unchanged {
		return
	}
	c.BroadcastResponse(code.Success.WithData(
		dto.SettingSyncDeleteMessage{
			Path:             setting.Path,
			PathHash:         setting.PathHash,
			Ctime:            setting.Ctime,
			Mtime:            setting.Mtime,
			UpdatedTimestamp: setting.UpdatedTimestamp,
			Revision:         settingDelRev,
		},
	).WithVault(params.Vault), true, SettingSyncDelete)
}

// SettingSync handles setting synchronization messages
// SettingSync 处理配置同步消息
func (h *SettingWSHandler) SettingSync(c *pkgapp.WebsocketClient, msg *pkgapp.WebSocketMessage) {
	params := &dto.SettingSyncRequest{}
	valid, errs := c.BindAndValidWithAction(msg.Type, msg.Data, params)
	if !valid {
		h.respondErrorWithData(c, code.ErrorInvalidParams.WithDetails(errs.ErrorsToString()), errs, errs.MapsToString(), "websocket_router.setting.SettingSync.BindAndValid", msg)
		return
	}
	if cfg := h.App.Config(); cfg != nil && cfg.Server.RequireResourceCommit && len(params.DelSettings) > 0 {
		c.ToResponse(code.ErrorInvalidParams.WithDetails("STRICT_SYNC_READ_ONLY").WithContext(params.Context).WithVault(params.Vault), msg.Type)
		return
	}

	// 分批协议快速路径：totalBatches <= 1 时直接执行，无需缓存归集
	// Fast path: totalBatches <= 1 means single batch, skip cache accumulation
	if params.TotalBatches > 1 {
		uid := c.User.UID
		entry, created := syncBatchGetOrCreate(uid, params.Context, "setting", params.TotalBatches)
		if created {
			h.App.Logger().Debug("websocket_router.setting.SettingSync: created new batch cache entry",
				zap.String(logger.FieldTraceID, c.TraceID),
				zap.String("context", params.Context),
				zap.Int("batchIndex", params.BatchIndex),
				zap.Int("totalBatches", params.TotalBatches))
		}

		items := make([]interface{}, len(params.Settings))
		for i, s := range params.Settings {
			items[i] = s
		}
		delItems := make([]interface{}, len(params.DelSettings))
		for i, ds := range params.DelSettings {
			delItems[i] = ds
		}
		missingItems := make([]interface{}, len(params.MissingSettings))
		for i, ms := range params.MissingSettings {
			missingItems[i] = ms
		}

		ready, rawItems, rawDelItems, rawMissingItems := entry.collectBatch(
			uid, params.Context, "setting", params.BatchIndex, items, delItems, missingItems,
		)

		// 无条件先回 BatchAck（含集齐的最后一批）
		c.ToResponse(code.Success.WithData(map[string]interface{}{
			"context":    params.Context,
			"batchIndex": params.BatchIndex,
		}).WithVault(params.Vault).WithContext(params.Context), SettingSyncBatchAck)

		if !ready {
			return
		}

		allSettings := make([]dto.SettingSyncCheckRequest, 0, len(rawItems))
		for _, item := range rawItems {
			allSettings = append(allSettings, item.(dto.SettingSyncCheckRequest))
		}
		params.Settings = allSettings

		allDelSettings := make([]dto.SettingSyncDelSetting, 0, len(rawDelItems))
		for _, item := range rawDelItems {
			allDelSettings = append(allDelSettings, item.(dto.SettingSyncDelSetting))
		}
		params.DelSettings = allDelSettings

		allMissingSettings := make([]dto.SettingSyncDelSetting, 0, len(rawMissingItems))
		for _, item := range rawMissingItems {
			allMissingSettings = append(allMissingSettings, item.(dto.SettingSyncDelSetting))
		}
		params.MissingSettings = allMissingSettings
	}

	h.doSettingSync(c, params)
}

func (h *SettingWSHandler) doSettingSync(c *pkgapp.WebsocketClient, params *dto.SettingSyncRequest) {
	syncDownloadDropStale(connDoneChan(c), "setting", params.Context)
	ctx := c.Context()

	// Normalize all incoming paths (#451)
	for i := range params.Settings {
		params.Settings[i].Path, params.Settings[i].PathHash = normalizePathAndHash(params.Settings[i].Path, params.Settings[i].PathHash)
	}
	for i := range params.DelSettings {
		params.DelSettings[i].Path, params.DelSettings[i].PathHash = normalizePathAndHash(params.DelSettings[i].Path, params.DelSettings[i].PathHash)
	}
	for i := range params.MissingSettings {
		params.MissingSettings[i].Path, params.MissingSettings[i].PathHash = normalizePathAndHash(params.MissingSettings[i].Path, params.MissingSettings[i].PathHash)
	}

	pkgapp.NoteModifyLog(c.TraceID, c.User.UID, "SettingSync", "", params.Vault)

	resolveVault := h.App.VaultService.GetOrCreate
	if cfg := h.App.Config(); cfg != nil && cfg.Server.RequireResourceCommit {
		resolveVault = h.App.VaultService.GetByName
	}
	if _, err := resolveVault(ctx, c.User.UID, params.Vault); err != nil {
		h.respondErrorWithMeta(c, code.ErrorVaultNotFound, err, "Sync.ResolveVault", SettingReceiveSync, params.Vault, params.Context, "")
		return
	}

	settingSvc := h.App.GetSettingService(c.ClientType(), c.ClientName(), c.ClientVersion())

	// Record sync start time before querying to avoid missing writes that occur during query processing.
	syncStartTime := synccursor.BeforeRead(c.User.UID)

	list, err := settingSvc.Sync(ctx, c.User.UID, params)
	if err != nil {
		h.respondErrorWithMeta(c, code.ErrorSettingListFailed, err, "websocket_router.setting.SettingSync.Sync", SettingReceiveSync, params.Vault, params.Context, "")
		return
	}

	cSettings := make(map[string]dto.SettingSyncCheckRequest, len(params.Settings))
	cSettingsKeys := make(map[string]struct{}, len(params.Settings))
	for _, s := range params.Settings {
		cSettings[s.PathHash] = s
		cSettingsKeys[s.PathHash] = struct{}{}
	}

	var messageQueue []dto.WSQueuedMessage

	var lastTime int64
	var needUploadCount int64
	var needModifyCount int64
	var needSyncMtimeCount int64
	var needDeleteCount int64

	cDelSettingsKeys := make(map[string]struct{})

	hasWritePermission := pkgapp.VerifyPermissions(c.GetScope(), "ws", c.ClientType(), "config_w")

	// Handle settings deleted by client
	if len(params.DelSettings) > 0 {
		if !hasWritePermission {
			h.App.Logger().Warn("websocket_router.setting.SettingSync: permission denied for deletion batch",
				zap.String(logger.FieldTraceID, c.TraceID),
				zap.Int64(logger.FieldUID, c.User.UID),
				zap.Int("count", len(params.DelSettings)))
		} else {
			for _, delSetting := range params.DelSettings {
				// Check if setting exists before deleting
				getCheckParams := &dto.SettingGetRequest{
					Vault:    params.Vault,
					PathHash: delSetting.PathHash,
				}
				checkSetting, err := settingSvc.Get(ctx, c.User.UID, getCheckParams)

				if err != nil && !errors.Is(err, code.ErrorSettingNotFound) {
					h.respondErrorWithMeta(c, code.ErrorSettingDeleteFailed, err, "SettingSync.CheckDelete", SettingReceiveSync, params.Vault, params.Context, delSetting.Path)
					return
				}
				if err == nil && checkSetting != nil && checkSetting.Action != "delete" {
					delParams := &dto.SettingDeleteRequest{
						Vault:    params.Vault,
						Path:     delSetting.Path,
						PathHash: delSetting.PathHash,
					}
					setting, err := settingSvc.Delete(ctx, c.User.UID, delParams)
					if err != nil {
						h.respondErrorWithMeta(c, code.ErrorSettingDeleteFailed, err, "SettingSync.Delete", SettingReceiveSync, params.Vault, params.Context, delSetting.Path)
						return
					}

					// 记录客户端已主动删除的 PathHash,避免重复下发
					cDelSettingsKeys[delSetting.PathHash] = struct{}{}

					// Broadcast deletion to other clients asynchronously with complete fields
					if setting.Unchanged {
						continue
					}
					delMsg := dto.SettingSyncDeleteMessage{
						Path:             setting.Path,
						PathHash:         setting.PathHash,
						Ctime:            setting.Ctime,
						Mtime:            setting.Mtime,
						UpdatedTimestamp: setting.UpdatedTimestamp,
						Revision:         computeTombstoneRevision(setting.UpdatedTimestamp),
					}
					vaultName := params.Vault
					safego.Go(h.App.Logger(), func() {
						c.BroadcastResponse(code.Success.WithData(delMsg).WithVault(vaultName), true, SettingSyncDelete)
					})
				} else {
					// Record exclusion only; do NOT broadcast blind delete with UpdatedTimestamp: 0 (#514)
					h.App.Logger().Debug("websocket_router.setting.SettingSync: deleted setting not found or already deleted on server, skipping blind delete broadcast",
						zap.String(logger.FieldTraceID, c.TraceID),
						zap.String("pathHash", delSetting.PathHash))
					cDelSettingsKeys[delSetting.PathHash] = struct{}{}
				}
			}
		}
	}

	// Handle settings missing on client (only for incremental sync)
	if params.LastTime > 0 && len(params.MissingSettings) > 0 {
		for _, missingSetting := range params.MissingSettings {
			getParams := &dto.SettingGetRequest{
				Vault:    params.Vault,
				PathHash: missingSetting.PathHash,
			}
			setting, err := settingSvc.Get(ctx, c.User.UID, getParams)
			if err != nil {
				if errors.Is(err, code.ErrorSettingNotFound) {
					continue
				}
				h.respondErrorWithMeta(c, code.ErrorSettingGetFailed, err, "SettingSync.GetMissing", SettingReceiveSync, params.Vault, params.Context, missingSetting.Path)
				return
			}

			if setting != nil && setting.Action != "delete" {
				messageQueue = append(messageQueue, dto.WSQueuedMessage{
					Context: params.Context,
					Action:  SettingSyncModify,
					Data: dto.SettingSyncModifyMessage{
						Vault:            params.Vault,
						Path:             setting.Path,
						PathHash:         setting.PathHash,
						Content:          setting.Content,
						ContentHash:      setting.ContentHash,
						Ctime:            setting.Ctime,
						Mtime:            setting.Mtime,
						UpdatedTimestamp: setting.UpdatedTimestamp,
						Revision:         computeTextRevision(setting.UpdatedTimestamp, setting.Mtime, setting.Content),
					},
				})
				needModifyCount++
				cDelSettingsKeys[setting.PathHash] = struct{}{}
			}
		}
	}

	for _, s := range list {
		// 如果该配置是客户端刚才通过参数告知删除的,则跳过下发
		if _, ok := cDelSettingsKeys[s.PathHash]; ok {
			continue
		}

		if s.Action == "delete" {
			_, clientHas := cSettings[s.PathHash]
			if clientHas {
				delete(cSettingsKeys, s.PathHash)
			}
			// Full sync (LastTime == 0): only emit SettingSyncDelete for settings actually present on the client (#471)
			if c.ProtoVersion >= 2 && params.LastTime == 0 && !clientHas {
				continue
			}
			messageQueue = append(messageQueue, dto.WSQueuedMessage{
				Context: params.Context,
				Action:  SettingSyncDelete,
				Data: dto.SettingSyncDeleteMessage{
					Path:             s.Path,
					PathHash:         s.PathHash,
					Ctime:            s.Ctime,
					Mtime:            s.Mtime,
					UpdatedTimestamp: s.UpdatedTimestamp,
					Revision:         computeTombstoneRevision(s.UpdatedTimestamp),
				},
			})
			needDeleteCount++
		} else {
			if cSetting, ok := cSettings[s.PathHash]; ok {
				delete(cSettingsKeys, s.PathHash)
				sameContent := util.SettingHashMatches(s.ContentHash, s.Content, cSetting.ContentHash)
				if sameContent && s.Mtime == cSetting.Mtime {
					continue
				}
				// 强制覆盖连接端
				if params.Cover {
					messageQueue = append(messageQueue, dto.WSQueuedMessage{
						Context: params.Context,
						Action:  SettingSyncModify,
						Data: dto.SettingSyncModifyMessage{
							Vault:            params.Vault,
							Path:             s.Path,
							PathHash:         s.PathHash,
							Content:          s.Content,
							ContentHash:      s.ContentHash,
							Ctime:            s.Ctime,
							Mtime:            s.Mtime,
							UpdatedTimestamp: s.UpdatedTimestamp,
							Revision:         computeTextRevision(s.UpdatedTimestamp, s.Mtime, s.Content),
						},
					})
					needModifyCount++
					continue
				}
				if !sameContent {
					if s.Mtime >= cSetting.Mtime {
						messageQueue = append(messageQueue, dto.WSQueuedMessage{
							Context: params.Context,
							Action:  SettingSyncModify,
							Data: dto.SettingSyncModifyMessage{
								Vault:            params.Vault,
								Path:             s.Path,
								PathHash:         s.PathHash,
								Content:          s.Content,
								ContentHash:      s.ContentHash,
								Ctime:            s.Ctime,
								Mtime:            s.Mtime,
								UpdatedTimestamp: s.UpdatedTimestamp,
								Revision:         computeTextRevision(s.UpdatedTimestamp, s.Mtime, s.Content),
							},
						})
						needModifyCount++
					} else {
						if hasWritePermission && h.requestUpload(s.Path) {
							messageQueue = append(messageQueue, dto.WSQueuedMessage{
								Context: params.Context,
								Action:  SettingSyncNeedUpload,
								Data: dto.SettingSyncNeedUploadMessage{
									Path: s.Path,
								},
							})
							needUploadCount++
						} else {
							h.App.Logger().Warn("websocket_router.setting.SettingSync: permission denied for upload",
								zap.String(logger.FieldTraceID, c.TraceID),
								zap.Int64(logger.FieldUID, c.User.UID),
								zap.String(logger.FieldPath, s.Path))
						}
					}
				} else {
					messageQueue = append(messageQueue, dto.WSQueuedMessage{
						Context: params.Context,
						Action:  SettingSyncMtime,
						Data: dto.SettingSyncMtimeMessage{
							Path:             s.Path,
							Ctime:            s.Ctime,
							Mtime:            s.Mtime,
							UpdatedTimestamp: s.UpdatedTimestamp,
							Revision:         computeTextRevision(s.UpdatedTimestamp, s.Mtime, s.Content),
						},
					})
					needSyncMtimeCount++
				}
			} else {
				messageQueue = append(messageQueue, dto.WSQueuedMessage{
					Context: params.Context,
					Action:  SettingSyncModify,
					Data: dto.SettingSyncModifyMessage{
						Vault:            params.Vault,
						Path:             s.Path,
						PathHash:         s.PathHash,
						Content:          s.Content,
						ContentHash:      s.ContentHash,
						Ctime:            s.Ctime,
						Mtime:            s.Mtime,
						UpdatedTimestamp: s.UpdatedTimestamp,
						Revision:         computeTextRevision(s.UpdatedTimestamp, s.Mtime, s.Content),
					},
				})
				needModifyCount++
			}
		}
	}

	// Use syncStartTime (recorded before query) as lastTime to prevent writes that occurred
	// during query processing from being permanently missed on the next incremental sync.
	lastTime = syncStartTime
	for pathHash := range cSettingsKeys {
		s := cSettings[pathHash]
		if hasWritePermission && h.requestUpload(s.Path) {
			messageQueue = append(messageQueue, dto.WSQueuedMessage{
				Context: params.Context,
				Action:  SettingSyncNeedUpload,
				Data:    dto.SettingSyncNeedUploadMessage{Path: s.Path},
			})
			needUploadCount++
		} else {
			h.App.Logger().Warn("websocket_router.setting.SettingSync: permission denied for upload",
				zap.String(logger.FieldTraceID, c.TraceID),
				zap.Int64(logger.FieldUID, c.User.UID),
				zap.String(logger.FieldPath, s.Path))
		}
	}

	// Store paginated download entry BEFORE sending SettingSyncEnd to eliminate TOCTOU race (#498)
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
			UID:          c.User.UID,
			Context:      params.Context,
			TypeName:     "setting",
			Vault:        params.Vault,
			MessageQueue: messageQueue,
			PageSize:     pageSize,
			Window:       window,
			ConnDone:     connDoneChan(c),
		}
		syncDownloadStore(c.User.UID, params.Context, "setting", entry)
	}

	// Send SettingSyncEnd message
	c.ToResponse(code.Success.WithData(
		dto.SettingSyncEndMessage{
			LastTime:           lastTime,
			NeedUploadCount:    needUploadCount,
			NeedModifyCount:    needModifyCount,
			NeedSyncMtimeCount: needSyncMtimeCount,
			NeedDeleteCount:    needDeleteCount,
		},
	).WithVault(params.Vault).WithContext(params.Context), SettingSyncEnd)
}

// SettingSyncPageAck handles WebSocket messages for client page ACK
// SettingSyncPageAck 处理客户端发来的分页下载 ACK 消息
func (h *SettingWSHandler) SettingSyncPageAck(c *pkgapp.WebsocketClient, msg *pkgapp.WebSocketMessage) {
	params := &dto.SyncPageAckRequest{}
	valid, errs := c.BindAndValidWithAction(msg.Type, msg.Data, params)
	if !valid {
		h.respondErrorWithData(c, code.ErrorInvalidParams.WithDetails(errs.ErrorsToString()), errs, errs.MapsToString(), "websocket_router.setting.SettingSyncPageAck.BindAndValid", msg)
		return
	}

	entry, ok := syncDownloadGet(c.User.UID, params.Context, "setting")
	if !ok {
		handleSyncPageAckNotFound(h.App.Logger(), "SettingSyncPageAck", c.TraceID, params.Context)
		return
	}

	handlePageAck(c, entry, params.PageIndex, "setting", h.App.Logger(), c.TraceID)
}

// SettingClear handles clear all settings messages
// SettingClear 处理清理所有配置消息
func (h *SettingWSHandler) SettingClear(c *pkgapp.WebsocketClient, msg *pkgapp.WebSocketMessage) {
	params := &dto.SettingClearRequest{}
	valid, errs := c.BindAndValidWithAction(msg.Type, msg.Data, params)
	if !valid {
		h.respondErrorWithData(c, code.ErrorInvalidParams.WithDetails(errs.ErrorsToString()), errs, errs.MapsToString(), "websocket_router.setting.SettingClear.BindAndValid", msg)
		return
	}

	ctx := c.Context()

	pkgapp.NoteModifyLog(c.TraceID, c.User.UID, "SettingClear", "", params.Vault)

	err := h.App.GetSettingService(c.ClientType(), c.ClientName(), c.ClientVersion()).ClearByVault(ctx, c.User.UID, params.Vault)
	if err != nil {
		h.respondError(c, code.ErrorSettingDeleteFailed, err, "websocket_router.setting.SettingClear.ClearByVault", msg)
		return
	}

	// Broadcast clearing to other clients with vault info
	c.BroadcastResponse(code.Success.WithData(nil).WithVault(params.Vault), false, SettingSyncClear)
}

// SettingRePush handles setting missing pull request
// SettingRePush 处理配置缺失请求拉取
func (h *SettingWSHandler) SettingRePush(c *pkgapp.WebsocketClient, msg *pkgapp.WebSocketMessage) {
	params := &dto.SettingGetRequest{}
	valid, errs := c.BindAndValidWithAction(msg.Type, msg.Data, params)
	if !valid {
		h.respondErrorWithData(c, code.ErrorInvalidParams.WithDetails(errs.ErrorsToString()), errs, errs.MapsToString(), "websocket_router.setting.SettingRePush.BindAndValid", msg)
		return
	}
	params.Path, params.PathHash = normalizePathAndHash(params.Path, params.PathHash)

	pkgapp.NoteModifyLog(c.TraceID, c.User.UID, "SettingRePush", params.Path, params.Vault)

	ctx := c.Context()
	h.App.VaultService.GetOrCreate(ctx, c.User.UID, params.Vault)

	setting, err := h.App.GetSettingService(c.ClientType(), c.ClientName(), c.ClientVersion()).Get(ctx, c.User.UID, params)
	if err != nil {
		h.App.Logger().Debug("websocket_router.setting.SettingRePush.Get: record not found or error, proceeding to send delete",
			zap.String(logger.FieldTraceID, c.TraceID),
			zap.Error(err))
	}

	if setting != nil && setting.Action != "delete" {
		c.ToResponse(code.Success.WithData(
			dto.SettingSyncModifyMessage{
				Vault:            params.Vault,
				Path:             setting.Path,
				PathHash:         setting.PathHash,
				Content:          setting.Content,
				ContentHash:      setting.ContentHash,
				Ctime:            setting.Ctime,
				Mtime:            setting.Mtime,
				UpdatedTimestamp: setting.UpdatedTimestamp,
				Revision:         computeTextRevision(setting.UpdatedTimestamp, setting.Mtime, setting.Content),
			},
		).WithVault(params.Vault), SettingSyncModify)
	} else {
		// If setting not found, send delete message to client to clean up local unauthorized creation
		c.ToResponse(code.Success.WithData(
			dto.SettingSyncDeleteMessage{
				Path:     params.Path,
				PathHash: params.PathHash,
			},
		).WithVault(params.Vault), string(SettingSyncDelete))
	}
}
