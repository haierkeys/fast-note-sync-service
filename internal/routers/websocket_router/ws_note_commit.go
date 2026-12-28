package websocket_router

import (
	"github.com/haierkeys/fast-note-sync-service/internal/dto"
	"github.com/haierkeys/fast-note-sync-service/internal/service"
	pkgapp "github.com/haierkeys/fast-note-sync-service/pkg/app"
	"github.com/haierkeys/fast-note-sync-service/pkg/code"
)

// NoteCommit has its own action so a legacy server cannot silently process
// a conditional command as an unconditional NoteModify.
func (h *NoteWSHandler) NoteCommit(c *pkgapp.WebsocketClient, msg *pkgapp.WebSocketMessage) {
	var p dto.NoteModifyOrCreateRequest
	fail := func(reason *code.Code) {
		c.ToResponse(reason.WithVault(p.Vault).WithContext(p.Context).WithPath(p.Path).WithClientOpID(p.ClientOpID), NoteCommitAck)
	}
	if valid, _ := c.BindAndValidWithAction(msg.Type, msg.Data, &p); !valid {
		fail(code.ErrorInvalidParams)
		return
	}
	if cfg := h.App.Config(); cfg == nil || !cfg.Server.NoteCommitEnabled() {
		fail(code.ErrorInvalidParams.WithDetails("NOTE_COMMIT_DISABLED"))
		return
	}
	svc, ok := h.App.GetNoteService(c.ClientType(), c.ClientName(), c.ClientVersion()).(service.NoteCommitService)
	if !ok {
		fail(code.ErrorNoteModifyOrCreateFailed)
		return
	}
	n, replay, err := svc.CommitNote(c.Context(), c.User.UID, &p)
	if err != nil {
		h.resourceFailure(c, &p, NoteCommitAck, err)
		return
	}
	c.FlushSyncJournal(p.Vault)
	c.ToResponse(code.Success.WithData(dto.NoteModifyAckMessage{
		LastTime:   n.UpdatedTimestamp,
		Path:       n.Path,
		PathHash:   n.PathHash,
		ClientOpID: p.ClientOpID,
		Revision:   n.CommitRevision,
	}).WithVault(p.Vault).WithContext(p.Context), NoteCommitAck)
	if replay {
		return
	}
	c.BroadcastCommitted(code.Success.WithData(dto.NoteSyncModifyMessage{
		Path: n.Path, PathHash: n.PathHash, Content: n.Content, ContentHash: n.ContentHash,
		Ctime: n.Ctime, Mtime: n.Mtime, UpdatedTimestamp: n.UpdatedTimestamp, Revision: n.CommitRevision,
	}).WithVault(p.Vault), true, NoteSyncModify)
}
