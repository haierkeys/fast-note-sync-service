package service

import (
	"context"
	"fmt"

	"github.com/haierkeys/fast-note-sync-service/internal/domain"
	"github.com/haierkeys/fast-note-sync-service/internal/dto"
	"github.com/haierkeys/fast-note-sync-service/pkg/code"
	"github.com/haierkeys/fast-note-sync-service/pkg/keyedmutex"
	"github.com/haierkeys/fast-note-sync-service/pkg/util"
)

type ResourceStructureService interface {
	CommitResourceStructure(context.Context, int64, *dto.StructureCommitRequest) (domain.CommittedResource, error)
}

func commitStructure(ctx context.Context, uid int64, p *dto.StructureCommitRequest, v VaultService, k *keyedmutex.KeyedMutex, prefix string, repo any, after func(domain.ResourceCommit, domain.CommittedResource)) (domain.CommittedResource, error) {
	r, ok := repo.(domain.StructureRepository)
	if !ok {
		return domain.CommittedResource{}, code.ErrorDBQuery
	}
	cmd, unlock, err := prepareStructure(ctx, uid, p, v, k, prefix)
	if err != nil {
		return domain.CommittedResource{}, err
	}
	defer unlock()
	res, err := r.CommitResourceStructure(ctx, uid, cmd)
	if err == nil && !res.Replay {
		after(cmd, res)
	}
	return res, err
}

func (s *settingService) CommitResourceStructure(ctx context.Context, uid int64, p *dto.StructureCommitRequest) (domain.CommittedResource, error) {
	if p.OldPath != "" {
		return domain.CommittedResource{}, code.ErrorInvalidParams
	}
	return commitStructure(ctx, uid, p, s.vaultService, s.kmu, "modify_or_create", s.settingRepo, func(cmd domain.ResourceCommit, res domain.CommittedResource) {
		if s.syncLogService != nil {
			s.syncLogService.Log(uid, cmd.VaultID, domain.SyncLogTypeSetting, domain.SyncLogActionSoftDelete, "", cmd.Path, cmd.PathHash, s.clientType, s.clientName, s.clientVer, 0)
		}
	})
}

func (s *fileService) CommitResourceStructure(ctx context.Context, uid int64, p *dto.StructureCommitRequest) (domain.CommittedResource, error) {
	if !util.ValidateSafeRelPath(p.Path) || (p.OldPath != "" && !util.ValidateSafeRelPath(p.OldPath)) {
		return domain.CommittedResource{}, code.ErrorInvalidParams
	}
	return commitStructure(ctx, uid, p, s.vaultService, s.kmu, "update_or_create", s.fileRepo, func(cmd domain.ResourceCommit, res domain.CommittedResource) {
		action, fields := domain.SyncLogActionSoftDelete, ""
		if cmd.OldPath != "" {
			action, fields = domain.SyncLogActionRename, "path"
			if s.folderService != nil {
				go s.folderService.SyncResourceFID(context.Background(), uid, cmd.VaultID, nil, []int64{res.ID})
			}
		}
		if s.syncLogService != nil {
			s.syncLogService.Log(uid, cmd.VaultID, domain.SyncLogTypeFile, action, fields, cmd.Path, cmd.PathHash, s.clientType, s.clientName, s.clientVer, res.Size)
		}
		go s.CountSizeSum(context.Background(), cmd.VaultID, uid)
		if s.backupService != nil {
			go s.backupService.NotifyUpdated(uid)
		}
		if s.gitSyncService != nil {
			go s.gitSyncService.NotifyUpdated(uid, cmd.VaultID)
		}
	})
}

func (s *folderService) CommitResourceStructure(ctx context.Context, uid int64, p *dto.StructureCommitRequest) (domain.CommittedResource, error) {
	return commitStructure(ctx, uid, p, s.vaultService, s.kmu, "ensure_folder", s.folderRepo, func(cmd domain.ResourceCommit, res domain.CommittedResource) {
		action, fields := domain.SyncLogActionDelete, ""
		if cmd.OldPath != "" {
			action, fields = domain.SyncLogActionRename, "path"
		}
		if s.syncLogService != nil {
			s.syncLogService.Log(uid, cmd.VaultID, domain.SyncLogTypeFolder, action, fields, cmd.Path, cmd.PathHash, s.clientType, s.clientName, s.clientVersion, 0)
		}
		if s.backupService != nil {
			go s.backupService.NotifyUpdated(uid)
		}
	})
}

func prepareStructure(ctx context.Context, uid int64, p *dto.StructureCommitRequest, v VaultService, k *keyedmutex.KeyedMutex, prefix string) (domain.ResourceCommit, func(), error) {
	var zero domain.ResourceCommit
	_, isTombExpected := domain.ParseTombstoneRevision(p.BaseHash)
	if !operationID.MatchString(p.ClientOpID) || !noteBase.MatchString(p.BaseHash) || p.BaseHash == "absent" || isTombExpected || !targetBase.MatchString(p.TargetBaseHash) || p.Vault == "" || !validVaultPath(p.Path) || p.Path != util.NormalizePath(p.Path) {
		return zero, nil, code.ErrorInvalidParams
	}
	if p.OldPath == "" && p.TargetBaseHash != "" {
		return zero, nil, code.ErrorInvalidParams
	}
	cmd := domain.ResourceCommit{Path: p.Path, PathHash: util.EncodeHash32(p.Path), OldPath: p.OldPath, OpID: p.ClientOpID, Expected: p.BaseHash, TargetExpected: p.TargetBaseHash}
	oldHash := cmd.PathHash
	if p.OldPath != "" {
		oldHash = util.EncodeHash32(p.OldPath)
		if oldHash == cmd.PathHash || !validVaultPath(p.OldPath) || p.OldPath != util.NormalizePath(p.OldPath) {
			return zero, nil, code.ErrorInvalidParams
		}
	}
	id, err := v.MustGetID(ctx, uid, p.Vault)
	if err != nil {
		return zero, nil, err
	}
	cmd.VaultID = id
	release := k.Lock(fmt.Sprintf("commit_%d_%d_%s", uid, id, p.ClientOpID))

	key := fmt.Sprintf("%s_%d_%d_", prefix, uid, id)
	unlock := lockTwoKeys(k, key+oldHash, key+cmd.PathHash)

	return cmd, func() { unlock(); release() }, nil
}
