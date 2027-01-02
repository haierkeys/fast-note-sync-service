package websocket_router

import (
	"errors"

	"context"
	"fmt"
	"time"

	"github.com/haierkeys/fast-note-sync-service/internal/app"
	"github.com/haierkeys/fast-note-sync-service/internal/domain"
	"github.com/haierkeys/fast-note-sync-service/internal/dto"
	"github.com/haierkeys/fast-note-sync-service/internal/synccursor"
	pkgapp "github.com/haierkeys/fast-note-sync-service/pkg/app"
	"github.com/haierkeys/fast-note-sync-service/pkg/code"
	"github.com/haierkeys/fast-note-sync-service/pkg/convert"
	"github.com/haierkeys/fast-note-sync-service/pkg/diff"
	"github.com/haierkeys/fast-note-sync-service/pkg/logger"
	"github.com/haierkeys/fast-note-sync-service/pkg/safego"
	"github.com/haierkeys/fast-note-sync-service/pkg/timex"
	"github.com/haierkeys/fast-note-sync-service/pkg/util"

	"go.uber.org/zap"
)

// shouldTrackDiffMerge reports whether the given offlineSyncStrategy should record
// conflict-merge tracking entries in DiffMergePaths. Unrecognized non-empty strategies
// safely degrade to newTimeMerge (return true) rather than bypassing conflict protection (#440).
func shouldTrackDiffMerge(strategy string) bool {
	if strategy == "" {
		return false
	}
	return true
}

// NoteWSHandler WebSocket note handler
// NoteWSHandler WebSocket 笔记处理器
// Uses App Container to inject dependencies
// 使用 App Container 注入依赖
type NoteWSHandler struct {
	*WSHandler
}

// NewNoteWSHandler creates NoteWSHandler instance
// NewNoteWSHandler 创建 NoteWSHandler 实例
func NewNoteWSHandler(a *app.App) *NoteWSHandler {
	return &NoteWSHandler{
		WSHandler: NewWSHandler(a),
	}
}

