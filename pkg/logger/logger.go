/*
 * Copyright (C) 2020-2022, IrineSistiana
 *
 * This file is part of mosdns.
 *
 * mosdns is free software: you can redistribute it and/or modify
 * it under the terms of the GNU General Public License as published by
 * the Free Software Foundation, either version 3 of the License, or
 * (at your option) any later version.
 *
 * mosdns is distributed in the hope that it will be useful,
 * but WITHOUT ANY WARRANTY; without even the implied warranty of
 * MERCHANTABILITY or FITNESS FOR A PARTICULAR PURPOSE.  See the
 * GNU General Public License for more details.
 *
 * You should have received a copy of the GNU General Public License
 * along with this program.  If not, see <https://www.gnu.org/licenses/>.
 */

package logger

import (
	"fmt"
	"os"

	"github.com/haierkeys/fast-note-sync-service/pkg/fileurl"

	"go.uber.org/zap"
	"go.uber.org/zap/zapcore"
	"gopkg.in/natefinch/lumberjack.v2"
)

type Config struct {
	// Level, See also zapcore.ParseLevel.
	Level string `yaml:"level"`

	// File that logger will be written into.
	// Default is stderr.
	File string `yaml:"file"`

	// Production enables json output.
	Production bool `yaml:"production"`

	MaxSize    int  `yaml:"max-size"`    // MB per file. Non-positive values disable rotation.
	MaxBackups int  `yaml:"max-backups"` // Maximum number of backups (0 = unlimited).
	MaxAge     int  `yaml:"max-age"`     // Maximum backup age in days (0 = unlimited).
	Compress   bool `yaml:"compress"`    // Compress rotated files with gzip.
}

var (
	stderr = zapcore.Lock(os.Stderr)
	lvl    = zap.NewAtomicLevelAt(zap.InfoLevel)
	l      = zap.New(zapcore.NewCore(zapcore.NewConsoleEncoder(zap.NewDevelopmentEncoderConfig()), stderr, lvl))
	s      = l.Sugar()

	nop = zap.NewNop()
)

func NewLogger(lc Config) (*zap.Logger, error) {
	lvl, err := zapcore.ParseLevel(lc.Level)
	if err != nil {
		return nil, fmt.Errorf("invalid log level: %w", err)
	}

	consoleCore := zapcore.NewCore(zapcore.NewConsoleEncoder(zap.NewDevelopmentEncoderConfig()), stderr, lvl)
	lf := lc.File
	if len(lf) == 0 {
		return zap.New(consoleCore), nil
	}
	if err := fileurl.CreatePath(lf, os.ModePerm); err != nil {
		return nil, err
	}

	var fileOut zapcore.WriteSyncer
	if lc.MaxSize > 0 {
		// Lumberjack opens files lazily. Report invalid paths during startup.
		// Lumberjack 首次写入时才打开文件，启动时先检查路径。
		f, err := os.OpenFile(lf, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644)
		if err != nil {
			return nil, fmt.Errorf("open log file: %w", err)
		}
		if err := f.Close(); err != nil {
			return nil, fmt.Errorf("close log file: %w", err)
		}
		fileOut = zapcore.AddSync(&lumberjack.Logger{
			Filename:   lf,
			MaxSize:    lc.MaxSize,
			MaxBackups: max(0, lc.MaxBackups),
			MaxAge:     max(0, lc.MaxAge),
			Compress:   lc.Compress,
			LocalTime:  true,
		})
	} else {
		f, _, err := zap.Open(lf)
		if err != nil {
			return nil, fmt.Errorf("open log file: %w", err)
		}
		fileOut = zapcore.Lock(f)
	}

	var fileEncoder zapcore.Encoder
	if lc.Production {
		fileEncoder = zapcore.NewJSONEncoder(zap.NewProductionEncoderConfig())
	} else {
		fileEncoder = zapcore.NewConsoleEncoder(zap.NewDevelopmentEncoderConfig())
	}
	fileCore := zapcore.NewCore(fileEncoder, fileOut, lvl)
	return zap.New(zapcore.NewTee(consoleCore, fileCore)), nil
}

// L is a global logger.
func L() *zap.Logger {
	return l
}

// SetLevel sets the log level for the global logger.
func SetLevel(l zapcore.Level) {
	lvl.SetLevel(l)
}

// S is a global logger.
func S() *zap.SugaredLogger {
	return s
}

// Nop is a logger that never writes out logs.
func Nop() *zap.Logger {
	return nop
}
