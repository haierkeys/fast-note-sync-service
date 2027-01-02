package websocket_router

import (
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"sync"
	"time"

	"github.com/google/uuid"
	"github.com/haierkeys/fast-note-sync-service/internal/app"
	"github.com/haierkeys/fast-note-sync-service/internal/domain"
	"github.com/haierkeys/fast-note-sync-service/internal/dto"
	"github.com/haierkeys/fast-note-sync-service/internal/synccursor"
	pkgapp "github.com/haierkeys/fast-note-sync-service/pkg/app"
	"github.com/haierkeys/fast-note-sync-service/pkg/code"
	"github.com/haierkeys/fast-note-sync-service/pkg/keyedmutex"
	"github.com/haierkeys/fast-note-sync-service/pkg/logger"
	"github.com/haierkeys/fast-note-sync-service/pkg/safego"
	"github.com/haierkeys/fast-note-sync-service/pkg/timex"
	"github.com/haierkeys/fast-note-sync-service/pkg/util"

	"go.uber.org/zap"
	"gorm.io/gorm"
)

// FileWSHandler WebSocket file handler
// FileWSHandler WebSocket 文件处理器
// Uses App Container to inject dependencies
// 使用 App Container 注入依赖
type FileWSHandler struct {
	*WSHandler
}

// NewFileWSHandler creates FileWSHandler instance
// NewFileWSHandler 创建 FileWSHandler 实例
func NewFileWSHandler(a *app.App) *FileWSHandler {
	return &FileWSHandler{
		WSHandler: NewWSHandler(a),
	}
}

type FileUploadBinaryChunkSession struct {
	commit          *dto.NoteModifyOrCreateRequest
	owner           *pkgapp.WebsocketClient
	confirmedPrefix int64
	ID              string              // Session ID // 会话 ID
	Vault           string              // Vault Name // 仓库名称
	Path            string              // File Path // 文件路径
	PathHash        string              // File Path Hash // 文件路径哈希值
	ContentHash     string              // File Content Hash // 文件内容哈希值
	Ctime           int64               // Creation time // 创建时间
	Mtime           int64               // Modification time // 修改时间
	Size            int64               // File size // 文件大小
	TotalChunks     int64               // Total chunks // 总分块数
	UploadedChunks  int64               // Uploaded chunks // 已上传分块数
	UploadedBytes   int64               // Uploaded bytes // 已上传字节数
	ChunkSize       int64               // Chunk size // 分块大小
	SavePath        string              // Temp save path // 临时保存路径
	FileHandle      *os.File            // File handle // 文件句柄
	mu              sync.Mutex          // Mutex to protect concurrent operations // 互斥锁，保护并发操作
	CreatedAt       time.Time           // Created time // 创建时间
	CancelFunc      context.CancelFunc  // Cancel function for timeout control // 取消函数，用于超时控制
	inflightChunks  map[uint32]struct{} // Chunks currently being written // 正在写入中的分块索引集合
	uploadedChunks  map[uint32]struct{} // Record of uploaded chunk indices for idempotency // 已上传分块索引记录，用于幂等
	completing      bool                // Whether UploadComplete is currently executing // 是否已有协程进入 UploadComplete
	isCompleted     bool                // Whether upload is completely finished // 上传是否已彻底完成
	Context         string              // Context // 上下文
	ClientOpID      string              // Client operation ID from FileUploadCheck echoed in final ACK // 来自 FileUploadCheck 的客户端操作 ID，在最终 ACK 中原样回显
}

func (s *FileUploadBinaryChunkSession) Cleanup() {
	s.mu.Lock()
	defer s.mu.Unlock()

	// Cancel timeout timer
	// 取消超时定时器
	if s.CancelFunc != nil {
		s.CancelFunc()
		s.CancelFunc = nil
	}
	s.owner = nil

	if s.FileHandle != nil {
		if err := s.FileHandle.Close(); err != nil {
			zap.L().Warn("cleanup: failed to close file handle",
				zap.String(logger.FieldSessionID, s.ID),
				zap.String(logger.FieldPath, s.Path),
				zap.String(logger.FieldMethod, "FileUploadBinaryChunkSession.Cleanup"),
				zap.Error(err),
			)
		}
		s.FileHandle = nil
	}
	// UploadComplete owns the temporary file until the move or error cleanup finishes.
	// 文件交给 UploadComplete 后，仅由完成协程移动或在失败时清理。
	if s.completing && !s.isCompleted {
		return
	}
	// Check if SavePath exists before attempting to remove it
	if s.SavePath != "" {
		if _, err := os.Stat(s.SavePath); err == nil {
			if err := os.Remove(s.SavePath); err != nil {
				zap.L().Warn("cleanup: failed to remove temp file",
					zap.String(logger.FieldSessionID, s.ID),
					zap.String(logger.FieldPath, s.SavePath),
					zap.String(logger.FieldMethod, "FileUploadBinaryChunkSession.Cleanup"),
					zap.Error(err),
				)
			}
		}
		s.SavePath = ""
	}
}

// abortCompletion is called only by the goroutine that claimed completion. A timeout
// may already have detached the session, so clean up through this reference.
// 完成协程独占调用。超时清理可能已移除会话，直接通过原引用回收文件。
func (s *FileUploadBinaryChunkSession) abortCompletion(c *pkgapp.WebsocketClient) {
	c.Server.RemoveSession(c.UserID(), s.ID)
	s.mu.Lock()
	s.isCompleted = true
	s.completing = false
	s.mu.Unlock()
	s.Cleanup()
}

// GetVault returns the vault name of the session safely (implements pkgapp.VaultPathHashGetter).
func (s *FileUploadBinaryChunkSession) GetVault() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.Vault
}

// GetPathHash returns the path hash of the session safely (implements pkgapp.PathHashGetter & VaultPathHashGetter).
func (s *FileUploadBinaryChunkSession) GetPathHash() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.PathHash
}

// GetContext returns the context string of the session safely.
func (s *FileUploadBinaryChunkSession) GetContext() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.Context
}

func (s *FileUploadBinaryChunkSession) GetCreatedAt() time.Time {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.CreatedAt
}

// uploadMessage snapshots session upload metadata safely under s.mu.
func (s *FileUploadBinaryChunkSession) uploadMessage() dto.FileSyncUploadMessage {
	s.mu.Lock()
	defer s.mu.Unlock()
	return dto.FileSyncUploadMessage{
		Path:      s.Path,
		PathHash:  s.PathHash,
		SessionID: s.ID,
		ChunkSize: s.ChunkSize,
	}
}

// FileDownloadChunkSession defines the session state for file chunk download
// Used to track progress and file info for large file chunk downloads
// FileDownloadChunkSession 定义文件分块下载的会话状态。
// 用于跟踪大文件分块下载的进度和文件信息。
type FileDownloadChunkSession struct {
	Window      *pkgapp.DownloadWindow
	SessionID   string // Session ID // 会话 ID
	Path        string // File path (for logging) // 文件路径(用于日志)
	Size        int64  // File size // 文件大小
	TotalChunks int64  // Total chunks // 总分块数
	ChunkSize   int64  // Chunk size // 分块大小
	SavePath    string // File actual save path // 文件实际保存路径
	ContentHash string // Content hash // 内容哈希
}