// NoteModify handles WebSocket messages for file modification
// 函数名: NoteModify
// Function name: NoteModify
// usage: Handles note modification or creation messages sent by clients, performs parameter validation, update checks, and writes back to the database or notifies other clients when necessary.
// 函数使用说明: 处理客户端发送的笔记修改或创建消息，进行参数校验、更新检查并在需要时写回数据库或通知其他客户端。
// Parameters:
//   - c *pkgapp.WebsocketClient: Current WebSocket client connection, including context, user info, response sending capability, etc.
//
// 参数说明:
//   - c *pkgapp.WebsocketClient: 当前 WebSocket 客户端连接，包含上下文、用户信息、发送响应等能力。
//   - msg *pkgapp.WebSocketMessage: Received WebSocket message, containing message data and type.
//
// 参数说明:
//   - msg *pkgapp.WebSocketMessage: 接收到的 WebSocket 消息，包含消息数据和类型.
//
// Return:
//   - None
//
// 返回值说明:
//   - 无
func (h *NoteWSHandler) NoteModify(c *pkgapp.WebsocketClient, msg *pkgapp.WebSocketMessage) {
	params := &dto.NoteModifyOrCreateRequest{}

	valid, errs := c.BindAndValidWithAction(msg.Type, msg.Data, params)
	if !valid {
		h.respondErrorWithData(c, code.ErrorInvalidParams.WithDetails(errs.ErrorsToString()), errs, errs.MapsToString(), "websocket_router.note.NoteModify.BindAndValid", msg)
		return
	}
	if !validateClientOpID(c, msg, params.ClientOpID, params.Vault, params.Context, params.Path) {
		return
	}
	if cfg := h.App.Config(); cfg != nil && cfg.Server.RequireNoteCommit {
		c.ToResponse(code.ErrorInvalidParams.WithDetails("NOTE_COMMIT_REQUIRED").WithVault(params.Vault).WithContext(params.Context).WithPath(params.Path).WithClientOpID(params.ClientOpID), NoteModifyAck)
		return
	}
	params.Path, params.PathHash = normalizePathAndHash(params.Path, params.PathHash)
	if params.PathHash == "" {
		c.ToResponse(code.ErrorInvalidParams.WithDetails("pathHash is required").WithVault(params.Vault).WithContext(params.Context).WithClientOpID(params.ClientOpID), msg.Type)
		return
	}
	if params.ContentHash == "" {
		c.ToResponse(code.ErrorInvalidParams.WithDetails("contentHash is required").WithVault(params.Vault).WithContext(params.Context).WithClientOpID(params.ClientOpID), msg.Type)
		return
	}
	if params.Mtime == 0 {
		c.ToResponse(code.ErrorInvalidParams.WithDetails("mtime is required").WithVault(params.Vault).WithContext(params.Context).WithClientOpID(params.ClientOpID), msg.Type)
		return
	}
	if params.Ctime == 0 {
		c.ToResponse(code.ErrorInvalidParams.WithDetails("ctime is required").WithVault(params.Vault).WithContext(params.Context).WithClientOpID(params.ClientOpID), msg.Type)
		return
	}
	// Silently ignore OS junk files with LastTime: 0 Ack so the client drains pendingNoteModifies without advancing the cursor.
	// 静默忽略系统垃圾文件并回 LastTime: 0 的 Ack，使客户端消费 pendingNoteModifies 且不推进游标。
	if h.rejectsSystemJunk(params.Path) {
		h.logSystemJunkIgnored(c, "NoteModify", params.Path)
		c.ToResponse(code.Success.WithData(dto.NoteModifyAckMessage{
			ClientOpID: params.ClientOpID,
			Path:       params.Path,
			PathHash:   params.PathHash,
		}).WithVault(params.Vault).WithContext(params.Context), string(NoteModifyAck))
		return
	}

	pkgapp.NoteModifyLog(c.TraceID, c.User.UID, "NoteModify", params.Path, params.Vault)

	// The WebSocket protocol carries its own conflict engine (baseHash three-way merge +
	// offlineSyncStrategy) and has always allowed recreating a path whose server record is a
	// tombstone. Keep that behaviour verbatim: the REST/MCP revision contract and the
	// tombstone guard do not apply on this transport.
	// WebSocket 协议有自己的冲突机制（baseHash 三方合并 + offlineSyncStrategy），且一直允许
	// 重建“服务端为墓碑”的同名路径。此处保持原有行为：REST/MCP 的版本号契约与墓碑保护不适用于本通道。
	params.Revision = nil
	params.AllowTombstoneRevive = true

	ctx := c.Context()

	noteSvc := h.App.GetNoteService(c.ClientType(), c.ClientName(), c.ClientVersion())

	// Check and create vault, internally uses SF to merge concurrent requests, avoiding duplicate creation issues
	// 检查并创建仓库，内部使用SF合并并发请求, 避免重复创建问题
	h.App.VaultService.GetOrCreate(ctx, c.User.UID, params.Vault)

	checkParams := convert.StructAssign(params, &dto.NoteUpdateCheckRequest{}).(*dto.NoteUpdateCheckRequest)
	updateMode, checkedNote, nodeCheck, err := noteSvc.UpdateCheckWithNote(ctx, c.User.UID, checkParams)

	if err != nil {
		h.respondError(c, code.ErrorNoteModifyOrCreateFailed, err, "websocket_router.note.NoteModify.UpdateCheck", msg)
		return
	}

	// Resolution applies only to the exact remote version shown in the dialog.
	// A later edit or deletion must survive a stale confirmation.
	if params.IsConflictResolved && (nodeCheck == nil || nodeCheck.Action == "delete" ||
		(nodeCheck.ContentHash != params.BaseHash && nodeCheck.ContentHash != params.ContentHash)) {
		if nodeCheck == nil || nodeCheck.Action == "delete" {
			c.ToResponse(code.ErrorNoteConflict.WithPath(params.Path).WithVault(params.Vault).WithContext(params.Context).WithClientOpID(params.ClientOpID), NoteReceiveModify)
		} else {
			c.ToResponse(code.ErrorSyncConflict.WithData(map[string]any{
				"path": params.Path, "pathHash": params.PathHash, "serverContent": nodeCheck.Content,
				"serverHash": nodeCheck.ContentHash,
			}).WithVault(params.Vault).WithContext(params.Context).WithClientOpID(params.ClientOpID), NoteSyncNeedPush)
		}
		return
	}
	switch updateMode {
	case "UpdateContent", "Create":

		var isExcludeSelf bool = true

		// Perform conflict detection when a note with the same name exists on the server
		// 当服务器存在同名笔记时，进行冲突检测
		if nodeCheck != nil {
			serverHash := nodeCheck.ContentHash
			baseHash := params.BaseHash
			contentHash := params.ContentHash

			// Skip update and return success (no update) to client when content hasn't changed
			// 当内容未变化时，跳过更新，给客户端返回成功(无更新)
			if serverHash == contentHash {

				h.App.Logger().Debug("server content equals client content, skipping update",
					zap.String(logger.FieldTraceID, c.TraceID),
					zap.Int64(logger.FieldUID, c.User.UID),
					zap.String(logger.FieldPath, params.Path),
					zap.String("contentHash", contentHash))
				// 内容已存在，仍需发 NoteModifyAck 以便客户端消费 pendingNoteModifies，避免无限重传
				// Content already exists; still send NoteModifyAck so client can consume pendingNoteModifies and avoid infinite re-upload
				c.ToResponse(code.Success.WithData(dto.NoteModifyAckMessage{
					LastTime:   nodeCheck.UpdatedTimestamp,
					Path:       params.Path,
					PathHash:   params.PathHash,
					ClientOpID: params.ClientOpID,
					Revision:   computeNoteDTORevision(h.App, c.User.UID, nodeCheck),
				}).WithVault(params.Vault).WithContext(params.Context), string(NoteModifyAck))
				return
			}

			// =========================================================================
			// Hard Conflict Protection:
			// If strategy is manualMerge, the request has no resolution mark, and serverHash
			// differs from baseHash, block the override immediately and return 530.
			//
			// 硬冲突保护：
			// 如果合并策略为手动合并，请求中未携带解决标记，且云端哈希与客户端基准哈希不匹配，
			// 直接拦截该覆写并返回 530 错误及冲突明细。
			// =========================================================================
			if c.OfflineSyncStrategy() == "manualMerge" && !params.IsConflictResolved && (serverHash != baseHash || params.BaseHashMissing || baseHash == "") {
				var baseContent string
				if !params.BaseHashMissing && baseHash != "" {
					noteHistory, err := h.App.NoteHistoryService.GetByNoteIDAndHash(ctx, c.User.UID, nodeCheck.ID, baseHash)
					if err == nil && noteHistory != nil {
						baseContent = noteHistory.Content
					}
				}
				if baseContent == "" {
					baseContent = nodeCheck.Content
				}

				c.ToResponse(code.ErrorSyncConflict.WithData(map[string]interface{}{
					"path":          params.Path,
					"pathHash":      params.PathHash,
					"serverContent": nodeCheck.Content,
					"baseContent":   baseContent,
					"serverHash":    serverHash,
				}).WithVault(params.Vault).WithContext(params.Context).WithClientOpID(params.ClientOpID), string(NoteSyncNeedPush))

				h.App.Logger().Info("manual merge conflict intercepted on direct NoteModify, blocked and sent 530",
					zap.String(logger.FieldTraceID, c.TraceID),
					zap.String(logger.FieldPath, params.Path))
				return
			}

			c.DiffMergePathsMu.Lock()
			_, mergeIsNeed := c.DiffMergePaths[params.Path]
			if mergeIsNeed {
				delete(c.DiffMergePaths, params.Path)
			}
			c.DiffMergePathsMu.Unlock()

			if mergeIsNeed {
				// If client resolves conflict manually, write directly and broadcast to others
				// 如果客户端手动解决了冲突，直接写入并广播给其他端
				if params.IsConflictResolved {
					h.App.Logger().Info("conflict resolved manually by client, writing directly",
						zap.String(logger.FieldTraceID, c.TraceID),
						zap.String(logger.FieldPath, params.Path))
					isExcludeSelf = false
				} else if c.OfflineSyncStrategy() == "" {
					h.App.Logger().Debug("no offline sync strategy, skipping merge, using client to override server",
						zap.String(logger.FieldTraceID, c.TraceID),
						zap.Int64(logger.FieldUID, c.User.UID),
						zap.String(logger.FieldPath, params.Path))

					// Skip merge and use client to override server directly when server version is found to be an ancestor of client version
					// 当发现服务器版本是客户端版本的前身时，跳过合并，直接使用客户端覆盖服务端
				} else if serverHash == baseHash {
					h.App.Logger().Debug("server version is client version's ancestor, skipping merge, using client to override server",
						zap.String(logger.FieldTraceID, c.TraceID),
						zap.Int64(logger.FieldUID, c.User.UID),
						zap.String(logger.FieldPath, params.Path),
						zap.String("baseHash", baseHash))

					// Perform merge operation
					// 执行合并操作
					// case 1: baseHash is empty, client side creates new note, note with same name exists on server
					// case 1: baseHash 为空时，插件端 新创建笔记, 服务端存在同名笔记
					// case 2: baseHash is not empty, client side note and server side note have same base source, server side modification time is later than client side
					// case 2: baseHash 不为空时，插件端 笔记 和 服务端笔记 同一base源 , 服务端笔记版修改时间大于插件端
					// case 3: baseHash is not empty, client side note and server side note have same base source, server side modification time is earlier than client side
					// case 3: baseHash 不为空时，插件端 笔记 和 服务端笔记 同一base源 , 服务端笔记版修改时间小于插件端
					// case 4: baseHash is not empty, client side note and server side note from different base source, server side modification time is later than client side
					// case 4: baseHash 不为空时，插件端 笔记 和 服务端笔记 不同base源, 服务端笔记版修改时间大于插件端
					// case 5: baseHash is not empty, client side note and server side note from different base source, server side modification time is earlier than client side
					// case 5: baseHash 不为空时，插件端 笔记 和 服务端笔记 不同base源, 服务端笔记版修改时间小于插件端
					// Question 1: Some edited content matches server note snapshot but time dimension differs, they should not be identified as the same version
					// 问题1. 某编辑内容和服务器笔记快照一致 但是时间维度不一致 不应该将他们识别为同一版本
					// Question 2: Because historical snapshots are only generated every 30s... client side basehash has a high probability of not finding basehash, and we can't generate a snapshot for every change... too wasteful.
					// 问题2. 因为历史快照是 30s 才生成一份.. 导致插件端的basehash 有很大概率找不到 basehash, 又不能每次变更都生成一个快照.. 太浪费了
				} else {

					h.App.Logger().Info("potential merge conflict detected",
						zap.String(logger.FieldTraceID, c.TraceID),
						zap.Int64(logger.FieldUID, c.User.UID),
						zap.String(logger.FieldPath, params.Path),
						zap.String("serverHash", serverHash),
						zap.String("baseHash", baseHash),
						zap.String("contentHash", contentHash),
						zap.String("offlineSyncStrategy", c.OfflineSyncStrategy()))

					// If it's a diff merge, perform merge logic
					// Note: Logic to skip merge based on contentHash matching historical snapshot has been removed
					// Reason: This logic caused valid user modifications to be silently discarded (when content happened to be same as some historical snapshot)
					// 如果是 diff 合并，需要执行合并逻辑
					// 注意：已移除基于 contentHash 匹配历史快照跳过合并的逻辑
					// 原因：该逻辑会导致用户有效修改被静默丢弃（当内容恰好与某个历史快照相同时）

					var baseContent string
					var baseHashNotFound bool

					// Find merge base version
					// When baseHash is valid and different from contentHash, try to find it in history
					// 查找合并基准版本
					// 当 baseHash 有效且与 contentHash 不同时，尝试从历史记录中查找
					if !params.BaseHashMissing {
						noteHistory, err := h.App.NoteHistoryService.GetByNoteIDAndHash(ctx, c.User.UID, nodeCheck.ID, baseHash)
						if err != nil {
							h.respondError(c, code.ErrorNoteModifyOrCreateFailed, err, "websocket_router.note.NoteModify.GetByNoteIDAndHash", msg)
							return
						}

						if noteHistory != nil {
							baseContent = noteHistory.Content
						} else {
							// History record not found
							// 历史记录未找到
							h.App.Logger().Warn("history record not found for baseHash",
								zap.String(logger.FieldTraceID, c.TraceID),
								zap.Int64(logger.FieldUID, c.User.UID),
								zap.String(logger.FieldPath, params.Path),
								zap.String("baseHash", baseHash))
							baseHashNotFound = true
						}
					} else {
						// baseHash is empty or client marked as unavailable
						// baseHash 为空或客户端标记为不可用
						if baseHash == "" || params.BaseHashMissing {
							h.App.Logger().Warn("baseHash is empty or missing",
								zap.String(logger.FieldTraceID, c.TraceID),
								zap.Int64(logger.FieldUID, c.User.UID),
								zap.String(logger.FieldPath, params.Path),
								zap.Bool("baseHashMissing", params.BaseHashMissing))
							baseHashNotFound = true
						}
					}

					// When baseHash is not found, use server current content as base and continue merging
					// This usually happens when: another device goes online to sync during the delayed historical record creation (20s)
					// Using server content as base correctly merges in most scenarios
					// 当 baseHash 找不到时，使用服务端当前内容作为 base 继续合并
					// 这种情况通常发生在：历史记录延迟创建（20秒）期间另一设备上线同步
					// 使用服务端内容作为 base 在大多数场景下能正确合并
					if baseHashNotFound {
						h.App.Logger().Warn("baseHash not found, using server content as merge base",
							zap.String(logger.FieldTraceID, c.TraceID),
							zap.Int64(logger.FieldUID, c.User.UID),
							zap.String(logger.FieldPath, params.Path),
							zap.String("baseHash", baseHash),
							zap.Bool("baseHashMissing", params.BaseHashMissing))
						baseContent = nodeCheck.Content
					}

					clientContent := params.Content
					serverContent := nodeCheck.Content

					// If strategy is manualMerge, block and return 530 error with three versions
					// 如果策略是手动合并，则拦截并返回带三版本内容的 530 错误
					if c.OfflineSyncStrategy() == "manualMerge" {
						c.ToResponse(code.ErrorSyncConflict.WithData(map[string]interface{}{
							"path":          params.Path,
							"pathHash":      params.PathHash,
							"serverContent": serverContent,
							"baseContent":   baseContent,
							"serverHash":    serverHash,
						}).WithVault(params.Vault).WithContext(params.Context).WithClientOpID(params.ClientOpID), string(NoteSyncNeedPush))

						h.App.Logger().Info("manual merge strategy: merge blocked, sent conflict contents to client",
							zap.String(logger.FieldTraceID, c.TraceID),
							zap.String(logger.FieldPath, params.Path))
						return
					}

					// Determine patch application order
					// ignoreTimeMerge strategy: ignore timestamp, fixed use client priority
					// When both sides modify different areas, result is consistent (patch application order doesn't affect)
					// When both sides modify same area, hasConflict will detect conflict and create conflict file
					// 确定 patch 应用顺序
					// ignoreTimeMerge 策略：忽略时间戳，固定使用客户端优先
					// 当两边修改不同区域时，结果一致（patch 应用顺序不影响）
					// 当两边修改同一区域时，hasConflict 会检测到冲突并创建冲突文件
					var pc1First bool
					if c.OfflineSyncStrategy() == "ignoreTimeMerge" {
						pc1First = true
					} else {
						// Other strategies: use time to determine priority
						// 其他策略：使用时间决定优先级
						pc1First = params.Mtime <= nodeCheck.Mtime
					}

					var mergeResult diff.MergeResult
					if !baseHashNotFound {
						// Use text merge with conflict detection
						// 使用带冲突检测的文本检测
						mergeResult, err = diff.MergeTexts(baseContent, clientContent, serverContent, pc1First)
						if err != nil {
							h.respondError(c, code.ErrorNoteModifyOrCreateFailed, err, "websocket_router.note.NoteModify.MergeTexts", msg)
							return
						}

						h.App.Logger().Info("merge completed",
							zap.String(logger.FieldTraceID, c.TraceID),
							zap.Int64(logger.FieldUID, c.User.UID),
							zap.String(logger.FieldPath, params.Path),
							zap.Bool("hasConflict", mergeResult.HasConflict),
							zap.Int("baseLen", len(baseContent)),
							zap.Int("clientLen", len(clientContent)),
							zap.Int("serverLen", len(serverContent)),
							zap.Int("resultLen", len(mergeResult.Content)),
							zap.Bool("pc1First", pc1First))
					}

					// Check if conflict exists, perform further merge operations
					// 检查是否存在冲突， 执行进一步合并操作
					if mergeResult.HasConflict || baseHashNotFound {

						// Force merge to keep all text from PC1 and PC2
						// 强制合并 保留PC1 PC2全部文本
						mergeResult.Content, err = diff.MergeTextsIgnoreConflictIgnoreDelete(baseContent, clientContent, serverContent, pc1First)
						if err != nil {
							h.respondError(c, code.ErrorNoteModifyOrCreateFailed, err, "websocket_router.note.NoteModify.MergeTextsIgnoreConflictIgnoreDelete", msg)
							return
						}

						// 创建冲突文件保存客户端内容
						// Create conflict file to preserve the client-side content
						conflictReq := &dto.ConflictFileRequest{
							Vault:             params.Vault,
							OriginalPath:      params.Path,
							ClientContent:     params.Content,
							ClientContentHash: params.ContentHash,
							Ctime:             params.Ctime,
							Mtime:             params.Mtime,
						}

						conflictResp, err := h.App.ConflictService.CreateConflictFile(ctx, c.User.UID, conflictReq)
						if err != nil {
							h.App.Logger().Error("failed to create conflict file",
								zap.String(logger.FieldTraceID, c.TraceID),
								zap.Int64(logger.FieldUID, c.User.UID),
								zap.String(logger.FieldPath, params.Path),
								zap.Error(err))
							h.respondError(c, code.ErrorNoteModifyOrCreateFailed, err, "websocket_router.note.NoteModify.CreateConflictFile", msg)
							return
						}

						h.App.Logger().Info("merge conflict detected, conflict file created",
							zap.String(logger.FieldTraceID, c.TraceID),
							zap.Int64(logger.FieldUID, c.User.UID),
							zap.String(logger.FieldPath, params.Path),
							zap.String("conflictPath", conflictResp.ConflictPath),
							zap.String("conflictInfo", mergeResult.ConflictInfo))

						// Notify triggering client of the merge conflict; force-merge result still
						// continues below and is written to the original path as usual
						// 通知触发端出现合并冲突；强制合并结果仍按下方现有流程写回原路径
						c.ToResponse(code.ErrorSyncConflict.WithData(dto.NoteSyncNeedPushMessage{
							Path:     params.Path,
							PathHash: params.PathHash,
						}).WithVault(params.Vault).WithContext(params.Context).WithClientOpID(params.ClientOpID), string(NoteSyncNeedPush))
					}

					params.Content = mergeResult.Content
					params.ContentHash = util.EncodeHash32(params.Content)
					params.Mtime = timex.Now().UnixMilli()

					isExcludeSelf = false

				}
			}

		}

		_, note, err := noteSvc.ModifyOrCreate(ctx, c.User.UID, params, true, checkedNote)
		if err != nil {
			// 陈旧重报被墓碑闸门拒绝：仅静默确认以清理客户端 pending 状态
			// （不广播、不推进同步水位），并补发删除指令让该客户端清理本地残留。
			// 闸门只拒绝内容与墓碑一致的原样重报，补发删除不会丢失未同步的修改。
			if errors.Is(err, code.ErrorStaleReviveRejected) {
				c.ToResponse(code.Success.WithData(dto.NoteModifyAckMessage{
					ClientOpID: params.ClientOpID,
					Path:       params.Path,
					PathHash:   params.PathHash,
				}).WithVault(params.Vault).WithContext(params.Context), string(NoteModifyAck))
				if checkedNote != nil {
					c.ToResponse(code.Success.WithData(dto.NoteSyncDeleteMessage{
						Path:             checkedNote.Path,
						PathHash:         checkedNote.PathHash,
						Ctime:            checkedNote.Ctime,
						Mtime:            checkedNote.Mtime,
						Size:             checkedNote.Size,
						UpdatedTimestamp: checkedNote.UpdatedTimestamp,
					}).WithVault(params.Vault).WithContext(params.Context), string(NoteSyncDelete))
				}
				return
			}
			h.respondError(c, code.ErrorNoteModifyOrCreateFailed, err, "websocket_router.note.NoteModify.ModifyOrCreate", msg)
			return
		}
		if note == nil {
			// Defensive nil-pointer guard (#504): fallback to checkedNote/nodeCheck/params to send NoteModifyAck
			// so the client clears its pending slot, without broadcasting.
			var ackLastTime int64
			ackPath := params.Path
			ackPathHash := params.PathHash
			if checkedNote != nil {
				ackLastTime = checkedNote.UpdatedTimestamp
				if checkedNote.Path != "" {
					ackPath = checkedNote.Path
				}
				if checkedNote.PathHash != "" {
					ackPathHash = checkedNote.PathHash
				}
			} else if nodeCheck != nil {
				ackLastTime = nodeCheck.UpdatedTimestamp
			}
			h.logWarn(c, "websocket_router.note.NoteModify: ModifyOrCreate returned nil note, sending ack without broadcast",
				zap.String("vault", params.Vault),
				zap.String("path", ackPath))
			c.ToResponse(code.Success.WithData(dto.NoteModifyAckMessage{
				LastTime:   ackLastTime,
				Path:       ackPath,
				PathHash:   ackPathHash,
				ClientOpID: params.ClientOpID,
			}).WithVault(params.Vault).WithContext(params.Context), string(NoteModifyAck))
			return
		}
		if note.Action == "delete" {
			// Tombstone rejected stale upload resurrection (PR #480):
			// send NoteModifyAck to release sender slot + NoteSyncDelete to converge sender residue; do not broadcast modify.
			c.ToResponse(code.Success.WithData(dto.NoteModifyAckMessage{
				LastTime:   note.UpdatedTimestamp,
				Path:       note.Path,
				PathHash:   note.PathHash,
				ClientOpID: params.ClientOpID,
				Revision:   computeNoteDTORevision(h.App, c.User.UID, note),
			}).WithVault(params.Vault).WithContext(params.Context), string(NoteModifyAck))
			c.ToResponse(code.Success.WithData(dto.NoteSyncDeleteMessage{
				Path:             note.Path,
				PathHash:         note.PathHash,
				Ctime:            note.Ctime,
				Mtime:            note.Mtime,
				Size:             note.Size,
				UpdatedTimestamp: note.UpdatedTimestamp,
			}).WithVault(params.Vault).WithContext(params.Context), NoteSyncDelete)
			return
		}

		// 通知发送方上传已确认，携带 lastTime 和 path 供客户端更新 hashManager
		// Notify sender of successful write with lastTime and path for client hashManager update
		noteRev := computeTextRevision(note.UpdatedTimestamp, note.Mtime, note.Content)
		c.ToResponse(code.Success.WithData(dto.NoteModifyAckMessage{
			LastTime:   note.UpdatedTimestamp,
			Path:       note.Path,
			PathHash:   note.PathHash,
			ClientOpID: params.ClientOpID,
			Revision:   noteRev,
		}).WithVault(params.Vault).WithContext(params.Context), string(NoteModifyAck))
		c.BroadcastResponse(code.Success.WithData(
			dto.NoteSyncModifyMessage{
				Path:             note.Path,
				PathHash:         note.PathHash,
				Content:          note.Content,
				ContentHash:      note.ContentHash,
				Ctime:            note.Ctime,
				Mtime:            note.Mtime,
				UpdatedTimestamp: note.UpdatedTimestamp,
				Revision:         noteRev,
			},
		).WithVault(params.Vault), isExcludeSelf, NoteSyncModify)
		return

	case "UpdateMtime":
		// Notify client of note modification time update
		// 通知 客户端 Note 修改时间更新
		if nodeCheck == nil {
			c.ToResponse(code.SuccessNoUpdate.WithVault(params.Vault).WithContext(params.Context))
			return
		}
		c.ToResponse(code.Success.WithData(
			dto.NoteSyncMtimeMessage{
				Path:             nodeCheck.Path,
				Ctime:            nodeCheck.Ctime,
				Mtime:            nodeCheck.Mtime,
				UpdatedTimestamp: nodeCheck.UpdatedTimestamp,
				Revision:         computeNoteDTORevision(h.App, c.User.UID, nodeCheck),
			},
		).WithVault(params.Vault).WithContext(params.Context), NoteSyncMtime)
		return
	default:
		// SuccessNoUpdate 场景也需发 NoteModifyAck，避免客户端 pendingNoteModifies 条目泄漏导致无限重传
		// SuccessNoUpdate also needs NoteModifyAck to prevent client pendingNoteModifies leak causing infinite re-upload
		if nodeCheck != nil {
			var noteRev string
			if checkParams.Mtime <= nodeCheck.Mtime {
				noteRev = computeNoteDTORevision(h.App, c.User.UID, nodeCheck)
			}
			c.ToResponse(code.Success.WithData(dto.NoteModifyAckMessage{
				LastTime:   nodeCheck.UpdatedTimestamp,
				Path:       params.Path,
				PathHash:   params.PathHash,
				ClientOpID: params.ClientOpID,
				Revision:   noteRev,
			}).WithVault(params.Vault).WithContext(params.Context), string(NoteModifyAck))
		} else {
			c.ToResponse(code.SuccessNoUpdate.WithVault(params.Vault).WithContext(params.Context))
		}
		return
	}
}

