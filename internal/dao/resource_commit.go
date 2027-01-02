package dao

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"

	"github.com/haierkeys/fast-note-sync-service/internal/domain"
	"github.com/haierkeys/fast-note-sync-service/internal/model"
	"github.com/haierkeys/fast-note-sync-service/pkg/timex"
	"github.com/haierkeys/fast-note-sync-service/pkg/util"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

type resourceMutation func(*gorm.DB, *resourceWrite, *domain.CommittedResource) error

func (d *Dao) commitResource(ctx context.Context, uid int64, repo daoDBCustomKey, action string, p domain.ResourceCommit, prepare func(), mutate resourceMutation) (domain.CommittedResource, error) {
	fields := []string{p.Path, p.Expected, p.Content, p.ContentHash}
	if p.OldPath != "" {
		fields = append(fields, p.OldPath)
	}
	if p.TargetExpected != "" {
		fields = append(fields, p.TargetExpected)
	}
	receipt := operationReceipt(uid, p.VaultID, p.OpID, action, p.Ctime, p.Mtime, fields...)
	var result domain.CommittedResource
	err := d.ExecuteWriteWithRetry(ctx, uid, repo, func(db *gorm.DB) error {
		if prepare != nil {
			prepare()
		}
		attemptReceipt := receipt
		var attemptResult domain.CommittedResource
		replay, err := d.commitOperation(db, repo.GetKey(uid), &attemptReceipt, func(tx *gorm.DB, w *resourceWrite) error {
			if err := mutate(tx, w, &attemptResult); err != nil {
				return err
			}
			attemptReceipt.ResourceID, attemptReceipt.LastTime, attemptReceipt.Revision = attemptResult.ID, attemptResult.LastTime, attemptResult.Revision
			return nil
		})
		if err == nil {
			attemptResult.ID, attemptResult.LastTime, attemptResult.Revision, attemptResult.Replay = attemptReceipt.ResourceID, attemptReceipt.LastTime, attemptReceipt.Revision, replay
			result = attemptResult
		}
		return err
	})
	if err != nil {
		return domain.CommittedResource{}, err
	}
	return result, nil
}

type resourceHead struct {
	ID, FID, UpdatedTimestamp, Mtime, Ctime, Size int64
	Path, PathHash, Action, ContentHash           string
}

func readFileRevision(updated, mtime int64, filePath string) (string, error) {
	body, err := os.Open(filePath)
	if err != nil {
		return "", err
	}
	rev, rerr := domain.ReadNoteRevision(updated, mtime, body)
	return rev, errors.Join(rerr, body.Close())
}

// lookupResourceRow returns the unique row matching (vault, path/pathHash), including tombstones.
func lookupResourceRow(tx *gorm.DB, table any, kind string, vault int64, path, pathHash string) (resourceHead, bool, error) {
	var rows []resourceHead
	q := tx.Model(table).Select("*").Clauses(clause.Locking{Strength: "UPDATE"}).Where("vault_id = ? AND (path_hash = ? OR path = ?)", vault, pathHash, path).Limit(2).Find(&rows)
	if q.Error != nil {
		return resourceHead{}, false, q.Error
	}
	if len(rows) == 0 {
		return resourceHead{}, false, nil
	}
	old := rows[0]
	if len(rows) != 1 || old.Path != path || old.PathHash != pathHash {
		return resourceHead{}, false, &domain.PreconditionError{
			Cause:    "ambiguous_path",
			Kind:     kind,
			Path:     path,
			PathHash: pathHash,
		}
	}
	return old, true, nil
}

func resourceLiveRevision(kind string, row resourceHead, location func(int64) string) (string, error) {
	if kind == "folder" {
		return domain.ReadNoteRevision(row.UpdatedTimestamp, row.Mtime, strings.NewReader(""))
	}
	return readFileRevision(row.UpdatedTimestamp, row.Mtime, location(row.ID))
}

