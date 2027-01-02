// Package service implements the business logic layer
// Package service 实现业务逻辑层
package service

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/haierkeys/fast-note-sync-service/internal/dao"
	"github.com/haierkeys/fast-note-sync-service/internal/domain"
	"github.com/haierkeys/fast-note-sync-service/internal/dto"
	"github.com/haierkeys/fast-note-sync-service/pkg/app"
	"github.com/haierkeys/fast-note-sync-service/pkg/code"
	"github.com/haierkeys/fast-note-sync-service/pkg/keyedmutex"
	"github.com/haierkeys/fast-note-sync-service/pkg/logger"
	"github.com/haierkeys/fast-note-sync-service/pkg/timex"
	"github.com/haierkeys/fast-note-sync-service/pkg/util"
	"go.uber.org/zap"
	"golang.org/x/sync/singleflight"
	"gorm.io/gorm"
)

// NoteService defines the note business service interface
// NoteService 定义笔记业务服务接口
type NoteService interface {
	// Get retrieves a single note
	// Get 获取单条笔记
	Get(ctx context.Context, uid int64, params *dto.NoteGetRequest) (*dto.NoteDTO, error)

	// UpdateCheck checks if note needs updating
	// UpdateCheck 检查笔记是否需要更新
	UpdateCheck(ctx context.Context, uid int64, params *dto.NoteUpdateCheckRequest) (string, *dto.NoteDTO, error)

	// UpdateCheckWithNote is like UpdateCheck but also returns the raw domain.Note fetched
	// during the check, letting callers that immediately call ModifyOrCreate reuse it and
	// avoid a duplicate lookup.
	// UpdateCheckWithNote 与 UpdateCheck 相同，但额外返回检查过程中查到的 domain.Note，
	// 便于紧接着调用 ModifyOrCreate 的调用方复用，避免重复查询。
	UpdateCheckWithNote(ctx context.Context, uid int64, params *dto.NoteUpdateCheckRequest) (string, *domain.Note, *dto.NoteDTO, error)

	// ModifyOrCreate creates or modifies a note. existingNote is optional: pass the note
	// already fetched via UpdateCheckWithNote (for the same pathHash) to skip the internal
	// lookup; omit it (or pass nil) to look it up as before.
	// ModifyOrCreate 创建或修改笔记。existingNote 为可选参数：传入已通过 UpdateCheckWithNote
	// 查到的 note（针对同一 pathHash）可跳过内部查询；不传（或传 nil）则按原逻辑查询。
	ModifyOrCreate(ctx context.Context, uid int64, params *dto.NoteModifyOrCreateRequest, mtimeCheck bool, existingNote ...*domain.Note) (bool, *dto.NoteDTO, error)

	// Delete deletes a note
	// Delete 删除笔记
	Delete(ctx context.Context, uid int64, params *dto.NoteDeleteRequest) (*dto.NoteDTO, error)

	// Restore restores a note (from recycle bin)
	// Restore 恢复笔记（从回收站恢复）
	Restore(ctx context.Context, uid int64, params *dto.NoteRestoreRequest) (*dto.NoteDTO, error)

	// Rename renames a note
	// Rename 重命名笔记
	Rename(ctx context.Context, uid int64, params *dto.NoteRenameRequest) (*dto.NoteDTO, *dto.NoteDTO, error)

	// List retrieves note list
	// List 获取笔记列表
	List(ctx context.Context, uid int64, params *dto.NoteListRequest, pager *app.Pager) ([]*dto.NoteNoContentDTO, int, error)

	// ListByLastTime retrieves notes updated after lastTime
	// ListByLastTime 获取在 lastTime 之后更新的笔记
	ListByLastTime(ctx context.Context, uid int64, params *dto.NoteSyncRequest) ([]*dto.NoteDTO, error)

	// GetByID retrieves a single note by ID, including full content
	// GetByID 根据 ID 获取单条笔记（含正文）
	GetByID(ctx context.Context, uid, id int64) (*dto.NoteDTO, error)

	// ExistsBatch checks, in a single batch query, whether each of the given pathHashes
	// currently exists and is not soft-deleted. Used to avoid per-item existence checks
	// (N+1) before batch-processing client-reported deletions.
	// ExistsBatch 单次批量查询一组 pathHash 是否存在且未被软删除。
	// 用于批量处理客户端上报删除前，避免逐条存在性检查造成的 N+1。
	ExistsBatch(ctx context.Context, uid int64, vault string, pathHashes []string) (map[string]bool, error)

	// Sync syncs notes (alias for ListByLastTime, used for WebSocket sync)
	// Sync 同步笔记（ListByLastTime 的别名，用于 WebSocket 同步）
	Sync(ctx context.Context, uid int64, params *dto.NoteSyncRequest) ([]*dto.NoteDTO, error)

	// CountSizeSum counts total number and size of notes in a vault
	// CountSizeSum 统计 vault 中笔记总数与总大小
	CountSizeSum(ctx context.Context, vaultID int64, uid int64) error

	// Cleanup cleans up expired soft-deleted notes
	// Cleanup 清理过期的软删除笔记
	Cleanup(ctx context.Context, uid int64) error

	// CleanupByTime cleans up expired soft-deleted notes for all users by cutoff time
	// CleanupByTime 按截止时间清理所有用户的过期软删除笔记
	CleanupByTime(ctx context.Context, cutoffTime int64) error

	// ListNeedSnapshot retrieves notes that need snapshot
	// ListNeedSnapshot 获取需要快照的笔记
	ListNeedSnapshot(ctx context.Context, uid int64) ([]*dto.NoteDTO, error)

	// Migrate migrates note history records
	// Migrate 迁移笔记历史记录
	Migrate(ctx context.Context, oldNoteID, newNoteID int64, uid int64) error

	// MigratePush submits note migration task
	// MigratePush 提交笔记迁移任务
	MigratePush(oldNoteID, newNoteID int64, uid int64)

	// WithClient sets client info
	// WithClient 设置客户端信息
	WithClient(clientType, name, version string) NoteService

	// PatchFrontmatter patches note frontmatter
	// PatchFrontmatter 修改笔记 Frontmatter
	PatchFrontmatter(ctx context.Context, uid int64, params *dto.NotePatchFrontmatterRequest) (*dto.NoteDTO, error)

	// AppendContent appends content to a note
	// AppendContent 在笔记末尾追加内容
	AppendContent(ctx context.Context, uid int64, params *dto.NoteAppendRequest) (*dto.NoteDTO, error)

	// PrependContent prepends content to a note
	// PrependContent 在笔记开头插入内容
	PrependContent(ctx context.Context, uid int64, params *dto.NotePrependRequest) (*dto.NoteDTO, error)

	// ReplaceContent performs find/replace in a note
	// ReplaceContent 在笔记中执行替换
	ReplaceContent(ctx context.Context, uid int64, params *dto.NoteReplaceRequest) (*dto.NoteReplaceResponse, error)

	// UpdateNoteLinks extracts wiki links from content and updates the link index
	// UpdateNoteLinks 从内容中提取 Wiki 链接并更新链接索引
	UpdateNoteLinks(ctx context.Context, noteID int64, content string, vaultID, uid int64)

	// RecycleClear cleans up the recycle bin
	// RecycleClear 清理回收站
	RecycleClear(ctx context.Context, uid int64, params *dto.NoteRecycleClearRequest) error

	// CleanDuplicateNotes cleans up duplicate note records
	// CleanDuplicateNotes 清理重复的笔记记录
	CleanDuplicateNotes(ctx context.Context, uid int64, vaultID int64) error

	// CleanDuplicateNotesAll cleans up duplicate note records for all users
	// CleanDuplicateNotesAll 清理所有用户的重复笔记记录
	CleanDuplicateNotesAll(ctx context.Context) error
}

// noteService implementation of NoteService interface
// noteService 实现 NoteService 接口
type noteService struct {
	userRepo       domain.UserRepository        // User repository // 用户仓库
	noteRepo       domain.NoteRepository        // Note repository // 笔记仓库
	noteLinkRepo   domain.NoteLinkRepository    // Note link repository // 笔记链接仓库
	noteTagRepo    domain.NoteTagRepository     // Note tag repository (tag index) // 笔记标签仓库（标签索引）
	fileRepo       domain.FileRepository        // File repository // 文件仓库
	shareRepo      domain.UserShareRepository   // Share repository for auto-revoke on delete // 分享仓库（删除时自动撤销）
	historyRepo    domain.NoteHistoryRepository // Note history repository // 笔记历史仓库（rename 时迁移历史归属）
	vaultService   VaultService                 // Vault service // 仓库服务
	folderService  FolderService                // Folder service // 文件夹服务
	syncLogService SyncLogService               // Sync log service // 同步日志服务
	sf             *singleflight.Group          // Singleflight group // 并发请求合并组
	kmu            *keyedmutex.KeyedMutex       // Per-key mutex for write paths that must not share results across callers // 用于写路径的按 key 互斥锁，避免调用方之间共享结果
	clientType     string                       // Client type // 客户端类型
	clientName     string                       // Client name // 客户端名称
	clientVer      string                       // Client version // 客户端版本
	config         *ServiceConfig               // Service configuration // 服务配置
	backupService  BackupService                // Backup service // 备份服务
	gitSyncService GitSyncService               // Git sync service // Git 同步服务
	countTimers    *sync.Map                    // Timers for CountSizeSum debounce // CountSizeSum 防抖计时器
}

// NewNoteService creates NoteService instance
// NewNoteService 创建 NoteService 实例
func NewNoteService(userRepo domain.UserRepository, noteRepo domain.NoteRepository, noteLinkRepo domain.NoteLinkRepository, noteTagRepo domain.NoteTagRepository, fileRepo domain.FileRepository, shareRepo domain.UserShareRepository, historyRepo domain.NoteHistoryRepository, vaultSvc VaultService, folderSvc FolderService, backupSvc BackupService, gitSyncSvc GitSyncService, syncLogSvc SyncLogService, config *ServiceConfig) NoteService {
	return &noteService{
		userRepo:       userRepo,
		noteRepo:       noteRepo,
		noteLinkRepo:   noteLinkRepo,
		noteTagRepo:    noteTagRepo,
		fileRepo:       fileRepo,
		shareRepo:      shareRepo,
		historyRepo:    historyRepo,
		vaultService:   vaultSvc,
		folderService:  folderSvc,
		backupService:  backupSvc,
		gitSyncService: gitSyncSvc,
		syncLogService: syncLogSvc,
		sf:             &singleflight.Group{},
		kmu:            keyedmutex.New(),
		config:         config,
		countTimers:    &sync.Map{},
	}
}

