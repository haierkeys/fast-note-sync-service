package api_router

import (
	"strconv"
	"strings"

	"github.com/gin-gonic/gin"
	"github.com/haierkeys/fast-note-sync-service/internal/domain"
	pkgapp "github.com/haierkeys/fast-note-sync-service/pkg/app"
	"github.com/haierkeys/fast-note-sync-service/pkg/code"
	apperrors "github.com/haierkeys/fast-note-sync-service/pkg/errors"
	"github.com/haierkeys/fast-note-sync-service/pkg/util"
)

// Origins returns the last recorded change per path, not a receipt for a particular revision.
// Origins 返回每条路径最近记录的变更，不能用作特定版本的回执。
// @Summary Look up the latest recorded device for paths of one resource type
// @Tags Sync Log
// @Security UserAuthToken
// @Produce json
// @Param vault query string true "Vault name"
// @Param hashes query string true "Up to 96 comma-separated signed 32-bit path hashes"
// @Success 200 {object} pkgapp.Res{data=object{items=[]domain.SyncOrigin}}
// @Router /api/note/origins [get]
// @Router /api/file/origins [get]
// @Router /api/folder/origins [get]
// @Router /api/setting/origins [get]
func (h *SyncLogHandler) Origins(kind domain.SyncLogType) gin.HandlerFunc {
	return func(c *gin.Context) {
		c.Header("Cache-Control", "no-store")
		res := pkgapp.NewResponse(c)
		uid := pkgapp.GetUID(c)
		if uid <= 0 {
			res.ToResponse(code.ErrorNotUserAuthToken)
			return
		}
		vault := c.Query("vault")
		hashes := strings.SplitN(c.Query("hashes"), ",", domain.MaxSyncOriginHashes+1)
		if !util.ValidateVaultName(vault) || len(hashes) > domain.MaxSyncOriginHashes {
			res.ToResponse(code.ErrorInvalidParams)
			return
		}
		if !util.VerifyVaultAccess(c.GetString("vaults"), vault) {
			res.ToResponse(code.ErrorAuthTokenScopeRestricted)
			return
		}
		for _, hash := range hashes {
			v, err := strconv.ParseInt(hash, 10, 32)
			if err != nil || strconv.FormatInt(v, 10) != hash {
				res.ToResponse(code.ErrorInvalidParams)
				return
			}
		}
		ctx := c.Request.Context()
		vaultID, err := h.App.VaultService.MustGetID(ctx, uid, vault)
		if err != nil {
			apperrors.ErrorResponse(c, err)
			return
		}
		if vaultID <= 0 {
			res.ToResponse(code.ErrorVaultNotFound)
			return
		}
		rows, err := h.App.SyncLogService.LatestOrigins(ctx, uid, vaultID, kind, hashes)
		if err != nil {
			res.ToResponse(code.ErrorDBQuery)
			return
		}
		res.ToResponse(code.Success.WithData(gin.H{"items": rows}))
	}
}
