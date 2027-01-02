package service_test

import (
	"context"
	"os"
	"testing"

	"github.com/haierkeys/fast-note-sync-service/internal/config"
	"github.com/haierkeys/fast-note-sync-service/internal/dao"
	"github.com/haierkeys/fast-note-sync-service/internal/domain"
	"github.com/haierkeys/fast-note-sync-service/internal/service"
	servicemocks "github.com/haierkeys/fast-note-sync-service/internal/service/mocks"
	"github.com/haierkeys/fast-note-sync-service/pkg/util"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
	"go.uber.org/zap"
	"gorm.io/driver/sqlite"
	"gorm.io/gorm"
)

func setupNoteWriteTest(t *testing.T) (service.NoteService, domain.NoteRepository, *gorm.DB) {
	t.Helper()
	t.Chdir(t.TempDir())
	require.NoError(t, os.MkdirAll("storage/database", 0755))
	ctx := context.Background()
	mainDB, err := gorm.Open(sqlite.Open("storage/database/db.sqlite3"), &gorm.Config{})
	require.NoError(t, err)
	cfg := &config.DatabaseConfig{Type: "sqlite", Path: "storage/database/db.sqlite3", EnableWriteQueue: util.Ptr(false)}
	enabled := false
	d := dao.New(mainDB, ctx, dao.WithConfig(cfg), dao.WithUserDatabaseConfig(cfg), dao.WithLogger(zap.NewNop()), dao.WithBleveManager(dao.NewBleveManager(&enabled, nil, zap.NewNop())))
	t.Cleanup(func() { _ = d.CloseAll() })
	r := dao.NewNoteRepository(d)
	_, err = r.Create(ctx, &domain.Note{VaultID: 1, Action: domain.NoteActionCreate, Path: "a.md", PathHash: "a", Content: "old", ContentHash: util.EncodeHash32("old"), Size: 3, Mtime: 1700000000000, Ctime: 1700000000000}, 1)
	require.NoError(t, err)
	v := new(servicemocks.MockVaultService)
	v.On("MustGetID", mock.Anything, int64(1), "v").Return(int64(1), nil)
	s := service.NewNoteService(nil, r, nil, nil, nil, nil, nil, v, nil, nil, nil, nil, nil)
	return s, r, d.ResolveDB("user_1")
}
