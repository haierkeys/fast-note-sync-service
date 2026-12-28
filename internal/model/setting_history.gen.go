package model

import "github.com/haierkeys/fast-note-sync-service/pkg/timex"

const TableNameSettingHistory = "setting_history"

// SettingHistory mapped from table <setting_history>
type SettingHistory struct {
	ID            int64      `gorm:"column:id;primaryKey" json:"id" form:"id"`
	SettingID     int64      `gorm:"column:setting_id;not null;index:idx_setting_history_setting_id,priority:1;index:idx_setting_history_version,priority:1;default:0" json:"settingId" form:"settingId"`
	VaultID       int64      `gorm:"column:vault_id;not null;default:0" json:"vaultId" form:"vaultId"`
	Path          string     `gorm:"column:path;default:''" json:"path" form:"path"`
	PathHash      string     `gorm:"column:path_hash;type:varchar(1024);default:''" json:"pathHash" form:"pathHash"`
	Content       string     `gorm:"column:content;default:''" json:"content" form:"content"`
	ContentHash   string     `gorm:"column:content_hash;type:varchar(255);not null;default:''" json:"contentHash" form:"contentHash"`
	Size          int64      `gorm:"column:size;default:0" json:"size" form:"size"`
	ClientName    string     `gorm:"column:client_name;default:''" json:"clientName" form:"clientName"`
	ClientType    string     `gorm:"column:client_type;default:''" json:"clientType" form:"clientType"`
	ClientVersion string     `gorm:"column:client_version;default:''" json:"clientVersion" form:"clientVersion"`
	Version       int64      `gorm:"column:version;index:idx_setting_history_version,priority:2;default:0" json:"version" form:"version"`
	CreatedAt     timex.Time `gorm:"column:created_at;default:NULL;autoCreateTime:false" json:"createdAt" form:"createdAt"`
	UpdatedAt     timex.Time `gorm:"column:updated_at;default:NULL;autoUpdateTime:false" json:"updatedAt" form:"updatedAt"`
}

// TableName SettingHistory's table name
func (*SettingHistory) TableName() string {
	return TableNameSettingHistory
}
