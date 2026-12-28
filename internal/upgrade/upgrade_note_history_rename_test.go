package upgrade

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/haierkeys/fast-note-sync-service/internal/config"
	"github.com/haierkeys/fast-note-sync-service/internal/model"
	"github.com/haierkeys/fast-note-sync-service/pkg/util"
	"go.uber.org/zap"
	"gorm.io/driver/sqlite"
	"gorm.io/gorm"
)

func TestNoteHistoryRenameMigrate_Up(t *testing.T) {
	// 1. Setup environment
	dbDir := t.TempDir()

	// Create several files to test matching logic
	oldFile1 := filepath.Join(dbDir, "db_user_note_history1.sqlite3")
	oldFile2 := filepath.Join(dbDir, "db_user_note_history123.sqlite3")
	otherFile := filepath.Join(dbDir, "db_user_note_history_already_has_underscore.sqlite3")
	unrelatedFile := filepath.Join(dbDir, "db.sqlite3")
	unrelatedUserFile := filepath.Join(dbDir, "db_user_1.sqlite3")

	_ = os.WriteFile(oldFile1, []byte("dummy1"), 0644)
	_ = os.WriteFile(oldFile2, []byte("dummy2"), 0644)
	_ = os.WriteFile(otherFile, []byte("dummy3"), 0644)
	_ = os.WriteFile(unrelatedFile, []byte("dummy4"), 0644)
	_ = os.WriteFile(unrelatedUserFile, []byte("dummy5"), 0644)

	// 2. Create MigrationContext
	logger, _ := zap.NewDevelopment()
	mc := &MigrationContext{
		Logger:       logger,
		DatabasePath: filepath.Join(dbDir, "db.sqlite3"),
		DatabaseType: "sqlite",
	}

	// 3. Run migration logic
	migrate := &NoteHistoryRenameMigrate{}
	err := migrate.Up(nil, context.Background(), mc)
	if err != nil {
		t.Fatalf("Migration failed: %v", err)
	}

	// 4. Verify results
	tests := []struct {
		path   string
		exists bool
	}{
		{filepath.Join(dbDir, "db_user_note_history_1.sqlite3"), true},
		{filepath.Join(dbDir, "db_user_note_history_123.sqlite3"), true},
		{filepath.Join(dbDir, "db_user_note_history1.sqlite3"), false},
		{filepath.Join(dbDir, "db_user_note_history123.sqlite3"), false},
		{otherFile, true},
		{unrelatedFile, true},
		{unrelatedUserFile, true},
	}

	for _, tt := range tests {
		_, err := os.Stat(tt.path)
		exists := !os.IsNotExist(err)
		if exists != tt.exists {
			t.Errorf("File %s exists=%v, want %v", tt.path, exists, tt.exists)
		}
	}
}

// TestNoteHistoryRenameMigrate_PreservesWALAndSHMAndSkipsExisting verifies that:
//  1. .sqlite3, .sqlite3-wal, and .sqlite3-shm are each renamed preserving their suffix
//     so WAL/SHM files never overwrite and destroy the main .sqlite3 database file.
//  2. Unrelated suffixes (e.g. .sqlite3.bak) are untouched.
//  3. If the target filename already exists, rename is skipped to prevent overwrite.
func TestNoteHistoryRenameMigrate_PreservesWALAndSHMAndSkipsExisting(t *testing.T) {
	dbDir := t.TempDir()

	mainOld := filepath.Join(dbDir, "db_user_note_history7.sqlite3")
	walOld := filepath.Join(dbDir, "db_user_note_history7.sqlite3-wal")
	shmOld := filepath.Join(dbDir, "db_user_note_history7.sqlite3-shm")
	bakFile := filepath.Join(dbDir, "db_user_note_history7.sqlite3.bak")

	// Existing target collision case for uid 8
	dupOld := filepath.Join(dbDir, "db_user_note_history8.sqlite3")
	dupTarget := filepath.Join(dbDir, "db_user_note_history_8.sqlite3")

	for path, content := range map[string]string{
		mainOld:         "MAIN_SQLITE_DATA",
		walOld:          "WAL_JOURNAL_DATA",
		shmOld:          "SHM_INDEX_DATA",
		bakFile:         "BACKUP_DATA",
		dupOld:          "OLD_DUPLICATE_DATA",
		dupOld + "-wal": "DUPLICATE_WAL",
		dupTarget:       "EXISTING_TARGET_DATA",
	} {
		if err := os.WriteFile(path, []byte(content), 0644); err != nil {
			t.Fatalf("write %s: %v", path, err)
		}
	}

	mc := &MigrationContext{
		Logger:       zap.NewNop(),
		DatabasePath: filepath.Join(dbDir, "db.sqlite3"),
		DatabaseType: "sqlite",
	}

	migrate := &NoteHistoryRenameMigrate{}
	if err := migrate.Up(nil, context.Background(), mc); err != nil {
		t.Fatalf("Migration failed: %v", err)
	}

	expectContent := func(path, want string) {
		t.Helper()
		b, err := os.ReadFile(path)
		if err != nil {
			t.Fatalf("expected file %s to exist, err=%v", path, err)
		}
		if string(b) != want {
			t.Errorf("file %s content=%q, want %q", path, string(b), want)
		}
	}

	// Main, WAL, and SHM all renamed independently with contents intact
	expectContent(filepath.Join(dbDir, "db_user_note_history_7.sqlite3"), "MAIN_SQLITE_DATA")
	expectContent(filepath.Join(dbDir, "db_user_note_history_7.sqlite3-wal"), "WAL_JOURNAL_DATA")
	expectContent(filepath.Join(dbDir, "db_user_note_history_7.sqlite3-shm"), "SHM_INDEX_DATA")

	// Old files should no longer exist
	for _, old := range []string{mainOld, walOld, shmOld} {
		if _, err := os.Stat(old); !os.IsNotExist(err) {
			t.Errorf("expected old file %s to be moved away", old)
		}
	}

	// Non-wal/shm extra suffix must remain untouched
	expectContent(bakFile, "BACKUP_DATA")

	// Existing target must NOT be overwritten
	expectContent(dupTarget, "EXISTING_TARGET_DATA")
	expectContent(dupOld, "OLD_DUPLICATE_DATA")
	expectContent(dupOld+"-wal", "DUPLICATE_WAL")
	if _, err := os.Stat(dupTarget + "-wal"); !os.IsNotExist(err) {
		t.Fatal("WAL must not be moved to an unrelated target")
	}
}

