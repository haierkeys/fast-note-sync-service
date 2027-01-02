package service

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"os"
	"strconv"
	"strings"

	"github.com/haierkeys/fast-note-sync-service/internal/domain"
	"github.com/haierkeys/fast-note-sync-service/internal/dto"
	"github.com/haierkeys/fast-note-sync-service/pkg/code"
	"github.com/haierkeys/fast-note-sync-service/pkg/keyedmutex"
	"github.com/haierkeys/fast-note-sync-service/pkg/util"
)

type ResourceCommitService interface {
	CommitResource(context.Context, int64, *dto.NoteModifyOrCreateRequest, string) (domain.CommittedResource, error)
}

func prepareCommit(ctx context.Context, uid int64, p *dto.NoteModifyOrCreateRequest, v VaultService) (domain.ResourceCommit, error) {
	var cmd domain.ResourceCommit
	if p.Vault == "" || !validVaultPath(p.Path) || p.Path != util.NormalizePath(p.Path) || !operationID.MatchString(p.ClientOpID) || !noteBase.MatchString(p.BaseHash) || p.BaseHashMissing || p.CreateOnly || p.IsConflictResolved || p.Ctime <= 0 || p.Mtime <= 0 {
		return cmd, code.ErrorInvalidParams
	}
	hash := util.EncodeHash32(p.Path)
	if p.PathHash != "" && p.PathHash != hash {
		return cmd, code.ErrorInvalidParams
	}
	id, err := v.MustGetID(ctx, uid, p.Vault)
	if err != nil {
		return cmd, err
	}
	return domain.ResourceCommit{VaultID: id, OpID: p.ClientOpID, Path: p.Path, PathHash: hash, Ctime: p.Ctime, Mtime: p.Mtime, Expected: p.BaseHash, Content: p.Content, ContentHash: p.ContentHash}, nil
}

func lockCommit(k *keyedmutex.KeyedMutex, prefix string, uid int64, p domain.ResourceCommit) func() {
	op := k.Lock(fmt.Sprintf("commit_%d_%d_%s", uid, p.VaultID, p.OpID))
	path := k.Lock(fmt.Sprintf("%s_%d_%d_%s", prefix, uid, p.VaultID, p.PathHash))
	return func() { path(); op() }
}

func (s *settingService) CommitResource(ctx context.Context, uid int64, p *dto.NoteModifyOrCreateRequest, _ string) (domain.CommittedResource, error) {
	var res domain.CommittedResource
	cmd, err := prepareCommit(ctx, uid, p, s.vaultService)
	if err != nil {
		return res, err
	}
	if cmd.ContentHash != util.EncodeHash32(cmd.Content) && cmd.ContentHash != util.EncodeHash32Bytes([]byte(cmd.Content)) {
		return res, code.ErrorInvalidParams
	}
	cmd.Size = int64(len(cmd.Content))
	repo, ok := s.settingRepo.(domain.ResourceCommitRepository)
	if !ok {
		return res, code.ErrorDBQuery
	}
	defer lockCommit(s.kmu, "modify_or_create", uid, cmd)()
	res, err = repo.CommitResource(s.historyContext(ctx), uid, cmd)
	if err != nil || res.Replay {
		return res, err
	}
	action, fields := domain.SyncLogActionModify, "content,mtime"
	if res.Created {
		action, fields = domain.SyncLogActionCreate, ""
	}
	if s.syncLogService != nil {
		s.syncLogService.Log(uid, cmd.VaultID, domain.SyncLogTypeSetting, action, fields, cmd.Path, cmd.PathHash, s.clientType, s.clientName, s.clientVer, cmd.Size)
	}
	return res, nil
}

func (s *folderService) CommitResource(ctx context.Context, uid int64, p *dto.NoteModifyOrCreateRequest, _ string) (domain.CommittedResource, error) {
	var res domain.CommittedResource
	cmd, err := prepareCommit(ctx, uid, p, s.vaultService)
	if err != nil {
		return res, err
	}
	_, isTomb := domain.ParseTombstoneRevision(cmd.Expected)
	if (cmd.Expected != "absent" && !isTomb) || cmd.Content != "" || cmd.ContentHash != "" {
		return res, code.ErrorInvalidParams
	}
	repo, ok := s.folderRepo.(domain.ResourceCommitRepository)
	if !ok {
		return res, code.ErrorDBQuery
	}
	defer lockCommit(s.kmu, "ensure_folder", uid, cmd)()
	res, err = repo.CommitResource(ctx, uid, cmd)
	if err != nil || res.Replay {
		return res, err
	}
	if s.backupService != nil {
		s.backupService.NotifyUpdated(uid)
	}
	if s.syncLogService != nil {
		s.syncLogService.Log(uid, cmd.VaultID, domain.SyncLogTypeFolder, domain.SyncLogActionCreate, "", cmd.Path, cmd.PathHash, s.clientType, s.clientName, s.clientVersion, 0)
	}
	return res, nil
}