// WithClient sets client info, returns new NoteService instance
// WithClient 设置客户端信息，返回新 NoteService 实例
func (s *noteService) WithClient(clientType, name, version string) NoteService {
	return &noteService{
		noteRepo:       s.noteRepo,
		noteLinkRepo:   s.noteLinkRepo,
		noteTagRepo:    s.noteTagRepo,
		fileRepo:       s.fileRepo,
		shareRepo:      s.shareRepo,
		historyRepo:    s.historyRepo,
		vaultService:   s.vaultService,
		folderService:  s.folderService,
		syncLogService: s.syncLogService,
		sf:             s.sf,
		kmu:            s.kmu,
		clientType:     clientType,
		clientName:     name,
		clientVer:      version,
		config:         s.config,
		backupService:  s.backupService,
		gitSyncService: s.gitSyncService,
		countTimers:    s.countTimers, // Share the same timer map // 共享同一个计时器 map
	}
}

// domainToDTO converts domain model to DTO
// domainToDTO 将领域模型转换为 DTO
func (s *noteService) domainToDTO(note *domain.Note) *dto.NoteDTO {
	if note == nil {
		return nil
	}
	return &dto.NoteDTO{
		ID:               note.ID,
		Action:           string(note.Action),
		Path:             note.Path,
		PathHash:         note.PathHash,
		Content:          note.Content,
		ContentHash:      note.ContentHash,
		Version:          note.Version,
		Revision:         note.Rev,
		CommitRevision:   note.Revision,
		Size:             note.Size,
		Ctime:            note.Ctime,
		Mtime:            note.Mtime,
		ClientName:       note.ClientName,
		ClientType:       note.ClientType,
		ClientVersion:    note.ClientVersion,
		UpdatedTimestamp: note.UpdatedTimestamp,
		UpdatedAt:        timex.Time(note.UpdatedAt),
		CreatedAt:        timex.Time(note.CreatedAt),
	}
}

// domainToNoContentDTO converts domain model to DTO without content
// domainToNoContentDTO 将领域模型转换为不含内容的 DTO
func (s *noteService) domainToNoContentDTO(note *domain.Note) *dto.NoteNoContentDTO {
	if note == nil {
		return nil
	}
	return &dto.NoteNoContentDTO{
		ID:               note.ID,
		Action:           string(note.Action),
		Path:             note.Path,
		PathHash:         note.PathHash,
		Version:          note.Version,
		Revision:         note.Rev,
		CommitRevision:   note.Revision,
		Size:             note.Size,
		Ctime:            note.Ctime,
		Mtime:            note.Mtime,
		ClientName:       note.ClientName,
		ClientType:       note.ClientType,
		ClientVersion:    note.ClientVersion,
		UpdatedTimestamp: note.UpdatedTimestamp,
		UpdatedAt:        timex.Time(note.UpdatedAt),
		CreatedAt:        timex.Time(note.CreatedAt),
	}
}

// Get retrieves a single note
// Get 获取单条笔记
func (s *noteService) Get(ctx context.Context, uid int64, params *dto.NoteGetRequest) (*dto.NoteDTO, error) {
	// Use VaultService.MustGetID to retrieve VaultID
	// 使用 VaultService.MustGetID 获取 VaultID
	vaultID, err := s.vaultService.MustGetID(ctx, uid, params.Vault)
	if err != nil {
		return nil, err
	}

	note, err := s.noteRepo.GetByPathHashIncludeRecycle(ctx, params.PathHash, vaultID, uid, params.IsRecycle)
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, code.ErrorNoteNotFound
		}
		return nil, code.ErrorDBQuery.WithDetails(err.Error())
	}

	return s.domainToDTO(note), nil
}

// UpdateCheck checks if note needs updating
// UpdateCheck 检查笔记是否需要更新
func (s *noteService) UpdateCheck(ctx context.Context, uid int64, params *dto.NoteUpdateCheckRequest) (string, *dto.NoteDTO, error) {
	// Use VaultService.MustGetID to retrieve VaultID
	// 使用 VaultService.MustGetID 获取 VaultID
	vaultID, err := s.vaultService.MustGetID(ctx, uid, params.Vault)
	if err != nil {
		return "", nil, err
	}

	note, _ := s.noteRepo.GetAllByPathHash(ctx, params.PathHash, vaultID, uid)
	mode, noteDTO, err := s.evalUpdateCheck(ctx, uid, note, params)
	return mode, noteDTO, err
}

// UpdateCheckWithNote 行为与 UpdateCheck 完全一致，额外返回底层查到的 domain.Note（含软删除记录），
// 供紧随其后调用 ModifyOrCreate 的调用方复用，避免对同一行数据重复查询。
// UpdateCheckWithNote behaves exactly like UpdateCheck, but additionally returns the underlying
// domain.Note (including soft-deleted records) fetched during the check, so that callers which
// immediately follow up with ModifyOrCreate can reuse it instead of issuing a duplicate lookup.
func (s *noteService) UpdateCheckWithNote(ctx context.Context, uid int64, params *dto.NoteUpdateCheckRequest) (string, *domain.Note, *dto.NoteDTO, error) {
	vaultID, err := s.vaultService.MustGetID(ctx, uid, params.Vault)
	if err != nil {
		return "", nil, nil, err
	}

	note, _ := s.noteRepo.GetAllByPathHash(ctx, params.PathHash, vaultID, uid)
	mode, noteDTO, err := s.evalUpdateCheck(ctx, uid, note, params)
	return mode, note, noteDTO, err
}

// evalUpdateCheck 是 UpdateCheck / UpdateCheckWithNote 共用的判定逻辑，接受已查到的 note（可能为 nil）
// evalUpdateCheck is the decision logic shared by UpdateCheck / UpdateCheckWithNote, taking an
// already-fetched note (may be nil)
func (s *noteService) evalUpdateCheck(ctx context.Context, uid int64, note *domain.Note, params *dto.NoteUpdateCheckRequest) (string, *dto.NoteDTO, error) {
	if note != nil {
		noteDTO := s.domainToDTO(note)
		// Check if content is consistent
		// 检查内容是否一致
		if note.Action == "delete" {
			return "Create", nil, nil
		}
		if note.ContentHash == params.ContentHash {
			// Notify user to update mtime when user mtime is less than server mtime
			// 当用户 mtime 小于服务端 mtime 时，通知用户更新 mtime
			if params.Mtime < note.Mtime {
				return "UpdateMtime", noteDTO, nil
			} else if params.Mtime > note.Mtime {
				if err := s.noteRepo.UpdateMtime(ctx, params.Mtime, note.ID, uid); err != nil {
					// Non-critical update failed, log warning but do not block flow
					// 非关键更新失败，记录警告日志但不阻断流程
					zap.L().Warn("UpdateMtime failed for note",
						zap.Int64(logger.FieldUID, uid),
						zap.Int64("noteId", note.ID),
						zap.Int64("mtime", params.Mtime),
						zap.String(logger.FieldMethod, "NoteService.UpdateCheck"),
						zap.Error(err),
					)
				}
			}
			return "", noteDTO, nil
		}
		return "UpdateContent", noteDTO, nil
	}
	return "Create", nil, nil
}

// ModifyOrCreate creates or modifies a note. existingNote is an optional already-fetched
// note (e.g. from UpdateCheckWithNote for the same pathHash) to reuse instead of querying again.
// ModifyOrCreate 创建或修改笔记。existingNote 为可选的已查到的 note（例如来自同一 pathHash 的
// UpdateCheckWithNote），复用以避免重复查询。
func (s *noteService) ModifyOrCreate(ctx context.Context, uid int64, params *dto.NoteModifyOrCreateRequest, mtimeCheck bool, existingNote ...*domain.Note) (bool, *dto.NoteDTO, error) {
	if !util.ValidateSafeRelPath(params.Path) {
		return false, nil, code.ErrorInvalidPath
	}
	// Use VaultService.MustGetID to retrieve VaultID
	// 使用 VaultService.MustGetID 获取 VaultID
	vaultID, err := s.vaultService.MustGetID(ctx, uid, params.Vault)
	if err != nil {
		return false, nil, err
	}

	var preFetchedNote *domain.Note
	if len(existingNote) > 0 {
		preFetchedNote = existingNote[0]
	}

	// Per-key mutex instead of singleflight.Do: singleflight would let a losing
	// concurrent caller silently skip its own write and reuse another caller's
	// result, dropping data. A keyed mutex serializes same-key calls while still
	// running every caller's closure exactly once.
	// 用按 key 的互斥锁替代 singleflight.Do：singleflight 会让并发中落败的调用方
	// 静默跳过自己的写入、直接复用另一个调用方的结果，导致数据丢失。按 key 的互斥锁
	// 让同一 key 的调用互相串行，但每个调用方的闭包都会真正执行一次。
	unlock, contended := s.lockNotePath(uid, vaultID, params.PathHash)
	if contended {
		// Key is currently held/awaited by another caller, so any note snapshot
		// pre-fetched before this call may already be stale; force a fresh lookup.
		// key 当前正被其他调用方持有或等待，调用前预取的 note 快照可能已过期，强制重新查询。
		preFetchedNote = nil
	}
	defer unlock()

	return s.modifyOrCreateLocked(ctx, uid, vaultID, params, mtimeCheck, preFetchedNote)
}

// lockNotePath serialises all writes to one note path (per uid+vault+pathHash).
// The second return value reports whether another caller already held the lock, which is
// the caller's signal that any snapshot it fetched earlier may be stale.
// lockNotePath 对同一笔记路径的写入串行化（uid+vault+pathHash）；第二个返回值表示该 key
// 已被其他调用方持有，调用方据此丢弃此前预取的快照。
func (s *noteService) lockNotePath(uid, vaultID int64, pathHash string) (unlock func(), contended bool) {
	key := fmt.Sprintf("modify_or_create_%d_%d_%s", uid, vaultID, pathHash)
	unlock, uncontended := s.kmu.TryLock(key)
	if !uncontended {
		return s.kmu.Lock(key), true
	}
	return unlock, false
}

