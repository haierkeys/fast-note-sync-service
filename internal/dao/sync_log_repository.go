// Package dao implements the data access layer
// Package dao 实现数据访问层
package dao

import (
	"context"
	"strconv"
	"sync"
	"time"

	"github.com/haierkeys/fast-note-sync-service/internal/domain"
	"github.com/haierkeys/fast-note-sync-service/internal/model"
	"github.com/haierkeys/fast-note-sync-service/pkg/timex"
	"gorm.io/gorm"
)

// syncLogRepository implements domain.SyncLogRepository
// syncLogRepository 实现 domain.SyncLogRepository 接口
type syncLogRepository struct {
	dao             *Dao
	customPrefixKey string
	migrateOnce     sync.Map // tracks per-key migration completion // 记录每个 key 是否已完成 AutoMigrate
}

// NewSyncLogRepository creates a SyncLogRepository instance
// NewSyncLogRepository 创建 SyncLogRepository 实例
func NewSyncLogRepository(dao *Dao) domain.SyncLogRepository {
	return &syncLogRepository{dao: dao, customPrefixKey: "user_sync_log_"}
}

// GetKey returns the database routing key for the given user
// GetKey 返回指定用户的数据库路由键（写入用户库）
func (r *syncLogRepository) GetKey(uid int64) string {
	return r.customPrefixKey + strconv.FormatInt(uid, 10)
}

func init() {
	RegisterModel(ModelConfig{
		Name: "SyncLog",
		RepoFactory: func(d *Dao) daoDBCustomKey {
			return NewSyncLogRepository(d).(daoDBCustomKey)
		},
		IsMainDB: false,
	})
}

// db returns the *gorm.DB for sync_log in the user's database, with one-time AutoMigrate
// db 返回用户库中 sync_log 对应的 *gorm.DB，确保每个用户库只迁移一次
func (r *syncLogRepository) db(uid int64) *gorm.DB {
	key := r.GetKey(uid)
	onceKey := key + "#syncLog"
	if _, loaded := r.migrateOnce.LoadOrStore(onceKey, true); !loaded {
		db := r.dao.ResolveDB(key)
		if db != nil {
			model.AutoMigrate(db, "SyncLog")
		}
	}
	return r.dao.ResolveDB(key)
}

// Create stores a new sync log entry
// Create 存储一条新的同步日志
func (r *syncLogRepository) Create(ctx context.Context, log *domain.SyncLog, uid int64) error {
	return r.dao.ExecuteWrite(ctx, uid, r, func(db *gorm.DB) error {
		m := &model.SyncLog{
			UID:           log.UID,
			VaultID:       log.VaultID,
			Type:          string(log.Type),
			Action:        string(log.Action),
			ChangedFields: log.ChangedFields,
			Path:          log.Path,
			PathHash:      log.PathHash,
			Size:          log.Size,
			ClientName:    log.ClientName,
			ClientType:    log.ClientType,
			ClientVersion: log.ClientVersion,
			Status:        int64(log.Status),
			Message:       log.Message,
			CreatedAt:     log.CreatedAt,
		}
		if m.CreatedAt.IsZero() {
			m.CreatedAt = timex.Now()
		}
		return r.db(uid).WithContext(ctx).Create(m).Error
	})
}

// CreateBatch stores multiple sync log entries for a single user in one write
// CreateBatch 为单个用户在一次写入中批量存储多条同步日志
func (r *syncLogRepository) CreateBatch(ctx context.Context, logs []*domain.SyncLog, uid int64) error {
	if len(logs) == 0 {
		return nil
	}
	return r.dao.ExecuteWrite(ctx, uid, r, func(db *gorm.DB) error {
		ms := make([]*model.SyncLog, 0, len(logs))
		for _, log := range logs {
			m := &model.SyncLog{
				UID:           log.UID,
				VaultID:       log.VaultID,
				Type:          string(log.Type),
				Action:        string(log.Action),
				ChangedFields: log.ChangedFields,
				Path:          log.Path,
				PathHash:      log.PathHash,
				Size:          log.Size,
				ClientName:    log.ClientName,
				ClientType:    log.ClientType,
				ClientVersion: log.ClientVersion,
				Status:        int64(log.Status),
				Message:       log.Message,
				CreatedAt:     log.CreatedAt,
			}
			if m.CreatedAt.IsZero() {
				m.CreatedAt = timex.Now()
			}
			ms = append(ms, m)
		}
		return r.db(uid).WithContext(ctx).Create(&ms).Error
	})
}

