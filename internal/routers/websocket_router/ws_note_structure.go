package websocket_router

import (
	"github.com/haierkeys/fast-note-sync-service/internal/dto"
	"github.com/haierkeys/fast-note-sync-service/internal/service"
	pkgapp "github.com/haierkeys/fast-note-sync-service/pkg/app"
	"github.com/haierkeys/fast-note-sync-service/pkg/code"
	"github.com/haierkeys/fast-note-sync-service/pkg/util"
)

func (h *NoteWSHandler) NoteStructureCommit(c *pkgapp.WebsocketClient, msg *pkgapp.WebSocketMessage) {
	var p dto.StructureCommitRequest
	ack := resolveAckAction(msg.Type)
	fail := func(err error) {
		h.resourceFailure(c, &dto.NoteModifyOrCreateRequest{Vault: p.Vault, Path: p.Path, ClientOpID: p.ClientOpID, Context: p.Context}, ack, err)
	}
	rename := msg.Type == NoteReceiveCommitRename
	if valid, _ := c.BindAndValidWithAction(msg.Type, msg.Data, &p); !valid || (!rename && msg.Type != NoteReceiveCommitDelete) || rename != (p.OldPath != "") {
		fail(code.ErrorInvalidParams)
		return
	}
	if cfg := h.App.Config(); cfg == nil || !cfg.Server.NoteCommitEnabled() {
		fail(code.ErrorInvalidParams.WithDetails("NOTE_COMMIT_DISABLED"))
		return
	}
	svc, ok := h.App.GetNoteService(c.ClientType(), c.ClientName(), c.ClientVersion()).(service.NoteStructureService)
	if !ok {
		fail(code.ErrorDBQuery)
		return
	}
	n, replay, err := svc.CommitStructure(c.Context(), c.User.UID, &p)
	if err != nil {
		fail(err)
		return
	}
	c.FlushSyncJournal(p.Vault)
	var data any = dto.NoteDeleteAckMessage{LastTime: n.UpdatedTimestamp, Path: n.Path, PathHash: n.PathHash, ClientOpID: p.ClientOpID, Revision: n.CommitRevision}
	if rename {
		data = dto.NoteRenameAckMessage{LastTime: n.UpdatedTimestamp, Path: n.Path, PathHash: n.PathHash, ClientOpID: p.ClientOpID, Revision: n.CommitRevision}
	}
	c.ToResponse(code.Success.WithData(data).WithVault(p.Vault).WithContext(p.Context), ack)
	if replay {
		return
	}
	if rename {
		c.BroadcastCommitted(code.Success.WithData(dto.NoteSyncRenameMessage{Path: n.Path, PathHash: n.PathHash, OldPath: p.OldPath, OldPathHash: util.EncodeHash32(p.OldPath), ContentHash: n.ContentHash, Ctime: n.Ctime, Mtime: n.Mtime, Size: n.Size, UpdatedTimestamp: n.UpdatedTimestamp, Revision: n.CommitRevision}).WithVault(p.Vault), true, NoteSyncRename)
	} else {
		c.BroadcastCommitted(code.Success.WithData(dto.NoteSyncDeleteMessage{Path: n.Path, PathHash: n.PathHash, Ctime: n.Ctime, Mtime: n.Mtime, Size: n.Size, UpdatedTimestamp: n.UpdatedTimestamp}).WithVault(p.Vault), true, NoteSyncDelete)
	}
}