// NoteModifyCheck checks the necessity of file modification
// 函数名: NoteModifyCheck
// Function name: NoteModifyCheck
// usage: Only used to check difference between note status provided by client and server status, deciding if client needs to upload note or just sync mtime.
// 函数使用说明: 仅用于检查客户端提供的笔记状态与服务器状态的差异，决定客户端是否需要上传笔记或只需同步 mtime。
// Parameters:
//   - c *pkgapp.WebsocketClient: Current WebSocket client connection, including context and user info.
//
// 参数说明:
//   - c *pkgapp.WebsocketClient: 当前 WebSocket 客户端连接，包含上下文和用户信息。
//   - msg *pkgapp.WebSocketMessage: Received message, containing note info needing check.
//
// 参数说明:
//   - msg *pkgapp.WebSocketMessage: 接收到的消息，包含需要检查的笔记信息。
//
// Return:
//   - None
//
// 返回值说明:
//   - 无
func (h *NoteWSHandler) NoteModifyCheck(c *pkgapp.WebsocketClient, msg *pkgapp.WebSocketMessage) {

	params := &dto.NoteUpdateCheckRequest{}

	valid, errs := c.BindAndValidWithAction(msg.Type, msg.Data, params)
	if !valid {
		h.respondErrorWithData(c, code.ErrorInvalidParams.WithDetails(errs.ErrorsToString()), errs, errs.MapsToString(), "websocket_router.note.NoteModifyCheck.BindAndValid", msg)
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
		h.logSystemJunkIgnored(c, "NoteModifyCheck", params.Path)
		c.ToResponse(code.SuccessNoUpdate.WithVault(params.Vault))
		return
	}

	ctx := c.Context()

	noteSvc := h.App.GetNoteService(c.ClientType(), c.ClientName(), c.ClientVersion())

	pkgapp.NoteModifyLog(c.TraceID, c.User.UID, "NoteModifyCheck", params.Path, params.Vault)

	// Check and create vault, internally uses SF to merge concurrent requests, avoiding duplicate creation issues
	// 检查并创建仓库，内部使用SF合并并发请求, 避免重复创建问题
	h.App.VaultService.GetOrCreate(ctx, c.User.UID, params.Vault)

	updateMode, nodeCheck, err := noteSvc.UpdateCheck(ctx, c.User.UID, params)

	if err != nil {
		h.respondError(c, code.ErrorNoteUpdateCheckFailed, err, "websocket_router.note.NoteModifyCheck.UpdateCheck", msg)
		return
	}

	// Notify client to upload note
	// 通知客户端上传笔记
	switch updateMode {
	case "UpdateContent", "Create":
		// Use params.Path/PathHash instead of nodeCheck (which is nil on Create, #504)
		c.ToResponse(withMeta(code.Success.WithData(
			dto.NoteSyncNeedPushMessage{
				Path:     params.Path,
				PathHash: params.PathHash,
			},
		)), NoteSyncNeedPush)
		return
	case "UpdateMtime":
		// Force client to update mtime without transferring note content
		// 强制客户端更新mtime 不传输笔记内容
		if nodeCheck == nil {
			c.ToResponse(withMeta(code.SuccessNoUpdate))
			return
		}
		c.ToResponse(withMeta(code.Success.WithData(
			dto.NoteSyncMtimeMessage{
				Path:             nodeCheck.Path,
				Ctime:            nodeCheck.Ctime,
				Mtime:            nodeCheck.Mtime,
				UpdatedTimestamp: nodeCheck.UpdatedTimestamp,
				Revision:         computeNoteDTORevision(h.App, c.User.UID, nodeCheck),
			},
		)), NoteSyncMtime)
		return
	default:
		c.ToResponse(withMeta(code.SuccessNoUpdate))
		return
	}
}