// FileUploadCheck checks file upload request, initializes upload session or confirms no upload needed
// FileUploadCheck 检查文件上传请求，初始化上传会话或确认无需上传。
func (h *FileWSHandler) FileUploadCheck(c *pkgapp.WebsocketClient, msg *pkgapp.WebSocketMessage) {
	params := &dto.FileUpdateCheckRequest{}

	// Bind and validate parameters
	// 绑定并验证参数
	valid, errs := c.BindAndValidWithAction(msg.Type, msg.Data, params)
	if !valid {
		h.respondErrorWithData(c, code.ErrorInvalidParams.WithDetails(errs.ErrorsToString()), errs, errs.MapsToString(), "websocket_router.file.FileUploadCheck.BindAndValid", msg)
		return
	}
	if !validateClientOpID(c, msg, params.ClientOpID, params.Vault, params.Context, params.Path) {
		return
	}
	params.Path, params.PathHash = normalizePathAndHash(params.Path, params.PathHash)

	// Required parameter validation
	// 必填参数校验
	if params.PathHash == "" {
		c.ToResponse(code.ErrorInvalidParams.WithDetails("pathHash is required").WithVault(params.Vault).WithContext(params.Context).WithPath(params.Path).WithClientOpID(params.ClientOpID), msg.Type)
		return
	}
	if params.ContentHash == "" {
		c.ToResponse(code.ErrorInvalidParams.WithDetails("contentHash is required").WithVault(params.Vault).WithContext(params.Context).WithPath(params.Path).WithClientOpID(params.ClientOpID), msg.Type)
		return
	}
	if params.Mtime == 0 {
		c.ToResponse(code.ErrorInvalidParams.WithDetails("mtime is required").WithVault(params.Vault).WithContext(params.Context).WithPath(params.Path).WithClientOpID(params.ClientOpID), msg.Type)
		return
	}
	if params.Ctime == 0 {
		c.ToResponse(code.ErrorInvalidParams.WithDetails("ctime is required").WithVault(params.Vault).WithContext(params.Context).WithPath(params.Path).WithClientOpID(params.ClientOpID), msg.Type)
		return
	}
	if !util.ValidateSafeRelPath(params.Path) {
		c.ToResponse(code.ErrorInvalidPath.WithPath(params.Path).WithVault(params.Vault).WithContext(params.Context).WithClientOpID(params.ClientOpID), msg.Type)
		return
	}
	// Silently ignore OS junk files with LastTime: 0 Ack so the client releases its concurrency slot without advancing the sync cursor.
	// 静默忽略系统垃圾文件并回 LastTime: 0 的 Ack，使客户端释放并发槽位且不推进同步游标。
	if h.rejectsSystemJunk(params.Path) {
		h.logSystemJunkIgnored(c, "FileUploadCheck", params.Path)
		c.ToResponse(code.Success.WithData(dto.FileUploadAckMessage{
			ClientOpID: params.ClientOpID,
			Path:       params.Path,
			PathHash:   params.PathHash,
		}).WithVault(params.Vault).WithContext(params.Context), string(FileUploadAck))
		return
	}

	ctx := c.Context()

	pkgapp.NoteModifyLog(c.TraceID, c.User.UID, "FileUploadCheck", params.Path, params.Vault)

	// Check and create vault, internally uses SF to merge concurrent requests, avoiding duplicate creation issues
	// 检查并创建仓库，内部使用SF合并并发请求, 避免重复创建问题
	h.App.VaultService.GetOrCreate(ctx, c.User.UID, params.Vault)

	// 检查文件更新状态
	fileService := h.App.GetFileService(c.ClientType(), c.ClientName(), c.ClientVersion())
	updateMode, fileSvc, err := fileService.UploadCheck(ctx, c.User.UID, params)

	if err != nil {
		h.respondError(c, code.ErrorFileUploadCheckFailed, err, "websocket_router.file.FileUploadCheck.UploadCheck", msg)
		return
	}

	// UpdateContent 或 Create 模式，需要客户端上传文件
	switch updateMode {
	case "UpdateContent", "Create":

		session, err := h.handleFileUploadSessionCreate(c, params.Vault, params.Path, params.PathHash, params.ContentHash, params.Size, params.Ctime, params.Mtime, params.Context, params.ClientOpID)
		if err != nil {
			h.respondError(c, code.ErrorFileUploadCheckFailed, err, "websocket_router.file.FileUploadCheck.handleFileUploadSessionCreate", msg)
			return
		}

		c.ToResponse(code.Success.WithData(
			session.uploadMessage(),
		).WithVault(params.Vault).WithContext(params.Context), FileUpload)
		return

	case "UpdateMtime":
		// 当用户 mtime 小于服务端 mtime 时，通知用户更新mtime
		if fileSvc == nil {
			c.ToResponse(code.ErrorFileUploadCheckFailed.WithPath(params.Path).WithVault(params.Vault).WithContext(params.Context).WithClientOpID(params.ClientOpID), msg.Type)
			return
		}
		c.ToResponse(code.Success.WithData(
			dto.FileSyncMtimeMessage{
				Path:             fileSvc.Path,
				Ctime:            fileSvc.Ctime,
				Mtime:            fileSvc.Mtime,
				UpdatedTimestamp: fileSvc.UpdatedTimestamp,
				Revision:         computeFileDTORevision(h.App, c.User.UID, fileSvc),
			},
		).WithVault(params.Vault).WithContext(params.Context), FileSyncMtime)
		return
	case "":
		if fileSvc == nil && params.ClientOpID == "" {
			c.ToResponse(code.SuccessNoUpdate.WithVault(params.Vault).WithContext(params.Context))
			return
		}
		// Even a no-op upload owns a client slot until a path-specific reply.
		ack := dto.FileUploadAckMessage{Path: params.Path, PathHash: params.PathHash, ClientOpID: params.ClientOpID}
		if fileSvc != nil {
			// No-op checks must not advance the client sync watermark.
			if params.Mtime <= fileSvc.Mtime {
				ack.Revision = computeFileDTORevision(h.App, c.User.UID, fileSvc)
			}
		}
		c.ToResponse(code.Success.WithData(ack).WithVault(params.Vault).WithContext(params.Context), FileUploadAck)
	default:
		c.ToResponse(code.ErrorFileUploadCheckFailed.WithPath(params.Path).WithVault(params.Vault).WithContext(params.Context).WithClientOpID(params.ClientOpID), msg.Type)
	}
}

