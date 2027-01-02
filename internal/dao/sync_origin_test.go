package dao

import (
	"context"
	"testing"

	"github.com/haierkeys/fast-note-sync-service/internal/domain"
	"github.com/stretchr/testify/require"
)

func TestLatestOriginsByPathAndScope(t *testing.T) {
	d, cleanup := setupCountByFIDsTestEnv(t)
	defer cleanup()
	repo := NewSyncLogRepository(d)
	ctx := context.Background()

	// Insert even the other UID in the same database to exercise the SQL predicate.
	for _, row := range []struct {
		uid, vault         int64
		kind               domain.SyncLogType
		path, hash, device string
		status             int
	}{
		{1, 2, "note", "a.md", "-7", "old", 1},
		{1, 2, "note", "a.md", "-7", "desktop", 1},
		{1, 2, "note", "a.md", "-7", "failed", 2},
		{1, 2, "note", "b.md", "-7", "phone", 1},
		{1, 2, "note", "private.md", "8", "old", 1},
		{1, 2, "note", "private.md", "8", "", 1},
		{1, 2, "note", "other.md", "9", "unrequested", 1},
		{1, 2, "file", "a.md", "-7", "attachment", 1},
		{1, 3, "note", "a.md", "-7", "another vault", 1},
		{4, 2, "note", "a.md", "-7", "another user", 1},
	} {
		require.NoError(t, repo.Create(ctx, &domain.SyncLog{
			UID: row.uid, VaultID: row.vault, Type: row.kind, Action: domain.SyncLogActionModify,
			Path: row.path, PathHash: row.hash, ClientName: row.device, Status: row.status,
		}, 1))
	}
	rows, err := repo.LatestOrigins(ctx, 1, 2, domain.SyncLogTypeNote, []string{"-7", "8"})
	require.NoError(t, err)
	require.ElementsMatch(t, []domain.SyncOrigin{
		{Path: "a.md", ClientName: "desktop", Action: "modify"},
		{Path: "b.md", ClientName: "phone", Action: "modify"},
	}, rows)
	empty, err := repo.LatestOrigins(ctx, 1, 2, domain.SyncLogTypeNote, []string{"0"})
	require.NoError(t, err)
	require.NotNil(t, empty)
	require.Empty(t, empty)
}