// modifyOrCreateLocked performs the write. The caller must already hold the per-path lock
// (lockNotePath), so the content snapshot read here cannot be invalidated by another
// in-process writer before the write below.
// modifyOrCreateLocked 执行写入。调用方必须已持有按路径的互斥锁（lockNotePath），确保此处读取的
// 内容快照在写入前不会被进程内的其他写入者改变。
func (s *noteService) modifyOrCreateLocked(ctx context.Context, uid, vaultID int64, params *dto.NoteModifyOrCreateRequest, mtimeCheck bool, preFetchedNote *domain.Note) (bool, *dto.NoteDTO, error) {
	type result struct {
		isNew bool
		dto   *dto.NoteDTO
	}

	modifyOrCreate := func() (any, error) {
		var isNew bool
		note := preFetchedNote
		if note == nil {
			note, _ = s.noteRepo.GetAllByPathHash(ctx, params.PathHash, vaultID, uid)
		}
		// Remember which row this write targets: conflict reporting must describe that row,
		// not "whichever row happens to match the path first" after the fact.
		// 记录本次写入的目标主键：冲突信息必须描述该记录，而不是事后按路径匹配到的任意一条。
		var noteID int64
		if note != nil {
			noteID = note.ID
		}

		// Optimistic concurrency: a conditional write requires the note to exist; if there is
		// no row at all the caller's revision can never be satisfied, so it is a conflict
		// rather than a silent create. (Creates carry no revision.)
		// 乐观并发：条件写入要求笔记已存在；若连记录都没有，调用方的版本号永远无法满足，
		// 因此按冲突处理，而不是静默新建（新建请求不带版本号）。
		if note == nil && params.Revision != nil {
			return nil, s.noteConflictCode(ctx, uid, vaultID, noteID, params.PathHash, nil)
		}

		// Tombstone guard: an ordinary content write must never resurrect a deleted note.
		// Revival is an explicit, separately authorised operation (Restore). The WebSocket
		// path opts out because its protocol has always allowed recreating a path.
		// 墓碑保护：普通内容写入绝不允许复活已删除笔记；复活必须走显式的 Restore 操作。
		// WebSocket 路径显式豁免，因为其协议一直允许重建同名路径。
		if note != nil && note.Action == domain.NoteActionDelete && !params.AllowTombstoneRevive {
			return nil, s.noteConflictCode(ctx, uid, vaultID, noteID, params.PathHash, note)
		}

		if note != nil {
			isNew = false

			// If createOnly is set and note exists (not deleted), return error
			if note.Action != domain.NoteActionDelete && params.CreateOnly {
				return nil, code.ErrorNoteExist
			}

			// Check if content is consistent, excluding notes marked as deleted
			if mtimeCheck && note.Action != domain.NoteActionDelete && note.Mtime == params.Mtime && note.ContentHash == params.ContentHash {
				// 幂等短路：内容与 mtime 均一致，无需写库。必须返回有效 DTO——
				// 调用方无条件访问 note 的字段，返回 nil 会导致空指针 panic。
				// Must return a valid DTO: the caller unconditionally dereferences
				// note fields; returning nil panics.
				return &result{isNew: isNew, dto: s.domainToDTO(note)}, nil
			}
			// If content is consistent but modification time is different, only update modification time
			// 检查内容是否一致但修改时间不同，则只更新修改时间（墓碑记录不走此分支，须经下方墓碑闸门）
			if mtimeCheck && note.Action != domain.NoteActionDelete && note.Mtime < params.Mtime && note.ContentHash == params.ContentHash {
				err := s.noteRepo.UpdateActionMtime(ctx, domain.NoteActionModify, params.Mtime, note.ID, uid)
				if err != nil {
					return nil, code.ErrorDBQuery.WithDetails(err.Error())
				}
				note.Mtime = params.Mtime
				// Log mtime-only update // 记录仅 mtime 变更日志
				if s.syncLogService != nil {
					s.syncLogService.Log(uid, vaultID, domain.SyncLogTypeNote, domain.SyncLogActionModify, "mtime", note.Path, note.PathHash, s.clientType, s.clientName, s.clientVer, note.Size)
				}
				return &result{isNew: isNew, dto: s.domainToDTO(note)}, nil
			}

			// Set action // 设置 action
			var action domain.NoteAction
			if note.Action == domain.NoteActionDelete {
				// 墓碑闸门：已被服务端删除的记录，只有未判定为"陈旧重报"的上传
				// 才允许复活。陈旧 = 内容与墓碑一致（原样重报），且 mtime 与 ctime
				// 都无法证明晚于删除时刻（含容差）。内容不同说明客户端有服务端未见过的
				// 修改，按正常上传复活，避免调用方补发删除导致这份修改丢失。
				// 典型场景：客户端本地状态失效后全量重报历史文件，把服务端删除顶回来。
				if note.ContentHash == params.ContentHash && isStaleRevive(params.Mtime, params.Ctime, note.UpdatedTimestamp) {
					zap.L().Info("stale revive rejected",
						zap.Int64(logger.FieldUID, uid),
						zap.String(logger.FieldPath, note.Path),
						zap.Int64("mtime", params.Mtime),
						zap.Int64("ctime", params.Ctime),
						zap.Int64("deletedAt", note.UpdatedTimestamp),
						zap.String("clientName", s.clientName),
					)
					return nil, code.ErrorStaleReviveRejected
				}
				action = domain.NoteActionCreate
			} else {
				action = domain.NoteActionModify
			}

			// Update note // 更新笔记
			note.VaultID = vaultID
			note.Path = params.Path
			note.PathHash = params.PathHash
			note.Content = params.Content
			note.ContentHash = params.ContentHash
			note.ClientName = s.clientName
			note.ClientType = s.clientType
			note.ClientVersion = s.clientVer
			note.Size = int64(len(params.Content))
			note.Mtime = params.Mtime
			note.Ctime = params.Ctime
			note.Action = action
			note.Rename = 0
			note.Version++ // Increment version on content change // 内容变更时递增版本号

			// Conditional or legacy write. In conditional mode the repository performs the
			// whole comparison inside the UPDATE statement, so a stale revision cannot be
			// written even if another process (or another service instance) raced us.
			// 条件写入或旧式写入。条件模式下仓储层把版本比较放进 UPDATE 语句本身，
			// 因此即使有其他进程（或其他服务实例）并发写入，过期版本也不会被写入。
			var updated *domain.Note
			var updateErr error
			if params.Revision != nil {
				updated, updateErr = s.noteRepo.Update(ctx, note, uid, *params.Revision)
			} else {
				updated, updateErr = s.noteRepo.Update(ctx, note, uid)
			}
			if updateErr != nil {
				err := updateErr
				if errors.Is(err, domain.ErrNoteRevisionConflict) {
					// note already carries this attempt's content/action; re-read instead.
					return nil, s.noteConflictCode(ctx, uid, vaultID, noteID, params.PathHash, nil)
				}
				return nil, code.ErrorDBQuery.WithDetails(err.Error())
			}

			// Log content modify // 记录内容变更日志
			if s.syncLogService != nil {
				s.syncLogService.Log(uid, vaultID, domain.SyncLogTypeNote, domain.SyncLogActionModify, "content,mtime", updated.Path, updated.PathHash, s.clientType, s.clientName, s.clientVer, updated.Size)
			}

			go s.folderService.SyncResourceFID(context.Background(), uid, vaultID, []int64{updated.ID}, nil)
			go s.CountSizeSum(context.Background(), vaultID, uid)
			go s.UpdateNoteLinks(context.Background(), updated.ID, params.Content, vaultID, uid)
			go s.UpdateNoteTags(context.Background(), updated.ID, params.Content, vaultID, uid)
			NoteHistoryDelayPush(updated.ID, uid)

			if s.backupService != nil {
				go s.backupService.NotifyUpdated(uid)
			}
			if s.gitSyncService != nil {
				go s.gitSyncService.NotifyUpdated(uid, vaultID)
			}

			return &result{isNew: isNew, dto: s.domainToDTO(updated)}, nil
		}

		// Create new note // 创建新笔记
		isNew = true
		newNote := &domain.Note{
			VaultID:       vaultID,
			Path:          params.Path,
			PathHash:      params.PathHash,
			Content:       params.Content,
			ContentHash:   params.ContentHash,
			ClientName:    s.clientName,
			ClientType:    s.clientType,
			ClientVersion: s.clientVer,
			Size:          int64(len(params.Content)),
			Mtime:         params.Mtime,
			Ctime:         params.Ctime,
			Action:        domain.NoteActionCreate,
		}

		created, err := s.noteRepo.Create(ctx, newNote, uid)
		if err != nil {
			return nil, code.ErrorDBQuery.WithDetails(err.Error())
		}

		// Log create // 记录新建日志
		if s.syncLogService != nil {
			s.syncLogService.Log(uid, vaultID, domain.SyncLogTypeNote, domain.SyncLogActionCreate, "", created.Path, created.PathHash, s.clientType, s.clientName, s.clientVer, created.Size)
		}

		go s.folderService.SyncResourceFID(context.Background(), uid, vaultID, []int64{created.ID}, nil)
		go s.CountSizeSum(context.Background(), vaultID, uid)
		go s.UpdateNoteLinks(context.Background(), created.ID, params.Content, vaultID, uid)
		go s.UpdateNoteTags(context.Background(), created.ID, params.Content, vaultID, uid)
		NoteHistoryDelayPush(created.ID, uid)
		if s.backupService != nil {
			go s.backupService.NotifyUpdated(uid)
		}

		if s.gitSyncService != nil {
			go s.gitSyncService.NotifyUpdated(uid, vaultID)
		}

		return &result{isNew: isNew, dto: s.domainToDTO(created)}, nil
	}

	val, err := modifyOrCreate()
	if err != nil {
		return false, nil, err
	}

	res := val.(*result)
	return res.isNew, res.dto, nil
}

