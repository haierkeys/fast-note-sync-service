package logger

import (
	"bytes"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/zap/zapcore"
)

func TestLoggerInitialization(t *testing.T) {
	// Nop logger
	assert.NotNil(t, Nop())

	// Global Logger
	assert.NotNil(t, L())
	assert.NotNil(t, S())

	// SetLevel
	SetLevel(zapcore.DebugLevel)
}

func TestNewLogger(t *testing.T) {
	tmpDir := t.TempDir()
	logFile := filepath.Join(tmpDir, "test.log")

	cfg := Config{
		Level:      "info",
		File:       logFile,
		Production: false,
	}

	log, err := NewLogger(cfg)
	assert.NoError(t, err)
	assert.NotNil(t, log)

	log.Info("test info")
	log.Sync()

	stat, err := os.Stat(logFile)
	assert.NoError(t, err)
	assert.True(t, stat.Size() > 0)
}

func redirectStderr(t *testing.T, w io.Writer) {
	t.Helper()
	original := stderr
	stderr = zapcore.AddSync(w)
	t.Cleanup(func() { stderr = original })
}

func TestNewLoggerRotation(t *testing.T) {
	redirectStderr(t, io.Discard)
	dir := filepath.Join(t.TempDir(), "logs")
	path := filepath.Join(dir, "test.log")
	log, err := NewLogger(Config{Level: "info", File: path, MaxSize: 1, MaxBackups: 1})
	require.NoError(t, err)
	require.FileExists(t, path)

	// Seed an older backup so retention can be tested without racing the millisecond timestamp.
	old := filepath.Join(dir, "test-2000-01-01T00-00-00.000.log")
	require.NoError(t, os.WriteFile(old, []byte("old"), 0o644))
	payload := strings.Repeat("x", 512*1024)
	log.Info("before rotation " + payload)
	log.Info("after rotation " + payload)
	require.NoError(t, log.Sync())

	// Lumberjack removes old backups asynchronously.
	require.Eventually(t, func() bool {
		_, err := os.Stat(old)
		return os.IsNotExist(err)
	}, 5*time.Second, 10*time.Millisecond)
	backups, err := filepath.Glob(filepath.Join(dir, "test-*.log"))
	require.NoError(t, err)
	require.Len(t, backups, 1)
	backup, err := os.ReadFile(backups[0])
	require.NoError(t, err)
	require.True(t, bytes.Contains(backup, []byte("before rotation")))
	current, err := os.ReadFile(path)
	require.NoError(t, err)
	require.True(t, bytes.Contains(current, []byte("after rotation")))
}

func TestNewLoggerStderrOnly(t *testing.T) {
	t.Chdir(t.TempDir())
	var buf bytes.Buffer
	redirectStderr(t, &buf)
	log, err := NewLogger(Config{Level: "info", MaxSize: 1})
	require.NoError(t, err)
	log.Info("console only")
	require.Contains(t, buf.String(), "console only")
	entries, err := os.ReadDir(".")
	require.NoError(t, err)
	require.Empty(t, entries)
}

func TestNewLoggerRejectsDirectory(t *testing.T) {
	dir := t.TempDir()
	for _, maxSize := range []int{0, 1} {
		log, err := NewLogger(Config{Level: "info", File: dir, MaxSize: maxSize})
		require.ErrorContains(t, err, "open log file", "max-size = %d", maxSize)
		require.Nil(t, log)
	}
}

func TestNewLoggerValidatesLevelBeforeCreatingDirectories(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "logs")
	_, err := NewLogger(Config{Level: "bad", File: filepath.Join(dir, "test.log")})
	require.ErrorContains(t, err, "invalid log level")
	require.NoDirExists(t, dir)
}
