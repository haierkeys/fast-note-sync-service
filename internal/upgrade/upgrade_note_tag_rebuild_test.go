package upgrade

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/haierkeys/fast-note-sync-service/internal/config"
	"github.com/haierkeys/fast-note-sync-service/internal/dao"
	"github.com/haierkeys/fast-note-sync-service/internal/domain"
	"github.com/haierkeys/fast-note-sync-service/internal/model"
	"github.com/haierkeys/fast-note-sync-service/pkg/util"
	"github.com/stretchr/testify/require"
	"go.uber.org/zap"
	"gorm.io/driver/sqlite"
	"gorm.io/gorm"
)

// TestNoteTagIndexRebuildMigrate_Up checks that notes written before the tag index existed are
// indexed, whether their body is in a file or still in the database.
// TestNoteTagIndexRebuildMigrate_Up 验证标签索引出现之前写入的笔记会被回填，无论正文在文件中还是仍在数据库中。
func TestNoteTagIndexRebuildMigrate_Up(t *testing.T) {
	t.Chdir(t.TempDir())
	dbPath := filepath.Join("storage", "database", "db.sqlite3")
	require.NoError(t, os.MkdirAll(filepath.Dir(dbPath), 0755))

	db, err := gorm.Open(sqlite.Open(dbPath), &gorm.Config{})
	require.NoError(t, err)
	t.Cleanup(func() {
		if sqlDB, err := db.DB(); err == nil {
			_ = sqlDB.Close()
		}
	})

	ctx := context.Background()
	cfg := &config.DatabaseConfig{Type: "sqlite", Path: dbPath, EnableWriteQueue: util.Ptr(false)}
	d := dao.New(db, ctx,
		dao.WithConfig(cfg),
		dao.WithUserDatabaseConfig(cfg),
		dao.WithLogger(zap.NewNop()),
		dao.WithBleveManager(dao.NewBleveManager(util.Ptr(false), nil, nil)),
	)

	const uid = int64(1)
	require.NoError(t, model.AutoMigrate(db, "User"))
	require.NoError(t, db.Create(&model.User{UID: uid}).Error)
	require.NoError(t, d.AutoMigrate(uid, "Vault"))
	require.NoError(t, d.AutoMigrate(uid, "Note"))

	vault, err := dao.NewVaultRepository(d).Create(ctx, &domain.Vault{Name: "main"}, uid)
	require.NoError(t, err)
	noteRepo := dao.NewNoteRepository(d)
	_, err = noteRepo.Create(ctx, &domain.Note{VaultID: vault.ID, Path: "a.md", PathHash: "a", Content: "#file"}, uid)
	require.NoError(t, err)
	require.NoError(t, d.ResolveDB("user_1").Create(&model.Note{VaultID: vault.ID, Path: "b.md", PathHash: "b", Content: "#database"}).Error)

	mc := &MigrationContext{Logger: zap.NewNop(), Dao: d}
	require.NoError(t, (&NoteTagIndexRebuildMigrate{}).Up(db, ctx, mc))

	tags, err := dao.NewNoteTagRepository(d).ListByVault(ctx, vault.ID, uid, "", "", 0)
	require.NoError(t, err)
	require.Equal(t, []*domain.TagCount{{Tag: "database", Count: 1}, {Tag: "file", Count: 1}}, tags)
}
