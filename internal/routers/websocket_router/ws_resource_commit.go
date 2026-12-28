package websocket_router

import (
	"errors"
	"os"
	"path/filepath"
	"strings"

	"github.com/haierkeys/fast-note-sync-service/internal/app"
	"github.com/haierkeys/fast-note-sync-service/internal/domain"
	"github.com/haierkeys/fast-note-sync-service/internal/dto"
	"github.com/haierkeys/fast-note-sync-service/internal/service"
	pkgapp "github.com/haierkeys/fast-note-sync-service/pkg/app"
	"github.com/haierkeys/fast-note-sync-service/pkg/code"
	"github.com/haierkeys/fast-note-sync-service/pkg/keyedmutex"
	"github.com/haierkeys/fast-note-sync-service/pkg/util"
)

func computeTextRevision(lastTime, mtime int64, content string) string {
	if lastTime <= 0 {
		return ""
	}
	rev, err := domain.ReadNoteRevision(lastTime, mtime, strings.NewReader(content))
	if err != nil {
		return ""
	}
	return rev
}

func computeTombstoneRevision(lastTime int64) string {
	if lastTime <= 0 {
		return ""
	}
	return domain.TombstoneRevision(lastTime)
}

func computeFileRevision(lastTime, mtime int64, savePath string) string {
	if lastTime <= 0 || savePath == "" {
		return ""
	}
	file, err := os.Open(savePath)
	if err != nil {
		return ""
	}
	defer file.Close()
	rev, err := domain.ReadNoteRevision(lastTime, mtime, file)
	if err != nil {
		return ""
	}
	return rev
}

func computeFileDTORevision(a *app.App, uid int64, f *dto.FileDTO) string {
	if f == nil || f.UpdatedTimestamp <= 0 {
		return ""
	}
	if f.Action == "delete" {
		if f.ID <= 0 {
			return ""
		}
		return computeTombstoneRevision(f.UpdatedTimestamp)
	}
	savePath := f.SavePath
	if savePath == "" && f.ID > 0 && a != nil && a.Infra != nil && a.Dao != nil {
		savePath = filepath.Join(a.Dao.GetFileFolderPath(uid, f.ID), "file.dat")
	}
	return computeFileRevision(f.UpdatedTimestamp, f.Mtime, savePath)
}

func computeNoteDTORevision(a *app.App, uid int64, n *dto.NoteDTO) string {
	if n == nil || n.UpdatedTimestamp <= 0 {
		return ""
	}
	if n.Action == "delete" {
		if n.ID <= 0 {
			return ""
		}
		return computeTombstoneRevision(n.UpdatedTimestamp)
	}
	if n.Content != "" || n.ContentHash == "" || util.EncodeHash32(n.Content) == n.ContentHash {
		return computeTextRevision(n.UpdatedTimestamp, n.Mtime, n.Content)
	}
	if n.ID > 0 && a != nil && a.Infra != nil && a.Dao != nil {
		raw, err := os.ReadFile(filepath.Join(a.Dao.GetNoteFolderPath(uid, n.ID), "content.txt"))
		if err != nil {
			return ""
		}
		content := string(raw)
		if util.EncodeHash32(content) != n.ContentHash {
			return ""
		}
		return computeTextRevision(n.UpdatedTimestamp, n.Mtime, content)
	}
	return ""
}

func (h *WSHandler) resourceFailure(c *pkgapp.WebsocketClient, p *dto.NoteModifyOrCreateRequest, action string, err error) {
	var failure *code.Code
	var pre *domain.PreconditionError
	switch {
	case errors.Is(err, domain.ErrOperationReused):
		failure = code.ErrorInvalidParams.WithDetails("OP_ID_REUSED")
	case errors.As(err, &pre):
		failure = code.ErrorSyncConflict.WithDetails("REVISION_CHANGED")
		if action == NoteCommitAck || action == NoteCommitDeleteAck || action == NoteCommitRenameAck {
			failure = code.ErrorNoteConflict.WithDetails("REVISION_CHANGED")
		}
		payload := map[string]any{
			"path":       p.Path,
			"clientOpId": p.ClientOpID,
			"reason":     "REVISION_CHANGED",
			"conflict":   pre,
		}
		failure = failure.WithData(payload)
	case errors.Is(err, domain.ErrPrecondition):
		failure = code.ErrorSyncConflict.WithDetails("REVISION_CHANGED")
		if action == NoteCommitAck || action == NoteCommitDeleteAck || action == NoteCommitRenameAck {
			failure = code.ErrorNoteConflict.WithDetails("REVISION_CHANGED")
		}
	case errors.As(err, &failure):
	default:
		h.logError(c, action, err)
		failure = code.ErrorDBQuery
	}
	c.ToResponse(failure.WithVault(p.Vault).WithContext(p.Context).WithPath(p.Path).WithClientOpID(p.ClientOpID), action)
}

func (h *WSHandler) bindResource(c *pkgapp.WebsocketClient, msg *pkgapp.WebSocketMessage, action string) *dto.NoteModifyOrCreateRequest {
	var p dto.NoteModifyOrCreateRequest
	if valid, _ := c.BindAndValidWithAction(msg.Type, msg.Data, &p); !valid {
		h.resourceFailure(c, &p, action, code.ErrorInvalidParams)
		return nil
	}
	if cfg := h.App.Config(); cfg == nil || !cfg.Server.ResourceCommitEnabled() {
		h.resourceFailure(c, &p, action, code.ErrorInvalidParams.WithDetails("RESOURCE_COMMIT_DISABLED"))
		return nil
	}
	if p.PathHash == "" {
		p.PathHash = util.EncodeHash32(p.Path)
	}
	return &p
}

