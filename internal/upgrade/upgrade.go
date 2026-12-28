package upgrade

import (
	"context"
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/haierkeys/fast-note-sync-service/internal/config"
	"github.com/haierkeys/fast-note-sync-service/internal/dao"

	"go.uber.org/zap"
	"golang.org/x/mod/semver"
	"gorm.io/gorm"
)

// SchemaVersion 数据库版本记录表
type SchemaVersion struct {
	ID          int       `gorm:"primaryKey;autoIncrement" json:"id"`
	Version     string    `gorm:"not null;uniqueIndex;type:varchar(64)" json:"version"`
	Description string    `gorm:"type:text" json:"description"`
	AppliedAt   time.Time `gorm:"not null" json:"applied_at"`
}

// TableName 指定表名
func (SchemaVersion) TableName() string {
	return "schema_version"
}

// Migration 定义升级接口
type Migration interface {
	Version() string
	Description() string
	Up(db *gorm.DB, ctx context.Context, mc *MigrationContext) error
}

// MigrationContext 迁移上下文，包含迁移脚本需要的依赖
type MigrationContext struct {
	Logger       *zap.Logger
	DatabasePath string   // 数据库文件路径（用于 SQLite）
	DatabaseType string   // 数据库类型
	Dao          *dao.Dao // Dao 实例，用于处理租户/用户库
}

// MigrationManager 升级管理器
type MigrationManager struct {
	db         *gorm.DB
	logger     *zap.Logger
	version    string                 // 当前运行版本
	config     *config.DatabaseConfig // 主数据库配置
	userConfig *config.DatabaseConfig // 用户数据库配置
	migrations []Migration
}

// NewMigrationManager 创建升级管理器
// db: 数据库连接（必须）
// logger: 日志器（必须）
// version: 当前运行版本（必须）
// dbPath: 数据库文件路径（SQLite 需要）
// dbType: 数据库类型
func NewMigrationManager(db *gorm.DB, logger *zap.Logger, version string, cfg, userCfg *config.DatabaseConfig) *MigrationManager {
	return &MigrationManager{
		db:         db,
		logger:     logger,
		version:    version,
		config:     cfg,
		userConfig: userCfg,
		migrations: []Migration{
			&NoteHistoryRenameMigrate{},
			&UserEmailLowercaseMigrate{},
			&BackupRetentionDefaultMigrate{},
			&NoteTagIndexRebuildMigrate{},
		},
	}
}

// PreAutoMigrateMigration is an optional interface implemented by file-level migrations
// that must run before AutoMigrate opens or creates tenant database files.
// PreAutoMigrateMigration 是文件级迁移可选实现的接口，用于在 AutoMigrate 打开/创建租户库之前执行。
type PreAutoMigrateMigration interface {
	PreAutoMigrate() bool
}

func isPreAutoMigrate(mig Migration) bool {
	if pre, ok := mig.(PreAutoMigrateMigration); ok {
		return pre.PreAutoMigrate()
	}
	return false
}

