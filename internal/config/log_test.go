package config

import (
	"testing"

	"github.com/haierkeys/fast-note-sync-service/pkg/logger"
	"github.com/stretchr/testify/require"
)

func TestLogConfigRotation(t *testing.T) {
	for _, tc := range []struct {
		name string
		log  LogConfig
		want logger.Config
	}{
		{
			name: "nil defaults",
			want: logger.Config{MaxSize: 20, MaxBackups: 5, MaxAge: 30, Compress: true},
		},
		{
			name: "negative values",
			log:  LogConfig{MaxSize: new(-1), MaxBackups: new(-2), MaxAge: new(-3)},
			want: logger.Config{Compress: true},
		},
		{
			name: "explicit zero and false",
			log:  LogConfig{MaxSize: new(0), MaxBackups: new(0), MaxAge: new(0), Compress: new(false)},
			want: logger.Config{},
		},
		{
			name: "custom settings",
			log: LogConfig{
				Level: "info", File: "custom.log", Production: true,
				MaxSize: new(64), MaxBackups: new(8), MaxAge: new(14), Compress: new(true),
			},
			want: logger.Config{
				Level: "info", File: "custom.log", Production: true,
				MaxSize: 64, MaxBackups: 8, MaxAge: 14, Compress: true,
			},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			require.Equal(t, tc.want.MaxSize, tc.log.EffectiveMaxSize())
			require.Equal(t, tc.want.MaxBackups, tc.log.EffectiveMaxBackups())
			require.Equal(t, tc.want.MaxAge, tc.log.EffectiveMaxAge())
			require.Equal(t, tc.want.Compress, tc.log.EffectiveCompress())
			require.Equal(t, tc.want, tc.log.ToLoggerConfig())
		})
	}
}
