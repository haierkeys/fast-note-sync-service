package service

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/haierkeys/fast-note-sync-service/internal/domain"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/zap"
)

func TestGitSyncService_RejectsTraversalAndDotGit(t *testing.T) {
	parent := t.TempDir()
	wsPath := filepath.Join(parent, "ws")
	require.NoError(t, os.MkdirAll(filepath.Join(wsPath, ".git", "hooks"), 0o755))

	outsideKeep := filepath.Join(parent, "keep.txt")
	require.NoError(t, os.WriteFile(outsideKeep, []byte("keep"), 0o644))

	svc := &gitSyncService{logger: zap.NewNop()}

	// 1. Notes traversal & .git/hooks write
	for _, p := range []string{"../keep.txt", "../../etc/passwd", "/etc/passwd", ".git/hooks/post-commit", ".GIT/config"} {
		_, err := svc.processNotesBatch([]*domain.Note{{Path: p, Content: "evil"}}, wsPath)
		assert.Error(t, err, "processNotesBatch should reject %q", p)
	}

	// 2. Files traversal & .git write
	srcFile := filepath.Join(parent, "src.bin")
	require.NoError(t, os.WriteFile(srcFile, []byte("payload"), 0o644))
	for _, p := range []string{"../keep.txt", ".git/hooks/pre-push"} {
		_, err := svc.processFilesBatch([]*domain.File{{Path: p, SavePath: srcFile}}, &domain.GitSyncConfig{UID: 1, VaultID: 1}, wsPath)
		assert.Error(t, err, "processFilesBatch should reject %q", p)
	}

	// 3. Settings traversal & .git write
	for _, p := range []string{"../keep.txt", ".git/hooks/post-checkout"} {
		_, err := svc.processSettingsBatch([]*domain.Setting{{Path: p, Content: "evil"}}, &domain.GitSyncConfig{
			ConfigSyncRules: []string{p},
		}, wsPath)
		assert.Error(t, err, "processSettingsBatch should reject %q", p)
	}

	// Verify outside file and .git/hooks remain clean
	got, err := os.ReadFile(outsideKeep)
	require.NoError(t, err)
	assert.Equal(t, "keep", string(got))

	_, hookErr := os.Stat(filepath.Join(wsPath, ".git", "hooks", "post-commit.md"))
	assert.True(t, os.IsNotExist(hookErr))
}
