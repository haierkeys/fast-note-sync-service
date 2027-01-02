package app

import (
	"strconv"

	"github.com/haierkeys/fast-note-sync-service/pkg/code"
	"github.com/haierkeys/fast-note-sync-service/pkg/util"
	"go.uber.org/zap"
)

// PublishMirrorCommit drains the transactional outbox without advancing the
// journal twice. Only readers of this vault and domain may see the change.
func (w *WebsocketServer) PublishMirrorCommit(uid int64, vault, permission, action string, data any) {
	id := strconv.FormatInt(uid, 10)
	if err := w.flushSyncJournal(id, vault); err != nil {
		log(LogWarn, "Pending sync changes retained for retry", zap.Error(err))
	}
	for _, c := range w.snapshotUserClients(id, nil) {
		if util.VerifyVaultAccess(c.GetVaults(), vault) && VerifyPermissions(c.GetScope(), "ws", c.ClientType(), permission) {
			c.ToResponse(code.Success.WithVault(vault).WithData(data), action)
		}
	}
}