// FileUploadChunkBinary handles binary data for file chunk upload.
// FileUploadChunkBinary 处理文件分块上传的二进制数据。
func (h *FileWSHandler) FileUploadChunkBinary(c *pkgapp.WebsocketClient, data []byte) {
	// Defense-in-depth auth guard in case binary frames ever reach this handler without an authenticated user (PR #502).
	// 纵深鉴权守卫：若未认证连接意外进入二进制分块上传处理器，立即拒绝（PR #502）。
	if c == nil || c.User == nil {
		if c != nil {
			h.logWarn(c, "FileUploadChunkBinary: unauthenticated binary frame rejected")
			c.ToResponse(code.ErrorNotUserAuthToken)
		}
		return
	}

	// Check if context is cancelled (connection might be closed)
	// 检查 context 是否已取消（连接可能已关闭）
	select {
	case <-c.Context().Done():
		h.logInfo(c, "FileUploadChunkBinary: context cancelled, skipping chunk processing")
		return
	default:
	}

	// Verify permissions (file_w scope required for file chunk upload)
	// 校验权限 (文件分块上传需要拥有 file_w 权限范围)
	if !pkgapp.VerifyPermissions(c.GetScope(), "ws", c.ClientType(), "file_w") {
		h.logWarn(c, "FileUploadChunkBinary: permission denied for file_w")
		c.RespondUploadError(code.ErrorAuthTokenScopeRestricted.WithDetails("Permission denied: file_w"), data)
		return
	}

	if len(data) < 40 {
		h.logError(c, "websocket_router.file.FileUploadChunkBinary", fmt.Errorf("invalid data length: %d", len(data)))
		c.RespondUploadError(code.ErrorInvalidParams.WithDetails("invalid chunk header"), data)
		return
	}

	// Parse session ID and chunk index
	// 解析会话 ID 和分块索引
	sessionID := string(data[:36])
	chunkIndex := binary.BigEndian.Uint32(data[36:40])
	chunkData := data[40:]

	uidStr := c.UserID()
	// Get session from global server (supports cross-connection)
	// 从全局服务器获取会话 (支持跨连接)
	binarySession := c.Server.GetSession(uidStr, sessionID)

	if binarySession == nil {
		h.logError(c, "websocket_router.file.FileUploadChunkBinary", fmt.Errorf("session not found: %s", sessionID))
		c.ToResponse(code.ErrorFileUploadSessionNotFound.WithData(map[string]string{
			"sessionID": sessionID,
		}))
		return
	}

	session, ok := binarySession.(*FileUploadBinaryChunkSession)
	if !ok || session == nil {
		h.logError(c, "websocket_router.file.FileUploadChunkBinary", fmt.Errorf("session is nil: %s", sessionID))
		c.ToResponse(code.ErrorFileUploadSessionNotFound.WithData(map[string]string{
			"sessionID": sessionID,
		}))
		return
	}

	// Verify Vault restriction for binary chunk upload session (#458, fail-closed)
	session.mu.Lock()
	sessionVault, sessionCtx, sessionPath := session.Vault, session.Context, session.Path
	session.mu.Unlock()
	if allowedVaults := c.GetVaults(); allowedVaults != "" {
		if sessionVault == "" || !util.VerifyVaultAccess(allowedVaults, sessionVault) {
			h.logWarn(c, "FileUploadChunkBinary: vault access restricted",
				zap.String("sessionID", sessionID),
				zap.String("vault", sessionVault))
			resp := code.ErrorAuthTokenScopeRestricted.WithDetails("Vault access restricted: " + sessionVault)
			if sessionVault != "" {
				resp = resp.WithVault(sessionVault)
			}
			if sessionCtx != "" {
				resp = resp.WithContext(sessionCtx)
			}
			c.ToResponse(resp.WithData(map[string]string{"sessionID": sessionID, "path": sessionPath}))
			return
		}
	}

	session.mu.Lock()
	// 1. Check if completely finished or currently completing (Idempotency for late/duplicate chunks)
	if session.isCompleted || session.completing {
		session.mu.Unlock()
		c.ToResponse(code.Success)
		return
	}

	// 2. Validate chunk bounds (handle 0-byte files explicitly: allow chunkIndex==0 && len==0)
	var offset int64
	if session.Size == 0 {
		if chunkIndex != 0 || len(chunkData) != 0 {
			sessPath := session.Path
			session.mu.Unlock()
			h.respondErrorWithData(c, code.ErrorInvalidParams.WithDetails("invalid chunk for empty file").WithVault(sessionVault).WithContext(sessionCtx),
				fmt.Errorf("invalid chunk for empty file: index=%d len=%d", chunkIndex, len(chunkData)),
				map[string]string{"sessionID": sessionID, "path": sessPath},
				"websocket_router.file.FileUploadChunkBinary.BoundsCheck")
			return
		}
		offset = 0
	} else {
		offset = int64(chunkIndex) * session.ChunkSize
		if session.ChunkSize <= 0 || int64(chunkIndex) >= session.TotalChunks || offset < 0 || offset >= session.Size ||
			int64(len(chunkData)) != min(session.ChunkSize, session.Size-offset) {
			sessPath := session.Path
			totalChunks := session.TotalChunks
			totalSize := session.Size
			session.mu.Unlock()
			h.respondErrorWithData(c, code.ErrorInvalidParams.WithDetails("chunk out of bounds").WithVault(sessionVault).WithContext(sessionCtx),
				fmt.Errorf("chunk out of bounds: index=%d totalChunks=%d offset=%d len=%d size=%d", chunkIndex, totalChunks, offset, len(chunkData), totalSize),
				map[string]string{"sessionID": sessionID, "path": sessPath},
				"websocket_router.file.FileUploadChunkBinary.BoundsCheck")
			return
		}
	}

	if session.uploadedChunks == nil {
		session.uploadedChunks = make(map[uint32]struct{})
	}
	if session.inflightChunks == nil {
		session.inflightChunks = make(map[uint32]struct{})
	}

	// 3. Check if chunk index has been uploaded or is currently in-flight (Idempotency for duplicate/concurrent chunks)
	if _, uploaded := session.uploadedChunks[chunkIndex]; uploaded {
		session.mu.Unlock()
		c.ToResponse(code.Success)
		return
	}
	if _, inflight := session.inflightChunks[chunkIndex]; inflight {
		session.mu.Unlock()
		c.ToResponse(code.Success)
		return
	}

	if session.FileHandle == nil {
		if session.SavePath == "" {
			session.mu.Unlock()
			c.ToResponse(code.ErrorFileUploadSessionNotFound.WithData(map[string]string{
				"sessionID": sessionID,
				"path":      sessionPath,
			}).WithVault(sessionVault).WithContext(sessionCtx))
			return
		}
		// Lazy initialize file handle on first chunk
		f, err := os.Create(session.SavePath)
		if err != nil {
			session.mu.Unlock()
			h.handleFileUploadSessionCleanup(c, sessionID)
			h.respondErrorWithData(c, code.ErrorFileUploadFailed.WithVault(sessionVault).WithContext(sessionCtx), err, map[string]string{"sessionID": sessionID, "path": sessionPath}, "websocket_router.file.FileUploadChunkBinary.Create")
			return
		}
		session.FileHandle = f
	}
	fileHandle := session.FileHandle
	session.inflightChunks[chunkIndex] = struct{}{}
	session.mu.Unlock()

	if len(chunkData) > 0 {
		if _, err := fileHandle.WriteAt(chunkData, offset); err != nil {
			session.mu.Lock()
			delete(session.inflightChunks, chunkIndex)
			session.mu.Unlock()
			// Cleanup session on fatal error
			h.handleFileUploadSessionCleanup(c, sessionID)
			h.respondErrorWithData(c, code.ErrorFileUploadFailed.WithVault(sessionVault).WithContext(sessionCtx), err, map[string]string{"sessionID": sessionID, "path": sessionPath}, "websocket_router.file.FileUploadChunkBinary.WriteAt")
			return
		}
	}

	// Commit chunk and atomically claim UploadComplete so at most ONE goroutine enters completion.
	session.mu.Lock()
	delete(session.inflightChunks, chunkIndex)
	session.uploadedChunks[chunkIndex] = struct{}{}
	session.UploadedChunks = int64(len(session.uploadedChunks))
	session.UploadedBytes += int64(len(chunkData))
	oldPrefix := session.confirmedPrefix
	session.confirmedPrefix = pkgapp.ContiguousChunks(oldPrefix, session.uploadedChunks)
	next, block, pathHashForAck := session.confirmedPrefix, session.ChunkSize, session.PathHash
	checkpoint := session.Size >= 8<<20 && (next/4 > oldPrefix/4 || next == 1)

	expectedChunks := session.TotalChunks
	if session.Size == 0 && expectedChunks == 0 {
		expectedChunks = 1
	}

	shouldComplete := len(session.uploadedChunks) == int(expectedChunks) && len(session.inflightChunks) == 0 && !session.completing && !session.isCompleted
	var cancelFunc context.CancelFunc
	var handleToClose *os.File
	var svcParams *dto.FileUpdateRequest
	var uploadedPath, uploadedPathHash string
	var uploadedBytes, uploadedChunksCount, totalSize int64
	if shouldComplete {
		sessionCtx = session.Context
		session.completing = true
		cancelFunc = session.CancelFunc
		session.CancelFunc = nil
		handleToClose = session.FileHandle
		session.FileHandle = nil
		uploadedPath = session.Path
		uploadedPathHash = session.PathHash
		uploadedBytes = session.UploadedBytes
		uploadedChunksCount = session.UploadedChunks
		totalSize = session.Size
		svcParams = &dto.FileUpdateRequest{
			Vault:       session.Vault,
			Path:        session.Path,
			PathHash:    session.PathHash,
			ContentHash: session.ContentHash,
			SavePath:    session.SavePath,
			Size:        session.Size,
			Ctime:       session.Ctime,
			Mtime:       session.Mtime,
		}
	}
	session.mu.Unlock()

	if !shouldComplete {
		if checkpoint {
			c.ConfirmUploadPrefix(sessionVault, sessionID, sessionPath, pathHashForAck, next, block)
		}
		return
	}

	h.logInfo(c, "FileUploadComplete: upload finished",
		zap.String("sessionID", sessionID),
		zap.String("path", uploadedPath),
		zap.Int64("uploadedBytes", uploadedBytes),
		zap.Int64("totalSize", totalSize),
		zap.Int64("uploadedChunks", uploadedChunksCount),
		zap.Int64("totalChunks", expectedChunks))

	// Cancel timeout timer
	if cancelFunc != nil {
		cancelFunc()
	}

	// Close temp file handle
	if handleToClose != nil {
		if err := handleToClose.Close(); err != nil {
			session.abortCompletion(c)
			h.respondErrorWithData(c, code.ErrorFileUploadFailed.WithVault(sessionVault).WithContext(sessionCtx), err, map[string]string{"sessionID": sessionID, "path": uploadedPath}, "websocket_router.file.FileUploadChunkBinary.Close")
			return
		}
	}

	ctx := c.Context()

	if session.commit != nil {
		defer session.abortCompletion(c)
		p := *session.commit
		p.Context = sessionCtx
		h.finishFileCommit(c, &p, svcParams.SavePath)
		return
	}
	// Check and create vault, internally uses SF to merge concurrent requests, avoiding duplicate creation issues
	h.App.VaultService.GetOrCreate(ctx, c.User.UID, sessionVault)

	// Update or create file record (DAO layer will automatically move temp file from SavePath to f_{id} folder)
	fileService := h.App.GetFileService(c.ClientType(), c.ClientName(), c.ClientVersion())
	_, fileSvc, err := fileService.UploadComplete(ctx, c.User.UID, svcParams)

	if err != nil {
		if errors.Is(err, code.ErrorStaleReviveRejected) {
			session.mu.Lock()
			stalePath := session.Path
			stalePathHash := session.PathHash
			staleVault := session.Vault
			staleCtx := session.Context
			staleClientOpID := session.ClientOpID
			staleCtime := session.Ctime
			staleMtime := session.Mtime
			staleSize := session.Size
			session.mu.Unlock()
			c.ToResponse(code.Success.WithData(dto.FileUploadAckMessage{
				ClientOpID: staleClientOpID,
				Path:       stalePath,
				PathHash:   stalePathHash,
			}).WithVault(staleVault).WithContext(staleCtx), string(FileUploadAck))
			c.ToResponse(code.Success.WithData(dto.FileSyncDeleteMessage{
				Path:     stalePath,
				PathHash: stalePathHash,
				Ctime:    staleCtime,
				Mtime:    staleMtime,
				Size:     staleSize,
			}).WithVault(staleVault).WithContext(staleCtx), string(FileSyncDelete))
			session.abortCompletion(c)
			return
		}
		// Clean up session and temp file on UploadComplete failure to avoid leaking temp files & zombie sessions
		session.abortCompletion(c)
		h.respondErrorWithData(c, code.ErrorFileModifyOrCreateFailed.WithVault(sessionVault).WithContext(sessionCtx), err, map[string]string{
			"sessionID": sessionID,
			"path":      uploadedPath,
		}, "websocket_router.file.FileUploadChunkBinary.UploadComplete")
		return
	}

	// Atomically read latest session target path (may have been updated by concurrent FileRename) and mark isCompleted (#395).
	session.mu.Lock()
	finalPath := session.Path
	finalPathHash := session.PathHash
	finalCtx := session.Context
	finalClientOpID := session.ClientOpID
	session.isCompleted = true
	session.completing = false
	session.mu.Unlock()
	c.Server.RemoveSession(uidStr, sessionID)

	// Tombstone anti-resurrection check (PR #480):
	// If the server record remains Action == "delete", do not broadcast update; send ack to clear slot + FileSyncDelete to converge sender.
	if fileSvc != nil && fileSvc.Action == "delete" {
		c.ToResponse(code.Success.WithData(dto.FileUploadAckMessage{
			LastTime:   fileSvc.UpdatedTimestamp,
			Path:       finalPath,
			PathHash:   finalPathHash,
			ClientOpID: finalClientOpID,
			Revision:   computeFileDTORevision(h.App, c.User.UID, fileSvc),
		}).WithVault(sessionVault).WithContext(finalCtx), string(FileUploadAck))
		c.ToResponse(code.Success.WithData(dto.FileSyncDeleteMessage{
			Path:             fileSvc.Path,
			PathHash:         fileSvc.PathHash,
			Ctime:            fileSvc.Ctime,
			Mtime:            fileSvc.Mtime,
			Size:             fileSvc.Size,
			UpdatedTimestamp: fileSvc.UpdatedTimestamp,
		}).WithVault(sessionVault).WithContext(finalCtx), FileSyncDelete)
		return
	}

	// Close FileRename vs UploadComplete race (#395):
	// If FileRename updated session.Path/PathHash while UploadComplete was in flight, immediately apply a compensating Rename.
	skipBroadcast := false
	if fileSvc != nil && (finalPath != uploadedPath || finalPathHash != uploadedPathHash) {
		h.logInfo(c, "FileUploadChunkBinary: session renamed during UploadComplete, executing compensating rename",
			zap.String("sessionID", sessionID),
			zap.String("fromPath", uploadedPath),
			zap.String("toPath", finalPath))
		_, renamedFile, renameErr := fileService.Rename(ctx, c.User.UID, &dto.FileRenameRequest{
			Vault:       sessionVault,
			Path:        finalPath,
			PathHash:    finalPathHash,
			OldPath:     uploadedPath,
			OldPathHash: uploadedPathHash,
			Context:     finalCtx,
		})
		if renameErr != nil {
			if errors.Is(renameErr, code.ErrorFileNotFound) {
				// Concurrent FileRename already succeeded against the DB record and broadcast FileSyncRename.
				skipBroadcast = true
			} else {
				h.logError(c, "websocket_router.file.FileUploadChunkBinary.CompensatingRename", renameErr)
			}
		} else if renamedFile != nil {
			fileSvc = renamedFile
		}
	}

	// Always send FileUploadAck to client, even if fileSvc is nil (defensive edge case)
	var ackLastTime int64
	var fileRev string
	if fileSvc != nil {
		ackLastTime = fileSvc.UpdatedTimestamp
		if !skipBroadcast {
			fileRev = computeFileDTORevision(h.App, c.User.UID, fileSvc)
		}
	}

	// Reply to sender with ack carrying server timestamp, so client can update lastFileSyncTime
	c.ToResponse(code.Success.WithData(dto.FileUploadAckMessage{
		LastTime:   ackLastTime,
		Path:       finalPath,
		PathHash:   finalPathHash,
		ClientOpID: finalClientOpID,
		Revision:   fileRev,
	}).WithVault(sessionVault).WithContext(finalCtx), string(FileUploadAck))

	// Broadcast file update message (only when fileSvc is available and not superseded by concurrent rename)
	if fileSvc != nil && !skipBroadcast {
		c.BroadcastResponse(code.Success.WithData(
			dto.FileSyncModifyMessage{
				Path:             fileSvc.Path,
				PathHash:         fileSvc.PathHash,
				ContentHash:      fileSvc.ContentHash,
				Size:             fileSvc.Size,
				Ctime:            fileSvc.Ctime,
				Mtime:            fileSvc.Mtime,
				UpdatedTimestamp: fileSvc.UpdatedTimestamp,
				Revision:         fileRev,
			},
		).WithVault(sessionVault), true, FileSyncUpdate)
	} else if fileSvc == nil {
		h.logInfo(c, "FileUploadChunkBinary: fileSvc is nil, ack sent but skipping broadcast", zap.String("path", finalPath))
	}
}

