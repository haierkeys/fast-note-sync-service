package service

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/haierkeys/fast-note-sync-service/internal/config"
	"github.com/haierkeys/fast-note-sync-service/internal/domain"
	domainmocks "github.com/haierkeys/fast-note-sync-service/internal/domain/mocks"
	"github.com/haierkeys/fast-note-sync-service/internal/dto"
	"github.com/haierkeys/fast-note-sync-service/pkg/storage"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
	"go.uber.org/zap"
)

type pendingBackupRepository struct {
	domain.BackupRepository
	configs  []*domain.BackupConfig
	finished chan int64
}

func (r *pendingBackupRepository) ListEnabledConfigs(context.Context) ([]*domain.BackupConfig, error) {
	return r.configs, nil
}
func (r *pendingBackupRepository) SaveConfig(_ context.Context, c *domain.BackupConfig, _ int64) (*domain.BackupConfig, error) {
	if c.LastStatus != domain.BackupStatusRunning {
		r.finished <- c.ID
	}
	return c, nil
}

func TestBackupService_PendingChangesReachEveryMirror(t *testing.T) {
	future := time.Now().Add(time.Hour)
	repo := &pendingBackupRepository{finished: make(chan int64, 2), configs: []*domain.BackupConfig{
		{ID: 1, UID: 7, Type: "full", IsEnabled: true, NextRunTime: future},
		{ID: 2, UID: 7, Type: "sync", IsEnabled: true, NextRunTime: future, StorageIds: "invalid"},
		{ID: 3, UID: 7, Type: "sync", IsEnabled: true, NextRunTime: future, StorageIds: "invalid"},
	}}
	svc := &backupService{backupRepo: repo, ctx: context.Background(), tempPath: t.TempDir(), logger: zap.NewNop(), runningTasks: make(map[int64]context.CancelFunc)}
	svc.pendingSyncs.Store(int64(7), true)
	require.NoError(t, svc.ExecuteTaskBackups(context.Background()))
	ids := make([]int64, 0, 2)
	for range 2 {
		select {
		case id := <-repo.finished:
			ids = append(ids, id)
		case <-time.After(time.Second):
			t.Fatal("pending changes did not trigger every mirror")
		}
	}
	svc.wg.Wait()
	require.ElementsMatch(t, []int64{2, 3}, ids)
	_, pending := svc.pendingSyncs.Load(int64(7))
	require.False(t, pending)
}

// A scheduled incremental backup must look for changes since its last run even when
// an earlier poll has already consumed the in-memory pending signal.
// 即使内存中的变更信号已被之前的轮询消费，定时增量备份也必须查询上次执行以来的变更。
func TestBackupService_ScheduledIncrementalFindsChangesWithoutPendingSignal(t *testing.T) {
	lastRun := time.Now().Add(-24 * time.Hour)
	for _, tc := range []struct {
		name       string
		notes      []*domain.Note
		wantStatus int
		wantFiles  int
	}{
		{
			name:       "changed note is archived",
			notes:      []*domain.Note{{ID: 1, Path: "changed.md", Content: "new", Mtime: lastRun.Add(time.Hour).UnixMilli()}},
			wantStatus: domain.BackupStatusSuccess,
			wantFiles:  1,
		},
		{name: "nothing changed", wantStatus: domain.BackupStatusNoUpdate},
	} {
		t.Run(tc.name, func(t *testing.T) {
			backupRepo := new(domainmocks.MockBackupRepository)
			vaultRepo := new(domainmocks.MockVaultRepository)
			svc := newBackupSvc(backupRepo, vaultRepo, &backupStorageStub{storages: map[int64]*dto.StorageDTO{
				1: {ID: 1, Type: storage.LOCAL, CustomPath: "arc", IsEnabled: true},
			}})
			saveDir := t.TempDir()
			svc.ctx = context.Background()
			svc.tempPath = t.TempDir()
			svc.storageConfig = &config.StorageConfig{LocalFS: config.StorageLocalFSConfig{IsEnabled: true, SavePath: saveDir}}

			cfg := &domain.BackupConfig{
				ID: 1, UID: 7, VaultID: 10, Type: "incremental", IsEnabled: true, StorageIds: "[1]", CronStrategy: "daily",
				LastRunTime: lastRun, NextRunTime: time.Now().Add(-time.Minute),
			}
			finished := make(chan struct{})
			backupRepo.On("ListEnabledConfigs", mock.Anything).Return([]*domain.BackupConfig{cfg}, nil)
			backupRepo.On("CreateHistory", mock.Anything, mock.Anything, int64(7)).Return(&domain.BackupHistory{ID: 1, UID: 7}, nil)
			backupRepo.On("SaveConfig", mock.Anything, mock.Anything, int64(7)).Run(func(args mock.Arguments) {
				if args.Get(1).(*domain.BackupConfig).LastStatus != domain.BackupStatusRunning {
					close(finished)
				}
			}).Return(cfg, nil)
			vaultRepo.On("GetByID", mock.Anything, int64(10), int64(7)).Return(&domain.Vault{ID: 10, Name: "notes"}, nil)
			svc.noteRepo.(*domainmocks.MockNoteRepository).
				On("ListByUpdatedTimestamp", mock.Anything, lastRun.UnixMilli(), int64(10), int64(7)).Return(tc.notes, nil)
			svc.fileRepo.(*domainmocks.MockFileRepository).
				On("ListByUpdatedTimestamp", mock.Anything, lastRun.UnixMilli(), int64(10), int64(7)).Return([]*domain.File{}, nil)

			require.NoError(t, svc.ExecuteTaskBackups(context.Background()))
			select {
			case <-finished:
			case <-time.After(5 * time.Second):
				t.Fatal("scheduled incremental backup did not finish")
			}
			svc.wg.Wait()

			require.Equal(t, tc.wantStatus, cfg.LastStatus, cfg.LastMessage)
			archives, err := filepath.Glob(filepath.Join(saveDir, "7", "10", "arc", "*.zip"))
			require.NoError(t, err)
			require.Len(t, archives, tc.wantFiles)
			for _, archive := range archives {
				info, err := os.Stat(archive)
				require.NoError(t, err)
				require.Positive(t, info.Size())
			}
		})
	}
}
