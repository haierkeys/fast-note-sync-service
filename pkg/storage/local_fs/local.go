package local_fs

import (
	"errors"
	"fmt"
	"strings"

	"github.com/haierkeys/fast-note-sync-service/pkg/util"
)

type Config struct {
	CustomPath string `yaml:"custom-path"` // Custom relative path inside SavePath // SavePath 内的自定义相对路径
	SavePath   string `yaml:"save-path"`   // Base storage root directory // 本地存储根目录
}

type LocalFS struct {
	IsCheckSave bool    // Whether save directory has been verified // 是否已检查保存目录
	Config      *Config // LocalFS configuration // LocalFS 配置
}

// NewClient validates LocalFS configuration and creates a LocalFS client.
// NewClient 校验 LocalFS 配置并创建 LocalFS 客户端。
func NewClient(conf *Config) (*LocalFS, error) {
	if conf == nil || strings.TrimSpace(conf.SavePath) == "" {
		return nil, errors.New("localfs save-path cannot be empty")
	}
	if conf.CustomPath != "" {
		if !util.ValidateSafeRelPath(conf.CustomPath) {
			return nil, fmt.Errorf("invalid localfs custom-path: %q", conf.CustomPath)
		}
		if _, err := util.SafeJoin(conf.SavePath, conf.CustomPath); err != nil {
			return nil, fmt.Errorf("invalid localfs custom-path: %w", err)
		}
	}
	return &LocalFS{
		Config: conf,
	}, nil
}