// FileDelete handles file deletion request.
// FileDelete 处理文件删除请求。
func (h *FileWSHandler) FileDelete(c *pkgapp.WebsocketClient, msg *pkgapp.WebSocketMessage) {
	params := &dto.FileDeleteRequest{}

	valid, errs := c.BindAndValidWithAction(msg.Type, msg.Data, params)
	if !valid {
		h.respondErrorWithData(c, code.ErrorInvalidParams.WithDetails(errs.ErrorsToString()), errs, errs.MapsToString(), "websocket_router.file.FileDelete.BindAndValid", msg)
		return
	}
	if !validateClientOpID(c, msg, params.ClientOpID, params.Vault, params.Context, params.Path) {
		return
	}
	params.Path, params.PathHash = normalizePathAndHash(params.Path, params.PathHash)

	ctx := c.Context()

	pkgapp.NoteModifyLog(c.TraceID, c.User.UID, "FileDelete", params.Path, params.Vault)

	// 获取或创建仓库
	h.App.VaultService.GetOrCreate(ctx, c.User.UID, params.Vault)

	// Execute deletion logic
	// 执行删除逻辑
	fileService := h.App.GetFileService(c.ClientType(), c.ClientName(), c.ClientVersion())
	fileSvc, err := fileService.Delete(ctx, c.User.UID, params)

	if err != nil {
		h.respondError(c, code.ErrorFileDeleteFailed, err, "websocket_router.file.FileDelete.Delete", msg)
		return
	}

	c.ToResponse(code.Success.WithData(dto.FileDeleteAckMessage{
		LastTime:   fileSvc.UpdatedTimestamp,
		Path:       fileSvc.Path,
		PathHash:   fileSvc.PathHash,
		ClientOpID: params.ClientOpID,
		Revision:   computeFileDTORevision(h.App, c.User.UID, fileSvc),
	}).WithVault(params.Vault).WithContext(params.Context), string(FileDeleteAck))

	// 记录不存在或已删除（幂等重复删除）：只回 Ack，不广播，避免向其他设备重复下发删除
	if fileSvc.Unchanged {
		return
	}

	// Broadcast file deletion message
	// 广播文件删除消息
	c.BroadcastResponse(code.Success.WithData(
		dto.FileSyncDeleteMessage{
			Path:             fileSvc.Path,
			PathHash:         fileSvc.PathHash,
			Ctime:            fileSvc.Ctime,
			Mtime:            fileSvc.Mtime,
			Size:             fileSvc.Size,
			UpdatedTimestamp: fileSvc.UpdatedTimestamp,
		},
	).WithVault(params.Vault), true, FileSyncDelete)
}

// FileRename handles file rename request.
// FileRename 处理文件重命名请求。
func (h *FileWSHandler) FileRename(c *pkgapp.WebsocketClient, msg *pkgapp.WebSocketMessage) {
	params := &dto.FileRenameRequest{}
	valid, errs := c.BindAndValidWithAction(msg.Type, msg.Data, params)
	if !valid {
		h.respondErrorWithData(c, code.ErrorInvalidParams.WithDetails(errs.ErrorsToString()), errs, errs.MapsToString(), "websocket_router.file.FileRename.BindAndValid", msg)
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
		h.logSystemJunkIgnored(c, "FileRename", params.Path)
		c.ToResponse(code.Success.WithData(dto.FileRenameAckMessage{
			ClientOpID: params.ClientOpID,
			Path:       params.Path,
			PathHash:   params.PathHash,
		}).WithVault(params.Vault).WithContext(params.Context), string(FileRenameAck))
		return
	}

	uid := c.User.UID
	uidStr := strconv.FormatInt(uid, 10)

	// Check if there is an active upload session for the (vault, oldPathHash) pair (#395)
	// 按 (Vault, OldPathHash) 隔离查找活跃上传会话，避免跨库误改
	var redirectedSession bool
	activeSession := c.Server.GetSessionByVaultAndPathHash(uidStr, params.Vault, params.OldPathHash)
	if activeSession != nil {
		if sess, ok := activeSession.(*FileUploadBinaryChunkSession); ok {
			sess.mu.Lock()
			if !sess.isCompleted && sess.commit == nil {
				sess.Path = params.Path
				sess.PathHash = params.PathHash
				redirectedSession = true
			}
			sess.mu.Unlock()
		}
	}

	fileService := h.App.GetFileService(c.ClientType(), c.ClientName(), c.ClientVersion())
	oldFile, newFile, err := fileService.Rename(c.Context(), uid, params)
	if err != nil {
		// If DB record not found but we redirected an in-flight upload session, return FileRenameAck cleanly.
		if errors.Is(err, code.ErrorFileNotFound) && redirectedSession {
			now := timex.Now().UnixMilli()
			c.ToResponse(code.Success.WithData(dto.FileRenameAckMessage{
				LastTime:   now,
				Path:       params.Path,
				PathHash:   params.PathHash,
				ClientOpID: params.ClientOpID,
			}).WithVault(params.Vault).WithContext(params.Context), string(FileRenameAck))
			return
		}
		h.respondError(c, code.ErrorFileRenameFailed, err, "websocket_router.file.FileRename.Rename", msg)
		return
	}

	// Reply to sender with ack carrying server timestamp, so client can update lastFileSyncTime
	// 回复发送方携带服务端时间戳的 ack，让客户端可以更新 lastFileSyncTime
	fileRev := computeFileDTORevision(h.App, uid, newFile)
	c.ToResponse(code.Success.WithData(dto.FileRenameAckMessage{
		LastTime:   newFile.UpdatedTimestamp,
		Path:       newFile.Path,
		PathHash:   newFile.PathHash,
		ClientOpID: params.ClientOpID,
		Revision:   fileRev,
	}).WithVault(params.Vault).WithContext(params.Context), string(FileRenameAck))

	c.BroadcastResponse(code.Success.WithData(
		dto.FileSyncRenameMessage{
			Path:             newFile.Path,
			PathHash:         newFile.PathHash,
			ContentHash:      newFile.ContentHash,
			Ctime:            newFile.Ctime,
			Mtime:            newFile.Mtime,
			Size:             newFile.Size,
			OldPath:          oldFile.Path,
			OldPathHash:      oldFile.PathHash,
			UpdatedTimestamp: newFile.UpdatedTimestamp,
			Revision:         fileRev,
		},
	).WithVault(params.Vault), true, FileSyncRename)
}

