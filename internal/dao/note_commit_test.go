package dao

import (
	"context"
	"strings"
	"testing"

	"github.com/haierkeys/fast-note-sync-service/internal/domain"
	"github.com/haierkeys/fast-note-sync-service/internal/model"
	"github.com/haierkeys/fast-note-sync-service/pkg/util"
	"github.com/stretchr/testify/require"
)

func TestNoteCommitReceipt(t *testing.T) {
	d, _, cleanup := setupCoreDaoTestEnv(t)
	defer cleanup()
	ctx := context.Background()
	repo := NewNoteRepository(d)
	repo.(*noteRepository).note(1)
	require.False(t, d.ResolveDB("user_1").Migrator().HasTable(&model.OperationReceipt{}))
	commit := repo.(domain.NoteCommitRepository).CommitNote
	n := *resourceTestNote()
	n.PathHash = util.EncodeHash32(n.Path)
	first, replay, err := commit(ctx, 1, "op1", "absent", n)
	require.NoError(t, err)
	require.False(t, replay)
	require.Positive(t, first.ID)
	base, err := domain.ReadNoteRevision(first.UpdatedTimestamp, first.Mtime, strings.NewReader(first.Content))
	require.NoError(t, err)
	next := n
	next.Content = "new"
	next.ContentHash = util.EncodeHash32(next.Content)
	_, _, err = commit(ctx, 1, "op1", "absent", next)
	require.ErrorIs(t, err, domain.ErrOperationReused)
	_, _, err = commit(ctx, 1, "op2", "absent", next)
	require.ErrorIs(t, err, domain.ErrPrecondition)

	db := d.ResolveDB("user_1")
	require.NoError(t, db.Exec("CREATE TRIGGER fail_receipt BEFORE INSERT ON operation_receipt BEGIN SELECT RAISE(ABORT,'receipt rejected'); END").Error)
	_, _, err = commit(ctx, 1, "op2", base, next)
	require.ErrorContains(t, err, "receipt rejected")
	old, err := repo.GetByID(ctx, first.ID, 1)
	require.NoError(t, err)
	require.Equal(t, "old", old.Content)
	require.EqualValues(t, 1, old.Rev)
	require.Equal(t, first.Version, old.Version)
	require.NoError(t, db.Exec("DROP TRIGGER fail_receipt").Error)
	second, replay, err := commit(ctx, 1, "op2", base, next)
	require.NoError(t, err)
	require.False(t, replay)
	require.Greater(t, second.UpdatedTimestamp, first.UpdatedTimestamp)
	require.Equal(t, first.Version+1, second.Version)
	_, _, err = commit(ctx, 1, "op3", base, n)
	require.ErrorIs(t, err, domain.ErrPrecondition)

	require.NoError(t, d.CloseUserDBs())
	fresh := NewNoteRepository(d)
	ack, replay, err := fresh.(domain.NoteCommitRepository).CommitNote(ctx, 1, "op1", "absent", n)
	require.NoError(t, err)
	require.True(t, replay)
	require.Equal(t, first.UpdatedTimestamp, ack.UpdatedTimestamp)
	got, err := fresh.GetByID(ctx, first.ID, 1)
	require.NoError(t, err)
	require.Equal(t, "new", got.Content)
	require.Equal(t, second.Version, got.Version)
	require.EqualValues(t, 2, got.Rev)
	_, err = fresh.Update(ctx, old, 1, old.Rev)
	require.ErrorIs(t, err, domain.ErrNoteRevisionConflict)
	after, err := fresh.GetByID(ctx, first.ID, 1)
	require.NoError(t, err)
	require.Equal(t, got.Content, after.Content)
	require.Equal(t, got.Rev, after.Rev)
	var count int64
	require.NoError(t, d.ResolveDB("user_1").Model(&model.OperationReceipt{}).Count(&count).Error)
	require.EqualValues(t, 2, count)
	require.NoError(t, d.ResolveDB("user_1").Model(&model.Note{}).Where("id = ?", first.ID).Update("action", "delete").Error)
	_, _, err = commit(ctx, 1, "op4", "absent", n)
	require.ErrorIs(t, err, domain.ErrPrecondition)
	n.VaultID++
	_, replay, err = commit(ctx, 1, "op1", "absent", n)
	require.NoError(t, err)
	require.False(t, replay)
}
