// Package dao implements the data access layer
// Package dao 实现数据访问层
package dao

import (
	"context"
	"strconv"
	"strings"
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

// escapeSyncLogLike escapes LIKE wildcards using '!' as the escape character.
// escapeSyncLogLike 使用 '!' 作为转义符转义 LIKE 通配符。
func escapeSyncLogLike(value string) string {
	value = strings.ReplaceAll(value, "!", "!!")
	value = strings.ReplaceAll(value, "%", "!%")
	value = strings.ReplaceAll(value, "_", "!_")
	return value
}

// List retrieves sync logs for a user with optional filters and pagination
// List 按条件分页查询用户的同步日志
func (r *syncLogRepository) List(ctx context.Context, uid int64, logType, action, keyword string, page, pageSize int) ([]*domain.SyncLog, int64, error) {
	return r.ListByVault(ctx, uid, 0, logType, action, keyword, page, pageSize)
}

// ListByVault retrieves sync logs for a user with optional vaultID, logType, and action filters and pagination.
// ListByVault 按仓库 ID（vaultID > 0 时生效）、类型与操作分页查询用户的同步日志。
func (r *syncLogRepository) ListByVault(ctx context.Context, uid int64, vaultID int64, logType, action, keyword string, page, pageSize int) ([]*domain.SyncLog, int64, error) {
	db := r.db(uid)

	query := db.WithContext(ctx).Model(&model.SyncLog{}).Where("uid = ?", uid)
	if vaultID > 0 {
		query = query.Where("vault_id = ?", vaultID)
	}
	if logType != "" {
		query = query.Where("type = ?", logType)
	}
	if action != "" {
		query = query.Where("action = ?", action)
	}
	if keyword = strings.TrimSpace(keyword); keyword != "" {
		pattern := "%" + escapeSyncLogLike(strings.ToLower(keyword)) + "%"
		fields := []string{"path", "changed_fields", "action", "type", "client_name", "client_type", "client_version", "message"}
		clauses := make([]string, 0, len(fields))
		args := make([]any, 0, len(fields))
		for _, field := range fields {
			clauses = append(clauses, "LOWER("+field+") LIKE ? ESCAPE '!'")
			args = append(args, pattern)
		}
		query = query.Where("("+strings.Join(clauses, " OR ")+")", args...)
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
