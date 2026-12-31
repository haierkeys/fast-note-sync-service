package task

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"go.uber.org/zap"
)

func TestSessionTempCleanupPreservesRecentFiles(t *testing.T) {
	root := filepath.Join(t.TempDir(), "sessions")
	task := &FileSessionTempCleanTask{tempPath: root, logger: zap.NewNop()}
	require.NoError(t, task.Run(context.Background()))
	require.DirExists(t, root)
	old := time.Now().Add(-3 * time.Hour)
	for _, dir := range []string{"active", "expired", "new"} {
		path := filepath.Join(root, dir)
		require.NoError(t, os.Mkdir(path, 0755))
		file := filepath.Join(path, "chunk")
		require.NoError(t, os.WriteFile(file, []byte("data"), 0600))
		if dir != "active" {
			require.NoError(t, os.Chtimes(file, old, old))
		}
		if dir != "new" {
			require.NoError(t, os.Chtimes(path, old, old))
		}
	}
	require.NoError(t, task.Run(context.Background()))
	require.FileExists(t, filepath.Join(root, "active", "chunk"))
	require.NoDirExists(t, filepath.Join(root, "expired"))
	require.DirExists(t, filepath.Join(root, "new"))
	require.NoFileExists(t, filepath.Join(root, "new", "chunk"))
}

func TestSessionTempCleanupBoundaryAndLinks(t *testing.T) {
	root, external := t.TempDir(), t.TempDir()
	cutoff := time.Now().Truncate(time.Second)
	boundary := filepath.Join(root, "boundary")
	other := filepath.Join(external, "outside")
	for _, name := range []string{boundary, other} {
		require.NoError(t, os.WriteFile(name, []byte("keep"), 0600))
		require.NoError(t, os.Chtimes(name, cutoff, cutoff))
	}
	old := cutoff.Add(-time.Hour)
	require.NoError(t, os.Chtimes(other, old, old))
	link := filepath.Join(root, "link")
	if err := os.Symlink(external, link); err != nil {
		t.Skipf("cannot create symlink: %v", err)
	}
	require.NoError(t, cleanSessionTemp(t.Context(), root, cutoff))
	require.FileExists(t, boundary)
	require.NoError(t, cleanSessionTemp(t.Context(), link, cutoff.Add(time.Hour)))
	require.FileExists(t, filepath.Join(link, "outside"))
	require.FileExists(t, other)
}

func TestSessionTempCleanupRejectsWorkingDirectoryAndParent(t *testing.T) {
	parent := t.TempDir()
	work := filepath.Join(parent, "service")
	require.NoError(t, os.Mkdir(work, 0755))
	t.Chdir(work)
	for _, dir := range []string{".", parent} {
		require.Error(t, cleanSessionTemp(t.Context(), dir, time.Now()))
	}
}