// noteConflictCode builds the typed conflict response for a rejected conditional write.
// It re-reads the current state so the caller receives exactly what is stored now (nothing
// was written by the failed attempt). A soft-deleted note is reported with deleted=true.
// noteConflictCode 构造条件写入被拒绝时的冲突响应。它会重新读取当前状态，返回库中真实内容
// （失败的写入没有改动任何数据）；软删除笔记以 deleted=true 表示。
func (s *noteService) noteConflictCode(ctx context.Context, uid, vaultID, noteID int64, pathHash string, known *domain.Note) *code.Code {
	data := s.noteConflictData(ctx, uid, vaultID, noteID, pathHash, known)
	if data.Deleted {
		// A content write aimed at a tombstone: the caller must restore explicitly.
		return code.ErrorNoteDeleted.WithData(data)
	}
	return code.ErrorNoteRevisionConflict.WithData(data)
}

// noteRevisionConflictCode always reports a plain revision conflict (452), even when the
// current row is a tombstone. Used by delete/restore/rename, where the caller already knows
// the lifecycle state and the only thing that went wrong is the revision it supplied.
// noteRevisionConflictCode 始终返回普通版本冲突（452）。删除/恢复/重命名使用它：调用方已知
// 笔记的生命周期状态，问题只是它提交的版本号已过期。
func (s *noteService) noteRevisionConflictCode(ctx context.Context, uid, vaultID, noteID int64, pathHash string) *code.Code {
	return code.ErrorNoteRevisionConflict.WithData(s.noteConflictData(ctx, uid, vaultID, noteID, pathHash, nil))
}

func (s *noteService) noteConflictData(ctx context.Context, uid, vaultID, noteID int64, pathHash string, known *domain.Note) *dto.NoteConflictData {
	// Prefer the exact row the caller addressed. A pathHash lookup is not deterministic when
	// duplicate rows exist for one path (they can: renamed tombstones and historical
	// duplicates both occur, see CleanDuplicateNotes), and reporting a different row than the
	// one the CAS rejected would hand the client unusable reconciliation data.
	// 优先按主键定位调用方实际操作的记录。同一路径存在重复记录时（重命名遗留墓碑与历史重复
	// 记录都可能造成，见 CleanDuplicateNotes），按 pathHash 查询并不确定，返回与 CAS 失败
	// 所用的不同记录会把无法使用的数据交给客户端。
	current := known
	if current == nil && noteID > 0 {
		byID, err := s.noteRepo.GetByID(ctx, noteID, uid)
		if err != nil {
			// The row this write addressed no longer exists: it was hard-deleted (recycle bin
			// cleared, duplicate cleanup) between the failed compare-and-swap and this re-read.
			// A path lookup could then describe a *different* row — a rename tombstone or a
			// historical duplicate — and hand the caller another note's revision or content.
			// "Row gone" (revision 0, no metadata, no content) is the only truthful answer.
			// 本次写入针对的记录已不存在（在 CAS 失败与本处重读之间被回收站清空/去重清理硬删除）。
			// 此时按路径查询可能命中另一条记录（重命名墓碑或历史重复记录），把别的笔记的版本号
			// 或内容交给调用方；唯一真实的回答是“记录已消失”（revision 0，无元数据、无内容）。
			return &dto.NoteConflictData{Revision: 0}
		}
		current = byID
	}
	// Path-based lookup is only for operations that genuinely have no identified target row
	// (noteID == 0), e.g. a conditional write for a path that never existed here.
	// 只有在确实没有目标主键（noteID == 0）时才按路径查询，例如针对从未存在过的路径的条件写入。
	if current == nil && noteID == 0 && pathHash != "" {
		current, _ = s.noteRepo.GetAllByPathHash(ctx, pathHash, vaultID, uid)
	}
	if current == nil {
		return &dto.NoteConflictData{Revision: 0}
	}

	deleted := current.Action == domain.NoteActionDelete
	data := &dto.NoteConflictData{
		Path:        current.Path,
		Revision:    current.Rev,
		ContentHash: current.ContentHash,
		Mtime:       current.Mtime,
		Deleted:     deleted,
	}
	if !deleted {
		// A tombstone's body is deliberately not echoed: revival is a separate operation and
		// the conflict contract promises no content for deleted notes.
		// 墓碑正文不回显：复活是独立操作，冲突契约承诺删除状态下不返回内容。
		data.Content = current.Content
	}
	return data
}

// Delete deletes a note
// Delete 删除笔记
func (s *noteService) Delete(ctx context.Context, uid int64, params *dto.NoteDeleteRequest) (*dto.NoteDTO, error) {
	// Use VaultService.MustGetID to retrieve VaultID // 使用 VaultService.MustGetID 获取 VaultID
	vaultID, err := s.vaultService.MustGetID(ctx, uid, params.Vault)
	if err != nil {
		return nil, err // VaultService 已返回 code.Error
	}

	// 删除必须幂等：客户端在快速创建-删除竞争下会重复发送删除请求，
	// 且仅在上传确认后才清理本地哈希——对已删除/不存在的记录返回错误
	// 会导致客户端无限重试。因此改用 GetAllByPathHash（不过滤 action）
	// 并对缺失记录返回成功。
	// Delete must be idempotent: clients retry deletes on rapid create-delete
	// races and only clear their local hash upon NoteDeleteAck; returning an
	// error for already-deleted or missing records causes an infinite retry loop.
	note, err := s.noteRepo.GetAllByPathHash(ctx, params.PathHash, vaultID, uid)
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			// 幂等：记录不存在（上传未完成或已物理清理）→ 用请求参数构造成功 DTO，
			// path 必须来自请求，客户端按 path 匹配 pending 集合并清理 hash
			return &dto.NoteDTO{Path: params.Path, PathHash: params.PathHash, Unchanged: true}, nil
		}
		return nil, code.ErrorDBQuery.WithDetails(err.Error())
	}

	if note.Action == domain.NoteActionDelete {
		// 幂等：已是删除状态 → 不重复写库，直接返回
		res := s.domainToDTO(note)
		res.Unchanged = true
		return res, nil
	}

	// Update to deleted status // 更新为删除状态
	note.Action = domain.NoteActionDelete
	note.ClientName = s.clientName
	note.ClientType = s.clientType
	note.ClientVersion = s.clientVer
	note.Rename = 0

	// Conditional when the caller supplied the revision it read; the comparison happens
	// inside the UPDATE, so a concurrent write is never silently dropped.
	// 调用方提交版本号时为条件删除；比较在 UPDATE 内部完成，不会静默丢弃并发写入。
	if params.Revision != nil {
		err = s.noteRepo.UpdateDelete(ctx, note, uid, *params.Revision)
	} else {
		err = s.noteRepo.UpdateDelete(ctx, note, uid)
	}
	if err != nil {
		if errors.Is(err, domain.ErrNoteRevisionConflict) {
			return nil, s.noteRevisionConflictCode(ctx, uid, vaultID, note.ID, params.PathHash)
		}
		return nil, code.ErrorDBQuery.WithDetails(err.Error())
	}

	// If note has active share, automatically revoke (to prevent count residue) // 若笔记有 active 分享，自动撤销（防止计数残留）
	if err := s.shareRepo.UpdateStatusByRes(ctx, uid, "note", note.ID, domain.UserShareStatusRevoked); err != nil {
		zap.L().Warn("Failed to revoke share on note deletion",
			zap.Int64("uid", uid),
			zap.Int64("noteId", note.ID),
			zap.String("pathHash", params.PathHash),
			zap.Error(err),
		)
	}

	// Log soft delete // 记录软删除日志
	if s.syncLogService != nil {
		s.syncLogService.Log(uid, vaultID, domain.SyncLogTypeNote, domain.SyncLogActionSoftDelete, "", note.Path, note.PathHash, s.clientType, s.clientName, s.clientVer, note.Size)
	}

	// note 已经是 UpdateDelete 写入后的准确状态（UpdateDelete 会把实际写入的
	// UpdatedTimestamp 回写到 note 上），无需重新查库
	// note already reflects the post-write state (UpdateDelete writes the persisted
	// UpdatedTimestamp back onto it), no re-query needed
	NoteHistoryDelayPush(note.ID, uid)
	if s.backupService != nil {
		go s.backupService.NotifyUpdated(uid)
	}
	if s.gitSyncService != nil {
		go s.gitSyncService.NotifyUpdated(uid, vaultID)
	}

	return s.domainToDTO(note), nil
}

// Restore restores a note (from recycle bin)
// Restore 恢复笔记（从回收站恢复）
func (s *noteService) Restore(ctx context.Context, uid int64, params *dto.NoteRestoreRequest) (*dto.NoteDTO, error) {
	// Use VaultService.MustGetID to retrieve VaultID // 使用 VaultService.MustGetID 获取 VaultID
	vaultID, err := s.vaultService.MustGetID(ctx, uid, params.Vault)
	if err != nil {
		return nil, err // VaultService 已返回 code.Error
	}

	// Get note from recycle bin // 从回收站获取笔记
	note, err := s.noteRepo.GetByPathHashIncludeRecycle(ctx, params.PathHash, vaultID, uid, true)
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, code.ErrorNoteNotFound
		}
		return nil, code.ErrorDBQuery.WithDetails(err.Error())
	}

	// Check if note is deleted // 检查笔记是否已删除
	if note.Action != domain.NoteActionDelete {
		return nil, code.ErrorNoteNotFound
	}

	// Update to modified status and update modification time // 更新为修改状态 并更新修改时间
	note.Action = domain.NoteActionModify
	note.ClientName = s.clientName
	note.ClientType = s.clientType
	note.ClientVersion = s.clientVer
	note.Mtime = time.Now().UnixMilli()
	note.Rename = 0

	// Restore is the authorised revival operation; when a revision is supplied the caller
	// must restore exactly the tombstone state it inspected.
	// 恢复是唯一被授权的复活操作；提交版本号时，调用方恢复的必须是它检查过的那一版墓碑状态。
	if params.Revision != nil {
		err = s.noteRepo.UpdateDelete(ctx, note, uid, *params.Revision)
	} else {
		err = s.noteRepo.UpdateDelete(ctx, note, uid)
	}
	if err != nil {
		if errors.Is(err, domain.ErrNoteRevisionConflict) {
			return nil, s.noteRevisionConflictCode(ctx, uid, vaultID, note.ID, params.PathHash)
		}
		return nil, code.ErrorDBQuery.WithDetails(err.Error())
	}

	// Log restore // 记录恢复日志
	if s.syncLogService != nil {
		s.syncLogService.Log(uid, vaultID, domain.SyncLogTypeNote, domain.SyncLogActionRestore, "", note.Path, note.PathHash, s.clientType, s.clientName, s.clientVer, note.Size)
	}

	// Re-fetch the updated note
	// 重新获取更新后的笔记
	updated, err := s.noteRepo.GetByID(ctx, note.ID, uid)
	if err != nil {
		return nil, code.ErrorDBQuery.WithDetails(err.Error())
	}

	go s.folderService.SyncResourceFID(context.Background(), uid, vaultID, []int64{updated.ID}, nil)
	go s.CountSizeSum(context.Background(), vaultID, uid)
	go s.UpdateNoteLinks(context.Background(), updated.ID, updated.Content, vaultID, uid)
	go s.UpdateNoteTags(context.Background(), updated.ID, updated.Content, vaultID, uid)

	NoteHistoryDelayPush(updated.ID, uid)
	if s.backupService != nil {
		go s.backupService.NotifyUpdated(uid)
	}
	if s.gitSyncService != nil {
		go s.gitSyncService.NotifyUpdated(uid, vaultID)
	}

	return s.domainToDTO(updated), nil
}

