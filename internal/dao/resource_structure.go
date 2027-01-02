package dao

import (
	"context"
	"path/filepath"
	"strings"

	"github.com/haierkeys/fast-note-sync-service/internal/domain"
	"github.com/haierkeys/fast-note-sync-service/internal/model"
	"github.com/haierkeys/fast-note-sync-service/pkg/timex"
	"github.com/haierkeys/fast-note-sync-service/pkg/util"
	"gorm.io/gorm"
)

func retireCommitted(tx *gorm.DB, table any, kind string, p domain.ResourceCommit, old resourceHead, minLastTime int64, out *domain.CommittedResource) error {
	out.ID, out.Ctime, out.Mtime, out.Size, out.ContentHash = old.ID, old.Ctime, old.Mtime, old.Size, old.ContentHash
	now := timex.Now()
	out.LastTime = max(now.UnixMilli(), max(old.UpdatedTimestamp+1, minLastTime))
	fields := map[string]any{"action": "delete", "updated_at": now, "updated_timestamp": out.LastTime}
	if _, folder := table.(*model.Folder); !folder && p.OldPath != "" {
		fields["rename"] = 1
	}
	result := tx.Model(table).Where("id = ? AND vault_id = ? AND action <> ? AND updated_timestamp = ?", old.ID, p.VaultID, "delete", old.UpdatedTimestamp).Updates(fields)
	if result.Error != nil {
		return result.Error
	}
	if result.RowsAffected != 1 {
		return &domain.PreconditionError{Cause: "modified", Kind: kind, Path: old.Path, PathHash: old.PathHash, Exists: true}
	}
	return nil
}

func (r *settingRepository) CommitResourceStructure(ctx context.Context, uid int64, p domain.ResourceCommit) (domain.CommittedResource, error) {
	return r.dao.commitResource(ctx, uid, r, "SettingCommitDelete/1", p, func() { r.setting(uid) }, func(tx *gorm.DB, _ *resourceWrite, res *domain.CommittedResource) error {
		if p.OldPath != "" {
			return &domain.PreconditionError{Cause: "invalid_target", Kind: "setting", Path: p.Path, PathHash: p.PathHash}
		}
		location := func(id int64) string { return filepath.Join(r.dao.GetSettingFolderPath(uid, id), "content.txt") }
		old, err := conditionalHead(tx, &model.Setting{}, "setting", p, location, false)
		if err != nil {
			return err
		}
		if err := retireCommitted(tx, &model.Setting{}, "setting", p, old, 0, res); err != nil {
			return err
		}
		res.Revision = domain.TombstoneRevision(res.LastTime)
		return nil
	})
}

func structureSource(tx *gorm.DB, table any, kind string, p domain.ResourceCommit, location func(int64) string) (domain.ResourceCommit, *resourceHead, error) {
	var dstTomb *resourceHead
	if p.OldPath != "" {
		target, found, err := lookupResourceRow(tx, table, kind, p.VaultID, p.Path, p.PathHash)
		if err != nil {
			return p, nil, err
		}
		if found {
			if target.Action == "delete" {
				tombRev := domain.TombstoneRevision(target.UpdatedTimestamp)
				if p.TargetExpected != tombRev {
					return p, nil, buildResourceConflict(kind, "target_exists", target, tombRev, location)
				}
				t := target
				dstTomb = &t
			} else {
				rev, _ := resourceLiveRevision(kind, target, location)
				return p, nil, buildResourceConflict(kind, "target_exists", target, rev, location)
			}
		} else if p.TargetExpected != "" && p.TargetExpected != "absent" {
			return p, nil, &domain.PreconditionError{
				Cause:    "not_found",
				Kind:     kind,
				Path:     p.Path,
				PathHash: p.PathHash,
				Exists:   false,
				Deleted:  false,
				Revision: "absent",
			}
		}
		p.Path, p.PathHash = p.OldPath, util.EncodeHash32(p.OldPath)
	}
	return p, dstTomb, nil
}

func (r *fileRepository) CommitResourceStructure(ctx context.Context, uid int64, p domain.ResourceCommit) (domain.CommittedResource, error) {
	return r.dao.commitResource(ctx, uid, r, "FileCommitStructure/1", p, func() { r.file(uid) }, func(tx *gorm.DB, w *resourceWrite, res *domain.CommittedResource) error {
		location := func(id int64) string { return filepath.Join(r.dao.GetFileFolderPath(uid, id), "file.dat") }
		src, dstTomb, err := structureSource(tx, &model.File{}, "file", p, location)
		if err != nil {
			return err
		}
		old, err := conditionalHead(tx, &model.File{}, "file", src, location, false)
		if err != nil {
			return err
		}
		minLast := int64(0)
		if dstTomb != nil {
			minLast = dstTomb.UpdatedTimestamp + 1
		}
		if err := retireCommitted(tx, &model.File{}, "file", p, old, minLast, res); err != nil {
			return err
		}
		if p.OldPath == "" {
			res.Revision = domain.TombstoneRevision(res.LastTime)
			return nil
		}
		now := timex.Now()
		insertNew := dstTomb == nil
		dst := &model.File{VaultID: p.VaultID, Path: p.Path, PathHash: p.PathHash, Action: "create", Rename: 0, ContentHash: old.ContentHash, Size: old.Size, Mtime: old.Mtime, Ctime: old.Ctime, UpdatedTimestamp: res.LastTime, UpdatedAt: now}
		if insertNew {
			dst.CreatedAt = now
		} else {
			dst.ID = dstTomb.ID
			dst.FID = dstTomb.FID
		}
		if err := saveResourceRow(tx, dst, insertNew, true); err != nil {
			return err
		}
		dstPath := location(dst.ID)
		if err := w.installAttachment(location(old.ID), dstPath); err != nil {
			return err
		}
		newRev, err := readFileRevision(dst.UpdatedTimestamp, dst.Mtime, dstPath)
		if err != nil {
			return err
		}
		res.ID = dst.ID
		res.Revision = newRev
		return nil
	})
}

