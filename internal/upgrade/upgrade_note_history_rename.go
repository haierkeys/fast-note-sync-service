package upgrade

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"go.uber.org/zap"
	"gorm.io/gorm"
)

// NoteHistoryRenameMigrate 重命名 user_note_history 数据库文件
// Rename user_note_history database files
type NoteHistoryRenameMigrate struct{}

// Version 返回版本号
func (m *NoteHistoryRenameMigrate) Version() string {
	return "1.6.4"
}

// Description 返回描述
func (m *NoteHistoryRenameMigrate) Description() string {
	return "Rename user_note_history[UID] to user_note_history_[UID] in database filenames"
}

// PreAutoMigrate marks this migration to run before AutoMigrate opens/creates user DB files.
// PreAutoMigrate 标记该文件级迁移必须在 AutoMigrate 打开或创建用户库之前执行。
func (m *NoteHistoryRenameMigrate) PreAutoMigrate() bool {
	return true
}

// Up 执行升级
func (m *NoteHistoryRenameMigrate) Up(db *gorm.DB, ctx context.Context, mc *MigrationContext) error {
	logger := mc.Logger

	if mc.DatabaseType != "sqlite" {
		logger.Info("NoteHistoryRenameMigrate: Not using SQLite, skipping file rename")
		return nil
	}

	dbPath := mc.DatabasePath
	dbDir := filepath.Dir(dbPath)
	ext := filepath.Ext(dbPath)
	baseName := strings.TrimSuffix(filepath.Base(dbPath), ext)

	files, err := os.ReadDir(dbDir)
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		logger.Error("NoteHistoryRenameMigrate: Failed to read database directory", zap.Error(err))
		return err
	}

	// Only migrate a database together with its own WAL/SHM. A pre-existing
	// target (including a sidecar) must never receive another database's WAL.
	re := regexp.MustCompile(fmt.Sprintf(`^%s_user_note_history(\d+)%s$`, regexp.QuoteMeta(baseName), regexp.QuoteMeta(ext)))
	for _, file := range files {
		match := re.FindStringSubmatch(file.Name())
		if match == nil || !file.Type().IsRegular() {
			continue
		}
		oldPath := filepath.Join(dbDir, file.Name())
		newPath := filepath.Join(dbDir, fmt.Sprintf("%s_user_note_history_%s%s", baseName, match[1], ext))
		var suffixes []string
		collision := false
		for _, suffix := range []string{"-wal", "-shm", ""} {
			if _, err := os.Lstat(newPath + suffix); err == nil {
				collision = true
				break
			} else if !os.IsNotExist(err) {
				return err
			}
			if info, err := os.Lstat(oldPath + suffix); err == nil {
				if !info.Mode().IsRegular() {
					return fmt.Errorf("unexpected history file type: %s", oldPath+suffix)
				}
				suffixes = append(suffixes, suffix)
			} else if !os.IsNotExist(err) {
				return err
			}
		}
		if collision {
			logger.Warn("Existing history database or sidecar, leaving source group untouched", zap.String("path", newPath))
			continue
		}
		for i, suffix := range suffixes {
			if err := os.Rename(oldPath+suffix, newPath+suffix); err != nil {
				for j := i - 1; j >= 0; j-- {
					if rollback := os.Rename(newPath+suffixes[j], oldPath+suffixes[j]); rollback != nil {
						return fmt.Errorf("history rename failed (%v), rollback failed: %w", err, rollback)
					}
				}
				return fmt.Errorf("rename history database: %w", err)
			}
		}
	}
	return nil
}
