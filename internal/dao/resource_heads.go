package dao

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/haierkeys/fast-note-sync-service/internal/domain"
	"github.com/haierkeys/fast-note-sync-service/internal/model"
	"github.com/haierkeys/fast-note-sync-service/pkg/util"
)

// GetResourceHeads returns authoritative current metadata and canonical revision tokens
// ("sha256:...", "deleted:<ts>", or "absent") for a bounded batch of normalized paths.
func (d *Dao) GetResourceHeads(ctx context.Context, uid, vaultID int64, kind string, paths []string) ([]domain.ResourceHead, error) {
	if len(paths) == 0 {
		return nil, nil
	}
	var table any
	var keyPrefix string
	var location func(int64) string

	switch kind {
	case "note":
		table = &model.Note{}
		keyPrefix = "user_"
		location = func(id int64) string { return filepath.Join(d.GetNoteFolderPath(uid, id), "content.txt") }
	case "setting":
		table = &model.Setting{}
		keyPrefix = "user_setting_"
		location = func(id int64) string { return filepath.Join(d.GetSettingFolderPath(uid, id), "content.txt") }
	case "file":
		table = &model.File{}
		keyPrefix = "user_file_"
		location = func(id int64) string { return filepath.Join(d.GetFileFolderPath(uid, id), "file.dat") }
	case "folder":
		table = &model.Folder{}
		keyPrefix = "user_folder_"
	default:
		return nil, fmt.Errorf("unsupported resource kind %q", kind)
	}

	key := fmt.Sprintf("%s%d", keyPrefix, uid)
	db := d.ResolveDB(key)
	if db == nil {
		return nil, fmt.Errorf("failed to resolve database for %s", key)
	}
	// Ensure base table exists so querying a fresh tenant returns "absent" rather than SQL no-such-table.
	switch kind {
	case "note":
		NewNoteRepository(d).(*noteRepository).note(uid)
	case "setting":
		NewSettingRepository(d).(*settingRepository).setting(uid)
	case "file":
		NewFileRepository(d).(*fileRepository).file(uid)
	case "folder":
		NewFolderRepository(d).(*folderRepository).folder(uid)
	}

	out := make([]domain.ResourceHead, 0, len(paths))
	for _, rawPath := range paths {
		p := util.NormalizePath(rawPath)
		ph := util.EncodeHash32(p)
		head := domain.ResourceHead{
			Path:     p,
			PathHash: ph,
			Exists:   false,
			Deleted:  false,
			Revision: "absent",
		}
		var rows []resourceHead
		if err := db.WithContext(ctx).Model(table).Select("*").
			Where("vault_id = ? AND (path_hash = ? OR path = ?)", vaultID, ph, p).
			Limit(2).Find(&rows).Error; err != nil {
			return nil, err
		}
		if len(rows) == 0 {
			out = append(out, head)
			continue
		}
		row := rows[0]
		if len(rows) != 1 || row.Path != p || row.PathHash != ph {
			// Ambiguous row state: leave revision empty so callers treat it as conflicted.
			head.Revision = ""
			out = append(out, head)
			continue
		}
		head.LastTime = row.UpdatedTimestamp
		head.Mtime = row.Mtime
		head.Ctime = row.Ctime
		head.Size = row.Size
		head.ContentHash = row.ContentHash
		if row.Action == "delete" {
			head.Exists = false
			head.Deleted = true
			head.Revision = domain.TombstoneRevision(row.UpdatedTimestamp)
			out = append(out, head)
			continue
		}
		var rev string
		var err error
		if kind == "setting" {
			body, readErr := os.ReadFile(location(row.ID))
			if readErr != nil {
				return nil, readErr
			}
			head.ByteHash = util.EncodeHash32Bytes(body)
			rev, err = domain.ReadNoteRevision(row.UpdatedTimestamp, row.Mtime, bytes.NewReader(body))
		} else if kind == "folder" {
			rev, err = domain.ReadNoteRevision(row.UpdatedTimestamp, row.Mtime, strings.NewReader(""))
		} else {
			rev, err = readFileRevision(row.UpdatedTimestamp, row.Mtime, location(row.ID))
			if errors.Is(err, os.ErrNotExist) {
				out = append(out, head)
				continue
			}
		}
		if err != nil {
			return nil, err
		}
		head.Exists = true
		head.Deleted = false
		head.Revision = rev
		out = append(out, head)
	}
	return out, nil
}
