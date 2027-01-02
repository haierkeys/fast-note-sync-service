package dao

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/haierkeys/fast-note-sync-service/internal/model"
	"github.com/stretchr/testify/require"
	"gorm.io/driver/sqlite"
	"gorm.io/gorm"
)

// Construct the two on-disk crash windows without running normal defer
// cleanup, then reopen each physical tenant DB independently.
func TestRecoverResourcesOnOpen(t *testing.T) {
	d, _, cleanup := setupCoreDaoTestEnv(t)
	defer cleanup()
	op := strings.Repeat("a", 64)
	note, setting, file := d.GetNoteFolderPath(1, 1), d.GetSettingFolderPath(1, 1), d.GetFileFolderPath(1, 1)
	for _, key := range []string{"user_1", "user_setting_1", "user_file_1"} {
		db := d.ResolveDB(key)
		require.NoError(t, db.AutoMigrate(&model.OperationReceipt{}))
		w := resourceWrite{recovery: &resourceRecovery{root: recoveryRoot(key), op: op}}
		switch key {
		case "user_1":
			require.NoError(t, d.SaveContentToFile(note, "content.txt", "old"))
			require.NoError(t, w.saveText(d, note, "new"))
			later := resourceWrite{recovery: &resourceRecovery{root: recoveryRoot(key), op: strings.Repeat("b", 64)}}
			require.ErrorContains(t, later.saveText(d, note, "later"), "unresolved resource marker")
		case "user_setting_1":
			require.NoError(t, w.saveText(d, setting, "new"))
			require.NoError(t, db.Create(&model.OperationReceipt{OperationKey: op, Kind: "setting", ResourceID: 1}).Error)
		case "user_file_1":
			require.NoError(t, os.WriteFile("source", []byte("new"), 0600))
			require.NoError(t, w.installAttachment("source", filepath.Join(file, "file.dat")))
		}
	}
	require.NoError(t, d.CloseUserDBs())
	require.NotNil(t, d.ResolveDB("user_1"))
	check := func(folder, want string) {
		got, ok, err := d.LoadContentFromFile(folder, "content.txt")
		require.NoError(t, err)
		require.True(t, ok)
		require.Equal(t, want, got)
	}
	check(note, "old")
	require.FileExists(t, filepath.Join(file, "file.dat"))
	require.NotNil(t, d.ResolveDB("user_setting_1"))
	check(setting, "new")
	require.NotNil(t, d.ResolveDB("user_file_1"))
	require.NoFileExists(t, filepath.Join(file, "file.dat"))
	for _, key := range []string{"user_1", "user_setting_1", "user_file_1"} {
		entries, err := os.ReadDir(recoveryRoot(key))
		require.NoError(t, err)
		require.Empty(t, entries)
	}
}

func TestRecoverResourceRollbackAndIsolation(t *testing.T) {
	d, _, cleanup := setupCoreDaoTestEnv(t)
	defer cleanup()
	key, op := "user_1", strings.Repeat("b", 64)
	db := d.ResolveDB(key)
	require.NoError(t, db.AutoMigrate(&model.OperationReceipt{}))
	note := d.GetNoteFolderPath(1, 1)
	require.NoError(t, d.SaveContentToFile(note, "content.txt", "old"))
	abort := errors.New("abort")
	err := d.writeRecoverableResource(db, key, op, func(tx *gorm.DB, w *resourceWrite) error {
		if err := w.saveText(d, note, "changed"); err != nil {
			return err
		}
		return abort
	})
	require.ErrorIs(t, err, abort)
	got, _, err := d.LoadContentFromFile(note, "content.txt")
	require.NoError(t, err)
	require.Equal(t, "old", got)
	bad := filepath.Join(recoveryRoot(key), "invalid")
	require.NoError(t, os.WriteFile(bad, nil, 0600))
	require.NoError(t, d.CloseUserDBs())
	require.Nil(t, d.ResolveDB(key))
	require.NotNil(t, d.ResolveDB("user_2"))
	require.FileExists(t, bad)
}

// Terminate a child after both the replacement and the uncommitted receipt.
// No transaction or filesystem cleanup defer runs in that process.
func TestRecoverResourceProcessExit(t *testing.T) {
	const child = "FNS_TEST_EXIT_DURING_COMMIT"
	const key = "user_1"
	if os.Getenv(child) == "1" {
		db, err := gorm.Open(sqlite.Open(filepath.Join("storage", "database", "db_user_1.sqlite3")), &gorm.Config{})
		require.NoError(t, err)
		d := &Dao{}
		receipt := model.OperationReceipt{OperationKey: strings.Repeat("c", 64), Kind: "note", ResourceID: 1}
		err = d.writeRecoverableResource(db, key, receipt.OperationKey, func(tx *gorm.DB, w *resourceWrite) error {
			if err := tx.Create(&receipt).Error; err != nil {
				return err
			}
			if err := w.saveText(d, d.GetNoteFolderPath(1, 1), "uncommitted"); err != nil {
				return err
			}
			os.Exit(77)
			return nil
		})
		t.Fatalf("expected injected exit: %v", err)
	}
	d, _, cleanup := setupCoreDaoTestEnv(t)
	defer cleanup()
	require.NoError(t, d.ResolveDB(key).AutoMigrate(&model.OperationReceipt{}))
	folder := d.GetNoteFolderPath(1, 1)
	require.NoError(t, d.SaveContentToFile(folder, "content.txt", "stable"))
	require.NoError(t, d.CloseUserDBs())
	binary, err := os.Executable()
	require.NoError(t, err)
	cmd := exec.CommandContext(t.Context(), binary, "-test.run=^TestRecoverResourceProcessExit$")
	cmd.Env = append(os.Environ(), child+"=1")
	output, err := cmd.CombinedOutput()
	var exited *exec.ExitError
	require.ErrorAs(t, err, &exited)
	require.Equal(t, 77, exited.ExitCode(), string(output))
	got, _, err := d.LoadContentFromFile(folder, "content.txt")
	require.NoError(t, err)
	require.Equal(t, "uncommitted", got)
	db := d.ResolveDB(key)
	require.NotNil(t, db)
	var count int64
	require.NoError(t, db.Model(&model.OperationReceipt{}).Count(&count).Error)
	require.Zero(t, count)
	got, _, err = d.LoadContentFromFile(folder, "content.txt")
	require.NoError(t, err)
	require.Equal(t, "stable", got)
}
