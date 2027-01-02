package service

import (
	"context"
	"fmt"
	"regexp"

	"github.com/haierkeys/fast-note-sync-service/internal/domain"
	"github.com/haierkeys/fast-note-sync-service/internal/dto"
	"github.com/haierkeys/fast-note-sync-service/pkg/code"
	"github.com/haierkeys/fast-note-sync-service/pkg/util"
)

type NoteCommitService interface {
	CommitNote(context.Context, int64, *dto.NoteModifyOrCreateRequest) (note *dto.NoteDTO, replay bool, err error)
}

var operationID = regexp.MustCompile(`^[A-Za-z0-9_.:-]{1,128}$`)
var noteBase = regexp.MustCompile(`^(absent|deleted:[1-9][0-9]{0,18}|sha256:[0-9a-f]{64})$`)
var targetBase = regexp.MustCompile(`^(|absent|deleted:[1-9][0-9]{0,18})$`)

func (s *noteService) CommitNote(ctx context.Context, uid int64, p *dto.NoteModifyOrCreateRequest) (*dto.NoteDTO, bool, error) {
	if !operationID.MatchString(p.ClientOpID) || !noteBase.MatchString(p.BaseHash) || p.Vault == "" || p.BaseHashMissing || p.IsConflictResolved || p.CreateOnly ||
		!validVaultPath(p.Path) || p.Path != util.NormalizePath(p.Path) || p.Ctime <= 0 || p.Mtime <= 0 ||
		p.ContentHash != util.EncodeHash32(p.Content) {
		return nil, false, code.ErrorInvalidParams
	}
	hash := util.EncodeHash32(p.Path)
	if p.PathHash != "" && hash != p.PathHash {
		return nil, false, code.ErrorInvalidParams
	}
	repo, ok := s.noteRepo.(domain.NoteCommitRepository)
	if !ok {
		return nil, false, code.ErrorDBQuery
	}
	vaultID, err := s.vaultService.MustGetID(ctx, uid, p.Vault)
	if err != nil {
		return nil, false, err
	}
	releaseOp := s.kmu.Lock(fmt.Sprintf("commit_%d_%d_%s", uid, vaultID, p.ClientOpID))
	defer releaseOp()
	unlock := s.kmu.Lock(fmt.Sprintf("modify_or_create_%d_%d_%s", uid, vaultID, hash))
	defer unlock()
	note, replay, err := repo.CommitNote(ctx, uid, p.ClientOpID, p.BaseHash, domain.Note{
		VaultID: vaultID, Path: p.Path, PathHash: hash, Content: p.Content, ContentHash: p.ContentHash,
		Size: int64(len(p.Content)), Ctime: p.Ctime, Mtime: p.Mtime,
		ClientType: s.clientType, ClientName: s.clientName, ClientVersion: s.clientVer,
	})
	if err != nil {
		return nil, false, err
	}
	if !replay {
		s.afterNoteWrite(uid, note, p.Content)
	}
	return s.domainToDTO(note), replay, nil
}

// Only committed first writes produce downstream work, never ACK replays.
func (s *noteService) afterNoteWrite(uid int64, n *domain.Note, content string) {
	vaultID := n.VaultID
	if s.syncLogService != nil {
		action, fields := domain.SyncLogActionModify, "content,mtime"
		if n.Action == domain.NoteActionCreate {
			action, fields = domain.SyncLogActionCreate, ""
		}
		s.syncLogService.Log(uid, vaultID, domain.SyncLogTypeNote, action, fields, n.Path, n.PathHash, s.clientType, s.clientName, s.clientVer, n.Size)
	}
	if s.folderService != nil {
		go s.folderService.SyncResourceFID(context.Background(), uid, vaultID, []int64{n.ID}, nil)
	}
	go s.CountSizeSum(context.Background(), vaultID, uid)
	go s.UpdateNoteLinks(context.Background(), n.ID, content, vaultID, uid)
	go s.UpdateNoteTags(context.Background(), n.ID, content, vaultID, uid)
	NoteHistoryDelayPush(n.ID, uid)
	if s.backupService != nil {
		go s.backupService.NotifyUpdated(uid)
	}
	if s.gitSyncService != nil {
		go s.gitSyncService.NotifyUpdated(uid, vaultID)
	}
}