// Rename renames a note
// Rename 重命名笔记
func (s *noteService) Rename(ctx context.Context, uid int64, params *dto.NoteRenameRequest) (*dto.NoteDTO, *dto.NoteDTO, error) {
	if !util.ValidateSafeRelPath(params.Path) {
		return nil, nil, code.ErrorInvalidPath
	}
	if params.OldPath != "" && !util.ValidateSafeRelPath(params.OldPath) {
		return nil, nil, code.ErrorInvalidPath
	}
	vaultID, err := s.vaultService.MustGetID(ctx, uid, params.Vault)
	if err != nil {
		return nil, nil, err
	}

	newPath := strings.Trim(params.Path, "/")
	newPathHash := params.PathHash
	if newPathHash == "" {
		newPathHash = util.EncodeHash32(newPath)
	}

	key := fmt.Sprintf("rename_%d_%d_%s_%s", uid, vaultID, params.OldPathHash, newPathHash)
	type result struct {
		oldNote *dto.NoteDTO
		newNote *dto.NoteDTO
	}

	val, err, _ := s.sf.Do(key, func() (any, error) {
		// 1. Check if target path has valid note
		// 1. 判断目标路径是否存在有效笔记
		existNote, _ := s.noteRepo.GetAllByPathHash(ctx, newPathHash, vaultID, uid)
		if existNote != nil && existNote.Action != domain.NoteActionDelete {
			return nil, code.ErrorNoteExist
		}

		oldPath := strings.Trim(params.OldPath, "/")
		oldPathHash := params.OldPathHash
		if oldPathHash == "" {
			oldPathHash = util.EncodeHash32(oldPath)
		}

		// 2. Get old note
		// 2. 获取旧笔记
		n, err := s.noteRepo.GetByPathHash(ctx, oldPathHash, vaultID, uid)
		if err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return nil, code.ErrorNoteNotFound
			}
			return nil, code.ErrorDBQuery.WithDetails(err.Error())
		}

		// 3. Mark old note as deleted with rename flag
		// 3. 标记旧笔记删除并带上重命名标志
		n.Action = domain.NoteActionDelete
		n.Rename = 1
		n.ClientName = s.clientName
		n.ClientType = s.clientType
		n.ClientVersion = s.clientVer
		n.UpdatedTimestamp = timex.Now().UnixMilli()
		// The revision the caller read belongs to the *source* note, so the rename is made
		// conditional on it: two clients renaming the same note to different targets can no
		// longer both succeed and leave duplicate content behind.
		// 调用方读取的版本号属于源笔记，重命名以此作为条件：两个客户端把同一笔记改名到不同路径时，
		// 不再可能都成功并留下重复内容。
		var oldNote *domain.Note
		if params.Revision != nil {
			oldNote, err = s.noteRepo.Update(ctx, n, uid, *params.Revision)
			if errors.Is(err, domain.ErrNoteRevisionConflict) {
				return nil, s.noteRevisionConflictCode(ctx, uid, vaultID, n.ID, oldPathHash)
			}
		} else {
			oldNote, err = s.noteRepo.Update(ctx, n, uid)
		}
		if err != nil {
			return nil, code.ErrorDBQuery.WithDetails(err.Error())
		}

		// 4. New or reuse note record
		// 4. 新建或复用笔记记录
		var newNoteCreated *domain.Note
		if existNote != nil {
			// Reuse deleted record // 复用已删除的记录
			existNote.Action = domain.NoteActionCreate
			existNote.Rename = 0 // Reset rename flag to ensure correct note count statistics
			existNote.Path = newPath
			existNote.PathHash = newPathHash
			newPathDir := ""
			if idx := strings.LastIndex(newPath, "/"); idx >= 0 {
				newPathDir = newPath[:idx]
			}
			existNote.FID, _ = s.folderService.EnsurePathFID(ctx, uid, vaultID, newPathDir)
			existNote.Content = n.Content
			existNote.ContentHash = n.ContentHash
			existNote.Size = n.Size   // Carry size over, otherwise the stale size of the deleted record remains // 带上大小，否则保留已删除记录的旧大小
			existNote.Ctime = n.Ctime // Preserve original ctime, same as the create branch // 保留原始创建时间，与新建分支一致
			existNote.Version = n.Version
			existNote.Mtime = n.Mtime // Preserve original mtime // 保留原始修改时间
			existNote.ClientName = s.clientName
			existNote.ClientType = s.clientType
			existNote.ClientVersion = s.clientVer
			existNote.UpdatedTimestamp = timex.Now().UnixMilli()
			newNoteCreated, err = s.noteRepo.Update(ctx, existNote, uid)
		} else {
			// Create new record // 创建新记录
			newNote := &domain.Note{
				VaultID:          vaultID,
				Action:           domain.NoteActionCreate,
				Path:             newPath,
				PathHash:         newPathHash,
				FID:              n.FID,
				Ctime:            n.Ctime,
				Mtime:            n.Mtime, // Preserve original mtime // 保留原始修改时间
				ClientName:       s.clientName,
				ClientType:       s.clientType,
				ClientVersion:    s.clientVer,
				UpdatedTimestamp: timex.Now().UnixMilli(),
				Content:          n.Content,
				ContentHash:      n.ContentHash,
				Size:             n.Size, // Carry size over, otherwise the renamed note reports 0 bytes // 带上大小，否则重命名后的笔记显示 0 字节
				Version:          n.Version,
			}
			newPathDir := ""
			if idx := strings.LastIndex(newPath, "/"); idx >= 0 {
				newPathDir = newPath[:idx]
			}
			// Ensure FID is correct // 确保 FID 正确
			newNote.FID, _ = s.folderService.EnsurePathFID(ctx, uid, vaultID, newPathDir)
			newNoteCreated, err = s.noteRepo.Create(ctx, newNote, uid)
		}

		if err != nil {
			return nil, code.ErrorDBQuery.WithDetails(err.Error())
		}

		// Log rename // 记录重命名日志
		if s.syncLogService != nil {
			s.syncLogService.Log(uid, vaultID, domain.SyncLogTypeNote, domain.SyncLogActionRename, "path", newNoteCreated.Path, newNoteCreated.PathHash, s.clientType, s.clientName, s.clientVer, newNoteCreated.Size)
		}

		go s.folderService.SyncResourceFID(context.Background(), uid, vaultID, []int64{newNoteCreated.ID}, nil)
		if err := s.folderService.CleanupEmptyAncestors(ctx, uid, vaultID, oldPath); err != nil {
			zap.L().Warn("noteService.Rename: cleanup empty ancestor folders failed",
				zap.Int64("uid", uid),
				zap.Int64("vaultID", vaultID),
				zap.String("oldPath", oldPath),
				zap.Error(err),
			)
		}
		snapshot := &result{oldNote: s.domainToDTO(oldNote), newNote: s.domainToDTO(newNoteCreated)}
		go s.Migrate(context.Background(), n.ID, newNoteCreated.ID, uid)
		if s.backupService != nil {
			go s.backupService.NotifyUpdated(uid)
		}
		if s.gitSyncService != nil {
			go s.gitSyncService.NotifyUpdated(uid, vaultID)
		}

		return snapshot, nil
	})

	if err != nil {
		return nil, nil, err
	}

	res := val.(*result)
	return res.oldNote, res.newNote, nil
}

// List retrieves note list
// List 获取笔记列表
func (s *noteService) List(ctx context.Context, uid int64, params *dto.NoteListRequest, pager *app.Pager) ([]*dto.NoteNoContentDTO, int, error) {
	// Use VaultService.MustGetID to retrieve VaultID
	// 使用 VaultService.MustGetID 获取 VaultID
	vaultID, err := s.vaultService.MustGetID(ctx, uid, params.Vault)
	if err != nil {
		return nil, 0, err
	}

	// Parse paths parameter (comma-separated -> []string)
	// 解析 paths 参数（逗号分隔 → []string）
	var paths []string
	if params.Paths != "" {
		for _, p := range strings.Split(params.Paths, ",") {
			if trimmed := strings.TrimSpace(p); trimmed != "" {
				paths = append(paths, trimmed)
			}
		}
	}

	notes, err := s.noteRepo.List(ctx, vaultID, pager.Page, pager.PageSize, uid, params.Keyword, params.IsRecycle, params.SearchMode, params.SearchContent, params.SortBy, params.SortOrder, paths)
	if err != nil {
		return nil, 0, code.ErrorDBQuery.WithDetails(err.Error())
	}

	count, err := s.noteRepo.ListCount(ctx, vaultID, uid, params.Keyword, params.IsRecycle, params.SearchMode, params.SearchContent, paths)
	if err != nil {
		return nil, 0, code.ErrorDBQuery.WithDetails(err.Error())
	}

	var result []*dto.NoteNoContentDTO
	for _, n := range notes {
		result = append(result, s.domainToNoContentDTO(n))
	}

	return result, int(count), nil
}

