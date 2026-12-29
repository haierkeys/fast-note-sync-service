package dao

import (
	"context"
	"testing"

	"github.com/haierkeys/fast-note-sync-service/internal/domain"
	"github.com/stretchr/testify/require"
)

func TestLogPageIsScopedBeforeCountingAndEscapesKeywords(t *testing.T) {
	d, cleanup := setupCountByFIDsTestEnv(t)
	defer cleanup()
	r := NewSyncLogRepository(d)
	ctx := context.Background()
	for _, row := range []struct {
		user, vault int64
		path        string
	}{
		{1, 2, "a%_!.md"}, {1, 2, "abc!.md"}, {1, 3, "a%_!.md"}, {4, 2, "a%_!.md"},
	} {
		require.NoError(t, r.Create(ctx, &domain.SyncLog{UID: row.user, VaultID: row.vault, Path: row.path,
			Type: domain.SyncLogTypeNote, Action: domain.SyncLogActionModify, ClientName: "Laptop", Status: 1}, 1))
	}
	for _, k := range []string{"A%_!", "LAPTOP", ""} {
		items, total, err := r.ListByVault(ctx, 1, 2, "note", "modify", k, 1, 1)
		require.NoError(t, err)
		require.Len(t, items, 1)
		require.Equal(t, int64(2), items[0].VaultID)
		if k == "A%_!" {
			require.Equal(t, int64(1), total)
			require.Equal(t, "a%_!.md", items[0].Path)
		} else {
			require.Equal(t, int64(2), total)
		}
	}

	// Matching client names in other vaults and accounts must not fill a third page.
	items, total, err := r.ListByVault(ctx, 1, 2, "", "", "  Laptop  ", 3, 1)
	require.NoError(t, err)
	require.Equal(t, int64(2), total)
	require.Empty(t, items)

	// Whitespace-only keyword is ignored and wildcards alone do not match unrelated paths.
	items, total, err = r.ListByVault(ctx, 1, 2, "note", "modify", "   ", 1, 10)
	require.NoError(t, err)
	require.Equal(t, int64(2), total)
	require.Len(t, items, 2)

	items, total, err = r.ListByVault(ctx, 1, 2, "note", "modify", "%_", 1, 10)
	require.NoError(t, err)
	require.Equal(t, int64(1), total)
	require.Len(t, items, 1)
	require.Equal(t, "a%_!.md", items[0].Path)
}