func buildResourceConflict(kind, cause string, row resourceHead, revision string, location func(int64) string) *domain.PreconditionError {
	if row.Action == "delete" {
		return &domain.PreconditionError{
			Cause:       cause,
			Kind:        kind,
			Path:        row.Path,
			PathHash:    row.PathHash,
			Exists:      false,
			Deleted:     true,
			Revision:    domain.TombstoneRevision(row.UpdatedTimestamp),
			LastTime:    row.UpdatedTimestamp,
			Mtime:       row.Mtime,
			Ctime:       row.Ctime,
			Size:        row.Size,
			ContentHash: row.ContentHash,
		}
	}
	var content string
	var omitted bool
	switch kind {
	case "setting":
		if location != nil {
			content, omitted = readInlineConflictContent(location(row.ID))
		}
	case "file":
		omitted = true
	}
	return &domain.PreconditionError{
		Cause:          cause,
		Kind:           kind,
		Path:           row.Path,
		PathHash:       row.PathHash,
		Exists:         true,
		Deleted:        false,
		Revision:       revision,
		LastTime:       row.UpdatedTimestamp,
		Mtime:          row.Mtime,
		Ctime:          row.Ctime,
		Size:           row.Size,
		ContentHash:    row.ContentHash,
		Content:        content,
		ContentOmitted: omitted,
	}
}

func conditionalHead(tx *gorm.DB, table any, kind string, p domain.ResourceCommit, location func(int64) string, allowTombstoneCreate bool) (resourceHead, error) {
	old, found, err := lookupResourceRow(tx, table, kind, p.VaultID, p.Path, p.PathHash)
	if err != nil {
		return old, err
	}
	if !found {
		if p.Expected == "absent" {
			return resourceHead{}, nil
		}
		return resourceHead{}, &domain.PreconditionError{
			Cause:    "not_found",
			Kind:     kind,
			Path:     p.Path,
			PathHash: p.PathHash,
			Exists:   false,
			Deleted:  false,
			Revision: "absent",
		}
	}
	if old.Action == "delete" {
		tombRev := domain.TombstoneRevision(old.UpdatedTimestamp)
		if allowTombstoneCreate && p.Expected == tombRev {
			return old, nil
		}
		return old, buildResourceConflict(kind, "deleted", old, tombRev, location)
	}
	revision, err := resourceLiveRevision(kind, old, location)
	if errors.Is(err, os.ErrNotExist) {
		return old, &domain.PreconditionError{
			Cause:    "not_found",
			Kind:     kind,
			Path:     old.Path,
			PathHash: old.PathHash,
			Exists:   false,
			Deleted:  false,
			Revision: "absent",
		}
	}
	if err != nil {
		return old, err
	}
	if p.Expected == "absent" {
		return old, buildResourceConflict(kind, "already_exists", old, revision, location)
	}
	if revision != p.Expected {
		return old, buildResourceConflict(kind, "modified", old, revision, location)
	}
	return old, nil
}

func (r *settingRepository) CommitResource(ctx context.Context, uid int64, p domain.ResourceCommit) (domain.CommittedResource, error) {
	return r.dao.commitResource(ctx, uid, r, "SettingCommit/1", p, func() { r.setting(uid) }, func(tx *gorm.DB, w *resourceWrite, res *domain.CommittedResource) error {
		location := func(id int64) string { return filepath.Join(r.dao.GetSettingFolderPath(uid, id), "content.txt") }
		old, err := conditionalHead(tx, &model.Setting{}, "setting", p, location, true)
		if err != nil {
			return err
		}
		now := timex.Now()
		insertNew := old.ID == 0
		res.Created = insertNew || old.Action == "delete"
		res.ContentChanged = res.Created || old.ContentHash != p.ContentHash
		m := &model.Setting{ID: old.ID, VaultID: p.VaultID, Action: "modify", Rename: 0, Path: p.Path, PathHash: p.PathHash, Size: p.Size, ContentHash: p.ContentHash, Ctime: p.Ctime, Mtime: p.Mtime, UpdatedAt: now, UpdatedTimestamp: max(now.UnixMilli(), old.UpdatedTimestamp+1)}
		if res.Created {
			m.Action = "create"
		}
		if insertNew {
			m.CreatedAt = now
		}
		if err := saveResourceRow(tx, m, insertNew, false); err != nil {
			return err
		}
		newRev, err := domain.ReadNoteRevision(m.UpdatedTimestamp, m.Mtime, strings.NewReader(p.Content))
		if err != nil {
			return err
		}
		res.ID, res.LastTime, res.Revision = m.ID, m.UpdatedTimestamp, newRev
		if err := appendSettingVersion(ctx, tx, m, p.Content); err != nil {
			return err
		}
		return w.saveText(r.dao, r.dao.GetSettingFolderPath(uid, m.ID), p.Content)
	})
}

