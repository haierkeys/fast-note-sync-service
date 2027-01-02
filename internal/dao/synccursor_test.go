package dao

import (
	"context"
	"errors"
	"path/filepath"
	"testing"
	"time"

	"github.com/haierkeys/fast-note-sync-service/internal/config"
	"github.com/haierkeys/fast-note-sync-service/internal/synccursor"
	"github.com/haierkeys/fast-note-sync-service/pkg/util"
	"github.com/haierkeys/fast-note-sync-service/pkg/writequeue"
	"github.com/stretchr/testify/require"
	"go.uber.org/zap"
	"gorm.io/driver/sqlite"
	"gorm.io/gorm"
)

type stubCustomKey struct{}

func (stubCustomKey) GetKey(uid int64) string { return "" }

func TestDaoExecuteWrite_WiresSyncCursor(t *testing.T) {
	for _, tc := range []struct {
		name        string
		enableQueue bool
		uid         int64
	}{
		{name: "direct", enableQueue: false, uid: 9201},
		{name: "write_queue", enableQueue: true, uid: 9202},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dbPath := filepath.Join(t.TempDir(), "test.sqlite3")
			db, err := gorm.Open(sqlite.Open(dbPath), &gorm.Config{})
			require.NoError(t, err)
			t.Cleanup(func() {
				if sqlDB, closeErr := db.DB(); closeErr == nil {
					_ = sqlDB.Close()
				}
			})

			dbCfg := &config.DatabaseConfig{
				Type:             "sqlite",
				Path:             dbPath,
				EnableWriteQueue: util.Ptr(tc.enableQueue),
			}
			opts := []DaoOption{
				WithConfig(dbCfg),
				WithUserDatabaseConfig(dbCfg),
				WithLogger(zap.NewNop()),
			}
			if tc.enableQueue {
				wq := writequeue.New(nil, zap.NewNop())
				t.Cleanup(func() { _ = wq.Shutdown(context.Background()) })
				opts = append(opts, WithWriteQueueManager(wq))
			}
			d := New(db, context.Background(), opts...)

			// 1. Active write holds BeforeRead(uid) strictly behind writeStart.
			entered := make(chan int64, 1)
			release := make(chan struct{})
			errCh := make(chan error, 1)
			go func() {
				errCh <- d.ExecuteWrite(context.Background(), tc.uid, stubCustomKey{}, func(_ *gorm.DB) error {
					entered <- time.Now().UnixMilli()
					<-release
					return nil
				})
			}()

			writeStart := <-entered
			time.Sleep(15 * time.Millisecond)
			cursorDuringWrite := synccursor.BeforeRead(tc.uid)
			require.Less(t, cursorDuringWrite, writeStart, "BeforeRead(uid) must stay strictly behind active ExecuteWrite start")

			close(release)
			require.NoError(t, <-errCh)

			time.Sleep(5 * time.Millisecond)
			require.Greater(t, synccursor.BeforeRead(tc.uid), writeStart, "BeforeRead(uid) must advance after ExecuteWrite returns")

			// 2. Error return must release synccursor via defer.
			errMark := time.Now().UnixMilli()
			err = d.ExecuteWrite(context.Background(), tc.uid, stubCustomKey{}, func(_ *gorm.DB) error {
				return errors.New("simulated db error")
			})
			require.Error(t, err)
			time.Sleep(10 * time.Millisecond)
			require.Greater(t, synccursor.BeforeRead(tc.uid), errMark, "error return must not leak active synccursor entry")

			// 3. Panic inside direct write callback must also release synccursor via defer.
			// (write_queue runs op.fn on a background worker goroutine without panic recovery.)
			if !tc.enableQueue {
				panicMark := time.Now().UnixMilli()
				func() {
					defer func() { _ = recover() }()
					_ = d.ExecuteWrite(context.Background(), tc.uid, stubCustomKey{}, func(_ *gorm.DB) error {
						panic("simulated write panic")
					})
				}()
				time.Sleep(10 * time.Millisecond)
				require.Greater(t, synccursor.BeforeRead(tc.uid), panicMark, "panic must not leak active synccursor entry")
			}
		})
	}
}
