package task

import (
	"context"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"time"

	"github.com/haierkeys/fast-note-sync-service/internal/app"
	"go.uber.org/zap"
)

const sessionTempMaxAge = 2 * time.Hour

// FileSessionTempCleanTask 临时文件清理任务
type FileSessionTempCleanTask struct {
	firstRun bool
	app      *app.App
	logger   *zap.Logger
	tempPath string
}

// Name 任务名称
func (t *FileSessionTempCleanTask) Name() string {
	return "FileSessionTempClean"
}

// LoopInterval 执行间隔 (0 表示不进行周期性执行)
func (t *FileSessionTempCleanTask) LoopInterval() time.Duration {
	return 0
}

// IsStartupRun 是否立即执行一次
func (t *FileSessionTempCleanTask) IsStartupRun() bool {
	return true
}

// Run 执行清理任务
func (t *FileSessionTempCleanTask) Run(ctx context.Context) error {
	t.firstRun = false

	tempDir := t.tempPath
	if tempDir == "" {
		tempDir = "storage/temp"
	}

	tempDir = filepath.Clean(tempDir)
	if err := cleanSessionTemp(ctx, tempDir, time.Now().Add(-sessionTempMaxAge)); err != nil {
		t.logger.Error("task log", zap.String("task", t.Name()), zap.String("path", tempDir), zap.Error(err))
		return err
	}

	t.logger.Info("task log",
		zap.String("task", t.Name()),
		zap.String("type", "startupRun"),
		zap.String("msg", "success"))

	return nil
}

// 启动清理与新上传可能重叠。按修改时间判断，保留临时目录本身和符号链接。
func cleanSessionTemp(ctx context.Context, dir string, cutoff time.Time) error {
	info, err := os.Lstat(dir)
	if os.IsNotExist(err) {
		return os.MkdirAll(dir, 0754)
	}
	if err != nil {
		return err
	}
	if info.Mode()&os.ModeSymlink != 0 {
		return nil
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return err
	}
	defer root.Close()
	opened, err := root.Stat(".")
	if err != nil {
		return err
	}
	if !os.SameFile(info, opened) {
		return fmt.Errorf("temporary directory changed during cleanup: %s", dir)
	}

	// 临时目录与工作目录可能在不同的盘，单独检查所在卷的根目录。
	abs, err := filepath.Abs(dir)
	if err != nil {
		return err
	}
	if filepath.Dir(abs) == abs {
		return fmt.Errorf("refusing to clean filesystem root: %s", dir)
	}
	// 防止误将工作目录或其上级目录当作临时目录。
	wd, err := os.Getwd()
	if err != nil {
		return err
	}
	for path := wd; ; path = filepath.Dir(path) {
		ancestor, err := os.Stat(path)
		if err != nil {
			return err
		}
		if os.SameFile(info, ancestor) {
			return fmt.Errorf("refusing to clean working directory or its parent: %s", dir)
		}
		if filepath.Dir(path) == path {
			break
		}
	}
	var staleDirs []string
	err = fs.WalkDir(root.FS(), ".", func(name string, entry fs.DirEntry, err error) error {
		if os.IsNotExist(err) {
			return nil
		}
		if err != nil {
			return err
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		if name == "." || entry.Type()&os.ModeSymlink != 0 {
			return nil
		}
		info, err := root.Lstat(name)
		if os.IsNotExist(err) {
			return nil
		}
		if err != nil {
			return err
		}
		if !info.ModTime().Before(cutoff) {
			return nil
		}
		if info.IsDir() {
			staleDirs = append(staleDirs, name)
		} else if info.Mode().IsRegular() {
			if err := root.Remove(name); err != nil && !os.IsNotExist(err) {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return err
	}
	// 从子目录向上，只尝试移除清理后为空的旧目录，不递归删除。
	for i := len(staleDirs) - 1; i >= 0; i-- {
		if err := ctx.Err(); err != nil {
			return err
		}
		name := staleDirs[i]
		entries, err := fs.ReadDir(root.FS(), name)
		if os.IsNotExist(err) {
			continue
		}
		if err != nil {
			return err
		}
		if len(entries) == 0 {
			if err := root.Remove(name); err != nil && !os.IsNotExist(err) {
				return err
			}
		}
	}
	return nil
}

// NewFileSessionTempCleanTask 创建临时文件清理任务
func NewFileSessionTempCleanTask(appContainer *app.App) (Task, error) {
	return &FileSessionTempCleanTask{
		firstRun: true,
		app:      appContainer,
		logger:   appContainer.Logger(),
		tempPath: appContainer.Config().App.TempPath,
	}, nil
}

func init() {
	RegisterWithApp(func(appContainer *app.App) (Task, error) {
		return NewFileSessionTempCleanTask(appContainer)
	})
}