// FileChunkDownload handles file chunk download request.
// Client requests file download via this interface, server creates download session and starts sending chunks.
// FileChunkDownload 处理文件分片下载请求。
// 客户端通过此接口请求下载文件,服务端创建下载会话并开始发送分片。
func (h *FileWSHandler) FileChunkDownload(c *pkgapp.WebsocketClient, msg *pkgapp.WebSocketMessage) {
	params := &dto.FileGetRequest{}

	valid, errs := c.BindAndValidWithAction(msg.Type, msg.Data, params)
	if !valid {
		h.respondErrorWithData(c, code.ErrorInvalidParams.WithDetails(errs.ErrorsToString()), errs, errs.MapsToString(), "websocket_router.file.FileChunkDownload.BindAndValid", msg)
		return
	}
	params.Path, params.PathHash = normalizePathAndHash(params.Path, params.PathHash)

	ctx := c.Context()

	pkgapp.NoteModifyLog(c.TraceID, c.User.UID, "FileChunkDownload", params.Path, params.Vault)

	// 获取或创建仓库
	h.App.VaultService.GetOrCreate(ctx, c.User.UID, params.Vault)

	// Get file info
	// 获取文件信息
	fileService := h.App.GetFileService(c.ClientType(), c.ClientName(), c.ClientVersion())
	fileSvc, err := fileService.Get(ctx, c.User.UID, params)

	if err != nil {
		h.respondError(c, code.ErrorFileGetFailed, err, "websocket_router.file.FileChunkDownload.Get", msg)
		return
	}

	// Check if file exists on disk
	// 检查文件是否存在于磁盘
	if _, err := os.Stat(fileSvc.SavePath); os.IsNotExist(err) {
		h.respondError(c, code.ErrorFileGetFailed, fmt.Errorf("file not found on disk: %s (path: %s, pathHash: %s)", fileSvc.SavePath, fileSvc.Path, fileSvc.PathHash), "websocket_router.file.FileChunkDownload.Stat", msg)
		return
	}

	// Create download session
	// 创建下载会话
	sessionID := uuid.New().String()
	chunkSize := getChunkSizeFromConfig(h.App.Config()) // 从注入的配置获取

	// Calculate total chunks
	// 计算总分块数
	totalChunks := util.Ceil(fileSvc.Size, chunkSize)

	// Initialize download session
	// 初始化下载会话
	session := &FileDownloadChunkSession{
		SessionID:   sessionID,
		Path:        fileSvc.Path,
		Size:        fileSvc.Size,
		TotalChunks: totalChunks,
		ChunkSize:   chunkSize,
		SavePath:    fileSvc.SavePath,
		ContentHash: fileSvc.ContentHash,
	}

	session.Window = c.NewDownloadWindow(params.Vault, sessionID, session.Size, chunkSize)
	if session.Window != nil {
		c.AnnounceDownload(session.Window, params.Context, map[string]any{
			"sessionId": sessionID, "path": fileSvc.Path, "size": session.Size, "chunkSize": chunkSize,
			"totalChunks": totalChunks, "contentHash": session.ContentHash, "mtime": fileSvc.Mtime, "ctime": fileSvc.Ctime,
		})
	} else {
		// Send download ready message
		// 发送下载准备消息
		c.ToResponse(code.Success.WithData(
			dto.FileSyncDownloadMessage{
				Path:        fileSvc.Path,
				ContentHash: session.ContentHash,
				Ctime:       fileSvc.Ctime,
				Mtime:       fileSvc.Mtime,
				SessionID:   session.SessionID,
				ChunkSize:   session.ChunkSize,
				TotalChunks: session.TotalChunks,
				Size:        session.Size,
			},
		).WithVault(params.Vault).WithContext(params.Context), FileSyncChunkDownload)
	}

	// Start chunk sending, pass timeout and logger
	// 启动分片发送,传入超时时间和 logger
	safego.Go(h.App.Logger(), func() { h.handleFileChunkDownloadSendChunks(c, session) })
}

// FileSync batch checks if user files need update.
// Compares file list between client and server, deciding which files need upload, update or delete.
// FileSync 批量检测用户文件是否需要更新。
// 对比客户端和服务端的文件列表，决定哪些文件需要上传、更新或删除。
func (h *FileWSHandler) FileSync(c *pkgapp.WebsocketClient, msg *pkgapp.WebSocketMessage) {
	params := &dto.FileSyncRequest{}

	valid, errs := c.BindAndValidWithAction(msg.Type, msg.Data, params)
	if !valid {
		h.respondErrorWithData(c, code.ErrorInvalidParams.WithDetails(errs.ErrorsToString()), errs, errs.MapsToString(), "websocket_router.file.FileSync.BindAndValid", msg)
		return
	}
	if cfg := h.App.Config(); cfg != nil && cfg.Server.RequireResourceCommit && params.Direction != syncPull {
		c.ToResponse(code.ErrorInvalidParams.WithDetails("STRICT_SYNC_READ_ONLY").WithContext(params.Context).WithVault(params.Vault), msg.Type)
		return
	}

	// 分批协议快速路径：totalBatches <= 1 时直接执行，无需缓存归集
	// Fast path: totalBatches <= 1 means single batch, skip cache accumulation
	entry, created, ok := beginSyncBatch(c, params.Context, "file",
		syncBatchScope{vault: params.Vault, direction: params.Direction, lastTime: params.LastTime}, params.BatchIndex, params.TotalBatches)
	if !ok {
		return
	}
	if entry != nil {
		uid := c.User.UID
		if created {
			h.App.Logger().Debug("websocket_router.file.FileSync: created new batch cache entry",
				zap.String(logger.FieldTraceID, c.TraceID),
				zap.String("context", params.Context),
				zap.Int("batchIndex", params.BatchIndex),
				zap.Int("totalBatches", params.TotalBatches))
		}

		items := make([]interface{}, len(params.Files))
		for i, f := range params.Files {
			items[i] = f
		}
		delItems := make([]interface{}, len(params.DelFiles))
		for i, df := range params.DelFiles {
			delItems[i] = df
		}
		missingItems := make([]interface{}, len(params.MissingFiles))
		for i, mf := range params.MissingFiles {
			missingItems[i] = mf
		}

		ready, rawItems, rawDelItems, rawMissingItems := entry.collectBatch(
			uid, params.Context, "file", params.BatchIndex, items, delItems, missingItems,
		)

		// 无条件先回 BatchAck（含集齐的最后一批）
		c.ToResponse(code.Success.WithData(map[string]interface{}{
			"context":    params.Context,
			"batchIndex": params.BatchIndex,
		}).WithVault(params.Vault).WithContext(params.Context), FileSyncBatchAck)

		if !ready {
			return
		}

		allFiles := make([]dto.FileSyncCheckRequest, 0, len(rawItems))
		for _, item := range rawItems {
			allFiles = append(allFiles, item.(dto.FileSyncCheckRequest))
		}
		params.Files = allFiles

		allDelFiles := make([]dto.FileSyncDelFile, 0, len(rawDelItems))
		for _, item := range rawDelItems {
			allDelFiles = append(allDelFiles, item.(dto.FileSyncDelFile))
		}
		params.DelFiles = allDelFiles

		allMissingFiles := make([]dto.FileSyncDelFile, 0, len(rawMissingItems))
		for _, item := range rawMissingItems {
			allMissingFiles = append(allMissingFiles, item.(dto.FileSyncDelFile))
		}
		params.MissingFiles = allMissingFiles
	}

	h.doFileSync(c, params)
}

