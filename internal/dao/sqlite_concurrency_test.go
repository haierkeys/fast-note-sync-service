package dao

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/haierkeys/fast-note-sync-service/internal/config"
	"github.com/haierkeys/fast-note-sync-service/internal/domain"
	"github.com/haierkeys/fast-note-sync-service/internal/model"
	"github.com/haierkeys/fast-note-sync-service/pkg/util"
	"github.com/haierkeys/fast-note-sync-service/pkg/writequeue"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/zap"
	"gorm.io/gorm"
)

func TestIsSQLiteBusyError(t *testing.T) {
	busyErrs := []error{
		errors.New("database is locked (5) (SQLITE_BUSY)"),
		errors.New("database is locked (517)"),
		errors.New("database is locked (261)"),
		errors.New("SQLITE_BUSY_SNAPSHOT"),
		errors.New("database table is locked (6) (SQLITE_LOCKED)"),
	}
	for _, err := range busyErrs {
		assert.True(t, IsSQLiteBusyError(err), "expected busy error for %q", err.Error())
	}

	nonBusyErrs := []error{
		nil,
		gorm.ErrRecordNotFound,
		domain.ErrOperationReused,
		&domain.PreconditionError{Cause: "modified", Kind: "note"},
		errors.New("UNIQUE constraint failed: note.id"),
	}
	for _, err := range nonBusyErrs {
		assert.False(t, IsSQLiteBusyError(err), "unexpected busy match for %v", err)
	}
}

func TestSQLiteWriteQueueKeyResolution(t *testing.T) {
	tempDir := t.TempDir()
	dbPath := filepath.Join(tempDir, "db.sqlite3")
	sharedDB, err := NewEngine(config.DatabaseConfig{Type: "sqlite", Path: dbPath}, zap.NewNop())
	require.NoError(t, err)
	defer func() {
		if sqlDB, err := sharedDB.DB(); err == nil {
			_ = sqlDB.Close()
		}
	}()

	// 1. Default multi-file SQLite gives independent queue keys per user/domain file.
	dIsolated := New(sharedDB, context.Background(),
		WithConfig(&config.DatabaseConfig{Type: "sqlite", Path: dbPath}),
		WithLogger(zap.NewNop()),
	)
	kUser1 := dIsolated.resolveWriteQueueKey("user_1", dIsolated.resolveConfig("user_1"))
	kSetting1 := dIsolated.resolveWriteQueueKey("user_setting_1", dIsolated.resolveConfig("user_setting_1"))
	kUser2 := dIsolated.resolveWriteQueueKey("user_2", dIsolated.resolveConfig("user_2"))
	assert.NotEqual(t, kUser1, kSetting1)
	assert.NotEqual(t, kUser1, kUser2)
	assert.NotEqual(t, kSetting1, kUser2)

	// 2. Shared single SQLite file maps all logical keys to the exact same physical queue key.
	dShared := New(sharedDB, context.Background(),
		WithConfig(&config.DatabaseConfig{Type: "sqlite", Path: dbPath}),
		WithLogger(zap.NewNop()),
	)
	sharedKeys := []string{"user_1", "user_setting_1", "user_file_1", "user_folder_1", "user_sync_log_1", "user_vault_1"}
	for _, k := range sharedKeys {
		dShared.KeyDb[k] = &dbEntry{db: sharedDB}
	}
	mainKey := dShared.resolveWriteQueueKey("", dShared.resolveConfig(""))
	for _, k := range sharedKeys {
		assert.Equal(t, mainKey, dShared.resolveWriteQueueKey(k, dShared.resolveConfig(k)),
			"shared SQLite handle for %s must map to main physical queue key", k)
	}

	// 3. MySQL/Postgres keep logical dbKey unchanged.
	pgCfg := &config.DatabaseConfig{Type: "postgres"}
	dPG := New(nil, context.Background(), WithConfig(pgCfg), WithLogger(zap.NewNop()))
	assert.Equal(t, "user_1", dPG.resolveWriteQueueKey("user_1", dPG.resolveConfig("user_1")))
	assert.Equal(t, "user_setting_1", dPG.resolveWriteQueueKey("user_setting_1", dPG.resolveConfig("user_setting_1")))
}

