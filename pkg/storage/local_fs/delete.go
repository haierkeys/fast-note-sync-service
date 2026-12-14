package local_fs

import (
	"errors"
	"fmt"
	"os"
	"path"

	"github.com/haierkeys/fast-note-sync-service/pkg/util"
)

// Delete removes a file strictly inside the configured LocalFS root directory.
// Delete 严格在配置的 LocalFS 根目录之内删除文件。
func (p *LocalFS) Delete(fileKey string) error {
	if !util.ValidateSafeRelPath(fileKey) {
		return fmt.Errorf("invalid localfs file path: %q", fileKey)
	}

	saveRoot, _, closeFn, err := p.openSaveRoot(false)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return err
	}
	defer closeFn()

	relKey := path.Clean(fileKey)
	if err := saveRoot.Remove(relKey); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return nil
}
