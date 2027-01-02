package dao

import (
	"github.com/haierkeys/fast-note-sync-service/internal/config"
	"github.com/haierkeys/fast-note-sync-service/internal/domain"
	"github.com/haierkeys/fast-note-sync-service/pkg/util"

	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
	"go.uber.org/zap"
	"gorm.io/driver/sqlite"
	"gorm.io/gorm"
)

func setupCoreDaoTestEnv(t *testing.T) (*Dao, *gorm.DB, func()) {
	t.Helper()
	tempDir, err := os.MkdirTemp("", "fast-note-sync-dao-core-test-*")
	require.NoError(t, err)

	origWd, err := os.Getwd()
	require.NoError(t, err)
	require.NoError(t, os.Chdir(tempDir))
	require.NoError(t, os.MkdirAll(filepath.Join("storage", "database"), 0755))

	dbPath := filepath.Join("storage", "database", "db.sqlite3")
	mainDB, err := gorm.Open(sqlite.Open(dbPath), &gorm.Config{})
	require.NoError(t, err)

	dbCfg := &config.DatabaseConfig{
		Type:             "sqlite",
		Path:             dbPath,
		EnableWriteQueue: util.Ptr(false),
	}
	bleveDisabled := false
	daoInst := New(mainDB, context.Background(),
		WithConfig(dbCfg),
		WithUserDatabaseConfig(dbCfg),
		WithLogger(zap.NewNop()),
		WithBleveManager(NewBleveManager(&bleveDisabled, nil, zap.NewNop())),
	)

	cleanup := func() {
		_ = daoInst.CloseAll()
		_ = os.Chdir(origWd)
		_ = os.RemoveAll(tempDir)
	}
	return daoInst, mainDB, cleanup
}

func resourceTestNote() *domain.Note {
	return &domain.Note{VaultID: 10, Action: domain.NoteActionCreate, Path: "a.md", PathHash: "a", Content: "old", ContentHash: util.EncodeHash32("old"), Size: 3, Mtime: 2000, Ctime: 1000}
}
