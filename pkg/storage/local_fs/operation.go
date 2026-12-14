package local_fs

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"strings"
	"time"

	"github.com/haierkeys/fast-note-sync-service/pkg/fileurl"
	"github.com/haierkeys/fast-note-sync-service/pkg/util"
)

// validateConfig validates SavePath and CustomPath on every filesystem operation as defense-in-depth.
// validateConfig 在每次文件系统操作前校验 SavePath 和 CustomPath，实现纵深防御。
func (p *LocalFS) validateConfig() error {
	if p == nil || p.Config == nil || strings.TrimSpace(p.Config.SavePath) == "" {
		return errors.New("localfs save-path cannot be empty")
	}
	if p.Config.CustomPath != "" {
		if !util.ValidateSafeRelPath(p.Config.CustomPath) {
			return fmt.Errorf("invalid localfs custom-path: %q", p.Config.CustomPath)
		}
		if _, err := util.SafeJoin(p.Config.SavePath, p.Config.CustomPath); err != nil {
			return fmt.Errorf("invalid localfs custom-path: %w", err)
		}
	}
	return nil
}

// openSaveRoot opens the scoped save directory using os.OpenRoot for kernel-enforced containment.
// openSaveRoot 使用 os.OpenRoot 打开受限的保存根目录，由内核强制约束路径边界。
func (p *LocalFS) openSaveRoot(create bool) (*os.Root, string, func(), error) {
	if err := p.validateConfig(); err != nil {
		return nil, "", nil, err
	}

	if create {
		if err := os.MkdirAll(p.Config.SavePath, 0o755); err != nil {
			return nil, "", nil, err
		}
	}

	baseRoot, err := os.OpenRoot(p.Config.SavePath)
	if err != nil {
		return nil, "", nil, err
	}

	if p.Config.CustomPath == "" {
		return baseRoot, p.Config.SavePath, func() { _ = baseRoot.Close() }, nil
	}

	customRel := path.Clean(p.Config.CustomPath)
	if create {
		if err := baseRoot.MkdirAll(customRel, 0o755); err != nil {
			_ = baseRoot.Close()
			return nil, "", nil, err
		}
	}

	saveRoot, err := baseRoot.OpenRoot(customRel)
	if err != nil {
		_ = baseRoot.Close()
		return nil, "", nil, err
	}
	_ = baseRoot.Close()

	fullBaseDir := filepath.Join(p.Config.SavePath, filepath.FromSlash(customRel))
	return saveRoot, fullBaseDir, func() { _ = saveRoot.Close() }, nil
}

// CheckSave verifies and creates the target save directory inside SavePath.
// CheckSave 检查并在 SavePath 内创建目标保存目录。
func (p *LocalFS) CheckSave() error {
	savePath, err := p.getSavePath()
	if err != nil {
		return err
	}

	if !fileurl.IsExist(savePath) {
		_, _, closeFn, err := p.openSaveRoot(true)
		if err != nil {
			return errors.New("failed to create the save-fileurl directory")
		}
		closeFn()
	}
	if fileurl.IsPermission(savePath) {
		return errors.New("no permission to upload the save fileurl directory")
	}
	p.IsCheckSave = true
	return nil
}

func (p *LocalFS) getSavePath() (string, error) {
	if err := p.validateConfig(); err != nil {
		return "", err
	}
	if p.Config.CustomPath == "" {
		return p.Config.SavePath, nil
	}
	return util.SafeJoin(p.Config.SavePath, p.Config.CustomPath)
}

// SendFile writes a file stream strictly inside the configured LocalFS root directory.
// SendFile 将文件流严格写入配置的 LocalFS 根目录之内。
func (p *LocalFS) SendFile(fileKey string, file io.Reader, itype string, modTime time.Time) (string, error) {
	return p.writeFromReader(fileKey, file, modTime)
}

// SendContent writes byte content strictly inside the configured LocalFS root directory.
// SendContent 将字节内容严格写入配置的 LocalFS 根目录之内。
func (p *LocalFS) SendContent(fileKey string, content []byte, modTime time.Time) (string, error) {
	return p.writeFromReader(fileKey, bytes.NewReader(content), modTime)
}

// writeFromReader validates fileKey and writes content within the os.OpenRoot sandbox.
// writeFromReader 校验 fileKey 并在 os.OpenRoot 沙箱内写入文件内容。
func (p *LocalFS) writeFromReader(fileKey string, r io.Reader, modTime time.Time) (string, error) {
	if !util.ValidateSafeRelPath(fileKey) {
		return "", fmt.Errorf("invalid localfs file path: %q", fileKey)
	}
	if !p.IsCheckSave {
		if err := p.CheckSave(); err != nil {
			return "", err
		}
	}

	relKey := path.Clean(fileKey)
	saveRoot, fullBaseDir, closeFn, err := p.openSaveRoot(true)
	if err != nil {
		return "", err
	}
	defer closeFn()

	if dir := path.Dir(relKey); dir != "." && dir != "" {
		if err := saveRoot.MkdirAll(dir, 0o755); err != nil {
			return "", err
		}
	}

	out, err := saveRoot.Create(relKey)
	if err != nil {
		return "", err
	}

	if _, err := io.Copy(out, r); err != nil {
		_ = out.Close()
		return "", err
	}
	if err := out.Close(); err != nil {
		return "", err
	}

	if !modTime.IsZero() {
		_ = saveRoot.Chtimes(relKey, modTime, modTime)
	}

	return filepath.Join(fullBaseDir, filepath.FromSlash(relKey)), nil
}