func (r *fileRepository) CommitResource(ctx context.Context, uid int64, p domain.ResourceCommit) (domain.CommittedResource, error) {
	return r.dao.commitResource(ctx, uid, r, "FileCommit/1", p, func() { r.file(uid) }, func(tx *gorm.DB, w *resourceWrite, res *domain.CommittedResource) error {
		location := func(id int64) string { return filepath.Join(r.dao.GetFileFolderPath(uid, id), "file.dat") }
		// Validate precondition BEFORE requesting attachment chunks so stale revisions
		// fail fast with ConflictSnapshot instead of wasting upload bandwidth.
		old, err := conditionalHead(tx, &model.File{}, "file", p, location, true)
		if err != nil {
			return err
		}
		if p.TempPath == "" {
			return domain.ErrUploadRequired
		}
		now := timex.Now()
		insertNew := old.ID == 0
		res.Created = insertNew || old.Action == "delete"
		m := &model.File{ID: old.ID, VaultID: p.VaultID, FID: old.FID, Action: "modify", Rename: 0, Path: p.Path, PathHash: p.PathHash, Size: p.Size, ContentHash: p.ContentHash, Ctime: p.Ctime, Mtime: p.Mtime, UpdatedAt: now, UpdatedTimestamp: max(now.UnixMilli(), old.UpdatedTimestamp+1)}
		if res.Created {
			m.Action = "create"
		}
		if insertNew {
			m.CreatedAt = now
		}
		if err := saveResourceRow(tx, m, insertNew, false); err != nil {
			return err
		}
		dstPath := location(m.ID)
		if err := w.installAttachment(p.TempPath, dstPath); err != nil {
			return err
		}
		newRev, err := readFileRevision(m.UpdatedTimestamp, m.Mtime, dstPath)
		if err != nil {
			return err
		}
		res.ID, res.LastTime, res.Revision = m.ID, m.UpdatedTimestamp, newRev
		return nil
	})
}

func (r *folderRepository) CommitResource(ctx context.Context, uid int64, p domain.ResourceCommit) (domain.CommittedResource, error) {
	return r.Dao.commitResource(ctx, uid, r, "FolderCommit/1", p, func() { r.folder(uid) }, func(tx *gorm.DB, _ *resourceWrite, res *domain.CommittedResource) error {
		_, isTombExpected := domain.ParseTombstoneRevision(p.Expected)
		if p.Expected != "absent" && !isTombExpected {
			return &domain.PreconditionError{Cause: "invalid_target", Kind: "folder", Path: p.Path, PathHash: p.PathHash}
		}
		old, err := conditionalHead(tx, &model.Folder{}, "folder", p, nil, true)
		if err != nil {
			return err
		}
		var fid int64
		if idx := strings.LastIndexByte(p.Path, '/'); idx >= 0 {
			parent := p.Path[:idx]
			parentHash := util.EncodeHash32(parent)
			row, found, err := lookupResourceRow(tx, &model.Folder{}, "folder", p.VaultID, parent, parentHash)
			if err != nil {
				return err
			}
			if !found || row.Action == "delete" {
				rev := "absent"
				if found && row.Action == "delete" {
					rev = domain.TombstoneRevision(row.UpdatedTimestamp)
				}
				return &domain.PreconditionError{
					Cause:    "parent_missing",
					Kind:     "folder",
					Path:     parent,
					PathHash: parentHash,
					Exists:   false,
					Deleted:  found && row.Action == "delete",
					Revision: rev,
					LastTime: row.UpdatedTimestamp,
				}
			}
			fid = row.ID
		}
		now := timex.Now()
		insertNew := old.ID == 0
		m := &model.Folder{ID: old.ID, VaultID: p.VaultID, FID: fid, Level: int64(strings.Count(p.Path, "/") + 1), Action: "create", Path: p.Path, PathHash: p.PathHash, Ctime: p.Ctime, Mtime: p.Mtime, UpdatedAt: now, UpdatedTimestamp: max(now.UnixMilli(), old.UpdatedTimestamp+1)}
		if insertNew {
			m.CreatedAt = now
		}
		if err := saveResourceRow(tx, m, insertNew, false); err != nil {
			return err
		}
		newRev, err := domain.ReadNoteRevision(m.UpdatedTimestamp, m.Mtime, strings.NewReader(""))
		if err != nil {
			return err
		}
		res.ID, res.LastTime, res.Revision, res.Created = m.ID, m.UpdatedTimestamp, newRev, true
		return nil
	})
}