// ListByLastTime retrieves notes updated after lastTime
// ListByLastTime 获取在 lastTime 之后更新的笔记
func (s *noteService) ListByLastTime(ctx context.Context, uid int64, params *dto.NoteSyncRequest) ([]*dto.NoteDTO, error) {
	// Use VaultService.MustGetID to retrieve VaultID
	// 使用 VaultService.MustGetID 获取 VaultID
	vaultID, err := s.vaultService.MustGetID(ctx, uid, params.Vault)
	if err != nil {
		return nil, err // VaultService 已返回 code.Error
	}

	// 差量比对阶段只需要 ContentHash/Mtime 等元数据，正文按需在 GetByID 中单条读取，
	// 避免对未变更的笔记做无谓的 content.txt/snapshot.txt 磁盘 IO。
	notes, err := s.noteRepo.ListByUpdatedTimestampMeta(ctx, params.LastTime, vaultID, uid)
	if err != nil {
		return nil, code.ErrorDBQuery.WithDetails(err.Error())
	}

	var results []*dto.NoteDTO
	cacheList := make(map[string]bool)
	for _, note := range notes {
		if cacheList[note.PathHash] {
			continue
		}
		results = append(results, s.domainToDTO(note))
		cacheList[note.PathHash] = true
	}

	return results, nil
}

// GetByID retrieves a single note by ID, including full content (single-row read).
// Used to lazily resolve a note's content on demand — e.g. by the sync-download page
// sender, which only fetches content for the notes it is about to send.
// GetByID 根据 ID 获取单条笔记（含正文，单行读取）。
// 用于按需回填单条笔记正文的场景——例如同步分页下发时，仅为即将发送的笔记读取正文。
func (s *noteService) GetByID(ctx context.Context, uid, id int64) (*dto.NoteDTO, error) {
	note, err := s.noteRepo.GetByID(ctx, id, uid)
	if err != nil {
		return nil, code.ErrorDBQuery.WithDetails(err.Error())
	}
	return s.domainToDTO(note), nil
}

// ExistsBatch checks existence (and non-deleted status) for a batch of pathHashes in one query.
// ExistsBatch 单次批量查询一组 pathHash 是否存在且未被软删除。
func (s *noteService) ExistsBatch(ctx context.Context, uid int64, vault string, pathHashes []string) (map[string]bool, error) {
	result := make(map[string]bool, len(pathHashes))
	if len(pathHashes) == 0 {
		return result, nil
	}

	vaultID, err := s.vaultService.MustGetID(ctx, uid, vault)
	if err != nil {
		return nil, err
	}

	metaMap, err := s.noteRepo.ListByPathHashesMeta(ctx, pathHashes, vaultID, uid)
	if err != nil {
		return nil, code.ErrorDBQuery.WithDetails(err.Error())
	}

	for _, ph := range pathHashes {
		n, ok := metaMap[ph]
		result[ph] = ok && n.Action != domain.NoteActionDelete
	}
	return result, nil
}

// CountSizeSum counts total number and total size of notes in a vault
// CountSizeSum 统计 vault 中笔记总数与总大小
func (s *noteService) CountSizeSum(ctx context.Context, vaultID int64, uid int64) error {
	key := fmt.Sprintf("%d_%d", uid, vaultID)

	// Debounce: 10 seconds delay. If a new request comes within 10s, reset the timer.
	// 防抖：10秒延迟。如果10秒内 house 有新请求，重置计时器。
	if timerOld, ok := s.countTimers.Load(key); ok {
		if t, ok := timerOld.(*time.Timer); ok {
			t.Stop()
		}
	}

	timer := time.AfterFunc(10*time.Second, func() {
		defer s.countTimers.Delete(key)

		// Use singleflight to ensure only one actual DB query runs for same key even if debounce period ends simultaneously
		// 使用 singleflight 确保即使防抖期同时结束，同一 key 也只有一个真实的 DB 查询
		s.sf.Do(key, func() (any, error) {
			result, err := s.noteRepo.CountSizeSum(context.Background(), vaultID, uid)
			if err != nil {
				return nil, code.ErrorDBQuery.WithDetails(err.Error())
			}
			return nil, s.vaultService.UpdateNoteStats(context.Background(), result.Size, result.Count, vaultID, uid)
		})
	})

	s.countTimers.Store(key, timer)
	return nil
}

// Cleanup cleans up expired soft-deleted notes
// Cleanup 清理过期的软删除笔记
func (s *noteService) Cleanup(ctx context.Context, uid int64) error {
	if s.config == nil {
		return nil
	}
	retentionTimeStr := s.config.App.SoftDeleteRetentionTime
	if retentionTimeStr == "" || retentionTimeStr == "0" {
		return nil
	}

	retentionDuration, err := util.ParseDuration(retentionTimeStr)
	if err != nil {
		return code.ErrorInvalidParams.WithDetails("invalid SoftDeleteRetentionTime")
	}

	if retentionDuration <= 0 {
		return nil
	}

	cutoffTime := time.Now().Add(-retentionDuration).UnixMilli()
	err = s.noteRepo.DeletePhysicalByTime(ctx, cutoffTime, uid)
	if err != nil {
		return code.ErrorDBQuery.WithDetails(err.Error())
	}
	return nil
}

// CleanupByTime cleans up expired soft-deleted notes for all users by cutoff time
// CleanupByTime 按截止时间清理所有用户的过期软删除笔记
func (s *noteService) CleanupByTime(ctx context.Context, cutoffTime int64) error {
	return s.noteRepo.DeletePhysicalByTimeAll(ctx, cutoffTime)
}

// ListNeedSnapshot retrieves notes that need snapshot
// ListNeedSnapshot 获取需要快照的笔记
func (s *noteService) ListNeedSnapshot(ctx context.Context, uid int64) ([]*dto.NoteDTO, error) {
	list, err := s.noteRepo.ListContentUnchanged(ctx, uid)
	if err != nil {
		return nil, code.ErrorDBQuery.WithDetails(err.Error())
	}

	var result []*dto.NoteDTO
	for _, n := range list {
		result = append(result, s.domainToDTO(n))
	}
	return result, nil
}

// Migrate migrates note history records
// Migrate 迁移笔记历史记录
func (s *noteService) Migrate(ctx context.Context, oldNoteID, newNoteID int64, uid int64) error {
	// Get old note information
	// Get old note information
	// 获取旧笔记信息
	oldNote, err := s.noteRepo.GetByID(ctx, oldNoteID, uid)
	if err != nil {
		return code.ErrorDBQuery.WithDetails(err.Error())
	}

	// Migrate ContentLastSnapshot and Version from old note to new note
	// Migrate ContentLastSnapshot and Version from old note to new note
	// 将旧笔记的 ContentLastSnapshot 和 Version 迁移到新笔记
	err = s.noteRepo.UpdateSnapshot(ctx, oldNote.ContentLastSnapshot, oldNote.ContentLastSnapshotHash, oldNote.Version, newNoteID, uid)
	if err != nil {
		return code.ErrorDBQuery.WithDetails(err.Error())
	}

	// Mark old note as deleted, and mark as rename deleted
	// Mark old note as deleted, and mark as rename deleted
	// 标记删除旧笔记，并标记是 rename 删除的笔记
	oldNote.Action = domain.NoteActionDelete
	oldNote.Rename = 1

	err = s.noteRepo.UpdateDelete(ctx, oldNote, uid)
	if err != nil {
		return code.ErrorDBQuery.WithDetails(err.Error())
	}

	// Migrate share records: update res_id and resources from old note ID to new note ID
	// Migrate share records: update res_id and resources from old note ID to new note ID
	// 迁移分享记录：将旧笔记 ID 的分享指向新笔记 ID
	if s.shareRepo != nil {
		if shareErr := s.shareRepo.MigrateResID(ctx, uid, oldNoteID, newNoteID); shareErr != nil {
			// Log but don't fail the rename operation
			zap.L().Warn("Migrate: failed to migrate share records",
				zap.Int64(logger.FieldUID, uid),
				zap.Int64("oldNoteID", oldNoteID),
				zap.Int64("newNoteID", newNoteID),
				zap.Error(shareErr))
		}
	}

	// Migrate note history records: point all history versions of the old note ID to the new note ID
	// Migrate note history records: point all history versions of the old note ID to the new note ID
	// 迁移笔记历史记录：将旧笔记 ID 下的所有历史版本指向新笔记 ID
	// （重命名前作者漏掉此迁移，导致重命名后历史版本丢失——回归修复）
	if s.historyRepo != nil {
		if err := s.historyRepo.Migrate(ctx, oldNoteID, newNoteID, uid); err != nil {
			zap.L().Warn("Migrate: failed to migrate note history records",
				zap.Int64(logger.FieldUID, uid),
				zap.Int64("oldNoteID", oldNoteID),
				zap.Int64("newNoteID", newNoteID),
				zap.Error(err))
		}
	}

	go s.CountSizeSum(context.Background(), oldNote.VaultID, uid)
	return nil
}

// MigratePush submits note migration task
// MigratePush 提交笔记迁移任务
func (s *noteService) MigratePush(oldNoteID, newNoteID int64, uid int64) {
	NoteMigrateChannel <- NoteMigrateMsg{
		OldNoteID: oldNoteID,
		NewNoteID: newNoteID,
		UID:       uid,
	}
}

// Sync syncs notes (alias for ListByLastTime, used for WebSocket sync)
func (s *noteService) Sync(ctx context.Context, uid int64, params *dto.NoteSyncRequest) ([]*dto.NoteDTO, error) {
	return s.ListByLastTime(ctx, uid, params)
}

