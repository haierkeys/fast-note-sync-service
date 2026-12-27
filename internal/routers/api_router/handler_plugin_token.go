package api_router

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"strconv"
	"strings"
	"time"
	"unicode"

	"github.com/gin-gonic/gin"
	"github.com/haierkeys/fast-note-sync-service/internal/app"
	"github.com/haierkeys/fast-note-sync-service/internal/domain"
	"github.com/haierkeys/fast-note-sync-service/internal/dto"
	"github.com/haierkeys/fast-note-sync-service/internal/middleware"
	pkgapp "github.com/haierkeys/fast-note-sync-service/pkg/app"
	"github.com/haierkeys/fast-note-sync-service/pkg/code"
	apperrors "github.com/haierkeys/fast-note-sync-service/pkg/errors"
	"go.uber.org/zap"
)

// PluginTokenHandler restricted self-service token management for plugin clients.
// PluginTokenHandler 供插件使用的受限令牌自管理接口。
// Security model:
// - An explicit admin UID is required.
// - Caller token must be a manual token (IssueType=2), unrestricted vaults, full content permissions.
// - Current token cannot edit/revoke itself; login tokens cannot be modified/revoked here.
// - Create / rotate are intentionally not exposed.
type PluginTokenHandler struct {
	*Handler
}

func NewPluginTokenHandler(a *app.App, wss *pkgapp.WebsocketServer) *PluginTokenHandler {
	return &PluginTokenHandler{Handler: NewHandlerWithWSS(a, wss)}
}

// Never infer administrative permission from an empty, legacy or partial scope.
func hasManagementScope(scope string) bool {
	required := map[string]bool{"p:*": true, "c:*": true, "f:*": true}
	for _, field := range strings.Fields(scope) {
		if !required[field] {
			return false
		}
		delete(required, field)
	}
	return len(required) == 0
}

func (h *PluginTokenHandler) authorize(c *gin.Context) (int64, *code.Code) {
	uid := pkgapp.GetUID(c)
	if uid == 0 {
		return 0, code.ErrorInvalidUserAuthToken
	}
	cfg := h.App.Config()
	if cfg == nil || cfg.User.AdminUID == 0 || uid != int64(cfg.User.AdminUID) {
		return 0, code.ErrorUserIsNotAdmin
	}
	tokenID := pkgapp.GetTokenID(c)
	if tokenID == 0 {
		return 0, code.ErrorInvalidAuthToken
	}
	current, err := h.App.TokenService.GetActiveToken(c.Request.Context(), uid, tokenID)
	if err != nil || current == nil {
		if appErr, ok := err.(*code.Code); ok {
			return 0, appErr
		}
		return 0, code.ErrorInvalidAuthToken
	}
	if current.UID != uid || current.ID != tokenID || current.IssueType != 2 {
		return 0, code.ErrorAuthTokenClientRestricted.WithDetails("Only manual admin tokens can manage plugin tokens")
	}
	if current.Vaults != "" || !hasManagementScope(current.Scope) {
		return 0, code.ErrorAuthTokenScopeRestricted.WithDetails("Token requires unrestricted vaults and full content permissions")
	}
	return uid, nil
}