// NoteDelete handles WebSocket messages for file deletion
// 函数名: NoteDelete
// Function name: NoteDelete
// usage: Receives client note deletion request, performs deletion, and notifies other clients to sync deletion events.
// 函数使用说明: 接收客户端的笔记删除请求，执行删除操作并通知其他客户端同步删除事件。
// Parameters:
//   - c *pkgapp.WebsocketClient: Current WebSocket client connection, including response sending and broadcasting capabilities.
//
// 参数说明:
//   - c *pkgapp.WebsocketClient: 当前 WebSocket 客户端连接，包含发送响应与广播能力。
//   - msg *pkgapp.WebSocketMessage: Received deletion request message, containing parameters like note identifier to delete.
//
// 参数说明:
//   - msg *pkgapp.WebSocketMessage: 接收到的删除请求消息，包含要删除的笔记标识等参数。
//
// Return:
//   - None
//
// 返回值说明:
//   - 无
func (h *NoteWSHandler) NoteDelete(c *pkgapp.WebsocketClient, msg *pkgapp.WebSocketMessage) {
	params := &dto.NoteDeleteRequest{}

	valid, errs := c.BindAndValidWithAction(msg.Type, msg.Data, params)
	if !valid {
		h.respondErrorWithData(c, code.ErrorInvalidParams.WithDetails(errs.ErrorsToString()), errs, errs.MapsToString(), "websocket_router.note.NoteDelete.BindAndValid", msg)
		return
	}
	if !validateClientOpID(c, msg, params.ClientOpID, params.Vault, params.Context, params.Path) {
		return
	}
	params.Path, params.PathHash = normalizePathAndHash(params.Path, params.PathHash)

	pkgapp.NoteModifyLog(c.TraceID, c.User.UID, "NoteDelete", params.Path, params.Vault)

	// Delete over WebSocket is unconditional, exactly as before this contract existed: the
	// transport's own conflict engine handles divergence, and a `revision` field in the frame
	// must not silently make it conditional (that would also emit a conflict frame the plugin
	// cannot route, because this handler replies through the untyped error path).
	// WebSocket 删除保持无条件语义（与该契约引入前一致）：本通道的冲突由自身机制处理，
	// 帧里的 `revision` 字段不得悄悄把删除变成条件写入（且该错误路径返回无 action 前缀的帧，
	// 插件无法路由）。
	params.Revision = nil

	ctx := c.Context()

	noteSvc := h.App.GetNoteService(c.ClientType(), c.ClientName(), c.ClientVersion())

	// Check and create vault, internally uses SF to merge concurrent requests, avoiding duplicate creation issues
	// 检查并创建仓库，内部使用SF合并并发请求, 避免重复创建问题
	h.App.VaultService.GetOrCreate(ctx, c.User.UID, params.Vault)

	note, err := noteSvc.Delete(ctx, c.User.UID, params)

	if err != nil {
		h.respondError(c, code.ErrorNoteDeleteFailed, err, "websocket_router.note.handleNoteDelete.Delete", msg)
		return
	}

	c.ToResponse(code.Success.WithData(dto.NoteDeleteAckMessage{
		LastTime:   note.UpdatedTimestamp,
		Path:       note.Path,
		PathHash:   note.PathHash,
		ClientOpID: params.ClientOpID,
		Revision:   computeNoteDTORevision(h.App, c.User.UID, note),
	}).WithVault(params.Vault).WithContext(params.Context), string(NoteDeleteAck))
	// 记录不存在或已删除（幂等重复删除）：只回 Ack，不广播，避免向其他设备重复下发删除
	if note.Unchanged {
		return
	}
	c.BroadcastResponse(code.Success.WithData(
		dto.NoteSyncDeleteMessage{
			Path:             note.Path,
			PathHash:         note.PathHash,
			Ctime:            note.Ctime,
			Mtime:            note.Mtime,
			Size:             note.Size,
			UpdatedTimestamp: note.UpdatedTimestamp,
		},
	).WithVault(params.Vault), true, NoteSyncDelete)
}

