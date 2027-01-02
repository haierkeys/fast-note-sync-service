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
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

func (r *noteRepository) installNote(tx *gorm.DB, w *resourceWrite, uid int64, m *model.Note, body string, create, rename bool, expectedRev ...int64) error {
	// Keep the HTTP OCC counter monotonic for both legacy and v3 writes.
	// A stale precondition must fail inside this transaction before replacing the file.
	if create {
		m.Rev = 1
	} else {
		q := tx.Model(&model.Note{}).Where("id = ? AND vault_id = ?", m.ID, m.VaultID)
		if len(expectedRev) > 0 {
			q = q.Where("rev = ?", expectedRev[0])
		}
		res := q.UpdateColumn("rev", gorm.Expr("rev + 1"))
		if res.Error != nil {
			return res.Error
		}
		if res.RowsAffected != 1 {
			if len(expectedRev) > 0 {
				return domain.ErrNoteRevisionConflict
			}
			return gorm.ErrRecordNotFound
		}
		if err := tx.Model(&model.Note{}).Where("id = ?", m.ID).Pluck("rev", &m.Rev).Error; err != nil {
			return err
		}
	}

	if err := saveResourceRow(tx, m, create, rename, "content_last_snapshot", "content_last_snapshot_hash"); err != nil {
		return err
	}
	return w.saveText(r.dao, r.dao.GetNoteFolderPath(uid, m.ID), body)
}

func readInlineConflictContent(path string) (string, bool) {
	info, err := os.Stat(path)
	if err != nil {
		return "", true
	}
	if info.Size() > domain.ConflictInlineContentLimit {
		return "", true
	}
	b, err := os.ReadFile(path)
	if err != nil {
		return "", true
	}
	return string(b), false
}

func (r *noteRepository) CommitNote(ctx context.Context, uid int64, opID, expected string, n domain.Note) (*domain.Note, bool, error) {
	receipt := operationReceipt(uid, n.VaultID, opID, "NoteCommit/1", n.Ctime, n.Mtime, n.Path, expected, n.Content)
	var replay bool
	err := r.dao.ExecuteWriteWithRetry(ctx, uid, r, func(db *gorm.DB) error {
		r.note(uid)
		attemptNote := n
		attemptReceipt := receipt
		var m *model.Note
		attemptReplay, err := r.dao.commitOperation(db, r.GetKey(uid), &attemptReceipt, func(tx *gorm.DB, w *resourceWrite) error {
			var rows []model.Note
			if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("vault_id = ? AND (path_hash = ? OR path = ?)", attemptNote.VaultID, attemptNote.PathHash, attemptNote.Path).Limit(2).Find(&rows).Error; err != nil {
				return err
			}
			now := timex.Now()
			create := len(rows) == 0
			attemptNote.Action, attemptNote.Version, attemptNote.UpdatedTimestamp = domain.NoteActionCreate, 1, now.UnixMilli()
			if create {
				if expected != "absent" {
					return &domain.PreconditionError{
						Cause:    "not_found",
						Kind:     "note",
						Path:     attemptNote.Path,
						PathHash: attemptNote.PathHash,
						Exists:   false,
						Deleted:  false,
						Revision: "absent",
					}
				}
			} else {
				old := rows[0]
				if len(rows) != 1 || old.Path != attemptNote.Path || old.PathHash != attemptNote.PathHash {
					return &domain.PreconditionError{
						Cause:    "ambiguous_path",
						Kind:     "note",
						Path:     attemptNote.Path,
						PathHash: attemptNote.PathHash,
					}
				}
				if old.Action == "delete" {
					tombRev := domain.TombstoneRevision(old.UpdatedTimestamp)
					if expected != tombRev {
						return &domain.PreconditionError{
							Cause:       "deleted",
							Kind:        "note",
							Path:        old.Path,
							PathHash:    old.PathHash,
							Exists:      false,
							Deleted:     true,
							Revision:    tombRev,
							LastTime:    old.UpdatedTimestamp,
							Mtime:       old.Mtime,
							Ctime:       old.Ctime,
							Size:        old.Size,
							ContentHash: old.ContentHash,
						}
					}
					attemptNote.ID, attemptNote.FID, attemptNote.Version, attemptNote.Action, attemptNote.Rename = old.ID, old.FID, old.Version+1, domain.NoteActionCreate, 0
					attemptNote.UpdatedTimestamp = max(attemptNote.UpdatedTimestamp, old.UpdatedTimestamp+1)
				} else {
					contentPath := filepath.Join(r.dao.GetNoteFolderPath(uid, old.ID), "content.txt")
					body, err := os.Open(contentPath)
					if errors.Is(err, os.ErrNotExist) {
						return &domain.PreconditionError{
							Cause:    "not_found",
							Kind:     "note",
							Path:     old.Path,
							PathHash: old.PathHash,
							Exists:   false,
							Deleted:  false,
							Revision: "absent",
						}
					}
					if err != nil {
						return err
					}
					revision, err := domain.ReadNoteRevision(old.UpdatedTimestamp, old.Mtime, body)
					if err = errors.Join(err, body.Close()); err != nil {
						return err
					}
					if expected == "absent" || revision != expected {
						cause := "modified"
						if expected == "absent" {
							cause = "already_exists"
						}
						content, omitted := readInlineConflictContent(contentPath)
						return &domain.PreconditionError{
							Cause:          cause,
							Kind:           "note",
							Path:           old.Path,
							PathHash:       old.PathHash,
							Exists:         true,
							Deleted:        false,
							Revision:       revision,
							LastTime:       old.UpdatedTimestamp,
							Mtime:          old.Mtime,
							Ctime:          old.Ctime,
							Size:           old.Size,
							ContentHash:    old.ContentHash,
							Content:        content,
							ContentOmitted: omitted,
						}
					}
					attemptNote.ID, attemptNote.FID, attemptNote.Version, attemptNote.Action = old.ID, old.FID, old.Version+1, domain.NoteActionModify
					attemptNote.UpdatedTimestamp = max(attemptNote.UpdatedTimestamp, old.UpdatedTimestamp+1)
				}
			}
			m = r.toModel(&attemptNote)
			m.Content = ""
			m.UpdatedAt = now
			if create {
				m.CreatedAt = now
			}
			if err := r.installNote(tx, w, uid, m, attemptNote.Content, create, false); err != nil {
				return err
			}
			newRev, err := domain.ReadNoteRevision(m.UpdatedTimestamp, m.Mtime, strings.NewReader(attemptNote.Content))
			if err != nil {
				return err
			}
			attemptNote.ID = m.ID
			attemptNote.Revision = newRev
			attemptReceipt.ResourceID, attemptReceipt.Version, attemptReceipt.LastTime, attemptReceipt.Revision = m.ID, m.Version, m.UpdatedTimestamp, newRev
			return nil
		})
		if err != nil {
			return err
		}
		n = attemptNote
		receipt = attemptReceipt
		replay = attemptReplay
		if !replay {
			r.upsertFTS(m, n.Content, uid)
		}
		return nil
	})
	if err != nil {
		return nil, false, err
	}
	if replay {
		n.ID, n.Version, n.UpdatedTimestamp, n.Revision = receipt.ResourceID, receipt.Version, receipt.LastTime, receipt.Revision
	}
	return &n, replay, nil
}