func (h *PluginTokenHandler) List(c *gin.Context) {
	response := pkgapp.NewResponse(c)
	uid, authErr := h.authorize(c)
	if authErr != nil {
		response.ToResponse(authErr)
		return
	}
	ctx := c.Request.Context()
	tokens, err := h.App.TokenService.ListByUser(ctx, uid)
	if err != nil {
		h.logError(ctx, "PluginTokenHandler.List", err)
		apperrors.ErrorResponse(c, err)
		return
	}

	recentClientsMap, _ := h.App.TokenService.GetRecentClients(ctx, uid, time.Hour)
	var activeClientsMap map[int64][]string
	wss := h.WSS
	if wss == nil {
		wss = h.App.GetWSS()
	}
	if wss != nil {
		activeClientsMap = wss.GetActiveTokenClients(uid)
	}
	currentID := pkgapp.GetTokenID(c)
	list := make([]*dto.PluginTokenDTO, 0, len(tokens))
	for _, token := range tokens {
		if token == nil {
			continue
		}
		tokenCopy := *token
		onlineClients := []string{}
		if names, ok := activeClientsMap[token.ID]; ok {
			tokenCopy.IsWsOnline = true
			onlineClients = append(onlineClients, names...)

		}
		if clients := recentClientsMap[token.ID]; len(clients) > 0 || len(onlineClients) > 0 {
			merged := make([]string, 0, len(clients)+len(tokenCopy.ActiveClients))
			seen := make(map[string]struct{})
			for _, name := range append(append(append([]string{}, onlineClients...), tokenCopy.ActiveClients...), clients...) {
				if name == "" {
					continue
				}
				if _, exists := seen[name]; exists {
					continue
				}
				seen[name] = struct{}{}
				merged = append(merged, name)
			}
			tokenCopy.ActiveClients = merged
		}
		editable := token.IssueType == 2 && token.ID != currentID
		list = append(list, &dto.PluginTokenDTO{
			TokenResponse: tokenCopy,
			OnlineClients: onlineClients,
			IsCurrent:     token.ID == currentID,
			Editable:      editable,
			Revocable:     editable,
		})
	}
	response.ToResponse(code.Success.WithData(dto.PluginTokenListResponse{
		List:           list,
		CurrentTokenID: currentID,
		CanManage:      true,
	}))
}

func (h *PluginTokenHandler) authorizeTarget(c *gin.Context, tokenID int64) (*domain.AuthToken, *code.Code) {
	uid, authErr := h.authorize(c)
	if authErr != nil {
		return nil, authErr
	}
	currentID := pkgapp.GetTokenID(c)
	if tokenID == currentID {
		return nil, code.ErrorAuthTokenScopeRestricted.WithDetails("Current token cannot be modified or revoked from plugin management")
	}
	target, err := h.App.TokenService.GetActiveToken(c.Request.Context(), uid, tokenID)
	if err != nil || target == nil {
		if appErr, ok := err.(*code.Code); ok {
			return nil, appErr
		}
		return nil, code.ErrorInvalidAuthToken
	}
	if target.UID != uid || target.ID != tokenID || target.IssueType != 2 {
		return nil, code.ErrorAuthTokenScopeRestricted.WithDetails("Only manual tokens can be managed from plugin management")
	}
	return target, nil
}

func (h *PluginTokenHandler) Update(c *gin.Context) {
	response := pkgapp.NewResponse(c)
	tokenID, err := strconv.ParseInt(c.Param("id"), 10, 64)
	if err != nil || tokenID <= 0 {
		response.ToResponse(code.ErrorInvalidParams.WithDetails("invalid id"))
		return
	}
	target, targetErr := h.authorizeTarget(c, tokenID)
	if targetErr != nil {
		response.ToResponse(targetErr)
		return
	}
	uid := target.UID
	raw, readErr := io.ReadAll(io.LimitReader(c.Request.Body, 65537))
	if readErr != nil || len(raw) > 65536 || c.ContentType() != "application/json" {
		response.ToResponse(code.ErrorInvalidParams)
		return
	}
	c.Request.Body = io.NopCloser(bytes.NewReader(raw))
	params := &dto.TokenUpdateRequest{}
	if valid, errs := pkgapp.BindAndValid(c, params); !valid {
		h.App.Logger().Error("PluginTokenHandler.Update.BindAndValid err", zap.Error(errs))
		response.ToResponse(code.ErrorInvalidParams.WithDetails(errs.ErrorsToString()).WithData(errs.MapsToString()))
		return
	}
	// The legacy Update service replaces the vault allowlist and expiry.
	// Require explicit values so a partial form never removes restrictions.
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(raw, &fields); err != nil ||
		len(fields["vaults"]) == 0 ||
		bytes.Equal(bytes.TrimSpace(fields["vaults"]), []byte("null")) ||
		params.ExpiredDays < 1 || params.ExpiredDays > 3650 {
		response.ToResponse(code.ErrorInvalidParams)
		return
	}
	// Reject legacy raw scope payloads so callers must use explicit structured
	// protocol/client/function permission fields instead.
	if params.Scope != "" {
		response.ToResponse(code.ErrorInvalidParams)
		return
	}
	hasStructuredScope := false
	for k := range fields {
		if strings.EqualFold(k, "protocol") || strings.EqualFold(k, "client") || strings.EqualFold(k, "function") {
			hasStructuredScope = true
		}
		if strings.EqualFold(k, "scope") {
			response.ToResponse(code.ErrorInvalidParams)
			return
		}
	}

	params.Protocol = strings.TrimSpace(params.Protocol)
	params.Client = strings.TrimSpace(params.Client)
	params.Function = strings.TrimSpace(params.Function)
	if hasStructuredScope {
		if params.Protocol == "" || params.Client == "" || params.Function == "" ||
			strings.IndexFunc(params.Protocol, unicode.IsSpace) >= 0 ||
			strings.IndexFunc(params.Client, unicode.IsSpace) >= 0 ||
			strings.IndexFunc(params.Function, unicode.IsSpace) >= 0 {
			response.ToResponse(code.ErrorInvalidParams)
			return
		}
	}
	if err := h.App.TokenService.Update(c.Request.Context(), uid, tokenID, params); err != nil {
		h.logError(c.Request.Context(), "PluginTokenHandler.Update", err)
		apperrors.ErrorResponse(c, err)
		return
	}
	wss := h.WSS
	if wss == nil {
		wss = h.App.GetWSS()
	}
	if wss != nil {
		wss.KickToken(uid, tokenID)
	}
	response.ToResponse(code.Success)
}