// Only individual empty folders may be retired. Never infer recursive
// authority from the version of a single directory.
func (r *folderRepository) CommitResourceStructure(ctx context.Context, uid int64, p domain.ResourceCommit) (domain.CommittedResource, error) {
	return r.Dao.commitResource(ctx, uid, r, "FolderCommitStructure/1", p, func() { r.folder(uid) }, func(tx *gorm.DB, _ *resourceWrite, res *domain.CommittedResource) error {
		src, dstTomb, err := structureSource(tx, &model.Folder{}, "folder", p, nil)
		if err != nil {
			return err
		}
		old, err := conditionalHead(tx, &model.Folder{}, "folder", src, nil, false)
		if err != nil {
			return err
		}
		if isPathWithinPrefix(p.Path, src.Path) {
			return &domain.PreconditionError{Cause: "invalid_target", Kind: "folder", Path: p.Path, PathHash: p.PathHash, Exists: true}
		}
		notes, err := NewNoteRepository(r.Dao).ListByPathPrefixMeta(ctx, src.Path, p.VaultID, uid)
		if err != nil {
			return err
		}
		if len(notes) > 0 {
			return &domain.PreconditionError{Cause: "folder_not_empty", Kind: "folder", Path: src.Path, PathHash: src.PathHash, Exists: true, LastTime: old.UpdatedTimestamp, Mtime: old.Mtime, Ctime: old.Ctime}
		}
		files, err := NewFileRepository(r.Dao).ListByPathPrefix(ctx, src.Path, p.VaultID, uid)
		if err != nil {
			return err
		}
		if len(files) > 0 {
			return &domain.PreconditionError{Cause: "folder_not_empty", Kind: "folder", Path: src.Path, PathHash: src.PathHash, Exists: true, LastTime: old.UpdatedTimestamp, Mtime: old.Mtime, Ctime: old.Ctime}
		}
		var children []string
		prefix := strings.NewReplacer("!", "!!", "%", "!%", "_", "!_").Replace(src.Path)
		if err := tx.Model(&model.Folder{}).Where("vault_id = ? AND action <> ? AND (fid = ? OR path LIKE ? ESCAPE '!')", p.VaultID, "delete", old.ID, prefix+"/%").Limit(1).Pluck("path", &children).Error; err != nil {
			return err
		}
		if len(children) > 0 {
			return &domain.PreconditionError{Cause: "folder_not_empty", Kind: "folder", Path: src.Path, PathHash: src.PathHash, Exists: true, LastTime: old.UpdatedTimestamp, Mtime: old.Mtime, Ctime: old.Ctime}
		}
		var fid int64
		if p.OldPath != "" {
			if i := strings.LastIndexByte(p.Path, '/'); i >= 0 {
				parent := p.Path[:i]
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
		}
		minLast := int64(0)
		if dstTomb != nil {
			minLast = dstTomb.UpdatedTimestamp + 1
		}
		if err := retireCommitted(tx, &model.Folder{}, "folder", p, old, minLast, res); err != nil {
			return err
		}
		if p.OldPath == "" {
			res.Revision = domain.TombstoneRevision(res.LastTime)
			return nil
		}
		now := timex.Now()
		insertNew := dstTomb == nil
		dst := &model.Folder{VaultID: p.VaultID, Path: p.Path, PathHash: p.PathHash, FID: fid, Level: int64(strings.Count(p.Path, "/") + 1), Action: "create", Mtime: old.Mtime, Ctime: old.Ctime, UpdatedTimestamp: res.LastTime, UpdatedAt: now}
		if insertNew {
			dst.CreatedAt = now
		} else {
			dst.ID = dstTomb.ID
		}
		if err := saveResourceRow(tx, dst, insertNew, true); err != nil {
			return err
		}
		newRev, err := domain.ReadNoteRevision(dst.UpdatedTimestamp, dst.Mtime, strings.NewReader(""))
		if err != nil {
			return err
		}
		res.ID = dst.ID
		res.Revision = newRev
		return nil
	})
}
