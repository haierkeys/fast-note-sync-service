package util

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestValidateSafeRelPath(t *testing.T) {
	valid := []string{
		"note.md",
		"folder/note.md",
		"folder/foo..bar.md",
		".obsidian/app.json",
		"100%完成.md",
		"a/b/c.png",
	}
	for _, p := range valid {
		assert.True(t, ValidateSafeRelPath(p), "expected valid path: %q", p)
	}

	invalid := []string{
		"",
		".",
		"..",
		"../secret.txt",
		"../../../../../../root/.ssh/authorized_keys",
		"a/../../b",
		"/etc/ld.so.preload",
		`..\..`,
		`a\b.md`,
		"note\x00.md",
		"C:\\Windows\\System32\\cmd.exe",
		"C:note.md",
	}
	for _, p := range invalid {
		assert.False(t, ValidateSafeRelPath(p), "expected invalid path: %q", p)
	}
}

func TestValidatePath(t *testing.T) {
	assert.True(t, ValidatePath("folder/foo..bar.md"))
	assert.True(t, ValidatePath("100%完成.md"))
	assert.True(t, ValidatePath(".obsidian/app.json"))

	assert.False(t, ValidatePath("%2e%2e/etc/passwd"))
	assert.False(t, ValidatePath("%2e%2e%2fetc%2fpasswd"))
	assert.False(t, ValidatePath("../../etc/passwd"))
	assert.False(t, ValidatePath("/etc/passwd"))
}

func TestValidateVaultName(t *testing.T) {
	assert.True(t, ValidateVaultName("my-vault"))
	assert.True(t, ValidateVaultName("工作笔记 2026"))

	assert.False(t, ValidateVaultName(""))
	assert.False(t, ValidateVaultName("   "))
	assert.False(t, ValidateVaultName("."))
	assert.False(t, ValidateVaultName(".."))
	assert.False(t, ValidateVaultName("../escape"))
	assert.False(t, ValidateVaultName("a/b"))
	assert.False(t, ValidateVaultName(`a\b`))
	assert.False(t, ValidateVaultName("vault\x00"))
}

func TestSafeJoin(t *testing.T) {
	baseDir := t.TempDir()

	joined, err := SafeJoin(baseDir, "sub/note.md")
	require.NoError(t, err)
	assert.Equal(t, filepath.Join(baseDir, "sub", "note.md"), joined)

	for _, evil := range []string{
		"../../../../../../root/.ssh/authorized_keys",
		"/etc/ld.so.preload",
		`..\..\evil.txt`,
		"a/../../b",
		".",
	} {
		_, err := SafeJoin(baseDir, evil)
		assert.Error(t, err, "expected SafeJoin error for %q", evil)
	}

	// Symlink escape check: symlink inside baseDir pointing outside baseDir
	// 符号链接逃逸检查：baseDir 内的符号链接指向 baseDir 外部
	outsideDir := t.TempDir()
	symlinkPath := filepath.Join(baseDir, "escape_link")
	if err := os.Symlink(outsideDir, symlinkPath); err == nil {
		_, err = SafeJoin(baseDir, "escape_link/pwned.txt")
		assert.Error(t, err, "expected symlink escape to be rejected")
	}
}

func TestSanitizeFilenameComponent(t *testing.T) {
	assert.Equal(t, "my_vault", SanitizeFilenameComponent("my/vault"))
	assert.Equal(t, "etc_passwd", SanitizeFilenameComponent("../../etc/passwd"))
	assert.Equal(t, "unnamed", SanitizeFilenameComponent("..."))
	assert.Equal(t, "unnamed", SanitizeFilenameComponent(""))
}

func TestIsSystemJunkFile(t *testing.T) {
	// OS junk: matched whole-name, case-insensitive, at any depth, either separator.
	// 系统垃圾文件：整段匹配、大小写不敏感、任意深度、两种分隔符。
	junk := []string{
		".DS_Store",
		"folder/.DS_Store",
		"folder/sub/.ds_store",
		"Thumbs.db",
		"attachments/THUMBS.DB",
		"desktop.ini",
		"notes/Desktop.INI",
		`folder\.DS_Store`,
		"._note.md",
		"attachments/._image.png",
		"._.DS_Store",
	}
	for _, p := range junk {
		assert.True(t, IsSystemJunkFile(p), "expected junk: %q", p)
	}

	// Not junk: normal hidden files, names merely containing junk substrings,
	// junk names used only as a directory component, and empty paths.
	// 非垃圾文件：正常隐藏文件、只是含有垃圾字样的文件名、垃圾名仅作目录段、空路径。
	notJunk := []string{
		".gitignore",
		".obsidian/app.json",
		".trash/note.md",
		".env",
		"notes.md",
		"my._notes.md",
		"foo._.bar.md",
		"notes._",
		"DS_Store",
		".DS_Store.bak",
		"Thumbs.db/notes.md",
		"desktop.ini/settings.json",
		"",
		"folder/",
	}
	for _, p := range notJunk {
		assert.False(t, IsSystemJunkFile(p), "expected not junk: %q", p)
	}
}