func (h *PluginTokenHandler) Revoke(c *gin.Context) {
	response := pkgapp.NewResponse(c)
	tokenID, err := strconv.ParseInt(c.Param("id"), 10, 64)
	if err != nil || tokenID <= 0 {
		response.ToResponse(code.ErrorInvalidParams.WithDetails("invalid id"))
		return
	}
	target, targetErr := h.authorizeTarget(c, tokenID)
	if targetErr != nil {
		response.ToResponse(targetErr)
		return
	}
	uid := target.UID
	if err := h.App.TokenService.Revoke(c.Request.Context(), uid, tokenID); err != nil {
		h.logError(c.Request.Context(), "PluginTokenHandler.Revoke", err)
		apperrors.ErrorResponse(c, err)
		return
	}
	response.ToResponse(code.Success)
}

func (h *PluginTokenHandler) ListLogs(c *gin.Context) {
	response := pkgapp.NewResponse(c)
	tokenID, err := strconv.ParseInt(c.Param("id"), 10, 64)
	if err != nil || tokenID <= 0 {
		response.ToResponse(code.ErrorInvalidParams.WithDetails("invalid id"))
		return
	}
	uid, authErr := h.authorize(c)
	if authErr != nil {
		response.ToResponse(authErr)
		return
	}
	params := &dto.TokenLogListRequest{}
	if valid, errs := pkgapp.BindAndValid(c, params); !valid {
		response.ToResponse(code.ErrorInvalidParams.WithDetails(errs.ErrorsToString()).WithData(errs.MapsToString()))
		return
	}
	if params.Page <= 0 {
		params.Page = 1
	}
	if params.PageSize <= 0 {
		params.PageSize = 10
	}
	if params.PageSize > 100 {
		params.PageSize = 100
	}
	logs, totalRows, err := h.App.TokenService.ListLogs(c.Request.Context(), uid, tokenID, params.Page, params.PageSize)
	if err != nil {
		h.logError(c.Request.Context(), "PluginTokenHandler.ListLogs", err)
		apperrors.ErrorResponse(c, err)
		return
	}
	response.ToResponseList(code.Success, logs, int(totalRows))
}

func (h *PluginTokenHandler) logError(ctx context.Context, method string, err error) {
	traceID := middleware.GetTraceID(ctx)
	h.App.Logger().Error(method,
		zap.Error(err),
		zap.String("traceId", traceID),
	)
}
