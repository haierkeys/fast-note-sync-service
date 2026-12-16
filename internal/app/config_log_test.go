package app

import (
	"testing"

	"github.com/haierkeys/fast-note-sync-service/internal/config"
	"github.com/stretchr/testify/require"
)

func TestLoadConfigLogRotation(t *testing.T) {
	for _, tc := range []struct {
		name, yaml string
		want       config.LogConfig
	}{
		{
			name: "empty YAML",
			yaml: "",
			want: config.LogConfig{
				Level: "warn", File: "storage/logs/log.log",
				MaxSize: new(20), MaxBackups: new(5), MaxAge: new(30), Compress: new(true),
			},
		},
		{
			name: "legacy log settings",
			yaml: `log:
  level: info
  file: legacy.log
  production: true
`,
			want: config.LogConfig{
				Level: "info", File: "legacy.log", Production: true,
				MaxSize: new(20), MaxBackups: new(5), MaxAge: new(30), Compress: new(true),
			},
		},
		{
			name: "explicit zero and false",
			yaml: `log:
  max-size: 0
  max-backups: 0
  max-age: 0
  compress: false
`,
			want: config.LogConfig{
				Level: "warn", File: "storage/logs/log.log",
				MaxSize: new(0), MaxBackups: new(0), MaxAge: new(0), Compress: new(false),
			},
		},
		{
			name: "custom rotation",
			yaml: `log:
  max-size: 64
  max-backups: 8
  max-age: 14
  compress: false
`,
			want: config.LogConfig{
				Level: "warn", File: "storage/logs/log.log",
				MaxSize: new(64), MaxBackups: new(8), MaxAge: new(14), Compress: new(false),
			},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cfg, path, err := LoadConfig(writeTestConfig(t, tc.yaml))
			require.NoError(t, err)
			require.Equal(t, tc.want, cfg.Log)

			require.NoError(t, cfg.Save())
			reloaded, _, err := LoadConfig(path)
			require.NoError(t, err)
			require.Equal(t, tc.want, reloaded.Log)
		})
	}
}
