package task

import (
	"context"
	"time"

	"github.com/haierkeys/fast-note-sync-service/internal/app"
	"github.com/haierkeys/fast-note-sync-service/pkg/util"
	"go.uber.org/zap"
)

// DbCleanTask 清理任务
type DbCleanTask struct {
	app                      *app.App
	logger                   *zap.Logger
	retentionDuration        time.Duration
	syncLogRetentionDuration time.Duration
	receiptRetentionDuration time.Duration
	historyKeepVersions      int
}

// Name 返回任务名称
func (t *DbCleanTask) Name() string {
	return "DbCleanup"
}

// LoopInterval 返回执行间隔
func (t *DbCleanTask) LoopInterval() time.Duration {
	return 12 * time.Hour
}

// IsStartupRun 是否立即执行一次
func (t *DbCleanTask) IsStartupRun() bool {
	return true
}

// Run 执行清理任务
func (t *DbCleanTask) Run(ctx context.Context) error {
	var errs []error

	// 1. 仅在配置了正数 SoftDeleteRetentionTime 时执行软删物理清理
	if t.retentionDuration > 0 {
		cutoffTime := time.Now().Add(-t.retentionDuration).UnixMilli()

		if t.app.NoteService != nil {
			if err := t.app.NoteService.CleanupByTime(ctx, cutoffTime); err != nil {
				errs = append(errs, err)
				t.logger.Error("cleanup failed",
					zap.String("task", t.Name()),
					zap.String("service", "NoteService"),
					zap.Error(err))
			} else {
				t.logger.Info("cleanup success",
					zap.String("task", t.Name()),
					zap.String("service", "NoteService"))
			}
		}

		if t.app.FileService != nil {
			if err := t.app.FileService.CleanupByTime(ctx, cutoffTime); err != nil {
				errs = append(errs, err)
				t.logger.Error("cleanup failed",
					zap.String("task", t.Name()),
					zap.String("service", "FileService"),
					zap.Error(err))
			} else {
				t.logger.Info("cleanup success",
					zap.String("task", t.Name()),
					zap.String("service", "FileService"))
			}
		}

		if t.app.SettingService != nil {
			if err := t.app.SettingService.CleanupByTime(ctx, cutoffTime); err != nil {
				errs = append(errs, err)
				t.logger.Error("cleanup failed",
					zap.String("task", t.Name()),
					zap.String("service", "SettingService"),
					zap.Error(err))
			} else {
				t.logger.Info("cleanup success",
					zap.String("task", t.Name()),
					zap.String("service", "SettingService"))
			}
		}

		// 显式 0 表示无限保留，即使软删物理清理已启用也不删除历史版本。
		if t.historyKeepVersions > 0 && t.app.NoteHistoryService != nil {
			if err := t.app.NoteHistoryService.CleanupByTime(ctx, cutoffTime, t.historyKeepVersions); err != nil {
				errs = append(errs, err)
				t.logger.Error("cleanup failed",
					zap.String("task", t.Name()),
					zap.String("service", "NoteHistoryService"),
					zap.Error(err))
			} else {
				t.logger.Info("cleanup success",
					zap.String("task", t.Name()),
					zap.String("service", "NoteHistoryService"))
			}
		}
	}

	// 2. 清理 SyncLog（始终运行，不受 SoftDeleteRetentionTime 为 0/空 影响）
	if t.syncLogRetentionDuration > 0 && t.app.SyncLogService != nil {
		syncLogCutoffTime := time.Now().Add(-t.syncLogRetentionDuration).UnixMilli()
		if err := t.app.SyncLogService.CleanupByTime(ctx, syncLogCutoffTime); err != nil {
			errs = append(errs, err)
			t.logger.Error("cleanup failed",
				zap.String("task", t.Name()),
				zap.String("service", "SyncLogService"),
				zap.Error(err))
		} else {
			t.logger.Info("cleanup success",
				zap.String("task", t.Name()),
				zap.String("service", "SyncLogService"))
		}
	}

	// 3. 清理重复记录 (按 Path)
	if t.app.NoteService != nil {
		if err := t.app.NoteService.CleanDuplicateNotesAll(ctx); err != nil {
			errs = append(errs, err)
			t.logger.Error("cleanup duplicate failed",
				zap.String("task", t.Name()),
				zap.String("service", "NoteService"),
				zap.Error(err))
		} else {
			t.logger.Info("cleanup duplicate success",
				zap.String("task", t.Name()),
				zap.String("service", "NoteService"))
		}
	}

	if t.app.FileService != nil {
		if err := t.app.FileService.CleanDuplicateFilesAll(ctx); err != nil {
			errs = append(errs, err)
			t.logger.Error("cleanup duplicate failed",
				zap.String("task", t.Name()),
				zap.String("service", "FileService"),
				zap.Error(err))
		} else {
			t.logger.Info("cleanup duplicate success",
				zap.String("task", t.Name()),
				zap.String("service", "FileService"))
		}
	}

	// 4. 清理过期 Token
	if t.app.Services != nil && t.app.Services.TokenService != nil {
		var uids []int64
		var uidErr error
		if t.app.UserService != nil {
			uids, uidErr = t.app.UserService.GetAllUIDs(ctx)
		} else if t.app.Repositories != nil && t.app.UserRepo != nil {
			uids, uidErr = t.app.UserRepo.GetAllUIDs(ctx)
		}
		if uidErr != nil {
			errs = append(errs, uidErr)
			t.logger.Error("cleanup expired tokens failed: get user UIDs",
				zap.String("task", t.Name()),
				zap.Error(uidErr))
		} else {
			for _, uid := range uids {
				if err := t.app.Services.TokenService.CleanExpired(ctx, uid, 0); err != nil {
					errs = append(errs, err)
					t.logger.Error("cleanup expired tokens failed",
						zap.String("task", t.Name()),
						zap.Int64("uid", uid),
						zap.Error(err))
				}
				if t.receiptRetentionDuration > 0 && t.app.Infra != nil && t.app.Dao != nil {
					receiptCutoff := time.Now().Add(-t.receiptRetentionDuration).UnixMilli()
					if _, err := t.app.Dao.PruneExpiredReceipts(ctx, uid, receiptCutoff); err != nil {
						errs = append(errs, err)
						t.logger.Error("cleanup expired operation receipts failed",
							zap.String("task", t.Name()),
							zap.Int64("uid", uid),
							zap.Error(err))
					}
				}
			}
		}
	}

	// 5. 清理闲置数据库连接 (保持 1 小时闲置)
	if t.app.Infra != nil && t.app.Dao != nil {
		t.app.Dao.CleanupConnections(time.Hour)
	}

	if len(errs) > 0 {
		return errs[0] // 返回第一个错误
	}

	return nil
}

