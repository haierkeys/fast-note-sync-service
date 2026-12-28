package service

import (
	"context"
	"errors"
	"strings"

	"github.com/haierkeys/fast-note-sync-service/internal/domain"
	"github.com/haierkeys/fast-note-sync-service/internal/dto"
	pkgapp "github.com/haierkeys/fast-note-sync-service/pkg/app"
	"github.com/haierkeys/fast-note-sync-service/pkg/code"
	"github.com/haierkeys/fast-note-sync-service/pkg/timex"
	"github.com/haierkeys/fast-note-sync-service/pkg/util"
	"github.com/sergi/go-diff/diffmatchpatch"
)

// SettingHistoryService is an optional capability of the tenant-scoped setting service.
type SettingHistoryService interface {
	History(context.Context, int64, string, int64) (*dto.SettingHistoryDTO, error)
	Histories(context.Context, int64, *dto.SettingHistoryListRequest, *pkgapp.Pager) ([]*dto.SettingHistoryNoContentDTO, int64, error)
	RestoreHistory(context.Context, int64, *dto.SettingHistoryRestoreRequest) (*dto.SettingDTO, error)
}

func (s *settingService) historyContext(ctx context.Context) context.Context {
	keep := 8
	disabled := false
	if s.config != nil {
		cfg := s.config.App
		disabled = cfg.SettingHistoryEnabled != nil && !*cfg.SettingHistoryEnabled
		if cfg.SettingHistoryKeepVersions != nil && *cfg.SettingHistoryKeepVersions >= 0 {
			keep = *cfg.SettingHistoryKeepVersions
		}
	}
	return domain.WithHistoryAuthor(ctx, domain.HistoryAuthor{ClientName: s.clientName, ClientType: s.clientType, ClientVersion: s.clientVer, Keep: keep, Disabled: disabled})
}

func (s *settingService) historyStore(ctx context.Context, uid int64, vault string) (domain.SettingHistoryRepository, int64, error) {
	if uid <= 0 || !util.ValidateVaultName(vault) {
		return nil, 0, code.ErrorInvalidParams
	}
	repo, ok := s.settingRepo.(domain.SettingHistoryRepository)
	if !ok {
		return nil, 0, code.ErrorDBQuery
	}
	id, err := s.vaultService.MustGetID(ctx, uid, vault)
	if err != nil || id <= 0 {
		return nil, 0, code.ErrorVaultNotFound
	}
	return repo, id, nil
}

func (s *settingService) selectedHistory(ctx context.Context, uid int64, vault string, id int64) (*domain.SettingHistory, *domain.Setting, string, error) {
	repo, vid, err := s.historyStore(ctx, uid, vault)
	if err != nil {
		return nil, nil, "", err
	}
	h, err := repo.SettingVersion(ctx, uid, vid, id)
	if err != nil || h == nil || h.ID != id || h.VaultID != vid || !validVaultPath(h.Path) || h.PathHash != util.EncodeHash32(h.Path) || !util.SettingHashMatches("", h.Content, h.ContentHash) || h.Size != int64(len(h.Content)) {
		return nil, nil, "", code.ErrorHistoryNotFound
	}
	current, err := s.settingRepo.GetByPathHash(ctx, h.PathHash, vid, uid)
	if err != nil || current == nil || current.VaultID != vid || current.ID != h.SettingID || current.Path != h.Path || current.IsDeleted() {
		return nil, nil, "", code.ErrorSettingNotFound
	}
	rev, err := domain.ReadNoteRevision(current.UpdatedTimestamp, current.Mtime, strings.NewReader(current.Content))
	return h, current, rev, err
}

