package websocket_router

import (
	"github.com/haierkeys/fast-note-sync-service/internal/domain"
	pkgapp "github.com/haierkeys/fast-note-sync-service/pkg/app"
	"github.com/haierkeys/fast-note-sync-service/pkg/code"
	"github.com/haierkeys/fast-note-sync-service/pkg/util"
)

const maxResourceHeadsBatch = 200

type resourceHeadsRequest struct {
	Vault   string   `json:"vault"`
	Kind    string   `json:"kind"`
	Paths   []string `json:"paths"`
	Context string   `json:"context"`
}

type resourceHeadsResponse struct {
	Kind  string                `json:"kind"`
	Items []domain.ResourceHead `json:"items"`
}

// ResourceHeads returns authoritative current metadata and canonical revision tokens
// for a bounded batch of paths, letting clients hydrate conditional commit baselines on demand.
func (h *WSHandler) ResourceHeads(c *pkgapp.WebsocketClient, msg *pkgapp.WebSocketMessage) {
	var p resourceHeadsRequest
	fail := func(reason *code.Code) {
		c.ToResponse(reason.WithVault(p.Vault).WithContext(p.Context), ResourceHeadsAck)
	}
	if valid, _ := c.BindAndValidWithAction(msg.Type, msg.Data, &p); !valid || p.Vault == "" || len(p.Paths) == 0 || len(p.Paths) > maxResourceHeadsBatch {
		fail(code.ErrorInvalidParams)
		return
	}
	var perm string
	switch p.Kind {
	case "note", "folder":
		perm = "note_r"
	case "file":
		perm = "file_r"
	case "setting":
		perm = "config_r"
	default:
		fail(code.ErrorInvalidParams.WithDetails("INVALID_RESOURCE_KIND"))
		return
	}
	clientType := c.ClientType()
	if !pkgapp.VerifyPermissions(c.GetScope(), "ws", clientType, perm) {
		fail(code.ErrorAuthTokenScopeRestricted.WithDetails("Permission denied: " + p.Kind))
		return
	}
	for _, raw := range p.Paths {
		norm := util.NormalizePath(raw)
		if norm == "" || norm != raw || !util.ValidateSafeRelPath(norm) {
			fail(code.ErrorInvalidPath)
			return
		}
	}
	if h.App == nil || h.App.Infra == nil || h.App.Dao == nil || h.App.VaultService == nil {
		fail(code.ErrorDBQuery)
		return
	}
	vaultID, err := h.App.VaultService.MustGetID(c.Context(), c.User.UID, p.Vault)
	if err != nil {
		if cErr, ok := err.(*code.Code); ok {
			fail(cErr)
		} else {
			fail(code.ErrorVaultNotFound)
		}
		return
	}
	items, err := h.App.Dao.GetResourceHeads(c.Context(), c.User.UID, vaultID, p.Kind, p.Paths)
	if err != nil {
		h.logError(c, "websocket_router.ResourceHeads", err)
		fail(code.ErrorDBQuery)
		return
	}
	c.ToResponse(code.Success.WithData(resourceHeadsResponse{
		Kind:  p.Kind,
		Items: items,
	}).WithVault(p.Vault).WithContext(p.Context), ResourceHeadsAck)
}