// TestMigrationManager_Run_RenamesBeforeAutoMigrateAndKeepsMainDBOpen verifies that:
// 1. NoteHistoryRenameMigrate executes BEFORE AutoMigrate creates new empty history DB files.
// 2. Temporary Dao closes tenant handles without closing the caller's live main DB.
func TestMigrationManager_Run_RenamesBeforeAutoMigrateAndKeepsMainDBOpen(t *testing.T) {
	tempDir := t.TempDir()
	origWd, err := os.Getwd()
	if err != nil {
		t.Fatalf("getwd: %v", err)
	}
	if err := os.Chdir(tempDir); err != nil {
		t.Fatalf("chdir: %v", err)
	}
	defer func() { _ = os.Chdir(origWd) }()

	if err := os.MkdirAll(filepath.Join("storage", "database"), 0755); err != nil {
		t.Fatalf("mkdir database: %v", err)
	}
	if err := os.MkdirAll("config", 0755); err != nil {
		t.Fatalf("mkdir config: %v", err)
	}
	// Simulate upgrading from v1.0.0 -> v3.6.0
	if err := os.WriteFile(filepath.Join("config", "lastVersion"), []byte("1.0.0"), 0644); err != nil {
		t.Fatalf("write lastVersion: %v", err)
	}

	dbPath := filepath.Join("storage", "database", "db.sqlite3")
	mainDB, err := gorm.Open(sqlite.Open(dbPath), &gorm.Config{})
	if err != nil {
		t.Fatalf("open main db: %v", err)
	}
	defer func() {
		if sqlDB, err := mainDB.DB(); err == nil {
			_ = sqlDB.Close()
		}
	}()

	// Seed a user (uid=1) so AutoMigrate will iterate uid=1
	if err := model.AutoMigrate(mainDB, "User"); err != nil {
		t.Fatalf("automigrate user: %v", err)
	}
	if err := mainDB.Create(&model.User{UID: 1, Email: "Legacy@Example.COM", Username: "u1"}).Error; err != nil {
		t.Fatalf("create user: %v", err)
	}

	// Create a real legacy SQLite note history database at the old filename with a real row
	legacyHistPath := filepath.Join("storage", "database", "db_user_note_history1.sqlite3")
	legacyDB, err := gorm.Open(sqlite.Open(legacyHistPath), &gorm.Config{})
	if err != nil {
		t.Fatalf("open legacy history db: %v", err)
	}
	if err := model.AutoMigrate(legacyDB, "NoteHistory"); err != nil {
		t.Fatalf("automigrate legacy history: %v", err)
	}
	if err := legacyDB.Create(&model.NoteHistory{NoteID: 99, VaultID: 1, Path: "preserved.md", Version: 7}).Error; err != nil {
		t.Fatalf("seed legacy history row: %v", err)
	}
	if sqlDB, err := legacyDB.DB(); err == nil {
		_ = sqlDB.Close()
	}

	cfg := &config.DatabaseConfig{
		Type:             "sqlite",
		Path:             dbPath,
		EnableWriteQueue: util.Ptr(false),
	}

	mgr := NewMigrationManager(mainDB, zap.NewNop(), "3.6.0", cfg, cfg)
	if err := mgr.Run(context.Background()); err != nil {
		t.Fatalf("MigrationManager.Run failed: %v", err)
	}

	// Caller's mainDB must still be open and usable
	sqlMain, err := mainDB.DB()
	if err != nil {
		t.Fatalf("mainDB.DB: %v", err)
	}
	if err := sqlMain.Ping(); err != nil {
		t.Fatalf("caller's mainDB was unexpectedly closed: %v", err)
	}

	// Legacy history file must have been renamed BEFORE AutoMigrate and still contain the seeded row
	newHistPath := filepath.Join("storage", "database", "db_user_note_history_1.sqlite3")
	checkDB, err := gorm.Open(sqlite.Open(newHistPath), &gorm.Config{})
	if err != nil {
		t.Fatalf("open renamed history db: %v", err)
	}
	defer func() {
		if sqlDB, err := checkDB.DB(); err == nil {
			_ = sqlDB.Close()
		}
	}()
	var row model.NoteHistory
	if err := checkDB.Where("note_id = ?", 99).First(&row).Error; err != nil {
		t.Fatalf("expected migrated note_history row to survive AutoMigrate, err=%v", err)
	}
	if row.Path != "preserved.md" || row.Version != 7 {
		t.Errorf("unexpected row after migration: %+v", row)
	}
}