// NoteRename handles WebSocket messages for file renaming
// 函数名: NoteRename
// Function name: NoteRename
// usage: Receives client note renaming request, performs renaming, and notifies all clients to sync old path deletion and new path creation.
// 函数使用说明: 接收客户端的笔记重命名请求，执行重命名操作，并通知所有客户端同步删除旧路径和创建新路径。
// Parameters:
//   - c *pkgapp.WebsocketClient: Current WebSocket client connection.
//
// 参数说明:
//   - c *pkgapp.WebsocketClient: 当前 WebSocket 客户端连接。
//   - msg *pkgapp.WebSocketMessage: Received renaming request message.
//
// 参数说明:
//   - msg *pkgapp.WebSocketMessage: 接收到的重命名请求消息。
//
// Return:
//   - None
//
// 返回值说明:
//   - 无
func (h *NoteWSHandler) NoteRename(c *pkgapp.WebsocketClient, msg *pkgapp.WebSocketMessage) {
	params := &dto.NoteRenameRequest{}
	valid, errs := c.BindAndValidWithAction(msg.Type, msg.Data, params)
	if !valid {
		h.respondErrorWithData(c, code.ErrorInvalidParams.WithDetails(errs.ErrorsToString()), errs, errs.MapsToString(), "websocket_router.note.NoteRename.BindAndValid", msg)
		return
	}
	if !validateClientOpID(c, msg, params.ClientOpID, params.Vault, params.Context, params.Path) {
		return
	}
	params.Path, params.PathHash = normalizePathAndHash(params.Path, params.PathHash)
	params.OldPath, params.OldPathHash = normalizePathAndHash(params.OldPath, params.OldPathHash)

	// Only check the new path: renaming a junk entry to a normal name stays allowed.
	// 仅检查新路径：允许将垃圾条目改名为正常名称；改名为垃圾名时静默回 LastTime: 0 的 Ack。
	if h.rejectsSystemJunk(params.Path) {
		h.logSystemJunkIgnored(c, "NoteRename", params.Path)
		c.ToResponse(code.Success.WithData(dto.NoteRenameAckMessage{
			ClientOpID: params.ClientOpID,
			Path:       params.Path,
			PathHash:   params.PathHash,
		}).WithVault(params.Vault).WithContext(params.Context), string(NoteRenameAck))
		return
	}

	pkgapp.NoteModifyLog(c.TraceID, c.User.UID, "NoteRename", params.Path, params.Vault)

	// Same rule as NoteDelete: renames over WebSocket stay unconditional so a stray
	// `revision` field cannot activate REST/MCP semantics or produce an unroutable frame.
	// 与 NoteDelete 相同：WebSocket 重命名保持无条件语义，帧里的 `revision` 不会启用
	// REST/MCP 语义，也不会产生无法路由的帧。
	params.Revision = nil

	uid := c.User.UID
	oldNote, newNote, err := h.App.GetNoteService(c.ClientType(), c.ClientName(), c.ClientVersion()).Rename(c.Context(), uid, params)
	if err != nil {
		h.respondError(c, code.ErrorRenameNoteTargetExist, err, "websocket_router.note.NoteRename.Rename", msg)
		return
	}

	// 通知发送方重命名已确认，携带 lastTime 供客户端 FIFO 队列更新 hashManager
	// Notify sender of successful rename with lastTime for client FIFO queue hashManager update
	noteRev := computeNoteDTORevision(h.App, uid, newNote)
	c.ToResponse(code.Success.WithData(dto.NoteRenameAckMessage{
		LastTime:   newNote.UpdatedTimestamp,
		Path:       newNote.Path,
		PathHash:   newNote.PathHash,
		ClientOpID: params.ClientOpID,
		Revision:   noteRev,
	}).WithVault(params.Vault).WithContext(params.Context), string(NoteRenameAck))
	c.BroadcastResponse(code.Success.WithData(
		dto.NoteSyncRenameMessage{
			Path:             newNote.Path,
			PathHash:         newNote.PathHash,
			ContentHash:      newNote.ContentHash,
			Ctime:            newNote.Ctime,
			Mtime:            newNote.Mtime,
			Size:             newNote.Size,
			UpdatedTimestamp: newNote.UpdatedTimestamp,
			OldPath:          oldNote.Path,
			OldPathHash:      oldNote.PathHash,
			Revision:         noteRev,
		},
	).WithVault(params.Vault), true, NoteSyncRename)
}