// setupConcurrentSQLiteDao initializes a realistic SQLite Dao backed by NewEngine
// (WAL + busy_timeout + _txlock=immediate). When sharedFile is true, all tenant keys
// point to the single main SQLite file (storage/database/db.sqlite3).
func setupConcurrentSQLiteDao(t *testing.T, enableQueue, sharedFile bool) (*Dao, int64, int64, func()) {
	t.Helper()
	tempDir := t.TempDir()
	origWd, err := os.Getwd()
	require.NoError(t, err)
	require.NoError(t, os.Chdir(tempDir))
	require.NoError(t, os.MkdirAll(filepath.Join("storage", "database"), 0755))

	dbPath := filepath.Join("storage", "database", "db.sqlite3")
	dbCfg := &config.DatabaseConfig{
		Type:             "sqlite",
		Path:             dbPath,
		EnableWriteQueue: util.Ptr(enableQueue),
	}
	mainDB, err := NewEngine(*dbCfg, zap.NewNop())
	require.NoError(t, err)

	var wqm *writequeue.Manager
	opts := []DaoOption{
		WithConfig(dbCfg),
		WithLogger(zap.NewNop()),
		WithBleveManager(NewBleveManager(util.Ptr(false), nil, zap.NewNop())),
	}
	if enableQueue {
		wqCfg := writequeue.Config{
			QueueCapacity: 1000,
			WriteTimeout:  30 * time.Second,
			IdleTimeout:   10 * time.Minute,
		}
		wqm = writequeue.New(&wqCfg, zap.NewNop())
		opts = append(opts, WithWriteQueueManager(wqm))
	}

	d := New(mainDB, context.Background(), opts...)
	const uid int64 = 1

	if sharedFile {
		for _, k := range []string{
			"user_1",
			"user_setting_1",
			"user_file_1",
			"user_folder_1",
			"user_sync_log_1",
			"user_vault_1",
			"user_note_history_1",
			"user_note_link_1",
		} {
			d.KeyDb[k] = &dbEntry{db: mainDB}
		}
	}

	require.NoError(t, mainDB.AutoMigrate(&model.User{}))
	require.NoError(t, mainDB.Create(&model.User{UID: uid}).Error)
	vdb := d.ResolveDB("user_vault_1")
	require.NoError(t, vdb.AutoMigrate(&model.Vault{}))
	vaultRow := &model.Vault{ID: 10, Vault: "bulk-vault"}
	require.NoError(t, vdb.Create(vaultRow).Error)

	cleanup := func() {
		if wqm != nil {
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			_ = wqm.Shutdown(ctx)
			cancel()
		}
		if sharedFile {
			// Clear aliased KeyDb entries before CloseAll so mainDB is only closed once cleanly.
			d.mu.Lock()
			for k := range d.KeyDb {
				delete(d.KeyDb, k)
			}
			d.mu.Unlock()
		}
		_ = d.CloseAll()
		_ = os.Chdir(origWd)
	}
	return d, uid, vaultRow.ID, cleanup
}

