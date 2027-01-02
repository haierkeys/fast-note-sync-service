package dao

import (
	"context"
	"fmt"
	"path/filepath"
	"time"
	"unicode/utf8"

	"github.com/haierkeys/fast-note-sync-service/internal/domain"
	"github.com/haierkeys/fast-note-sync-service/internal/model"
	"github.com/haierkeys/fast-note-sync-service/pkg/app"
	"github.com/haierkeys/fast-note-sync-service/pkg/timex"
	"github.com/haierkeys/fast-note-sync-service/pkg/util"
	"gorm.io/gorm"
)

// Save full snapshots inline so conditional writes, receipts and history commit together.
func appendSettingVersion(ctx context.Context, tx *gorm.DB, m *model.Setting, content string) error {
	if m.Action == "delete" {
		return nil
	}
	a := domain.SettingHistoryAuthor(ctx)
	if a.Disabled {
		return nil
	}
	q := tx.Model(&model.SettingHistory{}).Where("vault_id = ? AND setting_id = ?", m.VaultID, m.ID)
	var previous model.SettingHistory
	if err := q.Session(&gorm.Session{}).Order("version DESC, id DESC").Limit(1).Find(&previous).Error; err != nil {
		return err
	}
	latest := previous.Version
	if previous.ID != 0 && previous.Content == content && previous.Size == int64(len(content)) {
		if a.Keep > 0 && latest > int64(a.Keep) {
			return q.Where("version <= ?", latest-int64(a.Keep)).Delete(&model.SettingHistory{}).Error
		}
		return nil
	}
	now := timex.Now()
	h := model.SettingHistory{VaultID: m.VaultID, SettingID: m.ID, Path: m.Path, PathHash: m.PathHash,
		Content: content, ContentHash: util.EncodeHash32(content), Size: int64(len(content)), Version: latest + 1,
		ClientType: a.ClientType, ClientName: a.ClientName, ClientVersion: a.ClientVersion, CreatedAt: now, UpdatedAt: now}
	if err := tx.Create(&h).Error; err != nil {
		return err
	}
	if a.Keep > 0 && h.Version > int64(a.Keep) {
		return q.Where("version <= ?", h.Version-int64(a.Keep)).Delete(&model.SettingHistory{}).Error
	}
	return nil
}
func (r *settingRepository) historyDB(ctx context.Context, uid int64) *gorm.DB {
	r.setting(uid)
	return r.dao.ResolveDB(r.GetKey(uid)).WithContext(ctx).Model(&model.SettingHistory{})
}
func settingVersion(m model.SettingHistory) *domain.SettingHistory {
	return &domain.SettingHistory{ID: m.ID, SettingID: m.SettingID, VaultID: m.VaultID, Path: m.Path, PathHash: m.PathHash, Content: m.Content, ContentHash: m.ContentHash, Size: m.Size, ClientName: m.ClientName, ClientType: m.ClientType, ClientVersion: m.ClientVersion, Version: m.Version, CreatedAt: time.Time(m.CreatedAt), UpdatedAt: time.Time(m.UpdatedAt)}
}
func (r *settingRepository) readSettingVersion(q *gorm.DB, uid int64) (*domain.SettingHistory, error) {
	var m model.SettingHistory
	if err := q.First(&m).Error; err != nil {
		return nil, err
	}
	if m.Content == "" && m.Size > 0 {
		// Legacy snapshots were stored as per-user sidecars.
		folder := filepath.Join("storage", "vault", fmt.Sprintf("u_%d", uid), "setting_history", fmt.Sprintf("sh_%d", m.ID))
		text, ok, err := r.dao.LoadContentFromFile(folder, "content.txt")
		if err != nil || !ok {
			return nil, gorm.ErrRecordNotFound
		}
		m.Content = text
	}
	if int64(len(m.Content)) != m.Size || !utf8.ValidString(m.Content) || !util.SettingHashMatches("", m.Content, m.ContentHash) {
		return nil, gorm.ErrInvalidData
	}
	return settingVersion(m), nil
}
func (r *settingRepository) SettingVersion(ctx context.Context, uid, vaultID, id int64) (*domain.SettingHistory, error) {
	return r.readSettingVersion(r.historyDB(ctx, uid).Where("id = ? AND vault_id = ?", id, vaultID), uid)
}
func (r *settingRepository) PreviousSettingVersion(ctx context.Context, uid int64, h *domain.SettingHistory) (*domain.SettingHistory, error) {
	return r.readSettingVersion(r.historyDB(ctx, uid).Where("vault_id = ? AND setting_id = ? AND path = ? AND version = ?", h.VaultID, h.SettingID, h.Path, h.Version-1), uid)
}
func (r *settingRepository) SettingVersions(ctx context.Context, uid, vaultID, settingID int64, path string, page, size int) ([]*domain.SettingHistory, int64, error) {
	q := r.historyDB(ctx, uid).Where("vault_id = ? AND setting_id = ? AND path = ?", vaultID, settingID, path)
	var count int64
	if err := q.Count(&count).Error; err != nil {
		return nil, 0, err
	}
	var rows []model.SettingHistory
	if err := q.Omit("Content").Order("version DESC, id DESC").Offset(app.GetPageOffset(page, size)).Limit(size).Find(&rows).Error; err != nil {
		return nil, 0, err
	}
	result := make([]*domain.SettingHistory, 0, len(rows))
	for _, row := range rows {
		result = append(result, settingVersion(row))
	}
	return result, count, nil
}