// Run 执行升级
func (m *MigrationManager) Run(ctx context.Context) error {
	m.logger.Info("Migration started")

	// 初始化临时 Dao，并在退出时关闭由其打开的所有租户库连接防止 FD 泄漏。
	// 注意：m.db 归调用方（如主服务）所有，退出前剥离 d.Db 以避免关闭调用方主库连接。
	d := dao.New(m.db, ctx,
		dao.WithConfig(m.config),
		dao.WithUserDatabaseConfig(m.userConfig),
		dao.WithLogger(m.logger),
	)
	defer func() {
		d.Db = nil
		if closeErr := d.CloseAll(); closeErr != nil {
			m.logger.Warn("failed to close temporary upgrade dao connections", zap.Error(closeErr))
		}
	}()

	// 确保 schema_version 表存在（仅操作主库，不打开任何租户库文件）
	if err := m.db.AutoMigrate(&SchemaVersion{}); err != nil {
		return fmt.Errorf("failed to create schema_version table: %w", err)
	}

	// 获取已应用的数据库版本
	appliedVersions, err := m.getAppliedVersions()
	if err != nil {
		return fmt.Errorf("failed to get applied versions: %w", err)
	}

	lastVersion := m.getReferenceVersion()
	// 确保 reference version 有 "v" 前缀用于比较 (semver 库需要)
	if !strings.HasPrefix(lastVersion, "v") {
		lastVersion = "v" + lastVersion
	}

	if !semver.IsValid(lastVersion) {
		m.logger.Warn("reference version (from config/lastVersion) is not a valid semver, using v0.8.10", zap.String("lastVersion", lastVersion))
		lastVersion = "v0.8.1"
	}

	m.logger.Info("LastVersion", zap.String("lastVersion", lastVersion))

	runningVersion := m.version
	if !strings.HasPrefix(runningVersion, "v") {
		runningVersion = "v" + runningVersion
	}
	needsUpgrade := semver.Compare(runningVersion, lastVersion) > 0

	// Helper to execute a single migration if eligible
	applyMigration := func(migration Migration) (bool, error) {
		scriptVersion := migration.Version()

		currentScriptVersion := scriptVersion
		if !strings.HasPrefix(currentScriptVersion, "v") {
			currentScriptVersion = "v" + currentScriptVersion
		}

		// 比较版本: 如果 migration.Version <= lastVersion, 则跳过
		if semver.IsValid(lastVersion) && semver.IsValid(currentScriptVersion) {
			if semver.Compare(currentScriptVersion, lastVersion) <= 0 {
				m.logger.Info("skip migration <= lastVersion",
					zap.String("scriptVersion", scriptVersion),
					zap.String("lastVersion", lastVersion))
				return false, nil
			}
		}

		// 检查是否已应用
		if appliedVersions[scriptVersion] {
			return false, nil
		}

		m.logger.Info("applying migration",
			zap.String("scriptVersion", migration.Version()),
			zap.String("desc", migration.Description()))

		dbPath := ""
		dbType := ""
		effectiveCfg := m.config
		if m.userConfig != nil && m.userConfig.Type != "" {
			effectiveCfg = m.userConfig
		}
		if effectiveCfg != nil {
			dbPath = effectiveCfg.Path
			dbType = effectiveCfg.Type
		}

		// 在事务中执行升级
		if err := m.db.Transaction(func(tx *gorm.DB) error {
			mc := &MigrationContext{
				Logger:       m.logger,
				DatabasePath: dbPath,
				DatabaseType: dbType,
				Dao:          d,
			}
			if err := migration.Up(tx, ctx, mc); err != nil {
				return fmt.Errorf("migration failed: %w", err)
			}

			record := &SchemaVersion{
				Version:     migration.Version(),
				Description: migration.Description(),
				AppliedAt:   time.Now(),
			}
			if err := tx.Create(record).Error; err != nil {
				return fmt.Errorf("failed to record version: %w", err)
			}

			return nil
		}); err != nil {
			return false, fmt.Errorf("failed to apply migration %s: %w", migration.Version(), err)
		}

		appliedVersions[scriptVersion] = true
		m.logger.Info("migration applied successfully", zap.String("scriptVersion", migration.Version()))
		return true, nil
	}

	executed := 0

	// 1. 先执行文件级重命名等 PreAutoMigrate 迁移，避免 AutoMigrate 提前创建或打开目标文件导致冲突/覆盖
	if needsUpgrade {
		for _, migration := range m.migrations {
			if !isPreAutoMigrate(migration) {
				continue
			}
			ran, err := applyMigration(migration)
			if err != nil {
				return err
			}
			if ran {
				executed++
			}
		}
	}

	// 2. 执行全库 AutoMigrate（等价于 ExposeAutoMigrate，复用同一个临时 Dao 以便统一释放连接）
	if err := m.autoMigrateAll(d); err != nil {
		return fmt.Errorf("autoMigrateAll: %w", err)
	}

	// 如果 runningVersion <= lastVersion，则跳过其余版本化迁移
	if !needsUpgrade {
		m.logger.Info("skipping upgrade", zap.String("runningVersion", runningVersion), zap.String("lastVersion", lastVersion))
		return nil
	}

	// 3. 执行所有其余数据库级迁移
	for _, migration := range m.migrations {
		if isPreAutoMigrate(migration) {
			continue
		}
		ran, err := applyMigration(migration)
		if err != nil {
			return err
		}
		if ran {
			executed++
		}
	}

	if executed == 0 {
		m.logger.Info("database is already up to date")
	} else {
		m.logger.Info("upgrade completed", zap.Int("migrations_applied", executed))
	}

	// 无论是否执行了升级，最后将当前 version 写入 config/lastVersion
	// 作为下一次运行的基准
	if err := m.saveReferenceVersion(m.version); err != nil {
		m.logger.Error("save lastVersion failed", zap.Error(err))
		// 记录错误但不阻断启动
	} else {
		m.logger.Info("save lastVersion success", zap.String("ver", m.version))
	}

	return nil
}