func (h *FileWSHandler) doFileSync(c *pkgapp.WebsocketClient, params *dto.FileSyncRequest) {
	syncDownloadDropStale(connDoneChan(c), "file", params.Context)
	ctx := c.Context()
	pullOnly, pushOnly := params.Direction == syncPull, params.Direction == syncPush

	// Normalize all incoming paths (#451)
	for i := range params.Files {
		params.Files[i].Path, params.Files[i].PathHash = normalizePathAndHash(params.Files[i].Path, params.Files[i].PathHash)
	}
	for i := range params.DelFiles {
		params.DelFiles[i].Path, params.DelFiles[i].PathHash = normalizePathAndHash(params.DelFiles[i].Path, params.DelFiles[i].PathHash)
	}
	for i := range params.MissingFiles {
		params.MissingFiles[i].Path, params.MissingFiles[i].PathHash = normalizePathAndHash(params.MissingFiles[i].Path, params.MissingFiles[i].PathHash)
	}

	pkgapp.NoteModifyLog(c.TraceID, c.User.UID, "FileSync", "", params.Vault)

	// ListByLastTime resolves the vault without creating it during a pull.
	// 拉取时仅由查询解析仓库，不创建仓库。
	if !pullOnly {
		if _, err := h.App.VaultService.GetOrCreate(ctx, c.User.UID, params.Vault); err != nil {
			h.respondErrorWithMeta(c, code.ErrorVaultNotFound, err, "FileSync.ResolveVault", FileReceiveSync, params.Vault, params.Context, "")
			return
		}
	}

	// Get list of changed files after last sync
	// 获取最后一次同步后的变更文件列表
	fileService := h.App.GetFileService(c.ClientType(), c.ClientName(), c.ClientVersion())

	// Record sync start time before querying to avoid missing writes that occur during query processing.
	// 查询前记录同步开始时间，防止查询处理期间的写入被遗漏（经典增量同步快照时间戳方案）。
	syncStartTime := synccursor.BeforeRead(c.User.UID)

	// Push must compare against older server tombstones and edits too.
	// 推送须对照历史墓碑及已有版本，避免将其当作本地新增文件。
	query := *params
	if pushOnly {
		query.LastTime = 0
	}
	list, err := fileService.ListByLastTime(ctx, c.User.UID, &query)

	if err != nil {
		h.respondErrorWithMeta(c, code.ErrorFileListFailed, err, "websocket_router.file.FileSync.ListByLastTime", FileReceiveSync, params.Vault, params.Context, "")
		return
	}

	// Build client file index
	// 构建客户端文件索引
	var cFiles map[string]dto.FileSyncCheckRequest = make(map[string]dto.FileSyncCheckRequest, len(params.Files))
	var cFilesKeys map[string]struct{} = make(map[string]struct{}, len(params.Files))

	if len(params.Files) > 0 {
		for _, file := range params.Files {
			cFiles[file.PathHash] = file
			cFilesKeys[file.PathHash] = struct{}{}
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

	var cDelFilesKeys map[string]struct{} = make(map[string]struct{}, 0)

	hasWritePermission := pkgapp.VerifyPermissions(c.GetScope(), "ws", c.ClientType(), "file_w")

	// Handle files deleted by client
	// 处理客户端删除的文件
	if pullOnly || pushOnly {
		// Neither propagate a local deletion nor re-create the deleted file.
		// 单向同步不传播本地删除，也不恢复已删文件。
		for _, f := range params.DelFiles {
			cDelFilesKeys[f.PathHash] = struct{}{}
			delete(cFilesKeys, f.PathHash)
		}
	} else if len(params.DelFiles) > 0 {
		if !hasWritePermission {
			h.App.Logger().Warn("websocket_router.file.FileSync: permission denied for deletion batch",
				zap.String(logger.FieldTraceID, c.TraceID),
				zap.Int64(logger.FieldUID, c.User.UID),
				zap.Int("count", len(params.DelFiles)))
		} else {
			for _, delFile := range params.DelFiles {
				// Check if file exists before deleting
				getParams := &dto.FileGetRequest{
					Vault:    params.Vault,
					PathHash: delFile.PathHash,
				}
				checkFile, err := fileService.Get(ctx, c.User.UID, getParams)

				if err != nil && !errors.Is(err, code.ErrorFileNotFound) && !errors.Is(err, gorm.ErrRecordNotFound) {
					h.respondErrorWithMeta(c, code.ErrorFileDeleteFailed, err, "FileSync.CheckDelete", FileReceiveSync, params.Vault, params.Context, delFile.Path)
					return
				}
				if err == nil && checkFile != nil && checkFile.Action != "delete" {
					delParams := &dto.FileDeleteRequest{
						Vault:    params.Vault,
						Path:     delFile.Path,
						PathHash: delFile.PathHash,
					}
					fileSvc, err := fileService.Delete(ctx, c.User.UID, delParams)
					if err != nil {
						h.respondErrorWithMeta(c, code.ErrorFileDeleteFailed, err, "FileSync.Delete", FileReceiveSync, params.Vault, params.Context, delFile.Path)
						return
					}

					// Record PathHash deleted by client to avoid duplicate sending
					cDelFilesKeys[delFile.PathHash] = struct{}{}

					// Broadcast deletion to other clients asynchronously (copy message value)
					if fileSvc.Unchanged {
						continue
					}
					delMsg := dto.FileSyncDeleteMessage{
						Path:             fileSvc.Path,
						PathHash:         fileSvc.PathHash,
						Ctime:            fileSvc.Ctime,
						Mtime:            fileSvc.Mtime,
						Size:             fileSvc.Size,
						UpdatedTimestamp: fileSvc.UpdatedTimestamp,
					}
					vaultName := params.Vault
					safego.Go(h.App.Logger(), func() {
						c.BroadcastResponse(code.Success.WithData(delMsg).WithVault(vaultName), true, FileSyncDelete)
					})
				} else {
					// Record exclusion only; do NOT broadcast blind delete with UpdatedTimestamp: 0 (#514)
					h.App.Logger().Debug("websocket_router.file.FileSync: deleted file not found or already deleted on server, skipping blind delete broadcast",
						zap.String(logger.FieldTraceID, c.TraceID),
						zap.String("pathHash", delFile.PathHash))
					cDelFilesKeys[delFile.PathHash] = struct{}{}
				}
			}
		}
	}

	// Handle files missing on client (only for incremental sync)
	// 处理客户端缺失的文件（仅限增量同步）
	if !pushOnly && params.LastTime > 0 && len(params.MissingFiles) > 0 {
		for _, missingFile := range params.MissingFiles {
			if _, excluded := cDelFilesKeys[missingFile.PathHash]; pullOnly && excluded {
				continue
			}
			getParams := &dto.FileGetRequest{
				Vault:    params.Vault,
				PathHash: missingFile.PathHash,
			}
			fileSvc, err := fileService.Get(ctx, c.User.UID, getParams)
			if err != nil {
				if errors.Is(err, code.ErrorFileNotFound) || errors.Is(err, gorm.ErrRecordNotFound) {
					continue
				}
				h.respondErrorWithMeta(c, code.ErrorFileGetFailed, err, "FileSync.GetMissing", FileReceiveSync, params.Vault, params.Context, missingFile.Path)
				return
			}

			if fileSvc != nil && fileSvc.Action != "delete" {

				messageQueue = append(messageQueue, dto.WSQueuedMessage{
					Context: params.Context,
					Action:  FileSyncUpdate,
					Data: dto.FileSyncModifyMessage{
						Path:             fileSvc.Path,
						PathHash:         fileSvc.PathHash,
						ContentHash:      fileSvc.ContentHash,
						Size:             fileSvc.Size,
						Ctime:            fileSvc.Ctime,
						Mtime:            fileSvc.Mtime,
						UpdatedTimestamp: fileSvc.UpdatedTimestamp,
						Revision:         computeFileDTORevision(h.App, c.User.UID, fileSvc),
					},
				})
				needModifyCount++
				// 加入排除索引
				cDelFilesKeys[fileSvc.PathHash] = struct{}{}
			}
		}
	}

	// Iterate over server file list for processing
	// 遍历服务端文件列表进行处理
	for _, file := range list {
		// 如果该文件是客户端刚才通过参数告知删除的，则跳过下发
		if _, ok := cDelFilesKeys[file.PathHash]; ok {
			continue
		}

		// lastTime is set after the loop via timex.Now(), do not update here
		// lastTime 在循环后统一由 timex.Now() 赋值，此处不更新

		if file.Action == "delete" {
			_, clientHas := cFiles[file.PathHash]
			if clientHas {
				delete(cFilesKeys, file.PathHash)
			}
			// Full sync (LastTime == 0): only emit FileSyncDelete for files actually present on the client (#471)
			if skipSyncTombstone(c.ProtoVersion, params.Context, pullOnly, pushOnly) || (c.ProtoVersion >= 2 && params.LastTime == 0 && !clientHas) {
				continue
			}
			messageQueue = append(messageQueue, dto.WSQueuedMessage{
				Context: params.Context,
				Action:  FileSyncDelete,
				Data: dto.FileSyncDeleteMessage{
					Path:             file.Path,
					PathHash:         file.PathHash,
					Ctime:            file.Ctime,
					Mtime:            file.Mtime,
					Size:             file.Size,
					UpdatedTimestamp: file.UpdatedTimestamp,
				},
			})
			needDeleteCount++

		} else {

			if cFile, ok := cFiles[file.PathHash]; ok {
				// Client has this file
				// 客户端存在该文件
				delete(cFilesKeys, file.PathHash)

				if file.ContentHash == cFile.ContentHash && file.Mtime == cFile.Mtime {
					// Content and time match, no action
					// 内容与时间一致，无操作
					continue
				} else if file.ContentHash != cFile.ContentHash {
					// Content inconsistent
					// 内容不一致
					if file.Mtime > cFile.Mtime {
						if pushOnly {
							continue
						}
						// 服务端修改时间比客户端新, 通知客户端下载更新文件（使用值类型避免 Protobuf 指针断言失败 #436）
						fileMessage := dto.FileSyncModifyMessage{
							Path:             file.Path,
							PathHash:         file.PathHash,
							ContentHash:      file.ContentHash,
							Size:             file.Size,
							Ctime:            file.Ctime,
							Mtime:            file.Mtime,
							UpdatedTimestamp: file.UpdatedTimestamp,
							Revision:         computeFileDTORevision(h.App, c.User.UID, file),
						}
						messageQueue = append(messageQueue, dto.WSQueuedMessage{
							Context: params.Context,
							Action:  FileSyncUpdate,
							Data:    fileMessage,
						})
						needModifyCount++
					} else if !pullOnly {
						// 服务端修改时间比客户端旧, 通知客户端上传文件
						if hasWritePermission && h.requestUpload(file.Path) {
							session, ferr := h.handleFileUploadSessionCreate(c, params.Vault, cFile.Path, cFile.PathHash, cFile.ContentHash, cFile.Size, cFile.Ctime, cFile.Mtime, params.Context, "")
							if ferr != nil {
								h.logError(c, "websocket_router.file.FileSync handleFileUploadSession err", ferr)
								continue
							}
							messageQueue = append(messageQueue, dto.WSQueuedMessage{
								Context: params.Context,
								Action:  FileUpload,
								Data:    session.uploadMessage(),
							})
							needUploadCount++
						} else {
							h.App.Logger().Warn("websocket_router.file.FileSync: permission denied for upload",
								zap.String(logger.FieldTraceID, c.TraceID),
								zap.Int64(logger.FieldUID, c.User.UID),
								zap.String(logger.FieldPath, cFile.Path))
						}
					}
				} else if !pushOnly {
					messageQueue = append(messageQueue, dto.WSQueuedMessage{
						Context: params.Context,
						Action:  FileSyncMtime,
						Data: dto.FileSyncMtimeMessage{
							Path:             file.Path,
							Ctime:            file.Ctime,
							Mtime:            file.Mtime,
							UpdatedTimestamp: file.UpdatedTimestamp,
							Revision:         computeFileDTORevision(h.App, c.User.UID, file),
						},
					})
					needSyncMtimeCount++
				}
			} else if !pushOnly {
				messageQueue = append(messageQueue, dto.WSQueuedMessage{
					Context: params.Context,
					Action:  FileSyncUpdate,
					Data: dto.FileSyncModifyMessage{
						Path:             file.Path,
						PathHash:         file.PathHash,
						ContentHash:      file.ContentHash,
						Size:             file.Size,
						Ctime:            file.Ctime,
						Mtime:            file.Mtime,
						UpdatedTimestamp: file.UpdatedTimestamp,
						Revision:         computeFileDTORevision(h.App, c.User.UID, file),
					},
				})
				needModifyCount++
			}
		}
	}

	// Use syncStartTime (recorded before query) as lastTime to prevent writes that occurred
	// during query processing from being permanently missed on the next incremental sync.
	lastTime = syncStartTime
	// Handle files that exist on client but not synced on server (request client upload)
	if !pullOnly && len(cFilesKeys) > 0 {
		// 增量同步（lastTime > 0）时，窗口外条目先按路径批量查服务端当前行：
		// 最新一行是存活行且内容哈希、修改时间都与客户端上报一致时静默跳过，
		// 不建上传会话、不打无权限警告。其余情形（服务端没有、墓碑、哈希或修改时间
		// 不同）保持原有"要求上传"的判定不变。
		// In incremental sync (lastTime > 0), batch-fetch the server's current rows for
		// out-of-window entries first: when the latest row is alive and both content hash
		// and mtime match the client report, skip silently — no upload session and no
		// permission-denied warning. All other cases keep the existing verdict.
		var serverFiles map[string]*dto.FileDTO
		if params.LastTime > 0 {
			paths := make([]string, 0, len(cFilesKeys))
			for pathHash := range cFilesKeys {
				if file := cFiles[pathHash]; file.Path != "" && h.requestUpload(file.Path) {
					paths = append(paths, file.Path)
				}
			}
			// Skip batch query when all out-of-window entries were filtered out (e.g. only OS junk files).
			// 当窗口外条目全部被过滤（如仅剩系统垃圾文件）时跳过批量查库，避免每轮增量同步无意义查询。
			if len(paths) > 0 {
				metaMap, metaErr := fileService.GetPathsMetaBatch(ctx, c.User.UID, params.Vault, paths)
				if metaErr != nil {
					// 查询失败退回原有行为：当作服务端没有，照旧要求上传
					// On query failure fall back to the old behavior: treat as missing and request upload
					h.App.Logger().Warn("websocket_router.file.FileSync.GetPathsMetaBatch",
						zap.String(logger.FieldTraceID, c.TraceID),
						zap.Int64(logger.FieldUID, c.User.UID),
						zap.Error(metaErr))
				} else {
					serverFiles = metaMap
				}
			}
		}

		for pathHash := range cFilesKeys {
			file := cFiles[pathHash]
			// Do not ask the client to upload OS junk files when filtering is enabled.
			// 开启过滤时不要求客户端上传系统垃圾文件。
			if !h.requestUpload(file.Path) {
				continue
			}
			// 客户端带了路径时按路径核对，路径哈希碰撞的两条不同路径不会互相顶替；
			// 老客户端没带路径时不做比对。
			// When the client supplied a path, match by path so colliding paths
			// never substitute for each other; legacy clients without a path are
			// not compared.
			if file.Path != "" {
				if sFile, ok := serverFiles[file.Path]; ok && sFile != nil &&
					sFile.Action != "delete" && sFile.ContentHash == file.ContentHash && sFile.Mtime == file.Mtime {
					continue
				}
			}

			// Create upload session and return FileUpload message
			// 创建上传会话并返回 FileUpload 消息
			if hasWritePermission {
				session, ferr := h.handleFileUploadSessionCreate(c, params.Vault, file.Path, file.PathHash, file.ContentHash, file.Size, file.Ctime, file.Mtime, params.Context, "")
				if ferr != nil {
					h.logError(c, "websocket_router.file.FileSync handleFileUploadSession err", ferr)
					continue
				}
				messageQueue = append(messageQueue, dto.WSQueuedMessage{
					Context: params.Context,
					Action:  FileUpload,
					Data:    session.uploadMessage(),
				})
				needUploadCount++
			} else {
				h.App.Logger().Warn("websocket_router.file.FileSync: permission denied for missing file upload",
					zap.String(logger.FieldTraceID, c.TraceID),
					zap.Int64(logger.FieldUID, c.User.UID),
					zap.String(logger.FieldPath, file.Path))
			}
		}
	}

	// 先登记分页队列，再发结束消息：客户端收到结束消息会立刻回首个分页确认，
	// 开启并行处理时该确认可能抢在登记之前到达，被当作找不到队列丢弃，本轮下载就此卡住。
	// Register the paged queue before sending the End message: the client acks the first page
	// as soon as End arrives, and with parallel dispatch that ack could land before the queue
	// was stored, be dropped as "entry not found" and stall the whole download round.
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
			TypeName:     "file",
			Vault:        params.Vault,
			MessageQueue: messageQueue,
			PageSize:     pageSize,
			Window:       window,
			ConnDone:     connDoneChan(c),
		}
		syncDownloadStore(c.User.UID, params.Context, "file", entry)
	}

	// Send FileSyncEnd message
	// 发送 FileSyncEnd 消息
	c.ToResponse(code.Success.WithData(
		dto.FileSyncEndMessage{
			LastTime:           lastTime,
			NeedUploadCount:    needUploadCount,
			NeedModifyCount:    needModifyCount,
			NeedSyncMtimeCount: needSyncMtimeCount,
			NeedDeleteCount:    needDeleteCount,
		},
	).WithVault(params.Vault).WithContext(params.Context), FileSyncEnd)
}

