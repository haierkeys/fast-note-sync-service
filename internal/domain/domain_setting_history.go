// Package domain 定义领域模型和接口
package domain

import (
	"context"
	"time"
)

// SettingHistory 配置历史领域模型
type SettingHistory struct {
	ID            int64
	SettingID     int64
	VaultID       int64
	Path          string
	PathHash      string
	Content       string
	ContentHash   string
	Size          int64
	ClientName    string
	ClientType    string
	ClientVersion string
	Version       int64
	CreatedAt     time.Time
	UpdatedAt     time.Time
}

// SettingHistoryRepository reads from the same tenant database as the settings.
type SettingHistoryRepository interface {
	SettingVersion(ctx context.Context, uid, vaultID, id int64) (*SettingHistory, error)
	PreviousSettingVersion(ctx context.Context, uid int64, selected *SettingHistory) (*SettingHistory, error)
	SettingVersions(ctx context.Context, uid, vaultID, settingID int64, path string, page, size int) ([]*SettingHistory, int64, error)
}

type HistoryAuthor struct {
	ClientType, ClientName, ClientVersion string
	Disabled                              bool
	Keep                                  int
}
type historyAuthorKey struct{}

func WithHistoryAuthor(ctx context.Context, a HistoryAuthor) context.Context {
	return context.WithValue(ctx, historyAuthorKey{}, a)
}
func SettingHistoryAuthor(ctx context.Context) HistoryAuthor {
	if a, ok := ctx.Value(historyAuthorKey{}).(HistoryAuthor); ok {
		return a
	}
	return HistoryAuthor{Keep: 8}
}
