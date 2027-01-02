package dao

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"time"

	"github.com/haierkeys/fast-note-sync-service/internal/model"
	"gorm.io/gorm"
)

// The marker IS the previous inode (or a private copy). A .new marker
// represents an absent destination. The name encodes only server-generated
// identifiers, never a caller-provided path. Exactly one file per command.
var (
	recoveryTenant = regexp.MustCompile("^user_(file_|setting_)?([0-9]+)$")
	recoveryTarget = regexp.MustCompile("^(note/n_|setting/s_|file/f_)([0-9]+)/(content[.]txt|file[.]dat)$")
	recoveryName   = regexp.MustCompile("^([nsf])_([0-9]+)[.]([a-f0-9]{64})[.](old|new)$")
)

type resourceRecovery struct {
	root, op, marker string
}

func recoveryRoot(key string) string {
	if m := recoveryTenant.FindStringSubmatch(key); m != nil {
		return filepath.Join("storage", "vault", "u_"+m[2], ".resource-recovery-"+key)
	}
	return ""
}

// A database commit error can mean the commit succeeded but its reply was
// lost. Check the receipt using a fresh context after the transaction closes.
func (d *Dao) writeRecoverableResource(db *gorm.DB, key, op string, write func(*gorm.DB, *resourceWrite) error) (err error) {
	completed := false
	rec := resourceRecovery{root: recoveryRoot(key), op: op}
	defer func() {
		if rec.marker == "" {
			return
		}
		if err == nil && completed {
			err = discardMarker(rec.marker)
			return
		}
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		err = errors.Join(err, recoverMarker(db.WithContext(ctx), rec.marker))
	}()
	err = db.Transaction(func(tx *gorm.DB) error { return write(tx, &resourceWrite{recovery: &rec}) })
	completed = true
	return err
}

func syncRecoveryPath(path string) error {
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()
	if runtime.GOOS == "windows" {
		info, err := f.Stat()
		if err != nil || info.IsDir() {
			return err
		}
	}
	return f.Sync()
}

func discardMarker(marker string) error {
	if err := os.Remove(marker); err != nil {
		return err
	}
	return syncRecoveryPath(filepath.Dir(marker))
}

func (r *resourceRecovery) replace(path string, install func() error) error {
	if r.root == "" || r.marker != "" {
		return fmt.Errorf("invalid recoverable resource write")
	}
	rel, err := filepath.Rel(filepath.Dir(r.root), path)
	if err != nil {
		return err
	}
	m := recoveryTarget.FindStringSubmatch(filepath.ToSlash(rel))
	if m == nil || (m[1] == "file/f_") != (m[3] == "file.dat") {
		return fmt.Errorf("unexpected recovery target %q", rel)
	}
	prefix := m[1][len(m[1])-2:] + m[2] + "." + r.op + "."
	if !recoveryName.MatchString(prefix+"new") || !validMarkerKind(r.root, prefix[:1]) {
		return fmt.Errorf("invalid recovery key")
	}
	if err := os.MkdirAll(r.root, 0700); err != nil {
		return err
	}
	// A failed cleanup may leave an older uncommitted marker behind.
	// Never let a later write make that old rollback destructive.
	entries, err := os.ReadDir(r.root)
	if err != nil {
		return err
	}
	targetPrefix := strings.SplitN(prefix, ".", 2)[0] + "."
	for _, entry := range entries {
		if strings.HasPrefix(entry.Name(), targetPrefix) {
			return fmt.Errorf("unresolved resource marker %s", entry.Name())
		}
	}
	if err := syncRecoveryPath(filepath.Dir(r.root)); err != nil {
		return err
	}
	tmp, err := linkOrCopy(path, filepath.Join(r.root, "previous"))
	mode := "old"
	if errors.Is(err, os.ErrNotExist) {
		f, e := os.CreateTemp(r.root, "create.*.tmp")
		if e != nil {
			return e
		}
		tmp, err, mode = f.Name(), f.Close(), "new"
	}
	if err != nil {
		return err
	}
	defer os.Remove(tmp)
	if err := syncRecoveryPath(tmp); err != nil {
		return err
	}
	marker := filepath.Join(r.root, prefix+mode)
	if _, err := os.Lstat(marker); !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("unresolved resource marker %s", marker)
	}
	if err := os.Rename(tmp, marker); err != nil {
		return err
	}
	r.marker = marker
	if err := syncRecoveryPath(r.root); err != nil {
		return err
	}
	if err := install(); err != nil {
		return err
	}
	if err := syncRecoveryPath(path); err != nil {
		return err
	}
	// Persist newly created parent directories up to the tenant root.
	for dir := filepath.Dir(path); ; dir = filepath.Dir(dir) {
		if err := syncRecoveryPath(dir); err != nil {
			return err
		}
		if dir == filepath.Dir(r.root) {
			return nil
		}
	}
}

func recoverResources(db *gorm.DB, key string) error {
	root := recoveryRoot(key)
	if root == "" {
		return nil
	}
	entries, err := os.ReadDir(root)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	for _, e := range entries {
		path := filepath.Join(root, e.Name())
		if strings.HasSuffix(e.Name(), ".tmp") {
			// Temporary files were never published as intents.
			if err := os.Remove(path); err != nil {
				return err
			}
			continue
		}
		if err := recoverMarker(db, path); err != nil {
			return err
		}
	}
	return nil
}

func validMarkerKind(root, kind string) bool {
	key := strings.TrimPrefix(filepath.Base(root), ".resource-recovery-")
	m := recoveryTenant.FindStringSubmatch(key)
	return m != nil && ((kind == "f" && m[1] == "file_") || (kind == "n" && m[1] == "") || (kind == "s" && m[1] == "setting_"))
}

func recoverMarker(db *gorm.DB, marker string) error {
	m := recoveryName.FindStringSubmatch(filepath.Base(marker))
	info, err := os.Lstat(marker)
	if err != nil {
		return err
	}
	if m == nil || !validMarkerKind(filepath.Dir(marker), m[1]) || !info.Mode().IsRegular() {
		return fmt.Errorf("invalid resource marker %s", marker)
	}
	root := filepath.Dir(filepath.Dir(marker))
	kind, name := "note", "content.txt"
	switch m[1] {
	case "s":
		kind = "setting"
	case "f":
		kind, name = "file", "file.dat"
	}
	target := filepath.Join(root, kind, m[1]+"_"+m[2], name)
	var count int64
	if err := db.Model(&model.OperationReceipt{}).Where("operation_key = ? AND kind = ? AND resource_id = ?", m[3], kind, m[2]).Count(&count).Error; err != nil {
		return err
	}
	if count != 0 {
		return discardMarker(marker)
	}
	if m[4] == "new" {
		if err := os.Remove(target); err != nil {
			if errors.Is(err, os.ErrNotExist) {
				return discardMarker(marker)
			}
			return err
		}
	} else {
		// Never consume the backup until the repair has itself been flushed.
		tmp, err := linkOrCopy(marker, target)
		if err != nil {
			return err
		}
		defer os.Remove(tmp)
		if err := syncRecoveryPath(tmp); err != nil {
			return err
		}
		if err := os.Rename(tmp, target); err != nil {
			return err
		}
	}
	if err := syncRecoveryPath(filepath.Dir(target)); err != nil {
		return err
	}
	return discardMarker(marker)
}