// FileSyncPageAck handles WebSocket messages for client page ACK
// FileSyncPageAck 处理客户端发来的分页下载 ACK 消息
func (h *FileWSHandler) FileSyncPageAck(c *pkgapp.WebsocketClient, msg *pkgapp.WebSocketMessage) {
	params := &dto.SyncPageAckRequest{}
	valid, errs := c.BindAndValidWithAction(msg.Type, msg.Data, params)
	if !valid {
		h.respondErrorWithData(c, code.ErrorInvalidParams.WithDetails(errs.ErrorsToString()), errs, errs.MapsToString(), "websocket_router.file.FileSyncPageAck.BindAndValid", msg)
		return
	}

	entry, ok := syncDownloadGet(c.User.UID, params.Context, "file")
	if !ok {
		handleSyncPageAckNotFound(h.App.Logger(), "FileSyncPageAck", c.TraceID, params.Context)
		return
	}

	handlePageAck(c, entry, params.PageIndex, "file", h.App.Logger(), c.TraceID)
}

// cleanupSession cleans up discarded upload sessions due to completion or timeout.
// cleanupSession 清理因为完成或超时而废弃的上传会话。
func (h *FileWSHandler) handleFileUploadSessionCleanup(c *pkgapp.WebsocketClient, sessionID string) {
	uidStr := c.UserID()
	binarySession := c.Server.GetSession(uidStr, sessionID)
	if binarySession == nil {
		return
	}
	c.Server.RemoveSession(uidStr, sessionID)

	session := binarySession.(pkgapp.SessionCleaner)
	session.Cleanup()

	h.logInfo(c, "cleanupSession: session cleaned up",
		zap.String("sessionID", sessionID))
}

func (h *FileWSHandler) handleFileUploadSessionTimeout(c *pkgapp.WebsocketClient, sessionID string, timeout time.Duration) context.CancelFunc {
	if timeout <= 0 {
		return nil
	}

	ctx, cancel := context.WithCancel(context.Background())
	uidStr := c.UserID()
	server := c.Server

	go func() {
		timer := time.NewTimer(timeout)
		defer timer.Stop()

		select {
		case <-timer.C:
			binarySession := server.GetSession(uidStr, sessionID)
			if binarySession == nil {
				return
			}
			if sess, ok := binarySession.(*FileUploadBinaryChunkSession); ok {
				sess.mu.Lock()
				inProgressOrDone := sess.completing || sess.isCompleted
				sess.mu.Unlock()
				if inProgressOrDone {
					return
				}
			}
			h.logWarn(c, "startSessionTimeout: session timeout, cleaning up",
				zap.String("sessionID", sessionID),
				zap.Duration("timeout", timeout))

			h.handleFileUploadSessionCleanup(c, sessionID)
		case <-ctx.Done():
			return
		}
	}()

	return cancel
}

var uploadSessionLocks = keyedmutex.New()

// handleFileUploadSessionCreate initializes a file upload session and returns it.
func (h *FileWSHandler) handleFileUploadSessionCreate(c *pkgapp.WebsocketClient, vault, path, pathHash, contentHash string, size, ctime, mtime int64, context string, clientOpID string, strict ...*dto.NoteModifyOrCreateRequest) (*FileUploadBinaryChunkSession, error) {
	var cmd *dto.NoteModifyOrCreateRequest
	if len(strict) > 0 {
		cmd = strict[0]
	}
	if cfg := h.App.Config(); cfg != nil && cfg.Server.RequireResourceCommit && cmd == nil {
		return nil, code.ErrorInvalidParams.WithDetails("FILE_COMMIT_REQUIRED")
	}
	uidStr := c.UserID()
	// Serialize lookup, cleanup and registration. The chunk stream itself runs unlocked.
	defer uploadSessionLocks.Lock(uidStr + "\x00" + vault + "\x00" + pathHash)()
	// Check if there is an active session for the same (vault, pathHash), reuse it if attributes match and not completing/completed (#395)
	if existingSession := c.Server.GetSessionByVaultAndPathHash(uidStr, vault, pathHash); existingSession != nil {
		if session, ok := existingSession.(*FileUploadBinaryChunkSession); ok {
			session.mu.Lock()
			sameCommand := cmd == nil && session.commit == nil
			if cmd != nil && session.commit != nil {
				a, b := *cmd, *session.commit
				a.Context, b.Context = "", ""
				sameCommand = a == b
				ownerClosed := session.owner != nil && session.owner.IsClosed()
				if !session.isCompleted && (!sameCommand || session.completing) {
					if !sameCommand && a.ClientOpID == b.ClientOpID {
						session.mu.Unlock()
						return nil, domain.ErrOperationReused
					}
					if !ownerClosed || session.completing {
						session.mu.Unlock()
						return nil, code.ErrorFileUploadCheckFailed.WithDetails("UPLOAD_IN_PROGRESS")
					}
				}
			}
			canReuse := sameCommand && !session.isCompleted && !session.completing &&
				session.ContentHash == contentHash && session.Vault == vault && session.Size == size
			if canReuse {
				session.owner = c
				session.Context = context
				session.ClientOpID = clientOpID
				sessID := session.ID
				session.mu.Unlock()
				h.App.Logger().Info("FileUploadSessionCreate: reusing existing active session for vault and path hash",
					zap.String("traceId", c.TraceID),
					zap.Int64("uid", c.User.UID),
					zap.String("sessionID", sessID),
					zap.String("vault", vault),
					zap.String("path", path),
				)
				return session, nil
			}
			session.mu.Unlock()
		}
	}

	// Clean up any existing stale sessions for the same (vault, pathHash) only (isolated by vault, #395)
	h.App.Logger().Info("FileUploadSessionCreate: cleaning existing stale sessions for vault and path hash",
		zap.String("traceId", c.TraceID),
		zap.Int64("uid", c.User.UID),
		zap.String("vault", vault),
		zap.String("pathHash", pathHash),
		zap.String("path", path),
	)
	c.Server.CleanSessionsByVaultAndPathHash(uidStr, vault, pathHash)

	sessionID := uuid.New().String()
	h.App.Logger().Info("FileUploadSessionCreate: creating upload session",
		zap.String(logger.FieldTraceID, c.TraceID),
		zap.Int64(logger.FieldUID, c.User.UID),
		zap.String("sessionID", sessionID),
		zap.String("vault", vault),
		zap.String("path", path),
		zap.String("pathHash", pathHash),
		zap.Int64("size", size),
	)

	cfg := h.App.Config()
	tempDir := cfg.App.TempPath
	if tempDir == "" {
		tempDir = "storage/temp"
	}

	// Create temp directory
	if err := os.MkdirAll(tempDir, 0754); err != nil {
		h.logError(c, "websocket_router.file.handleFileUploadSession.MkdirAll", err)
		return nil, err
	}

	var tempPath string

	for i := 0; i < 10; i++ {
		tryFileName := uuid.New().String()
		tryPath := filepath.Join(tempDir, tryFileName)

		if _, err := os.Stat(tryPath); os.IsNotExist(err) {
			tempPath = tryPath
			break
		}
	}

	// Initialize chunk upload session
	session := &FileUploadBinaryChunkSession{
		commit:         cmd,
		owner:          c,
		ID:             sessionID,
		Vault:          vault,
		Path:           path,
		PathHash:       pathHash,
		ContentHash:    contentHash,
		Size:           size,
		Ctime:          ctime,
		Mtime:          mtime,
		ChunkSize:      getChunkSizeFromConfig(cfg),
		SavePath:       tempPath,
		FileHandle:     nil,
		CreatedAt:      time.Now(),
		inflightChunks: make(map[uint32]struct{}),
		uploadedChunks: make(map[uint32]struct{}),
		Context:        context,
		ClientOpID:     clientOpID,
	}
	// Adjust chunk count based on file size
	session.TotalChunks = util.Ceil(session.Size, session.ChunkSize)

	// Configure timeout
	var timeout time.Duration
	if cfg.App.UploadSessionTimeout != "" && cfg.App.UploadSessionTimeout != "0" {
		var err error
		timeout, err = util.ParseDuration(cfg.App.UploadSessionTimeout)
		if err != nil {
			h.logWarn(c, "handleFileUploadSession: invalid upload-session-timeout config, using default 20m",
				zap.String("config", cfg.App.UploadSessionTimeout),
				zap.Error(err))
			timeout = 20 * time.Minute
		}
	} else {
		timeout = 20 * time.Minute
	}

	// Start timeout cleanup task
	session.CancelFunc = h.handleFileUploadSessionTimeout(c, sessionID, timeout)

	// Register to global server
	c.Server.SetSession(uidStr, session.ID, session)

	return session, nil
}