// runConcurrentMixedSQLiteWorkload fires 60+ concurrent CommitNote, CommitSetting,
// CommitFolder, DrainSyncOutbox (FlushSyncJournal), SyncLog, Vault updates, and
// PruneExpiredReceipts concurrently and asserts ZERO SQLITE_BUSY / SQLITE_BUSY_SNAPSHOT errors.
func runConcurrentMixedSQLiteWorkload(t *testing.T, enableQueue, sharedFile bool) {
	t.Helper()
	d, uid, vaultID, cleanup := setupConcurrentSQLiteDao(t, enableQueue, sharedFile)
	defer cleanup()

	ctx := context.Background()
	noteRepo := NewNoteRepository(d)
	noteCommit := noteRepo.(domain.NoteCommitRepository)
	noteStruct := noteRepo.(domain.NoteStructureRepository)
	settingCommit := NewSettingRepository(d).(domain.ResourceCommitRepository)
	fileCommit := NewFileRepository(d).(domain.ResourceCommitRepository)
	folderCommit := NewFolderRepository(d).(domain.ResourceCommitRepository)
	syncLogRepo := NewSyncLogRepository(d)
	vaultRepo := NewVaultRepository(d)

	const (
		noteWorkers    = 40
		settingWorkers = 15
		fileWorkers    = 10
		folderWorkers  = 10
		syncLogWorkers = 15
	)

	var journalMu sync.Mutex
	var publishedCount atomic.Int64
	var drainErrs atomic.Int64
	errCh := make(chan error, 256)

	flushOutbox := func() {
		journalMu.Lock()
		defer journalMu.Unlock()
		err := d.DrainSyncOutbox(uid, "bulk-vault", func(kind, key string, stamp int64) error {
			publishedCount.Add(1)
			return nil
		})
		if err != nil {
			drainErrs.Add(1)
			errCh <- fmt.Errorf("DrainSyncOutbox: %w", err)
		}
	}

	start := make(chan struct{})
	var wg sync.WaitGroup

	// 1. 40 concurrent NoteCommit creates + immediate outbox flush + rename/delete on a subset.
	for i := 0; i < noteWorkers; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			<-start
			path := fmt.Sprintf("notes/bulk-%03d.md", idx)
			body := fmt.Sprintf("# Note %d\ncontent payload for concurrency stress test", idx)
			now := time.Now().UnixMilli() + int64(idx)
			created, replay, err := noteCommit.CommitNote(ctx, uid, fmt.Sprintf("note-op-%d", idx), "absent", domain.Note{
				VaultID:     vaultID,
				Path:        path,
				PathHash:    util.EncodeHash32(path),
				Content:     body,
				ContentHash: util.EncodeHash32(body),
				Size:        int64(len(body)),
				Ctime:       now,
				Mtime:       now,
			})
			if err != nil {
				errCh <- fmt.Errorf("CommitNote(%d): %w", idx, err)
				return
			}
			if replay || created == nil || created.Revision == "" {
				errCh <- fmt.Errorf("CommitNote(%d): unexpected replay=%v created=%v", idx, replay, created)
				return
			}
			// Mirror real ws_note_commit.go flow: flush sync journal immediately while peer workers commit.
			flushOutbox()

			// Exercise UpdateFID + Vault count update concurrently (afterNoteWrite side effects).
			if err := noteRepo.UpdateFID(ctx, created.ID, 0, uid); err != nil {
				errCh <- fmt.Errorf("UpdateFID(%d): %w", idx, err)
				return
			}
			if idx%5 == 0 {
				if err := vaultRepo.UpdateNoteCountSize(ctx, int64(idx*10), int64(idx), vaultID, uid); err != nil {
					errCh <- fmt.Errorf("UpdateNoteCountSize(%d): %w", idx, err)
					return
				}
			}
			// Exercise CommitStructure (modify/rename) on a subset while peers are still committing.
			if idx%10 == 0 {
				renamedPath := fmt.Sprintf("notes/renamed-%03d.md", idx)
				_, _, _, err := noteStruct.CommitStructure(ctx, uid, fmt.Sprintf("note-rename-%d", idx), created.Revision, path, "absent", domain.Note{
					VaultID:  vaultID,
					Path:     renamedPath,
					PathHash: util.EncodeHash32(renamedPath),
				})
				if err != nil {
					errCh <- fmt.Errorf("CommitStructure(%d): %w", idx, err)
					return
				}
				flushOutbox()
			}
		}(i)
	}

	// 2. 15 concurrent SettingCommit creates + immediate outbox flush.
	for i := 0; i < settingWorkers; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			<-start
			path := fmt.Sprintf(".obsidian/setting-%02d.json", idx)
			body := fmt.Sprintf(`{"idx":%d}`, idx)
			now := time.Now().UnixMilli() + int64(idx)
			res, err := settingCommit.CommitResource(ctx, uid, domain.ResourceCommit{
				VaultID:     vaultID,
				OpID:        fmt.Sprintf("setting-op-%d", idx),
				Path:        path,
				PathHash:    util.EncodeHash32(path),
				Expected:    "absent",
				Content:     body,
				ContentHash: util.EncodeHash32(body),
				Size:        int64(len(body)),
				Ctime:       now,
				Mtime:       now,
			})
			if err != nil {
				errCh <- fmt.Errorf("CommitSetting(%d): %w", idx, err)
				return
			}
			if res.Replay || res.Revision == "" {
				errCh <- fmt.Errorf("CommitSetting(%d): unexpected result %+v", idx, res)
				return
			}
			flushOutbox()
		}(i)
	}

	// 3. 10 concurrent FileCommit creates + immediate outbox flush.
	fileTmpDir := t.TempDir()
	for i := 0; i < fileWorkers; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			payload := []byte(fmt.Sprintf("attachment-bytes-%02d", idx))
			tmpPath := filepath.Join(fileTmpDir, fmt.Sprintf("upload-%02d.bin", idx))
			if err := os.WriteFile(tmpPath, payload, 0600); err != nil {
				errCh <- fmt.Errorf("write attachment tmp(%d): %w", idx, err)
				return
			}
			<-start
			path := fmt.Sprintf("assets/img-%02d.bin", idx)
			now := time.Now().UnixMilli() + int64(idx)
			res, err := fileCommit.CommitResource(ctx, uid, domain.ResourceCommit{
				VaultID:     vaultID,
				OpID:        fmt.Sprintf("file-op-%d", idx),
				Path:        path,
				PathHash:    util.EncodeHash32(path),
				Expected:    "absent",
				ContentHash: util.EncodeHash32(string(payload)),
				Size:        int64(len(payload)),
				TempPath:    tmpPath,
				Ctime:       now,
				Mtime:       now,
			})
			if err != nil {
				errCh <- fmt.Errorf("CommitFile(%d): %w", idx, err)
				return
			}
			if res.Replay || res.Revision == "" {
				errCh <- fmt.Errorf("CommitFile(%d): unexpected result %+v", idx, res)
				return
			}
			flushOutbox()
		}(i)
	}

	// 4. 10 concurrent FolderCommit creates + immediate outbox flush.
	for i := 0; i < folderWorkers; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			<-start
			path := fmt.Sprintf("folder-%02d", idx)
			now := time.Now().UnixMilli() + int64(idx)
			res, err := folderCommit.CommitResource(ctx, uid, domain.ResourceCommit{
				VaultID:  vaultID,
				OpID:     fmt.Sprintf("folder-op-%d", idx),
				Path:     path,
				PathHash: util.EncodeHash32(path),
				Expected: "absent",
				Ctime:    now,
				Mtime:    now,
			})
			if err != nil {
				errCh <- fmt.Errorf("CommitFolder(%d): %w", idx, err)
				return
			}
			if res.Replay || res.Revision == "" {
				errCh <- fmt.Errorf("CommitFolder(%d): unexpected result %+v", idx, res)
				return
			}
			flushOutbox()
		}(i)
	}

	// 4. 15 concurrent SyncLog writes + background outbox flushes & receipt pruning.
	for i := 0; i < syncLogWorkers; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			<-start
			path := fmt.Sprintf("notes/bulk-%03d.md", idx)
			if err := syncLogRepo.Create(ctx, &domain.SyncLog{
				UID:      uid,
				VaultID:  vaultID,
				Type:     domain.SyncLogTypeNote,
				Action:   domain.SyncLogActionCreate,
				Path:     path,
				PathHash: util.EncodeHash32(path),
				Size:     64,
				Status:   1,
			}, uid); err != nil {
				errCh <- fmt.Errorf("SyncLog.Create(%d): %w", idx, err)
				return
			}
			flushOutbox()
			if idx%5 == 0 {
				if _, err := d.PruneExpiredReceipts(ctx, uid, 1); err != nil {
					errCh <- fmt.Errorf("PruneExpiredReceipts(%d): %w", idx, err)
				}
			}
		}(i)
	}

	close(start)
	wg.Wait()
	close(errCh)

	var errs []error
	for err := range errCh {
		errs = append(errs, err)
	}
	require.Empty(t, errs, "expected zero SQLITE_BUSY / SQLITE_BUSY_SNAPSHOT errors, got %d errors (first: %v)", len(errs), firstErr(errs))
	require.Zero(t, drainErrs.Load())

	// Final drain should leave zero pending outbox entries across all stores.
	flushOutbox()
	expectedEvents := int64(noteWorkers + (noteWorkers / 10) + settingWorkers + fileWorkers + folderWorkers)
	assert.Equal(t, expectedEvents, publishedCount.Load(), "every committed mutation must publish exactly one outbox event")
}

func firstErr(errs []error) error {
	if len(errs) == 0 {
		return nil
	}
	return errs[0]
}

func TestConcurrentSQLiteCommits_DefaultMultiFileWithWriteQueue(t *testing.T) {
	runConcurrentMixedSQLiteWorkload(t, true, false)
}

func TestConcurrentSQLiteCommits_SharedSingleFileWithWriteQueue(t *testing.T) {
	runConcurrentMixedSQLiteWorkload(t, true, true)
}

func TestConcurrentSQLiteCommits_SharedSingleFileWithoutWriteQueue(t *testing.T) {
	runConcurrentMixedSQLiteWorkload(t, false, true)
}
