package api_router

import (
	"strconv"

	"github.com/gin-gonic/gin"
	"github.com/haierkeys/fast-note-sync-service/internal/dto"
	"github.com/haierkeys/fast-note-sync-service/internal/routers/websocket_router"
	"github.com/haierkeys/fast-note-sync-service/internal/service"
	pkgapp "github.com/haierkeys/fast-note-sync-service/pkg/app"
	"github.com/haierkeys/fast-note-sync-service/pkg/code"
	apperrors "github.com/haierkeys/fast-note-sync-service/pkg/errors"
	"github.com/haierkeys/fast-note-sync-service/pkg/util"
)

// Check the actual bound vault, even if a different vault was provided in the query string.
func (h *SettingHandler) historyAccess(c *gin.Context, vault string, write bool) (service.SettingHistoryService, int64) {
	c.Header("Cache-Control", "no-store")
	response := pkgapp.NewResponse(c)
	uid := pkgapp.GetUID(c)
	if uid <= 0 {
		response.ToResponse(code.ErrorInvalidUserAuthToken)
		return nil, 0
	}
	if !util.ValidateVaultName(vault) {
		response.ToResponse(code.ErrorInvalidParams)
		return nil, 0
	}
	client := c.GetHeader("x-client")
	if client == "" {
		client = c.Query("client")
	}
	scope := c.GetString("scope")
	if !util.VerifyVaultAccess(c.GetString("vaults"), vault) || !pkgapp.VerifyPermissions(scope, "rest", client, "config_r") || (write && !pkgapp.VerifyPermissions(scope, "rest", client, "config_w")) {
		response.ToResponse(code.ErrorAuthTokenScopeRestricted)
		return nil, 0
	}
	svc, ok := h.App.GetSettingService(h.getClientInfo(c)).(service.SettingHistoryService)
	if !ok {
		response.ToResponse(code.ErrorDBQuery)
		return nil, 0
	}
	c.Header("X-FNS-Setting-History", "1")
	return svc, uid
}

// History returns the snapshot and the live revision required for conditional restoration.
func (h *SettingHandler) History(c *gin.Context) {
	response := pkgapp.NewResponse(c)
	vault := c.Query("vault")
	id, err := strconv.ParseInt(c.Query("id"), 10, 64)
	if err != nil || id <= 0 {
		response.ToResponse(code.ErrorInvalidParams)
		return
	}
	svc, uid := h.historyAccess(c, vault, false)
	if svc == nil {
		return
	}
	item, err := svc.History(c.Request.Context(), uid, vault, id)
	if err != nil {
		apperrors.ErrorResponse(c, err)
		return
	}
	response.ToResponse(code.Success.WithData(item))
}

func (h *SettingHandler) Histories(c *gin.Context) {
	response := pkgapp.NewResponse(c)
	var p dto.SettingHistoryListRequest
	if err := c.ShouldBindQuery(&p); err != nil {
		response.ToResponse(code.ErrorInvalidParams)
		return
	}
	svc, uid := h.historyAccess(c, p.Vault, false)
	if svc == nil {
		return
	}
	list, count, err := svc.Histories(c.Request.Context(), uid, &p, pkgapp.NewPager(c))
	if err != nil {
		apperrors.ErrorResponse(c, err)
		return
	}
	response.ToResponseList(code.Success, list, int(count))
}

func (h *SettingHandler) RestoreHistory(c *gin.Context) {
	response := pkgapp.NewResponse(c)
	var p dto.SettingHistoryRestoreRequest
	if err := c.ShouldBindJSON(&p); err != nil {
		response.ToResponse(code.ErrorInvalidParams)
		return
	}
	svc, uid := h.historyAccess(c, p.Vault, true)
	if svc == nil {
		return
	}
	s, err := svc.RestoreHistory(c.Request.Context(), uid, &p)
	if err != nil {
		apperrors.ErrorResponse(c, err)
		return
	}
	response.ToResponse(code.Success.WithData(s).WithVault(p.Vault))
	if h.WSS != nil {
		h.WSS.BroadcastToUser(uid, code.Success.WithData(dto.SettingSyncModifyMessage{Vault: p.Vault, Path: s.Path, PathHash: s.PathHash, Content: s.Content, ContentHash: s.ContentHash, Ctime: s.Ctime, Mtime: s.Mtime, UpdatedTimestamp: s.UpdatedTimestamp, Revision: s.Revision}).WithVault(p.Vault), string(websocket_router.SettingSyncModify))
	}
}