// NewDbCleanTask 创建清理任务
// 始终注册 DbCleanTask，即使 SoftDeleteRetentionTime 为空或 "0"（此时仅跳过软删物理清理），
// 以确保 SyncLog 清理、重复记录去重、过期 Token 清理与闲置数据库连接回收始终正常运行。
func NewDbCleanTask(appContainer *app.App) (Task, error) {
	var duration time.Duration
	retentionTimeStr := appContainer.Config().App.SoftDeleteRetentionTime
	if retentionTimeStr != "" && retentionTimeStr != "0" {
		parsed, err := util.ParseDuration(retentionTimeStr)
		if err != nil {
			appContainer.Logger().Warn("invalid soft-delete-retention-time, disabling soft-delete physical cleanup",
				zap.String("value", retentionTimeStr),
				zap.Error(err))
		} else if parsed > 0 {
			duration = parsed
		}
	}

	// 解析同步日志保留时间
	var syncLogDuration time.Duration
	syncLogRetentionTimeStr := appContainer.Config().App.SyncLogRetentionTime
	if syncLogRetentionTimeStr == "" {
		syncLogDuration = 30 * 24 * time.Hour // Default 30d
	} else if syncLogRetentionTimeStr != "0" {
		parsed, err := util.ParseDuration(syncLogRetentionTimeStr)
		if err != nil {
			syncLogDuration = 30 * 24 * time.Hour // Fallback
		} else if parsed > 0 {
			syncLogDuration = parsed
		}
	}

	// 与 NoteHistoryService 一致：默认保留 100 个版本，显式配置 0 表示无限保留。
	historyKeepVersions := 100
	if hv := appContainer.Config().App.HistoryKeepVersions; hv != nil && *hv >= 0 {
		historyKeepVersions = *hv
	}

	var receiptDuration time.Duration
	receiptRetentionStr := appContainer.Config().Server.OperationReceiptRetentionTime
	if receiptRetentionStr == "" {
		receiptDuration = 30 * 24 * time.Hour // Default 30d
	} else if receiptRetentionStr != "0" {
		if parsed, err := util.ParseDuration(receiptRetentionStr); err == nil && parsed > 0 {
			receiptDuration = parsed
		} else {
			receiptDuration = 30 * 24 * time.Hour
		}
	}

	return &DbCleanTask{
		app:                      appContainer,
		logger:                   appContainer.Logger(),
		retentionDuration:        duration,
		syncLogRetentionDuration: syncLogDuration,
		receiptRetentionDuration: receiptDuration,
		historyKeepVersions:      historyKeepVersions,
	}, nil
}

// init 自动注册清理任务
func init() {
	RegisterWithApp(func(appContainer *app.App) (Task, error) {
		return NewDbCleanTask(appContainer)
	})
}