// PatchFrontmatter patches note frontmatter with updates and removes specified keys
func (s *noteService) PatchFrontmatter(ctx context.Context, uid int64, params *dto.NotePatchFrontmatterRequest) (*dto.NoteDTO, error) {
	vaultID, err := s.vaultService.MustGetID(ctx, uid, params.Vault)
	if err != nil {
		return nil, err
	}

	if params.PathHash == "" {
		params.PathHash = util.EncodeHash32(params.Path)
	}

	// Hold the per-path lock across the read-modify-write so the composed content is
	// derived from the same state the CAS below compares against.
	// 在整个“读-改-写”期间持有按路径的互斥锁，使合成内容与随后 CAS 比较的状态一致。
	unlock, _ := s.lockNotePath(uid, vaultID, params.PathHash)
	defer unlock()

	note, err := s.noteRepo.GetByPathHash(ctx, params.PathHash, vaultID, uid)
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, code.ErrorNoteNotFound
		}
		return nil, code.ErrorDBQuery.WithDetails(err.Error())
	}

	newContent, err := util.EditFrontmatter(note.Content, params.Updates, params.Remove)
	if err != nil {
		return nil, code.ErrorInvalidParams.WithDetails(err.Error())
	}
	if newContent == note.Content {
		return s.domainToDTO(note), nil
	}

	// Save via ModifyOrCreate
	modifyParams := &dto.NoteModifyOrCreateRequest{
		Vault:       params.Vault,
		Path:        params.Path,
		PathHash:    params.PathHash,
		Content:     newContent,
		ContentHash: util.EncodeHash32(newContent),
		Mtime:       time.Now().UnixMilli(),
		Ctime:       note.Ctime,
		Revision:    params.Revision,
	}

	_, result, err := s.modifyOrCreateLocked(ctx, uid, vaultID, modifyParams, false, note)
	return result, err
}

// AppendContent appends content to the end of a note
// AppendContent 在笔记末尾追加内容
func (s *noteService) AppendContent(ctx context.Context, uid int64, params *dto.NoteAppendRequest) (*dto.NoteDTO, error) {
	vaultID, err := s.vaultService.MustGetID(ctx, uid, params.Vault)
	if err != nil {
		return nil, err
	}

	if params.PathHash == "" {
		params.PathHash = util.EncodeHash32(params.Path)
	}

	// See PatchFrontmatter: the read and the conditional write share one per-path lock.
	// 见 PatchFrontmatter：读取与条件写入共用同一把按路径互斥锁。
	unlock, _ := s.lockNotePath(uid, vaultID, params.PathHash)
	defer unlock()

	note, err := s.noteRepo.GetByPathHash(ctx, params.PathHash, vaultID, uid)
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, code.ErrorNoteNotFound
		}
		return nil, code.ErrorDBQuery.WithDetails(err.Error())
	}

	// Append content
	// Append content
	// 追加内容
	newContent := note.Content + params.Content

	// Save via ModifyOrCreate
	modifyParams := &dto.NoteModifyOrCreateRequest{
		Vault:       params.Vault,
		Path:        params.Path,
		PathHash:    params.PathHash,
		Content:     newContent,
		ContentHash: util.EncodeHash32(newContent),
		Mtime:       time.Now().UnixMilli(),
		Ctime:       note.Ctime,
		Revision:    params.Revision,
	}

	_, result, err := s.modifyOrCreateLocked(ctx, uid, vaultID, modifyParams, false, note)
	return result, err
}

// PrependContent prepends content to a note (after frontmatter if present)
// PrependContent 在笔记开头插入内容（如果存在 Frontmatter 则在之后插入）
func (s *noteService) PrependContent(ctx context.Context, uid int64, params *dto.NotePrependRequest) (*dto.NoteDTO, error) {
	vaultID, err := s.vaultService.MustGetID(ctx, uid, params.Vault)
	if err != nil {
		return nil, err
	}

	if params.PathHash == "" {
		params.PathHash = util.EncodeHash32(params.Path)
	}

	// See PatchFrontmatter: the read and the conditional write share one per-path lock.
	// 见 PatchFrontmatter：读取与条件写入共用同一把按路径互斥锁。
	unlock, _ := s.lockNotePath(uid, vaultID, params.PathHash)
	defer unlock()

	note, err := s.noteRepo.GetByPathHash(ctx, params.PathHash, vaultID, uid)
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, code.ErrorNoteNotFound
		}
		return nil, code.ErrorDBQuery.WithDetails(err.Error())
	}

	newContent := util.PrependAfterFrontmatter(note.Content, params.Content)
	if newContent == note.Content {
		return s.domainToDTO(note), nil
	}

	// Save via ModifyOrCreate
	modifyParams := &dto.NoteModifyOrCreateRequest{
		Vault:       params.Vault,
		Path:        params.Path,
		PathHash:    params.PathHash,
		Content:     newContent,
		ContentHash: util.EncodeHash32(newContent),
		Mtime:       time.Now().UnixMilli(),
		Ctime:       note.Ctime,
		Revision:    params.Revision,
	}

	_, result, err := s.modifyOrCreateLocked(ctx, uid, vaultID, modifyParams, false, note)
	return result, err
}

// ReplaceContent performs find/replace in a note
// ReplaceContent 在笔记中执行查找/替换
func (s *noteService) ReplaceContent(ctx context.Context, uid int64, params *dto.NoteReplaceRequest) (*dto.NoteReplaceResponse, error) {
	vaultID, err := s.vaultService.MustGetID(ctx, uid, params.Vault)
	if err != nil {
		return nil, err
	}

	if params.PathHash == "" {
		params.PathHash = util.EncodeHash32(params.Path)
	}

	// See PatchFrontmatter: the read and the conditional write share one per-path lock.
	// 见 PatchFrontmatter：读取与条件写入共用同一把按路径互斥锁。
	unlock, _ := s.lockNotePath(uid, vaultID, params.PathHash)
	defer unlock()

	note, err := s.noteRepo.GetByPathHash(ctx, params.PathHash, vaultID, uid)
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, code.ErrorNoteNotFound
		}
		return nil, code.ErrorDBQuery.WithDetails(err.Error())
	}

	var matchCount int
	var newContent string

	if params.Regex {
		// Regex mode
		// Regex mode
		// 正则模式
		re, err := regexp.Compile(params.Find)
		if err != nil {
			return nil, code.ErrorInvalidRegex.WithDetails(err.Error())
		}

		matches := re.FindAllStringIndex(note.Content, -1)
		matchCount = len(matches)

		if params.All {
			newContent = re.ReplaceAllString(note.Content, params.Replace)
		} else if matchCount > 0 {
			// Only replace first match
			// Only replace first match
			// 仅替换第一个匹配项
			loc := re.FindStringIndex(note.Content)
			if loc != nil {
				newContent = note.Content[:loc[0]] + params.Replace + note.Content[loc[1]:]
			}
		} else {
			newContent = note.Content
		}
	} else {
		// Plain text mode
		// Plain text mode
		// 纯文本模式
		matchCount = strings.Count(note.Content, params.Find)

		if params.All {
			newContent = strings.ReplaceAll(note.Content, params.Find, params.Replace)
		} else if matchCount > 0 {
			newContent = strings.Replace(note.Content, params.Find, params.Replace, 1)
		} else {
			newContent = note.Content
		}
	}

	// Check if no match found and fail flag is set
	// Check if no match found and fail flag is set
	// 检查是否未找到匹配项且设置了失败标志
	if matchCount == 0 && params.FailIfNoMatch {
		return nil, code.ErrorNoMatchFound
	}

	// If no changes, return early — but a conditional caller still gets its revision checked,
	// otherwise it would be told "success" while holding a revision that is already stale.
	// 如果没有变化则提前返回；但条件写入的调用方仍需校验版本号，否则它会在版本号已过期的情况下
	// 得到“成功”的回复。
	if newContent == note.Content {
		if params.Revision != nil && *params.Revision != note.Rev {
			return nil, s.noteRevisionConflictCode(ctx, uid, vaultID, note.ID, params.PathHash)
		}
		return &dto.NoteReplaceResponse{
			MatchCount: matchCount,
			Note:       s.domainToDTO(note),
		}, nil
	}

	// Save via ModifyOrCreate
	modifyParams := &dto.NoteModifyOrCreateRequest{
		Vault:       params.Vault,
		Path:        params.Path,
		PathHash:    params.PathHash,
		Content:     newContent,
		ContentHash: util.EncodeHash32(newContent),
		Mtime:       time.Now().UnixMilli(),
		Ctime:       note.Ctime,
		Revision:    params.Revision,
	}

	_, result, err := s.modifyOrCreateLocked(ctx, uid, vaultID, modifyParams, false, note)
	if err != nil {
		return nil, err
	}

	return &dto.NoteReplaceResponse{
		MatchCount: matchCount,
		Note:       result,
	}, nil
}

// UpdateNoteTags re-extracts the note's tags and replaces its rows in the tag
// index. Mirrors UpdateNoteLinks: callers fire it in a goroutine so a tag-index
// failure can never fail the note write itself.
// UpdateNoteTags 重新提取笔记标签并替换其标签索引记录。与 UpdateNoteLinks 一致：
// 调用方以 goroutine 触发，标签索引失败绝不影响笔记写入本身。
func (s *noteService) UpdateNoteTags(ctx context.Context, noteID int64, content string, vaultID, uid int64) {
	if s.noteTagRepo == nil {
		return
	}
	tags, source := dao.ExtractTags(content)
	if err := s.noteTagRepo.ReplaceForNote(ctx, noteID, tags, vaultID, uid, source); err != nil {
		s.logTagIndexError("replace", noteID, uid, err)
	}
}

// DeleteNoteTags drops the note's rows from the tag index.
// DeleteNoteTags 从标签索引中删除该笔记的记录。
func (s *noteService) DeleteNoteTags(ctx context.Context, noteID, uid int64) {
	if s.noteTagRepo == nil {
		return
	}
	if err := s.noteTagRepo.DeleteByNoteID(ctx, noteID, uid); err != nil {
		s.logTagIndexError("delete", noteID, uid, err)
	}
}

// logTagIndexError reports a tag-index failure without propagating it.
// logTagIndexError 记录标签索引错误但不向上抛出。
func (s *noteService) logTagIndexError(op string, noteID, uid int64, err error) {
	zap.L().Warn("note tag index "+op+" failed",
		zap.Int64(logger.FieldUID, uid),
		zap.Int64("noteId", noteID),
		zap.String(logger.FieldMethod, "NoteService.logTagIndexError"),
		zap.Error(err),
	)
}

