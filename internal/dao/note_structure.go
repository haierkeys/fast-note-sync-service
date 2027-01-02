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
	"gorm.io/gorm/clause"
)

func (r *noteRepository) CommitStructure(ctx context.Context, uid int64, opID, expected, oldPath, targetExpected string, target domain.Note) (*domain.Note, *domain.Note, bool, error) {
	sourcePath := target.Path
	rename := oldPath != ""
	if rename {
		sourcePath = oldPath
	}
	fpFields := []string{target.Path, oldPath, expected}
	if targetExpected != "" {
		fpFields = append(fpFields, targetExpected)
	}
	receipt := operationReceipt(uid, target.VaultID, opID, "NoteCommitStructure/1", 0, 0, fpFields...)
	var source *domain.Note
	var replay bool
	err := r.dao.ExecuteWriteWithRetry(ctx, uid, r, func(db *gorm.DB) error {
		r.note(uid)
		attemptTarget := target
		attemptReceipt := receipt
		var attemptSource *domain.Note
		attemptReplay, err := r.dao.commitOperation(db, r.GetKey(uid), &attemptReceipt, func(tx *gorm.DB, w *resourceWrite) error {
			var rows []model.Note
			hash := util.EncodeHash32(sourcePath)
			if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("vault_id = ? AND (path_hash = ? OR path = ?)", attemptTarget.VaultID, hash, sourcePath).Limit(2).Find(&rows).Error; err != nil {
				return err
			}
			if len(rows) == 0 {
				return &domain.PreconditionError{
					Cause:    "not_found",
					Kind:     "note",
					Path:     sourcePath,
					PathHash: hash,
					Exists:   false,
					Deleted:  false,
					Revision: "absent",
				}
			}
			if len(rows) != 1 || rows[0].Path != sourcePath || rows[0].PathHash != hash {
				return &domain.PreconditionError{
					Cause:    "ambiguous_path",
					Kind:     "note",
					Path:     sourcePath,
					PathHash: hash,
				}
			}
			if rows[0].Action == "delete" {
				return &domain.PreconditionError{
					Cause:       "deleted",
					Kind:        "note",
					Path:        rows[0].Path,
					PathHash:    rows[0].PathHash,
					Exists:      false,
					Deleted:     true,
					Revision:    domain.TombstoneRevision(rows[0].UpdatedTimestamp),
					LastTime:    rows[0].UpdatedTimestamp,
					Mtime:       rows[0].Mtime,
					Ctime:       rows[0].Ctime,
					Size:        rows[0].Size,
					ContentHash: rows[0].ContentHash,
				}
			}
			var dstTomb *model.Note
			if rename {
				var dstRows []model.Note
				if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("vault_id = ? AND (path_hash = ? OR path = ?)", attemptTarget.VaultID, attemptTarget.PathHash, attemptTarget.Path).Limit(2).Find(&dstRows).Error; err != nil {
					return err
				}
				if len(dstRows) > 1 || (len(dstRows) == 1 && (dstRows[0].Path != attemptTarget.Path || dstRows[0].PathHash != attemptTarget.PathHash)) {
					return &domain.PreconditionError{
						Cause:    "ambiguous_path",
						Kind:     "note",
						Path:     attemptTarget.Path,
						PathHash: attemptTarget.PathHash,
					}
				}
				if len(dstRows) == 1 {
					dst := dstRows[0]
					if dst.Action == "delete" {
						tombRev := domain.TombstoneRevision(dst.UpdatedTimestamp)
						if targetExpected != tombRev {
							return &domain.PreconditionError{
								Cause:       "target_exists",
								Kind:        "note",
								Path:        dst.Path,
								PathHash:    dst.PathHash,
								Exists:      false,
								Deleted:     true,
								Revision:    tombRev,
								LastTime:    dst.UpdatedTimestamp,
								Mtime:       dst.Mtime,
								Ctime:       dst.Ctime,
								Size:        dst.Size,
								ContentHash: dst.ContentHash,
							}
						}
						dstTomb = &dst
					} else {
						dstPath := filepath.Join(r.dao.GetNoteFolderPath(uid, dst.ID), "content.txt")
						dstRev, _ := readFileRevision(dst.UpdatedTimestamp, dst.Mtime, dstPath)
						content, omitted := readInlineConflictContent(dstPath)
						return &domain.PreconditionError{
							Cause:          "target_exists",
							Kind:           "note",
							Path:           dst.Path,
							PathHash:       dst.PathHash,
							Exists:         true,
							Deleted:        false,
							Revision:       dstRev,
							LastTime:       dst.UpdatedTimestamp,
							Mtime:          dst.Mtime,
							Ctime:          dst.Ctime,
							Size:           dst.Size,
							ContentHash:    dst.ContentHash,
							Content:        content,
							ContentOmitted: omitted,
						}
					}
				} else if targetExpected != "" && targetExpected != "absent" {
					return &domain.PreconditionError{
						Cause:    "not_found",
						Kind:     "note",
						Path:     attemptTarget.Path,
						PathHash: attemptTarget.PathHash,
						Exists:   false,
						Deleted:  false,
						Revision: "absent",
					}
				}
			}
			src, err := r.toDomain(&rows[0], uid)
			if err != nil {
				return err
			}
			revision, err := domain.ReadNoteRevision(src.UpdatedTimestamp, src.Mtime, strings.NewReader(src.Content))
			if err != nil {
				return err
			}
			if revision != expected {
				content, omitted := src.Content, false
				if len(content) > domain.ConflictInlineContentLimit {
					content, omitted = "", true
				}
				return &domain.PreconditionError{
					Cause:          "modified",
					Kind:           "note",
					Path:           src.Path,
					PathHash:       src.PathHash,
					Exists:         true,
					Deleted:        false,
					Revision:       revision,
					LastTime:       src.UpdatedTimestamp,
					Mtime:          src.Mtime,
					Ctime:          src.Ctime,
					Size:           src.Size,
					ContentHash:    src.ContentHash,
					Content:        content,
					ContentOmitted: omitted,
				}
			}
			attemptSource = src
			now := timex.Now()
			src.Action = domain.NoteActionDelete
			src.Rename = 0
			if rename {
				src.Rename = 1
			}
			src.UpdatedTimestamp = max(src.UpdatedTimestamp+1, now.UnixMilli())
			if dstTomb != nil {
				src.UpdatedTimestamp = max(src.UpdatedTimestamp, dstTomb.UpdatedTimestamp+1)
			}
			src.ClientName, src.ClientType, src.ClientVersion = attemptTarget.ClientName, attemptTarget.ClientType, attemptTarget.ClientVersion
			retired := tx.Model(&model.Note{}).Where("id = ? AND vault_id = ? AND action <> ? AND version = ? AND updated_timestamp = ?", src.ID, src.VaultID, "delete", src.Version, rows[0].UpdatedTimestamp).Updates(map[string]any{
				"action": "delete", "rev": gorm.Expr("rev + 1"), "rename": src.Rename, "updated_timestamp": src.UpdatedTimestamp, "updated_at": now, "client_name": src.ClientName, "client_type": src.ClientType, "client_version": src.ClientVersion})
			if retired.Error != nil {
				return retired.Error
			}
			if retired.RowsAffected != 1 {
				return &domain.PreconditionError{Cause: "modified", Kind: "note", Path: src.Path, PathHash: src.PathHash, Exists: true}
			}
			if rename {
				attemptTarget.Action = domain.NoteActionCreate
				attemptTarget.Content, attemptTarget.ContentHash, attemptTarget.Size = src.Content, src.ContentHash, int64(len(src.Content))
				attemptTarget.Version, attemptTarget.UpdatedTimestamp, attemptTarget.Mtime, attemptTarget.Ctime = src.Version+1, src.UpdatedTimestamp, src.Mtime, src.Ctime
				createDst := dstTomb == nil
				if dstTomb != nil {
					attemptTarget.ID = dstTomb.ID
					attemptTarget.FID = dstTomb.FID
					attemptTarget.Version = max(attemptTarget.Version, dstTomb.Version+1)
				}
				row := r.toModel(&attemptTarget)
				row.Content = ""
				row.UpdatedAt = now
				if createDst {
					row.CreatedAt = now
				}
				if err := r.installNote(tx, w, uid, row, attemptTarget.Content, createDst, true); err != nil {
					return err
				}
				newRev, err := domain.ReadNoteRevision(attemptTarget.UpdatedTimestamp, attemptTarget.Mtime, strings.NewReader(attemptTarget.Content))
				if err != nil {
					return err
				}
				attemptTarget.ID = row.ID
				attemptTarget.Revision = newRev
			} else {
				attemptTarget = *src
				attemptTarget.Revision = domain.TombstoneRevision(attemptTarget.UpdatedTimestamp)
			}
			attemptReceipt.ResourceID, attemptReceipt.Version, attemptReceipt.LastTime, attemptReceipt.Revision = attemptTarget.ID, attemptTarget.Version, attemptTarget.UpdatedTimestamp, attemptTarget.Revision
			return nil
		})
		if err != nil {
			return err
		}
		source = attemptSource
		target = attemptTarget
		receipt = attemptReceipt
		replay = attemptReplay
		if !replay {
			r.upsertFTS(r.toModel(source), source.Content, uid)
			if rename {
				r.upsertFTS(r.toModel(&target), target.Content, uid)
			}
		}
		return nil
	})
	if err != nil {
		return nil, nil, false, err
	}
	if replay {
		target.ID, target.Version, target.UpdatedTimestamp, target.Revision = receipt.ResourceID, receipt.Version, receipt.LastTime, receipt.Revision
	}
	return source, &target, replay, nil
}
