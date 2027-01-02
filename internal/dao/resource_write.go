package dao

import (
	"errors"
	"io"
	"os"
	"path/filepath"

	"github.com/haierkeys/fast-note-sync-service/pkg/timex"
	"go.uber.org/zap"
	"gorm.io/gorm"
)

// A resource write owns one destination file and one DB transaction. Run the
// SQL first, then atomically replace the file, keeping the previous inode
// available until COMMIT. A failed COMMIT must restore the previous bytes.
type resourceWrite struct {
	path, backup string
	recovery     *resourceRecovery
}

func (d *Dao) writeResource(db *gorm.DB, write func(*gorm.DB, *resourceWrite) error) (err error) {
	var w resourceWrite
	committed := false
	defer func() {
		if w.path == "" {
			return
		}
		if committed {
			if w.backup != "" {
				if e := os.Remove(w.backup); e != nil {
					d.Logger().Warn("remove previous resource file", zap.Error(e))
				}
			}
			return
		}
		var restoreErr error
		if w.backup != "" {
			restoreErr = os.Rename(w.backup, w.path)
		} else {
			restoreErr = os.Remove(w.path)
		}
		if restoreErr != nil {
			d.Logger().Error("failed to roll back resource file", zap.String("path", w.path), zap.String("backup", w.backup), zap.Error(restoreErr))
			err = errors.Join(err, restoreErr)
		}
	}()
	err = db.Transaction(func(tx *gorm.DB) error { return write(tx, &w) })
	committed = err == nil
	return err
}

// linkOrCopy creates a unique sibling of dst. Hard links avoid copying large
// attachments. Filesystems without hard links use a private temporary copy.
func linkOrCopy(src, dst string) (string, error) {
	info, err := os.Stat(src)
	if err != nil {
		return "", err
	}
	if !info.Mode().IsRegular() {
		return "", &os.PathError{Op: "copy", Path: src, Err: os.ErrInvalid}
	}
	tmp, err := os.CreateTemp(filepath.Dir(dst), filepath.Base(dst)+".*.tmp")
	if err != nil {
		return "", err
	}
	name := tmp.Name()
	if err = tmp.Close(); err != nil {
		_ = os.Remove(name)
		return "", err
	}
	if err = os.Remove(name); err != nil {
		return "", err
	}
	if os.Link(src, name) == nil {
		return name, nil
	}
	in, err := os.Open(src)
	if err != nil {
		return "", err
	}
	defer in.Close()
	out, err := os.OpenFile(name, os.O_WRONLY|os.O_CREATE|os.O_EXCL, info.Mode().Perm())
	if err != nil {
		return "", err
	}
	_, err = io.Copy(out, in)
	err = errors.Join(err, out.Close())
	if err != nil {
		_ = os.Remove(name)
		return "", err
	}
	return name, nil
}

func (w *resourceWrite) replace(path string, install func() error) error {
	if w.recovery != nil {
		return w.recovery.replace(path, install)
	}
	backup, err := linkOrCopy(path, path)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	if err = install(); err != nil {
		if backup != "" {
			_ = os.Remove(backup)
		}
		return err
	}
	w.path, w.backup = path, backup
	return nil
}

func (w *resourceWrite) saveText(d *Dao, folder, body string) error {
	return w.replace(filepath.Join(folder, "content.txt"), func() error { return d.SaveContentToFile(folder, "content.txt", body) })
}

// Never move the source until the destination and DB state have committed.
func (w *resourceWrite) installAttachment(src, dst string) error {
	if err := os.MkdirAll(filepath.Dir(dst), 0755); err != nil {
		return err
	}
	tmp, err := linkOrCopy(src, dst)
	if err != nil {
		return err
	}
	defer os.Remove(tmp)
	return w.replace(dst, func() error { return os.Rename(tmp, dst) })
}

// A rename only retires the source row. Its content and snapshot stay intact.
func retireSource(tx *gorm.DB, model any, id, vaultID int64, now timex.Time, fields map[string]any) error {
	if fields == nil {
		fields = make(map[string]any)
	}
	fields["action"] = "delete"
	fields["rename"] = 1
	fields["updated_timestamp"] = now.UnixMilli()
	fields["updated_at"] = now
	result := tx.Model(model).Where("id = ? AND vault_id = ? AND action <> ?", id, vaultID, "delete").Updates(fields)
	if result.Error != nil {
		return result.Error
	}
	if result.RowsAffected != 1 {
		return gorm.ErrRecordNotFound
	}
	return nil
}

// Select all fields to persist zero values while preserving creation time and
// any fields managed by a separate subsystem (e.g. note history snapshots).
func saveResourceRow(tx *gorm.DB, m any, create, rename bool, omit ...string) error {
	if create {
		return tx.Create(m).Error
	}
	q := tx.Model(m).Select("*").Omit(append(omit, "id", "created_at")...)
	if rename {
		q = q.Where("action = ?", "delete")
	}
	result := q.Updates(m)
	if result.Error != nil {
		return result.Error
	}
	if result.RowsAffected == 0 {
		// MySQL also reports zero when all assigned values are unchanged.
		if rename {
			return gorm.ErrRecordNotFound
		}
		return tx.Select("id").Take(m).Error
	}
	return nil
}