func (h *NoteWSHandler) NoteRePush(c *pkgapp.WebsocketClient, msg *pkgapp.WebSocketMessage) {
	params := &dto.NoteGetRequest{}
	valid, errs := c.BindAndValidWithAction(msg.Type, msg.Data, params)
	if !valid {
		h.respondErrorWithData(c, code.ErrorInvalidParams.WithDetails(errs.ErrorsToString()), errs, errs.MapsToString(), "websocket_router.note.NoteReceiveMissing.BindAndValid", msg)
		return
	}
	params.Path, params.PathHash = normalizePathAndHash(params.Path, params.PathHash)

	pkgapp.NoteModifyLog(c.TraceID, c.User.UID, "NoteRePush", params.Path, params.Vault)

	uid := c.User.UID
	note, err := h.App.GetNoteService(c.ClientType(), c.ClientName(), c.ClientVersion()).Get(c.Context(), uid, params)
	if err != nil {
		h.App.Logger().Debug("websocket_router.note.NoteRePush.Get: record not found or error, proceeding to send delete",
			zap.String(logger.FieldTraceID, c.TraceID),
			zap.Error(err))
	}

	if note != nil && note.Action != "delete" {
		c.ToResponse(code.Success.WithData(
			dto.NoteSyncModifyMessage{
				Path:             note.Path,
				PathHash:         note.PathHash,
				Content:          note.Content,
				ContentHash:      note.ContentHash,
				Ctime:            note.Ctime,
				Mtime:            note.Mtime,
				UpdatedTimestamp: note.UpdatedTimestamp,
				Revision:         computeTextRevision(note.UpdatedTimestamp, note.Mtime, note.Content),
			},
		).WithVault(params.Vault), NoteSyncModify)
	} else {
		// If note not found, send delete message to client to clean up local unauthorized creation
		// 如果未找到笔记，则向客户端发送删除消息，以清理本地未授权的创建
		c.ToResponse(code.Success.WithData(
			dto.NoteSyncDeleteMessage{
				Path:     params.Path,
				PathHash: params.PathHash,
			},
		).WithVault(params.Vault), NoteSyncDelete)
	}

}

func (h *NoteWSHandler) NoteSync(c *pkgapp.WebsocketClient, msg *pkgapp.WebSocketMessage) {
	params := &dto.NoteSyncRequest{}

	valid, errs := c.BindAndValidWithAction(msg.Type, msg.Data, params)
	if !valid {
		h.respondErrorWithData(c, code.ErrorInvalidParams.WithDetails(errs.ErrorsToString()), errs, errs.MapsToString(), "websocket_router.note.NoteSync.BindAndValid", msg)
		return
	}
	if cfg := h.App.Config(); cfg != nil && cfg.Server.RequireNoteCommit && params.Direction != syncPull {
		c.ToResponse(code.ErrorInvalidParams.WithDetails("STRICT_SYNC_READ_ONLY").WithContext(params.Context).WithVault(params.Vault), msg.Type)
		return
	}

	// 分批协议快速路径：totalBatches <= 1 时直接执行，无需缓存归集
	// Fast path: totalBatches <= 1 means single batch, skip cache accumulation
	entry, created, ok := beginSyncBatch(c, params.Context, "note",
		syncBatchScope{vault: params.Vault, direction: params.Direction, lastTime: params.LastTime}, params.BatchIndex, params.TotalBatches)
	if !ok {
		return
	}
	if entry != nil {
		uid := c.User.UID
		if created {
			h.App.Logger().Debug("websocket_router.note.NoteSync: created new batch cache entry",
				zap.String(logger.FieldTraceID, c.TraceID),
				zap.String("context", params.Context),
				zap.Int("batchIndex", params.BatchIndex),
				zap.Int("totalBatches", params.TotalBatches))
		}

		items := make([]interface{}, len(params.Notes))
		for i, n := range params.Notes {
			items[i] = n
		}
		delItems := make([]interface{}, len(params.DelNotes))
		for i, dn := range params.DelNotes {
			delItems[i] = dn
		}
		missingItems := make([]interface{}, len(params.MissingNotes))
		for i, mn := range params.MissingNotes {
			missingItems[i] = mn
		}

		ready, rawItems, rawDelItems, rawMissingItems := entry.collectBatch(
			uid, params.Context, "note", params.BatchIndex, items, delItems, missingItems,
		)

		// 无条件先回 BatchAck（含集齐的最后一批）：旧客户端把多出的最后一批 ack 静默丢弃
		// （无监听者的 emit，见设计 §2.1 事实4），新客户端窗口协议靠它滑动
		c.ToResponse(code.Success.WithData(map[string]interface{}{
			"context":    params.Context,
			"batchIndex": params.BatchIndex,
		}).WithVault(params.Vault).WithContext(params.Context), NoteSyncBatchAck)

		if !ready {
			return
		}

		allNotes := make([]dto.NoteSyncCheckRequest, 0, len(rawItems))
		for _, item := range rawItems {
			allNotes = append(allNotes, item.(dto.NoteSyncCheckRequest))
		}
		params.Notes = allNotes

		allDelNotes := make([]dto.NoteSyncDelNote, 0, len(rawDelItems))
		for _, item := range rawDelItems {
			allDelNotes = append(allDelNotes, item.(dto.NoteSyncDelNote))
		}
		params.DelNotes = allDelNotes

		allMissingNotes := make([]dto.NoteSyncDelNote, 0, len(rawMissingItems))
		for _, item := range rawMissingItems {
			allMissingNotes = append(allMissingNotes, item.(dto.NoteSyncDelNote))
		}
		params.MissingNotes = allMissingNotes
	}

	// 执行原有的差量同步核心逻辑（单批次直接进入，多批次集齐后也进入）
	// Run original differential sync logic (single-batch enters directly; multi-batch enters after all collected)
	h.doNoteSync(c, params)
}

