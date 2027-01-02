package dto

import (
	"github.com/haierkeys/fast-note-sync-service/pkg/timex"
	"github.com/sergi/go-diff/diffmatchpatch"
)

// SettingHistoryListRequest 配置历史列表请求参数
type SettingHistoryListRequest struct {
	Vault    string `json:"vault" form:"vault" binding:"required" example:"MyVault"`
	Path     string `json:"path" form:"path" binding:"required" example:".obsidian/appearance.json"`
	PathHash string `json:"pathHash" form:"pathHash" example:"hash123"`
}

// SettingHistoryRestoreRequest 配置历史恢复请求参数
type SettingHistoryRestoreRequest struct {
	BaseHash   string `json:"baseHash" binding:"required"`
	ClientOpID string `json:"clientOpId" binding:"required"`
	Vault      string `json:"vault" form:"vault" binding:"required" example:"MyVault"`
	HistoryID  int64  `json:"historyId" form:"historyId" binding:"required" example:"1"`
}

// SettingHistoryDTO 配置历史详情 DTO
type SettingHistoryDTO struct {
	BaseHash      string                `json:"baseHash"`
	ID            int64                 `json:"id" form:"id"`
	SettingID     int64                 `json:"settingId" form:"settingId"`
	VaultID       int64                 `json:"vaultId" form:"vaultId"`
	Path          string                `json:"path" form:"path"`
	PathHash      string                `json:"pathHash" form:"pathHash"`
	Diffs         []diffmatchpatch.Diff `json:"diffs" swaggertype:"array,object"`
	Content       string                `json:"content" form:"content"`
	ContentHash   string                `json:"contentHash" form:"contentHash"`
	Size          int64                 `json:"size" form:"size"`
	ClientName    string                `json:"clientName" form:"clientName"`
	ClientType    string                `json:"clientType" form:"clientType"`
	ClientVersion string                `json:"clientVersion" form:"clientVersion"`
	Version       int64                 `json:"version" form:"version"`
	CreatedAt     timex.Time            `json:"createdAt" form:"createdAt"`
}

// SettingHistoryNoContentDTO 配置历史列表项（不含正文）
type SettingHistoryNoContentDTO struct {
	ID            int64      `json:"id" form:"id"`
	SettingID     int64      `json:"settingId" form:"settingId"`
	VaultID       int64      `json:"vaultId" form:"vaultId"`
	Path          string     `json:"path" form:"path"`
	PathHash      string     `json:"pathHash" form:"pathHash"`
	Size          int64      `json:"size" form:"size"`
	ClientName    string     `json:"clientName" form:"clientName"`
	ClientType    string     `json:"clientType" form:"clientType"`
	ClientVersion string     `json:"clientVersion" form:"clientVersion"`
	Version       int64      `json:"version" form:"version"`
	CreatedAt     timex.Time `json:"createdAt" form:"createdAt"`
}