func runCommit(c *pkgapp.WebsocketClient, svc any, p *dto.NoteModifyOrCreateRequest, temp string) (domain.CommittedResource, error) {
	s, ok := svc.(service.ResourceCommitService)
	if !ok {
		return domain.CommittedResource{}, code.ErrorDBQuery
	}
	return s.CommitResource(c.Context(), c.User.UID, p, temp)
}

func (h *SettingWSHandler) SettingCommit(c *pkgapp.WebsocketClient, msg *pkgapp.WebSocketMessage) {
	p := h.bindResource(c, msg, SettingCommitAck)
	if p == nil {
		return
	}
	svc := h.App.GetSettingService(c.ClientType(), c.ClientName(), c.ClientVersion())
	res, err := runCommit(c, svc, p, "")
	if err != nil {
		h.resourceFailure(c, p, SettingCommitAck, err)
		return
	}
	c.FlushSyncJournal(p.Vault)
	c.ToResponse(code.Success.WithData(dto.SettingModifyAckMessage{LastTime: res.LastTime, Path: p.Path, PathHash: p.PathHash, ClientOpID: p.ClientOpID, Revision: res.Revision}).WithVault(p.Vault).WithContext(p.Context), SettingCommitAck)
	if res.Replay {
		return
	}
	c.BroadcastCommitted(code.Success.WithData(dto.SettingSyncModifyMessage{Vault: p.Vault, Path: p.Path, PathHash: p.PathHash, Content: p.Content, ContentHash: p.ContentHash, Ctime: p.Ctime, Mtime: p.Mtime, UpdatedTimestamp: res.LastTime, Revision: res.Revision}).WithVault(p.Vault), true, SettingSyncModify)
}

func (h *FolderWSHandler) FolderCommit(c *pkgapp.WebsocketClient, msg *pkgapp.WebSocketMessage) {
	p := h.bindResource(c, msg, FolderCommitAck)
	if p == nil {
		return
	}
	svc := h.App.GetFolderService(c.ClientType(), c.ClientName(), c.ClientVersion())
	res, err := runCommit(c, svc, p, "")
	if err != nil {
		h.resourceFailure(c, p, FolderCommitAck, err)
		return
	}
	c.FlushSyncJournal(p.Vault)
	c.ToResponse(code.Success.WithData(dto.FolderModifyAckMessage{LastTime: res.LastTime, Path: p.Path, PathHash: p.PathHash, ClientOpID: p.ClientOpID, Revision: res.Revision}).WithVault(p.Vault).WithContext(p.Context), FolderCommitAck)
	if res.Replay {
		return
	}
	c.BroadcastCommitted(code.Success.WithData(dto.FolderSyncModifyMessage{Path: p.Path, PathHash: p.PathHash, Ctime: p.Ctime, Mtime: p.Mtime, UpdatedTimestamp: res.LastTime, Revision: res.Revision}).WithVault(p.Vault), true, FolderSyncModify)
}

// Session ownership is established before releasing the path reservation.
var strictUploadStarts = keyedmutex.New()

func (h *FileWSHandler) FileCommit(c *pkgapp.WebsocketClient, msg *pkgapp.WebSocketMessage) {
	p := h.bindResource(c, msg, FileCommitAck)
	if p == nil {
		return
	}
	defer strictUploadStarts.Lock(c.UserID() + "\x00" + p.Vault + "\x00" + p.PathHash)()
	h.finishFileCommit(c, p, "")
}

func (h *FileWSHandler) finishFileCommit(c *pkgapp.WebsocketClient, p *dto.NoteModifyOrCreateRequest, temp string) {
	size, _, err := service.ParseAttachmentManifest(p.Content)
	chunk := getChunkSizeFromConfig(h.App.Config())
	if err != nil || chunk <= 0 || (size > 0 && (size-1)/chunk >= int64(^uint32(0))) {
		h.resourceFailure(c, p, FileCommitAck, code.ErrorInvalidParams)
		return
	}
	svc := h.App.GetFileService(c.ClientType(), c.ClientName(), c.ClientVersion())
	res, err := runCommit(c, svc, p, temp)
	if temp == "" && errors.Is(err, domain.ErrUploadRequired) {
		session, err := h.handleFileUploadSessionCreate(c, p.Vault, p.Path, p.PathHash, p.ContentHash, size, p.Ctime, p.Mtime, p.Context, p.ClientOpID, p)
		if err != nil {
			h.resourceFailure(c, p, FileCommitAck, err)
			return
		}
		c.ToResponse(code.Success.WithData(dto.FileSyncUploadMessage{Path: p.Path, PathHash: p.PathHash, SessionID: session.ID, ChunkSize: session.ChunkSize}).WithVault(p.Vault).WithContext(p.Context), FileUpload)
		return
	}
	if err != nil {
		h.resourceFailure(c, p, FileCommitAck, err)
		return
	}
	c.FlushSyncJournal(p.Vault)
	c.ToResponse(code.Success.WithData(dto.FileUploadAckMessage{LastTime: res.LastTime, Path: p.Path, PathHash: p.PathHash, ClientOpID: p.ClientOpID, Revision: res.Revision}).WithVault(p.Vault).WithContext(p.Context), FileCommitAck)
	if res.Replay {
		return
	}
	c.BroadcastCommitted(code.Success.WithData(dto.FileSyncModifyMessage{Path: p.Path, PathHash: p.PathHash, ContentHash: p.ContentHash, Size: size, Ctime: p.Ctime, Mtime: p.Mtime, UpdatedTimestamp: res.LastTime, Revision: res.Revision}).WithVault(p.Vault), true, FileSyncUpdate)
}