// UpdateNoteLinks extracts wiki links from content and updates the link index
// UpdateNoteLinks 从内容中提取 Wiki 链接并更新链接索引
func (s *noteService) UpdateNoteLinks(ctx context.Context, noteID int64, content string, vaultID, uid int64) {
	if s.noteLinkRepo == nil {
		return
	}

	// Delete existing links for this note
	// Delete existing links for this note
	// 删除该笔记现有的链接
	_ = s.noteLinkRepo.DeleteBySourceNoteID(ctx, noteID, uid)

	// Parse wiki links from content
	// Parse wiki links from content
	// 从内容中解析 Wiki 链接
	links := util.ParseWikiLinks(content)
	if len(links) == 0 {
		return
	}

	// Create new link records
	// Create new link records
	// 创建新链接记录
	var noteLinks []*domain.NoteLink
	for _, link := range links {
		noteLinks = append(noteLinks, &domain.NoteLink{
			SourceNoteID:   noteID,
			TargetPath:     link.Path,
			TargetPathHash: util.EncodeHash32(link.Path),
			LinkText:       link.Alias,
			IsEmbed:        link.IsEmbed,
			VaultID:        vaultID,
		})
	}

	_ = s.noteLinkRepo.CreateBatch(ctx, noteLinks, uid)
}

// RecycleClear 清理回收站
func (s *noteService) RecycleClear(ctx context.Context, uid int64, params *dto.NoteRecycleClearRequest) error {
	vaultID, err := s.vaultService.MustGetID(ctx, uid, params.Vault)
	if err != nil {
		return err
	}

	if params.Path != "" && params.PathHash == "" {
		params.PathHash = util.EncodeHash32(params.Path)
	}

	// Capture items to be deleted for detailed logging
	// 捕获待删除的项目以便进行详细日志记录
	var notesToDelete []*domain.Note
	if params.PathHash != "" {
		note, _ := s.noteRepo.GetByPathHashIncludeRecycle(ctx, params.PathHash, vaultID, uid, true)
		if note != nil {
			notesToDelete = append(notesToDelete, note)
			if params.Path == "" {
				params.Path = note.Path
			}
		}
	} else {
		// Clear all: retrieve all notes in recycle bin (using a large page size)
		// 清理全部：获取回收站中的所有笔记（使用较大的分页限制）
		notesToDelete, _ = s.noteRepo.List(ctx, vaultID, 1, 10000, uid, "", true, "", false, "", "", nil)
	}

	err = s.noteRepo.RecycleClear(ctx, params.Path, params.PathHash, vaultID, uid)
	if err != nil {
		return code.ErrorDBQuery.WithDetails(err.Error())
	}

	// Log permanent delete for each item // 为每一项记录彻底删除日志
	if s.syncLogService != nil {
		for _, n := range notesToDelete {
			s.syncLogService.Log(uid, vaultID, domain.SyncLogTypeNote, domain.SyncLogActionDelete, "", n.Path, n.PathHash, s.clientType, s.clientName, s.clientVer, n.Size)
		}
	}

	go s.CountSizeSum(context.Background(), vaultID, uid)
	return nil
}

// CleanDuplicateNotes 清理重复的笔记记录
func (s *noteService) CleanDuplicateNotes(ctx context.Context, uid int64, vaultID int64) error {
	// 获取所有笔记（包含已删除，以便全局去重）
	// 用 Meta 版本：去重只需 path/action/timestamp 等元数据，无需读取正文/快照文件。
	// 非 Meta 版本会逐条读 content.txt，而 Create 是"先插库后写文件"，并发窗口下
	// 会命中 "note content file not found" 导致任务中断。
	// Use the Meta variant: dedup only needs metadata, not content/snapshot files.
	notes, err := s.noteRepo.ListByUpdatedTimestampMeta(ctx, 0, vaultID, uid)
	if err != nil {
		return err
	}

	// Group by Path
	// 按 Path 分组
	grouped := make(map[string][]*domain.Note)
	for _, n := range notes {
		grouped[n.Path] = append(grouped[n.Path], n)
	}

	for _, list := range grouped {
		if len(list) <= 1 {
			continue
		}

		// Retention rules:
		// 保留规则：
		// 1. Prioritize records with Action != delete
		// 1. 优先保留 Action != delete 的记录
		// 2. If multiple active records exist, keep the one with the largest UpdatedTimestamp (latest)
		// 2. 如果有多个活跃记录，保留 UpdatedTimestamp 最大（最新）的一条
		// 3. If timestamps are identical, keep the record with the largest ID
		// 3. 如果时间戳一致，保留 ID 最大的记录

		var bestNote *domain.Note
		for _, n := range list {
			if bestNote == nil {
				bestNote = n
				continue
			}

			// Comparison logic
			// 比较逻辑
			isBetter := false
			if n.Action != domain.NoteActionDelete && bestNote.Action == domain.NoteActionDelete {
				isBetter = true
			} else if n.Action == bestNote.Action {
				if n.UpdatedTimestamp > bestNote.UpdatedTimestamp {
					isBetter = true
				} else if n.UpdatedTimestamp == bestNote.UpdatedTimestamp && n.ID > bestNote.ID {
					isBetter = true
				}
			}

			if isBetter {
				bestNote = n
			}
		}

		// Delete all records except the bestNote
		// 删除非 bestNote 的所有记录
		for _, n := range list {
			if n.ID != bestNote.ID {
				// Clear singleflight cache to prevent residual data
				// 清除 singleflight 缓存，防止残留
				s.sf.Forget(fmt.Sprintf("modify_or_create_%d_%d_%s", uid, vaultID, n.PathHash))
				s.sf.Forget(fmt.Sprintf("rename_%d_%d_%s", uid, vaultID, n.PathHash))

				_ = s.noteRepo.Delete(ctx, n.ID, vaultID, uid)
			}
		}
	}

	return nil
}

// CleanDuplicateNotesAll 清理所有用户的重复笔记记录
func (s *noteService) CleanDuplicateNotesAll(ctx context.Context) error {
	uids, err := s.userRepo.GetAllUIDs(ctx)
	if err != nil {
		return err
	}

	for _, uid := range uids {
		vaults, err := s.vaultService.List(ctx, uid)
		if err != nil {
			continue
		}
		for _, vault := range vaults {
			_ = s.CleanDuplicateNotes(ctx, uid, vault.ID)
		}
	}
	return nil
}

// Ensure noteService implements NoteService interface
// 确保 noteService 实现了 NoteService interface
var _ NoteService = (*noteService)(nil)

func (s *noteService) afterNoteDelete(ctx context.Context, uid int64, note *domain.Note) {
	go s.DeleteNoteTags(context.Background(), note.ID, uid)
	vaultID := note.VaultID
	// If note has active share, automatically revoke (to prevent count residue) // 若笔记有 active 分享，自动撤销（防止计数残留）
	if s.shareRepo != nil {
		if err := s.shareRepo.UpdateStatusByRes(ctx, uid, "note", note.ID, domain.UserShareStatusRevoked); err != nil {
			zap.L().Warn("Failed to revoke share on note deletion",
				zap.Int64("uid", uid),
				zap.Int64("noteId", note.ID),
				zap.String("pathHash", note.PathHash),
				zap.Error(err),
			)
		}
	}

	// Clean up outlinks for the deleted note // 清理已删除笔记的出链记录
	if s.noteLinkRepo != nil {
		if err := s.noteLinkRepo.DeleteBySourceNoteID(ctx, note.ID, uid); err != nil {
			zap.L().Warn("Failed to delete note links on note deletion",
				zap.Int64("uid", uid),
				zap.Int64("noteId", note.ID),
				zap.String("pathHash", note.PathHash),
				zap.Error(err),
			)
		}
	}

	// Log soft delete // 记录软删除日志
	if s.syncLogService != nil {
		s.syncLogService.Log(uid, vaultID, domain.SyncLogTypeNote, domain.SyncLogActionSoftDelete, "", note.Path, note.PathHash, s.clientType, s.clientName, s.clientVer, note.Size)
	}

	// note 已经是 UpdateDelete 写入后的准确状态（UpdateDelete 会把实际写入的
	// UpdatedTimestamp 回写到 note 上），无需重新查库
	// note already reflects the post-write state (UpdateDelete writes the persisted
	// UpdatedTimestamp back onto it), no re-query needed
	NoteHistoryDelayPush(note.ID, uid)
	if s.backupService != nil {
		go s.backupService.NotifyUpdated(uid)
	}
	if s.gitSyncService != nil {
		go s.gitSyncService.NotifyUpdated(uid, vaultID)
	}
}

func (s *noteService) afterNoteRename(ctx context.Context, uid int64, n, newNoteCreated *domain.Note) {
	vaultID, oldPath := n.VaultID, n.Path
	go s.DeleteNoteTags(context.Background(), n.ID, uid)
	go s.UpdateNoteTags(context.Background(), newNoteCreated.ID, newNoteCreated.Content, vaultID, uid)
	// Log rename // 记录重命名日志
	if s.syncLogService != nil {
		s.syncLogService.Log(uid, vaultID, domain.SyncLogTypeNote, domain.SyncLogActionRename, "path", newNoteCreated.Path, newNoteCreated.PathHash, s.clientType, s.clientName, s.clientVer, newNoteCreated.Size)
	}

	// Migrate ownership before releasing either path. A recreate can reuse the old row ID.
	// 旧路径重建会复用旧 ID。释放两把路径锁前先完成出链清理和记录归属迁移。
	migrateCtx := context.WithoutCancel(ctx)
	if s.noteLinkRepo != nil {
		if err := s.noteLinkRepo.DeleteBySourceNoteID(migrateCtx, n.ID, uid); err != nil {
			zap.L().Warn("Rename: failed to clear old note links", zap.Int64("noteID", n.ID), zap.Error(err))
		}
	}
	if err := s.Migrate(migrateCtx, n.ID, newNoteCreated.ID, uid); err != nil {
		zap.L().Warn("Rename: failed to migrate note records", zap.Int64("noteID", n.ID), zap.Error(err))
	}

	if s.folderService != nil {
		go s.folderService.SyncResourceFID(context.Background(), uid, vaultID, []int64{newNoteCreated.ID}, nil)
		if err := s.folderService.CleanupEmptyAncestors(ctx, uid, vaultID, oldPath); err != nil {
			zap.L().Warn("noteService.Rename: cleanup empty ancestor folders failed",
				zap.Int64("uid", uid),
				zap.Int64("vaultID", vaultID),
				zap.String("oldPath", oldPath),
				zap.Error(err),
			)
		}
	}
	if s.backupService != nil {
		go s.backupService.NotifyUpdated(uid)
	}
	if s.gitSyncService != nil {
		go s.gitSyncService.NotifyUpdated(uid, vaultID)
	}
}
