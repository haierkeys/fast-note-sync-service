package dao

import (
	"context"
	"errors"
	"testing"

	"github.com/haierkeys/fast-note-sync-service/internal/domain"
	"github.com/haierkeys/fast-note-sync-service/internal/model"
	"github.com/stretchr/testify/require"
)

func TestSyncOutboxRollbackAndRecovery(t *testing.T) {
	d, main, cleanup := setupCoreDaoTestEnv(t)
	defer cleanup()
	require.NoError(t, main.AutoMigrate(&model.User{}))
	require.NoError(t, main.Create(&model.User{UID: 1}).Error)
	vdb := d.ResolveDB("user_vault_1")
	require.NoError(t, vdb.AutoMigrate(&model.Vault{}))
	require.NoError(t, vdb.Create(&model.Vault{ID: 10, Vault: "v"}).Error)

	db := d.ResolveDB("user_1")
	require.NoError(t, d.ensureReceiptSchema("user_1", db))
	require.NoError(t, db.Exec("CREATE TRIGGER reject_event BEFORE INSERT ON sync_outbox BEGIN SELECT RAISE(ABORT,'no event'); END").Error)
	note := *resourceTestNote()
	commit := NewNoteRepository(d).(domain.NoteCommitRepository).CommitNote
	_, _, err := commit(context.Background(), 1, "op1", "absent", note)
	require.ErrorContains(t, err, "no event")
	for _, table := range []any{&model.Note{}, &model.OperationReceipt{}, &model.SyncOutbox{}} {
		var count int64
		require.NoError(t, db.Model(table).Count(&count).Error)
		require.Zero(t, count)
	}
	require.NoError(t, db.Exec("DROP TRIGGER reject_event").Error)
	n, _, err := commit(context.Background(), 1, "op1", "absent", note)
	require.NoError(t, err)
	_, replay, err := commit(context.Background(), 1, "op1", "absent", note)
	require.NoError(t, err)
	require.True(t, replay)
	for _, kind := range []string{"setting", "folder", "file"} {
		key := "user_" + kind + "_1"
		store := d.ResolveDB(key)
		require.NoError(t, d.ensureReceiptSchema(key, store))
		require.NoError(t, enqueueSyncEvent(store, &model.OperationReceipt{VaultID: 10, OperationKey: kind, LastTime: 42}, kind))
	}
	require.NoError(t, d.CloseUserDBs())
	fail := errors.New("journal unavailable")
	require.ErrorIs(t, d.DrainSyncOutbox(1, "v", func(string, string, int64) error { return fail }), fail)
	seen := map[string]int64{}
	require.NoError(t, d.RecoverSyncOutbox(func(uid int64, vault string) error {
		require.EqualValues(t, 1, uid)
		require.Equal(t, "v", vault)
		return d.DrainSyncOutbox(uid, vault, func(kind, op string, stamp int64) error {
			require.NotEmpty(t, op)
			require.NotContains(t, seen, kind)
			seen[kind] = stamp
			return nil
		})
	}))
	require.Equal(t, map[string]int64{"note": n.UpdatedTimestamp, "file": 42, "setting": 42, "folder": 42}, seen)
	require.NoError(t, d.RecoverSyncOutbox(func(int64, string) error { return fail }))
}
