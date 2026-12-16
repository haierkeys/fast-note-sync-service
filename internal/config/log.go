package config

import "github.com/haierkeys/fast-note-sync-service/pkg/logger"

// LogConfig log configuration
// LogConfig 日志配置
type LogConfig struct {
	// Level log level, see zapcore.ParseLevel
	// Level 日志级别，参见 zapcore.ParseLevel
	Level string `yaml:"level" default:"warn"`
	// File log file path, default stderr
	// File 日志文件路径，默认为 stderr
	File string `yaml:"file" default:"storage/logs/log.log"`
	// Production whether to enable JSON output
	// Production 是否启用 JSON 输出
	Production bool `yaml:"production"`

	// Pointers preserve explicit zeros and false when LoadConfig reapplies defaults.
	// 使用指针保留显式的 0 和 false，避免 LoadConfig 再次设置默认值时覆盖。
	MaxSize    *int  `yaml:"max-size" default:"20"`
	MaxBackups *int  `yaml:"max-backups" default:"5"`
	MaxAge     *int  `yaml:"max-age" default:"30"`
	Compress   *bool `yaml:"compress" default:"true"`
}

// EffectiveMaxSize returns the file size limit in MB. Zero disables rotation.
// EffectiveMaxSize 返回单个日志文件的大小上限（MB），0 表示禁用轮转。
func (c LogConfig) EffectiveMaxSize() int {
	if c.MaxSize == nil {
		return 20
	}
	return max(0, *c.MaxSize)
}

// EffectiveMaxBackups returns the backup count limit. Zero means unlimited.
// EffectiveMaxBackups 返回备份文件数量上限，0 表示不限数量。
func (c LogConfig) EffectiveMaxBackups() int {
	if c.MaxBackups == nil {
		return 5
	}
	return max(0, *c.MaxBackups)
}

// EffectiveMaxAge returns the backup age limit in days. Zero means unlimited.
// EffectiveMaxAge 返回备份文件保留天数，0 表示不限天数。
func (c LogConfig) EffectiveMaxAge() int {
	if c.MaxAge == nil {
		return 30
	}
	return max(0, *c.MaxAge)
}

// EffectiveCompress reports whether to gzip backups, enabled by default.
// EffectiveCompress 返回是否使用 gzip 压缩备份文件，默认开启。
func (c LogConfig) EffectiveCompress() bool {
	return c.Compress == nil || *c.Compress
}

// ToLoggerConfig applies rotation defaults for all commands.
// ToLoggerConfig 为各命令统一应用日志轮转默认值。
func (c LogConfig) ToLoggerConfig() logger.Config {
	return logger.Config{
		Level:      c.Level,
		File:       c.File,
		Production: c.Production,
		MaxSize:    c.EffectiveMaxSize(),
		MaxBackups: c.EffectiveMaxBackups(),
		MaxAge:     c.EffectiveMaxAge(),
		Compress:   c.EffectiveCompress(),
	}
}
