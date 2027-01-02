package websocket_router

import (
	"github.com/haierkeys/fast-note-sync-service/internal/dto"
	"github.com/haierkeys/fast-note-sync-service/internal/service"
	pkgapp "github.com/haierkeys/fast-note-sync-service/pkg/app"
	"github.com/haierkeys/fast-note-sync-service/pkg/code"
	"github.com/haierkeys/fast-note-sync-service/pkg/util"
)

func (h *WSHandler) ResourceStructureCommit(c *pkgapp.WebsocketClient, msg *pkgapp.WebSocketMessage) {
	var p dto.StructureCommitRequest
	ack := resolveAckAction(msg.Type)
	fail := func(err error) {
		h.resourceFailure(c, &dto.NoteModifyOrCreateRequest{Vault: p.Vault, Path: p.Path, ClientOpID: p.ClientOpID, Context: p.Context}, ack, err)
	}
	rename := msg.Type == FileReceiveCommitRename || msg.Type == FolderReceiveCommitRename
	if valid, _ := c.BindAndValidWithAction(msg.Type, msg.Data, &p); !valid || rename != (p.OldPath != "") {
		fail(code.ErrorInvalidParams)
		return
	}
	if cfg := h.App.Config(); cfg == nil || !cfg.Server.ResourceCommitEnabled() {
		fail(code.ErrorInvalidParams.WithDetails("RESOURCE_COMMIT_DISABLED"))
		return
	}
	var backend any
	switch msg.Type {
	case FileReceiveCommitDelete, FileReceiveCommitRename:
		backend = h.App.GetFileService(c.ClientType(), c.ClientName(), c.ClientVersion())
	case FolderReceiveCommitDelete, FolderReceiveCommitRename:
		backend = h.App.GetFolderService(c.ClientType(), c.ClientName(), c.ClientVersion())
	case SettingReceiveCommitDelete:
		backend = h.App.GetSettingService(c.ClientType(), c.ClientName(), c.ClientVersion())
	default:
		fail(code.ErrorInvalidParams)
		return
	}
	svc, ok := backend.(service.ResourceStructureService)
	if !ok {
		fail(code.ErrorDBQuery)
		return
	}
	n, err := svc.CommitResourceStructure(c.Context(), c.User.UID, &p)
	if err != nil {
		fail(err)
		return
	}
	c.FlushSyncJournal(p.Vault)
	hash := util.EncodeHash32(p.Path)
	var data, change any
	var action string
	switch msg.Type {
	case FileReceiveCommitDelete:
		data = dto.FileDeleteAckMessage{LastTime: n.LastTime, Path: p.Path, PathHash: hash, ClientOpID: p.ClientOpID, Revision: n.Revision}
		action = FileSyncDelete
		change = dto.FileSyncDeleteMessage{Path: p.Path, PathHash: hash, Ctime: n.Ctime, Mtime: n.Mtime, UpdatedTimestamp: n.LastTime, Size: n.Size}
	case FileReceiveCommitRename:
		data = dto.FileRenameAckMessage{LastTime: n.LastTime, Path: p.Path, PathHash: hash, ClientOpID: p.ClientOpID, Revision: n.Revision}
		action = FileSyncRename
		change = dto.FileSyncRenameMessage{Path: p.Path, PathHash: hash, Ctime: n.Ctime, Mtime: n.Mtime, UpdatedTimestamp: n.LastTime, OldPath: p.OldPath, OldPathHash: util.EncodeHash32(p.OldPath), Size: n.Size, ContentHash: n.ContentHash, Revision: n.Revision}
	case FolderReceiveCommitDelete:
		data = dto.FolderDeleteAckMessage{LastTime: n.LastTime, Path: p.Path, PathHash: hash, ClientOpID: p.ClientOpID, Revision: n.Revision}
		action = FolderSyncDelete
		change = dto.FolderSyncDeleteMessage{Path: p.Path, PathHash: hash, Ctime: n.Ctime, Mtime: n.Mtime, UpdatedTimestamp: n.LastTime}
	case FolderReceiveCommitRename:
		data = dto.FolderRenameAckMessage{LastTime: n.LastTime, Path: p.Path, PathHash: hash, ClientOpID: p.ClientOpID, Revision: n.Revision}
		action = FolderSyncRename
		change = dto.FolderSyncRenameMessage{Path: p.Path, PathHash: hash, Ctime: n.Ctime, Mtime: n.Mtime, UpdatedTimestamp: n.LastTime, OldPath: p.OldPath, OldPathHash: util.EncodeHash32(p.OldPath), Revision: n.Revision}
	case SettingReceiveCommitDelete:
		data = dto.SettingDeleteAckMessage{LastTime: n.LastTime, Path: p.Path, PathHash: hash, ClientOpID: p.ClientOpID, Revision: n.Revision}
		action = SettingSyncDelete
		change = dto.SettingSyncDeleteMessage{Path: p.Path, PathHash: hash, Ctime: n.Ctime, Mtime: n.Mtime, UpdatedTimestamp: n.LastTime, Revision: n.Revision}
	}
	c.ToResponse(code.Success.WithData(data).WithVault(p.Vault).WithContext(p.Context), ack)
	if !n.Replay {
		c.BroadcastCommitted(code.Success.WithData(change).WithVault(p.Vault), true, action)
	}
}