// doNoteSync 执行笔记差量同步核心逻辑（原 NoteSync 函数体）
// doNoteSync runs the core note differential sync logic (original NoteSync body)
func (h *NoteWSHandler) doNoteSync(c *pkgapp.WebsocketClient, params *dto.NoteSyncRequest) {
	syncDownloadDropStale(connDoneChan(c), "note", params.Context)
	ctx := c.Context()

	// Normalize all incoming paths (#451)
	for i := range params.Notes {
		params.Notes[i].Path, params.Notes[i].PathHash = normalizePathAndHash(params.Notes[i].Path, params.Notes[i].PathHash)
	}
	for i := range params.DelNotes {
		params.DelNotes[i].Path, params.DelNotes[i].PathHash = normalizePathAndHash(params.DelNotes[i].Path, params.DelNotes[i].PathHash)
	}
	for i := range params.MissingNotes {
		params.MissingNotes[i].Path, params.MissingNotes[i].PathHash = normalizePathAndHash(params.MissingNotes[i].Path, params.MissingNotes[i].PathHash)
	}

	noteSvc := h.App.GetNoteService(c.ClientType(), c.ClientName(), c.ClientVersion())

	pkgapp.NoteModifyLog(c.TraceID, c.User.UID, "NoteSync", "", params.Vault)

	pullOnly, pushOnly := params.Direction == syncPull, params.Direction == syncPush
	resolveVault := h.App.VaultService.GetOrCreate
	if pullOnly {
		resolveVault = h.App.VaultService.GetByName
	}
	vault, err := resolveVault(ctx, c.User.UID, params.Vault)
	if err != nil {
		h.respondErrorWithMeta(c, code.ErrorNoteListFailed, err, "NoteSync.resolveVault", NoteReceiveSync, params.Vault, params.Context, "")
		return
	}

	// Record sync start time before querying to avoid missing writes that occur during query processing.
	// 查询前记录同步开始时间，防止查询处理期间的写入被遗漏（经典增量同步快照时间戳方案）。
	syncStartTime := synccursor.BeforeRead(c.User.UID)

	// A partial listing could treat older tombstones as new local notes.
	query := *params
	if pushOnly {
		query.LastTime = 0
	}
	list, err := noteSvc.ListByLastTime(ctx, c.User.UID, &query)

	if err != nil {
		h.respondErrorWithMeta(c, code.ErrorNoteListFailed, err, "websocket_router.note.NoteSync.ListByLastTime", NoteReceiveSync, params.Vault, params.Context, "")
		return
	}

	// The plugin always sends NoteSync, including for an empty inventory.
	// Record one accepted request per round, independent of batch count.
	if (pullOnly || pushOnly) && vault != nil && h.App.SyncLogService != nil {
		h.App.SyncLogService.Log(c.User.UID, vault.ID, domain.SyncLogTypeNote,
			domain.SyncLogActionSyncStart, params.Direction, "", "", c.ClientType(), c.ClientName(), c.ClientVersion(), 0)
	}

	var cNotes map[string]dto.NoteSyncCheckRequest = make(map[string]dto.NoteSyncCheckRequest, len(params.Notes))
	var cNotesKeys map[string]struct{} = make(map[string]struct{}, len(params.Notes))

	if len(params.Notes) > 0 {
		for _, note := range params.Notes {
			cNotes[note.PathHash] = note
			cNotesKeys[note.PathHash] = struct{}{}
		}
	}

	// Create message queue for collecting all messages to be sent
	// 创建消息队列，用于收集所有待发送的消息
	var messageQueue []dto.WSQueuedMessage

	var lastTime int64
	var needUploadCount int64
	var needModifyCount int64
	var needSyncMtimeCount int64
	var needDeleteCount int64

	var cDelNotesKeys map[string]struct{} = make(map[string]struct{}, 0)

	hasWritePermission := pkgapp.VerifyPermissions(c.GetScope(), "ws", c.ClientType(), "note_w")

	// Handle notes deleted by client
	// 处理客户端删除的笔记
	if pullOnly || pushOnly {
		for _, note := range params.DelNotes {
			cDelNotesKeys[note.PathHash] = struct{}{}
			delete(cNotesKeys, note.PathHash)
		}
	} else if len(params.DelNotes) > 0 {
		if !hasWritePermission {
			h.App.Logger().Warn("websocket_router.note.NoteSync: permission denied for deletion batch",
				zap.String(logger.FieldTraceID, c.TraceID),
				zap.Int64(logger.FieldUID, c.User.UID),
				zap.Int("count", len(params.DelNotes)))
		} else {
			// 批量预查一次性取回全部 pathHash 的存在性，避免逐条 noteSvc.Get 造成的
			// N+1 查询（且每条 Get 还会带上完全用不到的正文文件读取）
			delPathHashes := make([]string, 0, len(params.DelNotes))
			for _, delNote := range params.DelNotes {
				delPathHashes = append(delPathHashes, delNote.PathHash)
			}
			existsMap, batchErr := noteSvc.ExistsBatch(ctx, c.User.UID, params.Vault, delPathHashes)
			if batchErr != nil {
				h.respondErrorWithMeta(c, code.ErrorNoteDeleteFailed, batchErr, "NoteSync.ExistsBatch", NoteReceiveSync, params.Vault, params.Context, "")
				return
			}

			for _, delNote := range params.DelNotes {
				// If note exists, execute delete
				if existsMap[delNote.PathHash] {
					delParams := &dto.NoteDeleteRequest{
						Vault:    params.Vault,
						Path:     delNote.Path,
						PathHash: delNote.PathHash,
					}
					note, err := noteSvc.Delete(ctx, c.User.UID, delParams)
					if err != nil {
						h.respondErrorWithMeta(c, code.ErrorNoteDeleteFailed, err, "NoteSync.Delete", NoteReceiveSync, params.Vault, params.Context, delNote.Path)
						return
					}

					// Record PathHash deleted by client to avoid duplicate sending
					cDelNotesKeys[delNote.PathHash] = struct{}{}

					// Broadcast deletion to other clients asynchronously (copy message value)
					if note.Unchanged {
						continue
					}
					delMsg := dto.NoteSyncDeleteMessage{
						Path:             note.Path,
						PathHash:         note.PathHash,
						Ctime:            note.Ctime,
						Mtime:            note.Mtime,
						Size:             note.Size,
						UpdatedTimestamp: note.UpdatedTimestamp,
					}
					vaultName := params.Vault
					safego.Go(h.App.Logger(), func() {
						c.BroadcastResponse(code.Success.WithData(delMsg).WithVault(vaultName), true, NoteSyncDelete)
					})
				} else {
					// Record exclusion only; do NOT broadcast blind delete with UpdatedTimestamp: 0 (#514)
					h.App.Logger().Debug("websocket_router.note.NoteSync: deleted note not found or already deleted on server, skipping blind delete broadcast",
						zap.String(logger.FieldTraceID, c.TraceID),
						zap.String("pathHash", delNote.PathHash))
					cDelNotesKeys[delNote.PathHash] = struct{}{}
				}
			}
		}
	}

	// Handle notes missing on client (only for incremental sync)
	// 处理客户端缺失的笔记（仅限增量同步）
	if !pushOnly && params.LastTime > 0 && len(params.MissingNotes) > 0 {
		for _, missingNote := range params.MissingNotes {
			if _, excluded := cDelNotesKeys[missingNote.PathHash]; pullOnly && excluded {
				continue
			}
			getParams := &dto.NoteGetRequest{
				Vault:    params.Vault,
				Path:     missingNote.Path,
				PathHash: missingNote.PathHash,
			}
			note, err := noteSvc.Get(ctx, c.User.UID, getParams)
			if err != nil {
				if errors.Is(err, code.ErrorNoteNotFound) {
					continue
				}
				h.respondErrorWithMeta(c, code.ErrorNoteGetFailed, err, "NoteSync.GetMissing", NoteReceiveSync, params.Vault, params.Context, missingNote.Path)
				return
			}
			if note != nil && note.Action != "delete" {
				messageQueue = append(messageQueue, dto.WSQueuedMessage{
					Context: params.Context,
					Action:  NoteSyncModify,
					Data: dto.NoteSyncModifyMessage{
						Path:             note.Path,
						PathHash:         note.PathHash,
						Content:          note.Content,
						ContentHash:      note.ContentHash,
						Ctime:            note.Ctime,
						Mtime:            note.Mtime,
						UpdatedTimestamp: note.UpdatedTimestamp,
						Revision:         computeTextRevision(note.UpdatedTimestamp, note.Mtime, note.Content),
					},
				})
				needModifyCount++
				// 加入排除索引
				cDelNotesKeys[note.PathHash] = struct{}{}
			}
		}
	}

	strategy := c.OfflineSyncStrategy()
	queueNoteModify := func(note *dto.NoteDTO) {
		if pushOnly {
			return
		}
		messageQueue = append(messageQueue, dto.WSQueuedMessage{
			Context: params.Context,
			Action:  NoteSyncModify,
			NoteID:  note.ID,
			Data: dto.NoteSyncModifyMessage{
				Path:             note.Path,
				PathHash:         note.PathHash,
				ContentHash:      note.ContentHash,
				Ctime:            note.Ctime,
				Mtime:            note.Mtime,
				UpdatedTimestamp: note.UpdatedTimestamp,
			},
		})
		needModifyCount++
	}

	for _, note := range list {
		// 如果该笔记是客户端刚才通过参数告知删除的，则跳过下发
		if _, ok := cDelNotesKeys[note.PathHash]; ok {
			continue
		}

		// lastTime is set after the loop via syncStartTime, do not update here
		if note.Action == "delete" {
			_, clientHas := cNotes[note.PathHash]
			if clientHas {
				delete(cNotesKeys, note.PathHash)
			}
			// Full sync (LastTime == 0): only emit NoteSyncDelete for notes actually present on the client (#471)
			if skipSyncTombstone(c.ProtoVersion, params.Context, pullOnly, pushOnly) || (c.ProtoVersion >= 2 && params.LastTime == 0 && !clientHas) {
				continue
			}
			messageQueue = append(messageQueue, dto.WSQueuedMessage{
				Context: params.Context,
				Action:  NoteSyncDelete,
				Data: dto.NoteSyncDeleteMessage{
					Path:             note.Path,
					PathHash:         note.PathHash,
					Ctime:            note.Ctime,
					Mtime:            note.Mtime,
					Size:             note.Size,
					UpdatedTimestamp: note.UpdatedTimestamp,
				},
			})
			needDeleteCount++
		} else {
			// Check if client has it
			if cNote, ok := cNotes[note.PathHash]; ok {
				delete(cNotesKeys, note.PathHash)

				if note.ContentHash == cNote.ContentHash && note.Mtime == cNote.Mtime {
					continue
				} else if note.ContentHash != cNote.ContentHash {
					if cNote.Mtime < note.Mtime {
						switch strategy {
						case "ignoreTimeMerge", "manualMerge":
							if !h.requestUpload(note.Path) || (pullOnly && hasWritePermission) {
								continue
							}
							if !hasWritePermission {
								h.App.Logger().Warn("websocket_router.note.NoteSync: permission denied for merge push, falling back to server version",
									zap.String(logger.FieldTraceID, c.TraceID),
									zap.Int64(logger.FieldUID, c.User.UID),
									zap.String(logger.FieldPath, note.Path))
								queueNoteModify(note)
							} else {
								c.DiffMergePathsMu.Lock()
								c.DiffMergePaths[note.Path] = pkgapp.DiffMergeEntry{CreatedAt: time.Now()}
								c.DiffMergePathsMu.Unlock()

								messageQueue = append(messageQueue, dto.WSQueuedMessage{
									Context: params.Context,
									Action:  NoteSyncNeedPush,
									Data: dto.NoteSyncNeedPushMessage{
										Path:     note.Path,
										PathHash: note.PathHash,
									},
								})
								needUploadCount++
							}
						case "newTimeMerge", "":
							queueNoteModify(note)
						default:
							// Safe fallback for unrecognized offlineSyncStrategy (#440)
							h.App.Logger().Warn("websocket_router.note.NoteSync: unrecognized offlineSyncStrategy, falling back to newTimeMerge",
								zap.String(logger.FieldTraceID, c.TraceID),
								zap.String("offlineSyncStrategy", strategy),
								zap.String(logger.FieldPath, note.Path))
							queueNoteModify(note)
						}
					} else {
						// Client note is newer than server, notify client to upload note (only if client has note_w)
						if pullOnly || !h.requestUpload(note.Path) {
							continue
						}
						if hasWritePermission {
							if shouldTrackDiffMerge(strategy) {
								c.DiffMergePathsMu.Lock()
								c.DiffMergePaths[note.Path] = pkgapp.DiffMergeEntry{CreatedAt: time.Now()}
								c.DiffMergePathsMu.Unlock()
							}
							messageQueue = append(messageQueue, dto.WSQueuedMessage{
								Context: params.Context,
								Action:  NoteSyncNeedPush,
								Data: dto.NoteSyncNeedPushMessage{
									Path:     note.Path,
									PathHash: note.PathHash,
								},
							})
							needUploadCount++
						} else {
							h.App.Logger().Warn("websocket_router.note.NoteSync: permission denied for note upload",
								zap.String(logger.FieldTraceID, c.TraceID),
								zap.Int64(logger.FieldUID, c.User.UID),
								zap.String(logger.FieldPath, note.Path))
						}
					}
				} else {
					if pushOnly {
						continue
					}
					messageQueue = append(messageQueue, dto.WSQueuedMessage{
						Context: params.Context,
						Action:  NoteSyncMtime,
						Data: dto.NoteSyncMtimeMessage{
							Path:             note.Path,
							Ctime:            note.Ctime,
							Mtime:            note.Mtime,
							UpdatedTimestamp: note.UpdatedTimestamp,
							Revision:         computeNoteDTORevision(h.App, c.User.UID, note),
						},
					})
					needSyncMtimeCount++
				}
			} else {
				queueNoteModify(note)
			}
		}
	}

	// Use syncStartTime (recorded before query) as lastTime to prevent writes that occurred
	// during query processing from being permanently missed on the next incremental sync.
	lastTime = syncStartTime
	if !pullOnly && len(cNotesKeys) > 0 {
		for pathHash := range cNotesKeys {
			note := cNotes[pathHash]
			if !h.requestUpload(note.Path) {
				continue
			}
			if !hasWritePermission {
				h.App.Logger().Warn("websocket_router.note.NoteSync: permission denied for missing note upload",
					zap.String(logger.FieldTraceID, c.TraceID),
					zap.Int64(logger.FieldUID, c.User.UID),
					zap.String(logger.FieldPath, note.Path))
				continue
			}

			if shouldTrackDiffMerge(strategy) {
				c.DiffMergePathsMu.Lock()
				c.DiffMergePaths[note.Path] = pkgapp.DiffMergeEntry{CreatedAt: time.Now()}
				c.DiffMergePathsMu.Unlock()
			}

			messageQueue = append(messageQueue, dto.WSQueuedMessage{
				Context: params.Context,
				Action:  NoteSyncNeedPush,
				Data: dto.NoteSyncNeedPushMessage{
					Path:     note.Path,
					PathHash: note.PathHash,
				},
			})

			needUploadCount++
		}
	}

	c.IsFirstSync = true

	// Store paginated download entry BEFORE sending NoteSyncEnd to eliminate TOCTOU race (#498)
	// 先存入分页下载缓存再发送 NoteSyncEnd，消除客户端秒回 PageAck(-1) 的 TOCTOU 竞态
	if len(messageQueue) > 0 {
		pageSize := h.App.Config().App.SyncDownChunkNum
		if pageSize <= 0 {
			pageSize = 50 // 默认值防呆
		}
		window := 0
		if c.ProtoVersion >= 2 {
			window = h.App.Config().App.PipelineWindowDownClamped()
		}
		uid := c.User.UID
		entry := &syncDownloadEntry{
			UID:          uid,
			Context:      params.Context,
			TypeName:     "note",
			Vault:        params.Vault,
			MessageQueue: messageQueue,
			PageSize:     pageSize,
			Window:       window,
			ConnDone:     connDoneChan(c),
			FillContent: func(ctx context.Context, noteID int64) (string, error) {
				n, err := noteSvc.GetByID(ctx, uid, noteID)
				if err != nil {
					return "", err
				}
				if n == nil {
					return "", fmt.Errorf("note %d not found", noteID)
				}
				return n.Content, nil
			},
		}
		syncDownloadStore(uid, params.Context, "note", entry)
	}

	// Send NoteSyncEnd message, containing all counts
	// 发送 NoteSyncEnd 消息，包含所有统计计数
	c.ToResponse(code.Success.WithData(
		dto.NoteSyncEndMessage{
			LastTime:           lastTime,
			NeedUploadCount:    needUploadCount,
			NeedModifyCount:    needModifyCount,
			NeedSyncMtimeCount: needSyncMtimeCount,
			NeedDeleteCount:    needDeleteCount,
		},
	).WithVault(params.Vault).WithContext(params.Context), NoteSyncEnd)
}