// handleFileChunkDownloadSendChunks executes file chunk sending.
// Runs in independent goroutine, reads file and sends binary chunks via WebSocket.
// handleFileChunkDownloadSendChunks 执行文件分片发送。
// 在独立的 goroutine 中运行,读取文件并通过 WebSocket 发送二进制分片。
func (h *FileWSHandler) handleFileChunkDownloadSendChunks(c *pkgapp.WebsocketClient, session *FileDownloadChunkSession) {
	logger := h.App.Logger()
	if session.Window != nil {
		defer c.CloseDownloadWindow(session.Window)
	}
	// Get timeout from config, default 1 hour
	// 从配置获取超时时间，默认 1 小时
	timeout := 1 * time.Hour
	cfg := h.App.Config()
	if cfg.App.DownloadSessionTimeout != "" && cfg.App.DownloadSessionTimeout != "0" {
		if t, err := util.ParseDuration(cfg.App.DownloadSessionTimeout); err == nil {
			timeout = t
		} else {
			LogWarnWithLogger(logger, c, "sendFileChunks: invalid download-session-timeout config, using default 1h",
				zap.String("config", cfg.App.DownloadSessionTimeout),
				zap.Error(err))
		}
	}

	// Create timeout context, based on WebSocket connection context
	// 创建超时上下文，基于 WebSocket 连接的 context
	ctx, cancel := context.WithTimeout(c.Context(), timeout)
	defer cancel()

	// Open file
	// 打开文件
	file, err := os.Open(session.SavePath)
	if err != nil {
		LogErrorWithLogger(logger, c, "sendFileChunks: failed to open file", err)
		if session.Window != nil {
			c.FailDownloadWindow(session.Window)
			return
		}
		c.ToResponse(code.ErrorFileGetFailed.WithDetails("failed to open file"))
		return
	}
	defer file.Close()
	if session.Window != nil {
		info, statErr := file.Stat()
		if statErr != nil || info.Size() != session.Size {
			c.FailDownloadWindow(session.Window)
			return
		}
		if err := c.ServeDownloadWindow(ctx, session.Window, file, VaultFileMsgType); err != nil && !errors.Is(err, context.Canceled) {
			LogErrorWithLogger(logger, c, "windowed download failed", err)
			c.FailDownloadWindow(session.Window)
		}
		return
	}

	LogInfoWithLogger(logger, c, "sendFileChunks: starting file download",
		zap.String("sessionID", session.SessionID),
		zap.String("path", session.Path),
		zap.Int64("size", session.Size),
		zap.Int64("totalChunks", session.TotalChunks))

	// Loop to send chunks
	// 循环发送分片
	for chunkIndex := int64(0); chunkIndex < session.TotalChunks; chunkIndex++ {
		// Check timeout
		// 检查超时
		select {
		case <-ctx.Done():
			LogWarnWithLogger(logger, c, "sendFileChunks: download timeout",
				zap.String("sessionID", session.SessionID),
				zap.Int64("sentChunks", chunkIndex),
				zap.Int64("totalChunks", session.TotalChunks))
			return
		default:
		}

		// Calculate current chunk size
		// 计算当前分片的大小
		chunkStart := chunkIndex * session.ChunkSize
		chunkEnd := chunkStart + session.ChunkSize
		if chunkEnd > session.Size {
			chunkEnd = session.Size
		}
		currentChunkSize := chunkEnd - chunkStart

		// 读取分片数据
		chunkData := make([]byte, currentChunkSize)
		n, err := file.ReadAt(chunkData, chunkStart)
		if err != nil && err.Error() != "EOF" {
			LogErrorWithLogger(logger, c, "sendFileChunks: failed to read chunk", err)
			c.ToResponse(code.ErrorFileGetFailed.WithDetails("failed to read file chunk"))
			return
		}

		// 构造二进制消息
		// 格式: [36 bytes session_id][4 bytes chunk_index][chunk_data]
		headerSize := 40
		packet := make([]byte, headerSize+n)

		// 1. Session ID (36 bytes)
		copy(packet[0:36], []byte(session.SessionID))

		// 2. Chunk Index (4 bytes, Big Endian)
		binary.BigEndian.PutUint32(packet[36:40], uint32(chunkIndex))

		// 3. Chunk Data
		copy(packet[40:], chunkData[:n])

		// 发送二进制消息
		err = c.SendBinary(VaultFileMsgType, packet)
		if err != nil {
			LogErrorWithLogger(logger, c, "sendFileChunks: failed to send chunk", err)
			return
		}

		// 每发送 100 个分片记录一次日志
		if (chunkIndex+1)%100 == 0 || chunkIndex == session.TotalChunks-1 {
			LogInfoWithLogger(logger, c, "sendFileChunks: progress",
				zap.String("sessionID", session.SessionID),
				zap.Int64("sent", chunkIndex+1),
				zap.Int64("total", session.TotalChunks))
		}
	}

	LogInfoWithLogger(logger, c, "sendFileChunks: download completed",
		zap.String("sessionID", session.SessionID),
		zap.String("path", session.Path),
		zap.Int64("totalChunks", session.TotalChunks))
}

func (h *FileWSHandler) FileRePush(c *pkgapp.WebsocketClient, msg *pkgapp.WebSocketMessage) {
	params := &dto.FileGetRequest{}
	valid, errs := c.BindAndValidWithAction(msg.Type, msg.Data, params)
	if !valid {
		h.respondErrorWithData(c, code.ErrorInvalidParams.WithDetails(errs.ErrorsToString()), errs, errs.MapsToString(), "websocket_router.file.FileRePush.BindAndValid", msg)
		return
	}
	params.Path, params.PathHash = normalizePathAndHash(params.Path, params.PathHash)

	pkgapp.NoteModifyLog(c.TraceID, c.User.UID, "FileRePush", params.Path, params.Vault)

	ctx := c.Context()
	// 获取或创建仓库
	h.App.VaultService.GetOrCreate(ctx, c.User.UID, params.Vault)

	fileSvc, err := h.App.GetFileService(c.ClientType(), c.ClientName(), c.ClientVersion()).Get(ctx, c.User.UID, params)
	if err != nil {
		h.App.Logger().Debug("websocket_router.file.FileRePush.Get: record not found or error, proceeding to send delete",
			zap.String(logger.FieldTraceID, c.TraceID),
			zap.Error(err))
	}

	if fileSvc != nil && fileSvc.Action != "delete" {
		c.ToResponse(code.Success.WithData(
			dto.FileSyncModifyMessage{
				Path:             fileSvc.Path,
				PathHash:         fileSvc.PathHash,
				ContentHash:      fileSvc.ContentHash,
				Size:             fileSvc.Size,
				Ctime:            fileSvc.Ctime,
				Mtime:            fileSvc.Mtime,
				UpdatedTimestamp: fileSvc.UpdatedTimestamp,
				Revision:         computeFileDTORevision(h.App, c.User.UID, fileSvc),
			},
		).WithVault(params.Vault), FileSyncUpdate)
	} else {
		// If file not found, send delete message to client to clean up local unauthorized creation
		// 如果未找到文件，则向客户端发送删除消息，以清理本地未授权的创建
		c.ToResponse(code.Success.WithData(
			dto.FileSyncDeleteMessage{
				Path:     params.Path,
				PathHash: params.PathHash,
			},
		).WithVault(params.Vault), string(FileSyncDelete))
	}
}

// getChunkSizeFromConfig 从注入的配置获取分片大小, 默认为 512KB
func getChunkSizeFromConfig(cfg *app.AppConfig) int64 {
	return util.ParseSize(cfg.App.FileChunkSize, 1024*512)
}
