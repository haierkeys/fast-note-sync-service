package service

import (
	"context"

	"github.com/haierkeys/fast-note-sync-service/internal/domain"
	"github.com/haierkeys/fast-note-sync-service/internal/dto"
	"github.com/haierkeys/fast-note-sync-service/pkg/code"
)

type NoteStructureService interface {
	CommitStructure(context.Context, int64, *dto.StructureCommitRequest) (*dto.NoteDTO, bool, error)
}

func (s *noteService) CommitStructure(ctx context.Context, uid int64, p *dto.StructureCommitRequest) (*dto.NoteDTO, bool, error) {
	repo, ok := s.noteRepo.(domain.NoteStructureRepository)
	if !ok {
		return nil, false, code.ErrorDBQuery
	}
	cmd, unlock, err := prepareStructure(ctx, uid, p, s.vaultService, s.kmu, "modify_or_create")
	if err != nil {
		return nil, false, err
	}
	defer unlock()
	source, result, replay, err := repo.CommitStructure(ctx, uid, p.ClientOpID, p.BaseHash, p.OldPath, cmd.TargetExpected, domain.Note{Path: p.Path, PathHash: cmd.PathHash, VaultID: cmd.VaultID, ClientName: s.clientName, ClientType: s.clientType, ClientVersion: s.clientVer})
	if err != nil {
		return nil, false, err
	}
	if !replay {
		if p.OldPath == "" {
			s.afterNoteDelete(context.WithoutCancel(ctx), uid, result)
		} else {
			s.afterNoteRename(context.WithoutCancel(ctx), uid, source, result)
		}
	}
	return s.domainToDTO(result), replay, nil
}