func (s *settingService) History(ctx context.Context, uid int64, vault string, id int64) (*dto.SettingHistoryDTO, error) {
	h, _, revision, err := s.selectedHistory(ctx, uid, vault, id)
	if err != nil {
		return nil, err
	}
	repo := s.settingRepo.(domain.SettingHistoryRepository)
	var prev string
	if h.Version > 1 {
		if old, e := repo.PreviousSettingVersion(ctx, uid, h); e == nil && old != nil && old.VaultID == h.VaultID && old.SettingID == h.SettingID && old.Path == h.Path {
			prev = old.Content
		}
	}
	// Keep the diff bounded. Large files retain both full sides without running a quadratic comparison.
	var diffs []diffmatchpatch.Diff
	if len(prev)+len(h.Content) > 512*1024 {
		diffs = []diffmatchpatch.Diff{{Type: diffmatchpatch.DiffDelete, Text: prev}, {Type: diffmatchpatch.DiffInsert, Text: h.Content}}
	} else {
		diffs = diffmatchpatch.New().DiffMain(prev, h.Content, false)
	}
	return &dto.SettingHistoryDTO{BaseHash: revision, ID: h.ID, SettingID: h.SettingID, VaultID: h.VaultID, Path: h.Path, PathHash: h.PathHash, Diffs: diffs, Content: h.Content, ContentHash: h.ContentHash, Size: h.Size, ClientName: h.ClientName, ClientType: h.ClientType, ClientVersion: h.ClientVersion, Version: h.Version, CreatedAt: timex.Time(h.CreatedAt)}, nil
}

func (s *settingService) Histories(ctx context.Context, uid int64, p *dto.SettingHistoryListRequest, pager *pkgapp.Pager) ([]*dto.SettingHistoryNoContentDTO, int64, error) {
	if !validVaultPath(p.Path) || util.NormalizePath(p.Path) != p.Path {
		return nil, 0, code.ErrorInvalidPath
	}
	hash := util.EncodeHash32(p.Path)
	if p.PathHash != "" && p.PathHash != hash {
		return nil, 0, code.ErrorInvalidParams
	}
	repo, vid, err := s.historyStore(ctx, uid, p.Vault)
	if err != nil {
		return nil, 0, err
	}
	current, err := s.settingRepo.GetByPathHash(ctx, hash, vid, uid)
	if err != nil || current == nil || current.VaultID != vid || current.Path != p.Path || current.IsDeleted() {
		return nil, 0, code.ErrorSettingNotFound
	}
	rows, total, err := repo.SettingVersions(ctx, uid, vid, current.ID, p.Path, pager.Page, pager.PageSize)
	if err != nil {
		return nil, 0, code.ErrorDBQuery
	}
	out := make([]*dto.SettingHistoryNoContentDTO, 0, len(rows))
	for _, h := range rows {
		out = append(out, &dto.SettingHistoryNoContentDTO{ID: h.ID, SettingID: h.SettingID, VaultID: h.VaultID, Path: h.Path, PathHash: h.PathHash, Size: h.Size, ClientName: h.ClientName, ClientType: h.ClientType, ClientVersion: h.ClientVersion, Version: h.Version, CreatedAt: timex.Time(h.CreatedAt)})
	}
	return out, total, nil
}

func (s *settingService) RestoreHistory(ctx context.Context, uid int64, p *dto.SettingHistoryRestoreRequest) (*dto.SettingDTO, error) {
	if !strings.HasPrefix(p.BaseHash, "sha256:") || !noteBase.MatchString(p.BaseHash) || !operationID.MatchString(p.ClientOpID) || p.HistoryID <= 0 {
		return nil, code.ErrorInvalidParams
	}
	h, current, revision, err := s.selectedHistory(ctx, uid, p.Vault, p.HistoryID)
	if err != nil {
		return nil, err
	}
	if revision != p.BaseHash {
		return nil, code.ErrorSyncConflict
	}
	now := timex.Now()
	req := &dto.NoteModifyOrCreateRequest{Vault: p.Vault, Path: h.Path, PathHash: h.PathHash, Content: h.Content, ContentHash: h.ContentHash, BaseHash: p.BaseHash, ClientOpID: p.ClientOpID, Ctime: max(current.Ctime, 1), Mtime: now.UnixMilli()}
	// Recheck inside the same transaction that writes the setting, receipt and snapshot.
	result, err := s.CommitResource(ctx, uid, req, "")
	var conflict *domain.PreconditionError
	if errors.As(err, &conflict) || result.Replay {
		return nil, code.ErrorSyncConflict
	}
	if err != nil {
		return nil, code.ErrorDBQuery
	}
	return &dto.SettingDTO{ID: result.ID, Revision: result.Revision, Action: string(domain.SettingActionModify), Path: h.Path, PathHash: h.PathHash, Content: h.Content, ContentHash: h.ContentHash, Ctime: req.Ctime, Mtime: req.Mtime, UpdatedTimestamp: result.LastTime, UpdatedAt: now, CreatedAt: timex.Time(current.CreatedAt)}, nil
}