// List retrieves sync logs for a user with optional filters and pagination
// List 按条件分页查询用户的同步日志
func (r *syncLogRepository) List(ctx context.Context, uid int64, logType, action string, page, pageSize int) ([]*domain.SyncLog, int64, error) {
	db := r.db(uid)

	query := db.WithContext(ctx).Model(&model.SyncLog{})
	if logType != "" {
		query = query.Where("type = ?", logType)
	}
	if action != "" {
		query = query.Where("action = ?", action)
	}

	var total int64
	if err := query.Count(&total).Error; err != nil {
		return nil, 0, err
	}

	if page < 1 {
		page = 1
	}
	if pageSize < 1 {
		pageSize = 20
	}
	offset := (page - 1) * pageSize

	var rows []*model.SyncLog
	if err := query.Order("id DESC").Offset(offset).Limit(pageSize).Find(&rows).Error; err != nil {
		return nil, 0, err
	}

	results := make([]*domain.SyncLog, 0, len(rows))
	for _, m := range rows {
		results = append(results, &domain.SyncLog{
			ID:            m.ID,
			UID:           m.UID,
			VaultID:       m.VaultID,
			Type:          domain.SyncLogType(m.Type),
			Action:        domain.SyncLogAction(m.Action),
			ChangedFields: m.ChangedFields,
			Path:          m.Path,
			PathHash:      m.PathHash,
			Size:          m.Size,
			ClientName:    m.ClientName,
			ClientType:    m.ClientType,
			ClientVersion: m.ClientVersion,
			Status:        int(m.Status),
			Message:       m.Message,
			CreatedAt:     m.CreatedAt,
		})
	}
	return results, total, nil
}

// Group by path as well as hash: distinct paths can share the same hash.
// A nameless latest record must not fall back to an older device.
// 按完整路径区分相同哈希值。最新记录缺少设备名时，不回填更早的设备。
func (r *syncLogRepository) LatestOrigins(ctx context.Context, uid, vaultID int64, kind domain.SyncLogType, hashes []string) ([]domain.SyncOrigin, error) {
	rows := make([]domain.SyncOrigin, 0)
	if len(hashes) == 0 || uid <= 0 || vaultID <= 0 {
		return rows, nil
	}
	db := r.db(uid).WithContext(ctx)
	latest := db.Model(&model.SyncLog{}).
		Select("MAX(id)").
		Where("uid = ? AND vault_id = ? AND type = ? AND status = 1 AND path_hash IN ?", uid, vaultID, kind, hashes).
		Group("path_hash, path")
	err := db.Model(&model.SyncLog{}).
		Select("path, client_name, action").
		Where("id IN (?) AND client_name <> ''", latest).
		Order("id DESC").Limit(domain.MaxSyncOriginHashes).Scan(&rows).Error
	return rows, err
}

// CleanupByTime removes sync logs older than the given timestamp for a specific user
// CleanupByTime 清理指定用户在指定时间戳之前的同步日志
func (r *syncLogRepository) CleanupByTime(ctx context.Context, timestamp int64, uid int64) error {
	return r.dao.ExecuteWrite(ctx, uid, r, func(db *gorm.DB) error {
		return r.db(uid).WithContext(ctx).Where("created_at < ?", time.UnixMilli(timestamp)).Delete(&model.SyncLog{}).Error
	})
}

// CleanupByTimeAll removes sync logs older than the given timestamp for all users
// CleanupByTimeAll 清理所有用户在指定时间戳之前的同步日志
func (r *syncLogRepository) CleanupByTimeAll(ctx context.Context, timestamp int64) error {
	uids, err := r.dao.GetAllUserUIDs()
	if err != nil {
		return err
	}

	for i, uid := range uids {
		if i > 0 {
			time.Sleep(100 * time.Millisecond) // Slight delay to reduce bursts
		}
		if err := r.CleanupByTime(ctx, timestamp, uid); err != nil {
			continue // Continue with other users even if one fails
		}
	}
	return nil
}

// DeleteByVaultID removes all sync logs for a specific vault
// DeleteByVaultID 删除指定仓库的所有同步日志
func (r *syncLogRepository) DeleteByVaultID(ctx context.Context, vaultID, uid int64) error {
	return r.dao.ExecuteWrite(ctx, uid, r, func(db *gorm.DB) error {
		return r.db(uid).WithContext(ctx).Where("vault_id = ?", vaultID).Delete(&model.SyncLog{}).Error
	})
}

// Ensure syncLogRepository implements domain.SyncLogRepository
// 确保 syncLogRepository 实现了 domain.SyncLogRepository 接口
var _ domain.SyncLogRepository = (*syncLogRepository)(nil)
