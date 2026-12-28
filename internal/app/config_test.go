package app

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestLoadConfigPreservesExplicitFalseAndEmptyDefaults(t *testing.T) {
	configPath := filepath.Join(t.TempDir(), "config.yaml")
	err := os.WriteFile(configPath, []byte(`
app:
  ws-parallel-enabled: false
  ws-check-utf8-enabled: false
  ws-compression-enabled: false
security:
  webgui-login-token-expiry:
  webgui-login-token-bind-ip: false
tracer:
  enabled: false
storage:
  local-fs:
    httpfs-is-enable: false
  aliyun-oss:
    is-enable: false
  aws-s3:
    is-enable:
database:
  auto-migrate: false
user-database:
  auto-migrate: false
`), 0644)
	require.NoError(t, err)

	cfg, _, err := LoadConfig(configPath)
	require.NoError(t, err)

	require.False(t, *cfg.App.WebSocketParallelEnabled)
	require.False(t, *cfg.App.WebSocketCheckUtf8Enabled)
	require.False(t, *cfg.App.WebSocketCompressionEnabled)
	require.False(t, *cfg.Security.WebGUILoginTokenBindIP)
	require.False(t, *cfg.Tracer.Enabled)
	require.False(t, *cfg.Storage.LocalFS.HttpfsIsEnable)
	require.False(t, *cfg.Storage.AliyunOSS.IsEnabled)
	require.False(t, *cfg.Database.AutoMigrate)
	require.False(t, *cfg.UserDatabase.AutoMigrate)

	require.Equal(t, "7d", cfg.Security.WebGUILoginTokenExpiry)
	require.True(t, *cfg.Storage.AwsS3.IsEnabled)
	require.True(t, *cfg.Storage.MinIO.IsEnabled)
}

func TestLoadConfigMCPDisableLocalhostProtection(t *testing.T) {
	configPath := filepath.Join(t.TempDir(), "config.yaml")
	err := os.WriteFile(configPath, []byte(`
server:
  mcp-disable-localhost-protection: true
`), 0644)
	require.NoError(t, err)

	cfg, _, err := LoadConfig(configPath)
	require.NoError(t, err)
	require.True(t, cfg.Server.MCPDisableLocalhostProtection)
}

func TestLoadConfigHttpfsIsEnableDefaultsFalseAndRespectsTrue(t *testing.T) {
	defaultPath := filepath.Join(t.TempDir(), "default.yaml")
	require.NoError(t, os.WriteFile(defaultPath, []byte("{}\n"), 0644))

	defaultCfg, _, err := LoadConfig(defaultPath)
	require.NoError(t, err)
	require.NotNil(t, defaultCfg.Storage.LocalFS.HttpfsIsEnable)
	require.False(t, *defaultCfg.Storage.LocalFS.HttpfsIsEnable)

	enabledPath := filepath.Join(t.TempDir(), "enabled.yaml")
	require.NoError(t, os.WriteFile(enabledPath, []byte("storage:\n  local-fs:\n    httpfs-is-enable: true\n"), 0644))

	enabledCfg, _, err := LoadConfig(enabledPath)
	require.NoError(t, err)
	require.NotNil(t, enabledCfg.Storage.LocalFS.HttpfsIsEnable)
	require.True(t, *enabledCfg.Storage.LocalFS.HttpfsIsEnable)
}

func TestLoadConfigSyncExcludeSystemJunkDefaultsFalseAndRespectsExplicit(t *testing.T) {
	// Unset: defaults to false so existing deployments keep syncing junk files as before.
	// 未设置：默认 false，现有部署照旧同步垃圾文件。
	emptyPath := filepath.Join(t.TempDir(), "empty.yaml")
	require.NoError(t, os.WriteFile(emptyPath, []byte("{}\n"), 0644))
	emptyCfg, _, err := LoadConfig(emptyPath)
	require.NoError(t, err)
	require.NotNil(t, emptyCfg.App.SyncExcludeSystemJunk)
	require.False(t, emptyCfg.App.SyncExcludeSystemJunkEnabled())

	// Explicit true enables filtering at WebSocket upload/rename entry points.
	// 显式 true 开启 WebSocket 上传/改名入口过滤。
	enabledPath := filepath.Join(t.TempDir(), "enabled.yaml")
	require.NoError(t, os.WriteFile(enabledPath, []byte("app:\n  sync-exclude-system-junk: true\n"), 0644))
	enabledCfg, _, err := LoadConfig(enabledPath)
	require.NoError(t, err)
	require.True(t, enabledCfg.App.SyncExcludeSystemJunkEnabled())

	// Explicit false must survive the defaults.Set pass (not be flipped back).
	// 显式 false 必须经过 defaults.Set 后仍然保留（不被改回）。
	disabledPath := filepath.Join(t.TempDir(), "disabled.yaml")
	require.NoError(t, os.WriteFile(disabledPath, []byte("app:\n  sync-exclude-system-junk: false\n"), 0644))
	disabledCfg, _, err := LoadConfig(disabledPath)
	require.NoError(t, err)
	require.NotNil(t, disabledCfg.App.SyncExcludeSystemJunk)
	require.False(t, disabledCfg.App.SyncExcludeSystemJunkEnabled())
}