// autoMigrateAll performs AutoMigrate for the main User table and all user tenant databases
// using the shared temporary Dao so all opened connections are properly closed on exit.
func (m *MigrationManager) autoMigrateAll(d *dao.Dao) error {
	if err := d.AutoMigrate(0, "User"); err != nil {
		return err
	}
	uids, err := d.GetAllUserUIDs()
	if err != nil {
		return err
	}
	for _, uid := range uids {
		if err := d.AutoMigrate(uid, ""); err != nil {
			return err
		}
	}
	return nil
}

// getAppliedVersions 获取已应用的数据库版本
func (m *MigrationManager) getAppliedVersions() (map[string]bool, error) {
	var versions []SchemaVersion
	err := m.db.Find(&versions).Error
	if err != nil {
		return nil, err
	}

	applied := make(map[string]bool)
	for _, v := range versions {
		applied[v.Version] = true
		// Hack to support legacy integer version '1' mapping to '0.0.1' or protecting against re-run
		if v.Version == "1" {
			applied["0.0.1"] = true
		}
	}
	return applied, nil
}

// getReferenceVersion 获取参考版本号
// 从 config/lastVersion 读取，如果文件不存在或为空则返回 v0.0.0
func (m *MigrationManager) getReferenceVersion() string {
	content, err := os.ReadFile("config/lastVersion")
	if err != nil {
		if !os.IsNotExist(err) {
			m.logger.Warn("read config/lastVersion failed", zap.Error(err))
		} else {
			m.logger.Info("config/lastVersion not found, default v0.8.10")
		}
		return "v0.8.1"
	}

	ver := strings.TrimSpace(string(content))

	if ver == "" {
		m.logger.Info("config/lastVersion empty, default v0.8.10")
		return "v0.8.1"
	}
	return ver
}

// saveReferenceVersion 保存当前版本号到 config/lastVersion
func (m *MigrationManager) saveReferenceVersion(version string) error {
	return os.WriteFile("config/lastVersion", []byte(version), 0644)
}

// Execute 执行升级(便捷方法)
// db: 数据库连接
// logger: 日志器
// version: 当前运行版本
// dbPath: 数据库文件路径
// dbType: 数据库类型
func Execute(db *gorm.DB, logger *zap.Logger, version string, cfg, userCfg *config.DatabaseConfig) error {
	if db == nil {
		return fmt.Errorf("database not initialized")
	}
	if logger == nil {
		return fmt.Errorf("logger not initialized")
	}

	manager := NewMigrationManager(db, logger, version, cfg, userCfg)
	return manager.Run(context.Background())
}