// NoteSyncPageAck handles WebSocket messages for client page ACK
// NoteSyncPageAck 处理客户端发来的分页下载 ACK 消息
func (h *NoteWSHandler) NoteSyncPageAck(c *pkgapp.WebsocketClient, msg *pkgapp.WebSocketMessage) {
	params := &dto.SyncPageAckRequest{}
	valid, errs := c.BindAndValidWithAction(msg.Type, msg.Data, params)
	if !valid {
		h.respondErrorWithData(c, code.ErrorInvalidParams.WithDetails(errs.ErrorsToString()), errs, errs.MapsToString(), "websocket_router.note.NoteSyncPageAck.BindAndValid", msg)
		return
	}

	entry, ok := syncDownloadGet(c.User.UID, params.Context, "note")
	if !ok {
		handleSyncPageAckNotFound(h.App.Logger(), "NoteSyncPageAck", c.TraceID, params.Context)
		return
	}

	handlePageAck(c, entry, params.PageIndex, "note", h.App.Logger(), c.TraceID)
}

// UserInfo verifies and retrieves user info
// 函数名: UserInfo
// Function name: UserInfo
// usage: Retrieves user info from service layer and converts to UserSelectEntity structure needed by WebSocket (for WebSocket user verification).
// 函数使用说明: 从 service 层获取用户信息并转换成 WebSocket 需要的 UserSelectEntity 结构体（用于 WebSocket 用户验证）。
// Parameters:
//   - c *pkgapp.WebsocketClient: Current WebSocket client connection, including context and service factory (SF).
//
// 参数说明:
//   - c *pkgapp.WebsocketClient: 当前 WebSocket 客户端连接，包含上下文与服务工厂（SF）。
//   - uid int64: User ID to query.
//
// 参数说明:
//   - uid int64: 要查询的用户 ID。
//
// Return:
//   - *pkgapp.UserSelectEntity: If user found, returns converted user entity, otherwise nil.
//
// 返回值说明:
//   - *pkgapp.UserSelectEntity: 如果查询到用户则返回转换后的用户实体，否则返回 nil。
//   - error: Error during query (if any).
//
// 返回值说明:
//   - error: 查询过程中的错误（若有）。
func (h *NoteWSHandler) UserInfo(c *pkgapp.WebsocketClient, uid int64) (*pkgapp.UserSelectEntity, error) {

	// Use WebSocket connection's long-lived context
	// 使用 WebSocket 连接的长生命周期 context
	ctx := c.Context()
	user, err := h.App.UserService.GetInfo(ctx, uid)

	var userEntity *pkgapp.UserSelectEntity
	if user != nil {
		userEntity = convert.StructAssign(user, &pkgapp.UserSelectEntity{}).(*pkgapp.UserSelectEntity)
	}

	return userEntity, err

}