// FileCommit uses a canonical byte count and SHA-256 digest as its manifest.
func ParseAttachmentManifest(manifest string) (int64, string, error) {
	raw, digest, ok := strings.Cut(manifest, ":")
	size, err := strconv.ParseInt(raw, 10, 64)
	if !ok || err != nil || size < 0 || strconv.FormatInt(size, 10) != raw || !noteBase.MatchString("sha256:"+digest) {
		return 0, "", code.ErrorInvalidParams
	}
	return size, digest, nil
}

func verifyAttachment(path string, size int64, digest, contentHash string) error {
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()
	h := sha256.New()
	n, err := io.Copy(h, f)
	if err != nil {
		return err
	}
	if n != size || hex.EncodeToString(h.Sum(nil)) != digest {
		return code.ErrorInvalidParams.WithDetails("ATTACHMENT_DIGEST_MISMATCH")
	}
	var rolling int32
	read := func(offset, length int64) error {
		b := make([]byte, 32<<10)
		for length > 0 {
			part := b[:min(int64(len(b)), length)]
			if _, err := f.ReadAt(part, offset); err != nil {
				return err
			}
			for _, v := range part {
				rolling = rolling*31 + int32(v)
			}
			offset += int64(len(part))
			length -= int64(len(part))
		}
		return nil
	}
	if size > util.FileHashThreshold {
		for _, offset := range util.FileHashSampleOffsets(size) {
			if err := read(offset, util.FileHashSliceSize); err != nil {
				return err
			}
		}
	} else if err := read(0, size); err != nil {
		return err
	}
	if strconv.FormatInt(int64(rolling), 10) != contentHash {
		return code.ErrorInvalidParams.WithDetails("ATTACHMENT_HASH_MISMATCH")
	}
	return nil
}

func (s *fileService) CommitResource(ctx context.Context, uid int64, p *dto.NoteModifyOrCreateRequest, tempPath string) (domain.CommittedResource, error) {
	var res domain.CommittedResource
	cmd, err := prepareCommit(ctx, uid, p, s.vaultService)
	if err != nil {
		return res, err
	}
	size, digest, err := ParseAttachmentManifest(cmd.Content)
	if err != nil || !util.ValidateSafeRelPath(cmd.Path) || cmd.ContentHash == "" {
		return res, code.ErrorInvalidParams
	}
	cmd.Size, cmd.TempPath = size, tempPath
	if tempPath != "" {
		if err := verifyAttachment(tempPath, size, digest, cmd.ContentHash); err != nil {
			return res, err
		}
	}
	repo, ok := s.fileRepo.(domain.ResourceCommitRepository)
	if !ok {
		return res, code.ErrorDBQuery
	}
	defer lockCommit(s.kmu, "update_or_create", uid, cmd)()
	res, err = repo.CommitResource(ctx, uid, cmd)
	if err != nil || res.Replay {
		return res, err
	}
	action, fields := domain.SyncLogActionModify, "content,mtime"
	if res.Created {
		action, fields = domain.SyncLogActionCreate, ""
	}
	if s.syncLogService != nil {
		s.syncLogService.Log(uid, cmd.VaultID, domain.SyncLogTypeFile, action, fields, cmd.Path, cmd.PathHash, s.clientType, s.clientName, s.clientVer, cmd.Size)
	}
	go s.CountSizeSum(context.Background(), cmd.VaultID, uid)
	if s.folderService != nil {
		go s.folderService.SyncResourceFID(context.Background(), uid, cmd.VaultID, nil, []int64{res.ID})
	}
	if s.backupService != nil {
		go s.backupService.NotifyUpdated(uid)
	}
	if s.gitSyncService != nil {
		go s.gitSyncService.NotifyUpdated(uid, cmd.VaultID)
	}
	return res, nil
}
